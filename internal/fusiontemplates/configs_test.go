/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package fusiontemplates

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// writeConfig writes data to dir/name with mode, exactly (umask aside).
func writeConfig(t *testing.T, dir, name, data string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

// An old copy of a template is backed up to <name>.bak and replaced by the
// shipped template, keeping its mode.
func TestUpdateConfigs_ReplacesDifferingCopy(t *testing.T) {
	dir := t.TempDir()
	live := writeConfig(t, dir, "metar.json", `{"old": true}`, 0o640)

	u := UpdateConfigs(dir, 0o600)

	if !slices.Equal(u.Replaced, []string{"metar.json"}) || len(u.Failed) != 0 || len(u.Links) != 0 {
		t.Fatalf("update = %+v, want metar.json replaced", u)
	}
	if got := readFile(t, live); got != shippedText(t, "metar.json") {
		t.Error("metar.json is not the shipped template")
	}
	if got := readFile(t, live+BackupSuffix); got != `{"old": true}` {
		t.Errorf("backup = %q, want the old content", got)
	}
	assertMode(t, live, 0o640)
	assertMode(t, live+BackupSuffix, 0o640)
	assertNoTempFiles(t, dir)
}

// A copy equal to the shipped template is not touched: no backup, no write.
func TestUpdateConfigs_IdenticalCopyUntouched(t *testing.T) {
	dir := t.TempDir()
	live := writeConfig(t, dir, "clock.json", shippedText(t, "clock.json"), 0o600)
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(live, old, old); err != nil {
		t.Fatal(err)
	}

	u := UpdateConfigs(dir, 0o600)

	if !u.Empty() {
		t.Errorf("update = %+v, want nothing", u)
	}
	fi, err := os.Stat(live)
	if err != nil {
		t.Fatal(err)
	}
	if !fi.ModTime().Equal(old) {
		t.Errorf("mtime = %v, want %v (unchanged)", fi.ModTime(), old)
	}
	if _, err := os.Lstat(live + BackupSuffix); !os.IsNotExist(err) {
		t.Errorf("backup written for an identical file (%v)", err)
	}
}

// A file whose name is not a template's, the env file and an existing
// backup of a template are never touched.
func TestUpdateConfigs_OtherFilesUntouched(t *testing.T) {
	dir := t.TempDir()
	mine := writeConfig(t, dir, "alice-weather.json", `{"mine": true}`, 0o600)
	env := writeConfig(t, dir, "env", "BOB_TOKEN=x\n", 0o600)
	bak := writeConfig(t, dir, "clock.json.bak", `{"kept": true}`, 0o600)

	u := UpdateConfigs(dir, 0o600)

	if !u.Empty() {
		t.Errorf("update = %+v, want nothing", u)
	}
	for p, want := range map[string]string{mine: `{"mine": true}`, env: "BOB_TOKEN=x\n", bak: `{"kept": true}`} {
		if got := readFile(t, p); got != want {
			t.Errorf("%s = %q, want %q", filepath.Base(p), got, want)
		}
	}
}

// An existing backup is overwritten by the version just replaced.
func TestUpdateConfigs_OverwritesExistingBackup(t *testing.T) {
	dir := t.TempDir()
	live := writeConfig(t, dir, "trello.json", `{"second": true}`, 0o600)
	writeConfig(t, dir, "trello.json"+BackupSuffix, `{"first": true}`, 0o600)

	u := UpdateConfigs(dir, 0o600)

	if !slices.Equal(u.Replaced, []string{"trello.json"}) {
		t.Fatalf("update = %+v", u)
	}
	if got := readFile(t, live+BackupSuffix); got != `{"second": true}` {
		t.Errorf("backup = %q, want the version just replaced", got)
	}
}

// A symlink named like a template is left exactly as it is; one whose
// content is not the shipped template is reported, one that is current is
// not.
func TestUpdateConfigs_SymlinksUntouched(t *testing.T) {
	dir := t.TempDir()
	elsewhere := filepath.Join(t.TempDir(), "bob-metar.json")
	if err := os.WriteFile(elsewhere, []byte(`{"bob": true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	current := filepath.Join(t.TempDir(), "clock.json")
	if err := os.WriteFile(current, []byte(shippedText(t, "clock.json")), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(dir, "metar.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(current, filepath.Join(dir, "clock.json")); err != nil {
		t.Fatal(err)
	}

	u := UpdateConfigs(dir, 0o600)

	if len(u.Replaced) != 0 || len(u.Failed) != 0 || !slices.Equal(u.Links, []string{"metar.json"}) {
		t.Errorf("update = %+v, want only metar.json reported as a link", u)
	}
	for name, target := range map[string]string{"metar.json": elsewhere, "clock.json": current} {
		got, err := os.Readlink(filepath.Join(dir, name))
		if err != nil || got != target {
			t.Errorf("%s link = %q, %v; want %q", name, got, err, target)
		}
	}
	if got := readFile(t, elsewhere); got != `{"bob": true}` {
		t.Error("link target changed")
	}
	if _, err := os.Lstat(filepath.Join(dir, "metar.json"+BackupSuffix)); !os.IsNotExist(err) {
		t.Errorf("backup written for a link (%v)", err)
	}
}

// A folder named like a template is ignored.
func TestUpdateConfigs_FolderIgnored(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "metar.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if u := UpdateConfigs(dir, 0o600); !u.Empty() {
		t.Errorf("update = %+v, want nothing", u)
	}
}

// When the backup cannot be written, the live file is not replaced and the
// failure is reported as a backup failure; other files are still updated.
func TestUpdateConfigs_BackupFailureKeepsLiveFile(t *testing.T) {
	dir := t.TempDir()
	live := writeConfig(t, dir, "metar.json", `{"old": true}`, 0o600)
	// A folder in the backup's place cannot be replaced by a file.
	if err := os.Mkdir(live+BackupSuffix, 0o700); err != nil {
		t.Fatal(err)
	}
	other := writeConfig(t, dir, "trello.json", `{"old": true}`, 0o600)

	u := UpdateConfigs(dir, 0o600)

	if len(u.Failed) != 1 || u.Failed[0].Name != "metar.json" || u.Failed[0].Stage != StageBackup || u.Failed[0].Err == nil {
		t.Fatalf("failed = %+v, want metar.json at the backup stage", u.Failed)
	}
	if !slices.Equal(u.Replaced, []string{"trello.json"}) {
		t.Errorf("replaced = %v, want trello.json", u.Replaced)
	}
	if got := readFile(t, live); got != `{"old": true}` {
		t.Errorf("live file = %q, want it unchanged", got)
	}
	if got := readFile(t, other); got != shippedText(t, "trello.json") {
		t.Error("trello.json not replaced")
	}
	assertNoTempFiles(t, dir)
}

// A folder the process cannot write is reported per file and nothing is
// changed.
func TestUpdateConfigs_UnwritableFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes a read-only folder")
	}
	dir := t.TempDir()
	live := writeConfig(t, dir, "metar.json", `{"old": true}`, 0o600)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})

	u := UpdateConfigs(dir, 0o600)

	if len(u.Failed) != 1 || u.Failed[0].Name != "metar.json" || u.Failed[0].Stage != StageFolder {
		t.Fatalf("failed = %+v, want metar.json at the folder stage", u.Failed)
	}
	if len(u.Replaced) != 0 {
		t.Errorf("replaced = %v", u.Replaced)
	}
	if got := readFile(t, live); got != `{"old": true}` {
		t.Errorf("live file = %q, want it unchanged", got)
	}
}

// A missing folder is nothing to update.
func TestUpdateConfigs_MissingFolder(t *testing.T) {
	if u := UpdateConfigs(filepath.Join(t.TempDir(), "fusion"), 0o600); !u.Empty() {
		t.Errorf("update = %+v, want nothing", u)
	}
}

// A second run after a replacement changes nothing.
func TestUpdateConfigs_SecondRunNoOp(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "metar.json", `{"old": true}`, 0o600)
	if u := UpdateConfigs(dir, 0o600); len(u.Replaced) != 1 {
		t.Fatalf("first run = %+v", u)
	}
	before := dirState(t, dir)
	if u := UpdateConfigs(dir, 0o600); !u.Empty() {
		t.Errorf("second run = %+v, want nothing", u)
	}
	if after := dirState(t, dir); !slices.Equal(before, after) {
		t.Errorf("second run changed the folder: %v -> %v", before, after)
	}
}

// dirState lists each entry's name, size and mtime.
func dirState(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		fi, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%s %v %d", e.Name(), fi.ModTime(), fi.Size()))
	}
	return out
}

func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, ".*"))
	if err != nil {
		t.Fatal(err)
	}
	matches = slices.DeleteFunc(matches, func(m string) bool { return filepath.Base(m) == WrittenManifestName })
	if len(matches) != 0 {
		t.Errorf("temporary files left: %v", matches)
	}
}

// templateSet is a set of shipped templates a test can change between runs,
// as a later release ships new versions.
type templateSet map[string]string

func (ts templateSet) names() []string { return slices.Sorted(maps.Keys(ts)) }

func (ts templateSet) read(name string) ([]byte, error) {
	data, ok := ts[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	return []byte(data), nil
}

func (ts templateSet) update(dir string) ConfigUpdate {
	return updateConfigs(dir, 0o600, ts.names(), ts.read)
}

// The operator's own version survives in the .bak across template updates:
// a file that still holds the template Agency left there is replaced without
// touching the backup.
func TestUpdateConfigs_OperatorVersionSurvivesTemplateUpdates(t *testing.T) {
	dir := t.TempDir()
	live := writeConfig(t, dir, "metar.json", `{"alice": "mine"}`, 0o640)
	ts := templateSet{"metar.json": `{"v": 1}`}

	if u := ts.update(dir); !slices.Equal(u.Replaced, []string{"metar.json"}) || len(u.Updated) != 0 {
		t.Fatalf("first start = %+v, want metar.json replaced with a backup", u)
	}
	for v := 2; v <= 3; v++ {
		ts["metar.json"] = fmt.Sprintf(`{"v": %d}`, v)
		u := ts.update(dir)
		if !slices.Equal(u.Updated, []string{"metar.json"}) || len(u.Replaced) != 0 || len(u.Failed) != 0 {
			t.Fatalf("template v%d = %+v, want metar.json updated without a backup", v, u)
		}
		if got := readFile(t, live); got != ts["metar.json"] {
			t.Errorf("template v%d: live = %q", v, got)
		}
		if got := readFile(t, live+BackupSuffix); got != `{"alice": "mine"}` {
			t.Errorf("template v%d: backup = %q, want the operator's version", v, got)
		}
		assertMode(t, live, 0o640)
	}
	assertNoTempFiles(t, dir)
}

// An operator's edit made after a replacement is the version to keep: the
// next template update backs it up over the older backup.
func TestUpdateConfigs_NewOperatorEditReplacesBackup(t *testing.T) {
	dir := t.TempDir()
	live := writeConfig(t, dir, "metar.json", `{"alice": 1}`, 0o600)
	ts := templateSet{"metar.json": `{"v": 1}`}
	ts.update(dir)

	writeConfig(t, dir, "metar.json", `{"bob": 2}`, 0o600)
	ts["metar.json"] = `{"v": 2}`
	u := ts.update(dir)

	if !slices.Equal(u.Replaced, []string{"metar.json"}) || len(u.Updated) != 0 {
		t.Fatalf("update = %+v, want metar.json replaced with a backup", u)
	}
	if got := readFile(t, live+BackupSuffix); got != `{"bob": 2}` {
		t.Errorf("backup = %q, want the new edit", got)
	}
	if got := readFile(t, live); got != `{"v": 2}` {
		t.Errorf("live = %q", got)
	}
}

// Without a usable manifest a differing file is backed up, as before there
// was one: a missing manifest, a corrupt one, and one whose digest does not
// match.
func TestUpdateConfigs_UnusableManifestBacksUp(t *testing.T) {
	for name, manifest := range map[string]*string{
		"missing":  nil,
		"corrupt":  new("not a manifest\x00\n\n  metar.json\nzz  metar.json\n"),
		"mismatch": new(digest([]byte("something else")) + "  metar.json\n"),
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			live := writeConfig(t, dir, "metar.json", `{"v": 1}`, 0o600)
			if manifest != nil {
				writeConfig(t, dir, WrittenManifestName, *manifest, 0o600)
			}
			ts := templateSet{"metar.json": `{"v": 2}`}

			u := ts.update(dir)

			if !slices.Equal(u.Replaced, []string{"metar.json"}) || len(u.Updated) != 0 {
				t.Fatalf("update = %+v, want metar.json replaced with a backup", u)
			}
			if got := readFile(t, live+BackupSuffix); got != `{"v": 1}` {
				t.Errorf("backup = %q", got)
			}
			if got := readWritten(dir)["metar.json"]; got != digest([]byte(`{"v": 2}`)) {
				t.Errorf("manifest records %q, want the template just written", got)
			}
		})
	}
}

// A file already equal to the template is recorded, so the next template
// update replaces it without a backup; nothing else is written.
func TestUpdateConfigs_CurrentTemplateRecorded(t *testing.T) {
	dir := t.TempDir()
	live := writeConfig(t, dir, "metar.json", `{"v": 1}`, 0o600)
	ts := templateSet{"metar.json": `{"v": 1}`}
	if u := ts.update(dir); !u.Empty() {
		t.Fatalf("update = %+v, want nothing", u)
	}
	ts["metar.json"] = `{"v": 2}`
	if u := ts.update(dir); !slices.Equal(u.Updated, []string{"metar.json"}) {
		t.Fatalf("update = %+v, want metar.json updated", u)
	}
	if _, err := os.Lstat(live + BackupSuffix); !os.IsNotExist(err) {
		t.Errorf("backup written for an unedited template (%v)", err)
	}
}
