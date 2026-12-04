/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package utils

import "testing"

func TestDisplayWidth(t *testing.T) {
	cases := []struct {
		s    string
		want int
	}{
		{"abc", 3},
		{"", 0},
		{"☀️", 2},     // U+2600 + U+FE0F (2 runes) → width 2
		{"🌙", 2},      // U+1F319 (1 rune) → width 2
		{"世界", 4},     //nolint:gosmopolitan // CJK wide test data
		{"\ufe0f", 0}, // VARIATION SELECTOR-16
		{"\u200d", 0}, // ZERO WIDTH JOINER
		// The reported bug: mixed-emoji cells must measure equal so columns align.
		{"☀️ Morning", 10},
		{"🌙 Evening", 10},
	}
	for _, c := range cases {
		if got := DisplayWidth(c.s); got != c.want {
			t.Errorf("DisplayWidth(%q) = %d, want %d", c.s, got, c.want)
		}
	}
}
