/******************************************************************************
 * Copyright (c) 2026 Bison9 Software                                         *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package device

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// Markdown the speakable text drops: the markup goes, the words stay.
var (
	reFence      = regexp.MustCompile("^\\s*(```|~~~)")
	reHeading    = regexp.MustCompile(`^\s*#{1,6}\s+`)
	reQuote      = regexp.MustCompile(`^\s*(>\s?)+`)
	reListMarker = regexp.MustCompile(`^\s*([-*+•]|\d{1,3}[.)])\s+`)
	reRule       = regexp.MustCompile(`^\s*([-*_]\s*){3,}$`)
	reTableSep   = regexp.MustCompile(`^\s*\|?(\s*:?-+:?\s*\|)+\s*(:?-+:?)?\s*$`)
	reImage      = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	reLink       = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	reAutoLink   = regexp.MustCompile(`<(https?://[^>\s]+)>`)
	reURL        = regexp.MustCompile(`(https?://|\bwww\.)[^\s)>\]]+`)
	reHTMLTag    = regexp.MustCompile(`</?[a-zA-Z][^>]*>`)
	reStrong     = regexp.MustCompile(`(\*\*|__)([^\s*_](?:.*?[^\s*_])?)(\*\*|__)`)
	reStrike     = regexp.MustCompile(`~~(.+?)~~`)
	reEmStar     = regexp.MustCompile(`\*([^\s*](?:[^*]*?[^\s*])?)\*`)
	reEmUnder    = regexp.MustCompile(`(^|[^\w])_([^\s_](?:[^_]*?[^\s_])?)_([^\w]|$)`)
	reCode       = regexp.MustCompile("`([^`]*)`")
)

// codeOmitted is said in place of a code block: code read aloud is noise,
// and would use up the reply's time limit.
const codeOmitted = "Code omitted."

// speakableText is a reply's text as it is spoken: Markdown markup removed
// so its symbols are not read aloud. Headings, quotes, list markers,
// emphasis and inline code keep their text; a code block that has any is
// said as codeOmitted; a link keeps its text, a bare URL (with a scheme or
// starting "www.") is said as its host name ("example.com"), an image as
// its alt text; table rows are read cell by cell; rules, table separator
// lines and HTML tags go. Blank lines are dropped.
func speakableText(s string) string {
	var lines []string
	inCode, codeHasText := false, false
	for line := range strings.SplitSeq(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if reFence.MatchString(line) {
			if inCode && codeHasText {
				lines = append(lines, codeOmitted)
			}
			inCode, codeHasText = !inCode, false
			continue
		}
		if inCode {
			codeHasText = codeHasText || strings.TrimSpace(line) != ""
			continue
		}
		if line = strings.TrimSpace(speakableLine(line)); line != "" {
			lines = append(lines, line)
		}
	}
	if inCode && codeHasText {
		lines = append(lines, codeOmitted)
	}
	return strings.Join(lines, "\n")
}

// speakableLine is one line outside a code block without its markup.
func speakableLine(line string) string {
	if reRule.MatchString(line) || reTableSep.MatchString(line) {
		return ""
	}
	line = reHeading.ReplaceAllString(line, "")
	line = reQuote.ReplaceAllString(line, "")
	line = reListMarker.ReplaceAllString(line, "")
	if t := strings.TrimSpace(line); strings.HasPrefix(t, "|") && strings.HasSuffix(t, "|") && len(t) > 1 {
		cells := strings.Split(strings.Trim(t, "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		line = strings.Join(cells, ", ")
	}
	line = reImage.ReplaceAllString(line, "$1")
	line = reLink.ReplaceAllString(line, "$1")
	line = reAutoLink.ReplaceAllString(line, "$1")
	line = reURL.ReplaceAllStringFunc(line, urlHost)
	line = reHTMLTag.ReplaceAllString(line, "")
	line = reCode.ReplaceAllString(line, "$1")
	line = reStrong.ReplaceAllString(line, "$2")
	line = reStrike.ReplaceAllString(line, "$1")
	line = reEmStar.ReplaceAllString(line, "$1")
	line = reEmUnder.ReplaceAllString(line, "$1$2$3")
	return line
}

// urlHost is a URL said aloud: its host without "www.", or the URL as it
// is when it has none.
func urlHost(raw string) string {
	trimmed := strings.TrimRight(raw, ".,;:!?")
	full := trimmed
	if !strings.Contains(full, "://") {
		full = "http://" + full
	}
	u, err := url.Parse(full)
	if err != nil || u.Hostname() == "" {
		return raw
	}
	return strings.TrimPrefix(u.Hostname(), "www.") + raw[len(trimmed):]
}

// speechCharsPerSecond is how many characters of text take about a second
// to say: 150 words a minute at about six characters a word.
const speechCharsPerSecond = 15

// fitSpeech cuts text to about maxSeconds of speech (0: no limit), at the
// end of the last sentence that fits, else at the last space, else at the
// limit itself.
func fitSpeech(text string, maxSeconds int) string {
	runes := []rune(text)
	limit := maxSeconds * speechCharsPerSecond
	if maxSeconds <= 0 || len(runes) <= limit {
		return text
	}
	cut := runes[:limit]
	for i := len(cut) - 1; i > 0; i-- {
		if strings.ContainsRune(".!?\n", cut[i]) && (i+1 == len(runes) || unicode.IsSpace(runes[i+1])) {
			return strings.TrimSpace(string(cut[:i+1]))
		}
	}
	for i := len(cut) - 1; i > 0; i-- {
		if unicode.IsSpace(cut[i]) {
			return strings.TrimSpace(string(cut[:i]))
		}
	}
	return string(cut)
}
