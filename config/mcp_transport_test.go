/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package config

import "testing"

func TestMCPServerConfigTransport(t *testing.T) {
	tests := []struct {
		cfg  MCPServerConfig
		want string
	}{
		{MCPServerConfig{Type: "sse", URL: "http://x"}, "sse"},
		{MCPServerConfig{URL: "http://x", Command: "c"}, "http"},
		{MCPServerConfig{Command: "c"}, "stdio"},
		{MCPServerConfig{}, ""},
	}
	for _, tt := range tests {
		if got := tt.cfg.Transport(); got != tt.want {
			t.Errorf("Transport(%+v) = %q, want %q", tt.cfg, got, tt.want)
		}
	}
}
