/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package report

import (
	"testing"

	"go.bison9.com/agency/config"
)

// The per-agent "Shell jobs" row names the job tool's state and limits.
func TestCollectAgents_ShellJobsRow(t *testing.T) {
	cfg, env := fixtureConfig(t)
	row := func(id string) string {
		t.Helper()
		_, r := findRow(t, findTable(t, agentSub(t, collectAgents(t.Context(), cfg, env), id), "Settings"), "Shell jobs (shell_ctrl)")
		return r[1]
	}
	cfg.Agents.List[0].Tools = []string{"file_read"}
	cfg.Agents.List[1].Tools = []string{"shell_exec"}
	if got := row("alice"); got != "off" {
		t.Errorf("alice without shell_exec = %q", got)
	}
	if got, want := row("bob"), "on: 8 running at most, each stopped after 24 h, 10 MiB of output each; timeout 1 min (at most 10 min)"; got != want {
		t.Errorf("bob = %q, want %q", got, want)
	}
	cfg.Tools.Exec = config.ExecConfig{TimeoutSeconds: 90, MaxTimeoutSeconds: 3600, MaxJobs: 2, MaxJobSeconds: 7200, MaxJobOutputBytes: 512 << 10}
	if got, want := row("bob"), "on: 2 running at most, each stopped after 2 h, 512 KiB of output each; timeout 90 s (at most 1 h)"; got != want {
		t.Errorf("bob with limits set = %q, want %q", got, want)
	}
	cfg.Agents.List[1].DenyTools = []string{"shell_ctrl"}
	if got := row("bob"); got != "off (denied); commands stop at their timeout" {
		t.Errorf("bob with shell_ctrl denied = %q", got)
	}
}

func TestCollectData_ShellJobLogs(t *testing.T) {
	cfg, env := fixtureConfig(t)
	_, r := findRow(t, findTable(t, collectData(t.Context(), cfg, env), "Storage"), "Shell job logs")
	if r[1] != "<workspace>/state/shell" || r[2] != "output of each shell job; kept 7 days after the job ends; not in backups" {
		t.Errorf("row = %q", r)
	}
	cfg.Tools.Exec.JobLogDays = 2
	if _, r = findRow(t, findTable(t, collectData(t.Context(), cfg, env), "Storage"), "Shell job logs"); r[2] != "output of each shell job; kept 2 days after the job ends; not in backups" {
		t.Errorf("row with job_log_days 2 = %q", r)
	}
}

// shell_ctrl named in tools without shell_exec grants nothing; Check Up says
// so where it is listed.
func TestCollectAgents_ShellCtrlNamedAlone(t *testing.T) {
	cfg, env := fixtureConfig(t)
	cfg.Agents.List[1].Tools = []string{"file_read", "shell_ctrl"}
	m := toolMarkers(findTable(t, agentSub(t, collectAgents(t.Context(), cfg, env), "bob"), "Internal tools"))
	if m["shell_ctrl"] != "ignored (comes with shell_exec)" {
		t.Errorf("shell_ctrl marker = %q", m["shell_ctrl"])
	}
}

// agent_cancel and agent_models come with agent_spawn: Check Up lists each
// with the tool it came with, and named alone it grants nothing.
func TestCollectAgents_AgentSpawnImplies(t *testing.T) {
	for _, tool := range []string{"agent_cancel", "agent_models"} {
		cfg, env := fixtureConfig(t)
		cfg.Agents.List[1].Tools = []string{"file_read", "agent_spawn"}
		m := toolMarkers(findTable(t, agentSub(t, collectAgents(t.Context(), cfg, env), "bob"), "Internal tools"))
		if m[tool] != "yes (with agent_spawn)" {
			t.Errorf("%s marker = %q", tool, m[tool])
		}
		cfg.Agents.List[1].DenyTools = []string{tool}
		m = toolMarkers(findTable(t, agentSub(t, collectAgents(t.Context(), cfg, env), "bob"), "Internal tools"))
		if v, listed := m[tool]; listed {
			t.Errorf("%s denied, still listed as %q", tool, v)
		}
		cfg.Agents.List[1].DenyTools = nil
		cfg.Agents.List[1].Tools = []string{"file_read", tool}
		m = toolMarkers(findTable(t, agentSub(t, collectAgents(t.Context(), cfg, env), "bob"), "Internal tools"))
		if m[tool] != "ignored (comes with agent_spawn)" {
			t.Errorf("%s named alone = %q", tool, m[tool])
		}
	}
}
