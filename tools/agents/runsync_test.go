/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agents

import (
	"context"
	"errors"
	"sync"
	"testing"

	"go.bison9.com/agent/models"

	"go.bison9.com/agency/global"
)

// newRunSyncSpawner builds a Spawner whose manager has one configured model
// candidate and a fake full-pipeline runner that records the model it was given
// and returns usage.
func newRunSyncSpawner(t *testing.T) (*Spawner, *sync.Mutex, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	mgr := NewSubagentManager(SubagentManagerConfig{
		Workspace:     t.TempDir(),
		Live:          NewLiveSet(),
		CallerAgentID: "alice",
		SelfResolver: func() []models.Candidate {
			return []models.Candidate{{Name: "Pro", Model: "claude-x", Provider: "anthropic"}}
		},
		RunFull: func(_ context.Context, _, _, model, _ string, _ []string) (*global.SyncResult, func(), error) {
			mu.Lock()
			seen = append(seen, model)
			mu.Unlock()
			return &global.SyncResult{
				Content: "done", Iterations: 3,
				Model: "claude-x", Provider: "anthropic", InputTokens: 10, OutputTokens: 5, CostUSD: 0.5,
			}, func() {}, nil
		},
	})
	return NewSpawner(mgr), &mu, &seen
}

func TestSpawner_RunSync_ReturnsContentAndUsage(t *testing.T) {
	sp, _, _ := newRunSyncSpawner(t)
	res, err := sp.RunSync(context.Background(), "task", "")
	if err != nil {
		t.Fatalf("RunSync: %v", err)
	}
	if res.Content != "done" || res.Iterations != 3 || res.Model != "claude-x" || res.InputTokens != 10 || res.OutputTokens != 5 || res.CostUSD != 0.5 {
		t.Fatalf("result = %+v, want content + usage from the run", res)
	}
}

func TestSpawner_RunSync_KnownModelPassesThrough(t *testing.T) {
	sp, mu, models := newRunSyncSpawner(t)
	// The model name matches, case-insensitively.
	for _, m := range []string{"Pro", "pro"} {
		if _, err := sp.RunSync(context.Background(), "task", m); err != nil {
			t.Fatalf("RunSync(%q): %v", m, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(*models) != 2 || (*models)[0] != "Pro" || (*models)[1] != "pro" {
		t.Fatalf("runFull saw models %v, want the requested hints passed through", *models)
	}
}

// A Maestro llm_model_id that is the provider's API model string of one of
// the worker models is refused like an unknown model, permanently, and no
// worker runs.
func TestSpawner_RunSync_APIModelStringIsPermanent(t *testing.T) {
	sp, mu, models := newRunSyncSpawner(t)
	for _, m := range []string{"claude-x", "CLAUDE-X"} {
		res, err := sp.RunSync(context.Background(), "task", m)
		if res != nil || !errors.Is(err, global.ErrModelNotAvailable) {
			t.Fatalf("RunSync(%q) = %+v / %v, want ErrModelNotAvailable", m, res, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(*models) != 0 {
		t.Errorf("runFull must not be invoked for an API model string, saw %v", *models)
	}
}

func TestSpawner_RunSync_UnknownModelIsPermanent(t *testing.T) {
	sp, mu, models := newRunSyncSpawner(t)
	res, err := sp.RunSync(context.Background(), "task", "gemini-ultra")
	if res != nil || err == nil {
		t.Fatalf("got %+v / %v, want error for unknown model", res, err)
	}
	if !errors.Is(err, global.ErrModelNotAvailable) {
		t.Errorf("err %v must wrap ErrModelNotAvailable", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(*models) != 0 {
		t.Errorf("runFull must not be invoked for an unknown model, saw %v", *models)
	}
}

func TestSpawner_RunSync_DepthErrorIsSentinel(t *testing.T) {
	sp, _, _ := newRunSyncSpawner(t)
	_, err := sp.RunSync(WithSpawnDepth(context.Background(), DefaultMaxSpawnDepth), "task", "")
	if !errors.Is(err, global.ErrSpawnDepthExceeded) {
		t.Fatalf("err %v must wrap ErrSpawnDepthExceeded", err)
	}
}

func TestSpawner_RunSync_NoRunnerIsUnavailable(t *testing.T) {
	var nilSpawner *Spawner
	if _, err := nilSpawner.RunSync(context.Background(), "task", ""); !errors.Is(err, global.ErrSpawnUnavailable) {
		t.Errorf("nil spawner: err %v must wrap ErrSpawnUnavailable", err)
	}
	// A manager without the full-pipeline runner cannot run sync work either.
	mgr := NewSubagentManager(SubagentManagerConfig{Workspace: t.TempDir(), Live: NewLiveSet()})
	if _, err := NewSpawner(mgr).RunSync(context.Background(), "task", ""); !errors.Is(err, global.ErrSpawnUnavailable) {
		t.Errorf("no runFull: err %v must wrap ErrSpawnUnavailable", err)
	}
}
