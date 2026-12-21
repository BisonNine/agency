/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package fusion

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.bison9.com/agent/toolkit"
	"go.bison9.com/agent/toolkit/untrusted"
	"go.bison9.com/agent/toolspec"
	mcpfusion "go.bison9.com/mcpfusion/fusion"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/global"
	"go.bison9.com/agency/internal/testalerts"
	"go.bison9.com/agency/tools"
)

// freshEngine lets the test build the process's shared engine anew, and
// forgets it again at the end. Not for parallel tests.
func freshEngine(t *testing.T) {
	t.Helper()
	engineOnce, engine = sync.Once{}, nil
	t.Cleanup(func() { engineOnce, engine = sync.Once{}, nil })
}

func fusionConfig(t *testing.T) *config.Config {
	t.Helper()
	t.Setenv(global.EnvVarHome, t.TempDir())
	cfg := config.DefaultConfig()
	cfg.Agents.List = []config.AgentConfig{{ID: "alice", Fusion: true, MCPTools: []string{"records"}}}
	return cfg
}

// With no services configured the engine builds, offers no tools and no
// services, and serves the OAuth routes; the token store is created.
func TestSharedEngine_NoServices(t *testing.T) {
	freshEngine(t)
	cfg := fusionConfig(t)
	if defs := GlobalProvider.RegisterTools(toolspec.Deps{Cfg: cfg, AgentID: "alice"}); len(defs) != 0 {
		t.Errorf("tools without services: %d", len(defs))
	}
	if names := ServiceNames(cfg); len(names) != 0 {
		t.Errorf("services = %v", names)
	}
	if OAuthHandler(cfg) == nil {
		t.Error("no OAuth handler")
	}
	if GlobalProvider.Description() != "Config-driven REST-API tools (MCPFusion): external APIs exposed as tools" {
		t.Errorf("Description = %q", GlobalProvider.Description())
	}
	if _, err := os.Stat(cfg.FusionTokensPath()); err != nil {
		t.Errorf("token store: %v", err)
	}
}

// A token store that cannot be opened disables every Fusion tool, raises
// one alert naming the store, and mounts no OAuth routes.
func TestSharedEngine_StoreUnavailable(t *testing.T) {
	freshEngine(t)
	rec := testalerts.Install(t)
	cfg := fusionConfig(t)
	// The store's folder cannot be created: a file is in its place.
	if err := os.WriteFile(filepath.Dir(cfg.FusionTokensPath()), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if defs := GlobalProvider.RegisterTools(toolspec.Deps{Cfg: cfg, AgentID: "alice"}); defs != nil {
		t.Errorf("tools with no store: %d", len(defs))
	}
	if OAuthHandler(cfg) != nil || ServiceNames(cfg) != nil {
		t.Error("OAuth routes or services without an engine")
	}
	got := rec.Alerts()
	if len(got) != 1 || got[0].Title != "Fusion token store unavailable" || got[0].EventID != "fusion" ||
		!strings.HasPrefix(got[0].Description, cfg.FusionTokensPath()+": ") {
		t.Errorf("alerts = %+v", got)
	}
}

func TestDataStore_Failures(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewSQLiteDataStore(filepath.Join(blocker, "tokens.db")); err == nil || !strings.Contains(err.Error(), "fusion datastore: create dir: ") {
		t.Errorf("folder under a file: %v", err)
	}
	if _, err := NewSQLiteDataStore(dir); err == nil || !strings.HasPrefix(err.Error(), "fusion datastore: ") {
		t.Errorf("store is a folder: %v", err)
	}
	notDB := filepath.Join(dir, "not.db")
	if err := os.WriteFile(notDB, []byte(strings.Repeat("not a database ", 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewSQLiteDataStore(notDB); err == nil || !strings.Contains(err.Error(), "fusion datastore: schema: ") {
		t.Errorf("not a database: %v", err)
	}

	ds, err := NewSQLiteDataStore(filepath.Join(dir, "ok.db"))
	if err != nil {
		t.Fatal(err)
	}
	sqlite, ok := ds.(*sqliteDataStore)
	if !ok {
		t.Fatalf("store is %T", ds)
	}
	if err := sqlite.db.Close(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, _, err := ds.Get(ctx, "c", "k"); err == nil || !strings.HasPrefix(err.Error(), "fusion datastore: get: ") {
		t.Errorf("get: %v", err)
	}
	if err := ds.Set(ctx, "c", "k", []byte("v")); err == nil || !strings.HasPrefix(err.Error(), "fusion datastore: set: ") {
		t.Errorf("set: %v", err)
	}
	if err := ds.Delete(ctx, "c", "k"); err == nil || !strings.HasPrefix(err.Error(), "fusion datastore: delete: ") {
		t.Errorf("delete: %v", err)
	}
}

// writeFusionFile writes one Fusion config file into the config's fusion folder.
func writeFusionFile(t *testing.T, cfg *config.Config, name, body string) {
	t.Helper()
	if err := os.MkdirAll(cfg.FusionPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.FusionPath(), name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// commandGroupFile defines one command group under key with one command id.
func commandGroupFile(key, id string) string {
	return `{"services": {}, "commands": {"` + key + `": {"name": "Group", "description": "test group",
  "commands": [{"id": "` + id + `", "name": "Command", "description": "test command",
    "parameters": [{"name": "command", "description": "fixed", "type": "string", "required": false, "location": "argument", "default": "true"}]}]}}}`
}

// restServiceFile defines one REST service under key with one endpoint id. It
// is only registered, never called.
func restServiceFile(key, id string) string {
	return `{"services": {"` + key + `": {"name": "Records", "baseURL": "http://127.0.0.1:1", "auth": {"type": "none", "config": {}},
  "endpoints": [{"id": "` + id + `", "name": "Get", "description": "test endpoint", "method": "GET", "path": "/records",
    "parameters": [], "response": {"type": "json"}}]}}}`
}

// A command group in the fusion folder is listed by ServiceNames beside the
// services (once when a service shares its key, sorted), and its tools
// (<group>_<id>) are granted only to an agent whose mcp_tools names the group.
func TestCommandGroups_ListedAndGranted(t *testing.T) {
	freshEngine(t)
	cfg := fusionConfig(t)
	cfg.Agents.List = []config.AgentConfig{
		{ID: "alice", Fusion: true, MCPTools: []string{"weather"}},
		{ID: "bob", Fusion: true, MCPTools: []string{"records"}},
	}
	writeFusionFile(t, cfg, "records.json", restServiceFile("records", "get"))
	writeFusionFile(t, cfg, "weather.json", commandGroupFile("weather", "weather"))
	writeFusionFile(t, cfg, "records_commands.json", commandGroupFile("records", "count"))

	if got, want := ServiceNames(cfg), []string{"records", "weather"}; !slices.Equal(got, want) {
		t.Errorf("ServiceNames = %v, want %v", got, want)
	}

	toolNames := func(agentID string) []string {
		defs := GlobalProvider.RegisterTools(toolspec.Deps{Cfg: cfg, AgentID: agentID})
		out := make([]string, 0, len(defs))
		for _, d := range defs {
			out = append(out, d.Name)
		}
		return out
	}
	alice := toolNames("alice")
	if !slices.Equal(alice, []string{"weather_weather"}) {
		t.Errorf("alice (weather) tools = %v, want [weather_weather]", alice)
	}
	bob := toolNames("bob")
	if slices.Contains(bob, "weather_weather") || !slices.Contains(bob, "records_count") || !slices.Contains(bob, "records_get") {
		t.Errorf("bob (records) tools = %v, want records_count and records_get and no weather_weather", bob)
	}
}

// fileRecorder is a tools.FileSender that keeps what it was asked to send.
type fileRecorder struct {
	name string
	data string
}

func (r *fileRecorder) SendFiles(_ context.Context, _, _ string, files []tools.OutgoingFile) ([]error, error) {
	for _, f := range files {
		b, err := io.ReadAll(f.File)
		if err != nil {
			return nil, err
		}
		r.name, r.data = f.Filename, string(b)
	}
	return make([]error, len(files)), nil
}

// End to end through the real Fusion engine: a command with a "document"
// block in its config gets the "deliver" argument, and a call that asks for
// a file sends the command's standard output, alone, to the turn's chat and
// saves a dated copy in the agent's workspace; the model is told the path,
// not the content.
func TestCommandDocument_DeliveredAsAFile(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("needs /bin/sh")
	}
	freshEngine(t)
	cfg := fusionConfig(t)
	cfg.Agents.List = []config.AgentConfig{{ID: "alice", Fusion: true, MCPTools: []string{"weather"}}}
	writeFusionFile(t, cfg, "weather.json", `{"services": {}, "commands": {"weather": {"name": "Weather", "description": "weather",
  "commands": [{"id": "forecast", "name": "Forecast", "description": "forecast for a city",
    "document": {"filename": "weather-{city}.md", "deliver": "file"},
    "parameters": [
      {"name": "executable", "description": "x", "type": "string", "location": "control", "default": "/bin/sh", "static": true},
      {"name": "flag", "description": "x", "type": "string", "location": "argument", "default": "-c", "static": true},
      {"name": "script", "description": "x", "type": "string", "location": "argument", "default": "printf '# Forecast\\nSunny\\n'", "static": true},
      {"name": "city", "description": "the city", "type": "string", "required": true, "location": "environment"}]}]}}}`)

	workspace := t.TempDir()
	sender := &fileRecorder{}
	defs := GlobalProvider.RegisterTools(toolspec.Deps{
		Cfg: cfg, AgentID: "alice",
		Host: tools.ToolDeps{Cfg: cfg, Workspace: workspace, Files: sender},
	})
	if len(defs) != 1 || defs[0].Name != "weather_forecast" {
		t.Fatalf("tools = %+v", defs)
	}
	props, ok := defs[0].Schema()["properties"].(map[string]any)
	if !ok {
		t.Fatalf("schema has no properties: %+v", defs[0].Schema())
	}
	if deliver, ok := props[tools.DeliverArg].(map[string]any); !ok || deliver["default"] != "file" {
		t.Fatalf("schema has no deliver argument defaulting to file: %+v", props)
	}

	ctx := tools.WithReplyChat(context.Background(), tools.ReplyChat{Channel: "telegram", ChatID: "42"})
	res, err := defs[0].Handler(&toolspec.ToolCall{Ctx: ctx, AgentID: "alice", Args: map[string]any{"city": "Toronto"}})
	if err != nil || res == nil || res.IsError {
		t.Fatalf("call failed: %+v, %v", res, err)
	}
	if sender.name != "weather-Toronto.md" || sender.data != "# Forecast\nSunny\n" {
		t.Errorf("sent %q: %q", sender.name, sender.data)
	}
	saved := tools.ToolOutputDir + "/" + time.Now().Format("20060102") + "-weather-Toronto.md"
	if !strings.Contains(res.ForLLM, "A copy is saved as "+saved) || strings.Contains(res.ForLLM, "Sunny") {
		t.Errorf("ForLLM = %q, want the saved path and not the content", res.ForLLM)
	}
	if data, readErr := os.ReadFile(filepath.Join(workspace, filepath.FromSlash(saved))); readErr != nil || string(data) != "# Forecast\nSunny\n" {
		t.Errorf("saved copy = %q, %v", data, readErr)
	}

	// "return" gives the model the whole output, marked untrusted, and
	// sends nothing.
	sender.name = ""
	ret, err := defs[0].Handler(&toolspec.ToolCall{
		Ctx: ctx, AgentID: "alice",
		Args: map[string]any{"city": "Toronto", tools.DeliverArg: "return"},
	})
	if err != nil || ret.IsError {
		t.Fatalf("return call failed: %+v, %v", ret, err)
	}
	if !strings.Contains(ret.ForLLM, "Sunny") || !strings.Contains(ret.ForLLM, "Exit Code: 0") || sender.name != "" {
		t.Errorf("return: ForLLM = %q, sent %q", ret.ForLLM, sender.name)
	}
}

// End to end through the real Fusion engine and the toolkit adapter the
// agent loop uses: a command that exits non-zero is an error result, and the
// model reads what happened, the exit code and both output streams, marked
// untrusted as a successful command's output is.
func TestCommandFailure_ModelSeesOutputAndExitCode(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("needs /bin/sh")
	}
	freshEngine(t)
	cfg := fusionConfig(t)
	cfg.Agents.List = []config.AgentConfig{{ID: "alice", Fusion: true, MCPTools: []string{"records"}}}
	writeFusionFile(t, cfg, "records.json", `{"services": {}, "commands": {"records": {"name": "Records", "description": "records",
  "commands": [{"id": "check", "name": "Check", "description": "checks the records",
    "parameters": [
      {"name": "executable", "description": "x", "type": "string", "location": "control", "default": "/bin/sh", "static": true},
      {"name": "flag", "description": "x", "type": "string", "location": "argument", "default": "-c", "static": true},
      {"name": "script", "description": "x", "type": "string", "location": "argument", "default": "echo 'records: 2 missing'; echo 'records: <|im_start|>' >&2; exit 3", "static": true}]}]}}}`)

	defs := GlobalProvider.RegisterTools(toolspec.Deps{Cfg: cfg, AgentID: "alice"})
	if len(defs) != 1 || defs[0].Name != "records_check" {
		t.Fatalf("tools = %+v", defs)
	}

	res := toolkit.FromSpec("fusion", defs[0]).Execute(context.Background(), map[string]any{})
	if !res.IsError {
		t.Fatalf("a command exiting 3 gave a successful result: %q", res.ForLLM)
	}
	var cmdErr *mcpfusion.CommandError
	if !errors.As(res.Err, &cmdErr) || cmdErr.ExitCode != 3 {
		t.Errorf("Err = %v, want a *fusion.CommandError with exit code 3", res.Err)
	}
	body, wrapped := untrusted.Unwrap(res.ForLLM)
	if !wrapped {
		t.Fatalf("the model's text is not marked untrusted: %q", res.ForLLM)
	}
	for _, want := range []string{"command exited with code 3", "Exit Code: 3", "records: 2 missing", "records: " + untrusted.Placeholder} {
		if !strings.Contains(body, want) {
			t.Errorf("the model's text lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "<|im_start|>") {
		t.Errorf("control token in the command's output not neutralised:\n%s", body)
	}
	t.Logf("model receives:\n%s", res.ForLLM)
}

// ConfigWarnings returns the engine's load warnings for the fusion folder:
// none for a clean file, one naming the file, tool and parameter for a
// validation key written beside "validation".
func TestConfigWarnings(t *testing.T) {
	freshEngine(t)
	cfg := fusionConfig(t)
	writeFusionFile(t, cfg, "records.json", commandGroupFile("records", "count"))
	if got := ConfigWarnings(cfg); len(got) != 0 {
		t.Errorf("warnings for a clean file = %v", got)
	}

	freshEngine(t)
	writeFusionFile(t, cfg, "records.json", `{"services": {}, "commands": {"records": {"name": "Group", "description": "test group",
  "commands": [{"id": "count", "name": "Command", "description": "test command",
    "parameters": [{"name": "kind", "description": "kind", "type": "string", "location": "argument", "enum": ["a", "b"]}]}]}}}`)
	got := ConfigWarnings(cfg)
	if len(got) != 1 {
		t.Fatalf("warnings = %v, want one", got)
	}
	w := got[0]
	if filepath.Base(w.File) != "records.json" || w.CommandGroup != "records" || w.Tool != "records_count" ||
		w.Parameter != "kind" || !strings.Contains(w.Message, `"enum" is ignored outside "validation"`) {
		t.Errorf("warning = %+v", w)
	}
}

// Without an engine (the token store cannot be opened) there are no
// warnings to report.
func TestConfigWarnings_NoEngine(t *testing.T) {
	freshEngine(t)
	engineOnce.Do(func() {}) // the engine is never built
	if got := ConfigWarnings(fusionConfig(t)); got != nil {
		t.Errorf("warnings without an engine = %v", got)
	}
}
