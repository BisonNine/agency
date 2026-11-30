/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package tools_test

import (
	"testing"

	"go.bison9.com/agent/toolkit"
	"go.bison9.com/agent/toolspec"

	toolsfiles "go.bison9.com/agency/tools/files"
	toolssession "go.bison9.com/agency/tools/session"
)

// TestSessionScopedInterface verifies that every session tool the provider
// publishes declares SessionScoped, so the MCP dispatcher injects the session
// key for each of them without a hardcoded list.
func TestSessionScopedInterface(t *testing.T) {
	defs := toolssession.GlobalProvider.RegisterTools(toolspec.Deps{})
	if len(defs) == 0 {
		t.Fatal("session provider published no tools")
	}
	for _, def := range defs {
		if !def.SessionScoped {
			t.Errorf("session tool %q is not SessionScoped", def.Name)
		}
	}
}

// TestNonSessionToolDoesNotImplementSessionScoped confirms that a tool that
// does not call ToolSessionKey should not implement SessionScoped. This is a
// representative spot-check — the registry never enforces the interface, but
// it documents the expected boundary.
func TestNonSessionToolDoesNotImplementSessionScoped(t *testing.T) {
	// ReadFileTool is a typical non-session tool. It must not accidentally
	// satisfy SessionScoped; if it does, that is an implementation mistake.
	var tool toolkit.Tool = toolsfiles.NewReadFileTool("", false, 0)
	if _, ok := tool.(toolkit.SessionScoped); ok {
		t.Errorf("ReadFileTool must not implement SessionScoped")
	}
}
