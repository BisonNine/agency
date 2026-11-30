/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"go.bison9.com/agent/spawnllm"

	"go.bison9.com/agency/logger"
)

// runReasoningIterationOnce drives one runLLMIteration with a direct-answer
// response that carries reasoning text, then returns the captured log buffer.
func runReasoningIterationOnce(t *testing.T, reasoning string) string {
	t.Helper()

	var buf safeBufLoop
	restore := logger.RedirectForTest(&buf)
	defer restore()

	al := newTestAgentLoop(t).al

	agentInstance := al.registry.Default()
	if agentInstance == nil {
		t.Fatal("no default agent")
	}
	setTestProvider(agentInstance, &sequenceProvider{
		responses: []*spawnllm.LLMResponse{
			{Content: "the answer", Reasoning: reasoning},
		},
		errors: []error{nil},
	})

	messages := []spawnllm.Message{{Role: "user", Content: "go"}}
	opts := processOptions{
		SessionKey:   "reasoning-loop",
		Channel:      "cli",
		ChatID:       "direct",
		UserMessage:  "go",
		SendResponse: false,
	}

	cm, releaseCM := al.getContextManager(agentInstance, opts.SessionKey)
	defer releaseCM()

	if _, err := al.runLLMIteration(context.Background(), agentInstance, messages, opts, cm, nil); err != nil {
		t.Fatalf("runLLMIteration: %v", err)
	}

	return buf.String()
}

// findLLMResponseLine pulls the DBG "LLM response" line out of a captured
// zerolog stream.
func findLLMResponseLine(out string) string {
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		var ev map[string]any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		if msg, ok := ev["message"].(string); ok && msg == "LLM response" {
			return line
		}
	}
	return ""
}

// TestRunLLMIteration_LLMResponse_SuppressesReasoningByDefault verifies that
// the DBG "LLM response" line at loop.go logs only reasoning_chars and not the
// reasoning text itself when log_message_content is off (the default).
//
// Mutation evidence: drop the GetLogMessageContent() gate and always set
// respFields["reasoning"] and this test fails on the 'leaked' assertion.
func TestRunLLMIteration_LLMResponse_SuppressesReasoningByDefault(t *testing.T) {
	logger.SetLogMessageContent(false)
	secret := "step one is to consult the secret weather oracle"
	out := runReasoningIterationOnce(t, secret)

	line := findLLMResponseLine(out)
	if line == "" {
		t.Fatalf("expected DBG 'LLM response' line in output: %s", out)
	}
	if strings.Contains(line, secret) {
		t.Fatalf("reasoning text leaked into 'LLM response' log line: %s", line)
	}
	if !strings.Contains(line, "reasoning_chars") {
		t.Errorf("'LLM response' line missing reasoning_chars summary: %s", line)
	}
}

// TestRunLLMIteration_LLMResponse_IncludesReasoningWhenEnabled verifies that
// enabling log_message_content restores the full reasoning text for operators
// who opt in.
func TestRunLLMIteration_LLMResponse_IncludesReasoningWhenEnabled(t *testing.T) {
	logger.SetLogMessageContent(true)
	defer logger.SetLogMessageContent(false)

	secret := "step one is to consult the secret weather oracle"
	out := runReasoningIterationOnce(t, secret)

	line := findLLMResponseLine(out)
	if line == "" {
		t.Fatalf("expected DBG 'LLM response' line in output: %s", out)
	}
	if !strings.Contains(line, secret) {
		t.Errorf("reasoning text should appear when log_message_content is on: %s", line)
	}
}
