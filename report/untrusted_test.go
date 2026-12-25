/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package report

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.bison9.com/agent/modelspec"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/msgtoken"
)

const shellInputRecommendation = ". Consider the risks and whether this level of access is required."

// shellInputConfig is a small config under a fresh AGENCY_HOME: an API model
// (GPT, the default), CLI models with permission checks bypassed (Claude CLI,
// Codex CLI), one with them in place (Cursor CLI) and one disabled (Old
// Claude); Alice with no tools and Bob with shell_exec, neither of which
// accepts input from anyone but the user; an enabled MCP server "fusion"; a
// watched-folder directory; and no open channel.
func shellInputConfig(t *testing.T) (*config.Config, Environment, string) {
	t.Helper()
	home := realTempDir(t)
	t.Setenv("AGENCY_HOME", home)
	docs := filepath.Join(home, "docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.Providers = []modelspec.Provider{
		{Name: "OpenAI", Protocol: "openai-chat", BaseURL: "https://api.openai.com/v1", APIKey: "sk-test"},
		{Name: "Claude CLI", Protocol: "claude-cli", BypassRestrictions: true},
		{Name: "Codex CLI", Protocol: "codex-cli", BypassRestrictions: true},
		{Name: "Cursor CLI", Protocol: "cursor-cli"},
		{Name: "Old Claude", Protocol: "claude-cli", BypassRestrictions: true},
	}
	cfg.Models = []modelspec.Model{
		{ModelName: "GPT", Model: "gpt-5.5", Provider: "OpenAI", Enabled: true},
		{ModelName: "Claude CLI", Model: "claude-cli", Provider: "Claude CLI", Enabled: true},
		{ModelName: "Codex CLI", Model: "codex-cli", Provider: "Codex CLI", Enabled: true},
		{ModelName: "Cursor CLI", Model: "cursor-cli", Provider: "Cursor CLI", Enabled: true},
		{ModelName: "Old Claude", Model: "claude-cli", Provider: "Old Claude", Enabled: false},
	}
	cfg.Agents.Defaults.Models = []string{"GPT"}
	cfg.Agents.List = []config.AgentConfig{
		{ID: "alice", Name: "Alice", Default: true},
		{ID: "bob", Name: "Bob", Tools: []string{config.ShellExecTool}},
	}
	cfg.Tools.MCP.Servers = map[string]config.MCPServerConfig{
		"fusion": {Enabled: true, Type: "http", URL: "https://fusion.example.com/mcp"},
	}
	return cfg, fixtureEnv(home), docs
}

// shellInputItem is the Check Up item of agent name's row.
func shellInputItem(name string) string { return "Shell access with outside input (" + name + ")" }

// shellInputRowsFor returns every Check Up row (Assess) whose item belongs to
// the shell access with outside input check.
func shellInputRowsFor(t *testing.T, cfg *config.Config, env Environment) []AssessmentRow {
	t.Helper()
	var out []AssessmentRow
	for _, r := range Assess(t.Context(), cfg, env).Assessment {
		if strings.HasPrefix(r.Item, "Shell access with outside input (") {
			out = append(out, r)
		}
	}
	return out
}

// shellInputSetting returns the agent's "Shell access with outside input"
// settings row in the full report and whether it is highlighted.
func shellInputSetting(t *testing.T, cfg *config.Config, env Environment, id string) (string, bool) {
	t.Helper()
	settings := findTable(t, agentSub(t, collectAgents(t.Context(), cfg, env), id), "Settings")
	i, r := findRow(t, settings, "Shell access with outside input")
	return r[1], isHighlighted(settings, i)
}

// TestShellOutsideInput_Rows: an enabled, non-human agent that can run
// commands (shell_exec, or a CLI provider with permission checks bypassed)
// and appears to accept input from sources other than the user gets one
// unmarked Check Up row, linked to /agents, naming both; the per-agent
// setting in the full report says the same, never highlighted. Outside input
// alongside any other tool (msg_send, msg_send_file, cron_schedule,
// skill_install, unconfined file writes, delegation to a shell agent) gets
// no row.
func TestShellOutsideInput_Rows(t *testing.T) {
	shell := []string{config.ShellExecTool}
	withShell := func(tools ...string) []string { return append([]string{config.ShellExecTool}, tools...) }

	tests := []struct {
		name string
		// setup changes Alice (and the config).
		setup func(cfg *config.Config, env Environment, docs string)
		// tokenFor, when set, is the agent an integration token is issued to.
		tokenFor string
		// wantAccess and wantInputs are the parenthesised parts of Alice's
		// status; both empty means Alice gets no row.
		wantAccess, wantInputs string
		// wantSetting is Alice's per-agent setting value.
		wantSetting string
	}{
		{
			name: "shell_exec and rotating message tokens",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Tools = shell
				cfg.Agents.List[0].Message = &config.MessageConfig{WindowMinutes: 15}
			},
			wantAccess:  "shell_exec",
			wantInputs:  "rotating message tokens",
			wantSetting: "outside input: rotating message tokens; runs commands: shell_exec",
		},
		{
			name: "shell_exec and an integration token",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Tools = shell
			},
			tokenFor:    "alice",
			wantAccess:  "shell_exec",
			wantInputs:  "integration tokens (1)",
			wantSetting: "outside input: integration tokens (1); runs commands: shell_exec",
		},
		{
			name: "shell_exec and an open channel",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Tools = shell
				cfg.Channels.Telegram = []config.TelegramBotConfig{{ID: "alice", Enabled: true, Token: "tg-test", AllowFrom: []string{"*"}}}
				cfg.Bindings = []config.AgentBinding{{AgentID: "alice", Match: config.BindingMatch{Channel: "telegram-alice"}}}
			},
			wantAccess:  "shell_exec",
			wantInputs:  "open channel telegram-alice",
			wantSetting: "outside input: open channel telegram-alice; runs commands: shell_exec",
		},
		{
			name: "shell_exec and web_fetch",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Tools = withShell("web_fetch")
			},
			wantAccess:  "shell_exec",
			wantInputs:  "web_fetch",
			wantSetting: "outside input: web_fetch; runs commands: shell_exec",
		},
		{
			name: "shell_exec and web_search",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Tools = withShell("web_search")
			},
			wantAccess:  "shell_exec",
			wantInputs:  "web_search",
			wantSetting: "outside input: web_search; runs commands: shell_exec",
		},
		{
			name: "shell_exec and an MCP server",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Tools = shell
				cfg.Agents.List[0].MCPTools = []string{"fusion"}
			},
			wantAccess:  "shell_exec",
			wantInputs:  "MCP (fusion)",
			wantSetting: "outside input: MCP (fusion); runs commands: shell_exec",
		},
		{
			name: "shell_exec and Fusion",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Tools = shell
				cfg.Agents.List[0].Fusion = true
				cfg.Agents.List[0].MCPTools = []string{"nothing"}
			},
			wantAccess:  "shell_exec",
			wantInputs:  "Fusion",
			wantSetting: "outside input: Fusion; runs commands: shell_exec",
		},
		{
			name: "shell_exec and classifiers",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Tools = shell
				cfg.Agents.List[0].Classifiers = &config.AgentClassifiersConfig{Enabled: true}
			},
			wantAccess:  "shell_exec",
			wantInputs:  "classifiers",
			wantSetting: "outside input: classifiers; runs commands: shell_exec",
		},
		{
			name: "shell_exec and a watched allowed folder",
			setup: func(cfg *config.Config, _ Environment, docs string) {
				cfg.Agents.List[0].Tools = shell
				cfg.Agents.List[0].AllowedFolders = []config.AllowedFolderConfig{{Path: docs, Notify: true}}
			},
			wantAccess:  "shell_exec",
			wantInputs:  "watched allowed folder",
			wantSetting: "outside input: watched allowed folder; runs commands: shell_exec",
		},
		{
			name: "shell_exec and several inputs",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Tools = withShell("web_fetch", "web_search")
				cfg.Agents.List[0].MCPTools = []string{"fusion"}
			},
			wantAccess:  "shell_exec",
			wantInputs:  "web_fetch, web_search, MCP (fusion)",
			wantSetting: "outside input: web_fetch, web_search, MCP (fusion); runs commands: shell_exec",
		},
		{
			name: "CLI provider with permission checks bypassed, no shell_exec",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Models = []string{"Claude CLI"}
				cfg.Agents.List[0].Tools = []string{"web_fetch"}
			},
			wantAccess:  "CLI provider Claude CLI with permission checks bypassed",
			wantInputs:  "web_fetch",
			wantSetting: "outside input: web_fetch; runs commands: CLI provider Claude CLI with permission checks bypassed",
		},
		{
			name: "CLI provider with permission checks bypassed from the defaults",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.Defaults.Models = []string{"GPT", "Claude CLI"}
				cfg.Agents.List[0].Tools = []string{"web_fetch"}
			},
			wantAccess:  "CLI provider Claude CLI with permission checks bypassed",
			wantInputs:  "web_fetch",
			wantSetting: "outside input: web_fetch; runs commands: CLI provider Claude CLI with permission checks bypassed",
		},
		{
			name: "two CLI providers with permission checks bypassed",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Models = []string{"Claude CLI", "Cursor CLI", "Codex CLI"}
				cfg.Agents.List[0].Tools = []string{"web_fetch"}
			},
			wantAccess:  "CLI providers Claude CLI and Codex CLI with permission checks bypassed",
			wantInputs:  "web_fetch",
			wantSetting: "outside input: web_fetch; runs commands: CLI providers Claude CLI and Codex CLI with permission checks bypassed",
		},
		{
			name: "shell_exec and a CLI provider with permission checks bypassed",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Models = []string{"Claude CLI"}
				cfg.Agents.List[0].Tools = withShell("web_fetch")
			},
			wantAccess:  "shell_exec, plus CLI provider Claude CLI with permission checks bypassed",
			wantInputs:  "web_fetch",
			wantSetting: "outside input: web_fetch; runs commands: shell_exec, plus CLI provider Claude CLI with permission checks bypassed",
		},
		{
			name: "shell_exec and two CLI providers with permission checks bypassed",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Models = []string{"Claude CLI", "Codex CLI"}
				cfg.Agents.List[0].Tools = withShell("web_fetch")
			},
			wantAccess:  "shell_exec, plus CLI providers Claude CLI and Codex CLI with permission checks bypassed",
			wantInputs:  "web_fetch",
			wantSetting: "outside input: web_fetch; runs commands: shell_exec, plus CLI providers Claude CLI and Codex CLI with permission checks bypassed",
		},
		{
			name: "shell_exec denied by deny_tools",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Tools = withShell("web_fetch")
				cfg.Agents.List[0].DenyTools = []string{config.ShellExecTool}
			},
			wantSetting: "outside input: web_fetch; runs commands: no",
		},
		{
			name: "wildcard tools do not grant shell_exec",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Tools = []string{"*"}
			},
			wantSetting: "outside input: web_fetch, web_search; runs commands: no",
		},
		{
			name: "model with an unknown alias",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Models = []string{"No such model"}
				cfg.Agents.List[0].Tools = []string{"web_fetch"}
			},
			wantSetting: "outside input: web_fetch; runs commands: no",
		},
		{
			name: "model whose provider is missing",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Models = append(cfg.Models, modelspec.Model{ModelName: "Orphan CLI", Model: "claude-cli", Provider: "Gone CLI", Enabled: true})
				cfg.Agents.List[0].Models = []string{"Orphan CLI"}
				cfg.Agents.List[0].Tools = []string{"web_fetch"}
			},
			wantSetting: "outside input: web_fetch; runs commands: no",
		},
		{
			name: "shell_exec without outside input",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Tools = withShell("file_read_lines")
			},
			wantSetting: "outside input: none; runs commands: shell_exec",
		},
		{
			name: "CLI provider with permission checks bypassed, without outside input",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Models = []string{"Claude CLI"}
			},
			wantSetting: "outside input: none; runs commands: CLI provider Claude CLI with permission checks bypassed",
		},
		{
			name: "CLI provider with permission checks in place",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Models = []string{"Cursor CLI"}
				cfg.Agents.List[0].Tools = []string{"web_fetch"}
			},
			wantSetting: "outside input: web_fetch; runs commands: no",
		},
		{
			name: "disabled CLI model with permission checks bypassed",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Models = []string{"Old Claude", "GPT"}
				cfg.Agents.List[0].Tools = []string{"web_fetch"}
			},
			wantSetting: "outside input: web_fetch; runs commands: no",
		},
		{
			name: "outside input with msg_send, msg_send_file, cron_schedule and skill_install",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Tools = []string{"web_fetch", "msg_send", "msg_send_file", "cron_schedule", "skill_install"}
			},
			wantSetting: "outside input: web_fetch; runs commands: no",
		},
		{
			name: "outside input with unconfined file writes",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.Defaults.RestrictToWorkspace = false
				cfg.Agents.List[0].Tools = []string{"web_fetch", "file_write", "file_delete"}
			},
			wantSetting: "outside input: web_fetch; runs commands: no",
		},
		{
			name: "outside input with delegation to a shell agent",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Tools = []string{"web_fetch", "agent_spawn", "agent_message"}
				cfg.Agents.List[0].Subagents = &config.SubagentsConfig{AllowAgents: []string{"bob"}}
			},
			wantSetting: "outside input: web_fetch; runs commands: no",
		},
		{
			name: "neither",
			setup: func(cfg *config.Config, _ Environment, _ string) {
				cfg.Agents.List[0].Tools = []string{"file_read_lines"}
			},
			wantSetting: "outside input: none; runs commands: no",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, env, docs := shellInputConfig(t)
			tc.setup(cfg, env, docs)
			if tc.tokenFor != "" {
				store, err := msgtoken.NewNamedStore(msgtoken.NamedTokenPath(env.DataDir))
				if err != nil {
					t.Fatal(err)
				}
				if _, err := store.Create(tc.tokenFor, "pagerduty"); err != nil {
					t.Fatal(err)
				}
			}

			rows := shellInputRowsFor(t, cfg, env)
			if tc.wantAccess == "" {
				if len(rows) != 0 {
					t.Fatalf("rows = %+v, want none", rows)
				}
			} else {
				if len(rows) != 1 {
					t.Fatalf("rows = %+v, want one for Alice", rows)
				}
				want := AssessmentRow{
					Action: false,
					Item:   shellInputItem("Alice"),
					Status: "Alice can run commands (" + tc.wantAccess + ") and appears to accept input from sources other than you (" +
						tc.wantInputs + ")" + shellInputRecommendation,
					Link: "/agents",
				}
				if rows[0] != want {
					t.Errorf("row =\n  %+v\nwant\n  %+v", rows[0], want)
				}
				// The full report's assessment table carries the same row,
				// with a blank action column.
				r := assessmentRow(t, collectAssessment(t.Context(), cfg, env), want.Item)
				if r[0] != "" || r[2] != want.Status {
					t.Errorf("report row = %q", r)
				}
			}

			got, highlighted := shellInputSetting(t, cfg, env, "alice")
			if got != tc.wantSetting {
				t.Errorf("setting = %q, want %q", got, tc.wantSetting)
			}
			if highlighted {
				t.Error("setting is highlighted; it is never marked")
			}
			for _, word := range []string{"ntrusted", "high-impact"} {
				if strings.Contains(got, word) {
					t.Errorf("setting %q says %q", got, word)
				}
				for _, r := range rows {
					if strings.Contains(r.Item+r.Status, word) {
						t.Errorf("row %+v says %q", r, word)
					}
				}
			}
		})
	}
}

// TestShellOutsideInput_SkippedAgents: a disabled agent and an agent that
// represents a person get no row, however they are configured; the person's
// setting reads "n/a (person)", and neither setting is highlighted.
func TestShellOutsideInput_SkippedAgents(t *testing.T) {
	tests := []struct {
		name        string
		setup       func(cfg *config.Config)
		wantSetting string
	}{
		{
			name: "disabled agent",
			setup: func(cfg *config.Config) {
				off := false
				cfg.Agents.List[0].Enabled = &off
			},
			wantSetting: "outside input: web_fetch; runs commands: shell_exec",
		},
		{
			name: "human agent",
			setup: func(cfg *config.Config) {
				cfg.Providers = append(cfg.Providers, modelspec.Provider{Name: "People", Protocol: config.HumanProtocol})
				cfg.Models = append(cfg.Models, modelspec.Model{ModelName: "Alice person", Model: "alice", Provider: "People", Enabled: true})
				cfg.Agents.List[0].Models = []string{"Alice person"}
			},
			wantSetting: "n/a (person)",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, env, _ := shellInputConfig(t)
			cfg.Agents.List[0].Tools = []string{config.ShellExecTool, "web_fetch"}
			tc.setup(cfg)
			if rows := shellInputRowsFor(t, cfg, env); len(rows) != 0 {
				t.Errorf("rows = %+v, want none", rows)
			}
			got, highlighted := shellInputSetting(t, cfg, env, "alice")
			if got != tc.wantSetting || highlighted {
				t.Errorf("setting = %q (highlighted=%v), want %q, not highlighted", got, highlighted, tc.wantSetting)
			}
		})
	}
}

// TestShellOutsideInput_DefaultAgentOpenChannel: an open channel with no
// binding reaches the default agent by fallback routing, so it counts as
// outside input for that agent only; once the whole channel is bound to
// another agent, it counts for that agent instead.
func TestShellOutsideInput_DefaultAgentOpenChannel(t *testing.T) {
	cfg, env, _ := shellInputConfig(t)
	cfg.Agents.List[0].Tools = []string{config.ShellExecTool}
	cfg.Channels.Telegram = []config.TelegramBotConfig{{ID: "open", Enabled: true, Token: "tg-test", AllowFrom: []string{"*"}}}

	want := func(name string) AssessmentRow {
		return AssessmentRow{
			Item: shellInputItem(name),
			Status: name + " can run commands (shell_exec) and appears to accept input from sources other than you (open channel telegram-open)" +
				shellInputRecommendation,
			Link: "/agents",
		}
	}
	rows := shellInputRowsFor(t, cfg, env)
	if len(rows) != 1 || rows[0] != want("Alice") {
		t.Fatalf("unbound open channel: rows = %+v, want only Alice's %+v", rows, want("Alice"))
	}

	cfg.Bindings = []config.AgentBinding{{AgentID: "bob", Match: config.BindingMatch{Channel: "telegram-open"}}}
	rows = shellInputRowsFor(t, cfg, env)
	if len(rows) != 1 || rows[0] != want("Bob") {
		t.Fatalf("channel bound to Bob: rows = %+v, want only Bob's %+v", rows, want("Bob"))
	}
	if got, _ := shellInputSetting(t, cfg, env, "alice"); got != "outside input: none; runs commands: shell_exec" {
		t.Errorf("Alice setting = %q", got)
	}
}

// TestShellOutsideInput_TokenStoreUnreadable: when the integration-token
// store can't be read, the row is still built from the other inputs, with no
// token entry.
func TestShellOutsideInput_TokenStoreUnreadable(t *testing.T) {
	cfg, env, _ := shellInputConfig(t)
	cfg.Agents.List[0].Tools = []string{config.ShellExecTool, "web_fetch"}
	// A directory where the store file belongs makes it unreadable.
	if err := os.MkdirAll(msgtoken.NamedTokenPath(env.DataDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := msgtoken.NewNamedStore(msgtoken.NamedTokenPath(env.DataDir)); err == nil {
		t.Fatal("token store opened; the test needs it unreadable")
	}
	want := AssessmentRow{
		Item:   shellInputItem("Alice"),
		Status: "Alice can run commands (shell_exec) and appears to accept input from sources other than you (web_fetch)" + shellInputRecommendation,
		Link:   "/agents",
	}
	rows := shellInputRowsFor(t, cfg, env)
	if len(rows) != 1 || rows[0] != want {
		t.Fatalf("rows = %+v, want %+v", rows, want)
	}
	if got, _ := shellInputSetting(t, cfg, env, "alice"); got != "outside input: web_fetch; runs commands: shell_exec" {
		t.Errorf("Alice setting = %q", got)
	}
}

// TestShellOutsideInput_NotCountedAsAction: the row is a recommendation, so
// adding it leaves the rows marked as needing action (on Check Up and in the
// report's assessment table) unchanged; one row per agent, in agent order;
// an integration token's value never appears.
func TestShellOutsideInput_NotCountedAsAction(t *testing.T) {
	cfg, env, _ := shellInputConfig(t)
	marked := func() (checkUp, report int) {
		for _, r := range Assess(t.Context(), cfg, env).Assessment {
			if r.Action {
				checkUp++
			}
		}
		for _, r := range collectAssessment(t.Context(), cfg, env).Tables[0].Rows {
			if r[0] == actionMark {
				report++
			}
		}
		return checkUp, report
	}
	beforeCheckUp, beforeReport := marked()
	if rows := shellInputRowsFor(t, cfg, env); len(rows) != 0 {
		t.Fatalf("baseline rows = %+v, want none", rows)
	}

	store, err := msgtoken.NewNamedStore(msgtoken.NamedTokenPath(env.DataDir))
	if err != nil {
		t.Fatal(err)
	}
	issued, err := store.Create("bob", "pagerduty")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Agents.List[0].Tools = []string{config.ShellExecTool, "web_search"}

	rows := shellInputRowsFor(t, cfg, env)
	if len(rows) != 2 || rows[0].Item != shellInputItem("Alice") || rows[1].Item != shellInputItem("Bob") {
		t.Fatalf("rows = %+v, want Alice then Bob", rows)
	}
	if want := "Bob can run commands (shell_exec) and appears to accept input from sources other than you (integration tokens (1))" +
		shellInputRecommendation; rows[1].Status != want {
		t.Errorf("Bob status = %q, want %q", rows[1].Status, want)
	}
	for _, r := range rows {
		if r.Action {
			t.Errorf("row %q is marked as needing action", r.Item)
		}
		if strings.Contains(r.Status, issued.Token) {
			t.Fatal("integration token value leaked into Check Up status")
		}
	}
	afterCheckUp, afterReport := marked()
	if afterCheckUp != beforeCheckUp || afterReport != beforeReport {
		t.Errorf("marked rows: Check Up %d -> %d, report %d -> %d; want unchanged",
			beforeCheckUp, afterCheckUp, beforeReport, afterReport)
	}
}

// TestShellOutsideInputRowLink: only the check's own items link to /agents.
func TestShellOutsideInputRowLink(t *testing.T) {
	tests := []struct{ item, want string }{
		{shellInputItem("Alice"), "/agents"},
		{shellInputItem("Bob"), "/agents"},
		{"Shell access with outside input", ""},
		{"Untrusted input with sensitive tools (Alice)", ""},
		{"Channels accepting any sender", ""},
	}
	for _, tc := range tests {
		if got := shellOutsideInputRowLink(tc.item); got != tc.want {
			t.Errorf("shellOutsideInputRowLink(%q) = %q, want %q", tc.item, got, tc.want)
		}
	}
}

// TestJoinAnd: prose lists, with the Oxford comma from three items.
func TestJoinAnd(t *testing.T) {
	tests := []struct {
		items []string
		want  string
	}{
		{nil, ""},
		{[]string{"Alice"}, "Alice"},
		{[]string{"Alice", "Bob"}, "Alice and Bob"},
		{[]string{"web_fetch", "web_search", "Fusion"}, "web_fetch, web_search, and Fusion"},
	}
	for _, tc := range tests {
		if got := joinAnd(tc.items); got != tc.want {
			t.Errorf("joinAnd(%q) = %q, want %q", tc.items, got, tc.want)
		}
	}
}
