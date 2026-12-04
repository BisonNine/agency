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
