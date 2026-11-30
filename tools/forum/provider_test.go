/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package forum

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"go.bison9.com/agent/toolkit"
	"go.bison9.com/agent/toolspec"

	"go.bison9.com/agency/config"
	forumpkg "go.bison9.com/agency/forum"
	"go.bison9.com/agency/forum/forumfs"
	"go.bison9.com/agency/tools"
	toolsagents "go.bison9.com/agency/tools/agents"
	"go.bison9.com/agency/tools/files"
	"go.bison9.com/agency/utils"
)

func scopeConfig() *config.Config {
	c := &config.Config{}
	c.Agents.Defaults.MaxSubagentDepth = 3
	c.Agents.List = []config.AgentConfig{{ID: "alice", Forum: true}, {ID: "bob"}}
	return c
}

func callAt(depth int) *toolspec.ToolCall {
	return &toolspec.ToolCall{Ctx: toolsagents.WithSpawnDepth(context.Background(), depth)}
}

// Scope is the agent and <workspace>/forums, and is refused inside a forum
// turn (a forum participant, or the maximum sub-agent depth) and for an
// agent without the switch.
func TestToolHostScope(t *testing.T) {
	ws := t.TempDir()
	alice := &toolHost{cfg: scopeConfig(), agentID: "alice", workspace: ws}

	got, err := alice.Scope(callAt(2))
	if err != nil || got != (forumpkg.Scope{AgentID: "alice", BaseDirectory: filepath.Join(ws, forumfs.BaseDirName), Billing: "default"}) {
		t.Fatalf("Scope below the maximum depth = %+v, %v", got, err)
	}
	// The billing code is the calling work's, which a launch records.
	billed := &toolHost{
		cfg: scopeConfig(), agentID: "alice", workspace: ws,
		billing: func(context.Context) string { return "acme" },
	}
	if got, err := billed.Scope(callAt(0)); err != nil || got.Billing != "acme" {
		t.Errorf("Scope with a billing code = %+v, %v; want acme", got, err)
	}
	// So is the origin.
	originated := &toolHost{
		cfg: scopeConfig(), agentID: "bob", workspace: ws,
		origin: func(context.Context) string { return "alice" },
	}
	originated.cfg.Agents.List[1].Forum = true
	if got, err := originated.Scope(callAt(0)); err != nil || got.OriginAgent != "alice" {
		t.Errorf("Scope with an origin = %+v, %v; want alice", got, err)
	}
	if _, err := alice.Scope(callAt(3)); !errors.Is(err, forumpkg.ErrForumDepth) {
		t.Errorf("Scope at the maximum depth = %v, want ErrForumDepth", err)
	}
	participant := &toolHost{cfg: scopeConfig(), agentID: "alice", workspace: ws, purpose: tools.TempPurposeForum}
	if _, err := participant.Scope(callAt(0)); !errors.Is(err, forumpkg.ErrForumTurn) {
		t.Errorf("Scope of a forum participant = %v, want ErrForumTurn", err)
	}
	bob := &toolHost{cfg: scopeConfig(), agentID: "bob", workspace: ws}
	if _, err := bob.Scope(callAt(0)); err == nil || errors.Is(err, forumpkg.ErrForumTurn) {
		t.Errorf("Scope of an agent with forum off = %v, want a plain refusal", err)
	}
}

// The provider registers nothing without the switch or without a service.
func TestProviderGating(t *testing.T) {
	cfg := scopeConfig()
	deps := func(id string) toolspec.Deps {
		return toolspec.Deps{Cfg: cfg, AgentID: id, Host: tools.ToolDeps{Workspace: t.TempDir()}}
	}
	SetService(nil)
	if defs := GlobalProvider.RegisterTools(deps("alice")); len(defs) != 0 {
		t.Fatalf("tools without a service: %d", len(defs))
	}
	svc := forumpkg.New(forumpkg.Host{Messenger: nopHost{}, Agents: nopHost{}, Notifier: nopHost{}, Logger: nopHost{}})
	t.Cleanup(func() {
		if err := svc.Close(context.Background()); err != nil {
			t.Errorf("Close: %v", err)
		}
		SetService(nil)
	})
	SetService(svc)
	if defs := GlobalProvider.RegisterTools(deps("alice")); len(defs) != 15 {
		t.Fatalf("alice (forum on) got %d tools, want 15", len(defs))
	}
	// config_import's config and config_update's changes reach the model
	// with the configuration's full schema (the tool's RawSchema).
	built := tools.NamespacedProvider(Suite, GlobalProvider).Build(tools.ToolDeps{Cfg: cfg, AgentID: "alice", Workspace: t.TempDir()})
	want := map[string]map[string]any{"forum_config_import": forumpkg.ConfigSchema(), "forum_config_update": forumpkg.PatchSchema()}
	arg := map[string]string{"forum_config_import": "config", "forum_config_update": "changes"}
	found := 0
	for _, tool := range built {
		if want[tool.Name()] == nil {
			continue
		}
		found++
		fn, ok := toolkit.ToolToSchema(tool)["function"].(map[string]any)
		if !ok {
			t.Fatalf("%s: no function", tool.Name())
		}
		params, ok := fn["parameters"].(map[string]any)
		if !ok {
			t.Fatalf("%s: no parameters", tool.Name())
		}
		props, ok := params["properties"].(map[string]any)
		if !ok {
			t.Fatalf("%s has no properties", tool.Name())
		}
		p, ok := props[arg[tool.Name()]].(map[string]any)
		if !ok || p["type"] != "object" || p["description"] == "" || !reflect.DeepEqual(p["properties"], want[tool.Name()]["properties"]) {
			t.Errorf("%s schema = %v, want the configuration schema", tool.Name(), p)
		}
		if _, ok := props["id"]; !ok {
			t.Errorf("%s lost its id parameter", tool.Name())
		}
	}
	if found != 2 {
		t.Errorf("found %d of the two config tools", found)
	}
	if defs := GlobalProvider.RegisterTools(deps("bob")); len(defs) != 0 {
		t.Fatalf("bob (forum off) got %d tools", len(defs))
	}
	participant := toolspec.Deps{Cfg: cfg, AgentID: "alice", Host: tools.ToolDeps{Workspace: t.TempDir(), TempPurpose: tools.TempPurposeForum}}
	if defs := GlobalProvider.RegisterTools(participant); len(defs) != 0 {
		t.Fatalf("a forum participant acting as alice got %d tools", len(defs))
	}
	if defs := GlobalProvider.RegisterTools(toolspec.Deps{}); len(defs) != 0 {
		t.Fatalf("enumeration pass listed %d tools", len(defs))
	}
}

// ReadAllowed follows the agent's file permissions, and the host answers
// only for the agent it was built for.
func TestToolHostFiles(t *testing.T) {
	ws := t.TempDir()
	cfg := scopeConfig()
	cfg.Agents.Defaults.RestrictToWorkspace = true
	inside := filepath.Join(ws, "files", "forum.json")
	if err := os.MkdirAll(filepath.Dir(inside), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inside, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.json")
	if err := os.WriteFile(outside, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &toolHost{cfg: cfg, agentID: "alice", workspace: ws}
	if err := h.ReadAllowed("alice", inside); err != nil {
		t.Errorf("ReadAllowed(inside) = %v", err)
	}
	if err := h.ReadAllowed("alice", filepath.Join(ws, "files", "missing.md")); err != nil {
		t.Errorf("ReadAllowed(missing) = %v, want nil: the forum reports a missing file itself", err)
	}
	if err := h.ReadAllowed("alice", outside); err == nil {
		t.Error("ReadAllowed accepted a file outside the workspace")
	}
	if _, err := h.ResolveFile("bob", "files/forum.json"); err == nil {
		t.Error("the host answered for another agent")
	}

	// OpenFile reads what ReadAllowed admits, refuses the rest, and goes
	// through the sandbox: the checked file replaced by a link leading out
	// of the workspace is not opened.
	f, err := h.OpenFile("alice", inside)
	if err != nil {
		t.Fatalf("OpenFile(inside) = %v", err)
	}
	utils.CloseQuietly(f)
	if f, err := h.OpenFile("alice", outside); err == nil {
		utils.CloseQuietly(f)
		t.Error("OpenFile opened a file outside the workspace")
	}
	if _, err := h.OpenFile("bob", inside); err == nil {
		t.Error("the host opened a file for another agent")
	}
	if err := os.Remove(inside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, inside); err != nil {
		t.Fatal(err)
	}
	if f, err := h.OpenFile("alice", inside); err == nil {
		utils.CloseQuietly(f)
		t.Error("OpenFile followed a swapped link out of the workspace")
	}
}

// nopHost satisfies the forum host interfaces for a service that runs
// nothing.
type nopHost struct{}

func (nopHost) Ask(context.Context, string, string, time.Duration) (forumpkg.Reply, error) {
	return forumpkg.Reply{}, errors.New("unused")
}
func (nopHost) Exists(context.Context, string) (bool, error)                 { return false, nil }
func (nopHost) MayTarget(context.Context, string, string) (bool, error)      { return false, nil }
func (nopHost) Models(context.Context, string) ([]forumpkg.ModelInfo, error) { return nil, nil }
func (nopHost) CreateClone(context.Context, forumpkg.CloneSpec) (string, error) {
	return "", errors.New("unused")
}

func (nopHost) CreateFresh(context.Context, forumpkg.FreshSpec) (string, error) {
	return "", errors.New("unused")
}
func (nopHost) Delete(context.Context, string, string) error { return nil }
func (nopHost) Touch(context.Context, string, string) error  { return nil }
func (nopHost) ForumFinished(context.Context, forumpkg.Origin, forumpkg.Chat, *forumpkg.Result) error {
	return nil
}
func (nopHost) Debugf(string, ...any) {}
func (nopHost) Infof(string, ...any)  {}
func (nopHost) Warnf(string, ...any)  {}
func (nopHost) Errorf(string, ...any) {}

// modelsHost is nopHost whose agents all have the model "m".
type modelsHost struct{ nopHost }

func (modelsHost) Models(context.Context, string) ([]forumpkg.ModelInfo, error) {
	return []forumpkg.ModelInfo{{Name: "m"}}, nil
}

// A source file resolves exactly as the agent's file tools read it: from
// the workspace, a configured mount and the maestro mount, and a mount wins
// over a workspace folder of the same name just as it does for the tools.
func TestSourcesResolveLikeTheFileTools(t *testing.T) {
	ws, docsMount := t.TempDir(), t.TempDir()
	write := func(p, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(ws, "files", "brief.md"), "workspace brief")
	write(filepath.Join(ws, "docs", "chapter.md"), "workspace folder")
	write(filepath.Join(docsMount, "chapter.md"), "folder chapter")
	write(filepath.Join(ws, "maestro", "notes.md"), "maestro notes")
	files.SetAllowedFoldersForWorkspace(ws, []string{docsMount, filepath.Join(ws, "maestro")})
	t.Cleanup(func() { files.SetAllowedFoldersForWorkspace(ws, nil) })
	cfg := scopeConfig()
	cfg.Agents.Defaults.RestrictToWorkspace = true
	h := &toolHost{cfg: cfg, agentID: "alice", workspace: ws}

	chapter := filepath.Join(docsMount, "chapter.md")
	refs := map[string]string{"brief": "files/brief.md", "chapter": chapter, "notes": "maestro/notes.md"}
	raw := `{"version": 1, "name": "folders",
	  "brief": {"purpose": "p", "task": "t"},
	  "sources": {
	    "brief":   {"decode": "markdown", "file": "files/brief.md"},
	    "chapter": {"decode": "markdown", "file": "` + chapter + `"},
	    "notes":   {"decode": "markdown", "file": "maestro/notes.md"}},
	  "participants": {"reader": {"model": "m"}},
	  "limits": {"max_calls": 2, "max_duration_seconds": 60, "call_timeout_seconds": 30,
	    "max_attempts_per_turn": 1, "max_parallel_calls": 1},
	  "layers": [{"id": "read", "participants": ["reader"], "instructions": "Read.",
	    "inputs": [{"from": "source:brief"}, {"from": "source:chapter"}, {"from": "source:notes"}],
	    "delivery": "after_round", "max_rounds": 1, "output": {"format": "text"}}]}`
	svc := forumpkg.New(forumpkg.Host{Messenger: modelsHost{}, Agents: modelsHost{}, Notifier: modelsHost{}, Logger: modelsHost{}})
	scope := forumpkg.Scope{AgentID: "alice", BaseDirectory: filepath.Join(ws, forumfs.BaseDirName)}
	err := svc.Validate(context.Background(), scope, []byte(raw), forumpkg.LaunchOptions{
		ResolveFile: func(ref string) (string, error) { return h.ResolveFile("alice", ref) },
		ReadAllowed: func(abs string) error { return h.ReadAllowed("alice", abs) },
		OpenFile:    func(abs string) (*os.File, error) { return h.OpenFile("alice", abs) },
	})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	reader := files.NewReader(cfg, ws)
	for id, ref := range refs {
		want, readErr := reader.ReadFile(ref)
		if readErr != nil {
			t.Fatalf("file tools reading %s: %v", ref, readErr)
		}
		abs, resolveErr := h.ResolveFile("alice", ref)
		if resolveErr != nil {
			t.Fatalf("ResolveFile(%s): %v", ref, resolveErr)
		}
		got, readErr := os.ReadFile(abs)
		if readErr != nil || string(got) != string(want) {
			t.Errorf("source %s (%s) resolves to %q (%v), the file tools read %q", id, ref, got, readErr, want)
		}
	}
	// docs/ is the workspace folder: the allowed folder is reached only by
	// its own path.
	if abs, err := h.ResolveFile("alice", "docs/chapter.md"); err == nil && abs == chapter {
		t.Error("docs/chapter.md resolved to the allowed folder's file")
	}
}
