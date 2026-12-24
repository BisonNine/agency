/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agent

import (
	"maps"
	"strconv"
	"strings"

	"go.bison9.com/agent/ctxengine/memory"
	"go.bison9.com/agent/hook"
)

// The keys of the metadata Agency stores with a session message
// (memory.StoredMessage.Meta). Every session database holds them: never
// rename one.
const (
	// metaRunID is the run the message belongs to (processOptions.RunID):
	// on the message and on each assistant message of its turn.
	metaRunID = "run_id"
	// metaSender is the sender name of the "[From: ...]" line Agency put on
	// the message, and metaSenderAt that line's byte offset in its text.
	metaSender   = "sender"
	metaSenderAt = "sender_at"
)

// userMessageMeta is the metadata a turn on opts stores with its message,
// nil for none.
func userMessageMeta(opts processOptions) map[string]string {
	meta := replyMeta(opts)
	if opts.SenderLabel != "" {
		if meta == nil {
			meta = make(map[string]string, 2)
		}
		meta[metaSender] = opts.SenderLabel
		meta[metaSenderAt] = "0"
	}
	return meta
}

// replyMeta is the metadata a turn on opts stores with each assistant
// message, nil for none.
func replyMeta(opts processOptions) map[string]string {
	if opts.RunID == "" {
		return nil
	}
	return map[string]string{metaRunID: opts.RunID}
}

// shiftSenderLabel records that n bytes were put before the sender line of
// msg's text, when msg has one.
func shiftSenderLabel(msg *hook.Message, n int) {
	if n == 0 || msg.Meta[metaSender] == "" {
		return
	}
	at, err := strconv.Atoi(msg.Meta[metaSenderAt])
	if err != nil {
		return
	}
	msg.Meta = maps.Clone(msg.Meta)
	msg.Meta[metaSenderAt] = strconv.Itoa(at + n)
}

// StoredRunID is the run a stored message belongs to (bus.MetaRunID), "" when
// none was recorded.
func StoredRunID(m memory.StoredMessage) string {
	return m.Meta[metaRunID]
}

// StoredSenderText is a stored message's text without the "[From: ...]" line
// Agency put on it, and that line's sender name. A message with no such line
// recorded (one stored before Agency recorded them, or that it never
// labelled) returns its text as stored and no sender. One whose line is no
// longer where it was recorded keeps its text as stored: only that line, at
// that place, is ever removed.
func StoredSenderText(m memory.StoredMessage) (text, sender string) {
	sender = m.Meta[metaSender]
	if sender == "" {
		return m.Content, ""
	}
	at, err := strconv.Atoi(m.Meta[metaSenderAt])
	line := fromLine(sender)
	if err != nil || at < 0 || at > len(m.Content) || !strings.HasPrefix(m.Content[at:], line) {
		return m.Content, sender
	}
	return m.Content[:at] + m.Content[at+len(line):], sender
}
