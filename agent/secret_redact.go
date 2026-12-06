/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agent

import "go.bison9.com/agency/internal/secretredact"

// secretRedaction replaces secret-looking text in provider error messages.
const secretRedaction = secretredact.Placeholder

// redactSecrets replaces API keys, authorization credentials, the values of
// credential-named fields and long key-like runs in s with secretRedaction.
// It is applied to provider error text before it reaches a chat or the log.
// Model ids, UUIDs and prefixed request ids (req_…) are left alone.
func redactSecrets(s string) string {
	return secretredact.Redact(s)
}

// redactedError returns err's text with secrets redacted, for a log field, or
// nil for a nil error.
func redactedError(err error) any {
	if err == nil {
		return nil
	}
	return redactSecrets(err.Error())
}
