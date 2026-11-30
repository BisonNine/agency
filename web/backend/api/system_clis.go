/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"go.bison9.com/agent/modelspec"

	"go.bison9.com/agency/config"
)

// The CLI agents section.
//
// A CLI agent is one thing to the person using it — "Antigravity" — and three
// to the configuration: a provider, a model, and a set of flags that are
// mandatory, undiscoverable, and silent when wrong. Building it by hand meant
// visiting two pages and knowing four values that appear in no form; the flags
// in particular were not editable in the WebUI at all, so a CLI model created
// through the browser could not be made to work.
//
// This endpoint presents the catalogue instead: every supported CLI, whether
// its binary is installed, and one switch. Turning it on creates whatever is
// missing; turning it off disables every model that runs through it.

// cliInfo is one row of the CLI section.
type cliInfo struct {
	Protocol string `json:"protocol"`
	Label    string `json:"label"`
	Binary   string `json:"binary"`
	// Installed is whether the binary was found. Rows stay listed when it was
	// not, greyed out: a CLI Agency supports but the host lacks is a different
	// thing from one it does not support, and hiding it looks like the latter.
	Installed bool   `json:"installed"`
	Path      string `json:"path,omitempty"`
	// Command is the CLI provider's configured command, when it names one:
	// the binary looked for in place of Binary.
	Command string `json:"command,omitempty"`
	Version string `json:"version,omitempty"`
	// Enabled is whether any model reaching this CLI is enabled — what the
	// switch shows. There is no per-provider enabled flag in the config; a
	// model's `enabled` is what dispatch actually honours.
	Enabled bool `json:"enabled"`
	// Configured is whether a provider for this CLI exists at all.
	Configured bool `json:"configured"`
	// ProviderIndex addresses that provider, so the section can offer the
	// ordinary edit sheet for the things the switch does not cover — chiefly
	// pinning an explicit binary path. -1 when there is no provider yet.
	ProviderIndex int `json:"provider_index"`
	// Models and ModelsEnabled count the models running through this CLI, so a
	// switch governing several of them does not hide what it is about to do.
	Models        int `json:"models"`
	ModelsEnabled int `json:"models_enabled"`
	// BaseArgs are the arguments the provider always passes — headless mode,
	// JSON output, read from stdin. RequiredArgs are the non-security flags the
	// CLI needs to run headless; BypassArgs are its permission-bypass flags,
	// passed only when BypassRestrictions is on. All are reported so the row
	// can show the whole command line: an operator asking what Agency runs on
	// their machine is owed all of it, not the part that happens to live in
	// config.
	BaseArgs     []string `json:"base_args"`
	RequiredArgs []string `json:"required_args"`
	BypassArgs   []string `json:"bypass_args"`
	// BypassRestrictions is the CLI provider's bypass_restrictions setting
	// ("Allow CLI to bypass restrictions"). False when there is no provider yet.
	BypassRestrictions bool `json:"bypass_restrictions"`
	// ExtraArgs are what the CLI's models add on top, deduplicated across them.
	ExtraArgs []string `json:"extra_args,omitempty"`
	// TrailingArgs come last, after the model flag — the stdin marker.
	TrailingArgs []string `json:"trailing_args,omitempty"`
}

func (h *Handler) registerSystemCLIRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/system/clis", h.handleListCLIs)
	mux.HandleFunc("PUT /api/system/clis/{protocol}", h.handleSetCLIEnabled)
	mux.HandleFunc("GET /api/system/clis/registration", h.handleCLIRegistrations)
	mux.HandleFunc("POST /api/system/clis/{protocol}/register", h.handleCLIRegister)
}

// handleListCLIs reports every supported CLI agent: whether its binary is
// installed, and how it is currently configured.
//
//	GET /api/system/clis
func (h *Handler) handleListCLIs(w http.ResponseWriter, r *http.Request) {
	cfg, err := h.currentConfig()
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to load config: %v", err), http.StatusInternalServerError)
		return
	}

	out := make([]cliInfo, 0, len(modelspec.CLIAgents))
	for _, c := range modelspec.CLIAgents {
		info := cliInfo{
			Protocol:      c.Protocol,
			Label:         c.Label,
			Binary:        c.Binary,
			ProviderIndex: -1,
			BaseArgs:      c.BaseArgs,
			RequiredArgs:  c.RequiredArgs,
			BypassArgs:    c.BypassArgs,
			TrailingArgs:  c.TrailingArgs,
		}
		// A provider's own command, a name or a path, is the binary its
		// models run, so it is the one looked for.
		info.Command = cliCommand(cfg, c.Protocol)
		if p, ok := resolveCLIBinary(c.Protocol, info.Command); ok {
			info.Installed = true
			info.Path = p
			info.Version = cliVersion(r.Context(), p)
		}
		// Seeded with the catalogue's arguments: a model that lists a flag the
		// protocol already supplies is not adding anything, and reporting it
		// again printed "--yolo --yolo". A bypass flag in extra_args is either
		// deduplicated (bypass on) or stripped (bypass off) by config.CLIArgs,
		// so it is never an extra either. The invocation itself was always
		// correct; this keeps the display agreeing with the command line.
		seenExtra := make(map[string]struct{}, len(c.RequiredArgs)+len(c.BypassArgs))
		for _, a := range c.RequiredArgs {
			seenExtra[a] = struct{}{}
		}
		for _, a := range c.BypassArgs {
			seenExtra[a] = struct{}{}
		}
		for _, m := range cliModels(cfg, c.Protocol) {
			info.Configured = true
			info.Models++
			if m.Enabled {
				info.ModelsEnabled++
				info.Enabled = true
			}
			for _, a := range m.ExtraArgs {
				if _, dup := seenExtra[a]; dup {
					continue
				}
				seenExtra[a] = struct{}{}
				info.ExtraArgs = append(info.ExtraArgs, a)
			}
		}
		if idx := cliProviderIndex(cfg, c.Protocol); idx >= 0 {
			info.Configured = true
			info.ProviderIndex = idx
			info.BypassRestrictions = cfg.Providers[idx].BypassRestrictions
		}
		out = append(out, info)
	}
	writeJSON(w, http.StatusOK, out)
}

// handleSetCLIEnabled turns a CLI agent on or off, and sets its
// bypass_restrictions.
//
//	PUT /api/system/clis/{protocol}   {"enabled": true}
//	PUT /api/system/clis/{protocol}   {"bypass_restrictions": true}
//
// On: creates the provider and a sentinel model if they are missing, and
// enables the sentinel. The sentinel model's id is the protocol name, which the
// providers recognise as "pass no --model flag and let the CLI choose" — the
// right default for someone who has just switched a CLI on and named nothing.
// Enabling never turns bypass_restrictions on.
//
// Off: disables every model reaching this CLI, rather than only the sentinel.
// A switch labelled with the CLI's name has to mean the CLI, or turning it off
// would leave an agent still routing to it through a second model.
//
// bypass_restrictions is written to the CLI's provider, which must exist; both
// fields may be sent together, in which case the provider enabling creates is
// the one the setting lands on.
//
// Nothing is deleted either way, so the switch is reversible: turning it back
// on finds the entries it left behind.
func (h *Handler) handleSetCLIEnabled(w http.ResponseWriter, r *http.Request) {
	protocol := r.PathValue("protocol")
	agent := modelspec.CLIAgentByProtocol(protocol)
	if agent == nil {
		http.Error(w, fmt.Sprintf("Unknown CLI protocol %q", protocol), http.StatusNotFound)
		return
	}

	var body struct {
		Enabled            *bool `json:"enabled"`
		BypassRestrictions *bool `json:"bypass_restrictions"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		http.Error(w, fmt.Sprintf("Invalid JSON: %v", err), http.StatusBadRequest)
		return
	}
	if body.Enabled == nil && body.BypassRestrictions == nil {
		http.Error(w, "enabled or bypass_restrictions is required", http.StatusBadRequest)
		return
	}

	err := h.updateConfig(r, func(cfg *config.Config) error {
		if body.Enabled != nil {
			if !*body.Enabled {
				disableCLIModels(cfg, agent.Protocol)
			} else if err := enableCLI(cfg, agent); err != nil {
				return badRequest("%s", err.Error())
			}
		}
		if body.BypassRestrictions != nil {
			prov := cliProviders(cfg, agent.Protocol)
			if prov == nil {
				return badRequest("%s is not configured; enable it first", agent.Label)
			}
			prov.BypassRestrictions = *body.BypassRestrictions
		}
		return nil
	})
	if err != nil {
		writeUpdateError(w, err)
		return
	}
	out := map[string]any{"status": "ok"}
	if body.Enabled != nil {
		out["enabled"] = *body.Enabled
	}
	if body.BypassRestrictions != nil {
		out["bypass_restrictions"] = *body.BypassRestrictions
	}
	writeJSON(w, http.StatusOK, out)
}

// enableCLI makes a CLI usable, creating whatever is missing.
//
// An existing sentinel model is enabled in place rather than replaced: it may
// have been tuned (a context window, a workspace), and a switch is not a reset.
// When several models already reach this CLI but none is a sentinel, they are
// all enabled — the user configured them deliberately, and adding a sentinel
// alongside would be a model they did not ask for.
func enableCLI(cfg *config.Config, agent *modelspec.CLIAgent) error {
	prov := cliProviders(cfg, agent.Protocol)
	if prov == nil {
		name := uniqueProviderName(cfg, agent.Label)
		cfg.Providers = append(cfg.Providers, modelspec.Provider{
			Name:     name,
			Protocol: agent.Protocol,
			// No Command: an empty one resolves the catalogue's binary on PATH,
			// which follows the CLI across upgrades instead of pinning a path
			// that a reinstall invalidates.
		})
		prov = &cfg.Providers[len(cfg.Providers)-1]
	}

	models := cliModels(cfg, agent.Protocol)
	if len(models) == 0 {
		cfg.Models = append(cfg.Models, modelspec.Model{
			ModelName:      uniqueModelName(cfg, agent.Label),
			Model:          agent.SentinelModel(),
			Provider:       prov.Name,
			RequestTimeout: agent.RequestTimeout,
			Enabled:        true,
		})
		return nil
	}
	for _, m := range models {
		if m.Model == agent.SentinelModel() {
			m.Enabled = true
			return nil
		}
	}
	for _, m := range models {
		m.Enabled = true
	}
	return nil
}

// disableCLIModels disables every model reaching this CLI.
func disableCLIModels(cfg *config.Config, protocol string) {
	for _, m := range cliModels(cfg, protocol) {
		m.Enabled = false
	}
}

// cliProviders returns the first provider using this CLI protocol, treating the
// deprecated gemini-cli alias as antigravity-cli so an old config's provider is
// found rather than duplicated.
func cliProviders(cfg *config.Config, protocol string) *modelspec.Provider {
	if i := cliProviderIndex(cfg, protocol); i >= 0 {
		return &cfg.Providers[i]
	}
	return nil
}

// cliProviderIndex returns the config index of the first provider speaking this
// CLI protocol, or -1. The index is what the WebUI's edit and delete routes
// address a provider by.
func cliProviderIndex(cfg *config.Config, protocol string) int {
	want := modelspec.CLIAgentByProtocol(protocol)
	if want == nil {
		return -1
	}
	for i := range cfg.Providers {
		p := &cfg.Providers[i]
		if modelspec.IsCLIProtocol(p.Protocol) && modelspec.CLIAgentByProtocol(p.Protocol) == want {
			return i
		}
	}
	return -1
}

// cliCommand returns the configured command of the CLI's provider, "" when
// there is no provider or it names none.
func cliCommand(cfg *config.Config, protocol string) string {
	if idx := cliProviderIndex(cfg, protocol); idx >= 0 {
		return strings.TrimSpace(cfg.Providers[idx].Command)
	}
	return ""
}

// cliCommands returns cliCommand for every CLI of the catalogue that has
// one, by catalogue protocol.
func cliCommands(cfg *config.Config) map[string]string {
	out := map[string]string{}
	for _, c := range modelspec.CLIAgents {
		if cmd := cliCommand(cfg, c.Protocol); cmd != "" {
			out[c.Protocol] = cmd
		}
	}
	return out
}

// cliModels returns every model reaching this CLI protocol, through any
// provider that speaks it.
func cliModels(cfg *config.Config, protocol string) []*modelspec.Model {
	want := modelspec.CLIAgentByProtocol(protocol)
	if want == nil {
		return nil
	}
	names := map[string]struct{}{}
	for i := range cfg.Providers {
		p := &cfg.Providers[i]
		if modelspec.IsCLIProtocol(p.Protocol) && modelspec.CLIAgentByProtocol(p.Protocol) == want {
			names[p.Name] = struct{}{}
		}
	}
	var out []*modelspec.Model
	for i := range cfg.Models {
		if _, ok := names[cfg.Models[i].Provider]; ok {
			out = append(out, &cfg.Models[i])
		}
	}
	return out
}

// uniqueProviderName returns base, or base with a numeric suffix when taken.
// Provider names are the key models reference, so a collision would attach the
// new provider's models to somebody else's endpoint.
func uniqueProviderName(cfg *config.Config, base string) string {
	taken := make(map[string]struct{}, len(cfg.Providers))
	for i := range cfg.Providers {
		taken[cfg.Providers[i].Name] = struct{}{}
	}
	return uniqueName(base, taken)
}

func uniqueModelName(cfg *config.Config, base string) string {
	taken := make(map[string]struct{}, len(cfg.Models))
	for i := range cfg.Models {
		taken[cfg.Models[i].ModelName] = struct{}{}
	}
	return uniqueName(base, taken)
}

func uniqueName(base string, taken map[string]struct{}) string {
	if _, clash := taken[base]; !clash {
		return base
	}
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s %d", base, n)
		if _, clash := taken[candidate]; !clash {
			return candidate
		}
	}
}

// cliVersion runs "<bin> --version" with a short timeout and returns the first
// line, best-effort (empty string on any error/timeout).
func cliVersion(ctx context.Context, bin string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--version").Output()
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(out))
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = strings.TrimSpace(line[:i])
	}
	return line
}
