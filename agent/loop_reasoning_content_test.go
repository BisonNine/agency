/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agent

import (
	"strings"
	"testing"

	"go.bison9.com/agent/spawnllm"
)

// runReasoningOnlyTurn drives one iteration where the model returns empty content
// but populated reasoning_content (the degenerate "reasoning-only" case that hit
// an agent in production), and returns the user-facing finalContent.
func runReasoningOnlyTurn(t *testing.T, showAsContent bool) string {
	t.Helper()
	tl := newTestAgentLoop(t)
	al, cfg := tl.al, tl.cfg
	cfg.Agents.Defaults.ShowReasoningAsContent = showAsContent

	agentInstance := al.registry.Default()
	if agentInstance == nil {
		t.Fatal("no default agent")
	}
	setTestProvider(agentInstance, &sequenceProvider{
		responses: []*spawnllm.LLMResponse{
			{Content: "", ReasoningContent: "SECRET-THINKING", FinishReason: "stop", Normal: true},
		},
		errors: []error{nil},
	})

	opts := processOptions{
		SessionKey:   "reasoning-gate",
		Channel:      "cli",
		ChatID:       "direct",
		UserMessage:  "go",
		SendResponse: false,
	}
	cm, release := al.getContextManager(agentInstance, opts.SessionKey)
	defer release()

	return runIteration(t, al, agentInstance, []spawnllm.Message{{Role: "user", Content: "go"}}, opts, cm).content
}

// Default (flag off): reasoning_content must never reach the user-facing reply.
func TestReasoningContent_NotShownByDefault(t *testing.T) {
	if got := runReasoningOnlyTurn(t, false); strings.Contains(got, "SECRET-THINKING") {
		t.Fatalf("reasoning leaked into reply with flag off: %q", got)
	}
}

// Opt-in (flag on): preserve the old fallback behavior.
func TestReasoningContent_ShownWhenEnabled(t *testing.T) {
	if got := runReasoningOnlyTurn(t, true); got != "SECRET-THINKING" {
		t.Fatalf("reasoning not used as reply with flag on: %q", got)
	}
}
