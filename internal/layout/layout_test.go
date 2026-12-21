/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package layout

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/internal/fusiontemplates"
)

// newConfig returns the default config with AGENCY_HOME at a fresh temp dir.
func newConfig(t *testing.T) (*config.Config, string) {
	t.Helper()
	home := filepath.Join(t.TempDir(), "agency-home")
	t.Setenv("AGENCY_HOME", home)
	return config.DefaultConfig(), home
}

func assertPrivateDir(t *testing.T, dir string) {
	t.Helper()
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat %s: %v", dir, err)
	}
	if !fi.IsDir() {
		t.Fatalf("%s is not a directory", dir)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o700 {
		t.Errorf("%s mode = %04o, want 0700", dir, fi.Mode().Perm())
	}
}

func TestPrepareFreshStartCreatesDirectories(t *testing.T) {
	cfg, home := newConfig(t)

	Prepare(cfg)

	assertPrivateDir(t, home)
	for _, dir := range []string{"internal", "bin", "cli", "skills", "cards", "common"} {
		assertPrivateDir(t, filepath.Join(home, dir))
	}
}

// A second start finds everything in place and changes nothing.
func TestPrepareIsIdempotent(t *testing.T) {
	cfg, home := newConfig(t)

	Prepare(cfg)
	stateFile := filepath.Join(home, "internal", "state.json")
	if err := os.WriteFile(stateFile, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	Prepare(cfg)

	b, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatalf("read %s: %v", stateFile, err)
	}
	if string(b) != "kept" {
		t.Errorf("state.json = %q after a second start, want it untouched", b)
	}
	for _, dir := range []string{"internal", "bin", "cli", "skills", "cards", "common"} {
		assertPrivateDir(t, filepath.Join(home, dir))
	}
}

// agents.common_dir is created instead of <AGENCY_HOME>/common.
func TestPrepareCommonDirOverride(t *testing.T) {
	cfg, home := newConfig(t)
	custom := filepath.Join(t.TempDir(), "shared")
	cfg.Agents.CommonDir = custom

	Prepare(cfg)

	assertPrivateDir(t, custom)
	if _, err := os.Lstat(filepath.Join(home, "common")); !os.IsNotExist(err) {
		t.Errorf("%s/common created although agents.common_dir is set (err %v)", home, err)
	}
}

// Without a data directory there is nothing to prepare.
func TestPrepareNoDataDir(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	Prepare(&config.Config{})
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("Prepare without a data directory created %v", entries)
	}
}

// A directory that cannot be created is skipped; the others are still made.
func TestPrepareContinuesPastAFailedDirectory(t *testing.T) {
	cfg, home := newConfig(t)
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	// A dangling link: it does not stat, and MkdirAll cannot replace it.
	skills := filepath.Join(home, "skills")
	if err := os.Symlink(filepath.Join(home, "missing"), skills); err != nil {
		t.Fatal(err)
	}

	Prepare(cfg)

	if fi, err := os.Lstat(skills); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("skills = %v, %v; want the link left alone", fi, err)
	}
	for _, dir := range []string{"internal", "bin", "cli", "cards", "common"} {
		assertPrivateDir(t, filepath.Join(home, dir))
	}
}

// A mode that cannot be set leaves the directory created and the start going.
func TestPrepareContinuesPastAFailedChmod(t *testing.T) {
	cfg, home := newConfig(t)
	saved := chmod
	t.Cleanup(func() { chmod = saved })
	chmod = func(name string, mode os.FileMode) error {
		if filepath.Base(name) == "cli" {
			return os.ErrPermission
		}
		return saved(name, mode)
	}

	Prepare(cfg)

	if fi, err := os.Stat(filepath.Join(home, "cli")); err != nil || !fi.IsDir() {
		t.Errorf("cli = %v, %v; want it created", fi, err)
	}
	for _, dir := range []string{"internal", "bin", "skills", "cards", "common"} {
		assertPrivateDir(t, filepath.Join(home, dir))
	}
}

// Every start refreshes fusion-templates/ to the templates the binary ships,
// with the default area's modes: this is how each install route (package,
// install, upgrade, a copied binary) brings them up to date.
func TestPrepareRefreshesFusionTemplates(t *testing.T) {
	cfg, home := newConfig(t)
	Prepare(cfg)

	dir := filepath.Join(home, config.FusionTemplatesDirName)
	assertPrivateDir(t, dir)
	for _, name := range fusiontemplates.Names() {
		p := filepath.Join(dir, name)
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
			t.Errorf("%s mode = %04o, want 0600", name, fi.Mode().Perm())
		}
	}

	edited := filepath.Join(dir, "clock.json")
	if err := os.WriteFile(edited, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	Prepare(cfg)
	want, err := fusiontemplates.Read("clock.json")
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(edited)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Error("the next start did not put the shipped clock.json back")
	}
}

// A start replaces a config in fusion/ named like a template and differing
// from it, keeping the old one as <name>.bak, and records it for Check up;
// the next start changes nothing and records nothing.
func TestPrepareUpdatesFusionConfigs(t *testing.T) {
	cfg, _ := newConfig(t)
	dir := cfg.FusionPath()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(dir, "metar.json")
	if err := os.WriteFile(live, []byte(`{"old": true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	Prepare(cfg)

	want, err := fusiontemplates.Read("metar.json")
	if err != nil {
		t.Fatal(err)
	}
	if got := readText(t, live); got != string(want) {
		t.Error("metar.json is not the shipped template")
	}
	if got := readText(t, live+fusiontemplates.BackupSuffix); got != `{"old": true}` {
		t.Errorf("backup = %q", got)
	}
	if u := FusionUpdate(); len(u.Replaced) != 1 || u.Replaced[0] != "metar.json" {
		t.Errorf("recorded update = %+v", u)
	}

	Prepare(cfg)
	if u := FusionUpdate(); !u.Empty() {
		t.Errorf("second start recorded %+v, want nothing", u)
	}
}

// An unwritable fusion/ does not stop the start: the config is left as it
// is and the failure is recorded.
func TestPrepareUnwritableFusionFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes a read-only folder")
	}
	cfg, _ := newConfig(t)
	dir := cfg.FusionPath()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(dir, "metar.json")
	if err := os.WriteFile(live, []byte(`{"old": true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})

	Prepare(cfg)

	if got := readText(t, live); got != `{"old": true}` {
		t.Errorf("metar.json = %q, want it unchanged", got)
	}
	u := FusionUpdate()
	if len(u.Failed) != 1 || u.Failed[0].Name != "metar.json" || u.Failed[0].Stage != fusiontemplates.StageFolder {
		t.Errorf("recorded update = %+v", u)
	}
	for _, sub := range []string{"internal", "bin", "skills"} {
		assertPrivateDir(t, filepath.Join(cfg.DataDir(), sub))
	}
}

func readText(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
