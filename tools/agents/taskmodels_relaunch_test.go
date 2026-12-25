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
	"testing"
	"time"

	"go.bison9.com/agent/toolkit"
	"go.bison9.com/agent/toolspec"

	"go.bison9.com/agency/global"
)

// claimingRunner claims each digest in claims as a host does before writing
// the output, then reports the record as it is on disk at that moment.
type claimingRunner struct {
	dir    string
	claims []string
	got    chan TaskModelRequest
	onDisk chan *TaskRecord // the record after the claims; nil when none
}

func (c *claimingRunner) Check(context.Context, string, string, TaskModelRequest) error { return nil }

func (c *claimingRunner) Run(_ context.Context, _, _ string, req TaskModelRequest) (*TaskModelResult, error) {
	for _, d := range c.claims {
		req.ClaimOutput(d)
	}
	var onDisk *TaskRecord
	if recs := listStatusRecords(c.dir); len(recs) == 1 {
		onDisk = recs[0]
	}
	c.got <- req
	c.onDisk <- onDisk
	return &TaskModelResult{Model: "fast", Paths: []string{req.Output}}, nil
}

func newClaimingRunner(ws string, claims ...string) *claimingRunner {
	return &claimingRunner{dir: filepath.Join(ws, tasksSubdir), claims: claims, got: make(chan TaskModelRequest, 1), onDisk: make(chan *TaskRecord, 1)}
}

func (c *claimingRunner) wait(t *testing.T) (TaskModelRequest, *TaskRecord) {
	t.Helper()
	select {
	case req := <-c.got:
		return req, <-c.onDisk
	case <-time.After(5 * time.Second):
		t.Fatal("the runner was not called")
	}
	return TaskModelRequest{}, nil
}

// A fresh callback task is no relaunch and owns no output yet; a claimed
// digest is on its record on disk before the runner goes on, each once.
func TestSpawnTask_ClaimOutputWritesRecord(t *testing.T) {
	ws := t.TempDir()
	runner := newClaimingRunner(ws, "d1", "d1")
	sp := NewSpawner(NewSubagentManager(SubagentManagerConfig{Workspace: ws, Live: NewLiveSet(), CallerAgentID: "alice", TaskRunner: runner}))
	ended := make(chan struct{})
	res := mustSpawn(t, sp, context.Background(), global.SpawnRequest{
		Mode: global.SpawnCallback, Name: "draft", Kind: "text", Task: "write", Output: "files/a.md",
		OnResult: func(*toolspec.Result) { close(ended) },
	})
	if res.IsError {
		t.Fatalf("spawn = %+v", res)
	}
	req, onDisk := runner.wait(t)
	if req.Relaunch || len(req.OwnOutputs) != 0 {
		t.Errorf("fresh request = %+v", req)
	}
	if onDisk == nil || !slices.Equal(onDisk.OutputDigests, []string{"d1"}) || onDisk.Status != StatusRunning {
		t.Errorf("record on disk = %+v", onDisk)
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("no result")
	}
}

// A wait task's record is written when it claims its output (no run
// marker: a wait task is never relaunched), and again when it ends.
func TestRunTask_ClaimOutputWaitMode(t *testing.T) {
	ws := t.TempDir()
	runner := newClaimingRunner(ws, "d1")
	sp := NewSpawner(NewSubagentManager(SubagentManagerConfig{Workspace: ws, Live: NewLiveSet(), CallerAgentID: "alice", TaskRunner: runner}))
	done := make(chan *toolspec.Result, 1)
	go func() {
		res, err := sp.Spawn(context.Background(), global.SpawnRequest{Mode: global.SpawnAndWait, Label: "w", Kind: "text", Task: "write", Output: "files/a.md"})
		if err != nil {
			res = &toolspec.Result{IsError: true, ForLLM: err.Error()}
		}
		done <- res
	}()
	req, onDisk := runner.wait(t)
	if req.Relaunch || req.Takeover {
		t.Errorf("fresh request = %+v", req)
	}
	if onDisk == nil || onDisk.Mode != "wait" || onDisk.Status != StatusRunning || !slices.Equal(onDisk.OutputDigests, []string{"d1"}) {
		t.Errorf("record on disk at the claim = %+v", onDisk)
	}
	if res := <-done; res == nil || res.IsError {
		t.Fatalf("spawn = %+v", res)
	}
	dir := filepath.Join(ws, tasksSubdir)
	recs := listStatusRecords(dir)
	if len(recs) != 1 || !slices.Equal(recs[0].OutputDigests, []string{"d1"}) || recs[0].Status != StatusDone {
		t.Errorf("records = %+v", recs)
	}
	if ids := listRunUUIDs(dir); len(ids) != 0 {
		t.Errorf("run markers = %v", ids)
	}
}

// A relaunch is told so and given the digests its earlier runs claimed; a
// new claim is added to them on disk.
func TestSupervise_RelaunchOwnOutputs(t *testing.T) {
	ws := t.TempDir()
	runner := newClaimingRunner(ws, "d2")
	mgr := NewSubagentManager(SubagentManagerConfig{Workspace: ws, Live: NewLiveSet(), CallerAgentID: "alice", TaskRunner: runner})
	dir := filepath.Join(ws, tasksSubdir)
	rec := &TaskRecord{
		UUID: "u1", Name: "t", OwnerAgentID: "alice", Mode: "callback", Kind: "text", Task: "write",
		Output: "files/a.md", OutputDigests: []string{"d1"}, Channel: "cli", ChatID: "direct",
		Status: StatusRunning, CreatedAt: nowRFC(), RetryAfter: nowEpoch() - 1, ResultsPath: relResultsPath("u1"),
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeStatus(dir, rec); err != nil {
		t.Fatal(err)
	}
	if err := markRun(dir, rec.UUID); err != nil {
		t.Fatal(err)
	}
	done := make(chan *toolkit.Result, 1)
	mgr.SuperviseOnce(nowEpoch(), func(*TaskRecord) toolkit.AsyncCallback {
		return func(_ context.Context, r *toolkit.Result) { done <- r }
	})
	req, onDisk := runner.wait(t)
	if !req.Relaunch || !slices.Equal(req.OwnOutputs, []string{"d1"}) {
		t.Errorf("relaunched request = %+v", req)
	}
	if onDisk == nil || !slices.Equal(onDisk.OutputDigests, []string{"d1", "d2"}) || onDisk.Restarts != 1 {
		t.Errorf("record on disk = %+v", onDisk)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("no result")
	}
}
