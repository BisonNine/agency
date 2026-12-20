/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package fusiontemplates

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"

	mcpfusion "go.bison9.com/mcpfusion/fusion"
)

// shippedSet is every template the binary carries.
var shippedSet = []string{"clock.json", "metar.json", "microsoft365.json"}

func TestNames_ExactlyTheShippedSet(t *testing.T) {
	if got := Names(); !slices.Equal(got, shippedSet) {
		t.Errorf("Names() = %v, want %v", got, shippedSet)
	}
}

// Each template parses and validates with Fusion's own loader, and defines
// the service or command group the manual names.
func TestTemplates_ParseAsFusionConfigs(t *testing.T) {
	for _, tc := range []struct {
		file     string
		services []string
		commands []string
	}{
		{file: "clock.json", commands: []string{"clock"}},
		{file: "metar.json", services: []string{"metar"}},
		{file: "microsoft365.json", services: []string{"microsoft365"}},
	} {
		t.Run(tc.file, func(t *testing.T) {
			data, err := Read(tc.file)
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := mcpfusion.LoadConfigFromJSON(data, tc.file)
			if err != nil {
				t.Fatalf("LoadConfigFromJSON: %v", err)
			}
			if got := sortedKeys(cfg.Services); !slices.Equal(got, tc.services) {
				t.Errorf("services = %v, want %v", got, tc.services)
			}
			if got := sortedKeys(cfg.Commands); !slices.Equal(got, tc.commands) {
				t.Errorf("command groups = %v, want %v", got, tc.commands)
			}
		})
	}
}

// The templates hold no secrets: the only values taken from fusion/env are
// these ${NAME} placeholders, which the manual lists per template.
func TestTemplates_PlaceholdersOnly(t *testing.T) {
	want := map[string][]string{
		"clock.json":        nil,
		"metar.json":        nil,
		"microsoft365.json": {"MS365_CLIENT_ID", "MS365_TENANT_ID"},
	}
	re := regexp.MustCompile(`\$\{([^}:]+)(?::[^}]*)?\}`)
	for _, name := range Names() {
		data, err := Read(name)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, m := range re.FindAllSubmatch(data, -1) {
			if n := string(m[1]); !slices.Contains(got, n) {
				got = append(got, n)
			}
		}
		sort.Strings(got)
		if !slices.Equal(got, want[name]) {
			t.Errorf("%s placeholders = %v, want %v", name, got, want[name])
		}
	}
}

// The clock example runs a fixed executable without a shell.
func TestClockTemplate_FixedExecutableNoShell(t *testing.T) {
	data, err := Read("clock.json")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := mcpfusion.LoadConfigFromJSON(data, "clock.json")
	if err != nil {
		t.Fatal(err)
	}
	cmds := cfg.Commands["clock"].Commands
	if len(cmds) != 1 || cmds[0].ID != "date" {
		t.Fatalf("clock commands = %+v, want one, date", cmds)
	}
	var free int
	for _, p := range cmds[0].Parameters {
		switch {
		case p.Name == "executable":
			if p.Default != "/bin/date" || !p.Static {
				t.Errorf("executable = %v (static %v), want a static /bin/date", p.Default, p.Static)
			}
		case p.Name == "use_shell" || p.Name == "shell_interpreter":
			t.Errorf("clock uses a shell control parameter %q", p.Name)
		case !p.Static:
			free++
			if p.Required {
				t.Errorf("parameter %q is required; the example takes only optional ones", p.Name)
			}
		}
	}
	if free > 1 {
		t.Errorf("clock takes %d parameters, want at most one", free)
	}
}

// upstreamTemplates is FUSION_UPSTREAM_TEMPLATES from the Makefile: the
// templates vendored from the MCPFusion module, which `make update-deps`
// copies.
func upstreamTemplates(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if rest, ok := strings.CutPrefix(line, "FUSION_UPSTREAM_TEMPLATES :="); ok {
			names := strings.Fields(rest)
			sort.Strings(names)
			return names
		}
	}
	t.Fatal("Makefile has no FUSION_UPSTREAM_TEMPLATES")
	return nil
}

// The vendored copies equal the MCPFusion module's configs/ files at the
// version in go.mod; `make update-deps` refreshes them after an update.
func TestVendoredTemplates_MatchModule(t *testing.T) {
	upstream := upstreamTemplates(t)
	if want := []string{"metar.json", "microsoft365.json"}; !slices.Equal(upstream, want) {
		t.Errorf("FUSION_UPSTREAM_TEMPLATES = %v, want %v", upstream, want)
	}
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "go.bison9.com/mcpfusion").Output()
	if err != nil {
		t.Fatalf("go list the MCPFusion module: %v", err)
	}
	modDir := strings.TrimSpace(string(out))
	if modDir == "" {
		t.Fatal("the MCPFusion module is not in the module cache")
	}
	for _, name := range upstream {
		want, err := os.ReadFile(filepath.Join(modDir, "configs", name))
		if err != nil {
			t.Fatal(err)
		}
		got, err := Read(name)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("files/%s differs from %s/configs/%s; run `make update-deps`", name, modDir, name)
		}
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func shippedText(t *testing.T, name string) string {
	t.Helper()
	b, err := Read(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func assertMode(t *testing.T, p string, want os.FileMode) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != want {
		t.Errorf("%s mode = %04o, want %04o", p, fi.Mode().Perm(), want)
	}
}

// A first refresh creates the folder with the given modes, writes every
// template and the manifest; a second changes nothing.
func TestRefresh_CreatesThenIdempotent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "fusion-templates")
	ch, err := Refresh(dir, 0o750, 0o640)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ch.Written, shippedSet) || len(ch.Removed) != 0 {
		t.Errorf("first refresh = %+v, want every template written", ch)
	}
	assertMode(t, dir, 0o750)
	for _, name := range shippedSet {
		if got := readFile(t, filepath.Join(dir, name)); got != shippedText(t, name) {
			t.Errorf("%s differs from the shipped template", name)
		}
		assertMode(t, filepath.Join(dir, name), 0o640)
	}
	if got := readFile(t, filepath.Join(dir, ManifestName)); got != strings.Join(shippedSet, "\n")+"\n" {
		t.Errorf("manifest = %q", got)
	}

	before, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	ch, err = Refresh(dir, 0o750, 0o640)
	if err != nil || !ch.Empty() {
		t.Errorf("second refresh = %+v, %v; want nothing changed", ch, err)
	}
	after, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != len(after) {
		t.Errorf("second refresh left %d entries, had %d", len(after), len(before))
	}
}

// An edited template is put back; a template Agency shipped before and no
// longer ships is removed; a file the operator added is left alone, also
// when the manifest is lost.
func TestRefresh_ReplacesRemovesAndKeepsOperatorFiles(t *testing.T) {
	dir := t.TempDir()
	if _, err := Refresh(dir, 0o700, 0o600); err != nil {
		t.Fatal(err)
	}
	edited := filepath.Join(dir, "metar.json")
	if err := os.WriteFile(edited, []byte(`{"edited": true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// A template an earlier version shipped, recorded in the manifest.
	retired := filepath.Join(dir, "wxca.json")
	if err := os.WriteFile(retired, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(dir, ManifestName)
	if err := os.WriteFile(manifest, []byte("clock.json\nmetar.json\nmicrosoft365.json\nwxca.json\n../outside.json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(filepath.Dir(dir), "outside.json")
	if err := os.WriteFile(outside, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(dir, "mine.json")
	if err := os.WriteFile(mine, []byte(`{"mine": true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	ch, err := Refresh(dir, 0o700, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ch.Written, []string{"metar.json"}) || !slices.Equal(ch.Removed, []string{"wxca.json"}) {
		t.Errorf("refresh = %+v, want metar.json written and wxca.json removed", ch)
	}
	if readFile(t, edited) != shippedText(t, "metar.json") {
		t.Error("edited metar.json not put back")
	}
	if _, statErr := os.Stat(retired); !os.IsNotExist(statErr) {
		t.Errorf("retired template still there (%v)", statErr)
	}
	if readFile(t, mine) != `{"mine": true}` {
		t.Error("operator file changed")
	}
	if _, statErr := os.Stat(outside); statErr != nil {
		t.Errorf("a manifest entry reached outside the folder: %v", statErr)
	}
	if got := readFile(t, manifest); got != strings.Join(shippedSet, "\n")+"\n" {
		t.Errorf("manifest = %q", got)
	}

	// Without a manifest nothing is removed.
	if rmErr := os.Remove(manifest); rmErr != nil {
		t.Fatal(rmErr)
	}
	ch, err = Refresh(dir, 0o700, 0o600)
	if err != nil || len(ch.Removed) != 0 || len(ch.Written) != 0 {
		t.Errorf("refresh without manifest = %+v, %v; want only the manifest rewritten", ch, err)
	}
	if readFile(t, mine) != `{"mine": true}` {
		t.Error("operator file changed")
	}
}

// A path that is a file, not a folder, is refused without writing.
func TestRefresh_NotAFolder(t *testing.T) {
	p := filepath.Join(t.TempDir(), "fusion-templates")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Refresh(p, 0o700, 0o600); err == nil {
		t.Error("Refresh on a file: no error")
	}
	if readFile(t, p) != "x" {
		t.Error("file changed")
	}
}

// A template that cannot be written is reported; the others are still
// written.
func TestRefresh_ContinuesPastAFailure(t *testing.T) {
	dir := t.TempDir()
	// A folder in a template's place cannot be replaced by a file.
	if err := os.Mkdir(filepath.Join(dir, "metar.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	ch, err := Refresh(dir, 0o700, 0o600)
	if err == nil || !strings.Contains(err.Error(), "metar.json") {
		t.Errorf("err = %v, want one naming metar.json", err)
	}
	if !slices.Equal(ch.Written, []string{"clock.json", "microsoft365.json"}) {
		t.Errorf("written = %v", ch.Written)
	}
}

func sortedKeys[V any](m map[string]V) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
