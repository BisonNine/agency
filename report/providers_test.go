/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package report

import (
	"strings"
	"testing"

	"go.bison9.com/agent/modelspec"

	"go.bison9.com/agency/app"
)

func TestCollectProviders_APIKeyNeverShown(t *testing.T) {
	cfg, env := fixtureConfig(t)
	s := collectProviders(t.Context(), cfg, env)
	api := findTable(t, s, "API providers")
	_, r := findRow(t, api, "OpenAI")
	if r[3] != "yes" {
		t.Errorf("key column = %q, want yes", r[3])
	}
	if strings.Contains(tableText(api), secretAPIKey) {
		t.Error("API key value leaked")
	}
	cfg.Providers[0].APIKey = ""
	api = findTable(t, collectProviders(t.Context(), cfg, env), "API providers")
	_, r = findRow(t, api, "OpenAI")
	if r[3] != "no" {
		t.Errorf("key column = %q, want no", r[3])
	}
}

func TestCollectProviders_DisabledModelOmitted(t *testing.T) {
	cfg, env := fixtureConfig(t)
	s := collectProviders(t.Context(), cfg, env)
	models := findTable(t, s, "Enabled models")
	for _, r := range models.Rows {
		if r[0] == "GPT Old" {
			t.Errorf("disabled model listed: %v", r)
		}
	}
	_, gpt := findRow(t, models, "GPT")
	if gpt[1] != "OpenAI" || gpt[2] != "gpt-5.5" {
		t.Errorf("GPT row = %v", gpt)
	}
	contains(t, gpt[3], "thinking high", "thinking level")
	contains(t, gpt[3], "context 200000", "context window")

	// A provider whose models are all disabled is not an endpoint; it is named
	// in the note instead of the table.
	for i := range cfg.Models {
		if cfg.Models[i].Provider == "OpenAI" {
			cfg.Models[i].Enabled = false
		}
	}
	s = collectProviders(t.Context(), cfg, env)
	api := findTable(t, s, "API providers")
	for _, r := range api.Rows {
		if r[0] == "OpenAI" {
			t.Errorf("unused provider listed: %v", r)
		}
	}
	contains(t, strings.Join(s.Notes, " "), "Configured but unused (no enabled model): OpenAI", "idle note")
}

func TestCollectProviders_CLILaunchLine(t *testing.T) {
	cfg, env := fixtureConfig(t)
	s := collectProviders(t.Context(), cfg, env)
	var cli Table
	for _, sub := range s.Subsections {
		if sub.Title == "CLI providers" {
			cli = sub.Tables[0]
			contains(t, sub.Notes[0], app.ShortName()+"'s file sandbox applies to "+app.ShortName()+"'s tools", "CLI note")
		}
	}
	_, claude := findRow(t, cli, "Claude CLI (Claude CLI)")
	// Base args, then (bypass on) the bypass flag, required + extra args
	// (deduplicated), no --model for the sentinel id, then the stdin marker.
	want := "claude -p --output-format json --dangerously-skip-permissions --no-chrome --verbose -"
	if claude[1] != want {
		t.Errorf("claude launch = %q\nwant %q", claude[1], want)
	}
	contains(t, claude[2], "process working directory", "claude workdir")
	contains(t, claude[3], "CLAUDE_CODE_DISABLE_AUTO_MEMORY", "env names")
	contains(t, claude[3], "MY_SECRET_ENV", "env names")
	if claude[4] != "on" {
		t.Errorf("claude bypass column = %q, want on", claude[4])
	}
	if strings.Contains(tableText(cli), secretEnvValue) {
		t.Error("env value leaked into the CLI table")
	}

	// Bypass off: the sandbox-bypass flag is not passed, and the column says so.
	_, codex := findRow(t, cli, "Codex Fast (Codex CLI)")
	want = "/opt/codex/bin/codex exec --json --color never --skip-git-repo-check -m o4-mini -C /tmp/codex-ws -"
	if codex[1] != want {
		t.Errorf("codex launch = %q\nwant %q", codex[1], want)
	}
	if codex[2] != "/tmp/codex-ws" {
		t.Errorf("codex workdir = %q", codex[2])
	}
	if codex[4] != "off" {
		t.Errorf("codex bypass column = %q, want off", codex[4])
	}
}

// OpenCode's launch line: no --model for its sentinel id, --auto only with
// the bypass on, --standalone always, and a named model after the extra args.
func TestCollectProviders_OpenCodeLaunchLine(t *testing.T) {
	cfg, env := fixtureConfig(t)
	cfg.Providers = append(cfg.Providers, modelspec.Provider{Name: "OpenCode CLI", Protocol: "opencode-cli"})
	cfg.Models = append(cfg.Models,
		modelspec.Model{ModelName: "OpenCode CLI", Model: "opencode-cli", Provider: "OpenCode CLI", Enabled: true},
		modelspec.Model{
			ModelName: "OpenCode Named", Model: "provider-x/model-y", Provider: "OpenCode CLI", Enabled: true,
			ExtraArgs: []string{"--thinking"},
		},
	)
	launch := func() map[string]string {
		got := map[string]string{}
		for _, sub := range collectProviders(t.Context(), cfg, env).Subsections {
			if sub.Title != "CLI providers" {
				continue
			}
			for _, r := range sub.Tables[0].Rows {
				got[r[0]] = r[1]
			}
		}
		return got
	}

	got := launch()
	if want := "opencode run --format json --standalone"; got["OpenCode CLI (OpenCode CLI)"] != want {
		t.Errorf("sentinel launch = %q\nwant %q", got["OpenCode CLI (OpenCode CLI)"], want)
	}
	if want := "opencode run --format json --standalone --thinking --model provider-x/model-y"; got["OpenCode Named (OpenCode CLI)"] != want {
		t.Errorf("named launch = %q\nwant %q", got["OpenCode Named (OpenCode CLI)"], want)
	}

	cfg.Providers[len(cfg.Providers)-1].BypassRestrictions = true
	got = launch()
	if want := "opencode run --format json --auto --standalone"; got["OpenCode CLI (OpenCode CLI)"] != want {
		t.Errorf("bypass launch = %q\nwant %q", got["OpenCode CLI (OpenCode CLI)"], want)
	}
}

func TestCollectProviders_ModelRoles(t *testing.T) {
	cfg, env := fixtureConfig(t)
	cfg.Summarization.Models = []string{"GPT Old"}
	s := collectProviders(t.Context(), cfg, env)
	var roles Table
	for _, sub := range s.Subsections {
		if sub.Title == "Model roles" {
			roles = sub.Tables[0]
		}
	}
	_, def := findRow(t, roles, "Default model")
	if def[1] != "GPT" {
		t.Errorf("default model = %q", def[1])
	}
	_, fb := findRow(t, roles, "Fallback models")
	if fb[1] != "Claude CLI" {
		t.Errorf("fallbacks = %q", fb[1])
	}
	_, sum := findRow(t, roles, "Summarization")
	contains(t, sum[1], "GPT Old", "summarization chain")
}
