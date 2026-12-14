/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package slack

import (
	"fmt"
	"regexp"
	"strings"
)

// Pre-compiled regexes for markdownToMrkdwn conversions.
var (
	// Headers: # H1, ## H2, etc. — anchored at start of line.
	reHeader = regexp.MustCompile(`(?m)^#{1,6}\s+(.+)$`)

	// Bold: **text** — converted before italic.
	reBold = regexp.MustCompile(`\*\*(.+?)\*\*`)

	// Italic: *text* — single asterisks only.
	// Applied after bold markers have been replaced with placeholders.
	reItalic = regexp.MustCompile(`\*([^*\n]+?)\*`)

	// Strikethrough: ~~text~~ → ~text~
	reStrikethrough = regexp.MustCompile(`~~(.+?)~~`)

	// Links: [text](url) → <url|text>
	reLink = regexp.MustCompile(`\[([^\]]+)\]\(([^)]+)\)`)

	// Horizontal rules: ---, ***, or ___ alone on a line.
	reHRule = regexp.MustCompile(`(?m)^[ \t]*[-*_]{3,}[ \t]*$`)

	// Runs of consecutive hRuleSubstitute lines separated only by blank lines.
	// Used to collapse stacked rules (e.g. when a display payload itself ends
	// with a thematic break and displayBody adds its own closing fence) down
	// to a single visible rule.
	reHRuleRun = regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(hRuleSubstitute) + `(?:\n[ \t]*)+` + regexp.QuoteMeta(hRuleSubstitute) + `(?:(?:\n[ \t]*)+` + regexp.QuoteMeta(hRuleSubstitute) + `)*$`)

	// Fenced code blocks: ``` ... ```
	reFencedCode = regexp.MustCompile("(?s)```.*?```")

	// Inline code spans: `code`
	reInlineCode = regexp.MustCompile("`[^`\n]+`")

	// Backslash escapes: a backslash before any ASCII punctuation character,
	// as CommonMark defines them (\*, \_, \#, \\, …).
	reBackslashEscape = regexp.MustCompile("\\\\([!-/:-@\\[-`{-~])")
)

// boldPlaceholder is a sentinel used during conversion so that italic processing
// does not match the single `*` delimiters produced by bold or header conversion.
const boldPlaceholder = "\x01BOLD\x01"

// hRuleSubstitute renders a CommonMark thematic break (---, ***, ___ alone on
// a line) as a visible horizontal-rule-like line in Slack, which has no native
// horizontal-rule primitive. Used to fence display payloads emitted by tools.
const hRuleSubstitute = "──────────────────────────────"

// markdownToMrkdwn converts standard Markdown to Slack mrkdwn format.
//
// Conversion rules applied:
//   - Bold **text** → *text*
//   - Italic *text* → _text_
//   - Strikethrough ~~text~~ → ~text~
//   - Links [text](url) → <url|text>
//   - Headers (# H1, ## H2, …) → *Header* (Slack has no native headers)
//   - Horizontal rules (---, ***, ___) → a line of box-drawing characters
//     (Slack has no horizontal-rule primitive)
//   - Backslash escapes (\*, \_, \#, …) → the bare character, which is
//     taken literally by the conversion (Slack mrkdwn has no backslash
//     escapes and would show the backslash)
//
// Elements that Slack renders natively and are left unchanged:
//   - Backtick code spans and fenced code blocks
//   - Blockquotes (> text)
//   - Bullet lists (- item) and numbered lists
func markdownToMrkdwn(text string) string {
	// Extract code spans/blocks to protect them from conversion.
	var saved []string

	save := func(match string) string {
		idx := len(saved)
		saved = append(saved, match)
		return fmt.Sprintf("\x00%d\x00", idx)
	}

	// Fenced code blocks first (multi-line), then inline code.
	text = reFencedCode.ReplaceAllStringFunc(text, save)
	text = reInlineCode.ReplaceAllStringFunc(text, save)

	// Backslash escapes → the bare character, saved like code so no later
	// pass treats it as a delimiter (an escaped \* must not become italic).
	// Escapes inside code are literal in Markdown and were saved above.
	text = reBackslashEscape.ReplaceAllStringFunc(text, func(m string) string {
		return save(m[1:])
	})

	// Horizontal rules → a visible em-dash-style line. Slack has no native
	// horizontal-rule primitive, but `display:true` payloads use --- as a
	// CommonMark thematic break to fence the payload, so stripping the line
	// erases the fence; substitute a box-drawing line instead.
	text = reHRule.ReplaceAllString(text, hRuleSubstitute)

	// Collapse runs of adjacent rules (separated only by blank lines) down to
	// a single rule. Display payloads that themselves end with a thematic
	// break would otherwise stack against the closing fence emitted by
	// displayBody.
	text = reHRuleRun.ReplaceAllString(text, hRuleSubstitute)

	// Strikethrough: ~~text~~ → ~text~
	text = reStrikethrough.ReplaceAllString(text, "~${1}~")

	// Links: [text](url) → <url|text>
	text = reLink.ReplaceAllString(text, "<${2}|${1}>")

	// Bold: **text** → placeholder*text*placeholder so italic pass won't
	// re-match the surrounding single asterisks.
	text = reBold.ReplaceAllString(text, boldPlaceholder+"${1}"+boldPlaceholder)

	// Headers: # Heading → placeholder*Heading*placeholder
	text = reHeader.ReplaceAllString(text, boldPlaceholder+"${1}"+boldPlaceholder)

	// Italic: *text* → _text_  (safe now — all bold/header * are placeholders)
	text = reItalic.ReplaceAllString(text, "_${1}_")

	// Restore bold/header placeholders → Slack bold: *text*
	text = strings.ReplaceAll(text, boldPlaceholder, "*")

	// Restore saved code spans/blocks
	for i, block := range saved {
		text = strings.Replace(text, fmt.Sprintf("\x00%d\x00", i), block, 1)
	}

	return text
}
