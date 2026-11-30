/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency - Cognitive Memory
// License: MIT

package agent

import (
	"context"
	"os"
	"testing"
	"time"

	"go.bison9.com/agent/cogmem/store"
	"go.bison9.com/agent/ctxengine/memory"
	"go.bison9.com/agent/spawnllm"

	"go.bison9.com/agency/cogmemhost"
)

func openSessionStore(t *testing.T, agent *AgentInstance, key string) *store.Store {
	t.Helper()
	s, err := store.Open(store.DBPath(cogmemhost.Dir(agent.Workspace)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeT(t, s) })
	return s
}

// TestWireCognitiveMemory_GatesOnAgentFlag: only agents with cogmem on get a
// session.
func TestWireCognitiveMemory_GatesOnAgentFlag(t *testing.T) {
	al := newTestAgentLoop(t).al
	agent := al.registry.Default()
	mem := al.wireCognitiveMemory(agent, "agent:main:main")
	if mem == nil {
		t.Fatal("default agent has cognitive memory on; expected a session")
	}
	mem.Close()
	off := false
	agent.Config.Cogmem = &off
	defer func() { agent.Config.Cogmem = nil }()
	if al.wireCognitiveMemory(agent, "agent:main:main") != nil {
		t.Fatal("agent with cogmem off got a memory session")
	}
}

// TestMemorySession_BackfillsInboxFromArchiveOnce: on first open after the
// upgrade, archived messages past the watermark are copied into the inbox so
// nothing already spoken is lost to memory; a second open does not repeat it.
func TestMemorySession_BackfillsInboxFromArchiveOnce(t *testing.T) {
	al := newTestAgentLoop(t).al
	agent := al.registry.Default()
	const key = "agent:main:main"
	ctx := context.Background()

	// A store that consolidated through seq 1 before the inbox existed.
	if err := os.MkdirAll(cogmemhost.Dir(agent.Workspace), 0o755); err != nil {
		t.Fatal(err)
	}
	pre, err := store.Open(store.DBPath(cogmemhost.Dir(agent.Workspace)))
	if err != nil {
		t.Fatal(err)
	}
	if wmErr := pre.SetWatermark(ctx, pre.DB(), store.InboxStateKey, 1, 1); wmErr != nil {
		t.Fatal(wmErr)
	}
	closeT(t, pre)

	// An archive holding seqs 1..4.
	a, err := memory.Open(archiveDBPath(agent.Workspace, key))
	if err != nil {
		t.Fatal(err)
	}
	for seq, m := range []spawnllm.Message{
		{Role: "user", Content: "one"},
		{Role: "assistant", Content: "two"},
		{Role: "tool", Content: "three"},
		{Role: "user", Content: "four"},
	} {
		if err := a.Append(int64(seq+1), m, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	closeT(t, a)

	mem := al.wireCognitiveMemory(agent, key)
	if mem.Store() == nil {
		t.Fatal("store did not open")
	}
	s := openSessionStore(t, agent, key)
	rows, rangeErr := s.InboxRange(ctx, s.DB(), 0, 100)
	if rangeErr != nil {
		t.Fatal(rangeErr)
	}
	if len(rows) != 2 || rows[0].Seq != 2 || rows[1].Seq != 4 {
		t.Fatalf("backfilled inbox = %+v, want seqs 2 and 4 (past watermark 1, meaningful only)", rows)
	}
	mem.Close()

	// Second open: flag set, nothing copied again even though the inbox is empty.
	if _, err := s.DeleteInboxThrough(ctx, s.DB(), 100); err != nil {
		t.Fatal(err)
	}
	again := al.wireCognitiveMemory(agent, key)
	again.Store()
	defer again.Close()
	n, countErr := s.InboxCount(ctx, s.DB())
	if countErr != nil {
		t.Fatal(countErr)
	}
	if n != 0 {
		t.Fatalf("backfill ran twice: %d rows", n)
	}
}
