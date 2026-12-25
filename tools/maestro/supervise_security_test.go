/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package maestro

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.bison9.com/agent/toolspec"
	mglobal "go.bison9.com/maestro/global"
	mmaestro "go.bison9.com/maestro/pkg/maestro"
	"go.bison9.com/maestro/runner"

	"go.bison9.com/agency/global"
	"go.bison9.com/agency/logger"
)

// syncBuf is a log sink safe for concurrent writers.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// captureLogs sends the log to a buffer for the test.
func captureLogs(t *testing.T) *syncBuf {
	t.Helper()
	buf := &syncBuf{}
	t.Cleanup(logger.RedirectForTest(buf))
	return buf
}

// writeRecord writes a run record under runsDir.
func writeRecord(t *testing.T, runsDir string, rec runner.RunRecord) string {
	t.Helper()
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(runsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(runsDir, rec.ID+mglobal.RunRecordSuffix)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// payload is a completion payload as Maestro keeps it in a record's outbox.
func payload(t *testing.T, project, runID, path, msg string) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(runner.CallbackPayload{
		Event: "failed", Project: project, Path: path, RunID: runID, CompletedAt: time.Now(), ErrorMessage: msg,
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// owedRecord is a finished run of project "audit" whose notice for set is
// owed, its outbox entry being out.
func owedRecord(id, set string, target, out json.RawMessage) runner.RunRecord {
	started := time.Now().Add(-time.Hour)
	return runner.RunRecord{
		ID: id, Kind: mglobal.RunKindRun, Project: recProject, Path: set, TaskSets: []string{set},
		Target: target, State: mglobal.RunStateAwaitingDelivery, StartedAt: started, LastStartedAt: started,
		ConfirmDelivery: true, Notified: []string{set}, Outbox: map[string]json.RawMessage{set: out},
	}
}

// TestRecovered_NoticeNamingAnotherRun: a record whose outbox payload names
// another run, in another workspace (through the project name) or in the
// same one, is not delivered, and the other run's owed notice is untouched.
func TestRecovered_NoticeNamingAnotherRun(t *testing.T) {
	h := newRecoveryHarness(t)
	h.addAgent("carol", t.TempDir())
	carolBase := baseOf(t, "carol")
	carolRuns := filepath.Join(carolBase, mglobal.DefaultProjectsDir, recProject, mglobal.RunsDir)

	const victim = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	victimPath := writeRecord(t, carolRuns, owedRecord(victim, recPath,
		signedTarget(t, "", carolBase, "carol", "", true, victim), payload(t, recProject, victim, recPath, "carol's result")))
	const sibling = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	siblingPath := writeRecord(t, h.runsDir(), owedRecord(sibling, "other",
		targetFor(t, h.base(), "alice", "", sibling), payload(t, recProject, sibling, "other", "real")))

	rel, err := filepath.Rel(filepath.Join(h.base(), mglobal.DefaultProjectsDir), filepath.Join(carolBase, mglobal.DefaultProjectsDir, recProject))
	if err != nil {
		t.Fatal(err)
	}
	// Each forged record has a target genuinely signed for its own id, so
	// only the binding of the payload to the record stops it.
	const forged1, forged2 = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	writeRecord(t, h.runsDir(), owedRecord(forged1, recPath,
		targetFor(t, h.base(), "alice", "", forged1), payload(t, rel, victim, recPath, "x")))
	writeRecord(t, h.runsDir(), owedRecord(forged2, "other",
		targetFor(t, h.base(), "alice", "", forged2), payload(t, recProject, sibling, "other", "y")))

	// Only alice's runner recovers; carol's records are not its own.
	run := h.runnerOf(t)
	host := h.host("")
	run.Recover(runner.RecoverOptions{Resume: true, MaxResumes: global.TaskMaxRestarts, Attach: func(ri runner.RunInfo) runner.Attachment {
		return host.attach(h.cfg, nil, ri)
	}})
	waitIdle(t, run)

	if _, err := os.Stat(victimPath); err != nil {
		t.Errorf("carol's owed notice was confirmed by a record in alice's workspace: %v", err)
	}
	for _, n := range h.rec.list() {
		if strings.Contains(n.result.ForLLM, "x") && strings.Contains(n.result.ForLLM, victim) {
			t.Errorf("a notice naming carol's run was delivered: %q", n.result.ForLLM)
		}
	}
	// The sibling's own notice is the only one alice gets for it.
	for _, n := range h.rec.list() {
		if strings.Contains(n.result.ForLLM, "y") && strings.Contains(n.result.ForLLM, "dddddddd") {
			t.Errorf("a notice naming another run was delivered: %q", n.result.ForLLM)
		}
	}
	if rec := h.readRecord(sibling); rec == nil && len(h.rec.list()) == 0 {
		t.Errorf("the sibling's owed notice was lost: record gone (%s) and nothing delivered", siblingPath)
	}
}

// TestSupervise_AbandonLoggedOnce: a record that is not resumed is reported
// in the log once per process, not on every supervisor pass.
func TestSupervise_AbandonLoggedOnce(t *testing.T) {
	logs := captureLogs(t)
	h := newRecoveryHarness(t)
	const id = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
	h.writeDeadRecord(id, json.RawMessage(`{"agent":"alice"}`), 0)
	for range 3 {
		h.supervise(nil)
	}
	if n := strings.Count(logs.String(), "Maestro run interrupted by a restart is not resumed"); n != 1 {
		t.Errorf("logged %d times, want once", n)
	}
}

// TestDeliverNotice_FailedHandoverNotSilent: a notice that never reached the
// agent is not taken for a repeat after a restart: the chat gets its summary.
func TestDeliverNotice_FailedHandoverNotSilent(t *testing.T) {
	h := newRecoveryHarness(t)
	dataDir := t.TempDir()
	host := h.host(dataDir)
	const id = "ffffffff-ffff-4fff-8fff-ffffffffffff"
	d := delivery(id, signedTarget(t, dataDir, h.base(), "alice", "", true, id))
	h.rec.fail = errors.New("bus closed")
	host.deliverNotice(d)
	handedNotices.mu.Lock()
	clear(handedNotices.m)
	handedNotices.mu.Unlock()
	h.rec.fail = nil
	host.deliverNotice(d)
	got := h.rec.list()
	if len(got) != 1 || got[0].result.Silent {
		t.Fatalf("notices = %+v, want one for the chat", got)
	}
}

// keyPath is the signing key's path in dataDir.
func keyPath(dataDir string) string {
	return filepath.Join(dataDir, global.InternalDir, targetKeyFile)
}

// forgetKeys drops the cached keys, as a new process starts without them.
func forgetKeys(t *testing.T) {
	t.Helper()
	targetKeys.mu.Lock()
	clear(targetKeys.m)
	targetKeys.mu.Unlock()
}

// TestTargetKey_MissingIsNotForgery: checking never makes a key; with the key
// gone, a signed record is neither resumed nor given up nor dropped, its
// notice stays owed, and the log names the key.
func TestTargetKey_MissingIsNotForgery(t *testing.T) {
	logs := captureLogs(t)
	h := newRecoveryHarness(t)
	dataDir := t.TempDir()
	const running = "12121212-1212-4121-8121-121212121212"
	const owed = "34343434-3434-4343-8343-343434343434"
	runningTarget := signedTarget(t, dataDir, h.base(), "alice", "", true, running)
	target := signedTarget(t, dataDir, h.base(), "alice", "", true, owed)
	if err := os.Remove(keyPath(dataDir)); err != nil {
		t.Fatal(err)
	}
	forgetKeys(t)

	h.writeDeadRecord(running, runningTarget, 0)
	owedPath := writeRecord(t, h.runsDir(), owedRecord(owed, "other", target, payload(t, recProject, owed, "other", "done")))

	run := h.runnerOf(t)
	host := h.host(dataDir)
	for range 2 {
		run.Recover(runner.RecoverOptions{Resume: true, MaxResumes: global.TaskMaxRestarts, Attach: func(ri runner.RunInfo) runner.Attachment {
			return host.attach(h.cfg, nil, ri)
		}})
		waitIdle(t, run)
	}
	if _, err := os.Stat(keyPath(dataDir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("checking made a key: %v", err)
	}
	if h.dispatches() != 0 || len(h.rec.list()) != 0 {
		t.Errorf("%d dispatch(es), %d notice(s); want none", h.dispatches(), len(h.rec.list()))
	}
	if rec := h.readRecord(running); rec == nil || rec.Reason != reasonUnchecked {
		t.Errorf("running record = %+v, want kept with reason %q", rec, reasonUnchecked)
	}
	data, err := os.ReadFile(owedPath)
	if err != nil || !strings.Contains(string(data), `"outbox"`) {
		t.Errorf("owed notice dropped: %s (%v)", data, err)
	}
	if n := strings.Count(logs.String(), "is missing"); n != 1 {
		t.Errorf("key problem logged %d times, want once", n)
	}

	// The live path leaves it owed too.
	var confirmed bool
	if host.send(delivery(owed, target), map[string]any{}, func() { confirmed = true }, false) || confirmed {
		t.Error("a notice that could not be checked was handed on or confirmed")
	}
}

// TestTargetKey_Damaged: an empty or short key file is reported with its
// path and what to do, and no target verifies or is signed with it.
func TestTargetKey_Damaged(t *testing.T) {
	for name, content := range map[string]string{"empty": "", "short": "abcd", "not hex": strings.Repeat("z", 64)} {
		t.Run(name, func(t *testing.T) {
			dataDir := t.TempDir()
			if err := os.MkdirAll(filepath.Dir(keyPath(dataDir)), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(keyPath(dataDir), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			var tg target
			run := runRef{Project: recProject, RunID: "r1"}
			err := signTarget(dataDir, "/b", run, &tg)
			var ke *keyError
			if !errors.As(err, &ke) || !strings.Contains(err.Error(), keyPath(dataDir)) || !strings.Contains(err.Error(), "remove it") {
				t.Errorf("sign: %v, want a key error naming the file and the fix", err)
			}
			if err := verifyTarget(dataDir, "/b", run, target{Nonce: "n", Tag: "t"}); !errors.As(err, &ke) {
				t.Errorf("verify: %v, want a key error", err)
			}
		})
	}
}

// TestTargetKey_CreatedWholeOnce: concurrent first uses make one key, whole,
// with secret modes, and leave no temporary file.
func TestTargetKey_CreatedWholeOnce(t *testing.T) {
	dataDir := t.TempDir()
	keys := make([][]byte, 8)
	var wg sync.WaitGroup
	for i := range keys {
		wg.Go(func() {
			k, err := loadTargetKey(dataDir, true)
			if err != nil {
				t.Error(err)
			}
			keys[i] = k
		})
	}
	wg.Wait()
	for _, k := range keys[1:] {
		if !bytes.Equal(k, keys[0]) {
			t.Fatal("two keys were made")
		}
	}
	raw, err := os.ReadFile(keyPath(dataDir))
	if err != nil || string(raw) != hex.EncodeToString(keys[0]) {
		t.Errorf("key file = %q (%v)", raw, err)
	}
	entries, err := os.ReadDir(filepath.Dir(keyPath(dataDir)))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("internal folder holds %d entries, want the key only", len(entries))
	}
	if fi, err := os.Stat(keyPath(dataDir)); err != nil || fi.Mode().Perm()&0o077 != 0 {
		t.Errorf("key mode = %v (%v), want no group or other access", fi.Mode().Perm(), err)
	}
}

// TestCompletionTarget_SignsMaestrosNames: the target is signed for the run
// Maestro names (its project as the directory is named, its id and kind),
// not for the project argument as the caller typed it.
func TestCompletionTarget_SignsMaestrosNames(t *testing.T) {
	h := newRecoveryHarness(t)
	const id = "78787878-7878-4878-8878-787878787878"
	raw := completionTarget("", h.base(), "alice", h.rec.deliver)(callFor("AUDIT"),
		mmaestro.CompletionInfo{Project: recProject, RunID: id, Kind: mglobal.RunKindDispatch})
	tg, err := openTarget("", h.base(), runRef{Project: recProject, RunID: id}, raw)
	if err != nil || tg.Kind != mglobal.RunKindDispatch {
		t.Errorf("target %+v, %v; want a dispatch's target that verifies for %s", tg, err, recProject)
	}
	if _, err := openTarget("", h.base(), runRef{Project: "AUDIT", RunID: id}, raw); err == nil {
		t.Error("the target verifies for the argument as typed")
	}
}

// TestSupervise_ProjectRenamedWhileStopped: a run whose project was renamed
// while Agency was stopped is not resumed, and the reason says why.
func TestSupervise_ProjectRenamedWhileStopped(t *testing.T) {
	h := newRecoveryHarness(t)
	const id = "56565656-5656-4565-8565-565656565656"
	h.writeDeadRecord(id, targetFor(t, h.base(), "alice", "", id), 0)
	projects := filepath.Join(h.base(), mglobal.DefaultProjectsDir)
	if err := os.Rename(filepath.Join(projects, recProject), filepath.Join(projects, "audit2")); err != nil {
		t.Fatal(err)
	}
	h.supervise(nil)
	path := filepath.Join(projects, "audit2", mglobal.RunsDir, id+mglobal.RunRecordSuffix)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rec runner.RunRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Reason != reasonNotOurs || !strings.Contains(rec.Reason, "renamed") || h.dispatches() != 0 {
		t.Errorf("record = %+v, %d dispatch(es); want not resumed, reason naming a rename", rec, h.dispatches())
	}
}

// callFor is a task_run call on project from chat c1 on telegram.
func callFor(project string) *toolspec.ToolCall {
	return &toolspec.ToolCall{
		Ctx: context.Background(), Args: map[string]any{"project": project},
		Channel: "telegram", ChatID: "c1", Notify: func(*toolspec.Result) {},
	}
}
