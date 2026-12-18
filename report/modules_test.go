/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package report

import (
	"testing"

	"go.bison9.com/agency/app"
	"go.bison9.com/agency/forum/forumfs"
)

// Check up has one row per module. On, it says so; off, it names the agents
// whose own switch is still on, and the agent's section shows the switch as
// "on (module off)" and no longer lists the module's tools or folder.
func TestAssessment_ModuleRows(t *testing.T) {
	cfg, env := fixtureConfig(t)
	cfg.Agents.List[1].Forum = true // bob
	s := collectAssessment(t.Context(), cfg, env)
	for _, mod := range app.ModuleList() {
		if r := assessmentRow(t, s, "Module: "+mod.Name); r[0] != "" || r[2] != "On." {
			t.Errorf("%s row with no modules block = %v", mod.Name, r)
		}
	}
	tools := toolMarkers(findTable(t, agentSub(t, collectAgents(t.Context(), cfg, env), "bob"), "Internal tools"))
	if tools[forumfs.LaunchTool] == "" {
		t.Fatalf("forum on: %s is not listed for bob (%v)", forumfs.LaunchTool, tools)
	}

	off, err := cfg.Modules.With(app.ModuleForum, false)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Modules = &off
	s = collectAssessment(t.Context(), cfg, env)
	r := assessmentRow(t, s, "Module: Forum")
	if r[0] != "" {
		t.Errorf("a module the operator turned off is marked: %v", r)
	}
	contains(t, r[2], "Off for the whole install", "forum row")
	contains(t, r[2], "Still on for bob", "forum row")
	if r := assessmentRow(t, s, "Module: Maestro"); r[2] != "On." {
		t.Errorf("Maestro row with only Forum off = %v", r)
	}
	bob := agentSub(t, collectAgents(t.Context(), cfg, env), "bob")
	if _, row := findRow(t, findTable(t, bob, "Settings"), "Forum (sets up forums with other agents)"); row[1] != "on (module off)" {
		t.Errorf("bob's forum setting = %q", row[1])
	}
	if tools := toolMarkers(findTable(t, bob, "Internal tools")); tools[forumfs.LaunchTool] != "" {
		t.Errorf("forum module off: %s still listed for bob", forumfs.LaunchTool)
	}

	// Off with no agent using it: no agent list.
	cfg.Agents.List[1].Forum = false
	if r := assessmentRow(t, collectAssessment(t.Context(), cfg, env), "Module: Forum"); r[2] != "Off for the whole install (Modules page)." {
		t.Errorf("forum row with no agent using it = %q", r[2])
	}
}
