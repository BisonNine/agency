/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package files

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"go.bison9.com/agent/toolkit"

	"go.bison9.com/agency/config"
)

// A Writer writes where file_write would and refuses, with the same words,
// where it would not; an unrestricted Writer anchors a relative path at the
// workspace.
func TestWriter(t *testing.T) {
	if w := NewWriter(nil, "/ws"); w.Folder() != "" {
		t.Errorf("no config: folder %q", w.Folder())
	}

	ws := t.TempDir()
	cfg := config.DefaultConfig()
	w := NewWriter(cfg, ws)
	if w.Folder() != "files" {
		t.Errorf("default folder %q", w.Folder())
	}
	if err := w.WriteFile("files/a/b.md", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(ws, "files", "a", "b.md")); err != nil || string(got) != "x" {
		t.Errorf("written: %q %v", got, err)
	}
	err := w.WriteFile("tasks/c.md", []byte("x"), 0o600)
	want := NewWriteFileToolScoped(ws, true, "files").Execute(t.Context(), map[string]any{"path": "tasks/c.md", "content": "x"})
	if !toolkit.IsExpectedRefusal(err) || err.Error() != want.ForLLM {
		t.Errorf("outside the write folder: %v, want %q", err, want.ForLLM)
	}

	cfg.Agents.Defaults.RestrictToWorkspace = false
	if err := NewWriter(cfg, ws).WriteFile("d.md", []byte("y"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(ws, "d.md")); err != nil || string(got) != "y" {
		t.Errorf("unrestricted: %q %v", got, err)
	}
}

// CheckNew says whether CreateFile may create a file at a path, as file_write
// may write it: inside the write folder (folders to create included) and in
// an allowed folder it may, unless something is already there; anywhere else
// it refuses as the file tools do.
func TestWriter_CheckNew(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()
	allowed := t.TempDir()
	allowFolders(t, ws, allowed)
	mustWrite(t, filepath.Join(ws, "files", "taken.md"), "Alice's")
	if err := os.Symlink(outside, filepath.Join(ws, "files", "out")); err != nil {
		t.Fatal(err)
	}
	w := NewWriter(config.DefaultConfig(), ws)
	for _, tc := range []struct {
		path  string
		exist bool
		ok    bool
	}{
		{"files/new.md", false, true},
		{"files/a/b/new.md", false, true},
		{filepath.Join(ws, "files", "abs.md"), false, true},
		{filepath.Join(allowed, "sub", "new.md"), false, true},
		{"files/taken.md", true, false},
		{"files", true, false},
		{"notes.md", false, false},
		{"tasks/x.md", false, false},
		{"../x.md", false, false},
		{"files/../../x.md", false, false},
		{filepath.Join(outside, "x.md"), false, false},
		{"files/out/x.md", false, false},
	} {
		err := w.CheckNew(tc.path)
		switch {
		case tc.ok && err != nil:
			t.Errorf("%s: %v, want nil", tc.path, err)
		case tc.exist && !errors.Is(err, fs.ErrExist):
			t.Errorf("%s: %v, want fs.ErrExist", tc.path, err)
		case !tc.ok && !tc.exist && (err == nil || errors.Is(err, fs.ErrExist)):
			t.Errorf("%s: %v, want a refusal", tc.path, err)
		}
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Errorf("CheckNew wrote outside: %v %v", entries, err)
	}
	if _, err := os.Stat(filepath.Join(ws, "files", "a")); !os.IsNotExist(err) {
		t.Errorf("CheckNew created a folder: %v", err)
	}

	// Unrestricted: a relative path is the workspace's; anywhere else is
	// the host's, as for file_write.
	cfg := config.DefaultConfig()
	cfg.Agents.Defaults.RestrictToWorkspace = false
	free := NewWriter(cfg, ws)
	if err := free.CheckNew("files/taken.md"); !errors.Is(err, fs.ErrExist) {
		t.Errorf("unrestricted, existing: %v", err)
	}
	if err := free.CheckNew(filepath.Join(outside, "x.md")); err != nil {
		t.Errorf("unrestricted, outside: %v", err)
	}
}

// CheckNew refuses a read-only allowed folder.
func TestWriter_CheckNewReadOnlyAllowedFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only folder")
	}
	ws := t.TempDir()
	ro := t.TempDir()
	allowFolders(t, ws, ro)
	if err := os.Chmod(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(ro, 0o700); err != nil {
			t.Error(err)
		}
	})
	if err := NewWriter(config.DefaultConfig(), ws).CheckNew(filepath.Join(ro, "x.md")); err == nil || errors.Is(err, fs.ErrExist) {
		t.Errorf("read-only allowed folder: %v, want a refusal", err)
	}
}

// CreateFile creates a new file with its folders, at the modes file_write
// gives them, and never replaces one.
func TestWriter_CreateFile(t *testing.T) {
	ws := t.TempDir()
	w := NewWriter(config.DefaultConfig(), ws)
	if err := w.CreateFile("files/a/b/new.md", []byte("Bob's text"), nil); err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(ws, "files", "a", "b", "new.md")
	if got, err := os.ReadFile(full); err != nil || string(got) != "Bob's text" {
		t.Errorf("created: %q %v", got, err)
	}
	modes := modePolicy().ModesFor(full)
	if info, err := os.Stat(full); err != nil || info.Mode().Perm() != modes.File {
		t.Errorf("file mode = %v, want %v", info.Mode().Perm(), modes.File)
	}
	if info, err := os.Stat(filepath.Dir(full)); err != nil || info.Mode().Perm() != modes.Dir {
		t.Errorf("folder mode = %v, want %v", info.Mode().Perm(), modes.Dir)
	}
	if err := w.CreateFile("files/a/b/new.md", []byte("again"), nil); !errors.Is(err, fs.ErrExist) {
		t.Errorf("second create: %v, want fs.ErrExist", err)
	}
	if got, err := os.ReadFile(full); err != nil || string(got) != "Bob's text" {
		t.Errorf("replaced: %q %v", got, err)
	}
	if err := w.CreateFile("notes.md", []byte("x"), nil); err == nil {
		t.Error("created outside the write folder")
	}

	cfg := config.DefaultConfig()
	cfg.Agents.Defaults.RestrictToWorkspace = false
	if err := NewWriter(cfg, ws).CreateFile("top/c.md", []byte("y"), nil); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(ws, "top", "c.md")); err != nil || string(got) != "y" {
		t.Errorf("unrestricted: %q %v", got, err)
	}
}

func TestCanWriteFiles(t *testing.T) {
	for _, tc := range []struct {
		tools []string
		want  bool
	}{
		{[]string{"file_write"}, true},
		{[]string{"file_read_bytes", "file_edit", "file_append"}, false},
		{nil, false},
	} {
		if got := CanWriteFiles(&config.AgentConfig{ID: "alice", Tools: tc.tools}); got != tc.want {
			t.Errorf("CanWriteFiles(%v) = %v, want %v", tc.tools, got, tc.want)
		}
	}
	for _, tc := range []struct {
		name        string
		tools, deny []string
		want        bool
	}{
		{"granted, denied", []string{"file_write"}, []string{"file_write"}, false},
		{"wildcard", []string{"*"}, nil, true},
		{"prefix", []string{"file_*"}, nil, true},
		{"wildcard, denied", []string{"*"}, []string{"file_write"}, false},
		{"prefix, prefix denied", []string{"file_*"}, []string{"file_w*"}, false},
	} {
		if got := CanWriteFiles(&config.AgentConfig{ID: "bob", Tools: tc.tools, DenyTools: tc.deny}); got != tc.want {
			t.Errorf("%s: CanWriteFiles = %v, want %v", tc.name, got, tc.want)
		}
	}
	if CanWriteFiles(nil) {
		t.Error("CanWriteFiles(nil) = true")
	}
}

// CreateFile and file_write on one path at once: CreateFile holds the
// file's lock as file_write does, so exactly one writes the file and the
// other is told it is there; the file holds the winner's text.
func TestWriter_CreateFileRacesFileWrite(t *testing.T) {
	for i := range 50 {
		ws := t.TempDir()
		w := NewWriter(config.DefaultConfig(), ws)
		tool := NewWriteFileToolScoped(ws, true, "files")
		path := "files/race.md"
		var createErr error
		var writeRes *toolkit.Result
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			createErr = w.CreateFile(path, []byte("from CreateFile"), nil)
		}()
		go func() {
			defer wg.Done()
			<-start
			writeRes = tool.Execute(t.Context(), map[string]any{"path": path, "content": "from file_write"})
		}()
		close(start)
		wg.Wait()
		got, err := os.ReadFile(filepath.Join(ws, "files", "race.md"))
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case createErr == nil && writeRes.IsError:
			if string(got) != "from CreateFile" || !strings.Contains(writeRes.ForLLM, "file already exists") {
				t.Fatalf("run %d: CreateFile won, file %q, file_write said %q", i, got, writeRes.ForLLM)
			}
		case createErr != nil && !writeRes.IsError:
			if string(got) != "from file_write" || !errors.Is(createErr, fs.ErrExist) {
				t.Fatalf("run %d: file_write won, file %q, CreateFile said %v", i, got, createErr)
			}
		default:
			t.Fatalf("run %d: CreateFile %v, file_write %+v, file %q: want exactly one to win", i, createErr, writeRes, got)
		}
	}
}

// Describe gives the workspace's paths relative to it, as the agent names
// them, and leaves other text alone.
func TestWriter_Describe(t *testing.T) {
	ws := t.TempDir()
	w := NewWriter(config.DefaultConfig(), ws)
	for in, want := range map[string]string{
		"write denied: outside " + filepath.Join(ws, "files"):                    "write denied: outside files",
		"access denied: " + filepath.Join(ws, "files", "a.md") + " resolves out": "access denied: files/a.md resolves out",
		"permission denied: /elsewhere/a.md":                                     "permission denied: /elsewhere/a.md",
	} {
		if got := w.Describe(errors.New(in)); got != want {
			t.Errorf("Describe(%q) = %q, want %q", in, got, want)
		}
	}
	if got := NewWriter(nil, "").Describe(errors.New("x " + ws + "/a")); got != "x "+ws+"/a" {
		t.Errorf("no workspace = %q", got)
	}
}
