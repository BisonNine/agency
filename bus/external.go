/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package bus

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"go.bison9.com/agency/constants"
	"go.bison9.com/agency/logger"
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
	var dropped []string
	msg.Metadata, dropped = filterMetadata(msg.Metadata, allowedMeta)
	for _, key := range dropped {
		// Once per channel and key: a key a channel sets without declaring
		// it is a bug in the channel, and it would repeat on every message.
		if _, seen := mb.droppedMeta.LoadOrStore(msg.Channel+"\x00"+key, struct{}{}); !seen {
			logger.WarnCF("bus", "Inbound metadata key dropped: the channel did not declare it (channels.WithMetadataKeys)",
				map[string]any{"channel": msg.Channel, "key": key})
		}
	}
	msg.SessionKey = msg.Metadata[MetaSessionKey]
	return mb.PublishInbound(ctx, msg)
}

// filterMetadata returns the entries of meta whose key is in allowed, in a
// map of its own (nil when none is left), and the keys it left out, sorted.
func filterMetadata(meta map[string]string, allowed map[string]struct{}) (kept map[string]string, dropped []string) {
	for k, v := range meta {
		if _, ok := allowed[k]; !ok {
			dropped = append(dropped, k)
			continue
		}
		if kept == nil {
			kept = make(map[string]string, len(meta))
		}
		kept[k] = v
	}
	slices.Sort(dropped)
	return kept, dropped
}
