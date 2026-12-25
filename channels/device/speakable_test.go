/******************************************************************************
 * Copyright (c) 2026 Bison9 Software                                         *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package device

import (
	"strings"
	"testing"
)

func TestSpeakableText(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"plain", "Hello there.", "Hello there."},
		{"heading", "## Weather today", "Weather today"},
		{"emphasis", "It is **very** warm and *sunny*, ~~not~~ _dry_.", "It is very warm and sunny, not dry."},
		{"snake case kept", "Set max_seconds to 60.", "Set max_seconds to 60."},
		{"list", "- eggs\n* milk\n1. bread\n2) jam", "eggs\nmilk\nbread\njam"},
		{"quote", "> a quote", "a quote"},
		{"inline code", "Run `make test` now.", "Run make test now."},
		{"code fence", "Try this:\n```go\nfmt.Println(1)\ncurl https://x.example/reset?token=abc\n```\nDone.", "Try this:\n" + codeOmitted + "\nDone."},
		{"tilde fence unclosed", "Run:\n~~~\nrm -rf /tmp/x", "Run:\n" + codeOmitted},
		{"two fences", "```\na\n```\nand\n```\nb\n```", codeOmitted + "\nand\n" + codeOmitted},
		{"empty fence", "```\n```\nDone.", "Done."},
		{"www url", "Reset at www.example.com/reset?token=s3cret now.", "Reset at example.com now."},
		{"www url in parens", "(see www.example.org/a/b).", "(see example.org)."},
		{"link", "See [the docs](https://example.com/a) now.", "See the docs now."},
		{"bare url", "Go to https://www.example.com/path?q=1.", "Go to example.com."},
		{"auto link", "Go to <https://example.org/x>", "Go to example.org"},
		{"image", "![a cat](cat.png)", "a cat"},
		{"rule", "one\n---\ntwo", "one\ntwo"},
		{"table", "| a | b |\n|---|:-:|\n| 1 | 2 |", "a, b\n1, 2"},
		{"html", "line<br>break", "linebreak"},
		{"blank lines", "a\n\n\nb", "a\nb"},
		{"only markup", "---\n```\n```", ""},
	}
	for _, c := range cases {
		if got := speakableText(c.in); got != c.want {
			t.Errorf("%s: speakableText(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

func TestFitSpeech(t *testing.T) {
	short := "One. Two."
	if got := fitSpeech(short, 60); got != short {
		t.Errorf("short text changed: %q", got)
	}
	long := strings.Repeat("This is a sentence. ", 100) // 2000 characters
	if got := fitSpeech(long, 0); got != long {
		t.Error("no limit cut the text")
	}
	got := fitSpeech(long, 10) // about 150 characters
	if len(got) > 150 || !strings.HasSuffix(got, "sentence.") {
		t.Errorf("cut at %d characters to %q, want whole sentences within 150", len(got), got)
	}
	words := strings.Repeat("word ", 100)
	if got := fitSpeech(words, 2); len(got) > 30 || strings.HasSuffix(got, " ") || strings.HasSuffix(got, "wor") {
		t.Errorf("no sentence end: cut to %q, want whole words within 30", got)
	}
	solid := strings.Repeat("x", 100)
	if got := fitSpeech(solid, 1); got != strings.Repeat("x", 15) {
		t.Errorf("no space: cut to %q", got)
	}
}
