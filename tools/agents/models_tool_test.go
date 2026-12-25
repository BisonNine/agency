/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agents

import (
	"context"
	"reflect"
	"testing"

	"go.bison9.com/agent/modelspec"
	"go.bison9.com/agent/toolspec"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/global"
	"go.bison9.com/agency/tools"
)

// listingRunner is a task runner that also lists the models an agent may
// name per kind, and records whom it was asked for.
type listingRunner struct {
	fakeTaskRunner
	byKind map[string][]string
	asked  []string
}

func (r *listingRunner) NameableModels(agentID, kind string) []string {
	r.asked = append(r.asked, agentID+"/"+kind)
	return r.byKind[kind]
}

// modelsSpawner is Alice's spawner: worker models Flash and Pro, and runner
// as its task-model host.
func modelsSpawner(t *testing.T, runner TaskModelRunner) *Spawner {
	t.Helper()
	cfg := &config.Config{
		Providers: []modelspec.Provider{{Name: "p"}, {Name: "q"}},
		Models: []modelspec.Model{
			{ID: "3fa9c1", ModelName: "Flash", Provider: "p", Enabled: true},
			{ID: "7b20e4", ModelName: "Pro", Provider: "p", Enabled: true},
			{ID: "a1b2c3", ModelName: "Writer", Provider: "q", Enabled: true},
			{ID: "d4e5f6", ModelName: "Painter", Provider: "q", Enabled: true},
		},
	}
	mgr := NewSubagentManager(SubagentManagerConfig{
		Workspace: t.TempDir(), Live: NewLiveSet(), RunFull: echoRunFull, CallerAgentID: "alice",
		SelfResolver: candList, Config: func() *config.Config { return cfg }, TaskRunner: runner,
	})
	return NewSpawner(mgr)
}

// agent_models lists each model Alice may give agent_spawn once, with its id,
// provider and every use, sub-agent models first (the default first), then
// the task kinds in order; kind narrows it to one use.
func TestSpawner_SpawnModels(t *testing.T) {
	runner := &listingRunner{byKind: map[string][]string{
		"text":  {"Writer", "Pro"},
		"image": {"Painter"},
	}}
	sp := modelsSpawner(t, runner)
	flash := global.SpawnModel{ID: "3fa9c1", Name: "Flash", Provider: "p", Uses: []string{"agent"}}
	pro := global.SpawnModel{ID: "7b20e4", Name: "Pro", Provider: "p", Uses: []string{"agent", "text"}}
	writer := global.SpawnModel{ID: "a1b2c3", Name: "Writer", Provider: "q", Uses: []string{"text"}}
	painter := global.SpawnModel{ID: "d4e5f6", Name: "Painter", Provider: "q", Uses: []string{"image"}}
	for _, tc := range []struct {
		kind string
		want []global.SpawnModel
	}{
		{"", []global.SpawnModel{flash, pro, writer, painter}},
		{" Agent ", []global.SpawnModel{flash, {ID: "7b20e4", Name: "Pro", Provider: "p", Uses: []string{"agent"}}}},
		{"text", []global.SpawnModel{writer, {ID: "7b20e4", Name: "Pro", Provider: "p", Uses: []string{"text"}}}},
		{"image", []global.SpawnModel{painter}},
		{"stt", nil},
	} {
		got, err := sp.SpawnModels(context.Background(), tc.kind)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("SpawnModels(%q) = %+v, %v\nwant %+v", tc.kind, got, err, tc.want)
		}
	}
	if runner.asked[0] != "alice/text" {
		t.Errorf("task models asked for %v, want alice's", runner.asked)
	}

	if _, err := sp.SpawnModels(context.Background(), "video"); err == nil || err.Error() != "kind must be one of agent, text, image, tts, stt." {
		t.Errorf("bad kind: %v", err)
	}
	// At the depth bound agent_spawn refuses every call, so nothing is listed.
	deep := WithSpawnDepth(context.Background(), DefaultMaxSpawnDepth)
	if got, err := sp.SpawnModels(deep, ""); err == nil || got != nil {
		t.Errorf("at the depth bound = %+v, %v; want an error", got, err)
	}
}

// Without a task-model host that lists models only the sub-agent models are
// listed.
func TestSpawner_SpawnModelsWithoutTaskLister(t *testing.T) {
	sp := modelsSpawner(t, &fakeTaskRunner{})
	got, err := sp.SpawnModels(context.Background(), "")
	if err != nil || len(got) != 2 || got[0].Name != "Flash" || got[1].Name != "Pro" {
		t.Errorf("SpawnModels = %+v, %v", got, err)
	}
}

// Every model agent_models lists for a use is one agent_spawn accepts for it,
// and a model it does not list for sub-agents is refused.
func TestSpawner_SpawnModelsAreAccepted(t *testing.T) {
	sp := modelsSpawner(t, &listingRunner{byKind: map[string][]string{"text": {"Writer"}}})
	list, err := sp.SpawnModels(context.Background(), "agent")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range list {
		for _, model := range []string{m.ID, m.Name} {
			if res := mustSpawn(t, sp, context.Background(), global.SpawnRequest{Mode: global.SpawnAndWait, Task: "t", Model: model}); res.IsError {
				t.Errorf("listed %q refused: %s", model, res.ForLLM)
			}
		}
	}
	for _, model := range []string{"Writer", "a1b2c3"} {
		if res := mustSpawn(t, sp, context.Background(), global.SpawnRequest{Mode: global.SpawnAndWait, Task: "t", Model: model}); !res.IsError {
			t.Errorf("unlisted %q accepted for a sub-agent", model)
		}
	}
}

// agent_models comes with agent_spawn, never in the deps-free enumeration,
// and answers in JSON, an empty list included.
func TestGlobalProvider_ModelsTool(t *testing.T) {
	if _, ok := providerHandlers(t, toolspec.Deps{})["models"]; ok {
		t.Error("agent_models listed in the deps-free enumeration")
	}
	host := tools.ToolDeps{Cfg: &config.Config{}}
	if res := run(t, providerHandlers(t, toolspec.Deps{Host: host})["models"], nil); !res.IsError || res.ForLLM != "model list not available" {
		t.Errorf("without a lister: %+v", res)
	}
	h := providerHandlers(t, toolspec.Deps{Host: host, Spawn: modelsSpawner(t, &listingRunner{byKind: map[string][]string{"text": {"Writer"}}})})["models"]
	want := `{"models":[{"id":"a1b2c3","name":"Writer","provider":"q","uses":["text"]}]}`
	if res := run(t, h, map[string]any{"kind": "text"}); res.IsError || res.ForLLM != want || !res.Silent {
		t.Errorf("text: %+v\nwant %s", res, want)
	}
	if res := run(t, h, map[string]any{"kind": "tts"}); res.IsError || res.ForLLM != `{"models":[]}` {
		t.Errorf("tts: %+v", res)
	}
	if res := run(t, h, map[string]any{"kind": "video"}); !res.IsError || res.ForLLM != "kind must be one of agent, text, image, tts, stt." {
		t.Errorf("bad kind: %+v", res)
	}
}
