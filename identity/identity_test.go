/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package identity

import (
	"testing"

	"go.bison9.com/agency/bus"
)

func TestBuildCanonicalID(t *testing.T) {
	tests := []struct {
		platform   string
		platformID string
		want       string
	}{
		{"telegram", "123456", "telegram:123456"},
		{"Discord", "98765432", "discord:98765432"},
		{"SLACK", "U123ABC", "slack:U123ABC"},
		{"", "123", ""},
		{"telegram", "", ""},
		{"  telegram  ", "  123  ", "telegram:123"},
	}

	for _, tt := range tests {
		got := BuildCanonicalID(tt.platform, tt.platformID)
		if got != tt.want {
			t.Errorf("BuildCanonicalID(%q, %q) = %q, want %q",
				tt.platform, tt.platformID, got, tt.want)
		}
	}
}

func TestParseCanonicalID(t *testing.T) {
	tests := []struct {
		input        string
		wantPlatform string
		wantID       string
		wantOk       bool
	}{
		{"telegram:123456", "telegram", "123456", true},
		{"discord:98765432", "discord", "98765432", true},
		{"slack:U123ABC", "slack", "U123ABC", true},
		{"nocolon", "", "", false},
		{"", "", "", false},
		{":missing", "", "", false},
		{"missing:", "", "", false},
	}

	for _, tt := range tests {
		platform, id, ok := ParseCanonicalID(tt.input)
		if ok != tt.wantOk || platform != tt.wantPlatform || id != tt.wantID {
			t.Errorf("ParseCanonicalID(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tt.input, platform, id, ok,
				tt.wantPlatform, tt.wantID, tt.wantOk)
		}
	}
}

func TestMatchAllowed(t *testing.T) {
	telegramSender := bus.SenderInfo{
		Platform:    "telegram",
		PlatformID:  "123456",
		CanonicalID: "telegram:123456",
		Username:    "alice",
		DisplayName: "Alice Smith",
	}

	discordSender := bus.SenderInfo{
		Platform:    "discord",
		PlatformID:  "98765432",
		CanonicalID: "discord:98765432",
		Username:    "bob",
		DisplayName: "bob#1234",
	}

	noCanonicalSender := bus.SenderInfo{
		Platform:   "telegram",
		PlatformID: "999",
		Username:   "carol",
	}

	tests := []struct {
		name    string
		sender  bus.SenderInfo
		allowed string
		want    bool
	}{
		// Pure numeric ID matching
		{
			name:    "numeric ID matches PlatformID",
			sender:  telegramSender,
			allowed: "123456",
			want:    true,
		},
		{
			name:    "numeric ID does not match",
			sender:  telegramSender,
			allowed: "654321",
			want:    false,
		},
		// A username never matches: the sender chooses it.
		{
			name:    "@username does not match Username",
			sender:  telegramSender,
			allowed: "@alice",
			want:    false,
		},
		{
			name: "@name does not match an id of that name",
			sender: bus.SenderInfo{
				Platform:   "telegram",
				PlatformID: "alice",
			},
			allowed: "@alice",
			want:    false,
		},
		{
			name: "plain entry does not match username",
			sender: bus.SenderInfo{
				Platform:   "discord",
				PlatformID: "999999",
				Username:   "123456",
			},
			allowed: "123456",
			want:    false,
		},
		{
			name:    "@username does not match",
			sender:  telegramSender,
			allowed: "@bob",
			want:    false,
		},
		// Compound format "id|username"
		{
			name:    "compound matches by ID",
			sender:  telegramSender,
			allowed: "123456|alice",
			want:    true,
		},
		{
			name:    "compound does not match by username",
			sender:  telegramSender,
			allowed: "999|alice",
			want:    false,
		},
		{
			name: "compound matches by ID when username differs",
			sender: bus.SenderInfo{
				Platform:   "discord",
				PlatformID: "123456",
				Username:   "not123456",
			},
			allowed: "123456|alice",
			want:    true,
		},
		{
			name:    "compound does not match",
			sender:  telegramSender,
			allowed: "654321|bob",
			want:    false,
		},
		// Canonical format "platform:id"
		{
			name:    "canonical matches exactly",
			sender:  telegramSender,
			allowed: "telegram:123456",
			want:    true,
		},
		{
			name:    "canonical case-insensitive platform",
			sender:  telegramSender,
			allowed: "Telegram:123456",
			want:    true,
		},
		{
			name:    "canonical wrong platform",
			sender:  telegramSender,
			allowed: "discord:123456",
			want:    false,
		},
		{
			name:    "canonical wrong ID",
			sender:  telegramSender,
			allowed: "telegram:654321",
			want:    false,
		},
		// Cross-platform canonical
		{
			name:    "discord canonical match",
			sender:  discordSender,
			allowed: "discord:98765432",
			want:    true,
		},
		{
			name:    "telegram canonical does not match discord sender",
			sender:  discordSender,
			allowed: "telegram:98765432",
			want:    false,
		},
		// Sender without canonical ID
		{
			name:    "canonical match falls back to platform+platformID",
			sender:  noCanonicalSender,
			allowed: "telegram:999",
			want:    true,
		},
		{
			name:    "platform mismatch on fallback",
			sender:  noCanonicalSender,
			allowed: "discord:999",
			want:    false,
		},
		// Empty allowed string
		{
			name:    "empty allowed never matches",
			sender:  telegramSender,
			allowed: "",
			want:    false,
		},
		// Whitespace handling
		{
			name:    "trimmed allowed matches",
			sender:  telegramSender,
			allowed: "  123456  ",
			want:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := MatchAllowed(tt.sender, tt.allowed)
			if got != tt.want {
				t.Errorf("MatchAllowed(%+v, %q) = %v, want %v",
					tt.sender, tt.allowed, got, tt.want)
			}
		})
	}
}

// TestMatchAllowedAcrossChannels checks every channel's sender id format
// against allow-list entries written the way an operator would write them,
// so a fix for one channel's ids cannot break another's.
func TestMatchAllowedAcrossChannels(t *testing.T) {
	matrix := bus.SenderInfo{
		Platform:    "matrix",
		PlatformID:  "@bob:example.org",
		CanonicalID: BuildCanonicalID("matrix", "@bob:example.org"),
		Username:    "@bob:example.org",
		DisplayName: "@bob:example.org",
	}
	telegram := bus.SenderInfo{
		Platform:    "telegram",
		PlatformID:  "123456",
		CanonicalID: "telegram:123456",
		Username:    "alice",
	}
	slack := bus.SenderInfo{
		Platform:    "slack",
		PlatformID:  "U123ABC",
		CanonicalID: "slack:U123ABC",
	}
	discord := bus.SenderInfo{
		Platform:    "discord",
		PlatformID:  "98765432",
		CanonicalID: "discord:98765432",
		Username:    "bob",
	}
	secmsg := bus.SenderInfo{
		Platform:    "signal",
		PlatformID:  "+15551234567",
		CanonicalID: "signal:+15551234567",
		DisplayName: "Alice",
	}
	device := bus.SenderInfo{
		Platform:    "device",
		PlatformID:  "a1b2c3d4e5f6",
		CanonicalID: "device:a1b2c3d4e5f6",
	}

	tests := []struct {
		name    string
		sender  bus.SenderInfo
		allowed string
		want    bool
	}{
		{"matrix user id as written", matrix, "@bob:example.org", true},
		{"matrix canonical", matrix, "matrix:@bob:example.org", true},
		{"matrix canonical any platform case", matrix, "Matrix:@bob:example.org", true},
		{"matrix user id with spaces", matrix, "  @bob:example.org  ", true},
		{"matrix other user", matrix, "@alice:example.org", false},
		{"matrix same name other server", matrix, "@bob:example.com", false},
		{"matrix canonical other user", matrix, "matrix:@alice:example.org", false},
		{"matrix localpart alone", matrix, "@bob", false},
		{"matrix server alone", matrix, "example.org", false},
		{"matrix user id without @", matrix, "bob:example.org", false},
		{"matrix id under another platform", matrix, "telegram:@bob:example.org", false},

		{"telegram numeric id", telegram, "123456", true},
		{"telegram @username", telegram, "@alice", false},
		{"telegram label alone", telegram, "999|alice", false},
		{"telegram canonical with label", telegram, "telegram:123456|alice", true},
		{"telegram canonical", telegram, "telegram:123456", true},
		{"telegram compound", telegram, "123456|alice", true},
		{"telegram other @username", telegram, "@bob", false},
		{"telegram matrix-style id", telegram, "@alice:example.org", false},

		{"slack user id", slack, "U123ABC", true},
		{"slack canonical", slack, "slack:U123ABC", true},
		{"slack other id", slack, "U999", false},

		{"discord user id", discord, "98765432", true},
		{"discord canonical", discord, "discord:98765432", true},
		{"discord @username", discord, "@bob", false},
		{"discord other platform", discord, "telegram:98765432", false},

		{"secmsg phone number", secmsg, "+15551234567", true},
		{"secmsg canonical", secmsg, "signal:+15551234567", true},
		{"secmsg other number", secmsg, "+15557654321", false},

		{"device id", device, "a1b2c3d4e5f6", true},
		{"device canonical", device, "device:a1b2c3d4e5f6", true},
		{"device other id", device, "device:ffffff", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MatchAllowed(tt.sender, tt.allowed); got != tt.want {
				t.Errorf("MatchAllowed(%+v, %q) = %v, want %v",
					tt.sender, tt.allowed, got, tt.want)
			}
		})
	}
}

func TestIsNumeric(t *testing.T) {
	tests := []struct {
		input string
		want  bool
	}{
		{"123456", true},
		{"0", true},
		{"", false},
		{"abc", false},
		{"12a34", false},
		{"telegram", false},
	}

	for _, tt := range tests {
		got := isNumeric(tt.input)
		if got != tt.want {
			t.Errorf("isNumeric(%q) = %v, want %v", tt.input, got, tt.want)
		}
	}
}

func TestNameBased(t *testing.T) {
	tests := []struct {
		platform, allowed string
		want              bool
	}{
		{"telegram", "@alice", true},
		{"telegram", "123456|alice", true},
		{"telegram", "123456", false},
		{"telegram", "telegram:123456", false},
		{"telegram", "*", false},
		{"discord", " @bob ", true},
		{"matrix", "@bob:example.org", false},
		{"matrix", "@bob:example.org|bob", true},
		{"slack", "U123ABC", false},
		{"telegram", "123456|", false},
	}
	for _, tt := range tests {
		if got := NameBased(tt.platform, tt.allowed); got != tt.want {
			t.Errorf("NameBased(%q, %q) = %v, want %v", tt.platform, tt.allowed, got, tt.want)
		}
	}
}
