/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package report

import (
	"strings"

	"go.bison9.com/agent/modelspec"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/msgtoken"
)

// itemShellOutsideInputPrefix starts the Check Up item for an agent that can
// run commands and appears to accept input from sources other than the user.
const itemShellOutsideInputPrefix = "Shell access with outside input ("

const shellOutsideInputLink = "/agents"

// shellOutsideInputRowLink links a shell-access-with-outside-input Check Up
// row to the Agents page.
func shellOutsideInputRowLink(item string) string {
	if strings.HasPrefix(item, itemShellOutsideInputPrefix) {
		return shellOutsideInputLink
	}
	return ""
}

// shellOutsideInputRows returns one unmarked assessment row per enabled
// non-human agent that can run commands (shell_exec, or a CLI provider with
// permission checks bypassed) and appears to accept input from sources other
// than the user. The row is a recommendation, not a warning: it carries no
// action mark, so it does not count toward the rows needing action.
func shellOutsideInputRows(cfg *config.Config, dd string) []assessRow {
	store := namedTokenStore(dd)
	var rows []assessRow
	for _, a := range enabledAgents(cfg) {
		if cfg.IsHumanAgent(a.ID) {
			continue
		}
		access := agentCommandAccess(cfg, a)
		if access == "" {
			continue
		}
		inputs := agentOutsideInputs(cfg, a, store)
		if len(inputs) == 0 {
			continue
		}
		name := a.DisplayName()
		rows = append(rows, assessRow{
			item: itemShellOutsideInputPrefix + name + ")",
			status: name + " can run commands (" + access + ") and appears to accept input from sources other than you (" +
				strings.Join(inputs, ", ") + "). Consider the risks and whether this level of access is required.",
		})
	}
	return rows
}

// shellOutsideInputSetting summarizes, for an agent's subsection in the
// Agents section of the full report, the sources other than the user it
// appears to accept input from and how it can run commands. It is never
// highlighted.
func shellOutsideInputSetting(cfg *config.Config, dd string, a *config.AgentConfig) string {
	if cfg.IsHumanAgent(a.ID) {
		return "n/a (person)"
	}
	inputs := "none"
	if in := agentOutsideInputs(cfg, a, namedTokenStore(dd)); len(in) > 0 {
		inputs = strings.Join(in, ", ")
	}
	access := agentCommandAccess(cfg, a)
	if access == "" {
		access = "no"
	}
	return "outside input: " + inputs + "; runs commands: " + access
}

// namedTokenStore opens the integration-token store, or returns nil when it
// cannot be read (no tokens are then reported).
func namedTokenStore(dd string) *msgtoken.NamedStore {
	store, err := msgtoken.NewNamedStore(msgtoken.NamedTokenPath(dd))
	if err != nil {
		return nil
	}
	return store
}

// agentCommandAccess describes how agent a can run commands: shell_exec,
// CLI providers with permission checks bypassed, or both. It is empty when
// the agent has neither.
func agentCommandAccess(cfg *config.Config, a *config.AgentConfig) string {
	var parts []string
	if agentHasTool(a, config.ShellExecTool) {
		parts = append(parts, config.ShellExecTool)
	}
	switch cli := agentCLIBypassProviders(cfg, a); len(cli) {
	case 0:
	case 1:
		parts = append(parts, "CLI provider "+cli[0]+" with permission checks bypassed")
	default:
		parts = append(parts, "CLI providers "+joinAnd(cli)+" with permission checks bypassed")
	}
	return strings.Join(parts, ", plus ")
}

// agentOutsideInputs lists the configured paths by which input from sources
// other than the user reaches agent a, without ever exposing secret values.
func agentOutsideInputs(cfg *config.Config, a *config.AgentConfig, namedTokens *msgtoken.NamedStore) []string {
	var in []string
	if a.Message != nil && a.Message.WindowMinutes > 0 {
		in = append(in, "rotating message tokens")
	}
	if namedTokens != nil {
		if list := namedTokens.List(a.ID); len(list) > 0 {
			in = append(in, "integration tokens ("+itoa(len(list))+")")
		}
	}
	if open := openChannelsForAgent(cfg, a.ID); len(open) > 0 {
		if len(open) == 1 {
			in = append(in, "open channel "+open[0])
		} else {
			in = append(in, "open channels "+strings.Join(open, ", "))
		}
	}
	if agentHasTool(a, "web_fetch") {
		in = append(in, "web_fetch")
	}
	if agentHasTool(a, "web_search") {
		in = append(in, "web_search")
	}
	if servers := enabledMCPServersForAgent(cfg, a); len(servers) > 0 {
		in = append(in, "MCP ("+strings.Join(servers, ", ")+")")
	}
	if a.Fusion && len(a.MCPTools) > 0 {
		in = append(in, "Fusion")
	}
	if a.ClassifiersEnabled() {
		in = append(in, "classifiers")
	}
	if hasWatchedAllowedFolder(a) {
		in = append(in, "watched allowed folder")
	}
	return in
}

// openChannelsForAgent lists enabled non-webui, non-device channels whose
// allow_from contains * and that route traffic (via an explicit binding or as
// the fallback default agent) to agentID.
func openChannelsForAgent(cfg *config.Config, agentID string) []string {
	defID := defaultAgentID(cfg)
	isDefault := config.SameAgentID(agentID, defID)
	var out []string
	for _, c := range enabledChannels(cfg) {
		if !c.AnyOpen || c.Name == "webui" || c.Name == "device" {
			continue
		}
		boundHere := false
		claimedWholeElsewhere := false
		for _, b := range cfg.Bindings {
			if !strings.EqualFold(b.Match.Channel, c.Name) {
				continue
			}
			if config.SameAgentID(b.AgentID, agentID) {
				boundHere = true
				break
			}
			if b.Match.AccountID == "" && b.Match.Peer == nil && b.Match.GuildID == "" && b.Match.TeamID == "" {
				claimedWholeElsewhere = true
			}
		}
		if boundHere || (isDefault && !claimedWholeElsewhere) {
			out = append(out, c.Name)
		}
	}
	return out
}

func enabledMCPServersForAgent(cfg *config.Config, a *config.AgentConfig) []string {
	if len(a.MCPTools) == 0 {
		return nil
	}
	var out []string
	for _, name := range sortedKeys(cfg.Tools.MCP.Servers) {
		if !cfg.Tools.MCP.Servers[name].Enabled {
			continue
		}
		for _, e := range a.MCPTools {
			if _, ok := mcpEntryReach(e, name); ok {
				out = append(out, name)
				break
			}
		}
	}
	return out
}

func hasWatchedAllowedFolder(a *config.AgentConfig) bool {
	valid := a.AllowedFolderPaths()
	if len(valid) == 0 {
		return false
	}
	for _, f := range a.AllowedFolders {
		if !f.Notify {
			continue
		}
		for _, vp := range valid {
			if strings.TrimRight(strings.TrimSpace(f.Path), "/\\") == strings.TrimRight(vp, "/\\") {
				return true
			}
		}
	}
	return false
}

// agentCLIBypassProviders lists, once each, the enabled CLI providers with
// permission checks bypassed behind agent a's models (its own, else the
// defaults).
func agentCLIBypassProviders(cfg *config.Config, a *config.AgentConfig) []string {
	models := a.Models
	if len(models) == 0 {
		models = cfg.Agents.Defaults.Models
	}
	var out []string
	seen := map[string]bool{}
	for _, alias := range models {
		mc, err := cfg.GetModelConfig(alias)
		if err != nil || mc == nil || !mc.Enabled {
			continue
		}
		prov, err := cfg.GetProvider(mc.Provider)
		if err != nil || prov == nil || !modelspec.IsCLIProtocol(prov.Protocol) || !prov.BypassRestrictions {
			continue
		}
		if !seen[prov.Name] {
			seen[prov.Name] = true
			out = append(out, prov.Name)
		}
	}
	return out
}

// joinAnd joins items as prose: "a", "a and b", "a, b, and c".
func joinAnd(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	case 2:
		return items[0] + " and " + items[1]
	}
	return strings.Join(items[:len(items)-1], ", ") + ", and " + items[len(items)-1]
}
