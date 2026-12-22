/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package config

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestMCPServerTLSSkipVerifyRoundTrip: tls_skip_verify is written only when
// on, and reads back as it was written; an absent key is off.
func TestMCPServerTLSSkipVerifyRoundTrip(t *testing.T) {
	for _, on := range []bool{false, true} {
		in := MCPServerConfig{Enabled: true, Type: "http", URL: "https://alice.example/mcp", TLSSkipVerify: on}
		data, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(data), `"tls_skip_verify"`); got != on {
			t.Errorf("on=%v: key written = %v in %s", on, got, data)
		}
		var out MCPServerConfig
		if err = json.Unmarshal(data, &out); err != nil {
			t.Fatal(err)
		}
		if out.TLSSkipVerify != on {
			t.Errorf("on=%v: read back %v", on, out.TLSSkipVerify)
		}
	}
}
