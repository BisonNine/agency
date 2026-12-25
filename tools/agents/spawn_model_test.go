/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agents

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"go.bison9.com/agent/models"
	"go.bison9.com/agent/modelspec"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/global"
)

func candList() []models.Candidate {
	return []models.Candidate{
		{Provider: "p", Model: "flash-wire", Name: "Flash"},
		{Provider: "p", Model: "pro-wire", Name: "Pro"},
	}
}

func TestMatchAndPromoteCandidate(t *testing.T) {
	c := candList()
	// Match by alias (case-insensitive).
	if m, ok := MatchCandidate(c, "pro"); !ok || m.Model != "pro-wire" {
		t.Fatalf("alias match failed: %+v ok=%v", m, ok)
	}
	// The provider's API model string is not a model's name: no match.
	for _, in := range []string{"flash-wire", "PRO-WIRE", ` "pro-wire" `} {
		if m, ok := MatchCandidate(c, in); ok {
			t.Fatalf("API model string %q matched %+v", in, m)
		}
	}
	// No match.
	if _, ok := MatchCandidate(c, "gpt-9"); ok {
		t.Fatal("unexpected match for unknown model")
	}
	// Tolerant of surrounding quotes and extra whitespace.
	for _, in := range []string{` "Pro" `, "'pro'", "`Pro`", "  pro  ", "“Pro”"} {
		if m, ok := MatchCandidate(c, in); !ok || m.Model != "pro-wire" {
			t.Fatalf("normalized match failed for %q: %+v ok=%v", in, m, ok)
		}
	}
	// Blank never matches.
	if _, ok := MatchCandidate(c, "   "); ok {
		t.Fatal("blank model should not match")
	}
}

func TestSpawner_InvalidModel_IsError(t *testing.T) {
	mgr := NewSubagentManager(SubagentManagerConfig{
		Workspace:    t.TempDir(),
		Live:         NewLiveSet(),
		SelfResolver: candList,
		RunFull:      echoRunFull,
	})
	sp := NewSpawner(mgr)

	res, err := sp.Spawn(context.Background(), global.SpawnRequest{
		Mode: global.SpawnAndWait, Task: "write a chapter", Model: "gpt-9",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError || !strings.Contains(res.ForLLM, "not available") {
		t.Fatalf("expected an 'not available' error result, got: %+v", res)
	}
	// The error should list the allowed models.
	if !strings.Contains(res.ForLLM, "Flash") || !strings.Contains(res.ForLLM, "Pro") {
		t.Fatalf("error should list the worker models, got: %s", res.ForLLM)
	}
}

func TestSpawner_ValidModel_Runs(t *testing.T) {
	mgr := NewSubagentManager(SubagentManagerConfig{
		Workspace:    t.TempDir(),
		Live:         NewLiveSet(),
		SelfResolver: candList,
		RunFull:      echoRunFull,
	})
	sp := NewSpawner(mgr)

	res, err := sp.Spawn(context.Background(), global.SpawnRequest{
		Mode: global.SpawnAndWait, Task: "write a chapter", Model: "Pro",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Fatalf("valid model spawn should succeed, got: %s", res.ForLLM)
	}
}

// Spawn and RunSync launch a worker only on one of the executing agent's
// worker models: they refuse an agent whose configured worker models are all
// unavailable, and a model outside them, before anything runs. An agent with
// no configured worker models and no models at all runs as before. A
// targeted spawn checks the target's worker models.
func TestSpawner_WorkerModelCheck(t *testing.T) {
	bobCands := []models.Candidate{{Provider: "p", Model: "lite-wire", Name: "Lite"}}
	tests := []struct {
		name    string
		self    []models.Candidate
		unset   bool // no agent has configured worker models
		target  string
		model   string
		wantErr string // "" = runs
	}{
		{name: "no worker models", self: nil, wantErr: `no worker model is available for agent "alice"`},
		{name: "no worker models, model given", self: nil, model: "Pro", wantErr: `no worker model is available for agent "alice"`},
		{name: "none configured, no models", self: nil, unset: true},
		{name: "none configured, no models, model given", self: nil, unset: true, model: "Pro", wantErr: `model "Pro" is not available for agent "alice"`},
		{name: "model outside", self: candList(), model: "gpt-9", wantErr: `model "gpt-9" is not available for agent "alice"`},
		{name: "model inside", self: candList(), model: "pro"},
		{name: "no model", self: candList()},
		{name: "targeted, Bob's model", self: candList(), target: "bob", model: "Lite"},
		{name: "targeted, caller's model", self: candList(), target: "bob", model: "Pro", wantErr: `model "Pro" is not available for agent "bob"`},
		{name: "targeted, Bob has none", self: candList(), target: "bob-empty", wantErr: `no worker model is available for agent "bob-empty"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var ran int
			mgr := NewSubagentManager(SubagentManagerConfig{
				Workspace: t.TempDir(), Live: NewLiveSet(), CallerAgentID: "alice", SelfResolver: func() []models.Candidate { return tt.self },
				CandidateResolver: func(id string) ([]models.Candidate, bool) {
					switch id {
					case "bob":
						return bobCands, true
					case "bob-empty":
						return nil, true
					}
					return nil, false
				},
				WorkerModelsSet: func(string) bool { return !tt.unset },
				RunFull: func(_ context.Context, _, task, _, _ string, _ []string) (*global.SyncResult, func(), error) {
					ran++
					return &global.SyncResult{Content: task, Iterations: 1}, func() {}, nil
				},
			})
			sp := NewSpawner(mgr)

			res, err := sp.Spawn(context.Background(), global.SpawnRequest{
				Mode: global.SpawnAndWait, Task: "do it", TargetAgentID: tt.target, Model: tt.model,
			})
			if err != nil {
				t.Fatalf("Spawn: %v", err)
			}
			if tt.wantErr == "" {
				if res.IsError {
					t.Fatalf("Spawn refused: %s", res.ForLLM)
				}
			} else if !res.IsError || !strings.Contains(res.ForLLM, tt.wantErr) {
				t.Fatalf("Spawn = %+v, want a refusal containing %q", res, tt.wantErr)
			}
			want := 0
			if tt.wantErr == "" {
				want = 1
			}

			if tt.target == "" { // RunSync is a self-spawn only
				_, err = sp.RunSync(context.Background(), "do it", tt.model)
				if tt.wantErr == "" {
					if err != nil {
						t.Fatalf("RunSync: %v", err)
					}
					want++
				} else if !errors.Is(err, global.ErrModelNotAvailable) || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("RunSync = %v, want ErrModelNotAvailable containing %q", err, tt.wantErr)
				}
			}
			if ran != want {
				t.Errorf("worker ran %d times, want %d", ran, want)
			}
		})
	}
}

// A worker model may be given by its id as well as by its name: the worker
// runs the model, named by its name; an id of a model that is not a worker
// model is refused like a name, and the refusal lists each worker model as
// "<id>  <name>". A name is matched before an id.
func TestSpawner_ModelByID(t *testing.T) {
	cfg := &config.Config{Models: []modelspec.Model{
		{ID: "3fa9c1", ModelName: "Flash"},
		{ID: "7b20e4", ModelName: "Pro"},
		{ID: "c0ffee", ModelName: "Other"},
		{ID: "d00d00", ModelName: "3fa9c1"},
	}}
	var gotModel string
	mgr := NewSubagentManager(SubagentManagerConfig{
		Workspace: t.TempDir(), Live: NewLiveSet(), CallerAgentID: "alice",
		SelfResolver: func() []models.Candidate {
			return append(candList(), models.Candidate{Provider: "p", Model: "odd-wire", Name: "3fa9c1"})
		},
		Config: func() *config.Config { return cfg },
		RunFull: func(_ context.Context, _, task, model, _ string, _ []string) (*global.SyncResult, func(), error) {
			gotModel = model
			return &global.SyncResult{Content: task, Iterations: 1}, func() {}, nil
		},
	})
	sp := NewSpawner(mgr)
	for _, tc := range []struct{ in, want string }{
		{" 7B20E4 ", "Pro"},
		{"Pro", "Pro"},
		{"3fa9c1", "3fa9c1"}, // a model named like another's id is matched by name
	} {
		gotModel = ""
		res, err := sp.Spawn(context.Background(), global.SpawnRequest{Mode: global.SpawnAndWait, Task: "do it", Model: tc.in})
		if err != nil || res.IsError {
			t.Fatalf("Spawn(%q) = %+v, %v", tc.in, res, err)
		}
		if gotModel != tc.want {
			t.Errorf("Spawn(%q) ran model %q, want %q", tc.in, gotModel, tc.want)
		}
	}

	res, err := sp.Spawn(context.Background(), global.SpawnRequest{Mode: global.SpawnAndWait, Task: "do it", Model: "c0ffee"})
	if err != nil {
		t.Fatal(err)
	}
	want := "model \"c0ffee\" is not available for agent \"alice\"; choose one of its worker models, by id or by name:\n" +
		"  3fa9c1  Flash\n  7b20e4  Pro\n  d00d00  3fa9c1"
	if !res.IsError || res.ForLLM != want {
		t.Fatalf("refusal = %q\nwant %q", res.ForLLM, want)
	}
	// An agent that has agent_models (with agent_spawn) is pointed to it.
	cfg.Agents.List = []config.AgentConfig{{ID: "alice", Tools: []string{"agent_spawn"}}}
	res = mustSpawn(t, sp, context.Background(), global.SpawnRequest{Mode: global.SpawnAndWait, Task: "do it", Model: "c0ffee"})
	if hint := "\nagent_models lists every model you can use."; res.ForLLM != want+hint {
		t.Errorf("refusal with agent_models = %q\nwant %q", res.ForLLM, want+hint)
	}
	cfg.Agents.List[0].DenyTools = []string{"agent_models"}
	res = mustSpawn(t, sp, context.Background(), global.SpawnRequest{Mode: global.SpawnAndWait, Task: "do it", Model: "c0ffee"})
	if res.ForLLM != want {
		t.Errorf("refusal with agent_models denied = %q\nwant %q", res.ForLLM, want)
	}
	if _, err := sp.RunSync(context.Background(), "do it", "7b20e4"); err != nil || gotModel != "Pro" {
		t.Fatalf("RunSync by id: %v, ran %q", err, gotModel)
	}
}

// Several models may share one provider API model string, and an agent must
// not pick a model by it: a spawn or a Maestro dispatch (RunSync) given it is
// refused before anything runs, with the refusal listing each worker model
// by id and name, and each model sharing it is reached by its own name (in
// any of the lenient forms) or id.
func TestSpawner_SharedAPIModelString(t *testing.T) {
	cfg := &config.Config{Models: []modelspec.Model{
		{ID: "a1b2c3", ModelName: "Alice fast"},
		{ID: "d4e5f6", ModelName: "Bob careful"},
	}}
	var ran int
	var gotModel string
	mgr := NewSubagentManager(SubagentManagerConfig{
		Workspace: t.TempDir(), Live: NewLiveSet(), CallerAgentID: "alice",
		SelfResolver: func() []models.Candidate {
			return []models.Candidate{
				{Provider: "p", Model: "shared-wire", Name: "Alice fast"},
				{Provider: "p", Model: "shared-wire", Name: "Bob careful"},
			}
		},
		Config: func() *config.Config { return cfg },
		RunFull: func(_ context.Context, _, task, model, _ string, _ []string) (*global.SyncResult, func(), error) {
			ran++
			gotModel = model
			return &global.SyncResult{Content: task, Iterations: 1}, func() {}, nil
		},
	})
	sp := NewSpawner(mgr)

	want := "model %q is not available for agent \"alice\"; choose one of its worker models, by id or by name:\n" +
		"  a1b2c3  Alice fast\n  d4e5f6  Bob careful"
	for _, in := range []string{"shared-wire", "SHARED-WIRE", ` "shared-wire" `} {
		res := mustSpawn(t, sp, context.Background(), global.SpawnRequest{Mode: global.SpawnAndWait, Task: "do it", Model: in})
		if wantIn := fmt.Sprintf(want, in); !res.IsError || res.ForLLM != wantIn {
			t.Errorf("Spawn(%q) = %+v\nwant refusal %q", in, res, wantIn)
		}
		if _, err := sp.RunSync(context.Background(), "do it", in); !errors.Is(err, global.ErrModelNotAvailable) {
			t.Errorf("RunSync(%q) = %v, want ErrModelNotAvailable", in, err)
		}
	}
	if ran != 0 {
		t.Fatalf("a worker ran %d times on an API model string", ran)
	}

	for _, tc := range []struct{ in, want string }{
		{"Alice fast", "Alice fast"},
		{"  alice   FAST ", "Alice fast"},
		{"“Bob careful”", "Bob careful"},
		{"a1b2c3", "Alice fast"},
		{"D4E5F6", "Bob careful"},
	} {
		gotModel = ""
		res := mustSpawn(t, sp, context.Background(), global.SpawnRequest{Mode: global.SpawnAndWait, Task: "do it", Model: tc.in})
		if res.IsError {
			t.Fatalf("Spawn(%q) refused: %s", tc.in, res.ForLLM)
		}
		got, ok := MatchCandidate(mgr.CandidatesFor(""), gotModel)
		if !ok || got.Name != tc.want {
			t.Errorf("Spawn(%q) ran model %q (%+v), want %q", tc.in, gotModel, got, tc.want)
		}
	}
}
