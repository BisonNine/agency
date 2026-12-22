/******************************************************************************
 * Copyright (c) 2026 Bison9 Software                                         *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package gatewayproto

import "testing"

func TestReplyAudioSeconds(t *testing.T) {
	tests := []struct {
		name   string
		caps   []string
		want   int
		wantOK bool
	}{
		{name: "none", caps: nil},
		{name: "other caps", caps: []string{"camera", "voice"}},
		{name: "valid", caps: []string{"camera", "reply-audio=30"}, want: 30, wantOK: true},
		{name: "one second", caps: []string{"reply-audio=1"}, want: 1, wantOK: true},
		{name: "leading zero", caps: []string{"reply-audio=030"}, want: 30, wantOK: true},
		{name: "at the limit", caps: []string{"reply-audio=120"}, want: MaxReplyAudioSeconds, wantOK: true},
		{name: "over the limit", caps: []string{"reply-audio=121"}, want: MaxReplyAudioSeconds, wantOK: true},
		{name: "beyond int", caps: []string{"reply-audio=99999999999999999999999"}, want: MaxReplyAudioSeconds, wantOK: true},
		{name: "bare", caps: []string{"reply-audio"}},
		{name: "empty number", caps: []string{"reply-audio="}},
		{name: "zero", caps: []string{"reply-audio=0"}},
		{name: "negative", caps: []string{"reply-audio=-5"}},
		{name: "plus sign", caps: []string{"reply-audio=+5"}},
		{name: "fraction", caps: []string{"reply-audio=1.5"}},
		{name: "junk", caps: []string{"reply-audio=lots"}},
		{name: "space", caps: []string{"reply-audio= 5"}},
		{name: "wrong case", caps: []string{"Reply-Audio=5"}},
		{name: "first valid wins", caps: []string{"reply-audio=10", "reply-audio=30"}, want: 10, wantOK: true},
		{name: "invalid skipped", caps: []string{"reply-audio", "reply-audio=0", "reply-audio=x", "reply-audio=20"}, want: 20, wantOK: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ReplyAudioSeconds(tt.caps)
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("ReplyAudioSeconds(%q) = %d, %v; want %d, %v", tt.caps, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}
