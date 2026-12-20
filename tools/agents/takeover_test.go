/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agents

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.bison9.com/agent/toolkit"

	"go.bison9.com/agency/global"
)

// writeTaskRec writes rec in dir, with a run marker when marked.
func writeTaskRec(t *testing.T, dir string, rec *TaskRecord, marked bool) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if rec.ResultsPath == "" {
		rec.ResultsPath = relResultsPath(rec.UUID)
	}
	if err := writeStatus(dir, rec); err != nil {
		t.Fatal(err)
	}
	if marked {
		if err := markRun(dir, rec.UUID); err != nil {
			t.Fatal(err)
		}
	}
}

func waitRec(id, owner, output, status, errText, created string, digests ...string) *TaskRecord {
	return &TaskRecord{
		UUID: id, Name: id, OwnerAgentID: owner, Mode: "wait", Kind: "text", Task: "write",
		Output: output, OutputDigests: digests, Channel: "cli", ChatID: "direct",
		Status: status, Error: errText, CreatedAt: created,
	}
}

// A fresh call takes over only the wait tasks of its owner, with the same
// output, that an earlier process left behind (running or marked
// interrupted, no run marker, not live here): it is told their digests,
// its record owns them, and they are superseded. A task still running here,
// a finished one, a callback task awaiting relaunch, another output and
// another owner are left alone.
func TestSpawnTask_TakesOverLeftBehindWaits(t *testing.T) {
	ws := t.TempDir()
	dir := filepath.Join(ws, tasksSubdir)
	old := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	live := NewLiveSet()
	live.Add("live")
	cb := waitRec("callback", "alice", "files/a.md", StatusRunning, "", old, "d5")
	cb.Mode = "callback"
	for _, r := range []struct {
		rec    *TaskRecord
		marked bool
	}{
		{waitRec("orphan", "alice", "files/a.md", StatusRunning, "", old, "d1"), false},
		{waitRec("swept", "Alice", "files/a.md", StatusError, interruptedWaitError, old, "d2", "d1"), false},
		{waitRec("live", "alice", "files/a.md", StatusRunning, "", old, "d3"), false},
		{waitRec("finished", "alice", "files/a.md", StatusDone, "", old, "d4"), false},
		{cb, true},
		{waitRec("other-output", "alice", "files/b.md", StatusRunning, "", old, "d6"), false},
		{waitRec("other-owner", "bob", "files/a.md", StatusRunning, "", old, "d7"), false},
	} {
		writeTaskRec(t, dir, r.rec, r.marked)
	}
	runner := newClaimingRunner(ws)
	sp := NewSpawner(NewSubagentManager(SubagentManagerConfig{Workspace: ws, Live: live, CallerAgentID: "alice", TaskRunner: runner}))
	res := mustSpawn(t, sp, context.Background(), global.SpawnRequest{Mode: global.SpawnAndWait, Label: "new", Kind: "text", Task: "write", Output: "files/a.md"})
	if res.IsError {
		t.Fatalf("spawn = %+v", res)
	}
	req, _ := runner.wait(t)
	got := slices.Sorted(slices.Values(req.OwnOutputs))
	if !req.Takeover || req.Relaunch || !slices.Equal(got, []string{"d1", "d2"}) {
		t.Errorf("request = %+v", req)
	}
	var newRec *TaskRecord
	for _, rec := range listStatusRecords(dir) {
		switch rec.UUID {
		case "orphan", "swept":
			if rec.Status != StatusCancelled || !strings.HasPrefix(rec.Error, "superseded by task ") {
				t.Errorf("%s = %s %q, want superseded", rec.UUID, rec.Status, rec.Error)
			}
		case "live", "callback", "other-output", "other-owner":
			if rec.Status != StatusRunning {
				t.Errorf("%s changed: %s %q", rec.UUID, rec.Status, rec.Error)
			}
		case "finished":
			if rec.Status != StatusDone {
				t.Errorf("finished changed: %s", rec.Status)
			}
		default:
			newRec = rec
		}
	}
	if newRec == nil || !slices.Contains(newRec.OutputDigests, "d1") || !slices.Contains(newRec.OutputDigests, "d2") {
		t.Fatalf("new record = %+v", newRec)
	}
	orphan, err := readStatus(dir, "orphan")
	if err != nil || orphan.Error != "superseded by task "+newRec.UUID {
		t.Errorf("orphan = %+v, %v", orphan, err)
	}
}

// Without a left-behind task for the output, a call is no takeover.
func TestSpawnTask_NoTakeover(t *testing.T) {
	ws := t.TempDir()
	dir := filepath.Join(ws, tasksSubdir)
	old := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	writeTaskRec(t, dir, waitRec("finished", "alice", "files/a.md", StatusDone, "", old, "d4"), false)
	runner := newClaimingRunner(ws)
	sp := NewSpawner(NewSubagentManager(SubagentManagerConfig{Workspace: ws, Live: NewLiveSet(), CallerAgentID: "alice", TaskRunner: runner}))
	mustSpawn(t, sp, context.Background(), global.SpawnRequest{Mode: global.SpawnAndWait, Label: "new", Kind: "text", Task: "write", Output: "files/a.md"})
	if req, _ := runner.wait(t); req.Takeover || len(req.OwnOutputs) != 0 {
		t.Errorf("request = %+v", req)
	}
}

// The first supervision pass marks the wait tasks an earlier process left
// running as interrupted, never relaunching them; one created by this
// process is left alone.
func TestSupervise_SweepsLeftBehindWaits(t *testing.T) {
	ws := t.TempDir()
	dir := filepath.Join(ws, tasksSubdir)
	old := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	later := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	writeTaskRec(t, dir, waitRec("old", "alice", "files/a.md", StatusRunning, "", old, "d1"), false)
	writeTaskRec(t, dir, waitRec("current", "alice", "files/b.md", StatusRunning, "", later, "d2"), false)
	runner := &fakeTaskRunner{res: &TaskModelResult{Model: "fast"}}
	mgr := NewSubagentManager(SubagentManagerConfig{Workspace: ws, Live: NewLiveSet(), CallerAgentID: "alice", TaskRunner: runner})
	mgr.SuperviseOnce(nowEpoch(), func(*TaskRecord) toolkit.AsyncCallback { return nil })
	if rec, err := readStatus(dir, "old"); err != nil || rec.Status != StatusError || rec.Error != interruptedWaitError {
		t.Errorf("old = %+v, %v", rec, err)
	}
	if rec, err := readStatus(dir, "current"); err != nil || rec.Status != StatusRunning {
		t.Errorf("current = %+v, %v", rec, err)
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if len(runner.runs) != 0 {
		t.Errorf("a wait task was relaunched: %+v", runner.runs)
	}
}
