/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package fusion

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"go.bison9.com/agent/toolspec"
	mcpfusion "go.bison9.com/mcpfusion/fusion"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/internal/fusiontemplates"
	"go.bison9.com/agency/internal/layout"
	"go.bison9.com/agency/internal/perms"
)

func registeredNames(cfg *config.Config, agentID string) []string {
	defs := GlobalProvider.RegisterTools(toolspec.Deps{Cfg: cfg, AgentID: agentID})
	out := make([]string, 0, len(defs))
	for _, d := range defs {
		out = append(out, d.Name)
	}
	return out
}

// templateServices returns every service and command group the shipped
// templates define.
func templateServices(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, name := range fusiontemplates.Names() {
		data, err := fusiontemplates.Read(name)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := mcpfusion.LoadConfigFromJSON(data, name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for k := range cfg.Services {
			out = append(out, k)
		}
		for k := range cfg.Commands {
			out = append(out, k)
		}
	}
	return out
}

// The shipped templates are written at start (layout.Prepare) and none of
// them is loaded from fusion-templates/, though the agent is granted every
// service and command group they define.
func TestFusionTemplates_NotLoadedFromTheirFolder(t *testing.T) {
	freshEngine(t)
	cfg := fusionConfig(t)
	cfg.Agents.List = []config.AgentConfig{{ID: "alice", Fusion: true, MCPTools: templateServices(t)}}
	layout.Prepare(cfg)
	for _, name := range fusiontemplates.Names() {
		if _, err := os.Stat(filepath.Join(cfg.FusionTemplatesPath(), name)); err != nil {
			t.Fatalf("templates not written at start: %v", err)
		}
	}
	if got := registeredNames(cfg, "alice"); len(got) != 0 {
		t.Errorf("tools from fusion-templates/ = %v, want none", got)
	}
	if names := ServiceNames(cfg); len(names) != 0 {
		t.Errorf("services = %v, want none", names)
	}
}

// A template linked into fusion/ (relative link) or copied there loads,
// also after the start-up permission pass, which sets the template itself to
// the default file mode and leaves the link alone. The linked clock example
// runs /bin/date end to end.
func TestFusionTemplates_LinkedAndCopiedLoad(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks and /bin/date")
	}
	if _, err := os.Stat("/bin/date"); err != nil {
		t.Skip("needs /bin/date")
	}
	freshEngine(t)
	cfg := fusionConfig(t)
	cfg.Agents.List = []config.AgentConfig{{ID: "alice", Fusion: true, MCPTools: []string{"clock", "metar", "microsoft365"}}}
	layout.Prepare(cfg)
	if err := os.MkdirAll(cfg.FusionPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(cfg.FusionPath(), "clock.json")
	if err := os.Symlink(filepath.Join("..", config.FusionTemplatesDirName, "clock.json"), link); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(cfg.FusionTemplatesPath(), "metar.json"))
	if err != nil {
		t.Fatal(err)
	}
	if werr := os.WriteFile(filepath.Join(cfg.FusionPath(), "metar.json"), data, 0o600); werr != nil {
		t.Fatal(werr)
	}
	// Opened up, so the pass has something to set.
	target := filepath.Join(cfg.FusionTemplatesPath(), "clock.json")
	if cerr := os.Chmod(target, 0o644); cerr != nil {
		t.Fatal(cerr)
	}

	if eerr := perms.Enforce(cfg.DataDir(), perms.PolicyFor(cfg), perms.Logger{}); eerr != nil {
		t.Fatalf("Enforce: %v", eerr)
	}
	if fi, lerr := os.Lstat(link); lerr != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("link after the permission pass = %v, %v", fi, lerr)
	}
	if fi, serr := os.Stat(target); serr != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("template after the permission pass = %v, %v; want 0600", fi, serr)
	}

	got := registeredNames(cfg, "alice")
	if !slices.Contains(got, "clock_date") || !slices.Contains(got, "metar_get") {
		t.Fatalf("tools = %v, want clock_date and metar_get", got)
	}
	for _, name := range got {
		if strings.HasPrefix(name, "microsoft365_") {
			t.Errorf("microsoft365 tool %s loaded, but only its template exists", name)
		}
	}

	var clock toolspec.ToolDefinition
	for _, d := range GlobalProvider.RegisterTools(toolspec.Deps{Cfg: cfg, AgentID: "alice"}) {
		if d.Name == "clock_date" {
			clock = d
		}
	}
	res, err := clock.Handler(&toolspec.ToolCall{Ctx: context.Background(), AgentID: "alice", Args: map[string]any{"TZ": "UTC"}})
	if err != nil || res == nil || res.IsError {
		t.Fatalf("clock_date: %+v, %v", res, err)
	}
	if !strings.Contains(res.ForLLM, "Exit Code: 0") || !strings.Contains(res.ForLLM, "UTC") {
		t.Errorf("clock_date output = %q, want exit code 0 and a UTC time", res.ForLLM)
	}
}

// oldClock is clock.json as an earlier version might have shipped it: the
// command group named bobclock, so tools from it are told apart from the
// shipped template's.
func oldClock(t *testing.T) []byte {
	t.Helper()
	data, err := fusiontemplates.Read("clock.json")
	if err != nil {
		t.Fatal(err)
	}
	s := strings.Replace(string(data), `"clock": {`, `"bobclock": {`, 1)
	if s == string(data) {
		t.Fatal("clock.json changed shape; update oldClock")
	}
	return []byte(s)
}

// A link in fusion/ to a template follows the template: after a start
// rewrites fusion-templates/ with a new version, the link still resolves and
// the engine reads the new content. Nothing in fusion/ is changed.
func TestFusionTemplates_LinkFollowsRefresh(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks")
	}
	freshEngine(t)
	cfg := fusionConfig(t)
	cfg.Agents.List = []config.AgentConfig{{ID: "alice", Fusion: true, MCPTools: []string{"clock", "bobclock"}}}
	layout.Prepare(cfg)
	// The folder as an earlier version left it.
	if err := os.WriteFile(filepath.Join(cfg.FusionTemplatesPath(), "clock.json"), oldClock(t), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cfg.FusionPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(cfg.FusionPath(), "clock.json")
	rel := filepath.Join("..", config.FusionTemplatesDirName, "clock.json")
	if err := os.Symlink(rel, link); err != nil {
		t.Fatal(err)
	}

	layout.Prepare(cfg)

	if got, err := os.Readlink(link); err != nil || got != rel {
		t.Fatalf("link after the refresh = %q, %v; want %q", got, err, rel)
	}
	entries, err := os.ReadDir(cfg.FusionPath())
	if err != nil || len(entries) != 1 {
		t.Errorf("fusion/ after the refresh = %v, %v; want only the link", entries, err)
	}
	got := registeredNames(cfg, "alice")
	if !slices.Contains(got, "clock_date") {
		t.Errorf("tools = %v, want clock_date from the refreshed template", got)
	}
	for _, name := range got {
		if strings.HasPrefix(name, "bobclock_") {
			t.Errorf("tool %s loaded from the earlier template", name)
		}
	}
}

// A copy in fusion/ is never changed by a start, whatever the template.
func TestFusionTemplates_CopyLeftAsItIs(t *testing.T) {
	freshEngine(t)
	cfg := fusionConfig(t)
	if err := os.MkdirAll(cfg.FusionPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(cfg.FusionPath(), "clock.json")
	if err := os.WriteFile(copied, oldClock(t), 0o600); err != nil {
		t.Fatal(err)
	}
	layout.Prepare(cfg)
	if data, err := os.ReadFile(copied); err != nil || string(data) != string(oldClock(t)) {
		t.Errorf("copy changed by a start: %v", err)
	}
	if entries, err := os.ReadDir(cfg.FusionPath()); err != nil || len(entries) != 1 {
		t.Errorf("fusion/ after a start = %v, %v; want only the copy", entries, err)
	}
}

// A link to a template no longer shipped dangles once the start removes the
// template; the engine still loads the other files and the start does not
// fail.
func TestFusionTemplates_DanglingLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks")
	}
	freshEngine(t)
	cfg := fusionConfig(t)
	cfg.Agents.List = []config.AgentConfig{{ID: "alice", Fusion: true, MCPTools: []string{"clock", "bobclock"}}}
	layout.Prepare(cfg)
	// A template an earlier version shipped, listed in the manifest.
	tdir := cfg.FusionTemplatesPath()
	if err := os.WriteFile(filepath.Join(tdir, "bobclock.json"), oldClock(t), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(tdir, fusiontemplates.ManifestName)
	m, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, append(m, "bobclock.json\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cfg.FusionPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"clock.json", "bobclock.json"} {
		if err := os.Symlink(filepath.Join("..", config.FusionTemplatesDirName, name), filepath.Join(cfg.FusionPath(), name)); err != nil {
			t.Fatal(err)
		}
	}

	layout.Prepare(cfg)

	if _, err := os.Stat(filepath.Join(tdir, "bobclock.json")); !os.IsNotExist(err) {
		t.Fatalf("template no longer shipped not removed: %v", err)
	}
	got := registeredNames(cfg, "alice")
	if !slices.Contains(got, "clock_date") {
		t.Errorf("tools = %v, want clock_date despite the dangling link", got)
	}
}
