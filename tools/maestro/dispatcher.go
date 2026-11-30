/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

// Package maestro adapts the embedded Maestro task-orchestration provider into
// Agency: it builds Maestro's per-agent config, routes Maestro's logs to a
// per-agent log file, and dispatches every Maestro task as an Agency sub-agent so
// the host owns model selection + fallback. A sub-agent whose every tool call
// failed is reported to Maestro as a failed dispatch, not a result. The Maestro
// runner is kept per agent across config reloads while a run is in progress,
// so its run-in-progress guard survives the reload (see runner_cache.go).
package maestro

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	mconfig "go.bison9.com/maestro/config"
	mllm "go.bison9.com/maestro/llm"

	"go.bison9.com/agency/global"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/tools"
)

// hostProviderModel is the model label recorded when the sub-agent run did not
// report which model served it. Maestro stores it with task results and hands
// it back as a task's llm_model_id, so it is a fixed identifier.
const hostProviderModel = global.MaestroHostModel

// dispatcher implements maestro/llm.Dispatcher by running each Maestro task as a
// Agency sub-agent (a copy of the agent with full tools, MCP, fresh context). The
// host chooses the model + fallback — Maestro's tools only describe the work.
// A task's llm_model_id, when set, is passed through as a host model alias.
type dispatcher struct {
	run global.SyncRunner
	// timeout bounds one dispatched prompt (the whole sub-agent run). 0 = none.
	timeout time.Duration
	// agent is the agent id the dispatcher serves, for log lines.
	agent string
}

// hostModel maps Maestro's llm_model_id hint to a host model request. Maestro's
// own placeholders ("default", the "host" label its runner records, and the
// synthetic "agency" model) all mean "the agent's worker chain": its worker
// models, else its own.
func hostModel(llmID string) string {
	m := strings.TrimSpace(llmID)
	switch strings.ToLower(m) {
	case "", "default", "host", hostProviderModel:
		return ""
	}
	return m
}

// isPermanent reports whether a SyncRunner error can never succeed on retry.
func isPermanent(err error) bool {
	return errors.Is(err, global.ErrSpawnUnavailable) ||
		errors.Is(err, global.ErrSpawnDepthExceeded) ||
		errors.Is(err, global.ErrModelNotAvailable)
}

// Dispatch runs the task's prompt as a sub-agent and maps the result back. ctx
// carries the spawning agent's request scope — including its sub-agent depth —
// so a Maestro worker that dispatches its own tasks stays within MaxSpawnDepth.
//
// Error mapping: failures that no retry can fix (no runner, depth exceeded,
// unknown model alias) are returned as a Maestro permanent error so the runner
// fails the task at once; anything else (provider errors, the timeout) is
// returned as a non-zero exit so the runner's normal retry budget applies. A
// run that succeeded but whose tool calls all failed (at least one call made)
// is also returned as a non-zero exit, with StopReason "tools_failed" and the
// last tool error, keeping the run's usage.
func (d *dispatcher) Dispatch(ctx context.Context, req *mllm.DispatchRequest) (*mllm.DispatchResult, error) {
	if d == nil || d.run == nil {
		return nil, mllm.Permanent(fmt.Errorf("%w: host dispatcher not available", global.ErrSpawnUnavailable))
	}
	// The worker is billed to the task's code (checked: Maestro keeps it in
	// the task set), on a value of its own, so a change it makes with its
	// billing tool never reaches the dispatching work. Maestro does not
	// learn of that change: its next dispatch of the task (a retry, QA, a
	// revision) uses the task's stored code again. Without a code the
	// worker keeps the one on ctx, copied.
	var code string
	if req.Billing != "" {
		code = tools.CheckedBilling(req.Billing, "Maestro task")
	} else {
		code, _ = tools.Billing(ctx)
	}
	ctx = tools.WithBilling(ctx, code)
	parent := ctx
	if d.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d.timeout)
		defer cancel()
	}

	start := time.Now()
	res, err := d.run.RunSync(ctx, req.Prompt, hostModel(req.LLMID))
	elapsed := time.Since(start).Milliseconds()

	if err != nil {
		if isPermanent(err) {
			return nil, mllm.Permanent(err)
		}
		stopReason := "error"
		// Only our own deadline counts as the turn timeout; a caller whose
		// context ended is reported as a plain error.
		if d.timeout > 0 && parent.Err() == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			stopReason = "timeout"
			err = fmt.Errorf("sub-agent exceeded the host turn timeout (%s): %w", d.timeout, err)
		}
		return &mllm.DispatchResult{
			ExitCode:   1,
			Stderr:     err.Error(),
			Text:       err.Error(),
			StopReason: stopReason,
			DurationMs: elapsed,
		}, nil
	}

	model := res.Model
	if model == "" {
		model = hostProviderModel
	}
	out := &mllm.DispatchResult{
		ExitCode:            0,
		Stdout:              res.Content,
		Text:                res.Content,
		ResponseParsed:      true,
		NormalTermination:   true,
		Success:             true,
		NumTurns:            res.Iterations,
		ResponseSize:        len(res.Content),
		BytesReceived:       int64(len(res.Content)),
		BytesSent:           int64(len(req.Prompt)),
		InputTokens:         res.InputTokens,
		OutputTokens:        res.OutputTokens,
		CacheReadTokens:     res.CacheReadTokens,
		CacheCreationTokens: res.CacheCreationTokens,
		CostUSD:             res.CostUSD,
		DurationMs:          elapsed,
		ProviderModel:       model,
	}

	// A worker whose every tool call failed did not do the work, whatever its
	// prose says: report a failed dispatch so the runner retries it. The usage
	// fields above are kept so the attempt is still accounted for.
	if res.ToolCalls > 0 && res.ToolErrors == res.ToolCalls {
		msg := fmt.Sprintf("sub-agent made %d tool call(s) and every one failed; last error: %s",
			res.ToolCalls, res.LastToolError)
		logger.WarnCF("maestro", "maestro dispatch failed: every sub-agent tool call failed",
			map[string]any{
				"agent": d.agent, "session_key": res.SessionKey, "tool_calls": res.ToolCalls, "tool_errors": res.ToolErrors,
				"last_error": res.LastToolError, "model": model, "duration_ms": elapsed,
			})
		// ResponseSize and BytesReceived deliberately keep the accounting of the
		// discarded content: those bytes were received and paid for.
		out.ExitCode = 1
		out.Stdout = ""
		out.Stderr = msg
		out.Text = msg
		out.ResponseParsed = false
		out.NormalTermination = false
		out.Success = false
		out.StopReason = "tools_failed"
		return out, nil
	}
	return out, nil
}

// The metadata methods return host stubs. This is deliberate: the host owns
// model selection and availability, so Maestro's per-LLM machinery is inert
// here — GetLLM carries no RecoveryConfig (Maestro never enters its rate-limit
// recovery mode; Agency's fallback chain and cooldowns handle that), and
// TestLLM always passes (no pre-flight probe; an unavailable model fails over
// or fails the task, which the runner then retries within its limits).
func (d *dispatcher) GetLLM(llmID string) *mconfig.LLM {
	id := llmID
	if id == "" {
		id = hostProviderModel
	}
	return &mconfig.LLM{ID: id}
}

func (d *dispatcher) GetExecInfo(_ string) *mllm.LLMExecInfo { return &mllm.LLMExecInfo{} }

func (d *dispatcher) TestLLM(_ string) (bool, error) { return true, nil }
