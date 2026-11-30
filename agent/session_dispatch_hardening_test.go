/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package agent

import (
	"context"
	"testing"

	"go.bison9.com/agent/spawnllm"

	"go.bison9.com/agency/bus"
	"go.bison9.com/agency/channels"
)

// A turn with no chat takes no chat hold: there is no typing indicator,
// reaction or placeholder of its to keep.
func TestRunQueuedTurn_NoChatNoHold(t *testing.T) {
	answer := chatFunc(func(context.Context, []spawnllm.Message) (*spawnllm.LLMResponse, error) {
		return &spawnllm.LLMResponse{Content: "done"}, nil
	})
	al := mustNewAgentLoop(t, newTestConfig(t), bus.NewMessageBus(), answer, nil)
	holder := newFakeChatHolder()
	al.chatHolder = holder

	ctx := context.Background()
	al.runQueuedTurn(ctx, ctx, bus.InboundMessage{Channel: "cli", SenderID: "u", Content: "hi"})

	holder.mu.Lock()
	defer holder.mu.Unlock()
	if len(holder.holds) != 0 {
		t.Fatalf("holds = %v, want none for a turn without a chat", holder.holds)
	}
}

// The channel manager is the loop's dismisser, chat holder and file
// channels; without one the loop dismisses and holds nothing and sends no
// files.
func TestSetChannelManager_WiresHoldAndFiles(t *testing.T) {
	al := mustNewAgentLoop(t, newTestConfig(t), bus.NewMessageBus(), &countingProvider{}, nil)
	cm := &channels.Manager{}
	al.SetChannelManager(cm)
	if al.dismisser != inboundDismisser(cm) || al.chatHolder != chatHolder(cm) ||
		al.fileChannels != fileChannels(cm) {
		t.Fatal("channel manager not wired as dismisser, chat holder and file channels")
	}
	al.SetChannelManager(nil)
	if al.dismisser != nil || al.chatHolder != nil || al.fileChannels != nil {
		t.Fatal("dismisser, chat holder or file channels kept after the manager was removed")
	}
}
