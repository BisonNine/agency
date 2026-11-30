/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"

	"go.bison9.com/agent/toolkit"

	"go.bison9.com/agency/mcpserver/acl"
	"go.bison9.com/agency/tools"
)

// listedToolNames sends a tools/list JSON-RPC message through the MCP
// server and returns the sorted list of tool names from the response.
func listedToolNames(t *testing.T, srv *MCPServer, params map[string]any) []string {
	t.Helper()

	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/list",
		"params":  params,
	})
	if err != nil {
		t.Fatal(err)
	}

	raw, err := postBody(srv, InternalEndpointPath, "", body)
	if err != nil {
		t.Fatal(err)
	}

	var parsed struct {
		Error  any `json:"error,omitempty"`
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("decode tools/list response: %v\nbody: %s", err, raw)
	}
	if parsed.Error != nil {
		t.Fatalf("tools/list returned error: %v\nbody: %s", parsed.Error, raw)
	}

	names := make([]string, 0, len(parsed.Result.Tools))
	for _, tl := range parsed.Result.Tools {
		names = append(names, tl.Name)
	}
	sort.Strings(names)
	return names
}

// TestToolsList_ReturnsFullCatalogueRegardlessOfToken pins the contract
// that tool enumeration on /internal is global: tools/list returns the same
// union catalogue with no token, an unknown token, or a valid token in params.
func TestToolsList_ReturnsFullCatalogueRegardlessOfToken(t *testing.T) {
	aliceRF := &mockTool{name: "read_file", params: map[string]any{}, result: toolkit.NewResult("a")}
	aliceWF := &mockTool{name: "write_file", params: map[string]any{}, result: toolkit.NewResult("a")}
	bobRF := &mockTool{name: "read_file", params: map[string]any{}, result: toolkit.NewResult("b")}
	bobLD := &mockTool{name: "list_dir", params: map[string]any{}, result: toolkit.NewResult("b")}

	srv, err := New(
		WithAgentRegistries(map[string]*tools.ToolRegistry{
			"alice": newRegistryWith(aliceRF, aliceWF),
			"bob":   newRegistryWith(bobRF, bobLD),
		}),
		WithAllowlist([]string{"*"}),
	)
	if err != nil {
		t.Fatal(err)
	}

	// Built-in (non-MCP) tools are published under their own bare names.
	expect := []string{"list_dir", "read_file", "write_file"}

	cases := []struct {
		name   string
		params map[string]any
	}{
		{"no token", map[string]any{}},
		{"unknown token", map[string]any{"session_token": "SST" + strings.Repeat("a", 64)}},
		{"some token", map[string]any{"session_token": "SST" + strings.Repeat("b", 64)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := listedToolNames(t, srv, c.params)
			if !equalStrings(got, expect) {
				t.Errorf("tools/list mismatch: want %v, got %v", expect, got)
			}
		})
	}
}

// TestToolsList_NeverEmitsToolCallLogs confirms tools/list does not run
// through the dispatch path and so emits none of the tool-call WARN/INFO
// log entries.
func TestToolsList_NeverEmitsToolCallLogs(t *testing.T) {
	buf, restore := captureLogs(t)
	defer restore()

	rf := &mockTool{name: "read_file", params: map[string]any{}, result: toolkit.NewResult("ok")}
	srv, err := New(
		WithAgentRegistries(map[string]*tools.ToolRegistry{"alice": newRegistryWith(rf)}),
		WithAllowlist([]string{"*"}),
	)
	if err != nil {
		t.Fatal(err)
	}

	_ = listedToolNames(t, srv, map[string]any{})
	_ = listedToolNames(t, srv, map[string]any{"session_token": "SSTbogus"})

	logs := buf.String()
	for _, marker := range []string{
		`"message":"MCP tool authorized"`,
		`"message":"MCP token rejected"`,
		`"message":"MCP token rejected: subagent sentinel"`,
		`"message":"MCP token rejected: no registry for agent"`,
		`"message":"MCP tool denied"`,
	} {
		if strings.Contains(logs, marker) {
			t.Errorf("unexpected dispatch log on tools/list: %s\nfull logs:\n%s", marker, logs)
		}
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// listedOnBearer sends tools/list to the /mcp endpoint with the bearer token.
func listedOnBearer(t *testing.T, srv *MCPServer, bearer string) []string {
	t.Helper()
	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	raw, err := postBody(srv, DefaultEndpointPath, bearer, body)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("decode: %v\nbody: %s", err, raw)
	}
	names := make([]string, 0, len(parsed.Result.Tools))
	for _, tl := range parsed.Result.Tools {
		names = append(names, tl.Name)
	}
	sort.Strings(names)
	return names
}

// TestToolsList_BearerListsOnlyTheAgentsTools: on /mcp the bearer token names
// the agent, so tools/list offers only the tools a call with that token
// reaches (its registry, under the ACL policy); /internal keeps the union.
func TestToolsList_BearerListsOnlyTheAgentsTools(t *testing.T) {
	aliceRF := &mockTool{name: "read_file", params: map[string]any{}, result: toolkit.NewResult("a")}
	aliceWF := &mockTool{name: "write_file", params: map[string]any{}, result: toolkit.NewResult("a")}
	bobRF := &mockTool{name: "read_file", params: map[string]any{}, result: toolkit.NewResult("b")}
	bobLD := &mockTool{name: "list_dir", params: map[string]any{}, result: toolkit.NewResult("b")}
	srv, err := New(
		WithAgentRegistries(map[string]*tools.ToolRegistry{
			"alice": newRegistryWith(aliceRF, aliceWF),
			"bob":   newRegistryWith(bobRF, bobLD),
		}),
		WithAllowlist([]string{"*"}),
		WithACLPolicy(acl.PolicyFunc(func(agent, tool string) bool {
			return agent != "bob" || tool != "read_file"
		})),
	)
	if err != nil {
		t.Fatal(err)
	}
	srv.SessionTokens().RegisterService("alice-token", "alice", t.TempDir())
	srv.SessionTokens().RegisterService("bob-token", "bob", t.TempDir())

	cases := []struct {
		bearer string
		want   []string
	}{
		{"alice-token", []string{"read_file", "write_file"}},
		{"bob-token", []string{"list_dir"}}, // read_file is denied by the policy
	}
	for _, tc := range cases {
		if got := listedOnBearer(t, srv, tc.bearer); strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("/mcp tools/list with %s = %v, want %v", tc.bearer, got, tc.want)
		}
	}
	// An unknown token lists nothing: it is refused before MCP.
	if code, _ := rpc(context.Background(), srv.httpServer.Handler, DefaultEndpointPath, "unknown", "tools/list", map[string]any{}); code != http.StatusUnauthorized {
		t.Errorf("/mcp tools/list with an unknown token: HTTP %d, want 401", code)
	}
	if got := listedToolNames(t, srv, map[string]any{}); strings.Join(got, ",") != "list_dir,read_file,write_file" {
		t.Errorf("/internal tools/list = %v, want the union", got)
	}
}
