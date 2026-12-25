/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package session

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"go.bison9.com/agent/toolspec"

	"go.bison9.com/agency/internal/todolist"
)

func todoCall(session string, args map[string]any) *toolspec.ToolCall {
	return &toolspec.ToolCall{Ctx: context.Background(), Args: args, AgentID: "alice", Session: session}
}

// The tool keeps one list per conversation: written whole, read back with no
// arguments, cleared by an empty list, and never shared between sessions.
func TestTodo_WriteReadClear(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sessions")
	def := todoDefinition(dir)
	if def.Name != "todo" || !def.SessionScoped || !def.DefaultAllowed() || !def.Exclusive {
		t.Fatalf("definition = name %q, session scoped %v, default allowed %v", def.Name, def.SessionScoped, def.DefaultAllowed())
	}
	const alice, bob = "agent:alice:webui:direct:1", "agent:alice:webui:direct:2"

	res, err := def.Handler(todoCall(alice, map[string]any{}))
	if err != nil || res.IsError || res.ForLLM != "The task list is empty." {
		t.Fatalf("reading no list: %+v, %v", res, err)
	}
	res, err = def.Handler(todoCall(alice, map[string]any{"items": []any{
		map[string]any{"text": "Read the handler", "status": "done"},
		map[string]any{"text": "Change it", "status": "in_progress"},
		map[string]any{"text": "Run the tests"},
	}}))
	want := "Task list (1 of 3 done):\n1. [done] Read the handler\n2. [in progress] Change it\n3. [pending] Run the tests"
	if err != nil || res.IsError || res.ForLLM != want || !res.Silent || res.ForUser != "" {
		t.Fatalf("writing the list: %+v, %v", res, err)
	}
	if res, err = def.Handler(todoCall(alice, map[string]any{"items": nil})); err != nil || res.ForLLM != want {
		t.Fatalf("reading the list back: %q", res.ForLLM)
	}
	if res, err = def.Handler(todoCall(bob, nil)); err != nil || res.ForLLM != "The task list is empty." {
		t.Fatalf("another conversation reads the list: %q", res.ForLLM)
	}
	if res, err = def.Handler(todoCall(alice, map[string]any{"items": []any{}})); err != nil || res.IsError || res.ForLLM != "The task list is empty." {
		t.Fatalf("clearing the list: %+v", res)
	}
	if items, err := todolist.Load(dir, alice); err != nil || items != nil {
		t.Fatalf("the cleared list is still stored: %+v", items)
	}
}

// A malformed list changes nothing and says what to correct; a call with no
// conversation behind it is refused.
func TestTodo_Refusals(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sessions")
	def := todoDefinition(dir)
	const alice = "agent:alice:webui:direct:1"
	if _, err := def.Handler(todoCall(alice, map[string]any{"items": []any{map[string]any{"text": "Keep me"}}})); err != nil {
		t.Fatal(err)
	}
	res, err := def.Handler(todoCall(alice, map[string]any{"items": []any{map[string]any{"text": "x", "status": "blocked"}}}))
	if err != nil || !res.IsError || !strings.Contains(res.ForLLM, "status must be pending, in_progress or done") {
		t.Fatalf("a bad status: %+v, %v", res, err)
	}
	if res, err = def.Handler(todoCall(alice, nil)); err != nil || !strings.Contains(res.ForLLM, "Keep me") {
		t.Fatalf("a refused write changed the list: %q", res.ForLLM)
	}
	res, err = def.Handler(todoCall("", map[string]any{"items": []any{map[string]any{"text": "x"}}}))
	if err != nil || !res.IsError || res.ForLLM != todoNoSession {
		t.Fatalf("no conversation: %+v, %v", res, err)
	}
	if res, err := todoDefinition("").Handler(todoCall(alice, nil)); err != nil || !res.IsError || res.ForLLM != todoNoSession {
		t.Fatalf("no sessions directory: %+v", res)
	}
}
