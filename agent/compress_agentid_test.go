/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package agent

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"go.bison9.com/agent/accounting"
	"go.bison9.com/agent/ctxengine"
	"go.bison9.com/agent/spawnllm"

	"go.bison9.com/agency/app"
)

// capturingContextManager records the agent ID observed in ctx on the entry
// points that runAgentLoop and runLLMIteration use for compression. It lets a
// test assert that runAgentLoop attaches the agent ID to ctx before the first
// compression-capable call, which is the load-bearing detail for the missing
// agent_id= field in compression error logs.
type capturingContextManager struct {
	mu                         sync.Mutex
	addUserMsgAgentID          string
	assembleAgentID            string
	addAssistantMessageAgentID string
	toolDefTokens              int
	layers                     []ctxengine.Layer
	channel, chatID            string
}

func (c *capturingContextManager) capture(field *string, ctx context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if *field == "" {
		*field = spawnllm.AgentIDFromContext(ctx)
	}
}

func (c *capturingContextManager) AddUserMessage(ctx context.Context, _ spawnllm.Message) (int64, error) {
	c.capture(&c.addUserMsgAgentID, ctx)
	return 1, nil
}

func (c *capturingContextManager) AddAssistantMessage(ctx context.Context, _ spawnllm.Message) (int64, error) {
	c.capture(&c.addAssistantMessageAgentID, ctx)
	return 2, nil
}

func (c *capturingContextManager) AddToolCallMessage(_ context.Context, _ spawnllm.Message) (int64, error) {
	return 3, nil
}

func (c *capturingContextManager) AddToolResult(_ context.Context, _ spawnllm.Message) (int64, error) {
	return 4, nil
}

func (c *capturingContextManager) Assemble(ctx context.Context, req ctxengine.AssembleRequest) (ctxengine.Assembly, error) {
	c.capture(&c.assembleAgentID, ctx)
	c.mu.Lock()
	c.toolDefTokens = req.ToolDefinitionTokens
	c.layers = req.Layers
	c.channel, c.chatID = req.Channel, req.ChatID
	c.mu.Unlock()
	return ctxengine.Assembly{Messages: []spawnllm.Message{{Role: "user", Content: "hi"}}}, nil
}
func (c *capturingContextManager) ObserveUsage(_, _ int)                             {}
func (c *capturingContextManager) SetContextWindow(int) error                        { return nil }
func (c *capturingContextManager) Compact(_ context.Context) error                   { return nil }
func (c *capturingContextManager) CompactIfDue(_ context.Context) (bool, error)      { return false, nil }
func (c *capturingContextManager) LastCompactionReport() *ctxengine.CompactionReport { return nil }
func (c *capturingContextManager) RenderedSummary() string                           { return "" }
func (c *capturingContextManager) ForceCompress(_ context.Context) error             { return nil }
func (c *capturingContextManager) Stats() ctxengine.ContextStats                     { return ctxengine.ContextStats{} }
func (c *capturingContextManager) Reset(_ context.Context) error                     { return nil }
func (c *capturingContextManager) Close(_ context.Context) error                     { return nil }

// finalLLMProvider is a provider that returns a normal terminal response so
// runLLMIteration exits its loop cleanly without invoking tools.
type finalLLMProvider struct {
	seenAgentID atomic.Value
}

func (p *finalLLMProvider) Chat(
	ctx context.Context, _ accounting.Identity,
	_ []spawnllm.Message,
	_ []spawnllm.ToolDefinition,
	_ string,
	_ map[string]any,
) (*spawnllm.LLMResponse, error) {
	if id := spawnllm.AgentIDFromContext(ctx); id != "" {
		p.seenAgentID.Store(id)
	}
	return &spawnllm.LLMResponse{
		Content:   "ok",
		Normal:    true,
		ToolCalls: []spawnllm.ToolCall{},
	}, nil
}

func (p *finalLLMProvider) GetDefaultModel() string { return "test-final" }

// TestRunAgentLoop_PropagatesAgentIDForCompression verifies that runAgentLoop
// attaches the agent ID to ctx before reaching any compression-capable entry
// point. Assemble and AddUserMessage (which holds the in-loop triggerCheck
// path) must both see agent_id when the loop runs, otherwise compression error
// logs lose the agent attribution the operator saw.
func TestRunAgentLoop_PropagatesAgentIDForCompression(t *testing.T) {
	al := newTestAgentLoop(t).al

	agent := al.registry.Default()
	if agent == nil {
		t.Fatal("no default agent")
	}
	setTestProvider(agent, &finalLLMProvider{})

	sessionKey := "agentid-propagation"

	// Inject a capturing context manager directly into the cache. The fast
	// path in getContextManager picks this up instead of constructing a real
	// ctxengine.ContextManager, so we can observe ctx at each entry point
	// without depending on real compression heuristics firing.
	stub := &capturingContextManager{}
	entry := &cmEntry{
		cm:         stub,
		sessionKey: sessionKey,
	}
	entry.touch()
	entry.refcount.Store(0)
	al.contextManagers.Store(agent.ID+":"+sessionKey, entry)

	opts := processOptions{
		SessionKey:   sessionKey,
		Channel:      "cli",
		ChatID:       "direct",
		UserMessage:  "hello",
		SendResponse: false,
	}

	if _, err := al.runAgentLoop(context.Background(), agent, opts); err != nil {
		t.Fatalf("runAgentLoop: %v", err)
	}

	checks := []struct {
		name string
		got  string
	}{
		{"AddUserMessage (triggerCheck path)", stub.addUserMsgAgentID},
		{"Assemble", stub.assembleAgentID},
	}
	for _, c := range checks {
		if c.got != agent.ID {
			t.Errorf("%s observed agent_id=%q, want %q", c.name, c.got, agent.ID)
		}
	}

	// The dispatch carries the system-prompt layers (static, dynamic, then the
	// session token behind the summary) and the conversation the compaction
	// reporter should answer on.
	if stub.channel != "cli" || stub.chatID != "direct" {
		t.Errorf("Assemble saw channel %q/%q, want cli/direct", stub.channel, stub.chatID)
	}
	names := make([]string, 0, len(stub.layers))
	for _, l := range stub.layers {
		names = append(names, l.Name)
	}
	if strings.Join(names, ",") != "static,dynamic,session_token" {
		t.Errorf("Assemble saw layers %v, want static,dynamic,session_token", names)
	}
	if !stub.layers[2].AfterSummary || stub.layers[2].Text != "" {
		t.Errorf("token layer = %+v; want AfterSummary with no text (no issuer wired)", stub.layers[2])
	}
	if !strings.Contains(stub.layers[0].Text, "# "+app.ShortName()) || !strings.Contains(stub.layers[1].Text, "Channel: cli") {
		t.Errorf("layers carry the wrong prompt: static=%.40q dynamic=%.60q", stub.layers[0].Text, stub.layers[1].Text)
	}

	// The LLM call itself should also see the agent ID — this is the original
	// runLLMIteration wrap, kept for safety. It should agree with the
	// runAgentLoop-level wrap.
	if got, ok := testProvider(agent).(*finalLLMProvider).seenAgentID.Load().(string); !ok || got != agent.ID {
		t.Errorf("Chat observed agent_id=%q, want %q", got, agent.ID)
	}
}
