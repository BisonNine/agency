/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agent

import (
	"context"
	"strings"
	"testing"

	"go.bison9.com/agent/spawnllm"
)

// TestLoopProtection_BreaksOnRepeatedToolCall verifies the agent loop aborts when
// the model requests the identical tool-call batch on consecutive iterations
// (the degenerate memory-rewrite loop that hit an agent in production).
func TestLoopProtection_BreaksOnRepeatedToolCall(t *testing.T) {
	al := newTestAgentLoop(t).al

	agentInstance := al.registry.Default()
	if agentInstance == nil {
		t.Fatal("no default agent")
	}
	agentInstance.Tools.Register(&noopWriteFile{})
	if agentInstance.Config != nil {
		agentInstance.Config.Tools = []string{"*"}
	}

	mkResp := func() *spawnllm.LLMResponse {
		return &spawnllm.LLMResponse{
			ToolCalls: []spawnllm.ToolCall{{
				ID: "tc", Type: "function", Name: "file_write",
				Function: &spawnllm.FunctionCall{
					Name:      "file_write",
					Arguments: `{"path":"files/x.txt","content":"same"}`,
				},
			}},
		}
	}
	// Same tool call far more times than the breaker threshold.
	resps := make([]*spawnllm.LLMResponse, 8)
	errs := make([]error, 8)
	for i := range resps {
		resps[i] = mkResp()
	}
	setTestProvider(agentInstance, &sequenceProvider{responses: resps, errors: errs})

	opts := processOptions{
		SessionKey:   "loopguard",
		Channel:      "cli",
		ChatID:       "direct",
		UserMessage:  "go",
		SendResponse: false,
	}
	cm, release := al.getContextManager(agentInstance, opts.SessionKey)
	defer release()

	reply, err := al.runLLMIteration(
		context.Background(), agentInstance,
		[]spawnllm.Message{{Role: "user", Content: "go"}}, opts, cm, nil,
	)
	finalContent, finishReason, iteration := reply.content, reply.finishReason, reply.iterations
	if err != nil {
		t.Fatalf("runLLMIteration: %v", err)
	}
	if finishReason != "loop_detected" {
		t.Fatalf("finishReason = %q, want loop_detected", finishReason)
	}
	// Abort message names the repeated tool and that it's a loop.
	if !strings.Contains(finalContent, "file_write") || !strings.Contains(finalContent, "avoid a loop") {
		t.Fatalf("finalContent = %q", finalContent)
	}
	// Must have broken well before MaxIterations (at the 4th identical batch).
	if iteration >= agentInstance.MaxIterations {
		t.Fatalf("did not break early: iteration=%d max=%d", iteration, agentInstance.MaxIterations)
	}
	// Before aborting, the model is steered: a later dispatch must carry the
	// generic "exact same tool call N times" guidance so it can self-correct.
	sp, ok := testProvider(agentInstance).(*sequenceProvider)
	if !ok {
		t.Fatalf("provider is %T, want *sequenceProvider", testProvider(agentInstance))
	}
	var steer string
	for _, m := range sp.lastMessages {
		if strings.Contains(m.Content, "exact same tool call") {
			steer = m.Content
		}
	}
	if steer == "" {
		t.Fatal("expected a steering message injected before the loop abort")
	}
	// The repeated tool here is file_write (not file_edit), so the steering must
	// be the generic one — no file_edit/old_text wording leaking in.
	if strings.Contains(steer, "old_text") || strings.Contains(steer, "file_edit specifically") {
		t.Fatalf("non-file_edit loop got file-specific steering text: %q", steer)
	}
}
