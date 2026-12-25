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
	fail    error // returned by deliver: the message could not be handed on
}

func (r *noticeRecorder) deliver(ctx context.Context, sender string, t tools.ResultTarget, res *toolkit.Result) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail != nil {
		return r.fail
	}
	r.notices = append(r.notices, notice{sender: sender, target: t, result: res, receipt: tools.ResultReceipt(ctx)})
	return nil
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
	h := buildMaestroHarness(t, &config.MaestroConfig{Enabled: true}, rec.deliver)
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

// baseOf is the base directory of agentID's runner.
func baseOf(t *testing.T, agentID string) string {
	t.Helper()
	_, base := agentRunner(agentID)
	if base == "" {
		t.Fatalf("%s has no runner", agentID)
	}
	return base
}

// targetFor is the target completionTarget signs for task_run run id of
// project "audit" on base, called by agentID from chat c1 on telegram at
// depth 1, in task parent ("" for none) (no data directory: this process's
// key).
func targetFor(t *testing.T, base, agentID, parent, id string) json.RawMessage {
	t.Helper()
	return signedTarget(t, "", base, agentID, parent, true, id)
}

// signedTarget is targetFor with a data directory and, without chat, for a
// call with no chat to answer.
func signedTarget(t *testing.T, dataDir, base, agentID, parent string, chat bool, id string) json.RawMessage {
	t.Helper()
	ctx := toolsagents.WithSpawnDepth(context.Background(), 1)
	if parent != "" {
		ctx = hook.WithScope(ctx, hook.Scope{AgentID: agentID, Task: parent})
	}
	call := &toolspec.ToolCall{Ctx: ctx, Args: map[string]any{"project": recProject}}
	if chat {
		call.Channel, call.ChatID, call.Notify = "telegram", "c1", func(*toolspec.Result) {}
	}
	raw := completionTarget(dataDir, base, agentID, (&noticeRecorder{}).deliver)(call,
		mmaestro.CompletionInfo{Project: recProject, RunID: id, Kind: mglobal.RunKindRun})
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

// supervise runs one supervisor pass and waits for what it resumed to end.
func (h *recoveryHarness) supervise(interrupted func(taskID string, since time.Time) bool) {
	Supervise(h.cfg, h.rec.deliver, interrupted)
	waitIdle(h.t, h.runnerOf(h.t))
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
	h.writeDeadRecord(id, targetFor(t, h.base(), "alice", "", id), 0)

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
	h.writeDeadRecord(id, targetFor(t, h.base(), "alice", "", id), global.TaskMaxRestarts)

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

// TestSupervise_Abandons: a run is not resumed, and nobody is told, when its
// target was not signed by this Agency for this workspace and project
// (missing, forged, changed, or copied from elsewhere), when its agent is
// gone, has no Maestro any more or works in another workspace, or when it was
// started in a task that was itself interrupted.
// abandonID is the run TestSupervise_Abandons recovers.
const abandonID = "33333333-3333-4333-8333-333333333333"

func TestSupervise_Abandons(t *testing.T) {
	tamper := func(raw json.RawMessage, edit func(map[string]any)) json.RawMessage {
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		edit(m)
		out, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	cases := []struct {
		name   string
		target func(h *recoveryHarness) json.RawMessage
		edit   func(*config.Config)
		reason string
	}{
		{name: "no target", reason: reasonNotOurs, target: func(*recoveryHarness) json.RawMessage { return nil }},
		{
			name: "unsigned", reason: reasonNotOurs,
			target: func(*recoveryHarness) json.RawMessage {
				return json.RawMessage(`{"channel":"telegram","chat_id":"c1","agent":"alice"}`)
			},
		},
		{
			name: "agent changed", reason: reasonNotOurs,
			target: func(h *recoveryHarness) json.RawMessage {
				return tamper(targetFor(t, h.base(), "alice", "", abandonID), func(m map[string]any) { m["agent"] = "carol" })
			},
		},
		{
			name: "chat changed", reason: reasonNotOurs,
			target: func(h *recoveryHarness) json.RawMessage {
				return tamper(targetFor(t, h.base(), "alice", "", abandonID), func(m map[string]any) { m["chat_id"] = "c2" })
			},
		},
		{
			name: "signed for another workspace", reason: reasonNotOurs,
			target: func(*recoveryHarness) json.RawMessage { return targetFor(t, "/elsewhere", "alice", "", abandonID) },
		},
		{
			name: "signed by another Agency", reason: reasonNotOurs,
			target: func(h *recoveryHarness) json.RawMessage {
				return signedTarget(t, t.TempDir(), h.base(), "alice", "", true, abandonID)
			},
		},
		{name: "agent gone", reason: reasonAgentGone, target: func(h *recoveryHarness) json.RawMessage { return targetFor(t, h.base(), "bob", "", abandonID) }},
		{
			name: "maestro off", reason: reasonNoMaestro,
			target: func(h *recoveryHarness) json.RawMessage { return targetFor(t, h.base(), "alice", "", abandonID) },
			edit:   func(c *config.Config) { c.Agents.List[0].Maestro = &config.MaestroConfig{} },
		},
		{
			name: "parent interrupted", reason: reasonParentStopped,
			target: func(h *recoveryHarness) json.RawMessage { return targetFor(t, h.base(), "alice", "task-1", abandonID) },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newRecoveryHarness(t)
			const id = abandonID
			h.writeDeadRecord(id, tc.target(h), 0)
			cfg := *h.cfg
			cfg.Agents.List = append([]config.AgentConfig(nil), h.cfg.Agents.List...)
			if tc.edit != nil {
				tc.edit(&cfg)
			}
			var asked []string
			Supervise(&cfg, h.rec.deliver, func(taskID string, since time.Time) bool {
				asked = append(asked, taskID)
				return true
			})
			waitIdle(t, h.runnerOf(t))
			if n := len(h.rec.list()); n != 0 || h.dispatches() != 0 {
				t.Errorf("%d notice(s), %d dispatch(es), want none", n, h.dispatches())
			}
			if rec := h.readRecord(id); rec == nil || rec.Reason != tc.reason {
				t.Errorf("record = %+v, want reason %q", rec, tc.reason)
			}
			if tc.reason == reasonParentStopped && (len(asked) != 1 || asked[0] != "task-1") {
				t.Errorf("asked about %v, want task-1", asked)
			}
		})
	}
}

// addAgent gives the harness config another Maestro agent working in ws,
// with its tools (and runner) built; it returns the agent's sub-agent runner.
func (h *recoveryHarness) addAgent(id, ws string) *scriptedRunner {
	h.t.Helper()
	h.cfg.Agents.List = append(h.cfg.Agents.List, config.AgentConfig{ID: id, Maestro: &config.MaestroConfig{Enabled: true}})
	sr := &scriptedRunner{}
	built := tools.NamespacedProvider("maestro", GlobalProvider).Build(tools.ToolDeps{
		Cfg: h.cfg, AgentCfg: &h.cfg.Agents.List[len(h.cfg.Agents.List)-1], AgentID: id, Workspace: ws,
		Spawn: sr, ResultCallback: h.rec.deliver,
	})
	if len(built) == 0 {
		h.t.Fatalf("%s has no Maestro tools", id)
	}
	h.t.Cleanup(func() {
		runners.mu.Lock()
		delete(runners.byAgent, id)
		runners.mu.Unlock()
	})
	return sr
}

func (r *scriptedRunner) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.prompts)
}

// TestSupervise_ForeignAgentNotRun: a record in alice's workspace naming
// carol, who works elsewhere, is never run as carol, even with a target
// signed for alice's workspace: carol does not work there.
func TestSupervise_ForeignAgentNotRun(t *testing.T) {
	h := newRecoveryHarness(t)
	carol := h.addAgent("carol", t.TempDir())
	const id = "77777777-7777-4777-8777-777777777777"
	h.writeDeadRecord(id, targetFor(t, h.base(), "carol", "", id), 0)
	h.supervise(nil)
	if carol.count() != 0 || h.dispatches() != 0 || len(h.rec.list()) != 0 {
		t.Errorf("carol %d, alice %d dispatch(es), %d notice(s); want none", carol.count(), h.dispatches(), len(h.rec.list()))
	}
	if rec := h.readRecord(id); rec == nil || rec.Reason != reasonOtherWorkspace {
		t.Errorf("record = %+v, want reason %q", rec, reasonOtherWorkspace)
	}
}

// TestSupervise_SharedWorkspaceRunsAsStarter: agents sharing a workspace share
// its runs; a run carol started there resumes as carol, through carol's
// dispatcher, though alice's runner recovers it.
func TestSupervise_SharedWorkspaceRunsAsStarter(t *testing.T) {
	h := newRecoveryHarness(t)
	carol := h.addAgent("carol", h.ws)
	const id = "88888888-8888-4888-8888-888888888888"
	h.writeDeadRecord(id, targetFor(t, h.base(), "carol", "", id), 0)
	h.supervise(nil)
	got := h.rec.waitNotices(t, 1)
	if carol.count() != 1 || h.dispatches() != 0 {
		t.Errorf("carol %d, alice %d dispatch(es); want 1 and none", carol.count(), h.dispatches())
	}
	if got[0].target.Agent != "carol" {
		t.Errorf("notice to %q, want carol", got[0].target.Agent)
	}
	got[0].receipt()
	h.waitRecordGone(id)
}

// TestSupervise_NoChatResumesAsStarter: a run started with no chat to answer
// still resumes as the agent that started it, and its notice goes to nobody
// and is confirmed.
func TestSupervise_NoChatResumesAsStarter(t *testing.T) {
	h := newRecoveryHarness(t)
	carol := h.addAgent("carol", h.ws)
	const id = "99999999-9999-4999-8999-999999999999"
	h.writeDeadRecord(id, signedTarget(t, "", h.base(), "carol", "", false, id), 0)
	h.supervise(nil)
	h.waitRecordGone(id)
	if carol.count() != 1 || h.dispatches() != 0 || len(h.rec.list()) != 0 {
		t.Errorf("carol %d, alice %d dispatch(es), %d notice(s); want 1, none, none",
			carol.count(), h.dispatches(), len(h.rec.list()))
	}
}

// TestSupervise_StoppedRunIsNotAnError: an interrupted run stopped with
// task_stop is never resumed; the agent is told once, with the stopped
// notice, which is not an error.
func TestSupervise_StoppedRunIsNotAnError(t *testing.T) {
	h := newRecoveryHarness(t)
	const id = "44444444-4444-4444-8444-444444444444"
	h.writeDeadRecord(id, targetFor(t, h.base(), "alice", "", id), 0)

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

// host is the notice host of alice's runner, with Agency's data directory
// dataDir.
func (h *recoveryHarness) host(dataDir string) noticeHost {
	return noticeHost{dataDir: dataDir, base: h.base(), run: h.runnerOf(h.t), deliver: h.rec.deliver}
}

func (h *recoveryHarness) base() string { return baseOf(h.t, "alice") }

// delivery is a notice of run id on alice's base with target.
func delivery(id string, target json.RawMessage) mmaestro.Delivery {
	return mmaestro.Delivery{
		Project: recProject, RunID: id, Path: recPath, Target: target,
		Result: &toolspec.Result{ForLLM: "[TASK NOTIFICATION] done", ForUser: "Done."},
	}
}

// TestDeliverNotice_RepeatNotDeliveredTwice: Maestro hands a notice over at
// least once; while it is being handed on, a repeat is not delivered again.
// Once stored and confirmed, it is forgotten.
func TestDeliverNotice_RepeatNotDeliveredTwice(t *testing.T) {
	h := newRecoveryHarness(t)
	host := h.host("")
	const id = "55555555-5555-4555-8555-555555555555"
	d := delivery(id, targetFor(t, h.base(), "alice", "", id))
	host.deliverNotice(d)
	host.deliverNotice(d)
	got := h.rec.list()
	if len(got) != 1 {
		t.Fatalf("notices = %d, want 1", len(got))
	}
	got[0].receipt()
	handedNotices.mu.Lock()
	_, kept := handedNotices.m[noticeKey(host.base, d)]
	handedNotices.mu.Unlock()
	if kept {
		t.Error("a confirmed notice is still remembered")
	}
}

// TestDeliverNotice_Unverified: a notice whose target Agency did not sign for
// this run (in this workspace and project) is not delivered, and is confirmed
// so Maestro stops handing it over.
func TestDeliverNotice_Unverified(t *testing.T) {
	h := newRecoveryHarness(t)
	const id = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	for name, target := range map[string]json.RawMessage{
		"unsigned":       json.RawMessage(`{"channel":"telegram","chat_id":"c1","agent":"alice"}`),
		"other base":     targetFor(t, "/elsewhere", "alice", "", id),
		"empty":          nil,
		"another Agency": signedTarget(t, t.TempDir(), h.base(), "alice", "", true, id),
		"another run":    targetFor(t, h.base(), "alice", "", "abababab-abab-4bab-8bab-abababababab"),
	} {
		t.Run(name, func(t *testing.T) {
			var confirmed bool
			d := delivery(id, target)
			host := h.host("")
			host.send(d, map[string]any{}, func() { confirmed = true }, false)
			if n := len(h.rec.list()); n != 0 || !confirmed {
				t.Errorf("%d notice(s), confirmed %v; want none, confirmed", n, confirmed)
			}
		})
	}
}

// TestDeliverNotice_ResentAfterRestartIsSilent: a notice an earlier process
// handed on, not known to be stored, goes to the agent again without its chat
// summary; one recorded as stored is only confirmed.
func TestDeliverNotice_ResentAfterRestartIsSilent(t *testing.T) {
	h := newRecoveryHarness(t)
	dataDir := t.TempDir()
	host := h.host(dataDir)
	const id, id2 = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	restart := func() {
		handedNotices.mu.Lock()
		clear(handedNotices.m)
		handedNotices.mu.Unlock()
	}

	d := delivery(id, signedTarget(t, dataDir, h.base(), "alice", "", true, id))
	host.deliverNotice(d)
	restart()
	host.deliverNotice(d)
	got := h.rec.list()
	if len(got) != 2 || got[0].result.Silent || !got[1].result.Silent || got[1].result.ForLLM == "" {
		t.Fatalf("notices = %+v, want the first for the chat, the second silent", got)
	}
	got[1].receipt()
	if _, err := os.Stat(noticeMarker(dataDir, noticeKey(host.base, d))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("marker kept after confirmation: %v", err)
	}

	// Stored, then stopped before Maestro was told: only confirmed.
	d2 := delivery(id2, signedTarget(t, dataDir, h.base(), "alice", "", true, id2))
	writeMark(noticeMarker(dataDir, noticeKey(host.base, d2)), markStored)
	host.deliverNotice(d2)
	if n := len(h.rec.list()); n != 2 {
		t.Errorf("notices = %d, want no new one for a stored notice", n)
	}
	if _, err := os.Stat(noticeMarker(dataDir, noticeKey(host.base, d2))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("marker of a stored notice kept: %v", err)
	}
}

// TestDeliverNotice_PublishFailureStaysOwed: a notice that cannot be handed
// to the agent is not confirmed, so Maestro keeps it for the next process.
func TestDeliverNotice_PublishFailureStaysOwed(t *testing.T) {
	h := newRecoveryHarness(t)
	h.rec.fail = errors.New("bus closed")
	var confirmed bool
	const id = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	d := delivery(id, targetFor(t, h.base(), "alice", "", id))
	h.host("").send(d, map[string]any{}, func() { confirmed = true }, false)
	if confirmed {
		t.Error("a notice that was not handed on was confirmed")
	}
}

// TestDeliverNotice_UnidentifiedNotDelivered: a notice Maestro could not read
// (no run id) names no run its target could be checked against, so it is not
// delivered, and nothing is confirmed.
func TestDeliverNotice_UnidentifiedNotDelivered(t *testing.T) {
	h := newRecoveryHarness(t)
	host := h.host("")
	const id = "efefefef-efef-4fef-8fef-efefefefefef"
	host.deliverNotice(mmaestro.Delivery{Project: recProject, Target: targetFor(t, h.base(), "alice", "", id), Result: &toolspec.Result{ForLLM: "one"}})
	if n := len(h.rec.list()); n != 0 {
		t.Errorf("notices = %d, want none", n)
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
		Spawn: &scriptedRunner{}, ResultCallback: rec.deliver,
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
	Supervise(cfg, rec.deliver, nil)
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
