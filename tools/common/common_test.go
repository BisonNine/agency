/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package common

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"go.bison9.com/agent/toolspec"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/tools"
)

// newDeps builds a toolspec.Deps with a config whose common dir is commonDir,
// confining the agent to its workspace and its writes to files/ as the
// defaults do, and a ToolDeps for an agent rooted at workspace with the given
// per-agent config.
func newDeps(t *testing.T, commonDir, workspace string, agentCfg *config.AgentConfig) toolspec.Deps {
	t.Helper()
	cfg := &config.Config{}
	cfg.Agents.CommonDir = commonDir
	cfg.Agents.Defaults.RestrictToWorkspace = true
	cfg.Agents.Defaults.WorkspaceWriteSubdir = "files"
	return toolspec.Deps{
		Cfg:  cfg,
		Host: tools.ToolDeps{Workspace: workspace, AgentCfg: agentCfg},
	}
}

// findTool returns the named bare tool definition, or fails.
func findTool(t *testing.T, defs []toolspec.ToolDefinition, name string) toolspec.ToolDefinition {
	t.Helper()
	for _, d := range defs {
		if d.Name == name {
			return d
		}
	}
	t.Fatalf("tool %q not registered", name)
	return toolspec.ToolDefinition{}
}

func call(t *testing.T, d toolspec.ToolDefinition, args map[string]any) *toolspec.Result {
	t.Helper()
	res, err := d.Handler(&toolspec.ToolCall{Ctx: context.Background(), Args: args})
	if err != nil {
		t.Fatalf("handler returned error: %v", err)
	}
	return res
}

// TestPutListGetDelete exercises the full round trip: put a workspace file into
// common, list shows it, get copies it back into workspace/files, delete removes it.
func TestPutListGetDelete(t *testing.T) {
	commonDir := t.TempDir()
	workspace := t.TempDir()

	// Seed a file in the agent workspace.
	srcPath := filepath.Join(workspace, "notes.txt")
	if err := os.WriteFile(srcPath, []byte("hello common"), 0o644); err != nil {
		t.Fatal(err)
	}

	defs := GlobalProvider.RegisterTools(newDeps(t, commonDir, workspace, nil))
	put := findTool(t, defs, "put")
	list := findTool(t, defs, "list")
	get := findTool(t, defs, "get")
	del := findTool(t, defs, "delete")

	// put workspace -> common
	if res := call(t, put, map[string]any{"path": "notes.txt"}); res.IsError {
		t.Fatalf("put failed: %s", res.ForLLM)
	}
	if _, err := os.Stat(filepath.Join(commonDir, "notes.txt")); err != nil {
		t.Fatalf("expected file copied into common: %v", err)
	}

	// list shows it
	res := call(t, list, map[string]any{})
	if res.IsError || !strings.Contains(res.ForLLM, "notes.txt") {
		t.Fatalf("list did not show notes.txt: %q (err=%v)", res.ForLLM, res.IsError)
	}

	// get common -> workspace/files
	if res := call(t, get, map[string]any{"name": "notes.txt"}); res.IsError {
		t.Fatalf("get failed: %s", res.ForLLM)
	}
	data, err := os.ReadFile(filepath.Join(workspace, "files", "notes.txt"))
	if err != nil {
		t.Fatalf("expected file in workspace/files: %v", err)
	}
	if string(data) != "hello common" {
		t.Errorf("content = %q, want 'hello common'", string(data))
	}

	// get with a renamed destination, creating an intermediate dir.
	if res := call(t, get, map[string]any{"name": "notes.txt", "as": "sub/renamed.txt"}); res.IsError {
		t.Fatalf("get as failed: %s", res.ForLLM)
	}
	if _, err := os.Stat(filepath.Join(workspace, "files", "sub", "renamed.txt")); err != nil {
		t.Fatalf("expected renamed file under files/sub: %v", err)
	}

	// delete removes it
	if res := call(t, del, map[string]any{"name": "notes.txt"}); res.IsError {
		t.Fatalf("delete failed: %s", res.ForLLM)
	}
	if _, err := os.Stat(filepath.Join(commonDir, "notes.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected file removed from common, stat err=%v", err)
	}
}

// TestPutCreatesCommonDir verifies put creates the common dir on first write.
func TestPutCreatesCommonDir(t *testing.T) {
	parent := t.TempDir()
	commonDir := filepath.Join(parent, "nonexistent-common")
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	defs := GlobalProvider.RegisterTools(newDeps(t, commonDir, workspace, nil))
	if res := call(t, findTool(t, defs, "put"), map[string]any{"path": "a.txt"}); res.IsError {
		t.Fatalf("put failed: %s", res.ForLLM)
	}
	fi, err := os.Stat(filepath.Join(commonDir, "a.txt"))
	if err != nil {
		t.Fatalf("expected common dir created with file: %v", err)
	}
	if runtime.GOOS != "windows" {
		// The common dir lives under AGENCY_HOME: created owner-only.
		di, err := os.Stat(commonDir)
		if err != nil {
			t.Fatal(err)
		}
		if got := di.Mode().Perm(); got != 0o700 {
			t.Errorf("common dir mode = %04o, want 0700", got)
		}
		if got := fi.Mode().Perm(); got != 0o600 {
			t.Errorf("common file mode = %04o, want 0600", got)
		}
	}
}

// TestAbsentWhenShareCommonFalse verifies the provider returns no tools for an
// agent that disables sharing.
func TestAbsentWhenShareCommonFalse(t *testing.T) {
	off := false
	defs := GlobalProvider.RegisterTools(newDeps(t, t.TempDir(), t.TempDir(), &config.AgentConfig{ShareCommon: &off}))
	if defs != nil {
		t.Fatalf("expected no tools when ShareCommon=false, got %d", len(defs))
	}
}

// TestPresentWhenShareCommonDefault verifies the tools are present when the
// per-agent toggle is unset (default ON).
func TestPresentWhenShareCommonDefault(t *testing.T) {
	defs := GlobalProvider.RegisterTools(newDeps(t, t.TempDir(), t.TempDir(), &config.AgentConfig{}))
	if len(defs) != 4 {
		t.Fatalf("expected 4 tools by default, got %d", len(defs))
	}
}

// TestEscapeRejected verifies "../" escapes are rejected on every common-side path.
func TestEscapeRejected(t *testing.T) {
	commonDir := t.TempDir()
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	defs := GlobalProvider.RegisterTools(newDeps(t, commonDir, workspace, nil))

	cases := []struct {
		tool string
		args map[string]any
	}{
		{"list", map[string]any{"subdir": "../escape"}},
		{"get", map[string]any{"name": "../escape.txt"}},
		{"get", map[string]any{"name": "a.txt", "as": "../escape.txt"}},
		{"put", map[string]any{"path": "a.txt", "as": "../escape.txt"}},
		{"put", map[string]any{"path": "../../etc/passwd"}},
		{"delete", map[string]any{"name": "../escape.txt"}},
	}
	for _, tc := range cases {
		res := call(t, findTool(t, defs, tc.tool), tc.args)
		if !res.IsError {
			t.Errorf("%s with %v: expected escape to be rejected", tc.tool, tc.args)
		}
	}
}
