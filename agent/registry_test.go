/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agent

import (
	"context"
	"os"
	osuser "os/user"
	"path/filepath"
	"testing"

	"go.bison9.com/agent/accounting"
	"go.bison9.com/agent/spawnllm"

	"go.bison9.com/agency/config"
)

type mockRegistryProvider struct{}

func (m *mockRegistryProvider) Chat(
	ctx context.Context, _ accounting.Identity,
	messages []spawnllm.Message,
	tools []spawnllm.ToolDefinition,
	model string,
	options map[string]any,
) (*spawnllm.LLMResponse, error) {
	return &spawnllm.LLMResponse{Content: "mock", FinishReason: "stop"}, nil
}

func (m *mockRegistryProvider) GetDefaultModel() string {
	return "mock-model"
}

// testRegistryBaseDir is the agents directory the registry tests write to:
// /tmp/<user>-agency-test-registry, so two accounts on one machine never share
// (and cannot lock each other out of) the same directory.
func testRegistryBaseDir() string {
	user := os.Getenv("USER")
	if user == "" {
		if u, err := osuser.Current(); err == nil {
			user = u.Username
		}
	}
	if user == "" {
		user = "unknown"
	}
	return filepath.Join(os.TempDir(), user+"-agency-test-registry")
}

func testCfg(agents []config.AgentConfig) *config.Config {
	return &config.Config{
		Agents: config.AgentsConfig{
			BaseDir: testRegistryBaseDir(),
			Defaults: config.AgentDefaults{
				Models:            []string{"gpt-4"},
				MaxTokens:         8192,
				MaxToolIterations: 10,
			},
			List: agents,
		},
	}
}

func TestNewAgentRegistry_EmptyList(t *testing.T) {
	cfg := testCfg(nil)
	registry := mustNewAgentRegistry(t, cfg, &mockRegistryProvider{})

	ids := registry.List()
	if len(ids) != 0 {
		t.Errorf("expected empty registry with no agents configured, got %v", ids)
	}
}

func TestNewAgentRegistry_ExplicitAgents(t *testing.T) {
	cfg := testCfg([]config.AgentConfig{
		{ID: "sales", Default: true, Name: "Sales Bot"},
		{ID: "support", Name: "Support Bot"},
	})
	registry := mustNewAgentRegistry(t, cfg, &mockRegistryProvider{})

	ids := registry.List()
	if len(ids) != 2 {
		t.Fatalf("expected 2 agents, got %d: %v", len(ids), ids)
	}

	sales, ok := registry.Get("sales")
	if !ok || sales == nil {
		t.Fatal("expected to find 'sales' agent")
	}
	if sales.Name != "Sales Bot" {
		t.Errorf("sales.Name = %q, want 'Sales Bot'", sales.Name)
	}

	support, ok := registry.Get("support")
	if !ok || support == nil {
		t.Fatal("expected to find 'support' agent")
	}
}

func TestAgentRegistry_GetAgent_Normalize(t *testing.T) {
	cfg := testCfg([]config.AgentConfig{
		{ID: "my-agent", Default: true},
	})
	registry := mustNewAgentRegistry(t, cfg, &mockRegistryProvider{})

	agent, ok := registry.Get("My-Agent")
	if !ok || agent == nil {
		t.Fatal("expected to find agent with normalized ID")
	}
	if agent.ID != "my-agent" {
		t.Errorf("agent.ID = %q, want 'my-agent'", agent.ID)
	}
}

func TestAgentRegistry_GetDefaultAgent(t *testing.T) {
	cfg := testCfg([]config.AgentConfig{
		{ID: "alpha"},
		{ID: "beta", Default: true},
	})
	registry := mustNewAgentRegistry(t, cfg, &mockRegistryProvider{})

	// GetDefaultAgent first checks for "main", then returns any
	agent := registry.Default()
	if agent == nil {
		t.Fatal("expected a default agent")
	}
}

func TestAgentRegistry_CanSpawnSubagent(t *testing.T) {
	cfg := testCfg([]config.AgentConfig{
		{
			ID:      "parent",
			Default: true,
			Subagents: &config.SubagentsConfig{
				AllowAgents: []string{"child1", "child2"},
			},
		},
		{ID: "child1"},
		{ID: "child2"},
		{ID: "restricted"},
	})
	registry := mustNewAgentRegistry(t, cfg, &mockRegistryProvider{})

	if !canSpawnSubagent(registry, "parent", "child1") {
		t.Error("expected parent to be allowed to spawn child1")
	}
	if !canSpawnSubagent(registry, "parent", "child2") {
		t.Error("expected parent to be allowed to spawn child2")
	}
	if canSpawnSubagent(registry, "parent", "restricted") {
		t.Error("expected parent to NOT be allowed to spawn restricted")
	}
	if canSpawnSubagent(registry, "child1", "child2") {
		t.Error("expected child1 to NOT be allowed to spawn (no subagents config)")
	}
}

func TestAgentRegistry_CanSpawnSubagent_Wildcard(t *testing.T) {
	cfg := testCfg([]config.AgentConfig{
		{
			ID:      "admin",
			Default: true,
			Subagents: &config.SubagentsConfig{
				AllowAgents: []string{"*"},
			},
		},
		{ID: "any-agent"},
	})
	registry := mustNewAgentRegistry(t, cfg, &mockRegistryProvider{})

	if !canSpawnSubagent(registry, "admin", "any-agent") {
		t.Error("expected wildcard to allow spawning any agent")
	}
	if !canSpawnSubagent(registry, "admin", "nonexistent") {
		t.Error("expected wildcard to allow spawning even nonexistent agents")
	}
}

func TestAgentInstance_Model(t *testing.T) {
	cfg := testCfg([]config.AgentConfig{
		{ID: "custom", Default: true, Models: []string{"claude-opus"}},
	})
	registry := mustNewAgentRegistry(t, cfg, &mockRegistryProvider{})

	agent, _ := registry.Get("custom")
	if agent.Model != "claude-opus" {
		t.Errorf("agent.Model = %q, want 'claude-opus'", agent.Model)
	}
}

func TestAgentInstance_FallbackInheritance(t *testing.T) {
	cfg := testCfg([]config.AgentConfig{
		{ID: "inherit", Default: true},
	})
	cfg.Agents.Defaults.Models = []string{
		cfg.Agents.Defaults.DefaultModelName(),
		"openai/gpt-4o-mini",
		"anthropic/haiku",
	}
	registry := mustNewAgentRegistry(t, cfg, &mockRegistryProvider{})

	agent, _ := registry.Get("inherit")
	if len(agent.Fallbacks) != 2 {
		t.Errorf("expected 2 fallbacks inherited from defaults, got %d", len(agent.Fallbacks))
	}
}

func TestAgentInstance_FallbackSingleModel(t *testing.T) {
	// A single-element agent model list yields no fallbacks, regardless of
	// what the defaults specify.
	cfg := testCfg([]config.AgentConfig{
		{ID: "no-fallback", Default: true, Models: []string{"gpt-4"}},
	})
	cfg.Agents.Defaults.Models = []string{
		cfg.Agents.Defaults.DefaultModelName(),
		"should-not-inherit",
	}
	registry := mustNewAgentRegistry(t, cfg, &mockRegistryProvider{})

	agent, _ := registry.Get("no-fallback")
	if len(agent.Fallbacks) != 0 {
		t.Errorf("expected 0 fallbacks (single model), got %d: %v", len(agent.Fallbacks), agent.Fallbacks)
	}
}
