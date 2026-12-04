/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package msg

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"

	"go.bison9.com/agent/toolkit"

	"go.bison9.com/agency/channels"
	"go.bison9.com/agency/tools"
)

// SendCallback sends content to the chat and reports what became of it:
// nil once the channel delivered it, ErrQueued when it was queued but no
// outcome was known in time, or why it was not sent (a channels sentinel,
// such as channels.ErrRecipientOffline, wrapped).
type SendCallback func(ctx context.Context, channel, chatID, content string) error

// ErrQueued is a SendCallback result: the message was handed to the
// channel, but its delivery had not been reported when the send stopped
// waiting.
var ErrQueued = errors.New("queued for delivery")

type MessageTool struct {
	sendCallback SendCallback
	sentInRound  atomic.Bool // Tracks whether a message was sent in the current processing round
}

func NewMessageTool() *MessageTool {
	return &MessageTool{}
}

func (t *MessageTool) Name() string {
	return "msg_send"
}

func (t *MessageTool) Description() string {
	return "Send a message to the user in the current conversation. Use this when you want to say something to the user."
}

func (t *MessageTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"content": map[string]any{
				"type":        "string",
				"description": "The message content to send",
			},
		},
		"required": []string{"content"},
	}
}

// ResetSentInRound resets the per-round send tracker.
// Called by the agent loop at the start of each inbound message processing round.
func (t *MessageTool) ResetSentInRound() {
	t.sentInRound.Store(false)
}

// HasSentInRound returns true if the message tool sent a message during the current round.
func (t *MessageTool) HasSentInRound() bool {
	return t.sentInRound.Load()
}

func (t *MessageTool) SetSendCallback(callback SendCallback) {
	t.sendCallback = callback
}

func (t *MessageTool) Execute(ctx context.Context, args map[string]any) *toolkit.Result {
	content, ok := args["content"].(string)
	if !ok {
		return &toolkit.Result{ForLLM: "content is required", IsError: true}
	}
	// An empty message reaches nobody, and a platform such as Slack rejects
	// it (no_text); the model is told before anything is sent.
	if strings.TrimSpace(content) == "" {
		return &toolkit.Result{ForLLM: "content is empty: nothing to send", IsError: true}
	}

	// Security: the target is always the chat of the call's own turn. The
	// model cannot choose where a message goes — any channel/chat_id in args is
	// ignored, so an agent cannot be coaxed into sending into another channel or
	// to another user's chat.
	dest, problem := tools.TurnChat(ctx)
	switch problem {
	case tools.ChatNone:
		return refused("There is no chat to send messages to.")
	case tools.ChatAmbiguous:
		return refused("Messages can't be sent now: this agent is answering more than one conversation.")
	case tools.ChatAgent:
		// An asked or sub-agent turn's only output is its final reply.
		return refused("Messages can't be sent to another agent: your final reply goes to it.")
	case tools.ChatInternal:
		return refused("This chat can't receive messages.")
	case tools.ChatOK:
	}
	channel, chatID := dest.Channel, dest.ChatID

	if t.sendCallback == nil {
		return &toolkit.Result{ForLLM: "Message sending not configured", IsError: true}
	}

	chat := chatLabel(channel, chatID)
	err := t.sendCallback(ctx, channel, chatID, content)
	if err != nil && !errors.Is(err, ErrQueued) {
		return &toolkit.Result{ForLLM: notSentText(chat, err), IsError: true, Err: notSentError(err)}
	}

	t.sentInRound.Store(true)
	if flag := tools.RoundSentFlagFromCtx(ctx); flag != nil {
		flag.Store(true)
	}
	text := "Message delivered to " + chat + "."
	if err != nil {
		text = "Message queued for delivery to " + chat + "."
	}
	// Silent: user already received the message directly
	return &toolkit.Result{ForLLM: text, Silent: true}
}

// refused is a send refused because the turn has no chat to send to: an
// expected refusal (logged at WARN), not a failure.
func refused(text string) *toolkit.Result {
	return &toolkit.Result{ForLLM: text, IsError: true, Err: toolkit.Refusal(errors.New(text))}
}

// chatLabel names a chat as channel:chat, without repeating the channel
// when the chat ID already starts with it ("device:<id>", "webui:<id>").
func chatLabel(channel, chatID string) string {
	if strings.HasPrefix(chatID, channel+":") {
		return chatID
	}
	return channel + ":" + chatID
}

// notSentError marks a send the channel declined because the recipient is
// unavailable as an expected refusal: the channel has already logged it, so
// the tool call is not logged again as a failure. Any other error is
// returned as is.
func notSentError(err error) error {
	for _, expected := range []error{
		channels.ErrUnknownChannel, channels.ErrNotRunning, channels.ErrRecipientOffline,
		channels.ErrRecipientNotFound, channels.ErrReceiveOnly,
	} {
		if errors.Is(err, expected) {
			return toolkit.Refusal(err)
		}
	}
	return err
}

// notSentText says why a message did not reach chat, from the channel's
// reason.
func notSentText(chat string, err error) string {
	switch {
	case errors.Is(err, channels.ErrUnknownChannel):
		return "Not sent: " + chat + " is not set up."
	case errors.Is(err, channels.ErrNotRunning):
		return "Not sent: " + chat + " is unavailable."
	case errors.Is(err, channels.ErrRecipientOffline):
		return "Not sent: " + chat + " is offline."
	case errors.Is(err, channels.ErrRecipientNotFound):
		return "Not sent: " + chat + " can't be reached."
	case errors.Is(err, channels.ErrReceiveOnly):
		return "Not sent: " + chat + " is receive-only."
	}
	return "Not sent: couldn't reach " + chat + "."
}
