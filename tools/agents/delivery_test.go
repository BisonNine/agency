/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agents

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.bison9.com/agent/toolkit"

	"go.bison9.com/agency/global"
	"go.bison9.com/agency/tools"
)

// delivery is one result a supervisor callback was handed.
type delivery struct {
	rec     *TaskRecord
	result  *toolkit.Result
	receipt func()
}

// deliveries collects what the callbacks cbFor builds are handed.
type deliveries struct {
	mu  sync.Mutex
	got []delivery
	ch  chan delivery
}

func newDeliveries() *deliveries { return &deliveries{ch: make(chan delivery, 16)} }

func (d *deliveries) cbFor(rec *TaskRecord) toolkit.AsyncCallback {
	return func(ctx context.Context, r *toolkit.Result) {
		dl := delivery{rec: rec, result: r, receipt: tools.ResultReceipt(ctx)}
		d.mu.Lock()
		d.got = append(d.got, dl)
		d.mu.Unlock()
		d.ch <- dl
	}
}

func (d *deliveries) all() []delivery {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]delivery(nil), d.got...)
}

func (d *deliveries) next(t *testing.T) delivery {
	t.Helper()
	select {
	case dl := <-d.ch:
		return dl
	case <-time.After(10 * time.Second):
		t.Fatal("no result was delivered")
		return delivery{}
	}
}

func mustRead(t *testing.T, dir, id string) *TaskRecord {
	t.Helper()
	rec, err := readStatus(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

// A task the supervisor gives up on is ended as an error, and the error is
// delivered where its result would have gone, owed until the receiving turn
// stores it. A result for an internal channel (only logged there) is
// delivered but not owed.
func TestSupervise_GiveUpDeliversTheError(t *testing.T) {
	for _, tc := range []struct {
		name, kind, channel string
		owed                bool
	}{
		{"sub-agent to a chat", "", "telegram", true},
		{"task model to a chat", TaskKindText, "telegram", true},
		{"sub-agent with no chat", "", "cli", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr, ws := newTestManager(t)
			dir := filepath.Join(ws, "tasks")
			writeInterrupted(t, dir, "g", "gives-up", global.TaskMaxRestarts, nowEpoch()-1)
			rec := mustRead(t, dir, "g")
			rec.Kind, rec.Channel = tc.kind, tc.channel
			if err := writeStatus(dir, rec); err != nil {
				t.Fatal(err)
			}

			d := newDeliveries()
			mgr.SuperviseOnce(nowEpoch(), d.cbFor)
			dl := d.next(t)

			wantErr := fmt.Sprintf("gave up after %d interrupted restarts", global.TaskMaxRestarts)
			if !dl.result.IsError || !strings.Contains(dl.result.ForLLM, wantErr) || !strings.Contains(dl.result.ForLLM, "uuid g") {
				t.Fatalf("delivered %+v, want the give-up error", dl.result)
			}
			got := mustRead(t, dir, "g")
			if got.Status != StatusError || got.Error != wantErr {
				t.Fatalf("record = %+v", got)
			}
			if got.AwaitingDelivery != tc.owed || (dl.receipt != nil) != tc.owed {
				t.Fatalf("owed = %v, receipt = %v; want %v", got.AwaitingDelivery, dl.receipt != nil, tc.owed)
			}
			if !tc.owed {
				return
			}
			dl.receipt()
			if mustRead(t, dir, "g").AwaitingDelivery {
				t.Fatal("the receipt did not clear the record")
			}
		})
	}
}

// A background result handed on to a conversation is owed on its record
// until the receiving turn calls the receipt from the call's context. A
// call whose host hands on no receipt, a result for an internal channel and
// a wait task's result are never owed.
func TestComplete_ResultOwedUntilStored(t *testing.T) {
	for _, tc := range []struct {
		name    string
		slot    bool
		channel string
		owed    bool
	}{
		{"chat with a receipt", true, "telegram", true},
		{"asked turn with a receipt", true, "agent_message", true},
		{"no receipt", false, "telegram", false},
		{"internal channel", true, "cli", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr, ws := newTestManager(t)
			ctx := context.Background()
			if tc.slot {
				ctx = tools.CallContext(ctx, tc.channel, "42")
			}
			got := make(chan context.Context, 1)
			id, err := mgr.spawnCallback(ctx, mgr.originOf(ctx), "work", "job", "", tc.channel, "42", "", "", nil,
				func(cbCtx context.Context, _ *toolkit.Result) { got <- cbCtx })
			if err != nil {
				t.Fatal(err)
			}
			cbCtx := <-got
			dir := filepath.Join(ws, "tasks")
			if rec := mustRead(t, dir, id); rec.AwaitingDelivery != tc.owed {
				t.Fatalf("awaiting delivery = %v, want %v", rec.AwaitingDelivery, tc.owed)
			}
			if !tc.owed {
				return
			}
			if tools.ResultReceipt(cbCtx) == nil {
				t.Fatal("the callback's context carries no receipt")
			}
			receipt := tools.ResultReceipt(ctx)
			if receipt == nil {
				t.Fatal("the call's context carries no receipt")
			}
			receipt()
			if mustRead(t, dir, id).AwaitingDelivery {
				t.Fatal("the receipt did not clear the record")
			}
		})
	}

	t.Run("wait task", func(t *testing.T) {
		mgr, ws := newTestManager(t)
		ctx := tools.CallContext(context.Background(), "telegram", "42")
		if _, err := mgr.Run(ctx, "work", "job", "", "telegram", "42", "", "", nil, nil); err != nil {
			t.Fatal(err)
		}
		for _, rec := range listStatusRecords(filepath.Join(ws, "tasks")) {
			if rec.AwaitingDelivery {
				t.Fatalf("wait task %s is owed a delivery", rec.UUID)
			}
		}
	})
}

// writeFinished writes the record of a finished task, as an earlier process
// left it.
func writeFinished(t *testing.T, dir string, rec *TaskRecord) {
	t.Helper()
	rec.Channel, rec.ChatID, rec.Mode = "telegram", "42", "callback"
	rec.Status, rec.CreatedAt, rec.FinishedAt = StatusDone, nowRFC(), nowRFC()
	rec.ResultsPath = relResultsPath(rec.UUID)
	if err := writeStatus(dir, rec); err != nil {
		t.Fatal(err)
	}
}

// After a restart the first pass delivers again, to the agent only, the
// result of each record still owed; a record from before the flag existed
// counts as delivered. Until the receipt comes, no later pass of the process
// delivers it again; once it has, no later process does.
func TestSupervise_RedeliversOwedResults(t *testing.T) {
	ws := t.TempDir()
	dir := filepath.Join(ws, "tasks")
	writeFinished(t, dir, &TaskRecord{UUID: "owed", Name: "report", AwaitingDelivery: true})
	writeFinished(t, dir, &TaskRecord{UUID: "owed-text", Name: "draft", Kind: TaskKindText, AwaitingDelivery: true})
	if err := writeResults(dir, &TaskResults{UUID: "owed-text", Name: "draft", Status: StatusDone, Content: "[TASK RESULT] Task 'draft': ok."}); err != nil {
		t.Fatal(err)
	}
	writeFinished(t, dir, &TaskRecord{UUID: "older", Name: "old"})

	newMgr := func(live *LiveSet) *SubagentManager {
		return NewSubagentManager(SubagentManagerConfig{Workspace: ws, Live: live, RunFull: echoRunFull, CallerAgentID: "alice"})
	}
	live := NewLiveSet()
	d := newDeliveries()
	newMgr(live).SuperviseOnce(nowEpoch(), d.cbFor)

	got := map[string]delivery{}
	for _, dl := range d.all() {
		got[dl.rec.UUID] = dl
	}
	if len(got) != 2 || got["owed"].result == nil || got["owed-text"].result == nil {
		t.Fatalf("delivered %v, want owed and owed-text", got)
	}
	for id, dl := range got {
		if !dl.result.Silent || dl.receipt == nil {
			t.Errorf("%s: silent = %v, receipt = %v; want the agent only, with a receipt", id, dl.result.Silent, dl.receipt != nil)
		}
	}
	if want := newMgr(live).completionResult(mustRead(t, dir, "owed")).ForLLM; got["owed"].result.ForLLM != want {
		t.Errorf("sub-agent result = %q, want %q", got["owed"].result.ForLLM, want)
	}
	if got["owed-text"].result.ForLLM != "[TASK RESULT] Task 'draft': ok." {
		t.Errorf("task model result = %q", got["owed-text"].result.ForLLM)
	}

	// A reload's manager in the same process: still handed on, not again.
	again := newDeliveries()
	newMgr(live).SuperviseOnce(nowEpoch(), again.cbFor)
	if n := len(again.all()); n != 0 {
		t.Fatalf("delivered %d results again in the same process", n)
	}

	got["owed"].receipt()
	got["owed-text"].receipt()
	for _, id := range []string{"owed", "owed-text"} {
		if mustRead(t, dir, id).AwaitingDelivery {
			t.Errorf("%s still owed after its receipt", id)
		}
	}

	// The next process: nothing is owed any more.
	later := newDeliveries()
	newMgr(NewLiveSet()).SuperviseOnce(nowEpoch(), later.cbFor)
	if n := len(later.all()); n != 0 {
		t.Fatalf("delivered %d stored results after a restart", n)
	}
}

// A result this process handed on is not delivered again by a pass that
// runs before the receiving turn stored it (a reload's new manager).
func TestSupervise_NoRedeliveryOfResultHandedOnHere(t *testing.T) {
	mgr, ws := newTestManager(t)
	ctx := tools.CallContext(context.Background(), "telegram", "42")
	done := make(chan struct{})
	id, err := mgr.spawnCallback(ctx, mgr.originOf(ctx), "work", "job", "", "telegram", "42", "", "", nil,
		func(context.Context, *toolkit.Result) { close(done) })
	if err != nil {
		t.Fatal(err)
	}
	<-done
	if !mustRead(t, filepath.Join(ws, "tasks"), id).AwaitingDelivery {
		t.Fatal("the result is not owed")
	}
	reloaded := NewSubagentManager(SubagentManagerConfig{Workspace: ws, Live: mgr.live, RunFull: echoRunFull})
	d := newDeliveries()
	reloaded.SuperviseOnce(nowEpoch(), d.cbFor)
	if n := len(d.all()); n != 0 {
		t.Fatalf("delivered %d results handed on in this process", n)
	}
}

// An interrupted task started in a task that was interrupted too (still
// running: waiting for its relaunch or relaunched from the beginning; given
// up; an interrupted wait; itself such a task) is ended with an error, not
// relaunched. One whose parent finished, or whose parent's record is not in
// the folder, is relaunched; one cooling down is left alone.
func TestSupervise_ChildOfInterruptedParent(t *testing.T) {
	giveUp := fmt.Sprintf(giveUpError, global.TaskMaxRestarts)
	for _, tc := range []struct {
		name       string
		parent     *TaskRecord // nil: no record
		parentRun  bool        // the parent has a run marker (relaunched first)
		retryAfter int64
		want       string // the child's status
	}{
		{"parent waits for its relaunch", &TaskRecord{Status: StatusRunning}, false, -1, StatusError},
		{"parent relaunched first", &TaskRecord{Status: StatusRunning, RetryAfter: 0}, true, -1, StatusError},
		{"parent given up", &TaskRecord{Status: StatusError, Error: giveUp, Restarts: global.TaskMaxRestarts}, false, -1, StatusError},
		{"parent an interrupted wait", &TaskRecord{Status: StatusError, Error: interruptedWaitError, Mode: "wait"}, false, -1, StatusError},
		{"parent itself orphaned", &TaskRecord{Status: StatusError, Error: orphanedChildError}, false, -1, StatusError},
		{"parent finished", &TaskRecord{Status: StatusDone}, false, -1, StatusDone},
		{"parent failed on its own", &TaskRecord{Status: StatusError, Error: "model refused"}, false, -1, StatusDone},
		{"parent record elsewhere", nil, false, -1, StatusDone},
		{"child cooling down", &TaskRecord{Status: StatusRunning}, false, 3600, StatusRunning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr, ws := newTestManager(t)
			// A relaunched parent is still running when the child is judged.
			hold := make(chan struct{})
			t.Cleanup(func() { close(hold) })
			mgr.runFull = func(ctx context.Context, agentID, task, model, card string, media []string) (*global.SyncResult, func(), error) {
				if task == interruptionNote+"\n\nplan" {
					<-hold
				}
				return echoRunFull(ctx, agentID, task, model, card, media)
			}
			dir := filepath.Join(ws, "tasks")
			if p := tc.parent; p != nil {
				p.UUID, p.Name, p.Task, p.ResultsPath = "a-parent", "parent", "plan", relResultsPath("a-parent")
				if p.Mode == "" {
					p.Mode = "callback"
				}
				if err := writeStatus(dir, p); err != nil {
					t.Fatal(err)
				}
				if tc.parentRun {
					if err := markRun(dir, p.UUID); err != nil {
						t.Fatal(err)
					}
				}
			}
			writeInterrupted(t, dir, "b-child", "child", 0, nowEpoch()+tc.retryAfter)
			child := mustRead(t, dir, "b-child")
			child.Parent = "a-parent"
			if err := writeStatus(dir, child); err != nil {
				t.Fatal(err)
			}

			d := newDeliveries()
			mgr.SuperviseOnce(nowEpoch(), d.cbFor)
			if tc.want == StatusDone {
				for dl := d.next(t); dl.rec.UUID != "b-child"; dl = d.next(t) {
				}
			}
			got := mustRead(t, dir, "b-child")
			if got.Status != tc.want {
				t.Fatalf("child = %+v, want status %s", got, tc.want)
			}
			if tc.want == StatusError {
				if got.Error != orphanedChildError || got.Restarts != 0 {
					t.Fatalf("child = %+v, want it ended unrelaunched", got)
				}
				if slices.Contains(listRunUUIDs(dir), "b-child") {
					t.Fatal("the child's run marker was left")
				}
				for _, dl := range d.all() {
					if dl.rec.UUID == "b-child" {
						t.Fatal("the ended child was delivered")
					}
				}
			}
		})
	}
}
