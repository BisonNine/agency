/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package mcp

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"go.bison9.com/agency/config"
)

func TestLoadEnvFile(t *testing.T) {
	tests := []struct {
		name      string
		content   string
		expected  map[string]string
		expectErr bool
	}{
		{
			name: "basic env file",
			content: `API_KEY=secret123
DATABASE_URL=postgres://localhost/db
PORT=8080`,
			expected: map[string]string{
				"API_KEY":      "secret123",
				"DATABASE_URL": "postgres://localhost/db",
				"PORT":         "8080",
			},
			expectErr: false,
		},
		{
			name: "with comments and empty lines",
			content: `# This is a comment
API_KEY=secret123

# Another comment
DATABASE_URL=postgres://localhost/db

PORT=8080`,
			expected: map[string]string{
				"API_KEY":      "secret123",
				"DATABASE_URL": "postgres://localhost/db",
				"PORT":         "8080",
			},
			expectErr: false,
		},
		{
			name: "with quoted values",
			content: `API_KEY="secret with spaces"
NAME='single quoted'
PLAIN=no-quotes`,
			expected: map[string]string{
				"API_KEY": "secret with spaces",
				"NAME":    "single quoted",
				"PLAIN":   "no-quotes",
			},
			expectErr: false,
		},
		{
			name: "with spaces around equals",
			content: `API_KEY = secret123
DATABASE_URL= postgres://localhost/db
PORT =8080`,
			expected: map[string]string{
				"API_KEY":      "secret123",
				"DATABASE_URL": "postgres://localhost/db",
				"PORT":         "8080",
			},
			expectErr: false,
		},
		{
			name:      "invalid format - no equals",
			content:   `INVALID_LINE`,
			expectErr: true,
		},
		{
			name:      "empty file",
			content:   ``,
			expected:  map[string]string{},
			expectErr: false,
		},
		{
			name: "only comments",
			content: `# Comment 1
# Comment 2`,
			expected:  map[string]string{},
			expectErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			envFile := filepath.Join(tmpDir, ".env")

			if err := os.WriteFile(envFile, []byte(tt.content), 0o644); err != nil {
				t.Fatalf("Failed to create test file: %v", err)
			}

			result, err := loadEnvFile(envFile)

			if tt.expectErr {
				if err == nil {
					t.Errorf("Expected error but got none")
				}
				return
			}

			if err != nil {
				t.Errorf("Unexpected error: %v", err)
				return
			}

			if len(result) != len(tt.expected) {
				t.Errorf("Expected %d variables, got %d", len(tt.expected), len(result))
			}

			for key, expectedValue := range tt.expected {
				if actualValue, ok := result[key]; !ok {
					t.Errorf("Expected key %s not found", key)
				} else if actualValue != expectedValue {
					t.Errorf("For key %s: expected %q, got %q", key, expectedValue, actualValue)
				}
			}
		})
	}
}

func TestLoadEnvFileNotFound(t *testing.T) {
	_, err := loadEnvFile("/nonexistent/file.env")
	if err == nil {
		t.Error("Expected error for nonexistent file")
	}
}

func TestEnvFilePriority(t *testing.T) {
	// Create a temporary .env file
	tmpDir := t.TempDir()
	envFile := filepath.Join(tmpDir, ".env")

	envContent := `API_KEY=from_file
DATABASE_URL=from_file
SHARED_VAR=from_file`

	if err := os.WriteFile(envFile, []byte(envContent), 0o644); err != nil {
		t.Fatalf("Failed to create .env file: %v", err)
	}

	// Load envFile
	envVars, err := loadEnvFile(envFile)
	if err != nil {
		t.Fatalf("Failed to load env file: %v", err)
	}

	// Verify envFile variables
	if envVars["API_KEY"] != "from_file" {
		t.Errorf("Expected API_KEY=from_file, got %s", envVars["API_KEY"])
	}

	// Simulate config.Env overriding envFile
	configEnv := map[string]string{
		"SHARED_VAR": "from_config",
		"NEW_VAR":    "from_config",
	}

	// Merge: envFile first, then config overrides
	merged := make(map[string]string)
	maps.Copy(merged, envVars)
	maps.Copy(merged, configEnv)

	// Verify priority: config.Env should override envFile
	if merged["SHARED_VAR"] != "from_config" {
		t.Errorf(
			"Expected SHARED_VAR=from_config (config should override file), got %s",
			merged["SHARED_VAR"],
		)
	}
	if merged["API_KEY"] != "from_file" {
		t.Errorf("Expected API_KEY=from_file, got %s", merged["API_KEY"])
	}
	if merged["NEW_VAR"] != "from_config" {
		t.Errorf("Expected NEW_VAR=from_config, got %s", merged["NEW_VAR"])
	}
}

func TestLoadFromMCPConfig_EmptyDataDirWithRelativeEnvFile(t *testing.T) {
	mgr := NewManager()

	mcpCfg := config.MCPConfig{
		Servers: map[string]config.MCPServerConfig{
			"test-server": {
				Enabled: true,
				Command: "echo",
				Args:    []string{"ok"},
				EnvFile: ".env",
			},
		},
	}

	err := mgr.LoadFromMCPConfig(context.Background(), mcpCfg, "")
	if err == nil {
		t.Fatal("expected error for relative env_file with an empty data directory, got nil")
	}

	if !strings.Contains(err.Error(), "data directory is empty") {
		t.Fatalf("expected data directory validation error, got: %v", err)
	}
}

// A relative env_file resolves against the data directory; an absolute one is
// kept as written.
func TestResolveServerEnvFile(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"fusion.env", "/agency-home/fusion.env"},
		{"secrets/x.env", "/agency-home/secrets/x.env"},
		{"/etc/x.env", "/etc/x.env"},
		{"", ""},
	} {
		got, err := resolveServerEnvFile("s", config.MCPServerConfig{EnvFile: tc.in}, "/agency-home")
		if err != nil {
			t.Fatalf("resolveServerEnvFile(%q): %v", tc.in, err)
		}
		if got.EnvFile != tc.want {
			t.Errorf("resolveServerEnvFile(%q) = %q, want %q", tc.in, got.EnvFile, tc.want)
		}
	}
}

func TestNewManager_InitialState(t *testing.T) {
	mgr := NewManager()
	if mgr == nil {
		t.Fatal("expected manager instance, got nil")
	}
	if len(mgr.GetServers()) != 0 {
		t.Fatalf("expected no servers on new manager, got %d", len(mgr.GetServers()))
	}
}

func TestLoadFromMCPConfig_DisabledOrEmptyServers(t *testing.T) {
	mgr := NewManager()

	err := mgr.LoadFromMCPConfig(
		context.Background(),
		config.MCPConfig{},
		"/tmp",
	)
	if err != nil {
		t.Fatalf("expected nil error when no servers configured, got: %v", err)
	}

	err = mgr.LoadFromMCPConfig(
		context.Background(),
		config.MCPConfig{Servers: map[string]config.MCPServerConfig{
			"disabled": {Enabled: false, Command: "echo"},
		}},
		"/tmp",
	)
	if err != nil {
		t.Fatalf("expected nil error when only disabled servers configured, got: %v", err)
	}
}

func TestGetServers_ReturnsCopy(t *testing.T) {
	mgr := NewManager()
	mgr.servers["s1"] = &ServerConnection{Name: "s1"}

	servers := mgr.GetServers()
	delete(servers, "s1")

	if _, ok := mgr.GetServer("s1"); !ok {
		t.Fatal("expected internal manager state to remain unchanged")
	}
}

func TestGetAllTools_FiltersEmptyTools(t *testing.T) {
	mgr := NewManager()
	mgr.servers["empty"] = &ServerConnection{Name: "empty", Tools: nil}
	mgr.servers["with-tools"] = &ServerConnection{Name: "with-tools", Tools: []mcp.Tool{{}}}

	all := mgr.GetAllTools()
	if _, ok := all["empty"]; ok {
		t.Fatal("expected server without tools to be excluded")
	}
	if _, ok := all["with-tools"]; !ok {
		t.Fatal("expected server with tools to be included")
	}
}

func TestCallTool_ErrorsForClosedOrMissingServer(t *testing.T) {
	t.Run("manager closed", func(t *testing.T) {
		mgr := NewManager()
		mgr.closed.Store(true)

		_, err := mgr.CallTool(context.Background(), "s1", "tool", nil)
		if err == nil || !strings.Contains(err.Error(), "manager is closed") {
			t.Fatalf("expected manager closed error, got: %v", err)
		}
	})

	t.Run("server missing", func(t *testing.T) {
		mgr := NewManager()

		_, err := mgr.CallTool(context.Background(), "missing", "tool", nil)
		if err == nil || !strings.Contains(err.Error(), "not found") {
			t.Fatalf("expected server not found error, got: %v", err)
		}
	})
}

func TestClose_IdempotentOnEmptyManager(t *testing.T) {
	mgr := NewManager()

	if err := mgr.Close(context.Background()); err != nil {
		t.Fatalf("first close should succeed, got: %v", err)
	}
	if err := mgr.Close(context.Background()); err != nil {
		t.Fatalf("second close should be idempotent, got: %v", err)
	}
}

// newTestMCPServer serves a minimal streamable-HTTP MCP server (one no-op tool)
// so Sync can exercise a real connect without spawning a subprocess.
func newTestMCPServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := server.NewMCPServer("test", "0.0.1")
	srv.AddTool(
		mcp.NewTool("ping", mcp.WithDescription("no-op")),
		func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{}, nil
		},
	)
	ts := httptest.NewServer(server.NewStreamableHTTPServer(srv))
	t.Cleanup(ts.Close)
	return ts
}

func TestIsConnectionError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"transport closed sentinel", transport.ErrTransportClosed, true},
		{"wrapped transport closed", errors.Join(errors.New("call failed"), transport.ErrTransportClosed), true},
		{"io.EOF", io.EOF, true},
		{"sse connection closed", errors.New("connection has been closed"), true},
		{"connection refused", errors.New("dial tcp 127.0.0.1:1: connect: connection refused"), true},
		{"connection reset", errors.New("read: connection reset by peer"), true},
		{"broken pipe", errors.New("write: broken pipe"), true},
		{"normal tool error", errors.New("tool returned invalid arguments"), false},
		{"not found", errors.New("method not found"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isConnectionError(tc.err); got != tc.want {
				t.Fatalf("isConnectionError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestReconnectCooldownGating(t *testing.T) {
	mgr := NewManager()
	mgr.reconnectCooldown = time.Minute

	if _, ok := mgr.reconnectCooldownUntil("svc"); ok {
		t.Fatal("no cooldown expected initially")
	}

	mgr.recordFailure("svc", errors.New("connection refused"))
	if _, ok := mgr.reconnectCooldownUntil("svc"); !ok {
		t.Fatal("cooldown expected after a failed reconnect")
	}

	// An expired window must not gate.
	mgr.cooldownMu.Lock()
	mgr.cooldownUntil["svc"] = time.Now().Add(-time.Second)
	mgr.cooldownMu.Unlock()
	if _, ok := mgr.reconnectCooldownUntil("svc"); ok {
		t.Fatal("expired cooldown must not gate")
	}

	mgr.recordFailure("svc", errors.New("connection refused"))
	mgr.clearReconnectCooldown("svc")
	if _, ok := mgr.reconnectCooldownUntil("svc"); ok {
		t.Fatal("cooldown must clear after a successful reconnect")
	}
}

func TestApplyTuning(t *testing.T) {
	mgr := NewManager()
	if mgr.reconnectCooldown != defaultReconnectCooldown || mgr.callTimeout != defaultCallTimeout {
		t.Fatalf("unexpected defaults: cooldown=%v callTimeout=%v", mgr.reconnectCooldown, mgr.callTimeout)
	}
	if mgr.probeInterval != 0 {
		t.Fatalf("probing must default off, got %v", mgr.probeInterval)
	}

	mgr.applyTuning(config.MCPConfig{
		ReconnectCooldownSeconds: 5,
		CallTimeoutSeconds:       12,
		LivenessProbeSeconds:     7,
	})
	if mgr.reconnectCooldown != 5*time.Second {
		t.Fatalf("cooldown = %v, want 5s", mgr.reconnectCooldown)
	}
	if mgr.callTimeout != 12*time.Second {
		t.Fatalf("callTimeout = %v, want 12s", mgr.callTimeout)
	}
	if mgr.probeInterval != 7*time.Second {
		t.Fatalf("probeInterval = %v, want 7s", mgr.probeInterval)
	}

	// Zero values keep the durations but still let probing be disabled.
	mgr.applyTuning(config.MCPConfig{})
	if mgr.reconnectCooldown != 5*time.Second || mgr.callTimeout != 12*time.Second {
		t.Fatal("zero config must not clobber existing durations")
	}
	if mgr.probeInterval != 0 {
		t.Fatalf("probeInterval must be disabled by zero, got %v", mgr.probeInterval)
	}
}

// TestCallTool_ReconnectsOnConnectionError drives the transparent retry: the live
// client points at a server that is then shut down (a dropped session), while the
// server's config points at a healthy server. The failed call must reconnect using
// that config and succeed on the retry.
func TestCallTool_ReconnectsOnConnectionError(t *testing.T) {
	good := newTestMCPServer(t)
	bad := httptest.NewServer(server.NewStreamableHTTPServer(func() *server.MCPServer {
		s := server.NewMCPServer("bad", "0.0.1")
		s.AddTool(mcp.NewTool("ping", mcp.WithDescription("no-op")),
			func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return &mcp.CallToolResult{}, nil
			})
		return s
	}()))

	ctx := context.Background()
	mgr := NewManager()
	defer func() {
		if err := mgr.Close(context.Background()); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	if err := mgr.ConnectServer(ctx, "svc", config.MCPServerConfig{
		Enabled: true, Type: "http", URL: bad.URL,
	}); err != nil {
		t.Fatalf("initial connect: %v", err)
	}

	// Repoint config at the healthy server, then kill the one the live client uses.
	conn, ok := mgr.GetServer("svc")
	if !ok {
		t.Fatal("svc should be connected")
	}
	conn.cfg.URL = good.URL
	killServer(t, bad)

	result, err := mgr.CallTool(ctx, "svc", "ping", nil)
	if err != nil {
		t.Fatalf("CallTool should recover via reconnect, got: %v", err)
	}
	if result == nil {
		t.Fatal("expected a result after reconnect")
	}

	// The connection must have been replaced by the reconnect.
	conn2, ok := mgr.GetServer("svc")
	if !ok || conn2 == conn {
		t.Fatalf("expected a fresh connection after reconnect: ok=%v same=%v", ok, conn2 == conn)
	}
}

// TestReconnect_RespectsCooldown confirms a failed reconnect gates the next one.
func TestReconnect_RespectsCooldown(t *testing.T) {
	ctx := context.Background()
	mgr := NewManager()
	defer func() {
		if err := mgr.Close(context.Background()); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	badCfg := config.MCPServerConfig{Enabled: true, Type: "http", URL: "http://127.0.0.1:1/mcp"}

	// First attempt actually tries to connect (and fails) → sets cooldown.
	if err := mgr.reconnect(ctx, "svc", badCfg); err == nil {
		t.Fatal("expected reconnect to a dead address to fail")
	}
	if _, ok := mgr.reconnectCooldownUntil("svc"); !ok {
		t.Fatal("failed reconnect must set a cooldown")
	}
	// Second attempt must be short-circuited by the cooldown.
	err := mgr.reconnect(ctx, "svc", badCfg)
	if err == nil || !strings.Contains(err.Error(), "cooldown") {
		t.Fatalf("expected cooldown short-circuit, got: %v", err)
	}
}

// TestProbeOnce_ReconnectsUnresponsiveServer verifies the liveness probe swaps a
// dead session for a fresh one.
//
// This test is also the guard on HOW the probe asks. It failed when mcp-go went
// to v1.0.0, because Client.Ping there returns nil without contacting the server
// on any modern protocol (>= 2026-07-28):
//
//	func (c *Client) Ping(ctx context.Context) error {
//		if c.isModern() { return nil }
//		...
//	}
//
// A Ping-based probe therefore reports every server healthy forever, and a dead
// session is never reconnected — invisible in production until a real tool call
// fails. If probeOnce is ever switched back to Ping, this test fails again. Do
// not "fix" it by relaxing the assertion.
func TestProbeOnce_ReconnectsUnresponsiveServer(t *testing.T) {
	good := newTestMCPServer(t)
	bad := httptest.NewServer(server.NewStreamableHTTPServer(server.NewMCPServer("bad", "0.0.1")))

	ctx := context.Background()
	mgr := NewManager()
	mgr.probeInterval = time.Second
	defer func() {
		if err := mgr.Close(context.Background()); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	if err := mgr.ConnectServer(ctx, "svc", config.MCPServerConfig{
		Enabled: true, Type: "http", URL: bad.URL,
	}); err != nil {
		t.Fatalf("initial connect: %v", err)
	}
	conn, _ := mgr.GetServer("svc")
	conn.cfg.URL = good.URL
	killServer(t, bad)

	mgr.probeOnce("svc")

	conn2, ok := mgr.GetServer("svc")
	if !ok || conn2 == conn {
		t.Fatalf("probe should reconnect a dead server: ok=%v same=%v", ok, conn2 == conn)
	}
	// Ping is a no-op on modern connections (the RPC was removed from the
	// protocol), so prove liveness with a real round trip.
	if _, err := conn2.Client.ListTools(ctx, mcp.ListToolsRequest{}); err != nil {
		t.Fatalf("reconnected server should answer a request: %v", err)
	}
}

func TestStatus_ReportsConnectedAndCooldown(t *testing.T) {
	good := newTestMCPServer(t)
	ctx := context.Background()
	mgr := NewManager()
	defer func() {
		if err := mgr.Close(context.Background()); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	if err := mgr.ConnectServer(ctx, "live", config.MCPServerConfig{
		Enabled: true, Type: "http", URL: good.URL,
	}); err != nil {
		t.Fatalf("connect: %v", err)
	}
	// A server stuck in cooldown after a failed reconnect.
	mgr.reconnectCooldown = time.Minute
	if err := mgr.reconnect(ctx, "dead", config.MCPServerConfig{
		Enabled: true, Type: "http", URL: "http://127.0.0.1:1/mcp",
	}); err == nil {
		t.Fatal("expected reconnect to a dead address to fail")
	}

	byName := make(map[string]ServerStatus)
	for _, s := range mgr.Status() {
		byName[s.Name] = s
	}

	live, ok := byName["live"]
	if !ok || live.State != StateConnected {
		t.Fatalf("live server should be connected, got %+v", live)
	}
	if live.Transport != "http" || live.ToolCount != 1 {
		t.Fatalf("live status detail wrong: %+v", live)
	}
	dead, ok := byName["dead"]
	if !ok || dead.State != StateCooldown {
		t.Fatalf("dead server should be in cooldown, got %+v", dead)
	}
	if dead.CooldownUntil.IsZero() {
		t.Fatal("cooldown status must carry an expiry time")
	}
}

// TestSync_ReusesUnchangedReconnectsChanged is the core guarantee behind keeping
// a long-lived stdio browser alive across reloads: an unchanged server keeps its
// exact connection, a changed one is reconnected, and a dropped one disconnects.
func TestSync_ReusesUnchangedReconnectsChanged(t *testing.T) {
	ts := newTestMCPServer(t)
	ctx := context.Background()
	mgr := NewManager()
	defer func() {
		if err := mgr.Close(context.Background()); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	base := config.MCPConfig{Servers: map[string]config.MCPServerConfig{
		"svc": {Enabled: true, Type: "http", URL: ts.URL},
	}}

	if err := mgr.Sync(ctx, base, ""); err != nil {
		t.Fatalf("initial Sync: %v", err)
	}
	conn1, ok := mgr.GetServer("svc")
	if !ok {
		t.Fatal("svc should be connected after initial Sync")
	}

	// Identical config: the live connection must be retained, not replaced.
	if err := mgr.Sync(ctx, base, ""); err != nil {
		t.Fatalf("no-op Sync: %v", err)
	}
	conn2, ok := mgr.GetServer("svc")
	if !ok || conn2 != conn1 {
		t.Fatalf("unchanged server should keep its connection: ok=%v same=%v", ok, conn2 == conn1)
	}

	// Changed config (new header): the server must be reconnected.
	changed := config.MCPConfig{Servers: map[string]config.MCPServerConfig{
		"svc": {Enabled: true, Type: "http", URL: ts.URL, Headers: map[string]string{"X-Env": "b"}},
	}}
	if err := mgr.Sync(ctx, changed, ""); err != nil {
		t.Fatalf("changed Sync: %v", err)
	}
	conn3, ok := mgr.GetServer("svc")
	if !ok || conn3 == conn1 {
		t.Fatalf("changed server should be reconnected: ok=%v same=%v", ok, conn3 == conn1)
	}

	// Disabled: the server must be disconnected.
	disabled := config.MCPConfig{Servers: map[string]config.MCPServerConfig{
		"svc": {Enabled: false, Type: "http", URL: ts.URL},
	}}
	if err := mgr.Sync(ctx, disabled, ""); err != nil {
		t.Fatalf("disable Sync: %v", err)
	}
	if _, ok := mgr.GetServer("svc"); ok {
		t.Fatal("disabled server should be disconnected")
	}
}

// TestRetryDisconnected_ConnectsDesiredServer verifies that a desired server which
// is not yet connected (the "initial connect failed, upstream now reachable" case)
// gets connected by RetryDisconnected, which returns its name so the caller can
// register its tools.
func TestRetryDisconnected_ConnectsDesiredServer(t *testing.T) {
	ts := newTestMCPServer(t)
	ctx := context.Background()
	mgr := NewManager()
	defer func() {
		if err := mgr.Close(context.Background()); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	mgr.setDesired(map[string]config.MCPServerConfig{
		"svc": {Enabled: true, Type: "http", URL: ts.URL},
	})
	if _, ok := mgr.GetServer("svc"); ok {
		t.Fatal("svc should not be connected before RetryDisconnected")
	}

	got := mgr.RetryDisconnected(ctx)
	if len(got) != 1 || got[0] != "svc" {
		t.Fatalf("RetryDisconnected = %v, want [svc]", got)
	}
	if _, ok := mgr.GetServer("svc"); !ok {
		t.Fatal("svc should be connected after RetryDisconnected")
	}
}

// TestRetryDisconnected_SkipsConnectedAndCoolsDownFailures verifies that
// RetryDisconnected connects reachable desired servers, cools down failed ones, and
// on a subsequent pass skips both the already-connected and the cooling-down server.
func TestRetryDisconnected_SkipsConnectedAndCoolsDownFailures(t *testing.T) {
	ctx := context.Background()
	mgr := NewManager()
	mgr.reconnectCooldown = time.Minute
	defer func() {
		if err := mgr.Close(context.Background()); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	up := newTestMCPServer(t)
	// A server whose port is closed → connection refused on connect.
	down := httptest.NewServer(server.NewStreamableHTTPServer(server.NewMCPServer("down", "0.0.1")))
	downURL := down.URL
	down.Close()

	mgr.setDesired(map[string]config.MCPServerConfig{
		"up":   {Enabled: true, Type: "http", URL: up.URL},
		"down": {Enabled: true, Type: "http", URL: downURL},
	})

	first := mgr.RetryDisconnected(ctx)
	if !containsStr(first, "up") {
		t.Fatalf("expected 'up' to connect, got %v", first)
	}
	if containsStr(first, "down") {
		t.Fatalf("'down' must not report connected, got %v", first)
	}
	if _, cooling := mgr.reconnectCooldownUntil("down"); !cooling {
		t.Fatal("'down' should be in cooldown after a failed connect")
	}

	// Second pass: 'up' is connected (skipped), 'down' is cooling down (skipped).
	if second := mgr.RetryDisconnected(ctx); len(second) != 0 {
		t.Fatalf("second pass should connect nothing, got %v", second)
	}
}

func containsStr(s []string, v string) bool {
	return slices.Contains(s, v)
}

// TestBuildStdioEnv_AllowlistedBaseWithOverlay verifies that a stdio server's
// environment starts from the allowlisted parent environment (no AGENCY_* or
// ALERTER_*), with env_file values overlaid and config env winning over both.
func TestBuildStdioEnv_AllowlistedBaseWithOverlay(t *testing.T) {
	t.Setenv("AGENCY_GATEWAY_TOKEN", "secret")
	t.Setenv("ALERTER_SMTP_PASSWORD", "secret")
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("HOME", "/home/alice")
	t.Setenv("NVM_DIR", "/home/alice/.nvm")
	t.Setenv("SHARED_VAR", "from_parent")

	envFile := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(envFile, []byte("API_KEY=from_file\nSHARED_VAR=from_file\nHOME=/from/file\n"), 0o644); err != nil {
		t.Fatalf("write env file: %v", err)
	}

	env, err := buildStdioEnv(config.MCPServerConfig{
		Command: "npx",
		EnvFile: envFile,
		Env:     map[string]string{"SHARED_VAR": "from_config", "NEW_VAR": "from_config"},
	})
	if err != nil {
		t.Fatalf("buildStdioEnv: %v", err)
	}

	got := make(map[string]string, len(env))
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if _, dup := got[k]; dup {
			t.Errorf("duplicate key %s in %v", k, env)
		}
		got[k] = v
	}
	for _, k := range []string{"AGENCY_GATEWAY_TOKEN", "ALERTER_SMTP_PASSWORD"} {
		if _, ok := got[k]; ok {
			t.Errorf("stdio env leaked %s", k)
		}
	}
	want := map[string]string{
		"PATH":       "/usr/bin:/bin",
		"NVM_DIR":    "/home/alice/.nvm",
		"HOME":       "/from/file",  // env_file overrides the parent
		"API_KEY":    "from_file",   // env_file adds
		"SHARED_VAR": "from_config", // config overrides env_file and the parent
		"NEW_VAR":    "from_config",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

// killServer stops srv the way a server that died would: no new connections,
// and the live ones (the client's notification stream, which would keep
// Close waiting) dropped. The listener closes first so the client cannot
// reopen its stream in between.
func killServer(t *testing.T, srv *httptest.Server) {
	t.Helper()
	if err := srv.Listener.Close(); err != nil {
		t.Logf("close listener: %v", err)
	}
	srv.CloseClientConnections()
	srv.Close()
}
