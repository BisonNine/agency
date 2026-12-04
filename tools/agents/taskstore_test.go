/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agents

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.bison9.com/agent/toolkit"

	"go.bison9.com/agency/global"
)

// echoRunFull is a fake full-pipeline runner that returns the task text as the
// worker's output, so results reference the task.
func echoRunFull(_ context.Context, _, task, _, _ string, _ []string) (*global.SyncResult, func(), error) {
	return &global.SyncResult{Content: task, Iterations: 1}, func() {}, nil
}

func newTestManager(t *testing.T) (*SubagentManager, string) {
	t.Helper()
	ws := t.TempDir()
	mgr := NewSubagentManager(SubagentManagerConfig{
		Workspace: ws,
		Live:      NewLiveSet(),
		RunFull:   echoRunFull,
	})
	return mgr, ws
}

// TestSpawn_NoRunnerIsUnavailable verifies that a manager built without the
// full-pipeline runner fails both spawn paths with ErrSpawnUnavailable (the
// error RunSync already returned) instead of running the task some other way:
// the wait path returns an error result and the callback path records the
// error on the task and still fires the callback.
func TestSpawn_NoRunnerIsUnavailable(t *testing.T) {
	ws := t.TempDir()
	mgr := NewSubagentManager(SubagentManagerConfig{Workspace: ws, Live: NewLiveSet()})
	wantErr := global.ErrSpawnUnavailable.Error()

	res, err := mgr.Run(context.Background(), "work", "job", "", "cli", "direct", "", "", nil, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res == nil || !res.IsError || !strings.Contains(res.ForLLM, wantErr) {
		t.Fatalf("wait spawn without runner: want error result wrapping %q, got %+v", wantErr, res)
	}

	done := make(chan *toolkit.Result, 1)
	id, err := mgr.SpawnCallback("work", "job", "", "cli", "direct", "", "", nil,
		func(_ context.Context, r *toolkit.Result) { done <- r }, 0)
	if err != nil {
		t.Fatalf("SpawnCallback: %v", err)
	}
	select {
	case res = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("callback not invoked")
	}
	if res == nil || !res.IsError || !strings.Contains(res.ForLLM, wantErr) {
		t.Fatalf("callback spawn without runner: want error result wrapping %q, got %+v", wantErr, res)
	}
	st, err := mgr.TaskStatus(id)
	if err != nil {
		t.Fatalf("TaskStatus: %v", err)
	}
	if st.Status != StatusError || !strings.Contains(st.Error, wantErr) {
		t.Errorf("task status = %q / %q, want error wrapping %q", st.Status, st.Error, wantErr)
	}
	if _, err := os.Stat(runPath(filepath.Join(ws, "tasks"), id)); !os.IsNotExist(err) {
		t.Errorf("run marker should be removed after the failed spawn")
	}
}

func TestSpawnCallback_Lifecycle(t *testing.T) {
	mgr, ws := newTestManager(t)
	dir := filepath.Join(ws, "tasks")

	done := make(chan *toolkit.Result, 1)
	id, err := mgr.SpawnCallback("the work", "job1", "", "cli", "direct", "", "", nil,
		func(_ context.Context, r *toolkit.Result) { done <- r }, 0)
	if err != nil {
		t.Fatalf("SpawnCallback error: %v", err)
	}
	if id == "" {
		t.Fatal("expected a non-empty uuid")
	}
	if _, err := os.Stat(statusPath(dir, id)); err != nil {
		t.Fatalf("status file not written: %v", err)
	}

	var res *toolkit.Result
	select {
	case res = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("callback not invoked")
	}
	if res == nil || res.IsError {
		t.Fatalf("expected success pointer, got %+v", res)
	}

	st, statusErr := mgr.TaskStatus(id)
	if statusErr != nil {
		t.Fatalf("TaskStatus: %v", statusErr)
	}
	if st.Status != StatusDone {
		t.Errorf("status = %q, want done", st.Status)
	}
	if _, err := os.Stat(resultsPath(dir, id)); err != nil {
		t.Errorf("results file not written: %v", err)
	}
	if _, err := os.Stat(runPath(dir, id)); !os.IsNotExist(err) {
		t.Errorf("run marker should be removed after completion")
	}
}

func TestTaskStatus_Unknown(t *testing.T) {
	mgr, _ := newTestManager(t)
	st, err := mgr.TaskStatus("does-not-exist")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if st.Status != StatusUnknown {
		t.Errorf("status = %q, want unknown", st.Status)
	}
}

func TestTaskList_ReturnsTasks(t *testing.T) {
	mgr, _ := newTestManager(t)
	done := make(chan *toolkit.Result, 1)
	if _, err := mgr.SpawnCallback("w", "listed", "", "cli", "direct", "", "", nil,
		func(_ context.Context, r *toolkit.Result) { done <- r }, 0); err != nil {
		t.Fatalf("spawn: %v", err)
	}
	<-done
	list, err := mgr.TaskList()
	if err != nil {
		t.Fatalf("TaskList: %v", err)
	}
	if len(list) != 1 || list[0].Name != "listed" {
		t.Fatalf("unexpected list: %+v", list)
	}
}

// writeInterrupted writes a status record + .run marker simulating a task that
// was interrupted (no live worker), with the given restarts and retryAfter.
func writeInterrupted(t *testing.T, dir, id, name string, restarts int, retryAfter int64) {
	t.Helper()
	rec := &TaskRecord{
		UUID: id, Name: name, Mode: "callback", Task: "echo me",
		Channel: "cli", ChatID: "direct", Status: StatusRunning,
		CreatedAt: nowRFC(), Restarts: restarts, RetryAfter: retryAfter,
		ResultsPath: relResultsPath(id),
	}
	if err := writeStatus(dir, rec); err != nil {
		t.Fatal(err)
	}
	if err := markRun(dir, id); err != nil {
		t.Fatal(err)
	}
}

func TestSupervise_RelaunchesInterruptedTask(t *testing.T) {
	mgr, ws := newTestManager(t)
	dir := filepath.Join(ws, "tasks")
	writeInterrupted(t, dir, "uuid-relaunch", "r", 0, nowEpoch()-1)

	done := make(chan *toolkit.Result, 1)
	mgr.SuperviseOnce(nowEpoch(), func(_ *TaskRecord) toolkit.AsyncCallback {
		return func(_ context.Context, r *toolkit.Result) { done <- r }
	})

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("interrupted task was not relaunched/completed")
	}
	st, err := mgr.TaskStatus("uuid-relaunch")
	if err != nil {
		t.Fatalf("TaskStatus: %v", err)
	}
	if st.Status != StatusDone {
		t.Errorf("status = %q, want done", st.Status)
	}
	if st.Restarts != 1 {
		t.Errorf("restarts = %d, want 1", st.Restarts)
	}
}

func TestSupervise_GivesUpAfterMaxRestarts(t *testing.T) {
	mgr, ws := newTestManager(t)
	dir := filepath.Join(ws, "tasks")
	writeInterrupted(t, dir, "uuid-giveup", "g", global.TaskMaxRestarts, nowEpoch()-1)

	mgr.SuperviseOnce(nowEpoch(), func(*TaskRecord) toolkit.AsyncCallback { return nil })

	st, err := mgr.TaskStatus("uuid-giveup")
	if err != nil {
		t.Fatalf("TaskStatus: %v", err)
	}
	if st.Status != StatusError {
		t.Errorf("status = %q, want error", st.Status)
	}
	if _, err := os.Stat(runPath(dir, "uuid-giveup")); !os.IsNotExist(err) {
		t.Errorf("run marker should be removed after giving up")
	}
}

func TestSupervise_RespectsCooldown(t *testing.T) {
	mgr, ws := newTestManager(t)
	dir := filepath.Join(ws, "tasks")
	writeInterrupted(t, dir, "uuid-cooldown", "c", 0, nowEpoch()+3600) // not yet eligible

	mgr.SuperviseOnce(nowEpoch(), func(*TaskRecord) toolkit.AsyncCallback {
		t.Fatal("task should not be relaunched while cooling down")
		return nil
	})

	st, err := mgr.TaskStatus("uuid-cooldown")
	if err != nil {
		t.Fatalf("TaskStatus: %v", err)
	}
	if st.Status != StatusRunning {
		t.Errorf("status = %q, want running (untouched)", st.Status)
	}
}
