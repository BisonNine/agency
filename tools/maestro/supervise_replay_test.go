/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package maestro

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"go.bison9.com/agent/toolkit"
	mglobal "go.bison9.com/maestro/global"
	mmaestro "go.bison9.com/maestro/pkg/maestro"
	"go.bison9.com/maestro/runner"

	"go.bison9.com/agency/tools"
)

// copiedRun writes record id, an interrupted run of task set path in project
// "audit" carrying target (copied from another run), and makes the task set
// with one waiting task.
func (h *recoveryHarness) copiedRun(id, path string, target json.RawMessage) {
	h.t.Helper()
	h.createTaskSet(recProject, path)
	h.callJSON("maestro_task_create", map[string]any{"project": recProject, "path": path, "title": "Copy", "type": "test", "prompt": "Copied work."})
	started := time.Now().Add(-time.Hour)
	writeRecord(h.t, h.runsDir(), runner.RunRecord{
		ID: id, Kind: mglobal.RunKindRun, Project: recProject, Path: path, TaskSets: []string{path},
		Target: target, State: mglobal.RunStateRunning, StartedAt: started, LastStartedAt: started, ConfirmDelivery: true,
	})
}

// promptsContain reports whether any dispatched prompt holds s.
func (h *recoveryHarness) promptsContain(s string) bool {
	h.runner.mu.Lock()
	defer h.runner.mu.Unlock()
	for _, p := range h.runner.prompts {
		if strings.Contains(p, s) {
			return true
		}
	}
	return false
}

// TestReplay_CopiedTargetAfterRestart: a valid target copied from one
// interrupted run into another record of the same project is not ours: that
// record is abandoned and never runs, while the run the target was made for
// resumes and reports once.
func TestReplay_CopiedTargetAfterRestart(t *testing.T) {
	h := newRecoveryHarness(t)
	const legit, copied = "a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1", "b2b2b2b2-b2b2-4b2b-8b2b-b2b2b2b2b2b2"
	target := targetFor(t, h.base(), "alice", "", legit)
	h.writeDeadRecord(legit, target, 0)
	h.copiedRun(copied, "second", target)

	h.supervise(nil)
	got := h.rec.waitNotices(t, 1)
	got[0].receipt()
	h.waitRecordGone(legit)
	// The project was busy with the resumed run; the next pass reaches the
	// copy.
	h.supervise(nil)
	if h.promptsContain("Copied work.") {
		t.Error("the record with a copied target ran")
	}
	if rec := h.readRecord(copied); rec == nil || rec.Reason != reasonNotOurs {
		t.Errorf("copied record = %+v, want abandoned as not ours", rec)
	}
	if got = h.rec.list(); len(got) != 1 || !strings.Contains(got[0].result.ForLLM, "event: completed") {
		t.Errorf("notices = %+v, want the legitimate run's completion only", got)
	}
}

// TestReplay_CopiedTargetWhileLive: the copy is refused while Agency runs and
// the run it was copied from is still live (its notice not yet stored): the
// supervisor's next pass abandons the copy.
func TestReplay_CopiedTargetWhileLive(t *testing.T) {
	h := newRecoveryHarness(t)
	tl, ok := h.tools["maestro_task_run"].(toolkit.AsyncExecutor)
	if !ok {
		t.Fatal("task_run is not asynchronous")
	}
	ctx := tools.CallContext(context.Background(), "telegram", "c1")
	if res := tl.ExecuteAsync(ctx, map[string]any{"project": recProject, "path": recPath}, func(context.Context, *toolkit.Result) {}); res == nil || res.IsError {
		t.Fatalf("task_run = %+v", res)
	}
	got := h.rec.waitNotices(t, 1)
	waitIdle(t, h.runnerOf(t))
	entries, err := os.ReadDir(h.runsDir())
	if err != nil {
		t.Fatal(err)
	}
	var legit string
	for _, e := range entries {
		if name, found := strings.CutSuffix(e.Name(), mglobal.RunRecordSuffix); found {
			legit = name
		}
	}
	rec := h.readRecord(legit)
	if rec == nil {
		t.Fatal("no live record")
	}
	const copied = "c3c3c3c3-c3c3-4c3c-8c3c-c3c3c3c3c3c3"
	h.copiedRun(copied, "second", rec.Target)

	h.supervise(nil)
	if h.promptsContain("Copied work.") || len(h.rec.list()) != 1 {
		t.Errorf("the copy ran or reported: %d notice(s)", len(h.rec.list()))
	}
	if c := h.readRecord(copied); c == nil || c.Reason != reasonNotOurs {
		t.Errorf("copied record = %+v, want abandoned as not ours", c)
	}
	got[0].receipt()
	h.waitRecordGone(legit)
}

// TestReplay_CoTenantCopiesAnotherAgentsTarget: alice, sharing carol's
// workspace, copies the target of carol's run into a record of her own; it
// does not run as carol.
func TestReplay_CoTenantCopiesAnotherAgentsTarget(t *testing.T) {
	h := newRecoveryHarness(t)
	carol := h.addAgent("carol", h.ws)
	const carolRun, copied = "d4d4d4d4-d4d4-4d4d-8d4d-d4d4d4d4d4d4", "e5e5e5e5-e5e5-4e5e-8e5e-e5e5e5e5e5e5"
	h.copiedRun(copied, "second", targetFor(t, h.base(), "carol", "", carolRun))
	h.supervise(nil)
	if carol.count() != 0 || h.dispatches() != 0 || len(h.rec.list()) != 0 {
		t.Errorf("carol %d, alice %d dispatch(es), %d notice(s); want none", carol.count(), h.dispatches(), len(h.rec.list()))
	}
	if rec := h.readRecord(copied); rec == nil || rec.Reason != reasonNotOurs {
		t.Errorf("copied record = %+v, want abandoned as not ours", rec)
	}
}

// TestReplay_KindMismatch: a dispatch's target on a task_run record is not
// ours.
func TestReplay_KindMismatch(t *testing.T) {
	h := newRecoveryHarness(t)
	const id = "f6f6f6f6-f6f6-4f6f-8f6f-f6f6f6f6f6f6"
	raw := completionTarget("", h.base(), "alice", h.rec.deliver)(callFor(recProject),
		mmaestroInfo(id, mglobal.RunKindDispatch))
	h.writeDeadRecord(id, raw, 0)
	h.supervise(nil)
	if rec := h.readRecord(id); rec == nil || rec.Reason != reasonNotOurs || h.dispatches() != 0 {
		t.Errorf("record = %+v, %d dispatch(es); want abandoned as not ours", rec, h.dispatches())
	}
}

// TestTaskDispatch_NoticeDelivered: a task_dispatch run started in a turn
// reports through the loop's delivery, its target signed for the dispatch.
func TestTaskDispatch_NoticeDelivered(t *testing.T) {
	h := newRecoveryHarness(t)
	tl, ok := h.tools["maestro_task_dispatch"].(toolkit.AsyncExecutor)
	if !ok {
		t.Fatal("task_dispatch is not asynchronous")
	}
	ctx := tools.CallContext(context.Background(), "telegram", "c1")
	res := tl.ExecuteAsync(ctx, map[string]any{"project": recProject, "path": "one-off", "prompt": "Dispatched work."},
		func(context.Context, *toolkit.Result) {})
	if res == nil || res.IsError {
		t.Fatalf("task_dispatch = %+v", res)
	}
	got := h.rec.waitNotices(t, 1)
	if got[0].target.Agent != "alice" || got[0].target.ChatID != "c1" || got[0].result.IsError {
		t.Errorf("notice = %+v", got[0])
	}
	got[0].receipt()
	waitIdle(t, h.runnerOf(t))
}

// mmaestroInfo is the CompletionInfo of run id of kind in project "audit".
func mmaestroInfo(id, kind string) mmaestro.CompletionInfo {
	return mmaestro.CompletionInfo{Project: recProject, RunID: id, Kind: kind}
}
