/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package api

import (
	"path/filepath"
	"testing"

	"go.bison9.com/agent/modelspec"

	"go.bison9.com/agency/config"
)

// setupTestEnv creates an isolated HOME/AGENCY_HOME with a minimal valid config
// (one openai api-key provider + model + default agent) and returns the config
// path plus a cleanup func. Shared by the API handler tests.
func setupTestEnv(t *testing.T) string {
	t.Helper()

	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("AGENCY_HOME", filepath.Join(tmp, ".agency"))

	cfg := config.DefaultConfig()
	cfg.Providers = []modelspec.Provider{{
		Name:     "openai",
		Protocol: "openai-chat",
		BaseURL:  "https://api.openai.com/v1",
		APIKey:   "sk-default",
	}}
	cfg.Models = []modelspec.Model{{
		ModelName: "custom-default",
		Model:     "gpt-4o",
		Provider:  "openai",
		Enabled:   true,
	}}
	// Replace the whole default chain: SetDefaultModel would keep the
	// template's trailing "Codex CLI", which this fixture does not define.
	cfg.Agents.Defaults.Models = []string{"custom-default"}
	cfg.Agents.List = []config.AgentConfig{{
		ID:      "main",
		Name:    "Main",
		Default: true,
	}}

	configPath := filepath.Join(tmp, "config.json")
	if err := config.SaveConfig(configPath, cfg); err != nil {
		t.Fatalf("SaveConfig error: %v", err)
	}

	return configPath
}
