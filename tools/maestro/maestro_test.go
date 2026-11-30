/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package maestro

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"go.bison9.com/agent/toolspec"
	mllm "go.bison9.com/maestro/llm"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/global"
	"go.bison9.com/agency/tools"
	toolsagents "go.bison9.com/agency/tools/agents"
)

type fakeRunner struct {
	out     string
	gotTask string
}

func (f *fakeRunner) RunSync(_ context.Context, task, _ string) (*global.SyncResult, error) {
	f.gotTask = task
	return &global.SyncResult{Content: f.out}, nil
}

// TestProvider_NoSyncRunner_DisablesTools: without a sub-agent runner the suite
// is withheld rather than registered against Maestro's empty LLM config.
func TestProvider_NoSyncRunner_DisablesTools(t *testing.T) {
	tmp := t.TempDir()
	cfg := &config.Config{Agents: config.AgentsConfig{List: []config.AgentConfig{{ID: "alice", Maestro: &config.MaestroConfig{Enabled: true}}}}}
	var typedNil *toolsagents.Spawner
	for name, spawn := range map[string]any{"nil": nil, "not-a-runner": struct{}{}, "typed-nil": typedNil} {
		defs := GlobalProvider.RegisterTools(toolspec.Deps{
			Cfg:     cfg,
			AgentID: "alice",
			Host:    tools.ToolDeps{Workspace: filepath.Join(tmp, name)},
			Spawn:   spawn,
		})
		if defs != nil {
			t.Errorf("Spawn=%s: got %d tools, want none (no SyncRunner)", name, len(defs))
		}
		// Refusing early means nothing was created for the agent.
		if _, err := os.Stat(filepath.Join(tmp, name, "maestro")); !os.IsNotExist(err) {
			t.Errorf("Spawn=%s: maestro dir was created for a refused registration", name)
		}
	}
}

func TestProvider_GatingAndDispatch(t *testing.T) {
	tmp := t.TempDir()
	cfg := &config.Config{Agents: config.AgentsConfig{List: []config.AgentConfig{
		{ID: "alice", Maestro: &config.MaestroConfig{Enabled: true}},
		{ID: "bob"}, // maestro off
	}}}
	fr := &fakeRunner{out: "the answer"}

	register := func(agentID string) []toolspec.ToolDefinition {
		return GlobalProvider.RegisterTools(toolspec.Deps{
			Cfg:     cfg,
			AgentID: agentID,
			Host:    tools.ToolDeps{Workspace: filepath.Join(tmp, agentID)},
			Spawn:   fr,
		})
	}

	// Enabled agent gets the whole suite. Maestro is available to sub-agents too
	// (a worker may run its own taskset), so no tool is marked PrimaryOnly —
	// recursion is bounded by MaxSpawnDepth in the Spawner instead.
	defs := register("alice")
	if len(defs) == 0 {
		t.Fatal("alice (maestro on) should get the maestro tool suite")
	}
	for _, d := range defs {
		if d.PrimaryOnly {
			t.Errorf("maestro tool %q must NOT be PrimaryOnly (sub-agents may use maestro)", d.Name)
		}
	}
	// The LLM-management tools are dropped when host-dispatched.
	for _, d := range defs {
		if d.Name == "llm_list" || d.Name == "llm_dispatch" || d.Name == "llm_test" {
			t.Errorf("host-dispatched maestro must not expose %q", d.Name)
		}
	}

	// Disabled agent gets nothing.
	if got := register("bob"); got != nil {
		t.Errorf("bob (maestro off) should get no tools, got %d", len(got))
	}

	// The dispatcher runs the task prompt through the host runner and maps it back.
	d := &dispatcher{run: fr}
	res, err := d.Dispatch(context.Background(), &mllm.DispatchRequest{Prompt: "audit control X"})
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if !res.Success || res.Text != "the answer" {
		t.Errorf("dispatch result = %+v, want success with text 'the answer'", res)
	}
	if fr.gotTask != "audit control X" {
		t.Errorf("runner received task %q, want 'audit control X'", fr.gotTask)
	}
}
