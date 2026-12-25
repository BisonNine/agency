/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package gateway

import (
	"crypto/rand"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.bison9.com/agent/ctxengine/session"
	"go.bison9.com/agent/spawnllm"

	"go.bison9.com/agency/agent"
	"go.bison9.com/agency/bus"
	"go.bison9.com/agency/channels/device"
	"go.bison9.com/agency/config"
)

func countFiles(t *testing.T, root string) int {
	t.Helper()
	n := 0
	err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			n++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// openFDs counts this process's open descriptors where /proc exposes them;
// -1 elsewhere.
func openFDs() int {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return -1
	}
	return len(entries)
}

// History for a session key whose agent is not registered reads nothing: no
// session database is created and no descriptor is left open.
func TestDeviceQuerierHistoryUnknownAgent(t *testing.T) {
	base := t.TempDir()
	cfg := &config.Config{
		Agents: config.AgentsConfig{
			BaseDir: base,
			Defaults: config.AgentDefaults{
				Models:            []string{"test-model"},
				MaxTokens:         4096,
				MaxToolIterations: 10,
			},
			List: []config.AgentConfig{{ID: "alice", Name: "Alice", Default: true}},
		},
	}
	al, err := agent.NewAgentLoop(t.Context(), cfg, bus.NewMessageBus())
	if err != nil {
		t.Fatalf("NewAgentLoop: %v", err)
	}
	q := deviceAgentQuerier{al: al}

	filesBefore, fdsBefore := countFiles(t, base), openFDs()
	for range 50 {
		b := make([]byte, 6)
		if _, err := rand.Read(b); err != nil {
			t.Fatal(err)
		}
		if got := q.History("agent:" + hex.EncodeToString(b) + ":main"); got != nil {
			t.Fatalf("history for an unknown agent: %+v", got)
		}
	}
	if after := countFiles(t, base); after != filesBefore {
		t.Fatalf("files under the agents dir: %d before, %d after", filesBefore, after)
	}
	if fdsBefore >= 0 {
		if after := openFDs(); after > fdsBefore {
			t.Fatalf("open descriptors: %d before, %d after", fdsBefore, after)
		}
	}
}

// TestDeviceQuerierHistoryFilters: only user and assistant turns with text
// are returned; the default agent is the registry's.
func TestDeviceQuerierHistoryFilters(t *testing.T) {
	cfg := &config.Config{
		Agents: config.AgentsConfig{
			BaseDir:  t.TempDir(),
			Defaults: config.AgentDefaults{Models: []string{"test-model"}, MaxTokens: 4096, MaxToolIterations: 10},
			List:     []config.AgentConfig{{ID: "alice", Name: "Alice", Default: true}},
		},
	}
	al, err := agent.NewAgentLoop(t.Context(), cfg, bus.NewMessageBus())
	if err != nil {
		t.Fatalf("NewAgentLoop: %v", err)
	}
	t.Cleanup(func() { al.Close(t.Context()) })
	q := deviceAgentQuerier{al: al}
	if q.DefaultAgentID() != "alice" {
		t.Errorf("DefaultAgentID = %q", q.DefaultAgentID())
	}
	inst, ok := al.GetRegistry().GetConfigured("alice")
	if !ok {
		t.Fatal("alice not registered")
	}
	const key = "agent:alice:main"
	for _, m := range [][2]string{{"user", "hello"}, {"system", "rules"}, {"assistant", "  "}, {"assistant", "hi there"}} {
		if err := inst.Sessions.AddMessage(key, m[0], m[1]); err != nil {
			t.Fatal(err)
		}
	}
	got := q.History(key)
	if len(got) != 2 || got[0].Content != "hello" || got[1].Content != "hi there" {
		t.Fatalf("history = %+v", got)
	}
	if q.History("not-an-agent-key") != nil {
		t.Error("history for a key that names no agent")
	}
}

// History returns each message's seq, the run and sender recorded with it,
// and a user message's text without the sender line Agency recorded putting
// on it. A message without that record, a line the user typed, and paging
// are unchanged.
func TestDeviceQuerierHistoryMeta(t *testing.T) {
	cfg := &config.Config{
		Agents: config.AgentsConfig{
			BaseDir:  t.TempDir(),
			Defaults: config.AgentDefaults{Models: []string{"test-model"}, MaxTokens: 4096, MaxToolIterations: 10},
			List:     []config.AgentConfig{{ID: "alice", Name: "Alice", Default: true}},
		},
	}
	al, err := agent.NewAgentLoop(t.Context(), cfg, bus.NewMessageBus())
	if err != nil {
		t.Fatalf("NewAgentLoop: %v", err)
	}
	t.Cleanup(func() { al.Close(t.Context()) })
	inst, ok := al.GetRegistry().GetConfigured("alice")
	if !ok {
		t.Fatal("alice not registered")
	}
	store, ok := inst.Sessions.(session.MetaAdder)
	if !ok {
		t.Fatalf("session store %T keeps no metadata", inst.Sessions)
	}
	const key = "agent:alice:main"
	for _, m := range []struct {
		role, content string
		meta          map[string]string
	}{
		{"user", "[From: Bob]\nstored before", nil},
		{"user", "[From: Alice]\n[From: Bob]\ntyped", map[string]string{"run_id": "run-1", "sender": "Alice", "sender_at": "0"}},
		{"assistant", "reply", map[string]string{"run_id": "run-1"}},
		{"user", "[Private whisper from Bob] psst\n\n[From: Alice]\nlater", map[string]string{"sender": "Alice", "sender_at": "33"}},
		{"user", "[From: Bob]\nmoved", map[string]string{"sender": "Alice", "sender_at": "0"}},
	} {
		if _, err := store.AddFullMessageWithMeta(key, spawnllm.Message{Role: m.role, Content: m.content}, m.meta); err != nil {
			t.Fatal(err)
		}
	}
	got := deviceAgentQuerier{al: al}.History(key)
	want := []device.DeviceHistoryMessage{
		{Role: "user", Content: "[From: Bob]\nstored before", Seq: 1},
		{Role: "user", Content: "[From: Bob]\ntyped", Seq: 2, RunID: "run-1", Sender: "Alice"},
		{Role: "assistant", Content: "reply", Seq: 3, RunID: "run-1"},
		{Role: "user", Content: "[Private whisper from Bob] psst\n\nlater", Seq: 4, Sender: "Alice"},
		{Role: "user", Content: "[From: Bob]\nmoved", Seq: 5, Sender: "Alice"},
	}
	if len(got) != len(want) {
		t.Fatalf("history = %+v", got)
	}
	for i := range want {
		got[i].Timestamp = time.Time{}
		if got[i] != want[i] {
			t.Errorf("message %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// TestDeviceInjectionsWithoutSupport: a channel without the hooks, no
// certificate and an unusable credentials file are all tolerated.
func TestDeviceInjectionsWithoutSupport(t *testing.T) {
	injectDeviceTLS(nil, nil)
	if got := adminUsername(filepath.Join(t.TempDir(), "missing.json"), config.DefaultFileMode); got != "" {
		t.Errorf("adminUsername without a file = %q", got)
	}
}
