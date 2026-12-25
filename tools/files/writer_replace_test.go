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
	"syscall"
	"testing"

	"go.bison9.com/agency/config"
)

// CreateFile replaces only a regular file whose content has a digest in
// replaceable, keeping the mode file_write gives it; anything else there is
// fs.ErrExist and left as it was.
func TestWriter_CreateFileReplaceable(t *testing.T) {
	ws := t.TempDir()
	w := NewWriter(config.DefaultConfig(), ws)
	full := filepath.Join(ws, "files", "out.md")
	if err := w.CreateFile("files/out.md", []byte("first"), nil); err != nil {
		t.Fatal(err)
	}
	if err := w.CreateFile("files/out.md", []byte("second"), []string{Digest([]byte("other")), Digest([]byte("first"))}); err != nil {
		t.Fatalf("own file: %v", err)
	}
	if got, err := os.ReadFile(full); err != nil || string(got) != "second" {
		t.Errorf("replaced: %q %v", got, err)
	}
	if !w.Owns("files/out.md", []string{Digest([]byte("second"))}) || w.Owns("files/out.md", []string{Digest([]byte("first"))}) || w.Owns("files/out.md", nil) {
		t.Error("Owns is wrong")
	}
	if info, err := os.Stat(full); err != nil || info.Mode().Perm() != modePolicy().ModesFor(full).File {
		t.Errorf("mode after replace: %v %v", info, err)
	}
	if err := w.CreateFile("files/out.md", []byte("third"), []string{Digest([]byte("first"))}); !errors.Is(err, fs.ErrExist) {
		t.Errorf("not own: %v, want fs.ErrExist", err)
	}
	if got, err := os.ReadFile(full); err != nil || string(got) != "second" {
		t.Errorf("a file not its own was replaced: %q", got)
	}

	// A link to a file with an own digest is never replaced: digestOf's Lstat
	// sees a link, not a regular file. A folder is never replaced either.
	target := filepath.Join(ws, "files", "target.md")
	if err := os.WriteFile(target, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target.md", filepath.Join(ws, "files", "link.md")); err != nil {
		t.Fatal(err)
	}
	if err := w.CreateFile("files/link.md", []byte("new"), []string{Digest([]byte("mine"))}); !errors.Is(err, fs.ErrExist) {
		t.Errorf("link: %v, want fs.ErrExist", err)
	}
	if w.Owns("files/link.md", []string{Digest([]byte("mine"))}) {
		t.Error("Owns a link")
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "mine" {
		t.Errorf("through the link: %q", got)
	}
	if err := os.Mkdir(filepath.Join(ws, "files", "dir.md"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := w.CreateFile("files/dir.md", []byte("new"), []string{Digest(nil)}); !errors.Is(err, fs.ErrExist) {
		t.Errorf("folder: %v, want fs.ErrExist", err)
	}
}

// writeExcl leaves no temp file behind, never replaces anything, and writes
// directly where the file system has no hard links.
func TestWriteExcl(t *testing.T) {
	ops := func(link func(string, string) error) exclOps {
		return exclOps{openFile: os.OpenFile, link: link, remove: os.Remove, chmod: os.Chmod}
	}
	noTemp := func(t *testing.T, dir string) {
		t.Helper()
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".tmp-") {
				t.Errorf("temp file left: %s", e.Name())
			}
		}
	}
	for _, tc := range []struct {
		name string
		link func(string, string) error
	}{
		{"links", os.Link},
		{"no links", func(o, n string) error { return &os.LinkError{Op: "link", Old: o, New: n, Err: syscall.EPERM} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "a.md")
			if err := writeExcl(ops(tc.link), p, []byte("Alice's text"), 0o640); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(p); err != nil || string(got) != "Alice's text" {
				t.Errorf("file = %q %v", got, err)
			}
			if info, err := os.Stat(p); err != nil || info.Mode().Perm() != 0o640 {
				t.Errorf("mode = %v %v", info, err)
			}
			if err := writeExcl(ops(tc.link), p, []byte("Bob's text"), 0o640); !errors.Is(err, fs.ErrExist) {
				t.Errorf("second write: %v, want fs.ErrExist", err)
			}
			if got, err := os.ReadFile(p); err != nil || string(got) != "Alice's text" {
				t.Errorf("replaced: %q", got)
			}
			noTemp(t, dir)
		})
	}
}
