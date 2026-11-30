/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package agent

import (
	"go.bison9.com/agent/spawnllm"

	"go.bison9.com/agency/global"
)

// addTurnUsage folds one successful LLM call's dispatch status into the turn's
// usage accumulator. No-op when the caller did not ask for usage (u == nil).
// The model the provider reports as served is preferred over the requested one,
// so a turn that failed over records the model that actually answered.
func addTurnUsage(u *global.TurnUsage, resp *spawnllm.LLMResponse, provider, requestedModel string) {
	if u == nil || resp == nil {
		return
	}
	model := requestedModel
	st := resp.Status
	if st == nil {
		u.Add(model, provider, 0, 0, 0, 0, 0)
		return
	}
	if st.Model != "" {
		model = st.Model
	}
	cost := 0.0
	if st.CostUSD != nil {
		cost = *st.CostUSD
	}
	u.Add(model, provider, st.InputTokens, st.OutputTokens, st.CacheReadTokens, st.CacheCreationTokens, cost)
}
