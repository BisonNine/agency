/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package telegram

import "testing"

func TestIsTransientPollError(t *testing.T) {
	cases := []struct {
		name string
		msg  string
		want bool
	}{
		// Real telego long-poll churn from the field (502/504).
		{"exec error 502", "Execution error getUpdates: request call: internal server error: 502", true},
		{"getting updates 502", "Getting updates: telego: getUpdates: internal execution: request call: internal server error: 502", true},
		{"exec error 504", "Execution error getUpdates: request call: internal server error: 504", true},
		{"503", "Getting updates: telego: getUpdates: request call: internal server error: 503", true},
		// Transport-level blips during getUpdates.
		{"conn reset", "Execution error getUpdates: request call: read: connection reset by peer", true},
		{"i/o timeout", "Execution error getUpdates: request call: dial tcp: i/o timeout", true},
		{"tls timeout", "Execution error getUpdates: request call: net/http: TLS handshake timeout", true},

		// Genuine faults must stay at ERROR.
		{"unauthorized 401", "Execution error getUpdates: request call: internal server error: 401", false},
		{"conflict 409", "Execution error getUpdates: request call: internal server error: 409", false},
		{"bad request 400", "Execution error getUpdates: request call: internal server error: 400", false},
		// 5xx outside the getUpdates path is not downgraded here.
		{"sendMessage 502", "Execution error sendMessage: request call: internal server error: 502", false},
		{"unrelated", "some other telego message", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := isTransientPollError(c.msg); got != c.want {
				t.Fatalf("isTransientPollError(%q) = %v, want %v", c.msg, got, c.want)
			}
		})
	}
}

func TestIsCancelledPoll(t *testing.T) {
	cases := []struct {
		name string
		msg  string
		want bool
	}{
		{"stop mid poll", `Execution error getUpdates: request call: http do request: Post "http://x/bot1:a/getUpdates": context canceled`, true},
		{"other method", `Execution error sendMessage: request call: http do request: Post "http://x/bot1:a/sendMessage": context canceled`, false},
		{"poll failure", "Execution error getUpdates: request call: internal server error: 502", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := isCancelledPoll(c.msg); got != c.want {
				t.Fatalf("isCancelledPoll(%q) = %v, want %v", c.msg, got, c.want)
			}
		})
	}
}
