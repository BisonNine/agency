/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package mcpserver

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"testing"

	"go.bison9.com/agent/toolkit"

	"go.bison9.com/agency/agenttoken"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/tools"
)

// captureLogs redirects the logger to a buffer for the duration of the test.
// The returned func must be deferred to restore the prior logger.
func captureLogs(t *testing.T) (*bytes.Buffer, func()) {
	t.Helper()
	var buf bytes.Buffer
	restore := logger.RedirectForTest(&buf)
	return &buf, restore
}

func TestDispatch_SuccessEmitsAuthorizedInfoPerCall(t *testing.T) {
	buf, restore := captureLogs(t)
	defer restore()

	rf := &mockTool{name: "read_file", params: map[string]any{}, result: toolkit.NewResult("ok")}
	regs := map[string]*tools.ToolRegistry{"alice": newRegistryWith(rf)}
	st := newSessionTokenStore()
	tok := st.Issue("alice", "test:alice:main", "/tmp/archive/alice")
	tracker := newFirstCallTracker(map[string]string{"alice": "/ws/alice"})

	for i := range 2 {
		out, isErr := dispatchToolCall(context.Background(), "read_file",
			map[string]any{"session_token": tok, "path": "x"}, st, resolverFor(regs), tracker, nil, nil, nil)
		if isErr {
			t.Fatalf("call %d unexpected error: %s", i, out)
		}
	}

	out := buf.String()
	if got := strings.Count(out, `"message":"MCP tool authorized"`); got != 2 {
		t.Errorf("expected 2 'MCP tool authorized' INFO entries, got %d in:\n%s", got, out)
	}
	if !strings.Contains(out, `"agent":"alice"`) {
		t.Errorf("expected agent field in authorized log:\n%s", out)
	}
	if !strings.Contains(out, `"tool":"read_file"`) {
		t.Errorf("expected tool field in authorized log:\n%s", out)
	}
	if !strings.Contains(out, `"workspace":"/ws/alice"`) {
		t.Errorf("expected workspace field in authorized log:\n%s", out)
	}
	// First-call breadcrumb still fires once.
	if got := strings.Count(out, `"message":"MCP call from agent"`); got != 1 {
		t.Errorf("expected exactly 1 'MCP call from agent' boot breadcrumb, got %d", got)
	}
	// Token must never appear in any captured log line.
	if strings.Contains(out, tok) {
		t.Errorf("token leaked into log output:\n%s", out)
	}
}

func TestDispatch_SubagentSentinelEmitsWarn(t *testing.T) {
	buf, restore := captureLogs(t)
	defer restore()

	st := newSessionTokenStore()
	st.Issue("alice", "test:alice:main", "/tmp/archive/alice")

	out, isErr := dispatchToolCall(context.Background(), "read_file",
		map[string]any{"session_token": agenttoken.SubagentSentinel}, st, resolverFor(nil), nil, nil, nil, nil)
	if !isErr {
		t.Fatalf("expected rejection, got: %s", out)
	}

	logs := buf.String()
	if got := strings.Count(logs, `"level":"warn"`); got != 1 {
		t.Errorf("expected exactly 1 WARN entry, got %d in:\n%s", got, logs)
	}
	if !strings.Contains(logs, `"message":"MCP token rejected: subagent sentinel"`) {
		t.Errorf("expected sentinel-rejection WARN, got:\n%s", logs)
	}
	if !strings.Contains(logs, `"reason":"subagent_sentinel"`) {
		t.Errorf("expected reason=subagent_sentinel, got:\n%s", logs)
	}
	if !strings.Contains(logs, `"tool":"read_file"`) {
		t.Errorf("expected tool field, got:\n%s", logs)
	}
}

func TestDispatch_InvalidTokenEmitsWarn(t *testing.T) {
	buf, restore := captureLogs(t)
	defer restore()

	st := newSessionTokenStore()
	realTok := st.Issue("alice", "test:alice:main", "/tmp/archive/alice")

	cases := []struct {
		name       string
		tok        string
		wantMsg    string
		wantReason string
		wantTokLen bool // invalid (non-empty) tokens log token_len; the no-token case does not
	}{
		{"empty", "", "MCP tool call presented no session_token", "no_token", false},
		{"malformed", "not-a-token", "MCP session token verification failed", "invalid_token", true},
		{"unknown", sessionTokenPrefix + strings.Repeat("a", 64), "MCP session token verification failed", "invalid_token", true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			buf.Reset()
			out, isErr := dispatchToolCall(context.Background(), "read_file",
				map[string]any{"session_token": c.tok}, st, resolverFor(nil), nil, nil, nil, nil)
			if !isErr {
				t.Fatalf("expected rejection, got: %s", out)
			}
			logs := buf.String()
			if got := strings.Count(logs, `"level":"warn"`); got != 1 {
				t.Errorf("expected 1 WARN entry, got %d in:\n%s", got, logs)
			}
			if !strings.Contains(logs, `"message":"`+c.wantMsg+`"`) {
				t.Errorf("expected WARN message %q, got:\n%s", c.wantMsg, logs)
			}
			if !strings.Contains(logs, `"reason":"`+c.wantReason+`"`) {
				t.Errorf("expected reason=%s, got:\n%s", c.wantReason, logs)
			}
			if c.wantTokLen {
				marker := `"token_len":` + strconv.Itoa(len(c.tok))
				if !strings.Contains(logs, marker) {
					t.Errorf("expected %s in log, got:\n%s", marker, logs)
				}
			}
			// Ensure no real token leaks (defence-in-depth across cases).
			if strings.Contains(logs, realTok) {
				t.Errorf("issued token leaked into invalid-token rejection log:\n%s", logs)
			}
			// And the supplied (malformed) token must not be logged either.
			if c.tok != "" && strings.Contains(logs, c.tok) {
				t.Errorf("supplied token %q leaked into rejection log:\n%s", c.tok, logs)
			}
		})
	}
}

func TestDispatch_NoRegistryEmitsWarn(t *testing.T) {
	buf, restore := captureLogs(t)
	defer restore()

	st, tok := seedSessionToken("alice")
	// resolverFor(nil) returns ok=false for every name -> no_registry path.
	out, isErr := dispatchToolCall(context.Background(), "read_file",
		map[string]any{"session_token": tok}, st, resolverFor(nil), nil, nil, nil, nil)
	if !isErr {
		t.Fatalf("expected rejection, got: %s", out)
	}
	logs := buf.String()
	if got := strings.Count(logs, `"level":"warn"`); got != 1 {
		t.Errorf("expected 1 WARN entry, got %d in:\n%s", got, logs)
	}
	if !strings.Contains(logs, `"message":"MCP token rejected: no registry for agent"`) {
		t.Errorf("expected no-registry WARN, got:\n%s", logs)
	}
	if !strings.Contains(logs, `"reason":"no_registry"`) {
		t.Errorf("expected reason=no_registry, got:\n%s", logs)
	}
	if !strings.Contains(logs, `"agent":"alice"`) {
		t.Errorf("expected agent field, got:\n%s", logs)
	}
	if strings.Contains(logs, tok) {
		t.Errorf("token leaked into no-registry rejection log:\n%s", logs)
	}
}

// TestRegistry_NilToolResultIsAnError pins the contract that makes the
// `result == nil` branch in dispatchToolCall a defence-in-depth guard rather
// than a reachable path: a tool that returns nil yields an ordinary error
// result from the registry, never a nil result and never a panic.
func TestRegistry_NilToolResultIsAnError(t *testing.T) {
	nilOut := &mockTool{name: "read_file", params: map[string]any{}, result: nil}
	reg := newRegistryWith(nilOut)
	res := reg.Execute(context.Background(), "read_file", map[string]any{})
	if res == nil || !res.IsError || res.ForLLM != "tool returned no result" {
		t.Fatalf("nil tool result = %+v, want the error result %q", res, "tool returned no result")
	}
}
