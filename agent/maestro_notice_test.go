/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.bison9.com/agent/toolkit"

	"go.bison9.com/agency/bus"
	"go.bison9.com/agency/routing"
	"go.bison9.com/agency/tools"
	toolsagents "go.bison9.com/agency/tools/agents"
)

// A Maestro completion notice reaches the owner's main conversation from
// async:maestro_task_run, as the turn that started the run (depth, billing
// code, origin), with its receipt; its summary goes to the chat unless it is
// silent (a notice handed over again after a restart).
func TestDeliverLateResult_MaestroNotice(t *testing.T) {
	tl, main, _ := toolsEdgeLoop(t)
	target := tools.ResultTarget{Channel: "telegram", ChatID: "c1", Agent: main.ID, Depth: 2, Billing: "proj-a", Origin: "bob"}
	stored := 0
	ctx := tools.WithResultReceipt(context.Background(), func() { stored++ })

	err := tl.al.deliverLateResult(ctx, "async:maestro_task_run", target, &toolkit.Result{ForLLM: "notice", ForUser: "Done."})
	if err != nil {
		t.Fatalf("deliverLateResult: %v", err)
	}
	if out := execEdgeNextOutbound(t, tl.msgBus); out.Channel != "telegram" || out.ChatID != "c1" || out.Content != "Done." {
		t.Errorf("chat summary = %+v", out)
	}
	in := execEdgeNextInbound(t, tl.msgBus)
	if in.SenderID != "async:maestro_task_run" || in.Content != "notice" || in.ChatID != "c1" ||
		in.SessionKey != routing.BuildAgentMainSessionKey(main.ID) ||
		in.Metadata[metadataKeyPreresolvedAgentID] != main.ID || in.Metadata[bus.MetaSpawnDepth] != "2" ||
		in.Metadata[bus.MetaOriginChannel] != "telegram" {
		t.Errorf("message to the agent = %+v", in)
	}
	if b := in.Metadata[bus.MetaBilling]; b != "proj-a" {
		t.Errorf("billing = %q, want proj-a", b)
	}
	if o := in.Metadata[bus.MetaOrigin]; o != "bob" {
		t.Errorf("origin = %q, want bob", o)
	}
	if in.OnStored == nil {
		t.Fatal("no receipt")
	}
	in.OnStored()
	if stored != 1 {
		t.Errorf("receipt called %d times, want 1", stored)
	}

	// Silent: the agent gets it, the chat does not.
	if err = tl.al.deliverLateResult(context.Background(), "async:maestro_task_run", target,
		&toolkit.Result{ForLLM: "again", ForUser: "Done.", Silent: true}); err != nil {
		t.Fatalf("deliverLateResult: %v", err)
	}
	if in = execEdgeNextInbound(t, tl.msgBus); in.Content != "again" {
		t.Errorf("message to the agent = %+v", in)
	}
	if out := execEdgeNextOutbound(t, tl.msgBus); out.Content != "execcov-marker" {
		t.Errorf("a silent notice reached the chat: %q", out.Content)
	}

	// A closed bus: the notice is not handed on, and the caller is told.
	tl.msgBus.Close()
	if err = tl.al.deliverLateResult(context.Background(), "async:maestro_task_run", target, &toolkit.Result{ForLLM: "x"}); err == nil {
		t.Error("a notice the bus refused reported no error")
	}
}

// writeTaskStatus writes a sub-agent task record in ws's tasks folder.
func writeTaskStatus(t *testing.T, ws, id, status string) {
	t.Helper()
	dir := filepath.Join(ws, "tasks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{
		"uuid": id, "name": "parent", "mode": "callback", "task": "t", "kind": "text",
		"status": status, "created_at": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+"-status.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// tasksInterrupted finds a task's record in whichever agent's folder has it:
// one spawned with agent_id is in the spawner's folder, not the worker's.
func TestTasksInterrupted_AnyAgentsFolder(t *testing.T) {
	alice := toolsagents.NewSubagentManager(toolsagents.SubagentManagerConfig{Workspace: t.TempDir(), Live: toolsagents.NewLiveSet()})
	bobWS := t.TempDir()
	bob := toolsagents.NewSubagentManager(toolsagents.SubagentManagerConfig{Workspace: bobWS, Live: toolsagents.NewLiveSet()})
	const running = "11111111-1111-4111-8111-111111111111"
	const done = "22222222-2222-4222-8222-222222222222"
	writeTaskStatus(t, bobWS, running, toolsagents.StatusRunning)
	writeTaskStatus(t, bobWS, done, toolsagents.StatusDone)

	interrupted := tasksInterrupted([]*toolsagents.SubagentManager{alice, bob})
	since := time.Now().Add(-time.Minute)
	if !interrupted(running, since) {
		t.Error("a task left running in bob's folder was not found interrupted")
	}
	if interrupted(done, since) {
		t.Error("a completed task was found interrupted")
	}
	if interrupted("33333333-3333-4333-8333-333333333333", since) {
		t.Error("a task no folder has was found interrupted")
	}
}
