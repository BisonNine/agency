/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.bison9.com/agent/spawnllm"
	"go.bison9.com/agent/toolkit"

	"go.bison9.com/agency/bus"
	"go.bison9.com/agency/routing"
	"go.bison9.com/agency/tools"
	toolsagents "go.bison9.com/agency/tools/agents"
)

// A background result goes to the agent with the receipt its task
// registered: from the call's context for an in-turn call's late result,
// from the callback's context for a supervisor delivery; none without one.
func TestResultReceipt_HandedOnWithTheResult(t *testing.T) {
	tl, main, _ := toolsEdgeLoop(t)
	al := tl.al
	var calls atomic.Int32
	receipt := func() { calls.Add(1) }
	opts := processOptions{Channel: "telegram", ChatID: "c1", SessionKey: routing.BuildAgentMainSessionKey(main.ID)}

	callCtx := tools.CallContext(context.Background(), "telegram", "c1")
	if !tools.SetResultReceipt(callCtx, receipt) {
		t.Fatal("a call context has no receipt slot")
	}
	al.asyncToolCallback(callCtx, main, opts, "agent_spawn")(context.Background(), &toolkit.Result{ForLLM: "done"})
	al.taskPointerCallback("telegram", "c1", main.ID, 0, "", "")(tools.WithResultReceipt(context.Background(), receipt), &toolkit.Result{ForLLM: "done"})
	for _, path := range []string{"in-turn call", "supervisor"} {
		in, ok := consumeInbound(t, tl.msgBus)
		if !ok || in.OnStored == nil {
			t.Fatalf("%s: result %+v carries no receipt", path, in)
		}
		in.OnStored()
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("receipt called %d times, want 2", n)
	}

	al.asyncToolCallback(tools.CallContext(context.Background(), "telegram", "c1"), main, opts, "agent_spawn")(context.Background(), &toolkit.Result{ForLLM: "done"})
	al.taskPointerCallback("telegram", "c1", main.ID, 0, "", "")(context.Background(), &toolkit.Result{ForLLM: "done"})
	for _, path := range []string{"in-turn call", "supervisor"} {
		if in, ok := consumeInbound(t, tl.msgBus); !ok || in.OnStored != nil {
			t.Fatalf("%s: result %+v carries a receipt it was not given", path, in)
		}
	}
}

// The receipt is called once the result is in the agent's conversation,
// and when the result is dropped for good; never before it is stored.
func TestProcessSystemMessage_ReceiptOnceStored(t *testing.T) {
	al := newTestAgentLoop(t).al
	agent := al.registry.Default()
	setTestProvider(agent, &sequenceProvider{
		responses: []*spawnllm.LLMResponse{{Content: "noted", FinishReason: "stop"}},
		errors:    []error{nil},
	})
	sessionKey := routing.BuildAgentMainSessionKey(agent.ID)
	var stored, inHistory int
	_, err := al.processSystemMessage(context.Background(), bus.InboundMessage{
		Channel:  "system",
		SenderID: "async:agent_spawn",
		ChatID:   "chat-1",
		Content:  "result-x",
		Metadata: map[string]string{bus.MetaOriginChannel: "telegram"},
		OnStored: func() {
			stored++
			for _, m := range agent.Sessions.GetHistory(sessionKey) {
				if strings.Contains(m.Content, "result-x") {
					inHistory++
				}
			}
		},
	}, nil)
	if err != nil {
		t.Fatalf("processSystemMessage: %v", err)
	}
	if stored != 1 || inHistory != 1 {
		t.Fatalf("receipt called %d times with the result stored %d times; want once, stored", stored, inHistory)
	}

	for _, tc := range []struct {
		name    string
		meta    map[string]string
		wantErr error
	}{
		{"internal channel", map[string]string{bus.MetaOriginChannel: "cli"}, nil},
		{"agent gone", map[string]string{bus.MetaOriginChannel: "telegram", metadataKeyPreresolvedAgentID: "bob"}, errAgentGone},
	} {
		called := 0
		_, err := al.processSystemMessage(context.Background(), bus.InboundMessage{
			Channel: "system", SenderID: "async:agent_spawn", ChatID: "chat-1", Content: "r",
			Metadata: tc.meta, OnStored: func() { called++ },
		}, nil)
		if !errors.Is(err, tc.wantErr) || called != 1 {
			t.Errorf("%s: err = %v, receipt called %d times; want %v, once", tc.name, err, called, tc.wantErr)
		}
	}
}

// Messages merged into one turn keep every receipt.
func TestMergeMessages_KeepsEveryReceipt(t *testing.T) {
	var a, b int
	merged := mergeMessages([]bus.InboundMessage{
		{Content: "one", OnStored: func() { a++ }},
		{Content: "two"},
		{Content: "three", OnStored: func() { b++ }},
	})
	if merged.OnStored == nil {
		t.Fatal("the merged message has no receipt")
	}
	merged.OnStored()
	if a != 1 || b != 1 {
		t.Fatalf("receipts called %d and %d times, want once each", a, b)
	}
	if none := mergeMessages([]bus.InboundMessage{{Content: "one"}, {Content: "two"}}); none.OnStored != nil {
		t.Fatal("merged messages without receipts have one")
	}
}

// A background result /cancel drops from the queue is dropped for good: its
// receipt is called, so a restart does not deliver it again.
func TestCancel_DroppedResultIsNotOwed(t *testing.T) {
	al, msgBus, p := newBlockingLoop(t, newTestConfig(t))
	agent := al.registry.Default()
	dir := filepath.Join(agent.Workspace, "tasks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const id = "11111111-2222-3333-4444-555555555555"
	writeRecord := func() {
		data, err := json.Marshal(map[string]any{
			"uuid": id, "name": "report", "owner_agent_id": agent.ID, "mode": "callback", "task": "t",
			"channel": "test", "chat_id": "c1", "status": "done", "awaiting_delivery": true,
			"created_at": time.Now().UTC().Format(time.RFC3339), "results_path": "tasks/" + id + "-results.json",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, id+"-status.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeRecord()

	go dispatch(al, inbound("c1", "id1", "m1"))
	p.waitStarted(t)
	al.runTaskSupervision() // the first pass delivers the owed result again
	result, ok := msgBus.ConsumeInbound(context.Background())
	if !ok || result.OnStored == nil || !strings.Contains(result.Content, id) {
		t.Fatalf("redelivered result = %+v", result)
	}
	dispatch(al, result) // queued behind the running turn
	dispatch(al, inbound("c1", "id3", "/cancel"))
	nextOutbound(t, msgBus)
	al.activeRequests.Wait()

	owed := func() bool {
		data, err := os.ReadFile(filepath.Join(dir, id+"-status.json"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(data), "awaiting_delivery")
	}
	if owed() {
		t.Fatal("the result /cancel dropped is still owed")
	}
	redelivered := 0
	toolsagents.NewSubagentManager(toolsagents.SubagentManagerConfig{Workspace: agent.Workspace, Live: toolsagents.NewLiveSet()}).
		SuperviseOnce(time.Now().Unix(), func(*toolsagents.TaskRecord) toolkit.AsyncCallback {
			return func(context.Context, *toolkit.Result) { redelivered++ }
		})
	if redelivered != 0 {
		t.Fatalf("delivered %d results after a restart", redelivered)
	}
}
