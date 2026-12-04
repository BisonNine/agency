/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agent

import (
	"testing"

	"go.bison9.com/agent/models"
	"go.bison9.com/agent/modelspec"

	"go.bison9.com/agency/config"
)

func TestNewAgentInstance_UsesDefaultsTemperatureAndMaxTokens(t *testing.T) {
	tmpDir := t.TempDir()

	cfg := &config.Config{
		Agents: config.AgentsConfig{
			BaseDir: tmpDir,
			Defaults: config.AgentDefaults{
				Models:            []string{"test-model"},
				MaxTokens:         1234,
				MaxToolIterations: 5,
			},
		},
	}

	configuredTemp := 1.0
	cfg.Agents.Defaults.Temperature = &configuredTemp

	provider := &mockProvider{}
	agent := mustNewAgentInstance(t, nil, &cfg.Agents.Defaults, cfg, provider)

	if agent.MaxTokens != 1234 {
		t.Fatalf("MaxTokens = %d, want %d", agent.MaxTokens, 1234)
	}
	if agent.Temperature == nil || *agent.Temperature != 1.0 {
		t.Fatalf("Temperature = %v, want 1.0", agent.Temperature)
	}
}

func TestNewAgentInstance_DefaultsTemperatureWhenZero(t *testing.T) {
	tmpDir := t.TempDir()

	cfg := &config.Config{
		Agents: config.AgentsConfig{
			BaseDir: tmpDir,
			Defaults: config.AgentDefaults{
				Models:            []string{"test-model"},
				MaxTokens:         1234,
				MaxToolIterations: 5,
			},
		},
	}

	configuredTemp := 0.0
	cfg.Agents.Defaults.Temperature = &configuredTemp

	provider := &mockProvider{}
	agent := mustNewAgentInstance(t, nil, &cfg.Agents.Defaults, cfg, provider)

	if agent.Temperature == nil || *agent.Temperature != 0.0 {
		t.Fatalf("Temperature = %v, want 0.0", agent.Temperature)
	}
}

func TestNewAgentInstance_DefaultsTemperatureWhenUnset(t *testing.T) {
	tmpDir := t.TempDir()

	cfg := &config.Config{
		Agents: config.AgentsConfig{
			BaseDir: tmpDir,
			Defaults: config.AgentDefaults{
				Models:            []string{"test-model"},
				MaxTokens:         1234,
				MaxToolIterations: 5,
			},
		},
	}

	provider := &mockProvider{}
	agent := mustNewAgentInstance(t, nil, &cfg.Agents.Defaults, cfg, provider)

	if agent.Temperature != nil {
		t.Fatalf("Temperature = %v, want nil (the model's own default)", *agent.Temperature)
	}
}

func TestNewAgentInstance_ResolveCandidatesFromModelListAlias(t *testing.T) {
	tests := []struct {
		name         string
		aliasName    string
		modelName    string
		provider     modelspec.Provider
		wantProvider string
		wantModel    string
	}{
		{
			name:      "alias routed through openrouter provider",
			aliasName: "step-3.5-flash",
			modelName: "stepfun/step-3.5-flash:free",
			provider: modelspec.Provider{
				Name: "openrouter", Protocol: "openai-chat",
				BaseURL: "https://openrouter.ai/api/v1", APIKey: "k",
			},
			wantProvider: "openrouter",
			wantModel:    "stepfun/step-3.5-flash:free",
		},
		{
			name:      "alias routed through openai-compatible provider",
			aliasName: "glm-5",
			modelName: "glm-5",
			provider: modelspec.Provider{
				Name: "openai", Protocol: "openai-chat",
				BaseURL: "https://api.z.ai/api/coding/paas/v4", APIKey: "k",
			},
			wantProvider: "openai",
			wantModel:    "glm-5",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := t.TempDir()

			cfg := &config.Config{
				Agents: config.AgentsConfig{
					BaseDir: tmpDir,
					Defaults: config.AgentDefaults{
						Models: []string{tt.aliasName},
					},
				},
				Providers: []modelspec.Provider{tt.provider},
				Models: []modelspec.Model{
					{
						ModelName: tt.aliasName,
						Model:     tt.modelName,
						Provider:  tt.provider.Name,
						Enabled:   true,
					},
				},
			}

			provider := &mockProvider{}
			agent := mustNewAgentInstance(t, nil, &cfg.Agents.Defaults, cfg, provider)
			cat := testCatalog(cfg, nil)
			assignAgentModels(cat, cfg, agent)
			cands := setCandidatesIn(cat, agent.ID, models.Chat)

			if len(cands) != 1 {
				t.Fatalf("len(Candidates) = %d, want 1", len(cands))
			}
			if cands[0].Provider != tt.wantProvider {
				t.Fatalf("candidate provider = %q, want %q", cands[0].Provider, tt.wantProvider)
			}
			if cands[0].Model != tt.wantModel {
				t.Fatalf("candidate model = %q, want %q", cands[0].Model, tt.wantModel)
			}
		})
	}
}

// The routing-default agent (a nil config) has no cognitive memory, so its
// prompt carries no memory guidance; a config agent that leaves cogmem unset
// has memory and is told how to use it.
func TestNewAgentInstance_MemoryGuidanceFollowsTheGivenConfig(t *testing.T) {
	cfg := &config.Config{Agents: config.AgentsConfig{
		BaseDir:  t.TempDir(),
		Defaults: config.AgentDefaults{Models: []string{"test-model"}},
	}}
	provider := &mockProvider{}
	if g := mustNewAgentInstance(t, nil, &cfg.Agents.Defaults, cfg, provider).ContextBuilder.memoryGuidance; g != "" {
		t.Errorf("nil config: memory guidance %q, want none", g)
	}
	alice := &config.AgentConfig{ID: "alice"}
	if g := mustNewAgentInstance(t, alice, &cfg.Agents.Defaults, cfg, provider).ContextBuilder.memoryGuidance; g == "" {
		t.Error("alice (cogmem unset): no memory guidance")
	}
}
