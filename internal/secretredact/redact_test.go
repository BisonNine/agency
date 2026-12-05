/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package secretredact

import (
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	in := "err: sk-secret1234567890 Bearer tok_abcdef1234567890123456 api_key=abc12345678 agm_1234567890abcdef req_keep12345678901234567890123456789012"
	got := Redact(in)
	for _, secret := range []string{"sk-secret1234567890", "tok_abcdef1234567890123456", "abc12345678", "agm_1234567890abcdef"} {
		if strings.Contains(got, secret) {
			t.Errorf("Redact leaked %q in %q", secret, got)
		}
	}
	if !strings.Contains(got, "req_keep12345678901234567890123456789012") {
		t.Errorf("Redact stripped request id: %q", got)
	}
	if Redact("") != "" {
		t.Errorf("Redact(\"\") = %q", Redact(""))
	}
}

func TestRedact_PatternsAndNonMatches(t *testing.T) {
	for _, tc := range []struct {
		name     string
		in       string
		mustHide []string
		mustKeep []string
	}{
		{
			name:     "vendor and token prefixes",
			in:       "sk-ant-api03-abcdefghijklmnop xai-1234567890abcdef gsk_1234567890abcdef AIzaSyAbCdEfGhIjKlMnOpQrStUvWxYz1234 AKIAIOSFODNN7EXAMPLE ags_1234567890abcdef",
			mustHide: []string{"sk-ant-api03-abcdefghijklmnop", "xai-1234567890abcdef", "gsk_1234567890abcdef", "AIzaSyAbCdEfGhIjKlMnOpQrStUvWxYz1234", "AKIAIOSFODNN7EXAMPLE", "ags_1234567890abcdef"},
		},
		{
			name:     "auth headers vs ordinary prose",
			in:       "Authorization: Basic dXNlcjpwYXNzd29yZA== and basic validation failed",
			mustHide: []string{"dXNlcjpwYXNzd29yZA=="},
			mustKeep: []string{"basic validation failed"},
		},
		{
			name:     "named credentials vs false-positive suffixes",
			in:       `{"access_token":"tok_secret_value_123","client_secret":"sec_value_456"} password=supersecret123 x-api-key: hdrsecret123 password=incorrect monkey=abc12345678 primary key=abc12345678`,
			mustHide: []string{"tok_secret_value_123", "sec_value_456", "supersecret123", "hdrsecret123"},
			mustKeep: []string{"password=incorrect", "monkey=abc12345678", "primary key=abc12345678"},
		},
		{
			name:     "high-entropy base64 redacted while ids and paths preserved",
			in:       "blob=YWJjZGVmZ2hpamtsbW5vcHFyc3R1dnd4eXoxMjM0NTY3ODkw uuid=550e8400-e29b-41d4-a716-446655440000 path=/var/lib/agency/agents/alice/files/report.txt model=claude-sonnet-4-5-20250929",
			mustHide: []string{"YWJjZGVmZ2hpamtsbW5vcHFyc3R1dnd4eXoxMjM0NTY3ODkw"},
			mustKeep: []string{
				"550e8400-e29b-41d4-a716-446655440000",
				"/var/lib/agency/agents/alice/files/report.txt",
				"claude-sonnet-4-5-20250929",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Redact(tc.in)
			for _, secret := range tc.mustHide {
				if strings.Contains(got, secret) {
					t.Errorf("Redact leaked %q in %q", secret, got)
				}
			}
			for _, safe := range tc.mustKeep {
				if !strings.Contains(got, safe) {
					t.Errorf("Redact stripped non-secret %q in %q", safe, got)
				}
			}
		})
	}
}
