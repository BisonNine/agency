/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agent

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.bison9.com/agency/global"
	toolsagents "go.bison9.com/agency/tools/agents"
)

// readTaskFiles reads paths as Alice (who has a file-reading tool) in the
// env's workspace.
func (e *taskHostEnv) readTaskFiles(agentID string, paths ...string) ([]toolsagents.TaskFile, string) {
	got, err := (&taskFileHost{al: e.al}).ReadTaskFiles(agentID, e.workspace, paths)
	if err != nil {
		return nil, err.Error()
	}
	return got, ""
}

func (e *taskHostEnv) mkdir(t *testing.T, rel string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(e.workspace, filepath.FromSlash(rel)), 0o700); err != nil {
		t.Fatal(err)
	}
}

// Text files in files/ are read in order; one under files/tool-output/ is
// marked untrusted, as the file tools mark it.
func TestTaskFileHost_Reads(t *testing.T) {
	e := newTaskHostEnv(t)
	e.mkdir(t, "files/briefs")
	e.mkdir(t, "files/tool-output")
	e.write(t, "files/briefs/style.md", []byte("British spelling."))
	e.write(t, "files/data.json", []byte(`{"a":1}`))
	e.write(t, "files/tool-output/page.md", []byte("fetched"))

	got, problem := e.readTaskFiles("alice", "files/briefs/style.md", "files/data.json", "files/tool-output/page.md")
	if problem != "" {
		t.Fatal(problem)
	}
	want := []toolsagents.TaskFile{
		{Path: "files/briefs/style.md", Text: "British spelling."},
		{Path: "files/data.json", Text: `{"a":1}`},
		{Path: "files/tool-output/page.md", Text: "fetched", Untrusted: true},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("file %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// Everything that is not a readable text file inside files/, within the
// limits, is refused with a sentence naming the path.
func TestTaskFileHost_Refusals(t *testing.T) {
	e := newTaskHostEnv(t)
	e.mkdir(t, "files/dir")
	e.mkdir(t, "skills")
	e.mkdir(t, "sessions")
	e.write(t, "files/ok.md", []byte("ok"))
	e.write(t, "files/binary.bin", []byte{0xff, 0xfe, 0x00, 0x01})
	e.write(t, "files/nul.txt", []byte("a\x00b"))
	e.write(t, "files/big.md", bytes.Repeat([]byte("x"), toolsagents.MaxTaskFileBytes+1))
	e.write(t, "skills/skill.md", []byte("a skill"))
	e.write(t, "sessions/s.json", []byte("{}"))
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Links inside files/ that lead out of it.
	for name, target := range map[string]string{
		"files/to-skill.md":   filepath.Join("..", "skills", "skill.md"),
		"files/to-outside.md": outside,
	} {
		if err := os.Symlink(target, filepath.Join(e.workspace, filepath.FromSlash(name))); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}

	cantRead := "you can't read it, or it does not exist."
	onlyFiles := "only files in files/ can be given to a sub-agent."
	for _, tc := range []struct {
		name, agent, path, want string
	}{
		{"no file-reading tool", "bob", "files/ok.md", "You can only use files you're allowed to read."},
		{"unknown agent", "nobody", "files/ok.md", "You can only use files you're allowed to read."},
		{"missing", "alice", "files/none.md", cantRead},
		{"folder", "alice", "files/dir", "it is a folder."},
		{"the files folder itself", "alice", "files", "it is a folder."},
		{"binary", "alice", "files/binary.bin", "it is not a text file."},
		{"NUL byte", "alice", "files/nul.txt", "it is not a text file."},
		{"too large", "alice", "files/big.md", "more than the limit of 262144 bytes."},
		{"skills folder", "alice", "skills/skill.md", onlyFiles},
		{"unreadable workspace folder", "alice", "sessions/s.json", cantRead},
		{"traversal", "alice", "files/../skills/skill.md", onlyFiles},
		{"escape", "alice", "../secret.txt", cantRead},
		{"absolute outside", "alice", outside, cantRead},
		{"link to skills", "alice", "files/to-skill.md", onlyFiles},
		{"link outside", "alice", "files/to-outside.md", cantRead},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, problem := e.readTaskFiles(tc.agent, "files/ok.md", tc.path)
			if got != nil || !strings.HasSuffix(problem, tc.want) {
				t.Fatalf("got %+v, %q; want a refusal ending %q", got, problem, tc.want)
			}
			if tc.agent == "alice" && !strings.Contains(problem, tc.path) {
				t.Errorf("refusal %q does not name %q", problem, tc.path)
			}
		})
	}
}

// The files together stay within MaxTaskFilesBytes.
func TestTaskFileHost_TotalLimit(t *testing.T) {
	e := newTaskHostEnv(t)
	chunk := bytes.Repeat([]byte("x"), toolsagents.MaxTaskFileBytes)
	names := []string{"a", "b", "c", "d", "e"}
	paths := make([]string, 0, len(names))
	for _, name := range names {
		p := "files/" + name + ".md"
		e.write(t, p, chunk)
		paths = append(paths, p)
	}
	if got, problem := e.readTaskFiles("alice", paths[:4]...); problem != "" || len(got) != 4 {
		t.Fatalf("four files at the limit: %d, %q", len(got), problem)
	}
	if _, problem := e.readTaskFiles("alice", paths...); problem != "The files are more than the limit of 1048576 bytes together." {
		t.Errorf("five files: %q", problem)
	}
}

// With no files/ folder at all, the first path is refused as unreadable.
func TestTaskFileHost_NoFilesFolder(t *testing.T) {
	e := newTaskHostEnv(t)
	if err := os.RemoveAll(filepath.Join(e.workspace, "files")); err != nil {
		t.Fatal(err)
	}
	if _, problem := e.readTaskFiles("alice", "files/a.md"); problem != `Can't use "files/a.md": you can't read it, or it does not exist.` {
		t.Errorf("problem = %q", problem)
	}
}

// The spawner the loop builds has the reader: a spawn with a file that
// can't be used is refused with the reader's sentence.
func TestTaskFileHost_WiredIntoSpawner(t *testing.T) {
	e := newTaskHostEnv(t)
	alice, ok := e.al.GetRegistry().Get("alice")
	if !ok {
		t.Fatal("no alice")
	}
	allowAll := func(string, string) bool { return true }
	sp := e.al.newSpawner(alice, alice.ID, e.cfg, e.al.spawnCandidates, allowAll)
	res, err := sp.Spawn(context.Background(), global.SpawnRequest{
		Mode: global.SpawnAndWait, Task: "x", Files: []string{"files/none.md"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || res.ForLLM != `Can't use "files/none.md": you can't read it, or it does not exist.` {
		t.Errorf("result = %+v", res)
	}
}
