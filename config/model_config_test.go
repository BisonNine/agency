/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package config

import (
	"encoding/json"
	"strings"
	"testing"

	"go.bison9.com/agent/modelspec"
)

func TestGetModelConfig_Found(t *testing.T) {
	cfg := &Config{
		Models: []modelspec.Model{
			{ModelName: "test-model", Model: "openai/gpt-4o", Enabled: true},
			{ModelName: "other-model", Model: "anthropic/claude", Enabled: true},
		},
	}

	result, err := cfg.GetModelConfig("test-model")
	if err != nil {
		t.Fatalf("GetModelConfig() error = %v", err)
	}
	if result.Model != "openai/gpt-4o" {
		t.Errorf("Model = %q, want %q", result.Model, "openai/gpt-4o")
	}
}

func TestGetModelConfig_NotFound(t *testing.T) {
	cfg := &Config{
		Models: []modelspec.Model{
			{ModelName: "test-model", Model: "openai/gpt-4o"},
		},
	}

	_, err := cfg.GetModelConfig("nonexistent")
	if err == nil {
		t.Fatal("GetModelConfig() expected error for nonexistent model")
	}
}

func TestGetModelConfig_EmptyList(t *testing.T) {
	cfg := &Config{
		Models: []modelspec.Model{},
	}

	_, err := cfg.GetModelConfig("any-model")
	if err == nil {
		t.Fatal("GetModelConfig() expected error for empty model list")
	}
}

// An older config that repeats a name runs on the first enabled entry with
// it, every time, as the catalogue does.
func TestGetModelConfig_RepeatedNameIsTheFirstEnabled(t *testing.T) {
	cfg := &Config{
		Models: []modelspec.Model{
			{ModelName: "shared", Model: "gpt-4o-off", Enabled: false},
			{ModelName: "shared", Model: "gpt-4o-1", Enabled: true},
			{ModelName: "shared", Model: "gpt-4o-2", Enabled: true},
		},
	}
	for range 5 {
		got, err := cfg.GetModelConfig("shared")
		if err != nil {
			t.Fatalf("GetModelConfig() error = %v", err)
		}
		if got.Model != "gpt-4o-1" {
			t.Fatalf("Model = %q, want gpt-4o-1", got.Model)
		}
	}
}

// The model returned is a copy: changing it leaves the config alone.
func TestGetModelConfig_ReturnsACopy(t *testing.T) {
	cfg := &Config{Models: []modelspec.Model{{ModelName: "m", Model: "gpt-4o", Enabled: true}}}
	got, err := cfg.GetModelConfig("m")
	if err != nil {
		t.Fatal(err)
	}
	got.Model = "changed"
	if cfg.Models[0].Model != "gpt-4o" {
		t.Fatalf("config model = %q, want gpt-4o", cfg.Models[0].Model)
	}
}

func TestSameModelName(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"gpt-4", "gpt-4", true},
		{"gpt-4", " gpt-4 ", true},
		{"gpt-4", "GPT-4", false},
		{"gpt-4", "gpt-4o", false},
	} {
		if got := SameModelName(tc.a, tc.b); got != tc.want {
			t.Errorf("SameModelName(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestModelInUse(t *testing.T) {
	cfg := &Config{Models: []modelspec.Model{
		{ModelName: "a", Enabled: true},
		{ModelName: "b", Enabled: false},
		{ModelName: "b", Enabled: true},
		{ModelName: "c", Enabled: false},
		{ModelName: "c", Enabled: false},
	}}
	for name, want := range map[string]int{"a": 0, "b": 2, "c": 3, "missing": -1} {
		if got := cfg.ModelInUse(name); got != want {
			t.Errorf("ModelInUse(%q) = %d, want %d", name, got, want)
		}
	}
	if !cfg.ModelNameTaken("b", 1) || cfg.ModelNameTaken("a", 0) || !cfg.ModelNameTaken("a", -1) {
		t.Error("ModelNameTaken does not skip the entry given")
	}
}

func TestAgentDefaults_DefaultModelName(t *testing.T) {
	tests := []struct {
		name     string
		defaults AgentDefaults
		wantName string
	}{
		{
			name:     "nil model returns empty",
			defaults: AgentDefaults{},
			wantName: "",
		},
		{
			name:     "model with primary set",
			defaults: AgentDefaults{Models: []string{"gpt4"}},
			wantName: "gpt4",
		},
		{
			name:     "model with primary and fallbacks",
			defaults: AgentDefaults{Models: []string{"gpt4", "claude"}},
			wantName: "gpt4",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.defaults.DefaultModelName(); got != tt.wantName {
				t.Errorf("DefaultModelName() = %q, want %q", got, tt.wantName)
			}
		})
	}
}

func TestAgentDefaults_SetDefaultModel(t *testing.T) {
	t.Run("set model on empty model list", func(t *testing.T) {
		var defaults AgentDefaults
		defaults.SetDefaultModel("gpt4")
		if len(defaults.Models) != 1 {
			t.Fatalf("Models len = %d, want 1", len(defaults.Models))
		}
		if defaults.Models[0] != "gpt4" {
			t.Errorf("Models[0] = %q, want %q", defaults.Models[0], "gpt4")
		}
	})

	t.Run("set model preserves remaining entries", func(t *testing.T) {
		defaults := AgentDefaults{
			Models: []string{"old-model", "fallback1"},
		}
		defaults.SetDefaultModel("new-model")
		if defaults.Models[0] != "new-model" {
			t.Errorf("Models[0] = %q, want %q", defaults.Models[0], "new-model")
		}
		if len(defaults.Models) != 2 || defaults.Models[1] != "fallback1" {
			t.Errorf("Models = %v, want [new-model fallback1]", defaults.Models)
		}
	})
}

func TestFullConfig_JSON_ModelConfig(t *testing.T) {
	// Test complete config with the agent model list
	jsonStr := `{
		"agents": {
			"defaults": {
				"workspace": "~/.agency/workspace",
				"models": ["gpt4", "claude"],
				"max_tokens": 4096
			}
		},
		"models": [
			{
				"model_name": "gpt4",
				"model": "openai/gpt-4o",
				"api_key": "test-key",
				"enabled": true
			}
		]
	}`

	cfg := &Config{}
	if err := json.Unmarshal([]byte(jsonStr), cfg); err != nil {
		t.Fatalf("Unmarshal error: %v", err)
	}

	// Check that DefaultModelName returns correct value
	if got := cfg.Agents.Defaults.DefaultModelName(); got != "gpt4" {
		t.Errorf("DefaultModelName() = %q, want %q", got, "gpt4")
	}

	// Check that GetModelConfig works
	modelCfg, err := cfg.GetModelConfig("gpt4")
	if err != nil {
		t.Fatalf("GetModelConfig error: %v", err)
	}
	if modelCfg.Model != "openai/gpt-4o" {
		t.Errorf("Model = %q, want %q", modelCfg.Model, "openai/gpt-4o")
	}
}

func TestConfig_ValidateModelList(t *testing.T) {
	tests := []struct {
		name    string
		config  *Config
		wantErr bool
		errMsg  string // partial error message to check
	}{
		{
			name: "valid list",
			config: &Config{
				Providers: []modelspec.Provider{
					{Name: "openai", Protocol: "openai-chat", BaseURL: "https://api.openai.com/v1"},
					{Name: "anthropic", Protocol: "anthropic", BaseURL: "https://api.anthropic.com"},
				},
				Models: []modelspec.Model{
					{ModelName: "test1", Model: "gpt-4o", Provider: "openai"},
					{ModelName: "test2", Model: "claude", Provider: "anthropic"},
				},
			},
			wantErr: false,
		},
		{
			name: "invalid entry",
			config: &Config{
				Providers: []modelspec.Provider{
					{Name: "openai", Protocol: "openai-chat", BaseURL: "https://api.openai.com/v1"},
				},
				Models: []modelspec.Model{
					{ModelName: "test1", Model: "gpt-4o", Provider: "openai"},
					{ModelName: "", Model: "claude", Provider: "openai"}, // missing model_name
				},
			},
			wantErr: true,
			errMsg:  "model_name is required",
		},
		{
			name: "unknown provider reference",
			config: &Config{
				Models: []modelspec.Model{
					{ModelName: "test1", Model: "gpt-4o", Provider: "nope"},
				},
			},
			wantErr: true,
			errMsg:  "provider \"nope\" not found",
		},
		{
			name: "empty list",
			config: &Config{
				Models: []modelspec.Model{},
			},
			wantErr: false,
		},
		{
			name: "duplicate model_name",
			config: &Config{
				Providers: []modelspec.Provider{
					{Name: "openai", Protocol: "openai-chat", BaseURL: "https://api.openai.com/v1"},
				},
				Models: []modelspec.Model{
					{ModelName: "gpt-4", Model: "gpt-4o", Provider: "openai"},
					{ModelName: "gpt-4", Model: "gpt-4-turbo", Provider: "openai"},
				},
			},
			wantErr: true,
			errMsg:  `models[1]: duplicate model name "gpt-4": models[0] already has it`,
		},
		{
			name: "duplicate model_name non-adjacent, other provider",
			config: &Config{
				Providers: []modelspec.Provider{
					{Name: "openai", Protocol: "openai-chat", BaseURL: "https://api.openai.com/v1"},
					{Name: "anthropic", Protocol: "anthropic", BaseURL: "https://api.anthropic.com"},
				},
				Models: []modelspec.Model{
					{ModelName: "model-a", Model: "gpt-4o", Provider: "openai"},
					{ModelName: "model-b", Model: "claude", Provider: "anthropic"},
					{ModelName: "model-a", Model: "claude", Provider: "anthropic"},
				},
			},
			wantErr: true,
			errMsg:  `models[2]: duplicate model name "model-a": models[0] already has it`,
		},
		{
			name: "duplicate model_name once trimmed",
			config: &Config{
				Providers: []modelspec.Provider{
					{Name: "openai", Protocol: "openai-chat", BaseURL: "https://api.openai.com/v1"},
				},
				Models: []modelspec.Model{
					{ModelName: "gpt-4", Model: "gpt-4o", Provider: "openai"},
					{ModelName: "gpt-4 ", Model: "gpt-4-turbo", Provider: "openai"},
				},
			},
			wantErr: true,
			errMsg:  `duplicate model name "gpt-4 "`,
		},
		{
			name: "names differing in case are different models",
			config: &Config{
				Providers: []modelspec.Provider{
					{Name: "openai", Protocol: "openai-chat", BaseURL: "https://api.openai.com/v1"},
				},
				Models: []modelspec.Model{
					{ModelName: "gpt-4", Model: "gpt-4o", Provider: "openai"},
					{ModelName: "GPT-4", Model: "gpt-4-turbo", Provider: "openai"},
				},
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.ValidateModels()
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateModels() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && tt.errMsg != "" {
				if !strings.Contains(err.Error(), tt.errMsg) {
					t.Errorf("ValidateModels() error = %v, want error containing %q", err, tt.errMsg)
				}
			}
		})
	}
}
