/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package mcpserver

import (
	"context"
	"strings"
	"testing"

	"go.bison9.com/agent/toolkit"

	"go.bison9.com/agency/internal/tokenhash"
	"go.bison9.com/agency/tools"
)

// --- SessionTokenStore unit tests ---

// TestSyncServiceTokens_HashedValuesResolveByPlaintext is the shape the gateway
// actually syncs: servicetoken.Load hands over hashes, the client presents the
// token. The hash string itself must not authenticate.
func TestSyncServiceTokens_HashedValuesResolveByPlaintext(t *testing.T) {
	s := newSessionTokenStore()
	plain := "SST" + strings.Repeat("ab", 32)
	hashed := tokenhash.Hash(plain)

	s.SyncServiceTokens(map[string]string{"alice": hashed}, func(string) string { return "/ws/sessions" })

	rec, ok := s.Resolve(plain)
	if !ok || rec.agentID != "alice" {
		t.Fatalf("Resolve(plaintext) = (%+v,%v), want alice's service record", rec, ok)
	}
	if _, ok := s.Resolve(hashed); ok {
		t.Error("presenting the stored hash must not authenticate")
	}

	// Revocation by re-sync still works on the hashed key.
	s.SyncServiceTokens(map[string]string{}, func(string) string { return "/ws/sessions" })
	if _, ok := s.Resolve(plain); ok {
		t.Error("service token should be revoked after removal from the set")
	}
}

// TestRegisterService_BindsMainSession verifies that a service token drives the
// agent's MAIN session, so an external integration reads and writes the same
// conversation, tools, and memory as every other channel. One agent, one
// session — isolation is achieved with a separate agent, not a separate door.
func TestRegisterService_BindsMainSession(t *testing.T) {
	s := newSessionTokenStore()

	s.RegisterService("SSTservice", "alice", "/ws/alice/sessions")

	rec, ok := s.Resolve("SSTservice")
	if !ok {
		t.Fatal("service token did not resolve")
	}
	if rec.agentID != "alice" {
		t.Errorf("agentID = %q, want alice", rec.agentID)
	}
	if rec.sessionKey != "agent:alice:main" {
		t.Errorf("sessionKey = %q, want agent:alice:main", rec.sessionKey)
	}
}

// TestServiceAndConversationTokensCoexist is the security-critical property of
// binding a service token to the main session: the two credentials name one
// session but stay distinct. Issuing the conversation token must not hand back
// the long-lived service token (which would print a standing bearer secret into
// the agent's system prompt), and neither may revoke the other.
func TestServiceAndConversationTokensCoexist(t *testing.T) {
	s := newSessionTokenStore()

	s.RegisterService("SSTservice", "alice", "/ws/alice/sessions")
	convTok := s.Issue("alice", "agent:alice:main", "/ws/alice/sessions")

	if convTok == "SSTservice" {
		t.Fatal("Issue returned the long-lived service token; it would leak into the system prompt")
	}
	if convTok == "" {
		t.Fatal("no conversation token issued for the main session")
	}
	if _, ok := s.Resolve("SSTservice"); !ok {
		t.Error("service token was revoked by conversation-token issuance")
	}
	if _, ok := s.Resolve(convTok); !ok {
		t.Error("conversation token did not resolve")
	}

	// Both must land on the same session: one agent, one conversation.
	svc, _ := s.Resolve("SSTservice")
	conv, _ := s.Resolve(convTok)
	if svc.sessionKey != conv.sessionKey {
		t.Errorf("service session %q != conversation session %q", svc.sessionKey, conv.sessionKey)
	}

	// Rotation of the conversation token leaves the service token alone.
	convTok2 := s.Issue("alice", "agent:alice:main", "/ws/alice/sessions")
	if _, ok := s.Resolve("SSTservice"); !ok {
		t.Error("service token was disturbed by conversation-token rotation")
	}
	if _, ok := s.Resolve(convTok2); !ok {
		t.Error("rotated conversation token did not resolve")
	}

	// Session eviction/clear revokes the conversation token only: the service
	// token is immune to eviction by construction.
	s.Revoke("agent:alice:main")
	if _, ok := s.Resolve("SSTservice"); !ok {
		t.Error("service token must survive eviction of the conversation session")
	}
}

// A service token is dropped when its agent is removed.
func TestRevokeAgentDropsServiceToken(t *testing.T) {
	s := newSessionTokenStore()
	s.RegisterService("SSTservice", "alice", "/ws/alice/sessions")

	s.RevokeAgent("alice")

	if _, ok := s.Resolve("SSTservice"); ok {
		t.Error("service token should be revoked with its agent")
	}
	// The index must be clean too: a re-registered token still resolves.
	s.RegisterService("SSTagain", "alice", "/ws/alice/sessions")
	if _, ok := s.Resolve("SSTagain"); !ok {
		t.Error("service token could not be re-registered after agent removal")
	}
}

// TestRegisterService_NotRotated confirms re-registering the service token for an
// agent replaces only its own (pinned) record.
func TestRegisterService_NotRotated(t *testing.T) {
	s := newSessionTokenStore()
	s.RegisterService("SSTone", "alice", "/ws/alice/sessions")
	s.RegisterService("SSTtwo", "alice", "/ws/alice/sessions")

	if _, ok := s.Resolve("SSTone"); ok {
		t.Error("old service token should be replaced on re-register")
	}
	rec, ok := s.Resolve("SSTtwo")
	if !ok || rec.sessionKey != "agent:alice:main" {
		t.Errorf("new service token missing or wrong session: %+v ok=%v", rec, ok)
	}
}

// TestSyncServiceTokens_Reconciles verifies live reconciliation: agents in the
// new set are registered, agents dropped from it are revoked, and conversation
// tokens are left untouched.
func TestSyncServiceTokens_Reconciles(t *testing.T) {
	s := newSessionTokenStore()
	arch := func(string) string { return "/ws/sessions" }

	// A live conversation token must survive a service-token sync.
	convTok := s.Issue("alice", "agent:alice:main", "/ws/alice/sessions")

	s.SyncServiceTokens(map[string]string{"alice": "SSTalice", "bob": "SSTbob"}, arch)
	if _, ok := s.Resolve("SSTalice"); !ok {
		t.Error("alice service token not registered")
	}
	if _, ok := s.Resolve("SSTbob"); !ok {
		t.Error("bob service token not registered")
	}

	// Re-sync without bob → bob revoked, alice rotated, conversation untouched.
	s.SyncServiceTokens(map[string]string{"alice": "SSTalice2"}, arch)
	if _, ok := s.Resolve("SSTbob"); ok {
		t.Error("bob service token should be revoked after removal from the set")
	}
	if _, ok := s.Resolve("SSTalice"); ok {
		t.Error("old alice service token should be replaced")
	}
	if _, ok := s.Resolve("SSTalice2"); !ok {
		t.Error("new alice service token should resolve")
	}
	if _, ok := s.Resolve(convTok); !ok {
		t.Error("conversation token must not be disturbed by service-token sync")
	}

	// Unknown agent (archiveDir "") is skipped, not registered.
	s.SyncServiceTokens(map[string]string{"ghost": "SSTghost"}, func(string) string { return "" })
	if _, ok := s.Resolve("SSTghost"); ok {
		t.Error("unknown agent service token should be skipped")
	}
}

func TestSessionTokenStore_IssueProducesUniqueSSTTokens(t *testing.T) {
	s := newSessionTokenStore()

	tok1 := s.Issue("alice", "agent:alice:main", "/ws/alice/sessions")
	tok2 := s.Issue("bob", "agent:bob:main", "/ws/bob/sessions")

	if tok1 == "" {
		t.Fatal("expected non-empty token for alice")
	}
	if tok2 == "" {
		t.Fatal("expected non-empty token for bob")
	}
	if tok1 == tok2 {
		t.Errorf("expected unique tokens, both equal: %s", tok1)
	}
	if !strings.HasPrefix(tok1, sessionTokenPrefix) {
		t.Errorf("token %q must start with %q", tok1, sessionTokenPrefix)
	}
	if !strings.HasPrefix(tok2, sessionTokenPrefix) {
		t.Errorf("token %q must start with %q", tok2, sessionTokenPrefix)
	}
	// Prefix (3 chars) + 64 hex chars = 67 total
	if len(tok1) != len(sessionTokenPrefix)+64 {
		t.Errorf("token %q: expected length %d, got %d", tok1, len(sessionTokenPrefix)+64, len(tok1))
	}
}

func TestSessionTokenStore_ReissueRotatesToken(t *testing.T) {
	s := newSessionTokenStore()

	tok1 := s.Issue("alice", "agent:alice:main", "/ws/alice/sessions")
	tok2 := s.Issue("alice", "agent:alice:main", "/ws/alice/sessions")

	if tok1 == tok2 {
		t.Errorf("re-issue should produce a different token, both: %s", tok1)
	}

	// Old token must no longer resolve.
	if _, ok := s.Resolve(tok1); ok {
		t.Error("old token should not resolve after re-issue")
	}

	// New token must resolve.
	rec, ok := s.Resolve(tok2)
	if !ok {
		t.Fatal("new token should resolve")
	}
	if rec.agentID != "alice" || rec.sessionKey != "agent:alice:main" {
		t.Errorf("unexpected record: %+v", rec)
	}
}

func TestSessionTokenStore_ResolveReturnsCorrectRecord(t *testing.T) {
	s := newSessionTokenStore()

	tok := s.Issue("alice", "agent:alice:main", "/archive/alice")

	rec, ok := s.Resolve(tok)
	if !ok {
		t.Fatal("expected resolve to succeed")
	}
	if rec.agentID != "alice" {
		t.Errorf("expected agentID=alice, got %q", rec.agentID)
	}
	if rec.sessionKey != "agent:alice:main" {
		t.Errorf("expected sessionKey=agent:alice:main, got %q", rec.sessionKey)
	}
	if rec.archiveDir != "/archive/alice" {
		t.Errorf("expected archiveDir=/archive/alice, got %q", rec.archiveDir)
	}
}

func TestSessionTokenStore_ResolveUnknownReturnsFalse(t *testing.T) {
	s := newSessionTokenStore()

	if _, ok := s.Resolve("SSTnotarealtoken"); ok {
		t.Error("unknown token should not resolve")
	}
	if _, ok := s.Resolve(""); ok {
		t.Error("empty token should not resolve")
	}
}

func TestSessionTokenStore_RevokeRemovesToken(t *testing.T) {
	s := newSessionTokenStore()

	tok := s.Issue("alice", "agent:alice:main", "/ws/alice/sessions")

	s.Revoke("agent:alice:main")

	if _, ok := s.Resolve(tok); ok {
		t.Error("token should not resolve after Revoke")
	}
}

func TestSessionTokenStore_RevokeNonexistentIsNoop(t *testing.T) {
	s := newSessionTokenStore()
	// Should not panic or error.
	s.Revoke("no-such-session")
}

func TestSessionTokenStore_RevokeAgentRemovesAllTokensForAgent(t *testing.T) {
	s := newSessionTokenStore()

	aliceTok1 := s.Issue("alice", "agent:alice:main", "/ws/alice/sessions")
	aliceTok2 := s.Issue("alice", "agent:alice:secondary", "/ws/alice/sessions")
	bobTok := s.Issue("bob", "agent:bob:main", "/ws/bob/sessions")

	s.RevokeAgent("alice")

	if _, ok := s.Resolve(aliceTok1); ok {
		t.Error("alice token 1 should not resolve after RevokeAgent")
	}
	if _, ok := s.Resolve(aliceTok2); ok {
		t.Error("alice token 2 should not resolve after RevokeAgent")
	}
	if _, ok := s.Resolve(bobTok); !ok {
		t.Error("bob token should still resolve after alice's RevokeAgent")
	}
}

func TestRegister_PrespecifiedToken(t *testing.T) {
	s := newSessionTokenStore()

	token := sessionTokenPrefix + strings.Repeat("a", 64)

	s.Register(token, "agent1", "sess1", "/tmp/archive")

	rec, ok := s.Resolve(token)
	if !ok {
		t.Fatal("expected registered token to resolve")
	}
	if rec.agentID != "agent1" {
		t.Errorf("expected agentID=agent1, got %q", rec.agentID)
	}
	if rec.sessionKey != "sess1" {
		t.Errorf("expected sessionKey=sess1, got %q", rec.sessionKey)
	}
	if rec.archiveDir != "/tmp/archive" {
		t.Errorf("expected archiveDir=/tmp/archive, got %q", rec.archiveDir)
	}
	if !rec.pinned {
		t.Error("expected pinned=true on registered token")
	}

	// Register a different token for the same session key — old token must be gone.
	token2 := sessionTokenPrefix + strings.Repeat("b", 64)
	s.Register(token2, "agent1", "sess1", "/tmp/archive")

	if _, still := s.Resolve(token); still {
		t.Error("old token should not resolve after re-registration for same session key")
	}

	rec2, ok := s.Resolve(token2)
	if !ok {
		t.Fatal("new token should resolve after re-registration")
	}
	if rec2.agentID != "agent1" || rec2.sessionKey != "sess1" {
		t.Errorf("unexpected record after re-registration: %+v", rec2)
	}
}

func TestIssue_PreservesTestToken(t *testing.T) {
	s := newSessionTokenStore()

	testTok := sessionTokenPrefix + strings.Repeat("c", 64)
	s.Register(testTok, "agent1", "sess1", "/tmp/archive")

	// Issue() for the same session key must NOT revoke the test token.
	returned := s.Issue("agent1", "sess1", "/tmp/archive")

	if returned != testTok {
		t.Errorf("Issue() should return the existing test token, got %q", returned)
	}

	rec, ok := s.Resolve(testTok)
	if !ok {
		t.Fatal("test token must still resolve after Issue() for the same session key")
	}
	if !rec.pinned {
		t.Error("pinned flag must be preserved")
	}
}

func TestIssue_RotatesNormalToken(t *testing.T) {
	s := newSessionTokenStore()

	// Issue a normal token first.
	first := s.Issue("agent1", "sess2", "/tmp/archive")
	if first == "" {
		t.Fatal("expected non-empty token")
	}

	// Issue again for the same session key — must rotate.
	second := s.Issue("agent1", "sess2", "/tmp/archive")
	if second == first {
		t.Error("Issue() should generate a new token for a normal session")
	}
	if _, ok := s.Resolve(first); ok {
		t.Error("old normal token must not resolve after rotation")
	}
	if _, ok := s.Resolve(second); !ok {
		t.Error("new token must resolve after rotation")
	}
}

// TestIssue_TurnChatSurvivesReissue: the running turn's chat is kept per
// session, not per token, so a call with a token rotated mid-turn still sends
// to that turn's chat.
func TestIssue_TurnChatSurvivesReissue(t *testing.T) {
	s := newSessionTokenStore()
	s.Issue("agent1", "sess3", "/tmp/archive")
	defer s.BeginTurn("sess3", "telegram", "chat-42")()

	// Rotate the token (e.g. on a context-manager rebuild).
	second := s.Issue("agent1", "sess3", "/tmp/archive")

	rec, ok := s.Resolve(second)
	if !ok {
		t.Fatal("rotated token must resolve")
	}
	if rc, ok := s.ReplyChat(rec); !ok || rc.Channel != "telegram" || rc.ChatID != "chat-42" {
		t.Fatalf("turn chat after reissue = %+v %v, want telegram/chat-42", rc, ok)
	}
}

// --- dispatchToolCall session token tests ---

// sessionToolMock is a mock tool that captures the context passed to Execute
// and implements SessionScoped so dispatchToolCall injects the session key.
type sessionToolMock struct {
	mockTool
	capturedCtx context.Context
}

func (m *sessionToolMock) Execute(ctx context.Context, args map[string]any) *toolkit.Result {
	m.capturedCtx = ctx
	m.calls++
	m.gotArg = args
	return m.result
}

func (m *sessionToolMock) IsSessionScoped() bool { return true }

func TestDispatch_SessionScopedToolValidToken(t *testing.T) {
	st := newSessionTokenStore()
	sessTok := st.Issue("alice", "agent:alice:main", "/ws/alice/sessions")

	sessionTool := &sessionToolMock{
		name:   "get_session_messages",
		params: map[string]any{},
		result: toolkit.NewResult("messages"),
	}
	reg := newRegistryWith(sessionTool)
	regs := map[string]*tools.ToolRegistry{"alice": reg}

	out, isErr := dispatchToolCall(context.Background(), "get_session_messages",
		map[string]any{
			"session_token": sessTok,
			"seq":           float64(1),
		},
		st, resolverFor(regs), nil, nil, nil, nil)
	if isErr {
		t.Fatalf("expected success, got error: %s", out)
	}
	if sessionTool.calls != 1 {
		t.Fatalf("expected tool to be called once, got %d", sessionTool.calls)
	}

	// session_token must be stripped from args before reaching the tool.
	if _, present := sessionTool.gotArg["session_token"]; present {
		t.Error("session_token leaked through to the tool's args")
	}

	// The tool's execution context must carry the session key.
	if got := toolkit.SessionKey(sessionTool.capturedCtx); got != "agent:alice:main" {
		t.Errorf("expected session key %q in ctx, got %q", "agent:alice:main", got)
	}
}

func TestDispatch_SessionScopedToolMissingToken(t *testing.T) {
	st := newSessionTokenStore()

	sessionTool := &sessionToolMock{
		name:   "get_session_messages",
		params: map[string]any{},
		result: toolkit.NewResult("messages"),
	}
	reg := newRegistryWith(sessionTool)
	regs := map[string]*tools.ToolRegistry{"alice": reg}

	// Missing session_token — dispatch must reject.
	out, isErr := dispatchToolCall(context.Background(), "get_session_messages",
		map[string]any{},
		st, resolverFor(regs), nil, nil, nil, nil)
	if !isErr {
		t.Fatalf("expected rejection for missing session_token, got: %s", out)
	}
	if out != invalidTokenMessage {
		t.Errorf("expected %q, got: %s", invalidTokenMessage, out)
	}
	if sessionTool.calls != 0 {
		t.Errorf("tool must not execute when session_token is missing, calls=%d", sessionTool.calls)
	}
}

func TestDispatch_SessionScopedToolInvalidToken(t *testing.T) {
	st := newSessionTokenStore()

	sessionTool := &sessionToolMock{
		name:   "get_session_messages",
		params: map[string]any{},
		result: toolkit.NewResult("messages"),
	}
	reg := newRegistryWith(sessionTool)
	regs := map[string]*tools.ToolRegistry{"alice": reg}

	bogus := sessionTokenPrefix + strings.Repeat("a", 64)
	out, isErr := dispatchToolCall(context.Background(), "get_session_messages",
		map[string]any{"session_token": bogus},
		st, resolverFor(regs), nil, nil, nil, nil)
	if !isErr {
		t.Fatalf("expected rejection for invalid session_token, got: %s", out)
	}
	if out != invalidTokenMessage {
		t.Errorf("expected %q, got: %s", invalidTokenMessage, out)
	}
}

// TestDispatch_SessionTokenRoutesToCorrectAgent confirms that the session_token
// alone correctly identifies and dispatches to the owning agent's registry.
func TestDispatch_SessionTokenRoutesToCorrectAgent(t *testing.T) {
	st := newSessionTokenStore()
	bobSessTok := st.Issue("bob", "agent:bob:main", "/ws/bob/sessions")
	aliceSessTok := st.Issue("alice", "agent:alice:main", "/ws/alice/sessions")

	aliceTool := &sessionToolMock{
		name:   "get_session_messages",
		params: map[string]any{},
		result: toolkit.NewResult("alice-messages"),
	}
	bobTool := &sessionToolMock{
		name:   "get_session_messages",
		params: map[string]any{},
		result: toolkit.NewResult("bob-messages"),
	}
	regs := map[string]*tools.ToolRegistry{
		"alice": newRegistryWith(aliceTool),
		"bob":   newRegistryWith(bobTool),
	}

	// Bob's token dispatches to bob's registry.
	out, isErr := dispatchToolCall(context.Background(), "get_session_messages",
		map[string]any{"session_token": bobSessTok},
		st, resolverFor(regs), nil, nil, nil, nil)
	if isErr {
		t.Fatalf("expected success for bob, got: %s", out)
	}
	if bobTool.calls != 1 || aliceTool.calls != 0 {
		t.Errorf("expected bob's registry, got alice=%d bob=%d", aliceTool.calls, bobTool.calls)
	}
	if got := toolkit.SessionKey(bobTool.capturedCtx); got != "agent:bob:main" {
		t.Errorf("expected bob's session key in ctx, got %q", got)
	}

	// Alice's token dispatches to alice's registry.
	out, isErr = dispatchToolCall(context.Background(), "get_session_messages",
		map[string]any{"session_token": aliceSessTok},
		st, resolverFor(regs), nil, nil, nil, nil)
	if isErr {
		t.Fatalf("expected success for alice, got: %s", out)
	}
	if aliceTool.calls != 1 {
		t.Errorf("alice's registry was not called, calls=%d", aliceTool.calls)
	}
}

// TestDispatch_SessionScopedInterfaceInjectsKey verifies that dispatchToolCall
// injects the session key for every tool that implements toolkit.SessionScoped,
// regardless of the tool name. This replaces the old hardcoded name check.
func TestDispatch_SessionScopedInterfaceInjectsKey(t *testing.T) {
	st := newSessionTokenStore()
	tok := st.Issue("alice", "agent:alice:main", "/ws/alice/sessions")

	// Use all four real session tool names to confirm interface dispatch works.
	toolNames := []string{
		"get_session_messages",
		"search_session_messages",
		"compact_session",
		"get_session_info",
	}

	for _, name := range toolNames {
		t.Run(name, func(t *testing.T) {
			tool := &sessionToolMock{
				name:   name,
				params: map[string]any{},
				result: toolkit.NewResult("ok"),
			}
			reg := newRegistryWith(tool)
			regs := map[string]*tools.ToolRegistry{"alice": reg}

			out, isErr := dispatchToolCall(context.Background(), name,
				map[string]any{"session_token": tok},
				st, resolverFor(regs), nil, nil, nil, nil)
			if isErr {
				t.Fatalf("expected success, got error: %s", out)
			}
			if tool.calls != 1 {
				t.Fatalf("expected tool to be called once, got %d", tool.calls)
			}
			if got := toolkit.SessionKey(tool.capturedCtx); got != "agent:alice:main" {
				t.Errorf("%s: expected session key %q in ctx, got %q", name, "agent:alice:main", got)
			}
		})
	}
}

// TestDispatch_NonSessionScopedToolDoesNotGetSessionKey verifies that a tool
// that does not implement toolkit.SessionScoped does NOT get a session key
// injected into its execution context, even though it receives a valid token.
func TestDispatch_NonSessionScopedToolDoesNotGetSessionKey(t *testing.T) {
	st := newSessionTokenStore()
	tok := st.Issue("alice", "agent:alice:main", "/ws/alice/sessions")

	// nonScopedCaptureMock captures ctx but does NOT implement SessionScoped.
	tool := &nonScopedCaptureMock{
		name:   "read_file",
		params: map[string]any{},
		result: toolkit.NewResult("content"),
	}
	reg := newRegistryWith(tool)
	regs := map[string]*tools.ToolRegistry{"alice": reg}

	out, isErr := dispatchToolCall(context.Background(), "read_file",
		map[string]any{"session_token": tok, "path": "x"},
		st, resolverFor(regs), nil, nil, nil, nil)
	if isErr {
		t.Fatalf("expected success, got error: %s", out)
	}
	if tool.calls != 1 {
		t.Fatalf("expected tool to be called once, got %d", tool.calls)
	}
	if got := toolkit.SessionKey(tool.capturedCtx); got != "" {
		t.Errorf("non-session-scoped tool must not receive session key, got %q", got)
	}
}

// nonScopedCaptureMock is a context-capturing mock that does NOT implement SessionScoped.
type nonScopedCaptureMock struct {
	mockTool
	capturedCtx context.Context
}

func (m *nonScopedCaptureMock) Execute(ctx context.Context, args map[string]any) *toolkit.Result {
	m.capturedCtx = ctx
	m.calls++
	m.gotArg = args
	return m.result
}

// TestDispatch_AllToolsRequireSessionToken confirms that even non-session-scoped
// tools now require a valid session_token for dispatch.
func TestDispatch_AllToolsRequireSessionToken(t *testing.T) {
	st := newSessionTokenStore()
	tok := st.Issue("alice", "test:alice:main", "/tmp/archive/alice")

	rf := &mockTool{name: "read_file", params: map[string]any{}, result: toolkit.NewResult("content")}
	reg := newRegistryWith(rf)
	regs := map[string]*tools.ToolRegistry{"alice": reg}

	// With valid session_token — must succeed.
	out, isErr := dispatchToolCall(context.Background(), "read_file",
		map[string]any{"session_token": tok, "path": "file.txt"},
		st, resolverFor(regs), nil, nil, nil, nil)
	if isErr {
		t.Fatalf("expected success with valid session_token, got error: %s", out)
	}
	if rf.calls != 1 {
		t.Errorf("expected read_file to be called once, got %d", rf.calls)
	}

	// Without session_token — must be rejected.
	out, isErr = dispatchToolCall(context.Background(), "read_file",
		map[string]any{"path": "file.txt"},
		st, resolverFor(regs), nil, nil, nil, nil)
	if !isErr {
		t.Fatalf("expected rejection without session_token, got success: %s", out)
	}
	if out != invalidTokenMessage {
		t.Errorf("expected %q, got: %s", invalidTokenMessage, out)
	}
	if rf.calls != 1 {
		t.Errorf("tool must not execute on missing token, calls=%d", rf.calls)
	}
}

// Conversation tokens live in the SDK's mcphost.Store under the agent and
// session they name; rotation revokes the old one there too.
func TestSessionTokenStore_HeldByMCPHostStore(t *testing.T) {
	st := NewSessionTokenStore()
	first := st.Issue("alice", "agent:alice:main", "/tmp/a")
	g, _, ok := st.sessions.Resolve(first)
	if !ok || g.Scope.AgentID != "alice" || g.Scope.Session != "agent:alice:main" {
		t.Fatalf("grant = %+v, %v; want alice's main session", g, ok)
	}
	second := st.Issue("alice", "agent:alice:main", "/tmp/a")
	if _, _, ok := st.sessions.Resolve(first); ok {
		t.Error("the rotated token still resolves in the mcphost store")
	}
	if _, _, ok := st.sessions.Resolve(second); !ok {
		t.Error("the new token does not resolve in the mcphost store")
	}
}

// Registering a token that already stands for another session rebinds it to
// the new one, as the map the store replaced did.
func TestRegister_RebindsATokenToAnotherSession(t *testing.T) {
	st := NewSessionTokenStore()
	const tok = "SST-fixed"
	st.Register(tok, "alice", "test-session", "/tmp/a")
	st.Register(tok, "bob", "other-session", "/tmp/b")
	rec, ok := st.Resolve(tok)
	if !ok || rec.agentID != "bob" || rec.sessionKey != "other-session" {
		t.Fatalf("Resolve = %+v, %v; want bob's other-session", rec, ok)
	}
}
