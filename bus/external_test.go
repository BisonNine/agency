/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package bus

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.bison9.com/agency/logger"
)

func consume(t *testing.T, mb *MessageBus) (InboundMessage, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	return mb.ConsumeInbound(ctx)
}

// A message from outside keeps what its channel declared and loses
// everything only Agency's own publishers may set.
func TestPublishExternal(t *testing.T) {
	mb := NewMessageBus()
	defer mb.Close()

	meta := map[string]string{"room": "r1", "preresolved_agent_id": "bob", MetaSpawnDepth: "0", MetaBilling: "x"}
	in := InboundMessage{
		Channel: "slack", SenderID: "slack:U1", ChatID: "C1", Content: "hi",
		SessionKey: "agent:bob:main", Internal: true, IsRetry: true, Merged: []string{"m0"},
		Metadata: meta,
	}
	if err := mb.PublishExternal(context.Background(), in, map[string]struct{}{"room": {}}); err != nil {
		t.Fatal(err)
	}
	got, ok := consume(t, mb)
	if !ok {
		t.Fatal("nothing published")
	}
	if got.Internal || got.IsRetry || got.Merged != nil || got.SessionKey != "" {
		t.Errorf("got %+v, want no internal flag, retry, merge or session key", got)
	}
	if len(got.Metadata) != 1 || got.Metadata["room"] != "r1" {
		t.Errorf("metadata = %v, want only the declared key", got.Metadata)
	}
	if got.Content != "hi" || got.SenderID != "slack:U1" || got.ChatID != "C1" {
		t.Errorf("got %+v, want the message itself unchanged", got)
	}
	if len(meta) != 4 {
		t.Errorf("the caller's metadata was changed: %v", meta)
	}

	// The session key is the declared metadata value, never the field.
	keys := map[string]struct{}{MetaSessionKey: {}}
	in.Metadata = map[string]string{MetaSessionKey: "agent:alice:main"}
	if err := mb.PublishExternal(context.Background(), in, keys); err != nil {
		t.Fatal(err)
	}
	if got, _ := consume(t, mb); got.SessionKey != "agent:alice:main" {
		t.Errorf("SessionKey = %q, want the declared one", got.SessionKey)
	}

	// Nothing is declared: nothing passes.
	if err := mb.PublishExternal(context.Background(), in, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := consume(t, mb); got.Metadata != nil || got.SessionKey != "" {
		t.Errorf("got %+v, want no metadata", got)
	}

	for _, name := range []string{"", "system", "cli", "subagent", "recovery", "agent_message"} {
		in.Channel = name
		if err := mb.PublishExternal(context.Background(), in, nil); !errors.Is(err, ErrReservedChannel) {
			t.Errorf("channel %q: err = %v, want ErrReservedChannel", name, err)
		}
	}
	if got, ok := consume(t, mb); ok {
		t.Errorf("published %+v on an internal channel", got)
	}
}

// inboundPublishers are the files that may call PublishInbound: Agency's own
// publishers, each of which marks its messages Internal. A message from
// outside the process goes through PublishExternal instead, which only the
// channel gate (channels/base.go) calls. Adding a file here is a security
// decision: say in the review why the message cannot come from outside.
var inboundPublishers = []string{
	"agent/ask.go",
	"agent/classifier_host.go",
	"agent/forum_host.go",
	"agent/loop_commands.go",
	"agent/loop_inbound.go",
	"agent/loop_tools.go",
	"agent/recovery.go",
	"agent/shell_host.go",
	"agent/tool_exec.go",
	"bus/external.go",
	"folderwatch/watch.go",
	"mcpserver/host.go",
	"tools/schedule/cron.go",
}

// externalPublishers are the files that may call PublishExternal.
var externalPublishers = []string{"channels/base.go"}

func TestInboundPublishers(t *testing.T) {
	var inbound, external []string
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(strings.TrimPrefix(path, ".."+string(filepath.Separator)))
		if d.IsDir() {
			if name := d.Name(); path != ".." && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "web") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") || rel == "bus/bus.go" {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(src), ".PublishInbound(") {
			inbound = append(inbound, rel)
		}
		if strings.Contains(string(src), ".PublishExternal(") {
			external = append(external, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(inbound)
	slices.Sort(external)
	if !slices.Equal(inbound, inboundPublishers) {
		t.Errorf("files calling PublishInbound:\n got %v\nwant %v\nA message from outside the process must go through the channel gate (BaseChannel.DeliverMessage).", inbound, inboundPublishers)
	}
	if !slices.Equal(external, externalPublishers) {
		t.Errorf("files calling PublishExternal:\n got %v\nwant %v", external, externalPublishers)
	}
	for _, f := range inbound {
		if strings.HasPrefix(f, "channels/") {
			t.Errorf("%s: a channel publishes through the gate, never with PublishInbound", f)
		}
	}
}

// A metadata key a channel sets without declaring it is dropped with a
// warning naming the channel and the key, once, so a channel that stops
// working for that reason says why in the log.
func TestPublishExternal_LogsDroppedKeyOnce(t *testing.T) {
	var buf bytes.Buffer
	t.Cleanup(logger.RedirectForTest(&buf))
	mb := NewMessageBus()
	defer mb.Close()

	in := InboundMessage{Channel: "slack", Content: "hi", Metadata: map[string]string{"room": "r1", "stray": "x"}}
	for range 3 {
		if err := mb.PublishExternal(context.Background(), in, map[string]struct{}{"room": {}}); err != nil {
			t.Fatal(err)
		}
		consume(t, mb)
	}
	log := buf.String()
	if n := strings.Count(log, "Inbound metadata key dropped"); n != 1 {
		t.Fatalf("dropped-key warnings = %d, want 1:\n%s", n, log)
	}
	if !strings.Contains(log, `"key":"stray"`) || !strings.Contains(log, `"channel":"slack"`) || strings.Contains(log, `"key":"room"`) {
		t.Errorf("warning does not name the channel and the dropped key:\n%s", log)
	}
}
