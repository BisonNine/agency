/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package bus

import (
	"context"
	"errors"
	"fmt"

	"go.bison9.com/agency/constants"
)

// ErrReservedChannel is returned by PublishExternal for a message that names
// a channel only Agency itself publishes on.
var ErrReservedChannel = errors.New("channel name is reserved for internal messages")

// MetaSessionKey is the metadata key under which a channel that authenticates
// its clients itself (the device listener) pins the conversation session.
const MetaSessionKey = "session_key"

// PublishExternal publishes a message that arrived from outside the process:
// one a person or a device sent on a channel. It is the only way such a
// message enters the bus, and it makes sure the message can claim nothing
// that only Agency's own publishers may:
//
//   - it is never Internal, a retry, or a merge of other messages;
//   - its channel is not an internal one ("system", "cli", ...);
//   - it carries only the metadata keys in allowedMeta, the ones its channel
//     declared; every other key is dropped, so text from outside can never
//     reach the keys that choose the agent, the session, the billing code or
//     the sub-agent depth of a turn;
//   - its session key is the declared MetaSessionKey metadata value, or none.
//
// In-process publishers (scheduled jobs, tool results, replays) use
// PublishInbound.
func (mb *MessageBus) PublishExternal(ctx context.Context, msg InboundMessage, allowedMeta map[string]struct{}) error {
	if msg.Channel == "" || constants.IsInternalChannel(msg.Channel) {
		return fmt.Errorf("%w: %q", ErrReservedChannel, msg.Channel)
	}
	msg.Internal = false
	msg.IsRetry = false
	msg.Merged = nil
	msg.Metadata = filterMetadata(msg.Metadata, allowedMeta)
	msg.SessionKey = msg.Metadata[MetaSessionKey]
	return mb.PublishInbound(ctx, msg)
}

// filterMetadata returns the entries of meta whose key is in allowed, in a
// map of its own (nil when none is left).
func filterMetadata(meta map[string]string, allowed map[string]struct{}) map[string]string {
	var out map[string]string
	for k, v := range meta {
		if _, ok := allowed[k]; !ok {
			continue
		}
		if out == nil {
			out = make(map[string]string, len(meta))
		}
		out[k] = v
	}
	return out
}
