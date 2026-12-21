/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package maestro

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"go.bison9.com/agent/hook"
	"go.bison9.com/agent/toolkit"
	"go.bison9.com/agent/toolspec"
	mmaestro "go.bison9.com/maestro/pkg/maestro"
	"go.bison9.com/maestro/runner"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/global"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/tools"
	toolsagents "go.bison9.com/agency/tools/agents"
)

// A Maestro run (task_run, task_dispatch) outlives the call that started it,
// and may outlive the process: Maestro keeps a record of it on disk with a
// target, which says where its completion notices go, and resumes it after a
// restart when the host asks (Supervise). Each notice goes to the agent's
// conversation through tools.ToolDeps.ResultCallback, and Maestro is told it
// was delivered (Runner.Delivered) only once the message is stored (the
// receipt), so a restart in between hands it over again. A notice this
// process has already handed on is not delivered a second time.

// noticeSender is who a Maestro completion notice comes from in the agent's
// conversation: the tool that started the run, as for any late tool result.
const noticeSender = "async:maestro_task_run"

// Reasons a run interrupted by a restart is not resumed, shown in task_status.
const (
	reasonAgentGone      = "the agent that started it no longer exists"
	reasonNoMaestro      = "the agent that started it no longer has Maestro"
	reasonParentStopped  = "the task that started it was interrupted too"
	reasonTargetUnusable = "where its completion goes cannot be read"
)

// target is a run's completion target as Maestro keeps it: where its notices
// go, and the task the call that started it ran in (hook.TaskID), if any.
type target struct {
	tools.ResultTarget
	Parent string `json:"parent,omitempty"`
}

// resultCallbackFunc is tools.ToolDeps.ResultCallback.
type resultCallbackFunc = func(sender string, t tools.ResultTarget) toolkit.AsyncCallback

// completionTarget is HostDeps.CompletionTarget for agentID's tools: the
// target of a run started by call, or nil when its notices go to the call's
// own Notify as before: the host has no late results (no Notify, no
// ResultCallback) or the call has no chat to answer (an MCP call with no turn,
// whose late result is dropped).
func completionTarget(agentID string, cb resultCallbackFunc) func(*toolspec.ToolCall) json.RawMessage {
	return func(call *toolspec.ToolCall) json.RawMessage {
		if cb == nil || call == nil || call.Notify == nil || call.Channel == "" || call.ChatID == "" {
			return nil
		}
		ctx := call.Ctx
		if ctx == nil {
			ctx = context.Background()
		}
		billing, _ := tools.Billing(ctx)
		t := target{
			ResultTarget: tools.ResultTarget{
				Channel: call.Channel, ChatID: call.ChatID, Agent: agentID,
				Depth: toolsagents.SpawnDepth(ctx), Billing: billing, Origin: tools.Origin(ctx),
			},
			Parent: hook.TaskID(ctx),
		}
		b, err := json.Marshal(t)
		if err != nil {
			return nil
		}
		return b
	}
}

// decodeTarget reads a run's target.
func decodeTarget(raw json.RawMessage) (target, error) {
	var t target
	if len(raw) == 0 {
		return t, errors.New("no target")
	}
	if err := json.Unmarshal(raw, &t); err != nil {
		return t, err
	}
	if t.Agent == "" {
		return t, errors.New("target names no agent")
	}
	return t, nil
}

// noticeState is what this process did with one completion notice.
type noticeState int

const (
	noticePending   noticeState = iota + 1 // handed on, not yet stored
	noticeConfirmed                        // stored (or dropped for good) and confirmed
)

// handedNotices are the completion notices this process has handed on, by
// base directory, project, run id and task set: Maestro may hand one over
// again (at least once), and the agent must not get it twice.
var handedNotices = struct {
	mu sync.Mutex
	m  map[string]noticeState
}{m: map[string]noticeState{}}

func noticeKey(base string, d mmaestro.Delivery) string {
	return base + "\x00" + d.Project + "\x00" + d.RunID + "\x00" + d.Path
}

// deliverNotice is HostDeps.Deliver for the runner run on base: it delivers
// d to its target's conversation through cb and confirms it to Maestro once
// it is stored. A notice already handed on is not delivered again; one
// already confirmed is confirmed again, as Maestro asks of a repeat.
func deliverNotice(base string, run *runner.Runner, cb resultCallbackFunc, d mmaestro.Delivery) {
	confirm := func() { run.Delivered(d.Project, d.RunID, d.Path) }
	key := noticeKey(base, d)
	handedNotices.mu.Lock()
	state, seen := handedNotices.m[key]
	if !seen {
		handedNotices.m[key] = noticePending
	}
	handedNotices.mu.Unlock()
	if seen {
		logger.InfoCF("maestro", "Maestro completion notice handed over again; not delivered twice",
			map[string]any{"project": d.Project, "run": d.RunID, "path": d.Path, "confirmed": state == noticeConfirmed})
		if state == noticeConfirmed {
			confirm()
		}
		return
	}

	stored := sync.OnceFunc(func() {
		handedNotices.mu.Lock()
		handedNotices.m[key] = noticeConfirmed
		handedNotices.mu.Unlock()
		confirm()
	})
	t, err := decodeTarget(d.Target)
	if err != nil || cb == nil || d.Result == nil {
		// Nobody can receive it: dropped for good, as a message the agent
		// loop drops is, so Maestro does not keep it.
		reason := "no result"
		if err != nil {
			reason = err.Error()
		} else if cb == nil {
			reason = "no late-result delivery"
		}
		logger.WarnCF("maestro", "Maestro completion notice dropped: it cannot be delivered",
			map[string]any{"project": d.Project, "run": d.RunID, "path": d.Path, "reason": reason})
		stored()
		return
	}
	ctx := tools.WithResultReceipt(context.Background(), stored)
	cb(noticeSender, t.ResultTarget)(ctx, toolkit.ResultFromSpec(d.Result, nil))
}

// dispatcherKey carries the dispatcher a resumed run dispatches through.
type dispatcherKey struct{}

// withDispatcher returns ctx naming d as the dispatcher of the run on it,
// whichever runner of its base directory resumes it (agents sharing a
// workspace share its runs).
func withDispatcher(ctx context.Context, d *swapDispatcher) context.Context {
	return context.WithValue(ctx, dispatcherKey{}, d)
}

// Supervise resumes the Maestro runs interrupted by a restart, once per base
// directory, on one of its runners: every Maestro-enabled agent has one, built
// when its tools are registered. It is the task supervisor's Maestro pass, on
// its schedule and limits: a run is resumed at most global.TaskMaxRestarts
// times, global.TaskRetryDelay after it last started, then given up, and its
// caller is told. A run whose agent is gone, or that was started in a task
// interrupted too (interrupted), is not resumed. Completion notices owed from
// before the restart are delivered again. cb delivers the notices; cfg is the
// current configuration.
func Supervise(cfg *config.Config, cb resultCallbackFunc, interrupted func(agentID, taskID string, since time.Time) bool) {
	type baseRunner struct {
		base string
		run  *runner.Runner
	}
	runners.mu.Lock()
	ids := make([]string, 0, len(runners.byAgent))
	for id := range runners.byAgent {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var list []baseRunner
	seen := map[string]bool{}
	for _, id := range ids {
		e := runners.byAgent[id]
		if seen[e.spec.base] {
			continue
		}
		seen[e.spec.base] = true
		list = append(list, baseRunner{base: e.spec.base, run: e.runner})
	}
	runners.mu.Unlock()

	// Recover calls Attach and the sinks on this goroutine: no lock is held.
	for _, br := range list {
		br.run.Recover(runner.RecoverOptions{
			Resume:      true,
			MaxResumes:  global.TaskMaxRestarts,
			ResumeDelay: global.TaskRetryDelay,
			Attach: func(ri runner.RunInfo) runner.Attachment {
				return attach(cfg, br.base, br.run, cb, interrupted, ri)
			},
		})
	}
}

// attach is RecoverOptions.Attach for run on base: the context and sink of the
// interrupted run ri, rebuilt from its target, or why it is not resumed. It
// reads the configuration and at most one task record.
func attach(cfg *config.Config, base string, run *runner.Runner, cb resultCallbackFunc,
	interrupted func(agentID, taskID string, since time.Time) bool, ri runner.RunInfo,
) runner.Attachment {
	t, err := decodeTarget(ri.Target)
	if err != nil {
		if len(ri.Target) == 0 {
			// Started with no conversation to report to: it is resumed and
			// tells nobody, as it would have.
			return runner.Attachment{}
		}
		return runner.Attachment{Abandon: reasonTargetUnusable}
	}
	switch {
	case cfg == nil || cfg.AgentByID(t.Agent) == nil:
		return runner.Attachment{Abandon: reasonAgentGone}
	case !cfg.AgentHasMaestro(t.Agent):
		return runner.Attachment{Abandon: reasonNoMaestro}
	case t.Parent != "" && interrupted != nil && interrupted(t.Agent, t.Parent, ri.StartedAt):
		return runner.Attachment{Abandon: reasonParentStopped}
	}

	ctx := toolsagents.WithSpawnDepth(context.Background(), t.Depth)
	ctx = tools.WithBilling(ctx, t.Billing)
	ctx = tools.WithOrigin(ctx, t.Origin)
	if d := agentDispatcher(t.Agent); d != nil {
		ctx = withDispatcher(ctx, d)
	}
	return runner.Attachment{
		Ctx: ctx,
		Notify: mmaestro.CompletionSink(ri.Target, func(d mmaestro.Delivery) {
			deliverNotice(base, run, cb, d)
		}),
	}
}

// agentDispatcher is the dispatcher of agentID's runner, nil when it has none.
func agentDispatcher(agentID string) *swapDispatcher {
	runners.mu.Lock()
	defer runners.mu.Unlock()
	for id, e := range runners.byAgent {
		if config.SameAgentID(id, agentID) {
			return e.disp
		}
	}
	return nil
}
