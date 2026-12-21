/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package maestro

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.bison9.com/agent/hook"
	"go.bison9.com/agent/toolkit"
	"go.bison9.com/agent/toolspec"
	mglobal "go.bison9.com/maestro/global"
	mmaestro "go.bison9.com/maestro/pkg/maestro"
	"go.bison9.com/maestro/runner"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/global"
	"go.bison9.com/agency/tools"
	toolsagents "go.bison9.com/agency/tools/agents"
)

// notice is one completion notice the agent loop was handed.
type notice struct {
	sender  string
	target  tools.ResultTarget
	result  *toolkit.Result
	receipt func()
}

// noticeRecorder stands in for the agent loop's late-result delivery
// (ToolDeps.ResultCallback): it keeps each notice and its receipt, which the
// test calls as the loop does once the message is stored.
type noticeRecorder struct {
	mu      sync.Mutex
	notices []notice
}

func (r *noticeRecorder) callback(sender string, t tools.ResultTarget) toolkit.AsyncCallback {
	return func(ctx context.Context, res *toolkit.Result) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.notices = append(r.notices, notice{sender: sender, target: t, result: res, receipt: tools.ResultReceipt(ctx)})
	}
}

func (r *noticeRecorder) list() []notice {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]notice(nil), r.notices...)
}

// waitNotices waits until at least n notices were handed on.
func (r *noticeRecorder) waitNotices(t *testing.T, n int) []notice {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if got := r.list(); len(got) >= n {
			return got
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("got %d notice(s), want %d", len(r.list()), n)
	return nil
}

// recoveryHarness is a Maestro harness with the loop's late-result delivery,
// and one waiting task in project "audit", task set "main".
type recoveryHarness struct {
	*maestroHarness
	rec *noticeRecorder
}

const (
	recProject = "audit"
	recPath    = "main"
)

func newRecoveryHarness(t *testing.T) *recoveryHarness {
	t.Helper()
	rec := &noticeRecorder{}
	h := buildMaestroHarness(t, &config.MaestroConfig{Enabled: true}, rec.callback)
	h.call("maestro_project_create", map[string]any{"name": recProject, "title": "Audit", "disclaimer_template": "none"}, false)
	h.createTaskSet(recProject, recPath)
	h.callJSON("maestro_task_create", map[string]any{"project": recProject, "path": recPath, "title": "Worker", "type": "test", "prompt": "Do the work."})
	return &recoveryHarness{maestroHarness: h, rec: rec}
}

func (h *recoveryHarness) runsDir() string {
	return filepath.Join(h.ws, "maestro", mglobal.DefaultProjectsDir, recProject, mglobal.RunsDir)
}

func (h *recoveryHarness) recordPath(id string) string {
	return filepath.Join(h.runsDir(), id+mglobal.RunRecordSuffix)
}

// targetFor is the target completionTarget records for a call by agentID from
// chat c1 on telegram at depth 1, in task parent ("" for none).
func targetFor(t *testing.T, agentID, parent string) json.RawMessage {
	t.Helper()
	ctx := toolsagents.WithSpawnDepth(context.Background(), 1)
	if parent != "" {
		ctx = hook.WithScope(ctx, hook.Scope{AgentID: agentID, Task: parent})
	}
	raw := completionTarget(agentID, (&noticeRecorder{}).callback)(&toolspec.ToolCall{
		Ctx: ctx, Channel: "telegram", ChatID: "c1", Notify: func(*toolspec.Result) {},
	})
	if raw == nil {
		t.Fatal("no completion target")
	}
	return raw
}

// writeDeadRecord leaves the record of a run whose process stopped while it
// ran the task set: what a restart or a reboot leaves behind (nobody holds its
// lock). It started an hour ago, past the resume delay.
func (h *recoveryHarness) writeDeadRecord(id string, target json.RawMessage, resumes int) {
	h.t.Helper()
	started := time.Now().Add(-time.Hour)
	rec := runner.RunRecord{
		ID: id, Kind: mglobal.RunKindRun, Project: recProject, Path: recPath,
		TaskSets: []string{recPath}, Target: target, State: mglobal.RunStateRunning,
		Resumes: resumes, StartedAt: started, LastStartedAt: started, ConfirmDelivery: true,
	}
	data, err := json.Marshal(rec)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := os.MkdirAll(h.runsDir(), 0o700); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(h.recordPath(id), data, 0o600); err != nil {
		h.t.Fatal(err)
	}
}

// readRecord reads a run record, nil when it is gone.
func (h *recoveryHarness) readRecord(id string) *runner.RunRecord {
	h.t.Helper()
	data, err := os.ReadFile(h.recordPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		h.t.Fatal(err)
	}
	var rec runner.RunRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		h.t.Fatal(err)
	}
	return &rec
}

// waitRecordGone waits until the run's record is removed.
func (h *recoveryHarness) waitRecordGone(id string) {
	h.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for h.readRecord(id) != nil {
		if time.Now().After(deadline) {
			h.t.Fatalf("record of run %s not removed: %+v", id, h.readRecord(id))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (h *recoveryHarness) supervise(interrupted func(agentID, taskID string, since time.Time) bool) {
	Supervise(h.cfg, h.rec.callback, interrupted)
}

func (h *recoveryHarness) dispatches() int {
	h.runner.mu.Lock()
	defer h.runner.mu.Unlock()
	return len(h.runner.prompts)
}

// TestSupervise_ResumesInterruptedRun: a run cut off by the process stopping is
// resumed by the supervisor with the context its call had (depth), its
// completion reaches the conversation that started it exactly once, and
// Maestro is told it was delivered only once the message is stored.
func TestSupervise_ResumesInterruptedRun(t *testing.T) {
	h := newRecoveryHarness(t)
	const id = "11111111-1111-4111-8111-111111111111"
	h.writeDeadRecord(id, targetFor(t, "alice", ""), 0)

	h.supervise(nil)
	got := h.rec.waitNotices(t, 1)
	n := got[0]
	if n.sender != noticeSender {
		t.Errorf("sender = %q, want %q", n.sender, noticeSender)
	}
	want := tools.ResultTarget{Channel: "telegram", ChatID: "c1", Agent: "alice", Depth: 1}
	if n.target != want {
		t.Errorf("target = %+v, want %+v", n.target, want)
	}
	if n.result.IsError || !strings.Contains(n.result.ForLLM, "event: completed") ||
		!strings.Contains(n.result.ForLLM, "Resumed 1 time(s) after an interruption.") {
		t.Errorf("notice = %+v", n.result)
	}
	if h.dispatches() != 1 {
		t.Errorf("dispatches = %d, want 1", h.dispatches())
	}
	h.runner.mu.Lock()
	depth := h.runner.depths[0]
	h.runner.mu.Unlock()
	if depth != 1 {
		t.Errorf("worker dispatched at depth %d, want the call's 1", depth)
	}

	// Until the message is stored, Maestro keeps the notice.
	waitIdle(t, h.runnerOf(t))
	if rec := h.readRecord(id); rec == nil || rec.State != mglobal.RunStateAwaitingDelivery {
		t.Fatalf("record before the receipt = %+v, want awaiting delivery", rec)
	}
	if n.receipt == nil {
		t.Fatal("the notice carries no receipt")
	}
	n.receipt()
	h.waitRecordGone(id)

	// Another pass finds nothing to do.
	h.supervise(nil)
	time.Sleep(100 * time.Millisecond)
	if len(h.rec.list()) != 1 || h.dispatches() != 1 {
		t.Errorf("after a second pass: %d notice(s), %d dispatch(es), want 1 and 1", len(h.rec.list()), h.dispatches())
	}
}

// runnerOf is the harness agent's cached runner.
func (h *maestroHarness) runnerOf(t *testing.T) *runner.Runner {
	t.Helper()
	runners.mu.Lock()
	defer runners.mu.Unlock()
	e := runners.byAgent["alice"]
	if e == nil {
		t.Fatal("alice has no runner")
	}
	return e.runner
}

// TestSupervise_GivesUpAfterLimit: a run interrupted as often as the task
// supervisor allows is not resumed again; the agent gets one interrupted
// notice, an error, and nothing runs.
func TestSupervise_GivesUpAfterLimit(t *testing.T) {
	h := newRecoveryHarness(t)
	const id = "22222222-2222-4222-8222-222222222222"
	h.writeDeadRecord(id, targetFor(t, "alice", ""), global.TaskMaxRestarts)

	h.supervise(nil)
	got := h.rec.waitNotices(t, 1)
	if !got[0].result.IsError || !strings.Contains(got[0].result.ForLLM, "event: interrupted") ||
		!strings.Contains(got[0].result.ForLLM, "call task_run") {
		t.Errorf("notice = %+v", got[0].result)
	}
	// Passes before and after the message is stored do not give the agent
	// a second notice.
	h.supervise(nil)
	got[0].receipt()
	h.supervise(nil)
	time.Sleep(100 * time.Millisecond)
	if n := len(h.rec.list()); n != 1 {
		t.Errorf("notices = %d, want 1", n)
	}
	if h.dispatches() != 0 {
		t.Errorf("dispatches = %d, want none", h.dispatches())
	}
	if rec := h.readRecord(id); rec == nil || rec.State != mglobal.RunStateGivenUp || len(rec.Outbox) != 0 {
		t.Errorf("record = %+v, want given up with nothing owed", rec)
	}
}

// TestSupervise_Abandons: a run whose agent is gone, has no Maestro any more,
// or was started in a task that was itself interrupted is not resumed, and
// nobody is told.
func TestSupervise_Abandons(t *testing.T) {
	cases := []struct {
		name   string
		agent  string
		parent string
		edit   func(*config.Config)
		reason string
	}{
		{name: "agent gone", agent: "bob", reason: reasonAgentGone},
		{
			name: "maestro off", agent: "alice", reason: reasonNoMaestro,
			edit: func(c *config.Config) { c.Agents.List[0].Maestro = &config.MaestroConfig{} },
		},
		{name: "parent interrupted", agent: "alice", parent: "task-1", reason: reasonParentStopped},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newRecoveryHarness(t)
			const id = "33333333-3333-4333-8333-333333333333"
			h.writeDeadRecord(id, targetFor(t, tc.agent, tc.parent), 0)
			cfg := *h.cfg
			cfg.Agents.List = append([]config.AgentConfig(nil), h.cfg.Agents.List...)
			if tc.edit != nil {
				tc.edit(&cfg)
			}
			var asked []string
			Supervise(&cfg, h.rec.callback, func(agentID, taskID string, since time.Time) bool {
				asked = append(asked, agentID+"/"+taskID)
				return true
			})
			time.Sleep(100 * time.Millisecond)
			if n := len(h.rec.list()); n != 0 || h.dispatches() != 0 {
				t.Errorf("%d notice(s), %d dispatch(es), want none", n, h.dispatches())
			}
			if rec := h.readRecord(id); rec == nil || rec.Reason != tc.reason {
				t.Errorf("record = %+v, want reason %q", rec, tc.reason)
			}
			if tc.parent != "" && (len(asked) != 1 || asked[0] != "alice/task-1") {
				t.Errorf("asked about %v, want the parent task of alice", asked)
			}
		})
	}
}

// TestSupervise_StoppedRunIsNotAnError: an interrupted run stopped with
// task_stop is never resumed; the agent is told once, with the stopped
// notice, which is not an error.
func TestSupervise_StoppedRunIsNotAnError(t *testing.T) {
	h := newRecoveryHarness(t)
	const id = "44444444-4444-4444-8444-444444444444"
	h.writeDeadRecord(id, targetFor(t, "alice", ""), 0)

	out := h.callJSON("maestro_task_stop", map[string]any{"project": recProject, "path": recPath})
	runs, ok := out["runs"].([]any)
	if !ok || len(runs) != 1 {
		t.Fatalf("task_stop = %+v, want one run", out)
	}
	run, ok := runs[0].(map[string]any)
	if !ok {
		t.Fatalf("run is %T, want an object", runs[0])
	}
	if st := run["state"]; st != mglobal.StopStateStopped {
		t.Fatalf("state = %v, want %s", st, mglobal.StopStateStopped)
	}

	h.supervise(nil)
	got := h.rec.waitNotices(t, 1)
	if got[0].result.IsError || !strings.Contains(got[0].result.ForLLM, "stopped by task_stop") {
		t.Errorf("notice = %+v, want a stopped notice that is not an error", got[0].result)
	}
	got[0].receipt()
	h.supervise(nil)
	time.Sleep(100 * time.Millisecond)
	if n := len(h.rec.list()); n != 1 || h.dispatches() != 0 {
		t.Errorf("%d notice(s), %d dispatch(es), want 1 and none", n, h.dispatches())
	}
}

// TestTaskStop_NothingRunning: task_stop on a project with nothing running
// says so and changes nothing.
func TestTaskStop_NothingRunning(t *testing.T) {
	h := newRecoveryHarness(t)
	out := h.callJSON("maestro_task_stop", map[string]any{"project": recProject})
	if msg, ok := out["message"].(string); !ok || msg != "Nothing is running in project "+recProject+"." {
		t.Errorf("task_stop = %+v", out)
	}
}

// TestDeliverNotice_RepeatNotDeliveredTwice: Maestro hands a notice over at
// least once; the agent gets it once, and a repeat after it was stored is
// confirmed again without a second message.
func TestDeliverNotice_RepeatNotDeliveredTwice(t *testing.T) {
	h := newRecoveryHarness(t)
	d := mmaestro.Delivery{
		Project: recProject, RunID: "55555555-5555-4555-8555-555555555555", Path: recPath,
		Target: targetFor(t, "alice", ""), Result: &toolspec.Result{ForLLM: "[TASK NOTIFICATION] done"},
	}
	run := h.runnerOf(t)
	deliverNotice("base-repeat", run, h.rec.callback, d)
	deliverNotice("base-repeat", run, h.rec.callback, d)
	got := h.rec.list()
	if len(got) != 1 {
		t.Fatalf("notices = %d, want 1", len(got))
	}
	got[0].receipt()
	deliverNotice("base-repeat", run, h.rec.callback, d)
	if n := len(h.rec.list()); n != 1 {
		t.Errorf("notices after the receipt = %d, want 1", n)
	}
	// The same run and task set under another base directory is another notice.
	deliverNotice("base-other", run, h.rec.callback, d)
	if n := len(h.rec.list()); n != 2 {
		t.Errorf("notices = %d, want 2", n)
	}
}

// TestTaskRun_NoticeConfirmedOnReceipt: a run started in a turn tells the
// agent through the loop's late-result delivery, not the call's own Notify,
// and Maestro keeps the notice until the message is stored.
func TestTaskRun_NoticeConfirmedOnReceipt(t *testing.T) {
	h := newRecoveryHarness(t)
	tl, ok := h.tools["maestro_task_run"].(toolkit.AsyncExecutor)
	if !ok {
		t.Fatal("task_run is not asynchronous")
	}
	var notified int
	ctx := tools.CallContext(context.Background(), "telegram", "c1")
	res := tl.ExecuteAsync(ctx, map[string]any{"project": recProject, "path": recPath},
		func(context.Context, *toolkit.Result) { notified++ })
	if res == nil || res.IsError {
		t.Fatalf("task_run = %+v", res)
	}
	got := h.rec.waitNotices(t, 1)
	if notified != 0 {
		t.Errorf("the call's Notify got %d notice(s), want none", notified)
	}
	if got[0].target.Agent != "alice" || got[0].target.ChatID != "c1" || got[0].result.IsError {
		t.Errorf("notice = %+v", got[0])
	}
	waitIdle(t, h.runnerOf(t))
	entries, err := os.ReadDir(h.runsDir())
	if err != nil {
		t.Fatal(err)
	}
	var id string
	for _, e := range entries {
		if name, found := strings.CutSuffix(e.Name(), mglobal.RunRecordSuffix); found {
			id = name
		}
	}
	if id == "" {
		t.Fatal("no record kept before the receipt")
	}
	got[0].receipt()
	h.waitRecordGone(id)
}

// TestTaskRun_WithoutLateResultsUsesNotify: outside the agent loop (no
// ResultCallback) a run's notice goes to the call's Notify as before, and
// nothing waits for a receipt.
func TestTaskRun_WithoutLateResultsUsesNotify(t *testing.T) {
	h := newMaestroHarness(t)
	h.call("maestro_project_create", map[string]any{"name": recProject, "title": "Audit", "disclaimer_template": "none"}, false)
	h.createTaskSet(recProject, recPath)
	h.callJSON("maestro_task_create", map[string]any{"project": recProject, "path": recPath, "title": "Worker", "type": "test", "prompt": "Do the work."})
	tl, ok := h.tools["maestro_task_run"].(toolkit.AsyncExecutor)
	if !ok {
		t.Fatal("task_run is not asynchronous")
	}
	done := make(chan *toolkit.Result, 1)
	ctx := tools.CallContext(context.Background(), "telegram", "c1")
	tl.ExecuteAsync(ctx, map[string]any{"project": recProject, "path": recPath},
		func(_ context.Context, r *toolkit.Result) { done <- r })
	select {
	case r := <-done:
		if r.IsError || !strings.Contains(r.ForLLM, "event: completed") {
			t.Errorf("notice = %+v", r)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("no notice")
	}
	waitIdle(t, h.runnerOf(t))
	entries, err := os.ReadDir(filepath.Join(h.ws, "maestro", mglobal.DefaultProjectsDir, recProject, mglobal.RunsDir))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), mglobal.RunRecordSuffix) {
			t.Errorf("record %s kept although nothing confirms delivery", e.Name())
		}
	}
}

// TestSupervise_AgentWithoutMaestro: an agent without Maestro has no runner,
// so the supervisor leaves its directory alone.
func TestSupervise_AgentWithoutMaestro(t *testing.T) {
	ws := t.TempDir()
	cfg := &config.Config{Agents: config.AgentsConfig{List: []config.AgentConfig{{ID: "bob"}}}}
	rec := &noticeRecorder{}
	built := tools.NamespacedProvider("maestro", GlobalProvider).Build(tools.ToolDeps{
		Cfg: cfg, AgentCfg: &cfg.Agents.List[0], AgentID: "bob", Workspace: ws,
		Spawn: &scriptedRunner{}, ResultCallback: rec.callback,
	})
	if len(built) != 0 {
		t.Fatalf("an agent without Maestro got %d Maestro tools", len(built))
	}
	runsDir := filepath.Join(ws, "maestro", mglobal.DefaultProjectsDir, recProject, mglobal.RunsDir)
	if err := os.MkdirAll(runsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(runsDir, "66666666-6666-4666-8666-666666666666"+mglobal.RunRecordSuffix)
	data := []byte(`{"id":"66666666-6666-4666-8666-666666666666","kind":"run","project":"audit","task_sets":["main"],"state":"running"}`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	Supervise(cfg, rec.callback, nil)
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(data) {
		t.Errorf("record changed: %s (%v)", after, err)
	}
	if n := len(rec.list()); n != 0 {
		t.Errorf("notices = %d, want none", n)
	}
	runners.mu.Lock()
	_, has := runners.byAgent["bob"]
	runners.mu.Unlock()
	if has {
		t.Error("an agent without Maestro has a runner")
	}
}
