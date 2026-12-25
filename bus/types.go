/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package bus

import "strconv"

// Peer identifies the routing peer for a message (direct, group, channel, etc.)
type Peer struct {
	Kind string `json:"kind"` // "direct" | "group" | "channel" | ""
	ID   string `json:"id"`
}

// SenderInfo provides structured sender identity information.
type SenderInfo struct {
	Platform    string `json:"platform,omitempty"`     // "telegram", "discord", "slack", ...
	PlatformID  string `json:"platform_id,omitempty"`  // raw platform ID, e.g. "123456"
	CanonicalID string `json:"canonical_id,omitempty"` // "platform:id" format
	Username    string `json:"username,omitempty"`     // username (e.g. @alice)
	DisplayName string `json:"display_name,omitempty"` // display name
	// Bot marks a sender that is a program on its platform (a bot account, a
	// webhook) rather than a person. A bot is allowed only by an allow-list
	// entry naming its id: "*" does not admit it.
	Bot bool `json:"bot,omitempty"`
}

type InboundMessage struct {
	Channel    string            `json:"channel"`
	SenderID   string            `json:"sender_id"`
	Sender     SenderInfo        `json:"sender"`
	ChatID     string            `json:"chat_id"`
	Content    string            `json:"content"`
	Media      []string          `json:"media,omitempty"`
	Peer       Peer              `json:"peer"`                  // routing peer
	MessageID  string            `json:"message_id,omitempty"`  // platform message ID
	MediaScope string            `json:"media_scope,omitempty"` // media lifecycle scope
	SessionKey string            `json:"session_key"`
	Metadata   map[string]string `json:"metadata,omitempty"`
	IsRetry    bool              `json:"is_retry,omitempty"`
	// Internal marks a message agency published itself (a scheduled job, a
	// webhook, a notice, a recovery replay, a tool or sub-agent result, an
	// agent's question, a forum notice, …), as opposed to one someone wrote in
	// a chat. Every internal publisher sets it; an internal message is never
	// taken as a person's answer.
	Internal bool `json:"internal,omitempty"`
	// Merged are the ids of the earlier messages merged into this one (the
	// agent loop runs a chat's queued messages as one turn); their reply is
	// this message's.
	Merged []string `json:"-"`
	// OnStored, when set, is called once the turn handling the message has
	// stored it in the agent's conversation, or the message is dropped for
	// good: a background result whose record waits for that
	// (tools.ResultReceipt). A message merged with others calls each one's.
	OnStored func() `json:"-"`
}

type OutboundMessage struct {
	Channel           string `json:"channel"`
	ChatID            string `json:"chat_id"`
	Content           string `json:"content"`
	ReplyToMessageID  string `json:"reply_to_message_id,omitempty"`
	OriginalMessageID string `json:"original_message_id,omitempty"` // inbound MessageID, for per-message reaction tracking
	// Outcome is set only on the final reply of a turn (one of the Outcome
	// constants); interim messages (notices, placeholders, narration, msg_send)
	// leave it empty. Channels that do not need it ignore it. A channel that
	// implements channels.MessageLengthProvider has a long reply split by the
	// manager, and then receives the Outcome on every chunk.
	Outcome string `json:"outcome,omitempty"`
	// OnDelivery, when set, is called once the channel manager has delivered
	// the message (nil) or given up on it (the error: send failed, unknown or
	// internal channel, no worker, shutdown while it was queued for its
	// channel, or the bus closed while it was in its buffer). A long message
	// split into chunks reports once, with the first non-nil error among
	// them. It must not block.
	OnDelivery func(error) `json:"-"`
	// StillWorking marks an interim message sent while the turn goes on (a
	// notice that the reply will take a while). Sending it clears the chat's
	// typing indicator and placeholder like any message; once it is
	// delivered, the channel manager shows them again, so the chat still
	// looks busy until the reply.
	StillWorking bool `json:"-"`
	// AlsoAnswers are the ids of the inbound messages merged into the turn
	// this final reply answers (InboundMessage.Merged): it is their reply
	// too.
	AlsoAnswers []string `json:"-"`
}

// Outcomes of a turn, carried on its final reply (OutboundMessage.Outcome).
const (
	OutcomeOK        = "ok"        // the agent replied
	OutcomeError     = "error"     // the turn failed; Content is the rendered error
	OutcomeCancelled = "cancelled" // the turn was cancelled (/cancel) before it finished
	OutcomeEmpty     = "empty"     // the agent produced no reply
)

// Inbound metadata keys a sender may set on InboundMessage.Metadata.
const (
	// MetaReplyRequired ("1") makes the turn publish exactly one final reply,
	// with its Outcome, to the inbound Channel/ChatID: even when the reply is
	// empty, the turn failed or was cancelled, or msg_send already replied.
	// Nothing is sent when the turn is interrupted by shutdown.
	MetaReplyRequired = "reply_required"
	// MetaSpawnDepth (a non-negative integer) is the sub-agent depth the turn
	// runs at. It only ever raises the depth: a sender sets it to the
	// configured maximum to stop the receiving agent from spawning.
	MetaSpawnDepth = "spawn_depth"
	// MetaOriginChannel is, on a "system" message (a tool or sub-agent
	// result, a notice), the channel of the chat its turn answers; ChatID is
	// that chat's ID.
	MetaOriginChannel = "origin_channel"
	// MetaBilling is the billing code the turn inherits from the work that
	// sent the message (an asking agent, a scheduled job, a turn whose
	// background result this is, a replayed turn): its model calls are
	// billed to it instead of the session's own code.
	MetaBilling = "billing"
	// MetaOrigin is the origin the turn inherits from the work that sent the
	// message, beside MetaBilling: the id of the agent at the top of the
	// chain of work, which its accounting records name (origin_agent).
	// Without it the turn's origin is its own agent.
	MetaOrigin = "origin_agent"
	// MetaRunID is the id under which the client that sent the message
	// follows its turn (a device's chat.send runId). It is stored with the
	// message and with the turn's reply, so the client can match them in the
	// session's history.
	MetaRunID = "run_id"
)

// SetSpawnDepth records depth under MetaSpawnDepth in meta (allocated when
// nil) and returns it. A depth of zero or less adds nothing.
func SetSpawnDepth(meta map[string]string, depth int) map[string]string {
	if depth <= 0 {
		return meta
	}
	if meta == nil {
		meta = map[string]string{}
	}
	meta[MetaSpawnDepth] = strconv.Itoa(depth)
	return meta
}

// SetBilling records code under MetaBilling in meta (allocated when nil)
// and returns it. An empty code adds nothing.
func SetBilling(meta map[string]string, code string) map[string]string {
	if code == "" {
		return meta
	}
	if meta == nil {
		meta = map[string]string{}
	}
	meta[MetaBilling] = code
	return meta
}

// SetOrigin records origin under MetaOrigin in meta (allocated when nil)
// and returns it. An empty origin adds nothing.
func SetOrigin(meta map[string]string, origin string) map[string]string {
	if origin == "" {
		return meta
	}
	if meta == nil {
		meta = map[string]string{}
	}
	meta[MetaOrigin] = origin
	return meta
}

// ReplyRequired reports whether the inbound message asks for exactly one final
// reply (MetaReplyRequired).
func (m InboundMessage) ReplyRequired() bool {
	return m.Metadata[MetaReplyRequired] == "1"
}

// MediaPart describes a single media attachment to send.
type MediaPart struct {
	Type        string `json:"type"`                   // "image" | "audio" | "video" | "file"
	Ref         string `json:"ref"`                    // media store ref, e.g. "media://abc123"
	Caption     string `json:"caption,omitempty"`      // optional caption text
	Filename    string `json:"filename,omitempty"`     // original filename hint
	ContentType string `json:"content_type,omitempty"` // MIME type hint
}

// OutboundMediaMessage carries media attachments from Agent to channels via the bus.
type OutboundMediaMessage struct {
	Channel string      `json:"channel"`
	ChatID  string      `json:"chat_id"`
	Parts   []MediaPart `json:"parts"`
	// OnDelivery, when set, is called once the channel manager has delivered
	// the files (nil) or given up on them (the error), as
	// OutboundMessage.OnDelivery is. It must not block.
	OnDelivery func(error) `json:"-"`
}
