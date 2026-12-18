/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package report

import (
	"slices"
	"strings"

	"go.bison9.com/agent/modelspec"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/forum/forumfs"
	"go.bison9.com/agency/msgtoken"
)

// itemUntrustedExposurePrefix starts the Check Up item for an agent that
// combines untrusted external input with high-impact capabilities.
const itemUntrustedExposurePrefix = "Untrusted input with sensitive tools ("

const untrustedAgentsLink = "/agents"

// untrustedRowLink links an untrusted-exposure Check Up row to the Agents page.
func untrustedRowLink(item string) string {
	if strings.HasPrefix(item, itemUntrustedExposurePrefix) {
		return untrustedAgentsLink
	}
	return ""
}

// fileWriteTools are internal tools that modify or delete files, relevant when
// restrict_to_workspace is off.
var fileWriteTools = []string{
	"file_write", "file_edit", "file_append", "file_copy",
	"file_delete", "file_move", "file_mkdir", "file_rmdir",
	"file_edit_lines", "file_insert_lines", "file_delete_lines",
	"file_edit_bytes", "file_insert_bytes", "file_delete_bytes",
}

// untrustedExposureRows returns one marked assessment row per enabled
// non-human agent that can ingest untrusted external content while holding
// high-impact execution, exfiltration, persistence or shell-delegation
// capabilities. It never blocks the configuration; it surfaces the combination
// on both Check Up and the full report so the operator can verify it is
// intentional or split ingestion onto a restricted agent.
func untrustedExposureRows(cfg *config.Config, dd string) []assessRow {
	store, storeErr := msgtoken.NewNamedStore(msgtoken.NamedTokenPath(dd))
	if storeErr != nil {
		store = nil
	}
	agents := enabledAgents(cfg)
	shellAgents := shellAgentIDs(agents)
	var rows []assessRow
	for _, a := range agents {
		if cfg.IsHumanAgent(a.ID) {
			continue
		}
		inputs := agentUntrustedInputs(cfg, a, store)
		caps := agentHighImpactCapabilities(cfg, a, shellAgents)
		if len(inputs) == 0 || len(caps) == 0 {
			continue
		}
		status := "Receives untrusted input (" + strings.Join(inputs, ", ") +
			") and holds high-impact capabilities (" + strings.Join(caps, ", ") +
			"). Verify this is intended, or isolate untrusted ingestion in a restricted agent."
		rows = append(rows, assessRow{
			action: true,
			item:   itemUntrustedExposurePrefix + a.DisplayName() + ")",
			status: status,
		})
	}
	return rows
}

// untrustedAgentSetting summarizes an agent's untrusted input sources and
// high-impact capabilities for its subsection in the Agents section of the
// full report, highlighting the row when both are present on an enabled
// non-human agent.
func untrustedAgentSetting(cfg *config.Config, dd string, a *config.AgentConfig) (value string, highlight bool) {
	if cfg.IsHumanAgent(a.ID) {
		return "n/a (person)", false
	}
	store, storeErr := msgtoken.NewNamedStore(msgtoken.NamedTokenPath(dd))
	if storeErr != nil {
		store = nil
	}
	inputs := agentUntrustedInputs(cfg, a, store)
	caps := agentHighImpactCapabilities(cfg, a, shellAgentIDs(enabledAgents(cfg)))
	if len(inputs) == 0 {
		return "none configured", false
	}
	if len(caps) == 0 {
		return "inputs: " + strings.Join(inputs, ", ") + "; no high-impact tools", false
	}
	return "inputs: " + strings.Join(inputs, ", ") + "; high-impact capabilities: " + strings.Join(caps, ", "), a.IsEnabled()
}

func shellAgentIDs(agents []*config.AgentConfig) []string {
	var out []string
	for _, a := range agents {
		if agentHasTool(a, config.ShellExecTool) {
			out = append(out, a.ID)
		}
	}
	return out
}

// agentUntrustedInputs lists the configured untrusted or external input paths
// that reach agent a, without ever exposing secret values.
func agentUntrustedInputs(cfg *config.Config, a *config.AgentConfig, namedTokens *msgtoken.NamedStore) []string {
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

// agentHighImpactCapabilities lists the sensitive execution, unconfined-write,
// outbound-messaging, code-installation, scheduling or shell-delegation
// capabilities held by agent a.
func agentHighImpactCapabilities(cfg *config.Config, a *config.AgentConfig, shellAgents []string) []string {
	var caps []string
	if agentHasTool(a, config.ShellExecTool) {
		caps = append(caps, config.ShellExecTool)
	}
	if cli := agentCLIBypassProviders(cfg, a); len(cli) > 0 {
		caps = append(caps, "CLI bypass ("+strings.Join(cli, ", ")+")")
	}
	if !cfg.Agents.Defaults.RestrictToWorkspace && slices.ContainsFunc(fileWriteTools, func(t string) bool { return agentHasTool(a, t) }) {
		caps = append(caps, "unconfined file writes")
	}
	if agentHasTool(a, "msg_send") {
		caps = append(caps, "msg_send")
	}
	if agentHasTool(a, "msg_send_file") {
		caps = append(caps, "msg_send_file")
	}
	if agentHasTool(a, "skill_install") {
		caps = append(caps, "skill_install")
	}
	if agentHasTool(a, "cron_schedule") {
		caps = append(caps, "cron_schedule")
	}
	canDelegate := agentHasTool(a, "agent_spawn") || agentHasTool(a, "agent_message") ||
		(cfg.ForumOn(a) && !a.IsToolDenied(forumfs.LaunchTool))
	if canDelegate && !agentHasTool(a, config.ShellExecTool) && a.Subagents != nil && slices.ContainsFunc(shellAgents, a.Subagents.Allows) {
		caps = append(caps, "delegation to shell agent")
	}
	return caps
}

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
