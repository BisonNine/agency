/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Package untrustedtext is for code that reads text holding blocks made by
// the agent SDK's untrusted.Wrap as data: a probe's digest, a classifier's
// item, an error about to be wrapped again. untrusted.Unwrap reads exactly
// one block; text can hold several, with the tool's own lines between and
// around them, and a block's shape can be forged by the content it marks.
// Strip removes every block's frame wherever it is, and Rewrap wraps the
// rest once, so nothing passes through on the strength of its shape.
//
// It belongs in the SDK's untrusted package; it is here until it moves.
package untrustedtext

import (
	"regexp"
	"strings"

	"go.bison9.com/agent/toolkit/untrusted"
)

// markerLine matches a whole line that is an opening or closing marker,
// whatever its id: a forged one is framing too, not content.
var markerLine = regexp.MustCompile(`^<<<(?:END_)?UNTRUSTED_CONTENT id=[^\n>]*>>>$`)

// openingLine matches a whole line that is an opening marker.
var openingLine = regexp.MustCompile(`^<<<UNTRUSTED_CONTENT id=[^\n>]*>>>$`)

// noticePrefix and noticeSuffix are the fixed parts of a block's notice line.
var noticePrefix, noticeSuffix = func() (string, string) {
	const probe = "probe-source"
	before, after, _ := strings.Cut(untrusted.Notice(probe), probe)
	return before, after
}()

// Strip returns s without the frame of any untrusted block in it: every
// line that is an opening or closing marker (with any id), and every notice
// line directly before an opening marker. Everything else, the blocks'
// content (as Wrap neutralised it) and the text around them, is kept in
// order. Text with no block is returned unchanged.
func Strip(s string) string {
	if !strings.Contains(s, "UNTRUSTED_CONTENT") {
		return s
	}
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for i, line := range lines {
		if markerLine.MatchString(line) {
			continue
		}
		if i+1 < len(lines) && openingLine.MatchString(lines[i+1]) && isNotice(line) {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// Rewrap returns s as one untrusted block from source, any block already in
// it stripped to its content first (Strip), so the result is never a block
// inside a block and nothing in s keeps a frame of its own.
func Rewrap(source, s string) string {
	return untrusted.Wrap(source, Strip(s))
}

// isNotice reports whether line is a notice line Wrap could have written.
func isNotice(line string) bool {
	return len(line) > len(noticePrefix)+len(noticeSuffix) &&
		strings.HasPrefix(line, noticePrefix) && strings.HasSuffix(line, noticeSuffix)
}
