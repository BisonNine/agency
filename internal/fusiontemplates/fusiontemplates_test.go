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

// makefileList returns the names the Makefile assigns to variable, sorted.
func makefileList(t *testing.T, variable string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if rest, ok := strings.CutPrefix(line, variable+" :="); ok {
			names := strings.Fields(rest)
			sort.Strings(names)
			return names
		}
	}
	t.Fatalf("Makefile has no %s", variable)
	return nil
}

// moduleConfigs returns the *.json files of the MCPFusion module's configs/
// and configs/examples/ folders at the version in go.mod, by file name.
func moduleConfigs(t *testing.T) map[string]string {
	t.Helper()
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "go.bison9.com/mcpfusion").Output()
	if err != nil {
		t.Fatalf("go list the MCPFusion module: %v", err)
	}
	modDir := strings.TrimSpace(string(out))
	if modDir == "" {
		t.Fatal("the MCPFusion module is not in the module cache")
	}
	files := map[string]string{}
	for _, pattern := range []string{"configs/*.json", "configs/examples/*.json"} {
		matches, err := filepath.Glob(filepath.Join(modDir, pattern))
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range matches {
			name := filepath.Base(p)
			if prev, dup := files[name]; dup {
				t.Errorf("two module files are named %s: %s and %s; the flat copy would lose one", name, prev, p)
			}
			files[name] = p
		}
	}
	if len(files) == 0 {
		t.Fatalf("no configs found in %s", modDir)
	}
	return files
}

// Every file in the MCPFusion module's configs/ (and configs/examples/) is
// a decision: in the Makefile's FUSION_TEMPLATES_SHIP or FUSION_TEMPLATES_SKIP,
// never both. The embedded set is the shipped list plus Agency's own
// templates, and each vendored copy equals the module's file; `make
// update-deps` refreshes them after an update.
func TestVendoredTemplates_MatchModule(t *testing.T) {
	ship := makefileList(t, "FUSION_TEMPLATES_SHIP")
	skip := makefileList(t, "FUSION_TEMPLATES_SKIP")
	own := makefileList(t, "FUSION_OWN_TEMPLATES")
	for _, name := range ship {
		if slices.Contains(skip, name) {
			t.Errorf("%s is in both FUSION_TEMPLATES_SHIP and FUSION_TEMPLATES_SKIP", name)
		}
	}

	module := moduleConfigs(t)
	for name, src := range module {
		switch {
		case slices.Contains(own, name):
			t.Errorf("module file %s has the name of Agency's own template", src)
		case !slices.Contains(ship, name) && !slices.Contains(skip, name):
			t.Errorf("module file %s is new: add %s to FUSION_TEMPLATES_SHIP or FUSION_TEMPLATES_SKIP in the Makefile", src, name)
		}
	}
	for _, name := range ship {
		src, ok := module[name]
		if !ok {
			t.Errorf("shipped %s is not in the MCPFusion module; remove it from FUSION_TEMPLATES_SHIP", name)
			continue
		}
		got, err := Read(name)
		if err != nil {
			t.Errorf("%s is in FUSION_TEMPLATES_SHIP but not embedded; run `make update-deps`", name)
			continue
		}
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, data) {
			t.Errorf("files/%s differs from %s; run `make update-deps`", name, src)
		}
	}

	want := append(slices.Clone(ship), own...)
	sort.Strings(want)
	if got := Names(); !slices.Equal(got, want) {
		t.Errorf("Names() = %v, want %v; run `make update-deps`", got, want)
	}
	for _, name := range skip {
		if _, err := Read(name); err == nil {
			t.Errorf("%s is in FUSION_TEMPLATES_SKIP but embedded", name)
		}
	}
}

// manualRow is a row of the manual's table of shipped templates.
type manualRow struct {
	file, services, kind, needs string
}

// manualTemplates returns the rows of the table under "## Shipped templates"
// in manual/mcpfusion.md, by file name.
func manualTemplates(t *testing.T) map[string]manualRow {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "manual", "mcpfusion.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(data), "\n## Shipped templates\n")
	if !ok {
		t.Fatal("manual/mcpfusion.md has no Shipped templates section")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	rows := map[string]manualRow{}
	for line := range strings.SplitSeq(section, "\n") {
		if !strings.HasPrefix(line, "| `") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "| "), " | ")
		if len(cells) != 5 {
			t.Errorf("manual row has %d cells, want 5: %s", len(cells), line)
			continue
		}
		file := strings.Trim(cells[0], "`")
		if _, dup := rows[file]; dup {
			t.Errorf("manual lists %s twice", file)
		}
		rows[file] = manualRow{file: file, services: cells[1], kind: cells[3], needs: cells[4]}
	}
	return rows
}

// templateKind is the manual's "Type" for a template: what its services and
// command groups are, in a fixed order.
func templateKind(cfg *mcpfusion.Config) string {
	has := map[string]bool{}
	for _, s := range cfg.Services {
		switch s.Transport {
		case mcpfusion.TransportTypeStdio:
			has["MCP server (program)"] = true
		case mcpfusion.TransportTypeMCPHTTP:
			has["MCP server (HTTP)"] = true
		default:
			has["REST API"] = true
		}
	}
	if len(cfg.Commands) > 0 {
		has["Commands"] = true
	}
	var kinds []string
	for _, k := range []string{"REST API", "MCP server (program)", "MCP server (HTTP)", "Commands"} {
		if has[k] {
			kinds = append(kinds, k)
		}
	}
	return strings.Join(kinds, ", ")
}

// Every shipped template loads in Fusion's own engine, without the
// environment values it names, and the manual's table lists exactly the
// shipped templates with the services or command groups each defines, its
// type, and every ${NAME} it takes from fusion/env.
func TestTemplates_LoadAndMatchTheManual(t *testing.T) {
	rows := manualTemplates(t)
	names := Names()
	listed := make([]string, 0, len(rows))
	for file := range rows {
		listed = append(listed, file)
	}
	sort.Strings(listed)
	if !slices.Equal(listed, names) {
		t.Errorf("manual table lists %v, shipped are %v", listed, names)
	}
	placeholder := regexp.MustCompile(`\$\{([^}:]+)(?::[^}]*)?\}`)
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			data, err := Read(name)
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := mcpfusion.LoadConfigFromJSON(data, name)
			if err != nil {
				t.Fatalf("LoadConfigFromJSON: %v", err)
			}
			row, ok := rows[name]
			if !ok {
				return // reported above
			}
			keys := append(sortedKeys(cfg.Services), sortedKeys(cfg.Commands)...)
			var cell []string
			for k := range strings.SplitSeq(row.services, ", ") {
				cell = append(cell, strings.Trim(k, "`"))
			}
			sort.Strings(keys)
			sort.Strings(cell)
			if !slices.Equal(cell, keys) {
				t.Errorf("manual names %v, the template defines %v", cell, keys)
			}
			if want := templateKind(cfg); row.kind != want {
				t.Errorf("manual type %q, want %q", row.kind, want)
			}
			for _, m := range placeholder.FindAllSubmatch(data, -1) {
				if env := string(m[1]); !strings.Contains(row.needs, "`"+env+"`") {
					t.Errorf("manual does not name %s, which the template takes from fusion/env", env)
				}
			}
		})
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
	shippedSet := Names()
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
	if got := readFile(t, manifest); got != strings.Join(Names(), "\n")+"\n" {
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
	want := slices.DeleteFunc(Names(), func(n string) bool { return n == "metar.json" })
	if !slices.Equal(ch.Written, want) {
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
