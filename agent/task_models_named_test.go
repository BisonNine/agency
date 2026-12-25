/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.bison9.com/agent/modelspec"
	"go.bison9.com/agent/toolspec"

	"go.bison9.com/agency/agentreg"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/global"
	toolsagents "go.bison9.com/agency/tools/agents"
	"go.bison9.com/agency/tools/files"
)

// grokName is a model name as an operator writes it on the Models page:
// spaces, parentheses and capitals.
const grokName = "Grok None (thinking off)"

// withOwnModels gives Alice chat-a and Grok as her own models; Grok is in no
// task-model list.
func withOwnModels(cfg *config.Config) {
	cfg.Models = append(cfg.Models, modelspec.Model{ModelName: grokName, Model: "grok-wire", Provider: "p", Enabled: true})
	cfg.Agents.List[0].Models = []string{"chat-a", grokName}
}

// A text call may name a model in Generate text or one of the agent's own
// models, matched as a spawn's worker model is; it runs on that one model,
// under its model name.
func TestTaskModelHost_NamedTextModel(t *testing.T) {
	for _, tc := range []struct {
		name, model, want, wire string
	}{
		{"in Generate text", "chat-b", "chat-b", "chat-b-wire"},
		{"in Generate text, other case", " CHAT-B ", "chat-b", "chat-b-wire"},
		{"own model", grokName, grokName, "grok-wire"},
		{"own model, case, quotes and spaces", "  “grok none   (THINKING off)” ", grokName, "grok-wire"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTaskHostEnv(t, withOwnModels)
			req := toolsagents.TaskModelRequest{Kind: "text", Model: tc.model, Prompt: "write"}
			if got := e.check(t, "alice", req); got != "" {
				t.Fatalf("Check = %q", got)
			}
			res, err := e.run(t, "alice", req)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if res.Model != tc.want || len(res.Attempts) != 0 || res.Text != "the answer" || len(res.Paths) != 1 {
				t.Fatalf("result = %+v, want model %q", res, tc.want)
			}
			if calls := e.vendor.calls(); len(calls) != 1 || !strings.Contains(e.vendor.lastBody(), `"`+tc.wire+`"`) {
				t.Errorf("vendor calls = %v, last body %s; want one call to %s", calls, e.vendor.lastBody(), tc.wire)
			}
			if string(e.read(t, res.Paths[0])) != "the answer" {
				t.Errorf("file = %q", e.read(t, res.Paths[0]))
			}
		})
	}
}

// Without model, a text call runs on Generate text in order, never on the
// agent's own models.
func TestTaskModelHost_NoModelKeepsTextList(t *testing.T) {
	e := newTaskHostEnv(t, withOwnModels)
	e.vendor.fail["chat-a-wire"] = http.StatusServiceUnavailable
	e.vendor.fail["chat-b-wire"] = http.StatusServiceUnavailable
	res, err := e.run(t, "alice", toolsagents.TaskModelRequest{Kind: "text", Prompt: "hi"})
	if err == nil || len(res.Attempts) != 2 || res.Attempts[0].Model != "chat-a" || res.Attempts[1].Model != "chat-b" {
		t.Fatalf("result = %+v, %v; want both Generate text models tried and failed", res, err)
	}
	for _, body := range e.vendor.bodies {
		if strings.Contains(body, "grok-wire") {
			t.Errorf("an own model was called without being named: %s", body)
		}
	}
}

// With subagents.models set, the own models a text call may name are those
// worker models only, not the agent's chat models.
func TestTaskModelHost_OwnModelsAreWorkerModels(t *testing.T) {
	e := newTaskHostEnv(t, withOwnModels, func(cfg *config.Config) {
		cfg.Models = append(cfg.Models, modelspec.Model{ModelName: "worker-x", Model: "worker-x-wire", Provider: "p", Enabled: true})
		cfg.Agents.List[0].Subagents = &config.SubagentsConfig{Models: []string{"worker-x"}}
	})
	res, err := e.run(t, "alice", toolsagents.TaskModelRequest{Kind: "text", Model: "worker-x", Prompt: "hi"})
	if err != nil || res.Model != "worker-x" {
		t.Fatalf("worker model: %+v, %v", res, err)
	}
	want := `Model "` + grokName + `" can't be used for text; use one of these, by id or by model name exactly as written:` + listed(`"chat-a", "chat-b", "worker-x"`)
	if got := e.check(t, "alice", toolsagents.TaskModelRequest{Kind: "text", Model: grokName, Prompt: "hi"}); got != want {
		t.Errorf("chat model with worker models set = %q, want %q", got, want)
	}
}

// A name nothing matches is refused at Check, and by Run before any call,
// with every name the call could use: for text the Generate text models then
// the agent's own, each once; for another kind that kind's list.
func TestTaskModelHost_UnknownModelListsNames(t *testing.T) {
	e := newTaskHostEnv(t, withOwnModels)
	e.write(t, "files/clip.ogg", []byte("OggS"))
	for _, tc := range []struct {
		req  toolsagents.TaskModelRequest
		want string
	}{
		{
			toolsagents.TaskModelRequest{Kind: "text", Model: "grok-none", Prompt: "hi"},
			`Model "grok-none" can't be used for text; use one of these, by id or by model name exactly as written:` + listed(`"chat-a", "chat-b", "`+grokName+`"`),
		},
		{
			toolsagents.TaskModelRequest{Kind: "image", Model: "dall-e", Prompt: "draw"},
			`Model "dall-e" can't be used for images; use one of these, by id or by model name exactly as written:` + listed(`"chat-a", "imgapi", "claude"`),
		},
		{
			toolsagents.TaskModelRequest{Kind: "tts", Model: "nope", Prompt: "hi"},
			`Model "nope" can't be used for speech; use one of these, by id or by model name exactly as written:` + listed(`"tts-1", "gemini-tts", "eleven"`),
		},
		{
			toolsagents.TaskModelRequest{Kind: "stt", Model: "nope", Files: []string{"files/clip.ogg"}},
			`Model "nope" can't be used for transcription; use one of these, by id or by model name exactly as written:` + listed(`"whisper", "eleven"`),
		},
	} {
		if got := e.check(t, "alice", tc.req); got != tc.want {
			t.Errorf("%s Check = %q, want %q", tc.req.Kind, got, tc.want)
		}
		if _, err := e.run(t, "alice", tc.req); err == nil || err.Error() != tc.want {
			t.Errorf("%s Run = %v, want %q", tc.req.Kind, err, tc.want)
		}
	}
	if calls := e.vendor.calls(); len(calls) != 0 {
		t.Errorf("a refused call reached the vendor: %v", calls)
	}
}

// The provider's API model string of a model the call could use names no
// model: it is refused like an unknown name, and nothing reaches the vendor.
func TestTaskModelHost_APIModelStringRefused(t *testing.T) {
	e := newTaskHostEnv(t, withOwnModels)
	for _, model := range []string{"chat-b-wire", "GROK-WIRE"} {
		req := toolsagents.TaskModelRequest{Kind: "text", Model: model, Prompt: "hi"}
		want := `Model "` + model + `" can't be used for text; use one of these, by id or by model name exactly as written:` + listed(`"chat-a", "chat-b", "`+grokName+`"`)
		if got := e.check(t, "alice", req); got != want {
			t.Errorf("Check(%q) = %q, want %q", model, got, want)
		}
		if _, err := e.run(t, "alice", req); err == nil || err.Error() != want {
			t.Errorf("Run(%q) = %v, want %q", model, err, want)
		}
	}
	if calls := e.vendor.calls(); len(calls) != 0 {
		t.Errorf("a refused call reached the vendor: %v", calls)
	}
}

// image, tts and stt take only their own list: an own model is refused.
func TestTaskModelHost_OwnModelOnlyForText(t *testing.T) {
	e := newTaskHostEnv(t, withOwnModels)
	e.write(t, "files/clip.ogg", []byte("OggS"))
	for _, tc := range []struct {
		req  toolsagents.TaskModelRequest
		kind string
	}{
		{toolsagents.TaskModelRequest{Kind: "image", Model: grokName, Prompt: "draw"}, "images"},
		{toolsagents.TaskModelRequest{Kind: "tts", Model: grokName, Prompt: "hi"}, "speech"},
		{toolsagents.TaskModelRequest{Kind: "stt", Model: grokName, Files: []string{"files/clip.ogg"}}, "transcription"},
	} {
		got := e.check(t, "alice", tc.req)
		prefix := `Model "` + grokName + `" can't be used for ` + tc.kind + "; use one of these, by id or by model name exactly as written:"
		if !strings.HasPrefix(got, prefix) || strings.Count(got, grokName) != 1 {
			t.Errorf("%s = %q, want a refusal not listing the own model", tc.req.Kind, got)
		}
	}
}

// A listed model that can't be called (disabled on the Models page, or its
// provider gone) is refused when named, and left out of the names listed; an
// own model that is disabled is too.
func TestTaskModelHost_UnusableNamedModel(t *testing.T) {
	e := newTaskHostEnv(t, withOwnModels)
	e.cfg.Models = append(e.cfg.Models, modelspec.Model{ModelName: "orphan", Model: "orphan-wire", Provider: "nobody", Enabled: true})
	e.cfg.TaskModels.TextModels = []config.TaskModelRef{{Model: "chat-a"}, {Model: "chat-b"}, {Model: "orphan"}}
	for i := range e.cfg.Models {
		if e.cfg.Models[i].ModelName == "chat-b" || e.cfg.Models[i].ModelName == grokName {
			e.cfg.Models[i].Enabled = false
		}
	}
	for _, model := range []string{"chat-b", "orphan", grokName} {
		want := `Model "` + model + `" can't be used for text; use one of these, by id or by model name exactly as written:` + listed(`"chat-a"`)
		if got := e.check(t, "alice", toolsagents.TaskModelRequest{Kind: "text", Model: model, Prompt: "hi"}); got != want {
			t.Errorf("%s = %q, want %q", model, got, want)
		}
	}
}

// Named with nothing the call could use: the refusal says no model is
// available; with no model named the old sentence stands.
func TestTaskModelHost_NamedWithNothingAvailable(t *testing.T) {
	e := newTaskHostEnv(t)
	e.cfg.TaskModels.ImageModels = nil
	if got := e.check(t, "alice", toolsagents.TaskModelRequest{Kind: "image", Model: "x", Prompt: "draw"}); got != `Model "x" can't be used for images: no model is available for images.` {
		t.Errorf("named = %q", got)
	}
	if got := e.check(t, "alice", toolsagents.TaskModelRequest{Kind: "image", Prompt: "draw"}); got != "No model in Generate images; add one on the Task models page." {
		t.Errorf("unnamed = %q", got)
	}
}

// The text grant still decides: without it an own model is refused too.
func TestTaskModelHost_OwnModelNeedsTextGrant(t *testing.T) {
	e := newTaskHostEnv(t, withOwnModels)
	e.cfg.Agents.List[0].TaskModels = &config.AgentTaskModels{Image: true}
	if got := e.check(t, "alice", toolsagents.TaskModelRequest{Kind: "text", Model: grokName, Prompt: "hi"}); got != "Alice is not allowed to use task models for text." {
		t.Errorf("no text grant = %q", got)
	}
	if _, err := e.run(t, "alice", toolsagents.TaskModelRequest{Kind: "text", Model: grokName, Prompt: "hi"}); err == nil {
		t.Error("Run went ahead without the text grant")
	}
	if calls := e.vendor.calls(); len(calls) != 0 {
		t.Errorf("vendor called: %v", calls)
	}
}

// The spawner newSpawner builds, for an agent and for its clone, lets a text
// call name the agent's own model and runs it there.
func TestNewSpawner_TextCallOnOwnModel(t *testing.T) {
	e := newTaskHostEnv(t, withOwnModels)
	reg := e.al.GetRegistry()
	cloneID, err := reg.CreateClone("alice")
	if err != nil {
		t.Fatal(err)
	}
	e.sync()
	for _, id := range []string{"alice", cloneID} {
		inst, ok := reg.Get(id)
		if !ok {
			t.Fatalf("no agent %s", id)
		}
		sp := e.al.newSpawner(inst, "alice", e.cfg, e.al.spawnCandidates, func(string, string) bool { return true })
		res, err := sp.Spawn(context.Background(), global.SpawnRequest{Mode: global.SpawnAndWait, Label: "cmp", Kind: "text", Model: "grok none (thinking off)", Task: "write"})
		if err != nil || res.IsError || !strings.Contains(res.ForLLM, "Model: "+grokName) {
			t.Errorf("%s: %+v, %v", id, res, err)
		}
		res, err = sp.Spawn(context.Background(), global.SpawnRequest{Mode: global.SpawnAndWait, Label: "bad", Kind: "text", Model: "grok-none", Task: "write"})
		if err != nil || !res.IsError || !strings.Contains(res.ForLLM, "\n  "+grokName) {
			t.Errorf("%s unknown model: %+v, %v", id, res, err)
		}
	}
}

// withWriter gives Alice file_write, which output needs.
func withWriter(cfg *config.Config) {
	cfg.Agents.List[0].Tools = append(cfg.Agents.List[0].Tools, "file_write")
}

// output: a text or transcript is saved at the path asked for, folders
// created, and nowhere else; the result names it.
func TestTaskModelHost_Output(t *testing.T) {
	for _, tc := range []struct {
		name string
		req  toolsagents.TaskModelRequest
		want string
	}{
		{"text", toolsagents.TaskModelRequest{Kind: "text", Prompt: "write", Output: "files/drafts/alice/a.md"}, "the answer"},
		{"text, spaces around", toolsagents.TaskModelRequest{Kind: "text", Prompt: "write", Output: "  files/b.txt "}, "the answer"},
		{"stt", toolsagents.TaskModelRequest{Kind: "stt", Files: []string{"files/clip.ogg"}, Output: "files/minutes/bob.md"}, "hello from the audio"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTaskHostEnv(t, withWriter)
			e.write(t, "files/clip.ogg", []byte("OggS"))
			if got := e.check(t, "alice", tc.req); got != "" {
				t.Fatalf("Check = %q", got)
			}
			res, err := e.run(t, "alice", tc.req)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			out := strings.TrimSpace(tc.req.Output)
			if len(res.Paths) != 1 || res.Paths[0] != out || res.Note != "" || res.Text != tc.want {
				t.Fatalf("result = %+v, want the text at %s", res, out)
			}
			if got := string(e.read(t, out)); got != tc.want {
				t.Errorf("file = %q", got)
			}
			if _, err := os.Stat(filepath.Join(e.workspace, "files", "generated")); !os.IsNotExist(err) {
				t.Errorf("files/generated written too: %v", err)
			}
		})
	}
}

// A long text is cut in the result naming the output file.
func TestTaskModelHost_OutputCutNamesFile(t *testing.T) {
	e := newTaskHostEnv(t, withWriter)
	e.vendor.chatText = strings.Repeat("x", 30)
	e.cfg.TaskModels.ResultTextChars = 10
	res, err := e.run(t, "alice", toolsagents.TaskModelRequest{Kind: "text", Prompt: "write", Output: "files/long.md"})
	if err != nil || res.Text != strings.Repeat("x", 10)+"\n[cut at 10 characters; full text in files/long.md]" {
		t.Fatalf("result = %+v, %v", res, err)
	}
}

// The output refusals, at Check and at Run before any call: a kind that
// saves no text, no file-writing tool, a file or folder already there, and
// places the agent may not write.
func TestTaskModelHost_OutputRefusals(t *testing.T) {
	e := newTaskHostEnv(t, withWriter)
	e.write(t, "files/taken.md", []byte("Bob's notes"))
	if err := os.MkdirAll(filepath.Join(e.workspace, "files", "folder"), 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(e.workspace, "files", "out")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		req   toolsagents.TaskModelRequest
		tools []string
		want  string
	}{
		{"image", toolsagents.TaskModelRequest{Kind: "image", Prompt: "draw", Output: "files/a.png"}, nil, "output can only be used with kind text or stt."},
		{"tts", toolsagents.TaskModelRequest{Kind: "tts", Prompt: "hi", Output: "files/a.mp3"}, nil, "output can only be used with kind text or stt."},
		{"no file_write", toolsagents.TaskModelRequest{Kind: "text", Prompt: "hi", Output: "files/a.md"}, []string{"file_read_bytes", "agent_spawn", "file_edit"}, "output needs the file_write tool, which Alice doesn't have."},
		{"exists", toolsagents.TaskModelRequest{Kind: "text", Prompt: "hi", Output: "files/taken.md"}, nil, "files/taken.md already exists; choose another path."},
		{"folder", toolsagents.TaskModelRequest{Kind: "text", Prompt: "hi", Output: "files/folder"}, nil, "files/folder already exists; choose another path."},
		{"out of the workspace", toolsagents.TaskModelRequest{Kind: "text", Prompt: "hi", Output: "../a.md"}, nil, "write denied: outside files"},
		{"outside the write folder", toolsagents.TaskModelRequest{Kind: "text", Prompt: "hi", Output: "notes.md"}, nil, "write denied: outside files"},
		{"absolute path elsewhere", toolsagents.TaskModelRequest{Kind: "text", Prompt: "hi", Output: filepath.Join(outside, "a.md")}, nil, "write denied: outside files"},
		{"through a link out", toolsagents.TaskModelRequest{Kind: "text", Prompt: "hi", Output: "files/out/a.md"}, nil, "write denied: files/out/a.md resolves outside files"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e.cfg.Agents.List[0].Tools = []string{"file_read_bytes", "agent_spawn", "file_write"}
			if tc.tools != nil {
				e.cfg.Agents.List[0].Tools = tc.tools
			}
			if got := e.check(t, "alice", tc.req); got != tc.want {
				t.Errorf("Check = %q, want %q", got, tc.want)
			}
			if _, err := e.run(t, "alice", tc.req); err == nil || err.Error() != tc.want {
				t.Errorf("Run = %v, want %q", err, tc.want)
			}
		})
	}
	if calls := e.vendor.calls(); len(calls) != 0 {
		t.Errorf("a refused call reached the vendor: %v", calls)
	}
	if got := string(e.read(t, "files/taken.md")); got != "Bob's notes" {
		t.Errorf("existing file changed: %q", got)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Errorf("written outside: %v, %v", entries, err)
	}
}

// When the output can't be written at save time (it appeared during the
// call, or its folder is read-only), the text is saved under files/generated
// and the result says so; the file that appeared is left as it was.
func TestTaskModelHost_OutputFallback(t *testing.T) {
	t.Run("appeared during the call", func(t *testing.T) {
		e := newTaskHostEnv(t, withWriter)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			e.write(t, "files/race.md", []byte("Bob got here first"))
			e.vendor.handle(w, r)
		}))
		t.Cleanup(srv.Close)
		e.cfg.Providers[0].BaseURL = srv.URL + "/v1"
		res, err := e.run(t, "alice", toolsagents.TaskModelRequest{Kind: "text", Prompt: "write", Output: "files/race.md"})
		if err != nil || len(res.Paths) != 1 || !strings.HasPrefix(res.Paths[0], "files/generated/") {
			t.Fatalf("result = %+v, %v", res, err)
		}
		want := "The text could not be saved to files/race.md (it already exists), so it was saved to " + res.Paths[0] + " instead."
		if res.Note != want {
			t.Errorf("note = %q, want %q", res.Note, want)
		}
		if string(e.read(t, res.Paths[0])) != "the answer" || string(e.read(t, "files/race.md")) != "Bob got here first" {
			t.Error("the text or the file that appeared is wrong")
		}
	})
	t.Run("read-only folder", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root writes into a read-only folder")
		}
		e := newTaskHostEnv(t, withWriter)
		ro := filepath.Join(e.workspace, "files", "ro")
		if err := os.MkdirAll(ro, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(ro, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Chmod(ro, 0o700); err != nil {
				t.Error(err)
			}
		})
		e.write(t, "files/clip.ogg", []byte("OggS"))
		res, err := e.run(t, "alice", toolsagents.TaskModelRequest{Kind: "stt", Files: []string{"files/clip.ogg"}, Output: "files/ro/t.md"})
		if err != nil || len(res.Paths) != 1 || !strings.Contains(res.Paths[0], "/transcript-") {
			t.Fatalf("result = %+v, %v", res, err)
		}
		want := "The text could not be saved to files/ro/t.md (permission denied), so it was saved to " + res.Paths[0] + " instead."
		if res.Note != want {
			t.Errorf("note = %q, want %q", res.Note, want)
		}
		if string(e.read(t, res.Paths[0])) != "hello from the audio" {
			t.Error("the transcript is not in the fallback file")
		}
	})
	t.Run("fallback fails too", func(t *testing.T) {
		e := newTaskHostEnv(t, withWriter)
		if err := os.WriteFile(filepath.Join(e.workspace, "files", "generated"), []byte("in the way"), 0o600); err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			e.write(t, "files/race.md", []byte("taken"))
			e.vendor.handle(w, r)
		}))
		t.Cleanup(srv.Close)
		e.cfg.Providers[0].BaseURL = srv.URL + "/v1"
		res, err := e.run(t, "alice", toolsagents.TaskModelRequest{Kind: "text", Prompt: "write", Output: "files/race.md"})
		if err == nil || !strings.HasPrefix(err.Error(), "the output could not be saved: files/race.md: ") || len(res.Paths) != 0 {
			t.Fatalf("result = %+v, %v", res, err)
		}
	})
}

// Through the spawner the fallback note reaches the caller's result.
func TestTaskModelHost_OutputFallbackInResult(t *testing.T) {
	e := newTaskHostEnv(t, withWriter)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.write(t, "files/race.md", []byte("taken"))
		e.vendor.handle(w, r)
	}))
	t.Cleanup(srv.Close)
	e.cfg.Providers[0].BaseURL = srv.URL + "/v1"
	e.sync()
	mgr := toolsagents.NewSubagentManager(toolsagents.SubagentManagerConfig{
		Workspace: e.workspace, Live: toolsagents.NewLiveSet(), CallerAgentID: "alice", TaskRunner: e.host,
	})
	res, err := toolsagents.NewSpawner(mgr).Spawn(context.Background(), global.SpawnRequest{Mode: global.SpawnAndWait, Label: "w", Kind: "text", Task: "write", Output: "files/race.md"})
	if err != nil || res.IsError || !strings.Contains(res.ForLLM, "Note: The text could not be saved to files/race.md (it already exists), so it was saved to files/generated/") {
		t.Fatalf("result = %+v, %v", res, err)
	}
}

// Only the model name counts, never the API model id several models may
// share: a name equal to another model's API id names the model with that
// name, and an API id alone is refused with the names.
func TestTaskModelHost_NameNotAPIID(t *testing.T) {
	e := newTaskHostEnv(t, withOwnModels, func(cfg *config.Config) {
		// "alpha" calls the API model "beta"; the model named "beta" calls
		// "beta-wire".
		cfg.Models = append(cfg.Models,
			modelspec.Model{ModelName: "alpha", Model: "beta", Provider: "p", Enabled: true},
			modelspec.Model{ModelName: "beta", Model: "beta-wire", Provider: "p", Enabled: true})
		cfg.TaskModels.TextModels = []config.TaskModelRef{{Model: "alpha"}, {Model: "beta"}}
	})
	res, err := e.run(t, "alice", toolsagents.TaskModelRequest{Kind: "text", Model: "beta", Prompt: "hi"})
	if err != nil || res.Model != "beta" || !strings.Contains(e.vendor.lastBody(), `"beta-wire"`) {
		t.Fatalf("named beta: %+v, %v, body %s", res, err, e.vendor.lastBody())
	}
	for _, id := range []string{"grok-wire", "chat-a-wire", "beta-wire"} {
		want := `Model "` + id + `" can't be used for text; use one of these, by id or by model name exactly as written:` + listed(`"alpha", "beta", "chat-a", "`+grokName+`"`)
		if got := e.check(t, "alice", toolsagents.TaskModelRequest{Kind: "text", Model: id, Prompt: "hi"}); got != want {
			t.Errorf("API id %s = %q, want %q", id, got, want)
		}
	}
	if got := e.check(t, "alice", toolsagents.TaskModelRequest{Kind: "image", Model: "gpt-image", Prompt: "draw"}); !strings.HasPrefix(got, `Model "gpt-image" can't be used for images;`) {
		t.Errorf("image by API id = %q", got)
	}
}

// For image, tts and stt a model in the kind's list that is disabled, or
// whose provider is gone, is refused at Check with that kind's usable list.
func TestTaskModelHost_UnusableNamedModelEveryKind(t *testing.T) {
	for _, tc := range []struct {
		kind, model, label string
		broken             string // "disabled" or "provider"
		want               string // the names listed
	}{
		{"image", "imgapi", "images", "disabled", `"chat-a", "claude"`},
		{"image", "claude", "images", "provider", `"chat-a", "imgapi"`},
		{"tts", "gemini-tts", "speech", "disabled", `"tts-1", "eleven"`},
		{"tts", "eleven", "speech", "provider", `"tts-1", "gemini-tts"`},
		{"stt", "whisper", "transcription", "disabled", `"eleven"`},
		{"stt", "eleven", "transcription", "provider", `"whisper"`},
	} {
		t.Run(tc.kind+" "+tc.broken, func(t *testing.T) {
			e := newTaskHostEnv(t)
			e.write(t, "files/clip.ogg", []byte("OggS"))
			for i := range e.cfg.Models {
				if e.cfg.Models[i].ModelName != tc.model {
					continue
				}
				if tc.broken == "disabled" {
					e.cfg.Models[i].Enabled = false
				} else {
					e.cfg.Models[i].Provider = "nobody"
				}
			}
			req := toolsagents.TaskModelRequest{Kind: tc.kind, Model: tc.model, Prompt: "x"}
			if tc.kind == "stt" {
				req = toolsagents.TaskModelRequest{Kind: tc.kind, Model: tc.model, Files: []string{"files/clip.ogg"}}
			}
			want := `Model "` + tc.model + `" can't be used for ` + tc.label + "; use one of these, by id or by model name exactly as written:" + listed(tc.want)
			if got := e.check(t, "alice", req); got != want {
				t.Errorf("Check = %q, want %q", got, want)
			}
		})
	}
}

// A clone names only its own models: a clone running on chat-a alone may not
// name Grok, which its source may.
func TestNewSpawner_CloneNamesItsOwnModels(t *testing.T) {
	e := newTaskHostEnv(t, withOwnModels)
	reg := e.al.GetRegistry()
	cloneID, err := reg.CreateClone("alice", agentreg.CloneModel("chat-a"))
	if err != nil {
		t.Fatal(err)
	}
	e.sync()
	spawner := func(id string) *toolsagents.Spawner {
		inst, ok := reg.Get(id)
		if !ok {
			t.Fatalf("no agent %s", id)
		}
		return e.al.newSpawner(inst, "alice", e.cfg, e.al.spawnCandidates, func(string, string) bool { return true })
	}
	req := global.SpawnRequest{Mode: global.SpawnAndWait, Label: "cmp", Kind: "text", Model: grokName, Task: "write"}
	if res, serr := spawner("alice").Spawn(context.Background(), req); serr != nil || res.IsError {
		t.Fatalf("source: %+v, %v", res, serr)
	}
	res, err := spawner(cloneID).Spawn(context.Background(), req)
	want := `Model "` + grokName + `" can't be used for text; use one of these, by id or by model name exactly as written:` + listed(`"chat-a", "chat-b"`)
	if err != nil || !res.IsError || res.ForLLM != want {
		t.Errorf("clone: %+v, %v; want %q", res, err, want)
	}
}

// A named own model in cooldown is not called: the attempt says so.
func TestTaskModelHost_NamedOwnModelInCooldown(t *testing.T) {
	e := newTaskHostEnv(t, withOwnModels)
	e.sync()
	parkFor(t, e.al.catalog, grokName, 5*time.Minute, nil)
	res, err := e.run(t, "alice", toolsagents.TaskModelRequest{Kind: "text", Model: grokName, Prompt: "hi"})
	if err == nil || len(res.Attempts) != 1 || res.Attempts[0].Model != grokName || !strings.HasPrefix(res.Attempts[0].Error, "in cooldown for ") {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if calls := e.vendor.calls(); len(calls) != 0 {
		t.Errorf("a model in cooldown was called: %v", calls)
	}
}

// output in the other places the file tools write: an allowed folder by
// its absolute path (refused when read-only), and the host for an agent
// not confined to its workspace; a dangling link as the final component is
// a file already there, and a linked parent leading out of the write folder
// is refused.
func TestTaskModelHost_OutputPlaces(t *testing.T) {
	t.Run("allowed folder", func(t *testing.T) {
		e := newTaskHostEnv(t, withWriter)
		dir := t.TempDir()
		files.SetAllowedFoldersForWorkspace(e.workspace, []string{dir})
		t.Cleanup(func() { files.SetAllowedFoldersForWorkspace(e.workspace, nil) })
		out := filepath.Join(dir, "reports", "alice.md")
		res, err := e.run(t, "alice", toolsagents.TaskModelRequest{Kind: "text", Prompt: "write", Output: out})
		if err != nil || len(res.Paths) != 1 || res.Paths[0] != out || res.Note != "" {
			t.Fatalf("result = %+v, %v", res, err)
		}
		if b, err := os.ReadFile(out); err != nil || string(b) != "the answer" {
			t.Errorf("file = %q, %v", b, err)
		}
	})
	t.Run("read-only allowed folder", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root writes into a read-only folder")
		}
		e := newTaskHostEnv(t, withWriter)
		dir := t.TempDir()
		files.SetAllowedFoldersForWorkspace(e.workspace, []string{dir})
		t.Cleanup(func() { files.SetAllowedFoldersForWorkspace(e.workspace, nil) })
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Chmod(dir, 0o700); err != nil {
				t.Error(err)
			}
		})
		out := filepath.Join(dir, "a.md")
		want := "permission denied: " + out + " is read-only for this app"
		if got := e.check(t, "alice", toolsagents.TaskModelRequest{Kind: "text", Prompt: "write", Output: out}); got != want {
			t.Errorf("Check = %q, want %q", got, want)
		}
	})
	t.Run("not confined", func(t *testing.T) {
		e := newTaskHostEnv(t, withWriter)
		e.cfg.Agents.Defaults.RestrictToWorkspace = false
		res, err := e.run(t, "alice", toolsagents.TaskModelRequest{Kind: "text", Prompt: "write", Output: "notes/top.md"})
		if err != nil || res.Paths[0] != "notes/top.md" || string(e.read(t, "notes/top.md")) != "the answer" {
			t.Fatalf("result = %+v, %v", res, err)
		}
	})
	t.Run("no write folder", func(t *testing.T) {
		e := newTaskHostEnv(t, withWriter)
		e.cfg.Agents.Defaults.WorkspaceWriteSubdir = ""
		res, err := e.run(t, "alice", toolsagents.TaskModelRequest{Kind: "text", Prompt: "write", Output: "skills/top.md"})
		if err != nil || res.Paths[0] != "skills/top.md" || string(e.read(t, "skills/top.md")) != "the answer" {
			t.Fatalf("result = %+v, %v", res, err)
		}
		if got := e.check(t, "alice", toolsagents.TaskModelRequest{Kind: "text", Prompt: "write", Output: "../a.md"}); got == "" || strings.Contains(got, e.workspace) {
			t.Errorf("out of the workspace = %q, want a refusal naming no host path", got)
		}
		e.write(t, "files/taken.md", []byte("x"))
		got := e.check(t, "alice", toolsagents.TaskModelRequest{Kind: "text", Prompt: "write", Output: "files/taken.md/x.md"})
		if !strings.HasPrefix(got, "You can't write to files/taken.md/x.md: ") || !strings.HasSuffix(got, "not a directory.") || strings.Contains(got, e.workspace) {
			t.Errorf("under a file = %q", got)
		}
	})
	t.Run("links", func(t *testing.T) {
		e := newTaskHostEnv(t, withWriter)
		if err := os.Symlink(filepath.Join(e.workspace, "files", "nowhere.md"), filepath.Join(e.workspace, "files", "dangling.md")); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(e.workspace, "skills"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(e.workspace, "skills"), filepath.Join(e.workspace, "files", "sk")); err != nil {
			t.Fatal(err)
		}
		for out, want := range map[string]string{
			"files/dangling.md": "files/dangling.md already exists; choose another path.",
			"files/sk/x.md":     "write denied: files/sk/x.md resolves outside files",
		} {
			got := e.check(t, "alice", toolsagents.TaskModelRequest{Kind: "text", Prompt: "write", Output: out})
			if got != want {
				t.Errorf("%s = %q, want %q", out, got, want)
			}
			if strings.Contains(got, e.workspace) {
				t.Errorf("%s: a host path in %q", out, got)
			}
		}
		if _, err := os.Lstat(filepath.Join(e.workspace, "files", "nowhere.md")); !os.IsNotExist(err) {
			t.Errorf("the link's target was created: %v", err)
		}
	})
}

// Callback mode: the fallback note reaches the delivered result, the chat
// block, and the audit row stays ok with the note.
func TestTaskModelHost_OutputFallbackCallback(t *testing.T) {
	initAudit(t)
	e := newTaskHostEnv(t, withWriter)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.write(t, "files/race.md", []byte("taken"))
		e.vendor.handle(w, r)
	}))
	t.Cleanup(srv.Close)
	e.cfg.Providers[0].BaseURL = srv.URL + "/v1"
	e.sync()
	mgr := toolsagents.NewSubagentManager(toolsagents.SubagentManagerConfig{
		Workspace: e.workspace, Live: toolsagents.NewLiveSet(), CallerAgentID: "alice", TaskRunner: e.host,
	})
	done := make(chan *toolspec.Result, 1)
	ack, err := toolsagents.NewSpawner(mgr).Spawn(context.Background(), global.SpawnRequest{
		Mode: global.SpawnCallback, Name: "cb", Kind: "text", Task: "write", Output: "files/race.md",
		OnResult: func(r *toolspec.Result) { done <- r },
	})
	if err != nil || !ack.Async {
		t.Fatalf("ack = %+v, %v", ack, err)
	}
	var r *toolspec.Result
	select {
	case r = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("no callback")
	}
	const note = "Note: The text could not be saved to files/race.md (it already exists), so it was saved to files/generated/"
	if r.IsError || !strings.Contains(r.ForLLM, note) || !strings.Contains(r.ForUser, note) {
		t.Fatalf("result = %+v", r)
	}
	rows := taskAuditRows(t)
	if len(rows) != 1 || rows[0].Outcome != "ok" || !strings.Contains(rows[0].Summary, "The text could not be saved to files/race.md") {
		t.Errorf("audit rows = %+v", rows)
	}
}

// listed renders a list of quoted names (`"a", "b"`) as a task-model
// refusal lists models without an id: one indented line each.
func listed(quoted string) string {
	var b strings.Builder
	for q := range strings.SplitSeq(quoted, ", ") {
		b.WriteString("\n  " + strings.Trim(q, `"`))
	}
	return b.String() + modelsHint
}

// modelsHint ends a refusal that lists models for an agent that has
// agent_models (alice, granted agent_spawn).
const modelsHint = "\nagent_models lists every model you can use."

// A task model may be named by its id as well as by its name, in every
// kind; the id of a model the call can't use is refused like its name, and
// the refusal lists each usable model as "<id>  <name>". A name is matched
// before an id.
func TestTaskModelHost_ModelByID(t *testing.T) {
	e := newTaskHostEnv(t, func(cfg *config.Config) {
		for i := range cfg.Models {
			cfg.Models[i].ID = fmt.Sprintf("a0000%d", i)
		}
	})
	e.write(t, "files/clip.ogg", []byte("OggS"))
	for _, tc := range []struct {
		req  toolsagents.TaskModelRequest
		want string
	}{
		{toolsagents.TaskModelRequest{Kind: "text", Model: " A00001 ", Prompt: "hi"}, "chat-b"},
		{toolsagents.TaskModelRequest{Kind: "image", Model: "a00002", Prompt: "draw"}, "imgapi"},
		{toolsagents.TaskModelRequest{Kind: "tts", Model: "a00004", Prompt: "hi"}, "gemini-tts"},
		{toolsagents.TaskModelRequest{Kind: "stt", Model: "a00005", Files: []string{"files/clip.ogg"}}, "eleven"},
	} {
		model, err := e.host.namedModel(e.cfg, "", kindUse(tc.req.Kind), tc.req.Model)
		if err != nil || model != tc.want {
			t.Errorf("%s %q = %q, %v; want %q", tc.req.Kind, tc.req.Model, model, err, tc.want)
		}
		if got := e.check(t, "alice", tc.req); got != "" {
			t.Errorf("%s %q refused: %s", tc.req.Kind, tc.req.Model, got)
		}
	}
	want := "Model \"a00003\" can't be used for text; use one of these, by id or by model name exactly as written:\n" +
		"  a00000  chat-a\n  a00001  chat-b"
	if got := e.check(t, "alice", toolsagents.TaskModelRequest{Kind: "text", Model: "a00003", Prompt: "hi"}); got != want+modelsHint {
		t.Errorf("tts model's id for text = %q\nwant %q", got, want+modelsHint)
	}
	// Without agent_models the refusal does not point to it.
	e.cfg.Agents.List[0].DenyTools = []string{"agent_models"}
	if got := e.check(t, "alice", toolsagents.TaskModelRequest{Kind: "text", Model: "a00003", Prompt: "hi"}); got != want {
		t.Errorf("refusal with agent_models denied = %q\nwant %q", got, want)
	}
	e.cfg.Agents.List[0].DenyTools = nil
	e.cfg.Models[1].ModelName = "a00000" // a name that is another model's id
	e.cfg.TaskModels.TextModels[1].Model = "a00000"
	if model, err := e.host.namedModel(e.cfg, "", config.TaskUseText, "a00000"); err != nil || model != "a00000" {
		t.Errorf("name like an id = %q, %v; want the model named so", model, err)
	}
}

// agent_models lists, for each kind, exactly the models a call of that kind
// may name: each listed one is accepted, a disabled model and a kind the
// agent is not granted list nothing.
func TestTaskModelHost_NameableModelsAreAccepted(t *testing.T) {
	e := newTaskHostEnv(t, withOwnModels, func(cfg *config.Config) {
		cfg.Models = append(cfg.Models, modelspec.Model{ModelName: "off", Model: "off-wire", Provider: "p"})
		cfg.TaskModels.TextModels = append(cfg.TaskModels.TextModels, config.TaskModelRef{Model: "off"})
	})
	e.sync()
	e.write(t, "files/clip.ogg", []byte("OggS"))
	for _, kind := range toolsagents.TaskKinds {
		names := e.host.NameableModels("alice", kind)
		if len(names) == 0 {
			t.Errorf("%s: nothing listed", kind)
		}
		for _, name := range names {
			if name == "off" {
				t.Errorf("%s: disabled model listed", kind)
			}
			req := toolsagents.TaskModelRequest{Kind: kind, Model: name, Prompt: "hi"}
			if kind == "stt" {
				req.Files = []string{"files/clip.ogg"}
			}
			if got := e.check(t, "alice", req); got != "" {
				t.Errorf("%s: listed %q refused: %s", kind, name, got)
			}
		}
	}
	if got := e.host.NameableModels("bob", "text"); got != nil {
		t.Errorf("bob, without a task-model grant: %v", got)
	}
	e.cfg.Agents.List[0].TaskModels.Image = false
	if got := e.host.NameableModels("alice", "image"); got != nil {
		t.Errorf("alice, image not granted: %v", got)
	}
}

// An agent with no sub-agent models compares its own models: several text
// calls made at once, each naming one of them, each run on the model it
// named, although none is in Generate text. A name that is not one of them
// is refused with the names that are.
func TestNewSpawner_TextCallsOnOwnModelsAtOnce(t *testing.T) {
	names := []string{"OR Grok High", "Qwen4 35B UNC", "Flash Writing", "V4 Pro Writing", grokName}
	e := newTaskHostEnv(t, func(cfg *config.Config) {
		own := make([]string, 0, 1+len(names))
		own = append(own, "chat-a")
		for i, n := range names {
			cfg.Models = append(cfg.Models, modelspec.Model{ModelName: n, Model: "wire-" + string(rune('a'+i)), Provider: "p", Enabled: true})
			own = append(own, n)
		}
		cfg.Agents.List[0].Models = own
	})
	inst, ok := e.al.GetRegistry().Get("alice")
	if !ok {
		t.Fatal("no agent alice")
	}
	sp := e.al.newSpawner(inst, "alice", e.cfg, e.al.spawnCandidates, func(string, string) bool { return true })
	var wg sync.WaitGroup
	for _, n := range names {
		wg.Go(func() {
			res, err := sp.Spawn(context.Background(), global.SpawnRequest{Mode: global.SpawnAndWait, Label: "cmp", Kind: "text", Model: n, Task: "write"})
			if err != nil || res.IsError || !strings.Contains(res.ForLLM, "Model: "+n+"\n") {
				t.Errorf("%s: %+v, %v", n, res, err)
			}
		})
	}
	wg.Wait()
	res, err := sp.Spawn(context.Background(), global.SpawnRequest{Mode: global.SpawnAndWait, Label: "bad", Kind: "text", Model: "Grok High", Task: "write"})
	if err != nil || !res.IsError {
		t.Fatalf("unknown model: %+v, %v", res, err)
	}
	for _, n := range names {
		if !strings.Contains(res.ForLLM, "\n  "+n) {
			t.Errorf("refusal does not list %q: %s", n, res.ForLLM)
		}
	}
}
