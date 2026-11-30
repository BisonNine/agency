/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package agent

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"sync"
	"testing"

	"go.bison9.com/agent/accounting"
	"go.bison9.com/agent/spawnllm"

	"go.bison9.com/agency/config"
)

// lastStepNote is the note on a turn's last step.
const lastStepNote = "[System notice] This is your last step in this turn. Do not call tools; reply now with your findings and next steps."

// sixStepNotes are the notes the requests of a six-step turn carry, one per
// step ("" for none): nothing while five or more steps remain, then the
// steps left after the current one, then the last-step note.
var sixStepNotes = []string{
	"",
	"",
	"[System notice] You have 3 tool steps left in this turn. Save any work in progress and give your reply with your findings and next steps before they run out.",
	"[System notice] You have 2 tool steps left in this turn. Save any work in progress and give your reply with your findings and next steps before they run out.",
	"[System notice] You have 1 tool step left in this turn. Save any work in progress and give your reply with your findings and next steps before it runs out.",
	lastStepNote,
}

// optsChatFunc is a scripted model that also sees the request options.
type optsChatFunc func(ctx context.Context, messages []spawnllm.Message, options map[string]any) (*spawnllm.LLMResponse, error)

func (f optsChatFunc) Chat(ctx context.Context, _ accounting.Identity, messages []spawnllm.Message, _ []spawnllm.ToolDefinition, _ string, options map[string]any) (*spawnllm.LLMResponse, error) {
	return f(ctx, messages, options)
}

func (optsChatFunc) GetDefaultModel() string { return "mock-model" }

// cliChatFunc is a scripted model that reports itself as a CLI provider.
type cliChatFunc struct{ optsChatFunc }

func (cliChatFunc) IsCLI() bool { return true }

// lowStepsRequest is one request the model was sent.
type lowStepsRequest struct {
	messages []spawnllm.Message
	options  map[string]any
}

// lowStepsTurn runs a turn of steps steps in which the model calls a tool on every
// step, and returns each request the model was sent (messages and options)
// and the stored history.
// fallback routes the turn through the fallback chain (chatCandidate) rather
// than straight to the provider; cli makes the model a CLI provider; noTools
// offers the model no tools.
func lowStepsTurn(t *testing.T, steps int, fallback, cli, noTools bool) ([]lowStepsRequest, []spawnllm.Message) {
	t.Helper()
	al := newTestAgentLoop(t).al
	agentInstance := al.registry.Default()
	if agentInstance == nil {
		t.Fatal("no default agent")
	}
	agentInstance.Tools.Register(&mockEchoTool{})
	if agentInstance.Config != nil {
		agentInstance.Config.Tools = []string{"*"}
	}
	agentInstance.MaxIterations = steps
	agentInstance.NoTools = noTools
	// The limits are the agent's own, set above, whatever model serves.
	agentInstance.modelLimits = nil
	// Both cases run on the agent's chain of one model, answered by its
	// test provider; "fallback" no longer names a separate path.
	_ = fallback

	var (
		mu       sync.Mutex
		requests []lowStepsRequest
	)
	model := optsChatFunc(func(_ context.Context, messages []spawnllm.Message, options map[string]any) (*spawnllm.LLMResponse, error) {
		mu.Lock()
		defer mu.Unlock()
		requests = append(requests, lowStepsRequest{
			messages: append([]spawnllm.Message(nil), messages...),
			options:  maps.Clone(options),
		})
		// Distinct arguments per call, so the repeated-batch guard never stops
		// the turn early.
		args := fmt.Sprintf(`{"text":"step %d"}`, len(requests))
		return &spawnllm.LLMResponse{ToolCalls: []spawnllm.ToolCall{{
			ID:       fmt.Sprintf("tc-%d", len(requests)),
			Type:     "function",
			Name:     "echo_tool",
			Function: &spawnllm.FunctionCall{Name: "echo_tool", Arguments: args},
		}}}, nil
	})
	if cli {
		setTestProvider(agentInstance, cliChatFunc{model})
	} else {
		setTestProvider(agentInstance, model)
	}

	opts := processOptions{
		SessionKey:  "low-steps",
		Channel:     "cli",
		ChatID:      "direct",
		UserMessage: "go",
	}
	cm, releaseCM := al.getContextManager(agentInstance, opts.SessionKey)
	defer releaseCM()

	messages := []spawnllm.Message{{Role: "user", Content: "go"}}
	if _, err := al.runLLMIteration(context.Background(), agentInstance, messages, opts, cm, nil); err != nil {
		t.Fatalf("runLLMIteration: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(requests) != steps {
		t.Fatalf("model called %d times, want %d", len(requests), steps)
	}
	return requests, agentInstance.Sessions.GetHistory(opts.SessionKey)
}

// lowStepsNotes are the low-steps notes a request carries.
func lowStepsNotes(req []spawnllm.Message) []string {
	var notes []string
	for _, m := range req {
		if strings.HasPrefix(m.Content, "[System notice]") {
			notes = append(notes, m.Content)
		}
	}
	return notes
}

// TestRunLLMIteration_LowStepsNotePerRequest checks, on the direct path and
// through the fallback chain, that each request carries the note for its own
// step count only, as its trailing message, and that the note never reaches
// the stored history.
func TestRunLLMIteration_LowStepsNotePerRequest(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fallback bool
	}{
		{name: "direct", fallback: false},
		{name: "fallback chain", fallback: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests, history := lowStepsTurn(t, 6, tc.fallback, false, false)
			for i, r := range requests {
				req := r.messages
				want := sixStepNotes[i]
				notes := lowStepsNotes(req)
				switch {
				case want == "" && len(notes) != 0:
					t.Errorf("request %d carries notes %q, want none", i+1, notes)
				case want != "":
					if len(notes) != 1 || notes[0] != want {
						t.Errorf("request %d carries notes %q, want exactly %q", i+1, notes, want)
					}
					if last := req[len(req)-1]; last.Role != "user" || last.Content != want {
						t.Errorf("request %d ends with %s %q, want the note as a trailing user message", i+1, last.Role, last.Content)
					}
				}
			}
			// Requests 3 to 6 are the last four steps of the turn.
			for i, want := range []string{"3 tool steps left", "2 tool steps left", "1 tool step left", "last step"} {
				msgs := requests[i+2].messages
				if got := msgs[len(msgs)-1].Content; !strings.Contains(got, want) {
					t.Errorf("request %d note = %q, want it to mention %q", i+3, got, want)
				}
			}
			for _, m := range history {
				if strings.Contains(m.Content, "[System notice]") {
					t.Errorf("stored history contains the note: %q", m.Content)
				}
			}
		})
	}
}

// TestRunLLMIteration_LowStepsNoteSingleStep checks that a turn of one step
// carries the last-step note on its first and only request.
func TestRunLLMIteration_LowStepsNoteSingleStep(t *testing.T) {
	requests, _ := lowStepsTurn(t, 1, false, false, false)
	req := requests[0].messages
	if notes := lowStepsNotes(req); len(notes) != 1 || notes[0] != lastStepNote {
		t.Fatalf("request carries notes %q, want exactly %q", notes, lastStepNote)
	}
	if last := req[len(req)-1]; last.Role != "user" || last.Content != lastStepNote {
		t.Fatalf("request ends with %s %q, want the note as a trailing user message", last.Role, last.Content)
	}
}

// TestRunLLMIteration_LowStepsNoteSkipped checks that no request carries the
// note when the model is offered no tools or runs on a CLI provider, on the
// direct path and through the fallback chain.
func TestRunLLMIteration_LowStepsNoteSkipped(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fallback bool
		cli      bool
		noTools  bool
	}{
		{name: "no tools, direct", noTools: true},
		{name: "no tools, fallback chain", fallback: true, noTools: true},
		{name: "CLI provider, direct", cli: true},
		{name: "CLI provider, fallback chain", fallback: true, cli: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests, _ := lowStepsTurn(t, 6, tc.fallback, tc.cli, tc.noTools)
			for i, r := range requests {
				if notes := lowStepsNotes(r.messages); len(notes) != 0 {
					t.Errorf("request %d carries notes %q, want none", i+1, notes)
				}
				if choice, set := r.options[spawnllm.ToolChoiceOption]; set {
					t.Errorf("request %d sets tool choice %v, want it unset", i+1, choice)
				}
			}
		})
	}
}

// TestRunLLMIteration_LastStepForbidsTools checks, on the direct path and
// through the fallback chain, that the last step's request sets tool choice
// none and every earlier request leaves it unset.
func TestRunLLMIteration_LastStepForbidsTools(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fallback bool
	}{
		{name: "direct", fallback: false},
		{name: "fallback chain", fallback: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests, _ := lowStepsTurn(t, 6, tc.fallback, false, false)
			last := len(requests) - 1
			for i, r := range requests {
				choice, set := r.options[spawnllm.ToolChoiceOption]
				if i == last {
					if choice != spawnllm.ToolChoiceNone {
						t.Errorf("last request tool choice = %v (set %v), want %q", choice, set, spawnllm.ToolChoiceNone)
					}
					continue
				}
				if set {
					t.Errorf("request %d sets tool choice %v, want it unset", i+1, choice)
				}
			}
		})
	}
}

func TestResolveRunLimits_MaxToolIterations(t *testing.T) {
	intPtr := func(v int) *int { return &v }
	tests := []struct {
		name     string
		defaults int
		agent    *config.AgentConfig
		want     int
	}{
		{name: "no agent config uses the default", defaults: 50, agent: nil, want: 50},
		{name: "unset uses the default", defaults: 50, agent: &config.AgentConfig{ID: "alice"}, want: 50},
		{name: "set overrides the default", defaults: 50, agent: &config.AgentConfig{ID: "alice", MaxToolIterations: intPtr(120)}, want: 120},
		{name: "set below the default overrides it", defaults: 50, agent: &config.AgentConfig{ID: "alice", MaxToolIterations: intPtr(5)}, want: 5},
		{name: "zero uses the default", defaults: 50, agent: &config.AgentConfig{ID: "alice", MaxToolIterations: intPtr(0)}, want: 50},
		{name: "negative uses the default", defaults: 50, agent: &config.AgentConfig{ID: "alice", MaxToolIterations: intPtr(-3)}, want: 50},
		{name: "set with no default", defaults: 0, agent: &config.AgentConfig{ID: "alice", MaxToolIterations: intPtr(7)}, want: 7},
		{name: "neither set uses the built-in fallback", defaults: 0, agent: &config.AgentConfig{ID: "alice"}, want: 20},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defaults := &config.AgentDefaults{MaxToolIterations: tt.defaults}
			got := resolveRunLimits(defaults, tt.agent, &config.Config{}, "test-model")
			if got.maxIterations != tt.want {
				t.Errorf("maxIterations = %d, want %d", got.maxIterations, tt.want)
			}
		})
	}
}
