/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agent

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"

	"go.bison9.com/agent/ctxengine/memory"
	"go.bison9.com/agent/hook"
	"go.bison9.com/agent/spawnllm"

	"go.bison9.com/agency/bus"
	"go.bison9.com/agency/routing"
)

// metaLoop is a loop whose default agent says "Looking." while calling
// mock_custom, then "Done."; sent records the last user message of each
// model call.
type metaLoop struct {
	al   *AgentLoop
	mu   sync.Mutex
	sent []string
}

func newMetaLoop(t *testing.T) *metaLoop {
	t.Helper()
	cfg := newTestConfig(t)
	cfg.Agents.List[0].Tools = []string{"mock_custom"}
	ml := &metaLoop{}
	model := chatFunc(func(_ context.Context, messages []spawnllm.Message) (*spawnllm.LLMResponse, error) {
		ml.mu.Lock()
		ml.sent = append(ml.sent, lastUser(messages))
		ml.mu.Unlock()
		if messages[len(messages)-1].Role == "tool" {
			return &spawnllm.LLMResponse{Content: "Done."}, nil
		}
		return &spawnllm.LLMResponse{Content: "Looking.", ToolCalls: []spawnllm.ToolCall{{
			ID: "tc-1", Type: "function", Name: "mock_custom",
			Function: &spawnllm.FunctionCall{Name: "mock_custom", Arguments: "{}"},
		}}}, nil
	})
	ml.al = mustNewAgentLoop(t, cfg, bus.NewMessageBus(), model, nil)
	ml.al.RegisterTool(&mockCustomTool{})
	return ml
}

// deviceSend is a device's chat.send as the device channel publishes it.
func deviceSend(runID, content string) bus.InboundMessage {
	return bus.InboundMessage{
		Channel: "device", SenderID: "device:d1", ChatID: "device:d1", Content: content,
		Sender:    bus.SenderInfo{Platform: "device", PlatformID: "d1", DisplayName: "Alice"},
		Peer:      bus.Peer{Kind: "direct", ID: "d1"},
		MessageID: runID, Metadata: map[string]string{bus.MetaRunID: runID},
	}
}

// history sends each message and returns the default agent's stored window.
func (ml *metaLoop) history(t *testing.T, msgs ...bus.InboundMessage) []memory.StoredMessage {
	t.Helper()
	route := ml.al.registry.ResolveRoute(routing.RouteInput{Channel: msgs[0].Channel, Peer: extractPeer(msgs[0])})
	for _, msg := range msgs {
		testHelper{al: ml.al}.executeAndGetResponse(t, context.Background(), msg)
	}
	return ml.al.registry.Default().Sessions.GetHistoryWithSeqs(resolveScopeKey(route, ""))
}

// metaRow is a stored message's role, text and metadata.
type metaRow struct {
	role, content string
	meta          map[string]string
}

func rowsOf(stored []memory.StoredMessage) []metaRow {
	out := make([]metaRow, len(stored))
	for i, sm := range stored {
		out[i] = metaRow{sm.Role, sm.Content, sm.Meta}
	}
	return out
}

// A device turn stores its run id with the message and with each assistant
// message of its reply, and the sender of the label the message was given.
// The model is sent the labelled text; the history reads it without the
// label. The tool result has no metadata.
func TestMessageMeta_DeviceTurn(t *testing.T) {
	ml := newMetaLoop(t)
	stored := ml.history(t, deviceSend("run-1", "hello"))

	run := map[string]string{metaRunID: "run-1"}
	want := []metaRow{
		{"user", "[From: Alice]\nhello", map[string]string{metaRunID: "run-1", metaSender: "Alice", metaSenderAt: "0"}},
		{"assistant", "Looking.", run},
		{"tool", "Custom tool executed", nil},
		{"assistant", "Done.", run},
	}
	if got := rowsOf(stored); !reflect.DeepEqual(got, want) {
		t.Fatalf("stored:\n got %+v\nwant %+v", got, want)
	}
	if len(ml.sent) == 0 || ml.sent[0] != "[From: Alice]\nhello" {
		t.Errorf("model was sent %q, want the labelled message", ml.sent)
	}
	if text, sender := StoredSenderText(stored[0]); text != "hello" || sender != "Alice" {
		t.Errorf("StoredSenderText = %q, %q", text, sender)
	}
	if got := StoredRunID(stored[3]); got != "run-1" {
		t.Errorf("StoredRunID(reply) = %q", got)
	}
}

// Two sends, each its own turn, keep their own run ids; a label the user
// typed stays in the text.
func TestMessageMeta_TwoSends(t *testing.T) {
	ml := newMetaLoop(t)
	stored := ml.history(t, deviceSend("run-1", "one"), deviceSend("run-2", "[From: Bob]\ntwo"))
	var runs []string
	for _, sm := range stored {
		if sm.Role != "tool" {
			runs = append(runs, StoredRunID(sm))
		}
	}
	if want := []string{"run-1", "run-1", "run-1", "run-2", "run-2", "run-2"}; !reflect.DeepEqual(runs, want) {
		t.Fatalf("run ids = %v, want %v", runs, want)
	}
	if text, sender := StoredSenderText(stored[4]); text != "[From: Bob]\ntwo" || sender != "Alice" {
		t.Errorf("StoredSenderText = %q, %q", text, sender)
	}
}

// A message from a channel without run ids, and one with no sender name,
// store no run id; the unnamed sender's message no sender either.
func TestMessageMeta_OtherChannel(t *testing.T) {
	ml := newMetaLoop(t)
	msg := bus.InboundMessage{
		Channel: "telegram", SenderID: "user1", ChatID: "chat1", Content: "hello", MessageID: "42",
		Peer: bus.Peer{Kind: "direct", ID: "user1"},
	}
	stored := ml.history(t, msg)
	for _, sm := range stored {
		if sm.Meta != nil {
			t.Errorf("%s message %q has meta %v", sm.Role, sm.Content, sm.Meta)
		}
	}
	if text, sender := StoredSenderText(stored[0]); text != "hello" || sender != "" {
		t.Errorf("StoredSenderText = %q, %q", text, sender)
	}
}

// Whispers put before a message move its label; the history text keeps the
// whispers and loses only the label.
func TestMessageMeta_Whisper(t *testing.T) {
	ml := newMetaLoop(t)
	if err := ml.al.Whisper(context.Background(), "", "Bob", "main", "psst"); err != nil {
		t.Fatal(err)
	}
	stored := ml.history(t, deviceSend("run-1", "hello"))
	whispers, ok := strings.CutSuffix(stored[0].Content, "[From: Alice]\nhello")
	if !ok || whispers == "" {
		t.Fatalf("stored %q, want the whispers then the label", stored[0].Content)
	}
	if text, sender := StoredSenderText(stored[0]); text != whispers+"hello" || sender != "Alice" {
		t.Errorf("StoredSenderText = %q, %q", text, sender)
	}
}

// Merged messages are stored as one, under the run id of the last: the run
// its reply is delivered under.
func TestMessageMeta_MergedTakesLastRun(t *testing.T) {
	merged := mergeMessages([]bus.InboundMessage{deviceSend("run-1", "one"), deviceSend("run-2", "two")})
	if got := inboundMetadata(merged, bus.MetaRunID); got != "run-2" || merged.MessageID != "run-2" {
		t.Fatalf("merged run id %q, message id %q, want run-2", got, merged.MessageID)
	}
}

// StoredSenderText removes only the recorded line at its recorded place.
func TestStoredSenderText(t *testing.T) {
	msg := func(content string, meta map[string]string) memory.StoredMessage {
		m := spawnllm.Message{Role: "user", Content: content}
		return memory.StoredMessage{Meta: meta, Message: m}
	}
	at := func(n string) map[string]string { return map[string]string{metaSender: "Alice", metaSenderAt: n} }
	for _, tt := range []struct {
		name               string
		m                  memory.StoredMessage
		wantText, wantFrom string
	}{
		{"no meta", msg("[From: Alice]\nhi", nil), "[From: Alice]\nhi", ""},
		{"at start", msg("[From: Alice]\nhi", at("0")), "hi", "Alice"},
		{"after text", msg("x\n[From: Alice]\nhi", at("2")), "x\nhi", "Alice"},
		{"other name there", msg("[From: Bob]\nhi", at("0")), "[From: Bob]\nhi", "Alice"},
		{"offset past end", msg("hi", at("9")), "hi", "Alice"},
		{"negative offset", msg("hi", at("-1")), "hi", "Alice"},
		{"bad offset", msg("[From: Alice]\nhi", at("x")), "[From: Alice]\nhi", "Alice"},
		{"label only", msg("[From: Alice]\n", at("0")), "", "Alice"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if text, from := StoredSenderText(tt.m); text != tt.wantText || from != tt.wantFrom {
				t.Errorf("StoredSenderText = %q, %q, want %q, %q", text, from, tt.wantText, tt.wantFrom)
			}
		})
	}
}

// shiftSenderLabel moves a recorded label and leaves a message without one,
// and the caller's map, alone.
func TestShiftSenderLabel(t *testing.T) {
	meta := map[string]string{metaSender: "Alice", metaSenderAt: "0"}
	msg := hook.Message{Meta: meta}
	shiftSenderLabel(&msg, 5)
	if msg.Meta[metaSenderAt] != "5" || meta[metaSenderAt] != "0" {
		t.Errorf("meta = %v, original %v", msg.Meta, meta)
	}
	plain := hook.Message{Meta: map[string]string{metaRunID: "r"}}
	shiftSenderLabel(&plain, 5)
	if _, ok := plain.Meta[metaSenderAt]; ok {
		t.Errorf("label recorded on a message without one: %v", plain.Meta)
	}
}
