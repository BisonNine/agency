/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package model

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.bison9.com/agent/modelspec"

	"go.bison9.com/agency/config"
)

var configPath = ""

func initTest(t *testing.T) {
	t.Helper()
	tmpDir := t.TempDir()
	configPath = filepath.Join(tmpDir, "config.json")
	t.Setenv("AGENCY_HOME", tmpDir)
}

// openaiProvider returns a credentialed openai provider for use in test configs.
func openaiProvider() modelspec.Provider {
	return modelspec.Provider{
		Name:     "openai",
		Protocol: "openai-chat",
		BaseURL:  "https://api.openai.com/v1",
		APIKey:   "test",
	}
}

// anthropicProvider returns a credentialed anthropic provider for use in test configs.
func anthropicProvider() modelspec.Provider {
	return modelspec.Provider{
		Name:     "anthropic",
		Protocol: "anthropic",
		BaseURL:  "https://api.anthropic.com/v1",
		APIKey:   "test",
	}
}

// captureStdout captures stdout during the execution of fn and returns the captured output
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("Pipe: %v", err)
	}
	os.Stdout = w

	fn()

	if closeErr := w.Close(); closeErr != nil {
		t.Fatalf("close pipe: %v", closeErr)
	}
	os.Stdout = oldStdout

	var buf bytes.Buffer
	if _, copyErr := io.Copy(&buf, r); copyErr != nil {
		t.Fatalf("read pipe: %v", copyErr)
	}
	return buf.String()
}

func TestNewModelCommand(t *testing.T) {
	cmd := NewModelCommand()

	require.NotNil(t, cmd)

	assert.Equal(t, "model [model_name]", cmd.Use)
	assert.Equal(t, "Show or change the default model", cmd.Short)

	assert.Len(t, cmd.Aliases, 0)

	assert.False(t, cmd.HasFlags())

	assert.Nil(t, cmd.Run)
	assert.NotNil(t, cmd.RunE)

	assert.Nil(t, cmd.PersistentPreRunE)
	assert.Nil(t, cmd.PersistentPreRun)
	assert.Nil(t, cmd.PersistentPostRun)
}

func TestShowCurrentModel_WithDefaultModel(t *testing.T) {
	cfg := &config.Config{
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Models: []string{"gpt-4"},
			},
		},
		Providers: []modelspec.Provider{openaiProvider(), anthropicProvider()},
		Models: []modelspec.Model{
			{ModelName: "gpt-4", Model: "gpt-4", Provider: "openai", Enabled: true},
			{ModelName: "claude-3", Model: "claude-3", Provider: "anthropic", Enabled: true},
		},
	}

	output := captureStdout(t, func() {
		showCurrentModel(cfg)
	})

	assert.Contains(t, output, "Current default model: gpt-4")
	assert.Contains(t, output, "Available models in your config:")
	assert.Contains(t, output, "gpt-4")
	assert.Contains(t, output, "claude-3")
}

func TestShowCurrentModel_NoDefaultModel(t *testing.T) {
	cfg := &config.Config{
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{},
		},
		Providers: []modelspec.Provider{openaiProvider()},
		Models: []modelspec.Model{
			{ModelName: "gpt-4", Model: "gpt-4", Provider: "openai", Enabled: true},
		},
	}

	output := captureStdout(t, func() {
		showCurrentModel(cfg)
	})

	assert.Contains(t, output, "No default model is currently set.")
	assert.Contains(t, output, "Available models in your config:")
}

func TestShowCurrentModel_WithModelConfig(t *testing.T) {
	cfg := &config.Config{
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Models: []string{"my-model"},
			},
		},
		Models: []modelspec.Model{},
	}

	output := captureStdout(t, func() {
		showCurrentModel(cfg)
	})

	assert.Contains(t, output, "Current default model: my-model")
}

func TestListAvailableModels_Empty(t *testing.T) {
	cfg := &config.Config{
		Models: []modelspec.Model{},
	}

	output := captureStdout(t, func() {
		listAvailableModels(cfg)
	})

	assert.Contains(t, output, "No models configured in models")
}

func TestListAvailableModels_WithModels(t *testing.T) {
	cfg := &config.Config{
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Models: []string{"gpt-4"},
			},
		},
		Providers: []modelspec.Provider{
			openaiProvider(),
			anthropicProvider(),
			// Provider without credentials: models referencing it are skipped.
			{Name: "nokey", Protocol: "openai-chat", BaseURL: "https://api.example.com/v1"},
		},
		Models: []modelspec.Model{
			{ModelName: "gpt-4", Model: "gpt-4", Provider: "openai", Enabled: true},
			{ModelName: "claude-3", Model: "claude-3", Provider: "anthropic", Enabled: true},
			{ModelName: "no-key-model", Model: "test", Provider: "nokey", Enabled: true},
		},
	}

	output := captureStdout(t, func() {
		listAvailableModels(cfg)
	})

	assert.NotEmpty(t, output)
	assert.Contains(t, output, "> - gpt-4 (gpt-4 via openai)")
	assert.Contains(t, output, "claude-3 (claude-3 via anthropic)")
	assert.NotContains(t, output, "no-key-model")
}

func TestSetDefaultModel_ValidModel(t *testing.T) {
	initTest(t)

	cfg := &config.Config{
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Models: []string{"old-model"},
			},
		},
		Providers: []modelspec.Provider{openaiProvider()},
		Models: []modelspec.Model{
			{ModelName: "new-model", Model: "new-model", Provider: "openai", Enabled: true},
			{ModelName: "old-model", Model: "old-model", Provider: "openai", Enabled: true},
		},
	}

	output := captureStdout(t, func() {
		err := setDefaultModel(configPath, cfg, "new-model")
		assert.NoError(t, err)
	})

	assert.Contains(t, output, "Default model changed from 'old-model' to 'new-model'")

	// Verify config was updated
	updatedCfg, err := config.LoadConfig(configPath)
	require.NoError(t, err)
	assert.Equal(t, "new-model", updatedCfg.Agents.Defaults.DefaultModelName())
}

func TestSetDefaultModel_InvalidModel(t *testing.T) {
	initTest(t)

	cfg := &config.Config{
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Models: []string{"existing-model"},
			},
		},
		Providers: []modelspec.Provider{openaiProvider()},
		Models: []modelspec.Model{
			{ModelName: "existing-model", Model: "existing", Provider: "openai", Enabled: true},
		},
	}

	assert.Error(t, setDefaultModel(configPath, cfg, "nonexistent-model"))
}

func TestSetDefaultModel_DisabledModel(t *testing.T) {
	initTest(t)

	cfg := &config.Config{
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Models: []string{"existing-model"},
			},
		},
		Providers: []modelspec.Provider{openaiProvider()},
		Models: []modelspec.Model{
			{ModelName: "existing-model", Model: "existing", Provider: "openai", Enabled: true},
			{ModelName: "disabled-model", Model: "disabled", Provider: "openai", Enabled: false},
		},
	}

	assert.Error(t, setDefaultModel(configPath, cfg, "disabled-model"))
}

func TestSetDefaultModel_SaveConfigError(t *testing.T) {
	// Use an invalid path to trigger save error
	invalidPath := "/nonexistent/directory/config.json"

	cfg := &config.Config{
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Models: []string{"old-model"},
			},
		},
		Providers: []modelspec.Provider{openaiProvider()},
		Models: []modelspec.Model{
			{ModelName: "new-model", Model: "new-model", Provider: "openai", Enabled: true},
		},
	}

	err := setDefaultModel(invalidPath, cfg, "new-model")

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to save config")
}

func TestFormatModelName(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"empty string", "", "(none)"},
		{"simple model", "gpt-4", "gpt-4"},
		{"model with version", "claude-sonnet-4.6", "claude-sonnet-4.6"},
		{"model with spaces", "my model", "my model"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := formatModelName(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestModelCommandExecution_Show(t *testing.T) {
	initTest(t)

	// Create a test config
	cfg := &config.Config{
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Models: []string{"test-model"},
			},
		},
		Providers: []modelspec.Provider{openaiProvider()},
		Models: []modelspec.Model{
			{ModelName: "test-model", Model: "test", Provider: "openai", Enabled: true},
		},
	}

	err := config.SaveConfig(configPath, cfg)
	require.NoError(t, err)

	cmd := NewModelCommand()

	output := captureStdout(t, func() {
		err = cmd.RunE(cmd, []string{})
		assert.NoError(t, err)
	})

	assert.Contains(t, output, "Current default model: test-model")
}

func TestModelCommandExecution_Set(t *testing.T) {
	initTest(t)

	cfg := &config.Config{
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Models: []string{"old-model"},
			},
		},
		Providers: []modelspec.Provider{openaiProvider()},
		Models: []modelspec.Model{
			{ModelName: "old-model", Model: "old", Provider: "openai", Enabled: true},
			{ModelName: "new-model", Model: "new", Provider: "openai", Enabled: true},
		},
	}

	err := config.SaveConfig(configPath, cfg)
	require.NoError(t, err)

	cmd := NewModelCommand()

	output := captureStdout(t, func() {
		err = cmd.RunE(cmd, []string{"new-model"})
		assert.NoError(t, err)
	})

	assert.Contains(t, output, "Default model changed from 'old-model' to 'new-model'")
}

func TestModelCommandExecution_TooManyArgs(t *testing.T) {
	cmd := NewModelCommand()

	err := cmd.RunE(cmd, []string{"model1", "model2"})

	assert.Error(t, err)
}

func TestListAvailableModels_MarkerLogic(t *testing.T) {
	cfg := &config.Config{
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Models: []string{"middle-model"},
			},
		},
		Providers: []modelspec.Provider{openaiProvider()},
		Models: []modelspec.Model{
			{ModelName: "first-model", Model: "first", Provider: "openai", Enabled: true},
			{ModelName: "middle-model", Model: "middle", Provider: "openai", Enabled: true},
			{ModelName: "last-model", Model: "last", Provider: "openai", Enabled: true},
		},
	}

	output := captureStdout(t, func() {
		listAvailableModels(cfg)
	})

	assert.Contains(t, output, "  - first-model (first via openai)")
	assert.Contains(t, output, "> - middle-model (middle via openai)")
	assert.Contains(t, output, "  - last-model (last via openai)")
}

func TestListAvailableModels_SkipsDisabled(t *testing.T) {
	cfg := &config.Config{
		Providers: []modelspec.Provider{openaiProvider()},
		Models: []modelspec.Model{
			{ModelName: "alice", Model: "gpt-4", Provider: "openai", Enabled: true},
			{ModelName: "bob", Model: "gpt-4", Provider: "openai"},
		},
	}
	output := captureStdout(t, func() { listAvailableModels(cfg) })
	assert.Contains(t, output, "- alice (gpt-4 via openai)")
	assert.NotContains(t, output, "bob")
}

func TestModelCommandExecution_BadConfig(t *testing.T) {
	initTest(t)
	if err := os.WriteFile(configPath, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := NewModelCommand()
	cmd.SetArgs(nil)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	err := cmd.Execute()
	if err == nil || !strings.HasPrefix(err.Error(), "failed to load config: ") {
		t.Errorf("err = %v, want a config load error", err)
	}
}
