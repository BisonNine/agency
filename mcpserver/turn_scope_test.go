/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package mcpserver

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"go.bison9.com/agent/hook"
	"go.bison9.com/agent/toolkit"

	"go.bison9.com/agency/bus"
	"go.bison9.com/agency/constants"
	"go.bison9.com/agency/tools"
)

// scopeTool records the ask chain, task, inherited billing code and origin
// it ran with (the origin on the context and in the scope); set, when
// given, is the code it changes the run's to.
type scopeTool struct {
	chain       []string
	task        string
	billing     string
	origin      string
	scopeOrigin string
	set         string
}

func (s *scopeTool) Name() string               { return "probe" }
func (s *scopeTool) Description() string        { return "records turn scope" }
func (s *scopeTool) Parameters() map[string]any { return map[string]any{} }
func (s *scopeTool) Execute(ctx context.Context, _ map[string]any) *toolkit.Result {
	s.chain = tools.AskChain(ctx)
	s.task = hook.TaskID(ctx)
	s.billing, _ = tools.Billing(ctx)
	s.origin = tools.Origin(ctx)
	scope, _ := hook.ScopeOf(ctx)
	s.scopeOrigin = scope.Origin
	if b := tools.InheritedBillingOf(ctx); b != nil && s.set != "" {
		b.Set(s.set)
	}
	return &toolkit.Result{ForLLM: "ok", ForUser: "for the chat"}
}

func dispatchScope(t *testing.T, st *SessionTokenStore, tok string, msgBus *bus.MessageBus) *scopeTool {
	t.Helper()
	return dispatchScopeTool(t, st, tok, msgBus, &scopeTool{})
}

func dispatchScopeTool(t *testing.T, st *SessionTokenStore, tok string, msgBus *bus.MessageBus, tool *scopeTool) *scopeTool {
	t.Helper()
	regs := map[string]*tools.ToolRegistry{"alice": newRegistryWith(tool)}
	if out, isErr := dispatchToolCall(context.Background(), "probe",
		map[string]any{"session_token": tok}, st, resolverFor(regs), nil, nil, msgBus, nil); isErr {
		t.Fatalf("dispatch failed: %s", out)
	}
	return tool
}

// A CLI agent's tool calls carry the ask chain and task of the turn holding
// the token, as in-process calls do (so an agent waiting in the
// exchange cannot be asked over MCP either); a later turn replaces them, and
// a token rotation keeps them.
func TestDispatch_CarriesTurnScope(t *testing.T) {
	st := newSessionTokenStore()
	st.Issue("alice", "agent:alice:main", "/ws")

	st.SetTurnScope("agent:alice:main", []string{"bob", "alice"}, "task-1", nil, nil)
	tok := st.Issue("alice", "agent:alice:main", "/ws") // rotation keeps the scope
	got := dispatchScope(t, st, tok, nil)
	if !slices.Equal(got.chain, []string{"bob", "alice"}) || got.task != "task-1" {
		t.Fatalf("scope = %v in %q, want [bob alice] in task-1", got.chain, got.task)
	}

	st.SetTurnScope("agent:alice:main", []string{"alice"}, "", nil, nil)
	got = dispatchScope(t, st, tok, nil)
	if !slices.Equal(got.chain, []string{"alice"}) || got.task != "" {
		t.Fatalf("scope after a later turn = %v in %q, want [alice] in no task", got.chain, got.task)
	}

	svc := "SST" + strings.Repeat("cd", 32)
	st.RegisterService(svc, "alice", "/ws")
	if got := dispatchScope(t, st, svc, nil); got.chain != nil {
		t.Fatalf("service token scope = %v, want none", got.chain)
	}
}

// While an asked turn is the one turn on the token, a tool's ForUser output
// is dropped rather than sent to the chat an earlier turn answered.
func TestDispatch_AskSourceNeverReachesAChat(t *testing.T) {
	st := newSessionTokenStore()
	tok := st.Issue("alice", "agent:alice:main", "/ws")
	st.BeginTurn("agent:alice:main", "telegram", "chat-1")() // an earlier chat turn
	defer st.BeginTurn("agent:alice:main", constants.AgentMessageChannel, "ask-1")()

	msgBus := bus.NewMessageBus()
	defer msgBus.Close()
	dispatchScope(t, st, tok, msgBus)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if out, ok := msgBus.SubscribeOutbound(ctx); ok {
		t.Fatalf("an asked turn's ForUser was published: %+v", out)
	}
}

// A CLI agent's tool calls are billed to the inherited code of the turn
// holding the token, and change that turn's own code; a turn billed to its
// session's code carries none.
func TestDispatch_CarriesTurnBilling(t *testing.T) {
	st := newSessionTokenStore()
	tok := st.Issue("alice", "agent:alice:main", "/ws")
	run := tools.InheritedBillingOf(tools.WithBilling(context.Background(), "acme"))
	st.SetTurnScope("agent:alice:main", nil, "", run, nil)
	got := dispatchScopeTool(t, st, tok, nil, &scopeTool{set: "acme-2"})
	if got.billing != "acme" {
		t.Fatalf("call billed %q, want acme", got.billing)
	}
	if run.Code() != "acme-2" {
		t.Errorf("the turn's code = %q, want acme-2", run.Code())
	}
	st.SetTurnScope("agent:alice:main", nil, "", nil, nil)
	if got := dispatchScope(t, st, tok, nil); got.billing != "" {
		t.Errorf("session-billed turn's call carries %q", got.billing)
	}
}

// When its turn ends the token no longer carries the turn's code; a later
// turn's code is never cleared by an earlier turn's end.
func TestEndTurnScope_Billing(t *testing.T) {
	st := newSessionTokenStore()
	tok := st.Issue("alice", "agent:alice:main", "/ws")
	first := tools.InheritedBillingOf(tools.WithBilling(context.Background(), "acme"))
	second := tools.InheritedBillingOf(tools.WithBilling(context.Background(), "garden"))
	st.SetTurnScope("agent:alice:main", nil, "", first, nil)
	st.SetTurnScope("agent:alice:main", nil, "", second, nil)
	st.EndTurnScope("agent:alice:main", first, nil)
	if got := dispatchScope(t, st, tok, nil); got.billing != "garden" {
		t.Fatalf("an earlier turn's end cleared the later turn's code: %q", got.billing)
	}
	st.EndTurnScope("agent:alice:main", second, nil)
	if got := dispatchScope(t, st, tok, nil); got.billing != "" {
		t.Errorf("a call after the turn ended is billed to %q", got.billing)
	}
}

// A CLI agent's tool calls have the inherited origin of the turn holding the
// token, on the context and in the scope; when its turn ends the token no
// longer carries it, an earlier turn's end never clears a later turn's
// origin, even the same one, and a turn with its agent's own origin carries
// none.
func TestDispatch_CarriesTurnOrigin(t *testing.T) {
	st := newSessionTokenStore()
	tok := st.Issue("alice", "agent:alice:main", "/ws")
	bob, carol := "bob", "carol"
	st.SetTurnScope("agent:alice:main", nil, "", nil, &bob)
	if got := dispatchScope(t, st, tok, nil); got.origin != "bob" || got.scopeOrigin != "bob" {
		t.Fatalf("call has origin %q (scope %q), want bob", got.origin, got.scopeOrigin)
	}
	st.EndTurnScope("agent:alice:main", nil, &carol)
	if got := dispatchScope(t, st, tok, nil); got.origin != "bob" {
		t.Errorf("another turn's end cleared the origin: %q", got.origin)
	}
	st.EndTurnScope("agent:alice:main", nil, &bob)
	if got := dispatchScope(t, st, tok, nil); got.origin != "" || got.scopeOrigin != "" {
		t.Errorf("a call after the turn ended has origin %q (scope %q)", got.origin, got.scopeOrigin)
	}

	// Two turns of the session with the same origin, Bob: the first's end
	// leaves the second's.
	first, second := "bob", "bob"
	st.SetTurnScope("agent:alice:main", nil, "", nil, &first)
	st.SetTurnScope("agent:alice:main", nil, "", nil, &second)
	st.EndTurnScope("agent:alice:main", nil, &first)
	if got := dispatchScope(t, st, tok, nil); got.origin != "bob" || got.scopeOrigin != "bob" {
		t.Errorf("an earlier turn's end cleared the later turn's same origin: %q (scope %q)", got.origin, got.scopeOrigin)
	}
	st.EndTurnScope("agent:alice:main", nil, &second)
	if got := dispatchScope(t, st, tok, nil); got.origin != "" {
		t.Errorf("a call after both turns ended has origin %q", got.origin)
	}
}
