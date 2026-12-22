/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package mcp

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"go.bison9.com/agency/config"
)

// A server with a self-signed certificate is refused with a certificate error
// unless tls_skip_verify is set, on both URL transports.
func TestConnectServer_TLSSkipVerify(t *testing.T) {
	srv := server.NewMCPServer("test", "0.0.1")
	srv.AddTool(mcp.NewTool("ping"), noopHandler)
	httpTS := httptest.NewTLSServer(server.NewStreamableHTTPServer(srv))
	t.Cleanup(httpTS.Close)
	sseTS := httptest.NewTLSServer(server.NewSSEServer(srv))
	t.Cleanup(sseTS.Close)

	cases := []struct {
		name string
		cfg  config.MCPServerConfig
	}{
		{"http", config.MCPServerConfig{Enabled: true, Type: "http", URL: httpTS.URL}},
		{"sse", config.MCPServerConfig{Enabled: true, Type: "sse", URL: sseTS.URL + "/sse"}},
	}
	for _, tc := range cases {
		t.Run(tc.name+"/off", func(t *testing.T) {
			mgr := NewManager()
			closeManager(t, mgr)
			err := mgr.ConnectServer(t.Context(), "alice", tc.cfg)
			if err == nil || !strings.Contains(err.Error(), "certificate") {
				t.Fatalf("ConnectServer = %v, want a certificate error", err)
			}
		})
		t.Run(tc.name+"/on", func(t *testing.T) {
			mgr := NewManager()
			closeManager(t, mgr)
			cfg := tc.cfg
			cfg.TLSSkipVerify = true
			if err := mgr.ConnectServer(t.Context(), "alice", cfg); err != nil {
				t.Fatalf("ConnectServer: %v", err)
			}
			if _, err := mgr.CallTool(t.Context(), "alice", "ping", nil); err != nil {
				t.Fatalf("CallTool(ping): %v", err)
			}
		})
	}
}

// The skip-verify client keeps mcp-go's default redirect rule: a redirect to
// the same origin is followed, one to another origin is refused.
func TestSkipVerifyHTTPClient_Redirects(t *testing.T) {
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	t.Cleanup(other.Close)
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/same":
			http.Redirect(w, r, "/ok", http.StatusTemporaryRedirect)
		case "/cross":
			http.Redirect(w, r, other.URL+"/ok", http.StatusTemporaryRedirect)
		}
	}))
	t.Cleanup(ts.Close)

	c, err := skipVerifyHTTPClient()
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Get(ts.URL + "/same")
	if err != nil {
		t.Fatalf("same-origin redirect: %v", err)
	}
	if err = resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if resp.Request.URL.Path != "/ok" {
		t.Fatalf("same-origin redirect ended at %s, want /ok", resp.Request.URL.Path)
	}

	resp, err = c.Get(ts.URL + "/cross")
	if err == nil {
		if cerr := resp.Body.Close(); cerr != nil {
			t.Fatal(cerr)
		}
	}
	if !errors.Is(err, transport.ErrCrossOriginRedirect) {
		t.Fatalf("cross-origin redirect = %v, want ErrCrossOriginRedirect", err)
	}
}
