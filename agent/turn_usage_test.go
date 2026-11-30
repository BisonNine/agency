/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package agent

import (
	"testing"

	"go.bison9.com/agent/spawnllm"

	"go.bison9.com/agency/global"
)

func TestAddTurnUsage_NilTargetOrResponse(t *testing.T) {
	// Must not panic when the caller did not ask for usage or the call failed.
	addTurnUsage(nil, &spawnllm.LLMResponse{}, "anthropic", "m")
	var u global.TurnUsage
	addTurnUsage(&u, nil, "anthropic", "m")
	if u != (global.TurnUsage{}) {
		t.Fatalf("nil response must not change usage, got %+v", u)
	}
}

func TestAddTurnUsage_AccumulatesAcrossIterations(t *testing.T) {
	var u global.TurnUsage
	addTurnUsage(&u, &spawnllm.LLMResponse{Status: &spawnllm.DispatchStatus{
		Model: "claude-a", InputTokens: 100, OutputTokens: 10, CacheReadTokens: 5, CacheCreationTokens: 2, CostUSD: new(0.01),
	}}, "anthropic", "requested")
	addTurnUsage(&u, &spawnllm.LLMResponse{Status: &spawnllm.DispatchStatus{
		Model: "claude-a", InputTokens: 200, OutputTokens: 20, CacheReadTokens: 1, CacheCreationTokens: 0, CostUSD: new(0.02),
	}}, "anthropic", "requested")
	// A call whose provider returned no cost adds its tokens and nothing to the cost.
	addTurnUsage(&u, &spawnllm.LLMResponse{Status: &spawnllm.DispatchStatus{
		Model: "claude-a", InputTokens: 50, OutputTokens: 5,
	}}, "anthropic", "requested")

	want := global.TurnUsage{
		Model: "claude-a", Provider: "anthropic",
		InputTokens: 350, OutputTokens: 35, CacheReadTokens: 6, CacheCreationTokens: 2, CostUSD: 0.03,
	}
	if u.Model != want.Model || u.Provider != want.Provider || u.InputTokens != want.InputTokens ||
		u.OutputTokens != want.OutputTokens || u.CacheReadTokens != want.CacheReadTokens ||
		u.CacheCreationTokens != want.CacheCreationTokens || u.CostUSD < 0.0299 || u.CostUSD > 0.0301 {
		t.Fatalf("usage = %+v, want %+v", u, want)
	}
}

func TestAddTurnUsage_ServedModelWinsOverRequested(t *testing.T) {
	var u global.TurnUsage
	// A provider that reports no status still records the requested model.
	addTurnUsage(&u, &spawnllm.LLMResponse{}, "openai", "gpt-req")
	if u.Model != "gpt-req" || u.Provider != "openai" {
		t.Fatalf("without status: model/provider = %q/%q, want gpt-req/openai", u.Model, u.Provider)
	}
	// A later call that reports the served model overrides it (failover case).
	addTurnUsage(&u, &spawnllm.LLMResponse{Status: &spawnllm.DispatchStatus{Model: "gpt-served"}}, "openai", "gpt-req")
	if u.Model != "gpt-served" {
		t.Fatalf("served model must win, got %q", u.Model)
	}
}
