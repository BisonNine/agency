/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package commands

import "testing"

func TestHasCommandPrefix(t *testing.T) {
	tests := []struct {
		input string
		want  bool
	}{
		{"/help", true},
		{"!help", true},
		{"/model 1", true},
		{"!model 1", true},
		{"hello", false},
		{"", false},
		{"   ", false},
		{"hello /world", false},
		{"/", true},
		{"!", true},
		{"  /help", true},
	}
	for _, tt := range tests {
		got := HasCommandPrefix(tt.input)
		if got != tt.want {
			t.Errorf("HasCommandPrefix(%q) = %v, want %v", tt.input, got, tt.want)
		}
	}
}
