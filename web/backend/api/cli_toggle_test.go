/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"

	"go.bison9.com/agent/modelspec"

	"go.bison9.com/agency/config"
)

// writeConfig persists cfg to a temp file and returns a handler over it.
func writeConfig(t *testing.T, cfg *config.Config) (*Handler, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.SaveConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	return NewHandler(path), path
}

func setCLI(t *testing.T, h *Handler, protocol string, enabled bool) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]bool{"enabled": enabled})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req := httptest.NewRequest(http.MethodPut, "/api/system/clis/"+protocol, bytes.NewReader(body))
	req.SetPathValue("protocol", protocol)
	rec := httptest.NewRecorder()
	h.handleSetCLIEnabled(rec, req)
	return rec
}

func reload(t *testing.T, path string) *config.Config {
	t.Helper()
	cfg, err := config.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// The switch has to work from nothing: no provider, no model. That is the case
// that used to require two pages and four undiscoverable flags.
func TestSetCLIEnabled_CreatesProviderAndModelFromNothing(t *testing.T) {
	// Providers exist, but none is a CLI: an absent list would be seeded back
	// to the full catalogue on load, which is right for a fresh install and
	// wrong for this test.
	cfg := config.DefaultConfig()
	cfg.Providers = []modelspec.Provider{{Name: "OpenAI", Protocol: "openai-chat", BaseURL: "https://api.openai.com/v1"}}
	cfg.Models = nil
	h, path := writeConfig(t, cfg)

	if rec := setCLI(t, h, "antigravity-cli", true); rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}

	got := reload(t, path)
	if len(got.Providers) != 2 || got.Providers[1].Protocol != "antigravity-cli" {
		t.Fatalf("providers = %+v", got.Providers)
	}
	// No command: an empty one resolves the binary on PATH and follows the CLI
	// across upgrades, rather than pinning a path a reinstall invalidates.
	if got.Providers[1].Command != "" {
		t.Errorf("command = %q, want empty so PATH resolves it", got.Providers[1].Command)
	}
	if len(got.Models) != 1 {
		t.Fatalf("models = %+v", got.Models)
	}
	m := got.Models[0]
	if !m.Enabled {
		t.Error("the model the switch created is disabled")
	}
	if m.Model != "antigravity-cli" {
		t.Errorf("model id = %q, want the sentinel so the CLI picks its own model", m.Model)
	}
	if m.RequestTimeout != 3600 {
		t.Errorf("request_timeout = %d, want the catalogue's 3600", m.RequestTimeout)
	}
	if m.Provider != got.Providers[1].Name {
		t.Errorf("model provider = %q, provider is named %q", m.Provider, got.Providers[1].Name)
	}
}

// Off means the CLI, not one model of it. A switch carrying the CLI's name that
// left a second model enabled would still route agents to it.
func TestSetCLIEnabled_OffDisablesEveryModelOnTheCLI(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers = []modelspec.Provider{{Name: "Claude CLI", Protocol: "claude-cli"}}
	cfg.Models = []modelspec.Model{
		{ModelName: "Claude CLI", Model: "claude-cli", Provider: "Claude CLI", Enabled: true},
		{ModelName: "Claude CLI Opus", Model: "claude-opus-4-7", Provider: "Claude CLI", Enabled: true},
		{ModelName: "Elsewhere", Model: "gpt-5.5", Provider: "OpenAI", Enabled: true},
	}
	cfg.Providers = append(cfg.Providers, modelspec.Provider{Name: "OpenAI", Protocol: "openai-chat", BaseURL: "https://api.openai.com/v1"})
	h, path := writeConfig(t, cfg)

	if rec := setCLI(t, h, "claude-cli", false); rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}

	got := reload(t, path)
	for _, m := range got.Models {
		switch m.ModelName {
		case "Claude CLI", "Claude CLI Opus":
			if m.Enabled {
				t.Errorf("%s is still enabled after switching the CLI off", m.ModelName)
			}
		case "Elsewhere":
			if !m.Enabled {
				t.Error("switching a CLI off disabled an unrelated model")
			}
		}
	}
	// Nothing is deleted, so the switch is reversible.
	if len(got.Models) != 3 || len(got.Providers) != 2 {
		t.Errorf("entries were removed: %d models, %d providers", len(got.Models), len(got.Providers))
	}
}

// Turning one back on must find what it left behind rather than pile up a
// second provider and model each time.
func TestSetCLIEnabled_RoundTripsWithoutDuplicating(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers = []modelspec.Provider{{Name: "OpenAI", Protocol: "openai-chat", BaseURL: "https://api.openai.com/v1"}}
	cfg.Models = nil
	h, path := writeConfig(t, cfg)

	for range 3 {
		if rec := setCLI(t, h, "codex-cli", true); rec.Code != http.StatusOK {
			t.Fatalf("on: %d %s", rec.Code, rec.Body)
		}
		if rec := setCLI(t, h, "codex-cli", false); rec.Code != http.StatusOK {
			t.Fatalf("off: %d %s", rec.Code, rec.Body)
		}
	}
	setCLI(t, h, "codex-cli", true)

	got := reload(t, path)
	if len(got.Providers) != 2 || len(got.Models) != 1 {
		t.Fatalf("after three round trips: %d providers, %d models", len(got.Providers), len(got.Models))
	}
	if !got.Models[0].Enabled {
		t.Error("the final on left the model disabled")
	}
}

// A model someone tuned by hand is enabled in place. A switch is not a reset,
// and silently replacing a configured entry would lose the tuning.
func TestSetCLIEnabled_OnKeepsAnExistingModelsSettings(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers = []modelspec.Provider{{Name: "My Claude", Protocol: "claude-cli", Command: "/opt/claude"}}
	cfg.Models = []modelspec.Model{{
		ModelName: "Tuned", Model: "claude-cli", Provider: "My Claude",
		ContextWindow: 250000, Workspace: "/srv/work", Enabled: false,
	}}
	h, path := writeConfig(t, cfg)

	if rec := setCLI(t, h, "claude-cli", true); rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}

	got := reload(t, path)
	if len(got.Models) != 1 || len(got.Providers) != 1 {
		t.Fatalf("the switch added entries alongside the configured ones: %+v / %+v", got.Providers, got.Models)
	}
	m := got.Models[0]
	if !m.Enabled {
		t.Error("model not enabled")
	}
	if m.ContextWindow != 250000 || m.Workspace != "/srv/work" || m.ModelName != "Tuned" {
		t.Errorf("the switch overwrote hand-set fields: %+v", m)
	}
	if got.Providers[0].Command != "/opt/claude" {
		t.Errorf("the switch overwrote an explicit command: %q", got.Providers[0].Command)
	}
}

// An upgraded install still naming the deprecated gemini-cli protocol must be
// recognised as Antigravity, not treated as a second, unconfigured CLI.
func TestSetCLIEnabled_FindsAGeminiCLIProviderForAntigravity(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers = []modelspec.Provider{{Name: "Gemini CLI", Protocol: "gemini-cli"}}
	cfg.Models = []modelspec.Model{{ModelName: "Gemini CLI", Model: "gemini-2.5-pro", Provider: "Gemini CLI", Enabled: false}}
	h, path := writeConfig(t, cfg)

	if rec := setCLI(t, h, "antigravity-cli", true); rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}

	got := reload(t, path)
	if len(got.Providers) != 1 {
		t.Fatalf("a duplicate provider was created: %+v", got.Providers)
	}
	if len(got.Models) != 1 || !got.Models[0].Enabled {
		t.Fatalf("models = %+v", got.Models)
	}
}

func TestSetCLIEnabled_RejectsAnUnknownProtocol(t *testing.T) {
	h, _ := writeConfig(t, config.DefaultConfig())
	if rec := setCLI(t, h, "openai-chat", true); rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404 for a protocol that is not a CLI", rec.Code)
	}
}

// The listing is what the section renders, so it has to report the state the
// switch just wrote.
func TestListCLIs_ReportsConfiguredState(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers = []modelspec.Provider{{Name: "Claude CLI", Protocol: "claude-cli"}}
	cfg.Models = []modelspec.Model{
		{ModelName: "a", Model: "claude-cli", Provider: "Claude CLI", Enabled: true},
		{ModelName: "b", Model: "claude-opus-4-7", Provider: "Claude CLI", Enabled: false},
	}
	h, _ := writeConfig(t, cfg)

	rec := httptest.NewRecorder()
	h.handleListCLIs(rec, httptest.NewRequest(http.MethodGet, "/api/system/clis", nil))
	var got []cliInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(modelspec.CLIAgents) {
		t.Fatalf("got %d rows, want one per supported CLI", len(got))
	}
	for _, c := range got {
		switch c.Protocol {
		case "claude-cli":
			if !c.Enabled || !c.Configured || c.Models != 2 || c.ModelsEnabled != 1 {
				t.Errorf("claude row = %+v", c)
			}
		default:
			// Unconfigured CLIs are still listed — greyed out in the UI. A CLI
			// Agency supports but has not been set up is a different thing from
			// one it does not support, and hiding it looks like the latter.
			if c.Enabled || c.Configured || c.Models != 0 {
				t.Errorf("%s row = %+v, want unconfigured but present", c.Protocol, c)
			}
		}
	}
}

// The row prints required + extra, so an extra that repeats a required flag
// printed it twice ("--yolo --yolo"). The invocation was always right —
// config.CLIArgs deduplicates — which is exactly why the display drifting from
// it went unnoticed.
func TestListCLIs_DoesNotRepeatAFlagTheProtocolAlreadySupplies(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers = []modelspec.Provider{{Name: "Cursor CLI", Protocol: "cursor-cli"}}
	cfg.Models = []modelspec.Model{
		// As the seeded models ship: carrying the required flag explicitly.
		{ModelName: "a", Model: "cursor-cli", Provider: "Cursor CLI", ExtraArgs: []string{"--yolo"}, Enabled: true},
		{ModelName: "b", Model: "cursor-x", Provider: "Cursor CLI", ExtraArgs: []string{"--yolo", "--verbose"}, Enabled: true},
	}
	h, _ := writeConfig(t, cfg)

	rec := httptest.NewRecorder()
	h.handleListCLIs(rec, httptest.NewRequest(http.MethodGet, "/api/system/clis", nil))
	var got []cliInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}

	for _, c := range got {
		if c.Protocol != "cursor-cli" {
			continue
		}
		// Only the genuinely additional flag is reported as extra.
		if len(c.ExtraArgs) != 1 || c.ExtraArgs[0] != "--verbose" {
			t.Errorf("extra_args = %v, want just [--verbose]", c.ExtraArgs)
		}
		// What the row renders must match what the process is actually run
		// with, which is the one thing this display exists to tell the user.
		shown := append(append([]string{}, c.RequiredArgs...), c.ExtraArgs...)
		want := config.CLIArgs("cursor-cli", false, []string{"--yolo", "--verbose"})
		if !slices.Equal(shown, want) {
			t.Errorf("row shows %v, invocation uses %v", shown, want)
		}
		// The bypass flag is reported separately, for the row to show only when
		// the provider's setting is on.
		if !slices.Equal(c.BypassArgs, []string{"--yolo"}) || c.BypassRestrictions {
			t.Errorf("bypass_args = %v, bypass_restrictions = %v; want [--yolo] and off", c.BypassArgs, c.BypassRestrictions)
		}
		return
	}
	t.Fatal("no cursor-cli row")
}

func putCLI(t *testing.T, h *Handler, protocol string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPut, "/api/system/clis/"+protocol, bytes.NewReader(raw))
	req.SetPathValue("protocol", protocol)
	rec := httptest.NewRecorder()
	h.handleSetCLIEnabled(rec, req)
	return rec
}

func listCLI(t *testing.T, h *Handler, protocol string) cliInfo {
	t.Helper()
	rec := httptest.NewRecorder()
	h.handleListCLIs(rec, httptest.NewRequest(http.MethodGet, "/api/system/clis", nil))
	var got []cliInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for _, c := range got {
		if c.Protocol == protocol {
			return c
		}
	}
	t.Fatalf("no %s row", protocol)
	return cliInfo{}
}

// Enabling a CLI must not turn the bypass on: those are two decisions, and the
// second is the one with consequences outside Agency. The setting round-trips
// through PUT, the saved config, and the listing.
func TestSetCLI_BypassRestrictionsRoundTrip(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers = []modelspec.Provider{{Name: "OpenAI", Protocol: "openai-chat", BaseURL: "https://api.openai.com/v1"}}
	cfg.Models = nil
	h, path := writeConfig(t, cfg)

	// Not configured yet: nothing to write the setting to.
	if rec := putCLI(t, h, "codex-cli", map[string]any{"bypass_restrictions": true}); rec.Code != http.StatusBadRequest {
		t.Fatalf("bypass on an unconfigured CLI: status = %d, want 400", rec.Code)
	}

	if rec := setCLI(t, h, "codex-cli", true); rec.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", rec.Code, rec.Body)
	}
	if c := listCLI(t, h, "codex-cli"); !c.Enabled || c.BypassRestrictions {
		t.Fatalf("after enabling: %+v; want enabled with bypass still off", c)
	}

	if rec := putCLI(t, h, "codex-cli", map[string]any{"bypass_restrictions": true}); rec.Code != http.StatusOK {
		t.Fatalf("bypass on: %d %s", rec.Code, rec.Body)
	}
	if got := reload(t, path); !got.Providers[1].BypassRestrictions {
		t.Errorf("saved provider = %+v, want bypass_restrictions true", got.Providers[1])
	}
	if c := listCLI(t, h, "codex-cli"); !c.BypassRestrictions {
		t.Errorf("listing = %+v, want bypass_restrictions true", c)
	}

	if rec := putCLI(t, h, "codex-cli", map[string]any{"bypass_restrictions": false}); rec.Code != http.StatusOK {
		t.Fatalf("bypass off: %d %s", rec.Code, rec.Body)
	}
	if got := reload(t, path); got.Providers[1].BypassRestrictions {
		t.Error("bypass_restrictions still on after turning it off")
	}

	if rec := putCLI(t, h, "codex-cli", map[string]any{}); rec.Code != http.StatusBadRequest {
		t.Errorf("empty body: status = %d, want 400", rec.Code)
	}
}
