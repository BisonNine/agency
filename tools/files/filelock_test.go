/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package files

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Many edits to one file at once (the calls of one model response, or of two
// agents sharing a folder) all take effect: none is lost to another that
// read the file before it was written.
func TestFileLock_ConcurrentEditsAllApply(t *testing.T) {
	for _, restrict := range []bool{true, false} {
		t.Run(fmt.Sprintf("restrict=%v", restrict), func(t *testing.T) {
			ws := t.TempDir()
			const n = 24
			var b strings.Builder
			for i := range n {
				fmt.Fprintf(&b, "line %02d: old\n", i)
			}
			path := filepath.Join(ws, "notes.txt")
			if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
				t.Fatal(err)
			}
			edit := NewEditFileTool(ws, restrict)
			appendTool := NewAppendFileTool(ws, restrict)
			insert := newRangeEditTool("insert", "lines", ws, restrict, "")
			var wg sync.WaitGroup
			for i := range n {
				// Half name the file relative to the workspace, half in full:
				// both spellings are one file.
				name := "notes.txt"
				if i%2 == 1 || !restrict {
					name = path
				}
				wg.Go(func() {
					res := edit.Execute(context.Background(), map[string]any{
						"path": name, "old_text": fmt.Sprintf("line %02d: old", i), "new_text": fmt.Sprintf("line %02d: new", i),
					})
					if res.IsError {
						t.Errorf("edit %d: %s", i, res.ForLLM)
					}
				})
				wg.Go(func() {
					res := appendTool.Execute(context.Background(), map[string]any{"path": name, "content": fmt.Sprintf("appended %02d\n", i)})
					if res.IsError {
						t.Errorf("append %d: %s", i, res.ForLLM)
					}
				})
				wg.Go(func() {
					res := insert.Execute(context.Background(), map[string]any{"path": name, "after_line": 0, "text": fmt.Sprintf("inserted %02d", i)})
					if res.IsError {
						t.Errorf("insert %d: %s", i, res.ForLLM)
					}
				})
			}
			wg.Wait()
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			for i := range n {
				for _, want := range []string{fmt.Sprintf("line %02d: new\n", i), fmt.Sprintf("appended %02d\n", i), fmt.Sprintf("inserted %02d\n", i)} {
					if !strings.Contains(string(got), want) {
						t.Errorf("lost change %q", strings.TrimSpace(want))
					}
				}
			}
			if strings.Contains(string(got), ": old") {
				t.Error("an edit was overwritten by a later write")
			}
			fileLocks.mu.Lock()
			left := len(fileLocks.m)
			fileLocks.mu.Unlock()
			if left != 0 {
				t.Errorf("%d locks left after every call returned", left)
			}
		})
	}
}

// Two spellings of one file share a lock, two files do not, and a file that
// does not exist yet (in a folder that does, or does not) can be locked.
func TestFileKey(t *testing.T) {
	ws := t.TempDir()
	if err := os.Mkdir(filepath.Join(ws, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	fsys := buildFs(ws, true, nil)
	same := [][2]string{
		{"sub/a.txt", filepath.Join(ws, "sub", "a.txt")},
		{"sub/a.txt", "sub/../sub/a.txt"},
		{"sub/a.txt", "sub/A.TXT"},
		{"new/deep/a.txt", "new/deep/./a.txt"},
	}
	for _, p := range same {
		if a, b := fileKey(fsys, p[0]), fileKey(fsys, p[1]); a != b {
			t.Errorf("%q and %q have keys %q and %q, want one", p[0], p[1], a, b)
		}
	}
	different := [][2]string{{"sub/a.txt", "sub/b.txt"}, {"sub/a.txt", "a.txt"}, {"new/a.txt", "other/a.txt"}}
	for _, p := range different {
		if a, b := fileKey(fsys, p[0]), fileKey(fsys, p[1]); a == b {
			t.Errorf("%q and %q share the key %q", p[0], p[1], a)
		}
	}
}

// Naming one file twice, or two files in either order, never deadlocks.
func TestLockFiles_OrderAndDuplicates(t *testing.T) {
	ws := t.TempDir()
	fsys := buildFs(ws, true, nil)
	lockFiles(fsys, "a.txt", "a.txt", filepath.Join(ws, "a.txt"))()
	var wg sync.WaitGroup
	for i := range 50 {
		first, second := "a.txt", "b.txt"
		if i%2 == 1 {
			first, second = second, first
		}
		wg.Go(func() { lockFiles(fsys, first, second)() })
	}
	wg.Wait()
}
