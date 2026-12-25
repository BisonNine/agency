/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package fusion

import (
	"errors"
	"slices"
	"sort"

	"go.bison9.com/agent/toolkit/untrusted"
	"go.bison9.com/agent/toolspec"
	mcpfusion "go.bison9.com/mcpfusion/fusion"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/global"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/routing"
	"go.bison9.com/agency/tools"
)

// GlobalProvider mounts MCPFusion's config-driven REST-API tools under the
// "fusion" namespace. It is gated by the per-agent Fusion flag (all-or-nothing):
// an agent without it enabled gets no fusion tools. Tools come from JSON config
// files under <dataDir>/fusion; OAuth tokens persist per-tenant (agent) in the
// shared fusion token store.
var GlobalProvider globalFusionProvider

type globalFusionProvider struct{}

func (globalFusionProvider) Namespace() string { return "fusion" }
func (globalFusionProvider) Description() string {
	return "Config-driven REST-API tools (MCPFusion): external APIs exposed as tools"
}
func (globalFusionProvider) Available(cfg any) (bool, string) { return true, "" }

// Suite marks Fusion as an all-or-nothing tool suite gated by the per-agent
// `fusion` flag (default off), not the per-tool allowlist.
func (globalFusionProvider) Suite() string { return "fusion" }

func (globalFusionProvider) RegisterTools(deps toolspec.Deps) []toolspec.ToolDefinition {
	c, ok := deps.Cfg.(*config.Config)
	if !ok || c == nil {
		// Enumeration pass (no live config): Fusion is per-agent + all-or-nothing,
		// surfaced via a single agent toggle, so it is not listed in the catalog.
		return nil
	}

	// Gate on the per-agent Fusion flag.
	if !c.AgentHasFusion(deps.AgentID) {
		return nil
	}

	eng := sharedEngine(c)
	if eng == nil {
		return nil
	}

	// The tenant keys per-agent OAuth token storage; normalize it the same way
	// the rest of Agency does so tokens survive across restarts consistently.
	// ToolSpecDefinitions returns []toolspec.ToolDefinition, which is identical to
	// []toolspec.ToolDefinition (both toolspec v0.2.0) — no conversion needed.
	tenant := routing.NormalizeAgentID(deps.AgentID)
	all := eng.ToolSpecDefinitions(tenant)
	defs := allowedDefs(all, c.AgentByID(deps.AgentID))

	// A command whose output is a document (a "document" block in its Fusion
	// config) gets the "deliver" argument: the agent can have the output
	// sent to the user as a message or a file instead of reading it. The
	// wrapper goes outside the untrusted marking, so what the model reads
	// of the output stays marked.
	if host, ok := deps.Host.(tools.ToolDeps); ok {
		for i := range defs {
			defs[i] = tools.WithDocumentDelivery(defs[i], host)
		}
	}

	// Fusion on with nothing granted is a configuration state, not an outage:
	// it is logged here and shown on the Check Up page, never alerted.
	logger.InfoCF("fusion", "fusion tools enabled for agent",
		map[string]any{"agent": deps.AgentID, "tools": len(defs), "available": len(all)})
	return defs
}

// allowedDefs keeps the Fusion tools the agent's mcp_tools entries admit
// (config.AgentConfig.FusionToolAllowed) and wraps each handler's LLM-bound
// output in untrusted-content markers: Fusion tools return external REST API
// data (mail, issues, calendar events, documents) just like external MCP
// servers. Fusion on with no matching entry yields none. A nil agent yields
// none.
func allowedDefs(defs []toolspec.ToolDefinition, a *config.AgentConfig) []toolspec.ToolDefinition {
	var out []toolspec.ToolDefinition
	for _, d := range defs {
		if a.FusionToolAllowed(d.Name) {
			out = append(out, wrapFusionDef(d))
		}
	}
	return out
}

// wrapFusionDef wraps d.Handler so any non-empty Result.ForLLM (normal
// output or upstream error text) reaches the model inside one
// untrusted.Wrap block, always: Fusion never returns a wrapped result, so
// text shaped like a block is the remote service's and is wrapped too. It
// does so without touching user-facing or media fields. A
// failed command (*fusion.CommandError) comes back with an empty ForLLM and
// the command's report, output included, in the error; that text becomes
// the model's ForLLM, wrapped the same way, and the error is kept. An error
// that carries a remote service's text (mcpfusion.RemoteText: an
// authentication reply's body, a transport error's cause) gives the model
// MCPFusion's own message plain, then that text in a block naming the
// service the tool called; the error is kept. Other errors pass through.
func wrapFusionDef(d toolspec.ToolDefinition) toolspec.ToolDefinition {
	if d.Handler == nil {
		return d
	}
	orig := d.Handler
	source := global.SourceTool(d.Name)
	remoteSource := global.SourceToolRemote(d.Name)
	d.Handler = func(call *toolspec.ToolCall) (*toolspec.Result, error) {
		res, err := orig(call)
		if err != nil && (res == nil || res.ForLLM == "") {
			if _, isCmd := errors.AsType[*mcpfusion.CommandError](err); isCmd && res != nil {
				cp := *res
				cp.ForLLM = untrusted.Wrap(source, err.Error())
				return &cp, err
			}
			if remote, ok := mcpfusion.RemoteText(err); ok {
				cp := toolspec.Result{IsError: true}
				if res != nil {
					cp = *res
					cp.IsError = true
				}
				cp.ForLLM = err.Error() + "\n" + untrusted.Wrap(remoteSource, remote)
				return &cp, err
			}
		}
		if err != nil || res == nil || res.ForLLM == "" {
			return res, err
		}
		cp := *res
		cp.ForLLM = untrusted.Wrap(source, res.ForLLM)
		return &cp, nil
	}
	return d
}

// ServiceNames lists the Fusion services and command groups defined in the
// fusion config folder, sorted and without duplicates (a service and a command
// group may share a key), for the per-agent access list. Nil when the engine
// could not be built or nothing is defined.
func ServiceNames(c *config.Config) []string {
	eng := sharedEngine(c)
	if eng == nil {
		return nil
	}
	names := append(eng.ServiceNames(), eng.CommandGroupNames()...)
	if len(names) == 0 {
		return nil
	}
	sort.Strings(names)
	return slices.Compact(names)
}
