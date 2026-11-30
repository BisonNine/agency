/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package mcpserver

import (
	"context"
	"strings"
	"testing"

	"go.bison9.com/agent/toolkit"

	"go.bison9.com/agency/tools"
)

// --- mock tool ---

type mockTool struct {
	name   string
	desc   string
	params map[string]any
	result *toolkit.Result
	calls  int
	gotArg map[string]any
}

func (m *mockTool) Name() string               { return m.name }
func (m *mockTool) Description() string        { return m.desc }
func (m *mockTool) Parameters() map[string]any { return m.params }
func (m *mockTool) Execute(_ context.Context, args map[string]any) *toolkit.Result {
	m.calls++
	m.gotArg = args
	return m.result
}

// externalNamedMock advertises a custom external name, like an upstream
// MCP-client tool (MCPTool) does.
type externalNamedMock struct {
	mockTool
	external string
}

func (m *externalNamedMock) ExternalName() string { return m.external }

func newRegistryWith(toolList ...toolkit.Tool) *tools.ToolRegistry {
	r := tools.NewToolRegistry()
	for _, t := range toolList {
		r.Register(t)
	}
	return r
}

// minimalOpts returns the option set required for any New() call to succeed:
// at least one agent registry. The registry doubles as the schema source for
// tools/list.
func minimalOpts(reg *tools.ToolRegistry) []Option {
	return []Option{
		WithAgentRegistries(map[string]*tools.ToolRegistry{"alice": reg}),
	}
}

// --- New() validation ---

func TestNew_RequiresAgentRegistries(t *testing.T) {
	_, err := New()
	if err == nil {
		t.Fatal("expected error when agent registries are missing")
	}
	if !strings.Contains(err.Error(), "agent registry") {
		t.Errorf("expected error to mention agent registries, got %q", err.Error())
	}
}

func TestNew_AppliesDefaults(t *testing.T) {
	r := newRegistryWith()
	srv, err := New(minimalOpts(r)...)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if srv.Listen() != DefaultListen {
		t.Errorf("expected default listen %q, got %q", DefaultListen, srv.Listen())
	}
	if srv.EndpointPath() != DefaultEndpointPath {
		t.Errorf("expected default endpoint %q, got %q", DefaultEndpointPath, srv.EndpointPath())
	}
}

func TestNew_OptionsOverrideDefaults(t *testing.T) {
	r := newRegistryWith()
	opts := append(minimalOpts(r),
		WithListen("127.0.0.1:9999"),
		WithEndpointPath("/custom"),
	)
	srv, err := New(opts...)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if srv.Listen() != "127.0.0.1:9999" {
		t.Errorf("expected listen override, got %q", srv.Listen())
	}
	if srv.EndpointPath() != "/custom" {
		t.Errorf("expected endpoint override, got %q", srv.EndpointPath())
	}
}

func TestWithListen_EmptyKeepsDefault(t *testing.T) {
	r := newRegistryWith()
	opts := append(minimalOpts(r), WithListen(""))
	srv, err := New(opts...)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if srv.Listen() != DefaultListen {
		t.Errorf("expected empty WithListen to be ignored, got %q", srv.Listen())
	}
}

// --- allowlist filtering ---

func TestAddTools_AllowlistFiltersTools(t *testing.T) {
	allowed := &mockTool{name: "read_file", desc: "reads", params: map[string]any{"type": "object"}, result: toolkit.SilentResult("ok")}
	denied := &mockTool{name: "exec_shell", desc: "dangerous", params: map[string]any{"type": "object"}, result: toolkit.SilentResult("ok")}
	r := newRegistryWith(allowed, denied)

	opts := append(minimalOpts(r), WithAllowlist([]string{"read_file"}))
	srv, err := New(opts...)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	listed := listTools(t, srv, InternalEndpointPath, "")
	if _, ok := listed["read_file"]; !ok {
		t.Error("expected allowed tool 'read_file' to be registered")
	}
	if _, ok := listed["exec_shell"]; ok {
		t.Error("did not expect denied tool 'exec_shell' to be registered")
	}
}

func TestAddTools_WildcardAllowlistExposesAll(t *testing.T) {
	a := &mockTool{name: "read_file", params: map[string]any{}, result: toolkit.SilentResult("ok")}
	b := &mockTool{name: "web_fetch", params: map[string]any{}, result: toolkit.SilentResult("ok")}
	c := &mockTool{name: "message", params: map[string]any{}, result: toolkit.SilentResult("ok")}
	r := newRegistryWith(a, b, c)

	opts := append(minimalOpts(r), WithAllowlist([]string{"*"}))
	srv, err := New(opts...)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	listed := listTools(t, srv, InternalEndpointPath, "")
	if _, ok := listed["read_file"]; !ok {
		t.Error("expected 'read_file' exposed by wildcard")
	}
	if _, ok := listed["web_fetch"]; !ok {
		t.Error("expected 'web_fetch' exposed by wildcard")
	}
	// No tool is hard-excluded anymore: a wildcard exposes everything, including
	// the outbound message tool.
	if _, ok := listed["message"]; !ok {
		t.Error("expected 'message' exposed by wildcard (no hard exclusion)")
	}
}

func TestAddTools_PrefixWildcardAllowlist(t *testing.T) {
	rf := &mockTool{name: "read_file", params: map[string]any{}, result: toolkit.SilentResult("ok")}
	rd := &mockTool{name: "read_dir", params: map[string]any{}, result: toolkit.SilentResult("ok")}
	wf := &mockTool{name: "write_file", params: map[string]any{}, result: toolkit.SilentResult("ok")}
	r := newRegistryWith(rf, rd, wf)

	opts := append(minimalOpts(r), WithAllowlist([]string{"read_*"}))
	srv, err := New(opts...)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	listed := listTools(t, srv, InternalEndpointPath, "")
	if _, ok := listed["read_file"]; !ok {
		t.Error("expected 'read_file' exposed by 'read_*'")
	}
	if _, ok := listed["read_dir"]; !ok {
		t.Error("expected 'read_dir' exposed by 'read_*'")
	}
	if _, ok := listed["write_file"]; ok {
		t.Error("did not expect 'write_file' exposed by 'read_*'")
	}
}

func TestAddTools_EmptyAllowlistRegistersNothing(t *testing.T) {
	r := newRegistryWith(
		&mockTool{name: "a", params: map[string]any{}, result: toolkit.SilentResult("ok")},
		&mockTool{name: "b", params: map[string]any{}, result: toolkit.SilentResult("ok")},
	)
	srv, err := New(minimalOpts(r)...)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := len(listTools(t, srv, InternalEndpointPath, "")); got != 0 {
		t.Errorf("expected no tools registered with empty allowlist, got %d", got)
	}
}

func TestAddTools_MsgSendExposedWhenAllowlisted(t *testing.T) {
	// The outbound message tool is no longer hard-excluded; it obeys the
	// allowlist like any other tool.
	msg := &mockTool{name: "msg_send", desc: "outbound", params: map[string]any{"type": "object"}, result: toolkit.SilentResult("ok")}
	r := newRegistryWith(msg)

	opts := append(minimalOpts(r), WithAllowlist([]string{"msg_send"}))
	srv, err := New(opts...)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := listTools(t, srv, InternalEndpointPath, "")["msg_send"]; !ok {
		t.Fatal("'msg_send' must be exposed when allowlisted (no hard exclusion)")
	}
}

func TestAddTools_NilParametersStillRegisters(t *testing.T) {
	t1 := &mockTool{name: "noparams", desc: "no schema", params: nil, result: toolkit.SilentResult("ok")}
	r := newRegistryWith(t1)

	opts := append(minimalOpts(r), WithAllowlist([]string{"noparams"}))
	srv, err := New(opts...)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := listTools(t, srv, InternalEndpointPath, "")["noparams"]; !ok {
		t.Error("expected tool with nil parameters to register with synthetic empty-object schema")
	}
}

// TestAddTools_ExternalNaming pins the published-name scheme: agency-native tools
// are advertised under their own registry name (no prefix), while upstream MCP
// tools (ExternalNamer) publish under "<server>_<tool>" rather than their
// internal "mcp_" name.
func TestAddTools_ExternalNaming(t *testing.T) {
	builtin := &mockTool{name: "file_read", params: map[string]any{}, result: toolkit.SilentResult("ok")}
	upstream := &externalNamedMock{
		name: "mcp_fusion_trello_search", params: map[string]any{}, result: toolkit.SilentResult("ok"),
		external: "fusion_trello_search",
	}
	r := newRegistryWith(builtin, upstream)
	srv, err := New(append(minimalOpts(r), WithAllowlist([]string{"*"}))...)
	if err != nil {
		t.Fatal(err)
	}
	listed := listTools(t, srv, InternalEndpointPath, "")

	if _, ok := listed["file_read"]; !ok {
		t.Error("built-in should publish under its bare/internal name")
	}
	if _, ok := listed["local_file_read"]; ok {
		t.Error("built-in must not carry a local_ prefix anymore")
	}
	if _, ok := listed["fusion_trello_search"]; !ok {
		t.Error("MCP tool should publish under its ExternalName")
	}
	if _, ok := listed["mcp_fusion_trello_search"]; ok {
		t.Error("MCP tool must not publish under the internal mcp_ name")
	}
}
