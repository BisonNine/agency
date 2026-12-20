/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agents

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.bison9.com/agent/toolkit"
	"go.bison9.com/agent/toolspec"

	"go.bison9.com/agency/global"
)

// output is refused without kind and with a kind that saves no text, before
// anything runs.
func TestSpawn_OutputRefusals(t *testing.T) {
	runner := &fakeTaskRunner{res: &TaskModelResult{Model: "fast"}}
	sp, _ := newTaskSpawner(t, runner)
	for _, tc := range []struct {
		name string
		req  global.SpawnRequest
	}{
		{"without kind", global.SpawnRequest{Mode: global.SpawnAndWait, Task: "write", Output: "files/a.md"}},
		{"image", global.SpawnRequest{Mode: global.SpawnAndWait, Kind: "image", Task: "draw", Output: "files/a.png"}},
		{"tts", global.SpawnRequest{Mode: global.SpawnAndWait, Kind: "tts", Task: "hi", Output: "files/a.mp3"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := mustSpawn(t, sp, context.Background(), tc.req)
			if !res.IsError || res.ForLLM != OutputKindsRefusal {
				t.Errorf("result = %+v, want %q", res, OutputKindsRefusal)
			}
		})
	}
	if len(runner.runs) != 0 {
		t.Errorf("a refused call ran: %+v", runner.runs)
	}
	// Spaces alone are no output.
	if res := mustSpawn(t, sp, context.Background(), global.SpawnRequest{Mode: global.SpawnAndWait, Kind: "image", Task: "draw", Output: "  "}); res.IsError {
		t.Errorf("blank output refused: %+v", res)
	}
}

func TestOutputAllowed(t *testing.T) {
	for kind, want := range map[string]bool{TaskKindText: true, TaskKindSTT: true, TaskKindImage: false, TaskKindTTS: false, "": false} {
		if got := OutputAllowed(kind); got != want {
			t.Errorf("OutputAllowed(%q) = %v, want %v", kind, got, want)
		}
	}
}

// The tool's output argument reaches the runner trimmed, and is kept on the
// task record, so a relaunched call saves where the first was asked to.
func TestSpawnTask_OutputKeptOnRecord(t *testing.T) {
	runner := &fakeTaskRunner{res: &TaskModelResult{Model: "fast", Paths: []string{"files/drafts/a.md"}, Text: "text"}}
	sp, ws := newTaskSpawner(t, runner)
	defs := GlobalProvider.RegisterTools(toolspec.Deps{Spawn: sp})
	done := make(chan *toolspec.Result, 1)
	out, err := defs[0].Handler(&toolspec.ToolCall{Ctx: context.Background(), Args: map[string]any{
		"task": "write", "kind": "text", "name": "draft", "output": " files/drafts/a.md ",
	}, Notify: func(r *toolspec.Result) { done <- r }})
	if err != nil || out.IsError || !out.Async {
		t.Fatalf("ack = %+v, %v", out, err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("no callback")
	}
	runner.mu.Lock()
	runs := runner.runs
	runner.mu.Unlock()
	if len(runs) != 1 || runs[0].Output != "files/drafts/a.md" {
		t.Fatalf("runner got %+v", runs)
	}
	recs, err := filepath.Glob(filepath.Join(ws, "tasks", "*"+statusSuf))
	if err != nil {
		t.Fatal(err)
	}
	var rec *TaskRecord
	for _, p := range recs {
		if r, err := readStatus(filepath.Dir(p), strings.TrimSuffix(filepath.Base(p), statusSuf)); err == nil && r.Name == "draft" {
			rec = r
		}
	}
	if rec == nil || rec.Output != "files/drafts/a.md" {
		t.Fatalf("record = %+v", rec)
	}
	if got := taskRequestOf(rec); got.Output != "files/drafts/a.md" || got.Kind != "text" || got.Prompt != "write" {
		t.Errorf("replayed request = %+v", got)
	}
}

// taskRequestOf carries every argument of a task-model call.
func TestTaskRequestOf_EveryField(t *testing.T) {
	rec := &TaskRecord{
		Kind: "stt", Model: "whisper", Task: "names: Bob", Files: []string{"files/a.ogg"},
		Media: []string{"media://x"}, Voice: "nova", Format: "mp3", Output: "files/t.md",
	}
	want := TaskModelRequest{
		Kind: "stt", Model: "whisper", Prompt: "names: Bob", Files: []string{"files/a.ogg"},
		Media: []string{"media://x"}, Voice: "nova", Format: "mp3", Output: "files/t.md",
	}
	got := taskRequestOf(rec)
	if got.Kind != want.Kind || got.Model != want.Model || got.Prompt != want.Prompt || got.Files[0] != want.Files[0] ||
		got.Media[0] != want.Media[0] || got.Voice != want.Voice || got.Format != want.Format || got.Output != want.Output {
		t.Errorf("taskRequestOf = %+v, want %+v", got, want)
	}
}

// A note on where the output went reaches both the model's result and the
// chat's block; without one neither has a Note line.
func TestRecordTaskResults_Note(t *testing.T) {
	sp, _ := newTaskSpawner(t, &fakeTaskRunner{})
	rec := &TaskRecord{UUID: "u1", Name: "draft", Kind: "text"}
	note := "The text could not be saved to files/a.md (it already exists), so it was saved to files/generated/d/text-1.md instead."
	r := sp.mgr.recordTaskResults(rec, &TaskModelResult{Model: "fast", Paths: []string{"files/generated/d/text-1.md"}, Note: note}, nil)
	if !strings.Contains(r.ForLLM, "Note: "+note) || !strings.Contains(r.ForUser, "Note: "+note) {
		t.Errorf("result = %+v", r)
	}
	r = sp.mgr.recordTaskResults(&TaskRecord{UUID: "u2", Name: "plain", Kind: "text"}, &TaskModelResult{Model: "fast", Paths: []string{"files/a.md"}}, nil)
	if strings.Contains(r.ForLLM, "Note:") || strings.Contains(r.ForUser, "Note:") || !strings.Contains(r.ForLLM, "- files/a.md") {
		t.Errorf("result without a note = %+v", r)
	}
}

// The schema offers output, and the description and model text tell a
// model what a kind call is.
func TestSpawnToolText(t *testing.T) {
	props, ok := spawnToolSchema()["properties"].(map[string]any)
	if !ok {
		t.Fatal("no properties")
	}
	desc := func(name string) string {
		arg, ok := props[name].(map[string]any)
		if !ok {
			t.Fatalf("no %s argument", name)
		}
		s, ok := arg["description"].(string)
		if !ok {
			t.Fatalf("%s has no description", name)
		}
		return s
	}
	if d := desc("output"); !strings.Contains(d, "kind text or stt") || !strings.Contains(d, "must not exist") {
		t.Errorf("output = %q", d)
	}
	if d := desc("model"); !strings.Contains(d, "Without kind") || !strings.Contains(d, "With kind text") || !strings.Contains(d, "exactly as written with kind") || !strings.Contains(d, "never the provider's API model string") {
		t.Errorf("model = %q", d)
	}
	for _, want := range []string{"NOT a subagent", "never to save a file", "'output'", "different 'model'"} {
		if !strings.Contains(spawnToolDescription, want) {
			t.Errorf("description lacks %q", want)
		}
	}
}

// A relaunched task-model record runs with its output, and a record written
// before output existed (no "output" key) still loads and runs without one.
func TestSupervise_RelaunchKeepsOutput(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		raw          bool
	}{
		{"with output", "files/minutes.md", false},
		{"older record", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeTaskRunner{res: &TaskModelResult{Model: "whisper", Paths: []string{"files/minutes.md"}, Text: "heard"}}
			sp, ws := newTaskSpawner(t, runner)
			dir := filepath.Join(ws, "tasks")
			id := "uuid-" + strings.ReplaceAll(tc.name, " ", "-")
			if tc.raw {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				raw := `{"uuid":"` + id + `","name":"t","owner_agent_id":"alice","mode":"callback","kind":"stt",` +
					`"task":"names: Bob","files":["files/a.ogg"],"model":"whisper","channel":"cli","chat_id":"direct",` +
					`"status":"running","created_at":"` + nowRFC() + `","restarts":0,"retry_after":` + strconv.FormatInt(nowEpoch()-1, 10) +
					`,"results_path":"` + relResultsPath(id) + `"}`
				if err := os.WriteFile(statusPath(dir, id), []byte(raw), 0o600); err != nil {
					t.Fatal(err)
				}
			} else {
				rec := &TaskRecord{
					UUID: id, Name: "t", OwnerAgentID: "alice", Mode: "callback", Kind: "stt",
					Task: "names: Bob", Files: []string{"files/a.ogg"}, Model: "whisper", Output: tc.output,
					Channel: "cli", ChatID: "direct", Status: StatusRunning, CreatedAt: nowRFC(),
					RetryAfter: nowEpoch() - 1, ResultsPath: relResultsPath(id),
				}
				if err := writeStatus(dir, rec); err != nil {
					t.Fatal(err)
				}
			}
			if err := markRun(dir, id); err != nil {
				t.Fatal(err)
			}
			done := make(chan *toolkit.Result, 1)
			sp.mgr.SuperviseOnce(nowEpoch(), func(*TaskRecord) toolkit.AsyncCallback {
				return func(_ context.Context, r *toolkit.Result) { done <- r }
			})
			select {
			case r := <-done:
				if r.IsError || !strings.Contains(r.ForLLM, "kind stt): ok.") {
					t.Fatalf("result = %+v", r)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("not relaunched")
			}
			runner.mu.Lock()
			got := runner.runs
			runner.mu.Unlock()
			if len(got) != 1 || got[0].Output != tc.output || got[0].Kind != "stt" || got[0].Prompt != "names: Bob" {
				t.Errorf("runner got %+v, want output %q", got, tc.output)
			}
		})
	}
}
