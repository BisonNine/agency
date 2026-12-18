/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package report

import (
	"strings"

	"go.bison9.com/agency/app"
	"go.bison9.com/agency/config"
)

// moduleRows is one Check up row per module (app.ModuleList), saying whether
// its master switch is on. A module that is off names the enabled agents
// whose own switch for it is still on: they have none of its tools, which is
// what the operator needs to know when an agent says it cannot find them.
// Never marked: off is the operator's choice.
func moduleRows(cfg *config.Config) []assessRow {
	var rows []assessRow
	for _, mod := range app.ModuleList() {
		item := "Module: " + mod.Name
		if cfg.ModuleEnabled(mod.ID) {
			rows = append(rows, assessRow{false, item, "On."})
			continue
		}
		status := "Off for the whole install (Modules page)."
		if ids := agentsWithModuleSwitch(cfg, mod.ID); len(ids) > 0 {
			status += " Still on for " + strings.Join(ids, ", ") + " on the Agents page; no agent has the " + mod.Name + " tools while the module is off."
		}
		rows = append(rows, assessRow{false, item, status})
	}
	return rows
}

// agentsWithModuleSwitch lists the enabled agents whose own switch for the
// module is on. A module with no per-agent switch has none.
func agentsWithModuleSwitch(cfg *config.Config, id string) []string {
	var ids []string
	for _, a := range enabledAgents(cfg) {
		on := false
		switch id {
		case app.ModuleMaestro:
			on = a.MaestroEnabled()
		case app.ModuleForum:
			on = a.Forum
		}
		if on {
			ids = append(ids, a.ID)
		}
	}
	return ids
}

// moduleSwitch renders an agent's own switch for a module: "on", "off", or
// "on (module off)" when the agent's switch is on and the module is not, so
// the agent has none of its tools.
func moduleSwitch(cfg *config.Config, id string, agentOn bool) string {
	if agentOn && !cfg.ModuleEnabled(id) {
		return "on (module off)"
	}
	return onOff(agentOn)
}
