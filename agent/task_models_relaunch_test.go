/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.bison9.com/agent/toolkit"

	"go.bison9.com/agency/global"
	toolsagents "go.bison9.com/agency/tools/agents"
	"go.bison9.com/agency/tools/files"
)

// A relaunched call (Relaunch) replaces the output file only when it holds
// one of the task's own earlier texts (OwnOutputs); a file it did not write
// is left as it is and the text is saved under files/generated with a note.
// Missing, the file is created. The digest of the new text is claimed before
// the file is written.
func TestTaskModelHost_RelaunchOutput(t *testing.T) {
	const earlier = "the first run's text"
	for _, tc := range []struct {
		name     string
		existing string // "" = no file there
		own      []string
		wantFile string
		fallback bool
	}{
		{"own file replaced", earlier, []string{files.Digest([]byte(earlier))}, "the answer", false},
		{"own file, second digest", earlier, []string{files.Digest([]byte("a later run")), files.Digest([]byte(earlier))}, "the answer", false},
		{"file holds the second run's text", "the second run's text", []string{files.Digest([]byte(earlier)), files.Digest([]byte("the second run's text"))}, "the answer", false},
		{"no file yet", "", []string{files.Digest([]byte(earlier))}, "the answer", false},
		{"no file, nothing claimed", "", nil, "the answer", false},
		{"foreign file", "Bob's notes", []string{files.Digest([]byte(earlier))}, "Bob's notes", true},
		{"foreign file, nothing claimed", "Bob's notes", nil, "Bob's notes", true},
		{"own file edited since", earlier + " and Bob's edit", []string{files.Digest([]byte(earlier))}, earlier + " and Bob's edit", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTaskHostEnv(t, withWriter)
			if tc.existing != "" {
				e.write(t, "files/out.md", []byte(tc.existing))
			}
			var claimed []string
			req := toolsagents.TaskModelRequest{
				Kind: "text", Prompt: "write", Output: "files/out.md", Relaunch: true, OwnOutputs: tc.own,
				ClaimOutput: func(d string) {
					// Claimed before the write: the file does not hold the new text yet.
					if b, err := os.ReadFile(filepath.Join(e.workspace, "files", "out.md")); err == nil && string(b) == "the answer" {
						t.Error("claimed after the write")
					}
					claimed = append(claimed, d)
				},
			}
			if got := e.check(t, "alice", req); got != "" {
				t.Fatalf("Check = %q", got)
			}
			res, err := e.run(t, "alice", req)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if !slices.Equal(claimed, []string{files.Digest([]byte("the answer"))}) {
				t.Errorf("claimed %v", claimed)
			}
			if got := string(e.read(t, "files/out.md")); got != tc.wantFile {
				t.Errorf("file = %q, want %q", got, tc.wantFile)
			}
			if !tc.fallback {
				if len(res.Paths) != 1 || res.Paths[0] != "files/out.md" || res.Note != "" {
					t.Errorf("result = %+v", res)
				}
				return
			}
			if len(res.Paths) != 1 || !strings.HasPrefix(res.Paths[0], "files/generated/") || string(e.read(t, res.Paths[0])) != "the answer" {
				t.Fatalf("result = %+v", res)
			}
			want := "The text could not be saved to files/out.md (it already exists), so it was saved to " + res.Paths[0] + " instead."
			if res.Note != want {
				t.Errorf("note = %q, want %q", res.Note, want)
			}
		})
	}
}

// A fresh call naming an existing file is still refused, even one holding a
// digest it names; a relaunch is still refused a place its file tools may
// not write.
func TestTaskModelHost_RelaunchRefusals(t *testing.T) {
	e := newTaskHostEnv(t, withWriter)
	e.write(t, "files/taken.md", []byte("Bob's notes"))
	own := []string{files.Digest([]byte("Bob's notes"))}
	for _, tc := range []struct {
		name string
		req  toolsagents.TaskModelRequest
		want string
	}{
		{"fresh, existing", toolsagents.TaskModelRequest{Kind: "text", Prompt: "hi", Output: "files/taken.md", OwnOutputs: own}, "files/taken.md already exists; choose another path."},
		{"relaunch, outside", toolsagents.TaskModelRequest{Kind: "text", Prompt: "hi", Output: "notes.md", Relaunch: true}, "write denied: outside files"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := e.check(t, "alice", tc.req); got != tc.want {
				t.Errorf("Check = %q, want %q", got, tc.want)
			}
			if _, err := e.run(t, "alice", tc.req); err == nil || err.Error() != tc.want {
				t.Errorf("Run = %v, want %q", err, tc.want)
			}
		})
	}
	if got := string(e.read(t, "files/taken.md")); got != "Bob's notes" {
		t.Errorf("existing file changed: %q", got)
	}
}

// The crash windows of a callback task with an output file, through the
// supervisor and the real host: the task is relaunched from the record it
// left and its output file ends up holding the new run's text only, unless
// the file there is not one it wrote.
func TestSupervise_RelaunchOutputCrashWindows(t *testing.T) {
	const first = "the first run's text"
	for _, tc := range []struct {
		name     string
		existing string   // the file at the output when the process stopped
		digests  []string // the record's OutputDigests
		wantFile string
		fallback bool
	}{
		{"before the claim", "", nil, "the answer", false},
		{"after the claim, before the write", "", []string{files.Digest([]byte(first))}, "the answer", false},
		{"after the write, before done", first, []string{files.Digest([]byte(first))}, "the answer", false},
		{"during a relaunch's replace", first, []string{files.Digest([]byte(first)), files.Digest([]byte("the second run's text"))}, "the answer", false},
		{"foreign file appeared while down", "Bob's notes", []string{files.Digest([]byte(first))}, "Bob's notes", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTaskHostEnv(t, withWriter)
			e.sync()
			if tc.existing != "" {
				e.write(t, "files/out.md", []byte(tc.existing))
			}
			dir := filepath.Join(e.workspace, "tasks")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			const id = "task-1"
			rec := toolsagents.TaskRecord{
				UUID: id, Name: "draft", OwnerAgentID: "alice", Mode: "callback", Kind: "text", Task: "write",
				Output: "files/out.md", OutputDigests: tc.digests, Channel: "cli", ChatID: "direct",
				Status: toolsagents.StatusRunning, CreatedAt: time.Now().UTC().Format(time.RFC3339),
				ResultsPath: "tasks/" + id + "-results.json",
			}
			writeTaskRecord(t, dir, &rec)
			if err := os.WriteFile(filepath.Join(dir, id+".run"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			mgr := toolsagents.NewSubagentManager(toolsagents.SubagentManagerConfig{
				Workspace: e.workspace, Live: toolsagents.NewLiveSet(), CallerAgentID: "alice", TaskRunner: e.host,
			})
			done := make(chan *toolkit.Result, 1)
			mgr.SuperviseOnce(time.Now().Unix(), func(*toolsagents.TaskRecord) toolkit.AsyncCallback {
				return func(_ context.Context, r *toolkit.Result) { done <- r }
			})
			var r *toolkit.Result
			select {
			case r = <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("not relaunched")
			}
			if r.IsError || !strings.Contains(r.ForLLM, "kind text): ok.") {
				t.Fatalf("result = %+v", r)
			}
			if got := string(e.read(t, "files/out.md")); got != tc.wantFile {
				t.Errorf("file = %q, want %q", got, tc.wantFile)
			}
			if tc.fallback != strings.Contains(r.ForLLM, "Note: The text could not be saved to files/out.md (it already exists)") {
				t.Errorf("fallback %v, result %q", tc.fallback, r.ForLLM)
			}
			got := readTaskRecord(t, dir, id)
			if got.Status != toolsagents.StatusDone || got.Restarts != 1 || !slices.Contains(got.OutputDigests, files.Digest([]byte("the answer"))) {
				t.Errorf("record = %+v", got)
			}
		})
	}
}

func writeTaskRecord(t *testing.T, dir string, rec *toolsagents.TaskRecord) {
	t.Helper()
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, rec.UUID+"-status.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func readTaskRecord(t *testing.T, dir, id string) *toolsagents.TaskRecord {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, id+"-status.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rec toolsagents.TaskRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	return &rec
}

// blockingRunner runs a call on inner and then never returns until
// released: the process "dies" after the call wrote its output, before its
// task's record says it ended.
type blockingRunner struct {
	inner   toolsagents.TaskModelRunner
	ran     chan struct{}
	release chan struct{}
}

func (b *blockingRunner) Check(ctx context.Context, agentID, workspace string, req toolsagents.TaskModelRequest) error {
	return b.inner.Check(ctx, agentID, workspace, req)
}

func (b *blockingRunner) Run(ctx context.Context, agentID, workspace string, req toolsagents.TaskModelRequest) (*toolsagents.TaskModelResult, error) {
	res, err := b.inner.Run(ctx, agentID, workspace, req)
	b.ran <- struct{}{}
	<-b.release
	return res, err
}

func waitSpawn(output string) global.SpawnRequest {
	return global.SpawnRequest{Mode: global.SpawnAndWait, Label: "draft", Kind: "text", Task: "write", Output: output}
}

func newHostManager(e *taskHostEnv, runner toolsagents.TaskModelRunner) *toolsagents.Spawner {
	return toolsagents.NewSpawner(toolsagents.NewSubagentManager(toolsagents.SubagentManagerConfig{
		Workspace: e.workspace, Live: toolsagents.NewLiveSet(), CallerAgentID: "alice", TaskRunner: runner,
	}))
}

// A wait task writes its output and the process stops before the task
// ends; its turn's replay makes a fresh call with the same output, which
// takes the file over: it succeeds, the file holds only the new text and the
// task left behind is superseded. While the first task still runs in its
// process, the same call is refused.
func TestWaitTask_OutputTakenOverAfterRestart(t *testing.T) {
	e := newTaskHostEnv(t, withWriter)
	e.vendor.chatText = "the first run's text"
	e.sync()
	br := &blockingRunner{inner: e.host, ran: make(chan struct{}, 1), release: make(chan struct{})}
	first := newHostManager(e, br)
	done := make(chan error, 1)
	go func() {
		_, err := first.Spawn(context.Background(), waitSpawn("files/out.md"))
		done <- err
	}()
	t.Cleanup(func() {
		close(br.release)
		if err := <-done; err != nil {
			t.Errorf("first call: %v", err)
		}
	})
	select {
	case <-br.ran:
	case <-time.After(10 * time.Second):
		t.Fatal("the first call did not run")
	}
	if got := string(e.read(t, "files/out.md")); got != "the first run's text" {
		t.Fatalf("file after the first run = %q", got)
	}

	// Still running in its process: refused.
	res, err := first.Spawn(context.Background(), waitSpawn("files/out.md"))
	if err != nil || !res.IsError || res.ForLLM != "files/out.md already exists; choose another path." {
		t.Fatalf("while running: %+v, %v", res, err)
	}

	// The process died: a new manager over the same tasks folder.
	e.vendor.chatText = "the answer"
	res, err = newHostManager(e, e.host).Spawn(context.Background(), waitSpawn("files/out.md"))
	if err != nil || res.IsError || !strings.Contains(res.ForLLM, "- files/out.md") || strings.Contains(res.ForLLM, "Note:") {
		t.Fatalf("after the restart: %+v, %v", res, err)
	}
	if got := string(e.read(t, "files/out.md")); got != "the answer" {
		t.Errorf("file = %q, want only the new text", got)
	}
	var superseded int
	for _, p := range globTaskRecords(t, e.workspace) {
		if rec := readTaskRecord(t, filepath.Dir(p), strings.TrimSuffix(filepath.Base(p), "-status.json")); rec.Status == toolsagents.StatusCancelled && strings.HasPrefix(rec.Error, "superseded by task ") {
			superseded++
		}
	}
	if superseded != 1 {
		t.Errorf("superseded records = %d, want 1", superseded)
	}
}

// A file whose task finished is never taken over, in the same process or
// after a restart; nor is a file the task left behind did not write.
func TestWaitTask_NoTakeover(t *testing.T) {
	t.Run("finished", func(t *testing.T) {
		e := newTaskHostEnv(t, withWriter)
		e.sync()
		if res, err := newHostManager(e, e.host).Spawn(context.Background(), waitSpawn("files/out.md")); err != nil || res.IsError {
			t.Fatalf("first: %+v, %v", res, err)
		}
		for _, sp := range []*toolsagents.Spawner{newHostManager(e, e.host), newHostManager(e, e.host)} {
			res, err := sp.Spawn(context.Background(), waitSpawn("files/out.md"))
			if err != nil || !res.IsError || res.ForLLM != "files/out.md already exists; choose another path." {
				t.Errorf("second: %+v, %v", res, err)
			}
		}
	})
	t.Run("foreign file", func(t *testing.T) {
		e := newTaskHostEnv(t, withWriter)
		e.sync()
		dir := filepath.Join(e.workspace, "tasks")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		writeTaskRecord(t, dir, &toolsagents.TaskRecord{
			UUID: "left", Name: "draft", OwnerAgentID: "alice", Mode: "wait", Kind: "text", Task: "write",
			Output: "files/out.md", OutputDigests: []string{files.Digest([]byte("the first run's text"))},
			Status: toolsagents.StatusRunning, CreatedAt: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
		})
		e.write(t, "files/out.md", []byte("Bob's notes"))
		res, err := newHostManager(e, e.host).Spawn(context.Background(), waitSpawn("files/out.md"))
		if err != nil || !res.IsError || res.ForLLM != "files/out.md already exists; choose another path." {
			t.Errorf("foreign: %+v, %v", res, err)
		}
		if got := string(e.read(t, "files/out.md")); got != "Bob's notes" {
			t.Errorf("file = %q", got)
		}
		if rec := readTaskRecord(t, dir, "left"); rec.Status != toolsagents.StatusRunning {
			t.Errorf("a refused call superseded the task: %+v", rec)
		}
	})
}

func globTaskRecords(t *testing.T, workspace string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(workspace, "tasks", "*-status.json"))
	if err != nil {
		t.Fatal(err)
	}
	return paths
}
