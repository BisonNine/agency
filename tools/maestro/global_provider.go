/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package maestro

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"

	"github.com/tenebris-tech/alerter"
	"go.bison9.com/agent/toolspec"
	mconfig "go.bison9.com/maestro/config"
	mlogging "go.bison9.com/maestro/logging"
	mmaestro "go.bison9.com/maestro/pkg/maestro"
	"go.bison9.com/maestro/runner"

	"go.bison9.com/agency/alerts"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/fileutil"
	"go.bison9.com/agency/global"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/tools"
)

// GlobalProvider mounts Maestro under the "maestro" namespace. It is gated by the
// per-agent Maestro flag (all-or-nothing): an agent without it enabled gets no
// Maestro tools. Per-agent data lives under <workspace>/maestro.
var GlobalProvider globalMaestroProvider

type globalMaestroProvider struct{}

func (globalMaestroProvider) Namespace() string { return "maestro" }
func (globalMaestroProvider) Description() string {
	return "Maestro task orchestration: projects, playbooks, tasks, and reports"
}
func (globalMaestroProvider) Available(cfg any) (bool, string) { return true, "" }

// Suite marks Maestro as an all-or-nothing tool suite gated by the per-agent
// `maestro` flag (default off), not the per-tool allowlist.
func (globalMaestroProvider) Suite() string { return "maestro" }

func (globalMaestroProvider) RegisterTools(deps toolspec.Deps) []toolspec.ToolDefinition {
	c, ok := deps.Cfg.(*config.Config)
	var cd tools.ToolDeps
	if v, hostOK := deps.Host.(tools.ToolDeps); hostOK {
		cd = v
	}
	if !ok || c == nil {
		// Enumeration pass (no live config): Maestro is per-agent + all-or-nothing,
		// surfaced via a single agent toggle, so it is not listed in the catalog.
		return nil
	}

	// Drop the idle runners of agents the config no longer has. A temporary
	// agent (a sub-agent clone) leaves the runners alone.
	if !cd.TempAgent {
		pruneRunners(c)
	}

	// Gate on the per-agent Maestro flag.
	if !c.AgentHasMaestro(deps.AgentID) {
		return nil
	}

	// Dispatch Maestro tasks as Agency sub-agents (host owns model selection).
	// Without a sub-agent runner Maestro would fall back to its own (empty) LLM
	// config and fail every task, so refuse to expose the suite instead. Checked
	// before any directory or log file is created for the agent.
	sr, ok := deps.Spawn.(global.SyncRunner)
	if !ok || isNilRunner(sr) {
		logger.WarnCF("maestro", "no sub-agent runner for agent; maestro tools disabled",
			map[string]any{"agent": deps.AgentID})
		return nil
	}

	workspace := cd.Workspace
	if workspace == "" {
		logger.WarnCF("maestro", "no workspace for agent; maestro tools disabled",
			map[string]any{"agent": deps.AgentID})
		return nil
	}
	base := filepath.Join(workspace, "maestro")

	// Make sure the base dir exists before Maestro touches it (defensive: Prepare
	// also creates the subdirs, but never hand Maestro a missing base).
	modes := c.AgentModes(base)
	if err := fileutil.MkdirAllExact(base, modes.Dir); err != nil {
		logger.WarnCF("maestro", "failed to create maestro base dir; tools disabled",
			map[string]any{"agent": deps.AgentID, "base": base, "error": err.Error()})
		alertMaestroDisabled(deps.AgentID, base, err)
		return nil
	}

	agentCfg := cd.AgentCfg
	if agentCfg == nil {
		agentCfg = c.AgentByID(deps.AgentID)
	}
	refDirs := referenceDirsFromAllowedFolders(agentCfg)
	runCfg := runnerConfig(c.AgentMaestro(deps.AgentID))
	mcfg := mconfig.New(
		mconfig.WithBaseDir(base),
		mconfig.WithEmbeddedFS(mmaestro.EmbeddedReference),
		mconfig.WithRunner(runCfg),
		mconfig.WithReferenceDirs(refDirs),
		// What Maestro creates under base takes the agents area's modes.
		mconfig.WithFileModes(modes.Dir, modes.File),
	)
	if err := mcfg.Prepare(); err != nil {
		logger.WarnCF("maestro", "failed to prepare maestro config; tools disabled",
			map[string]any{"agent": deps.AgentID, "base": base, "error": err.Error()})
		alertMaestroDisabled(deps.AgentID, base, err)
		return nil
	}
	for _, rd := range refDirs {
		logger.InfoCF("maestro", "allowed folder available in maestro reference library",
			map[string]any{"agent": deps.AgentID, "name": rd.Mount, "path": rd.Path})
	}
	// Maestro's operational log goes to the central logger (component "maestro",
	// tagged with the agent) so it shows in the Web UI and rotates with agency.log.
	// Maestro's per-project logs are audit records and stay in the project.
	mlog := mlogging.NewWithWriter(&logWriter{agent: deps.AgentID})

	// Each dispatched prompt is one sub-agent run, bounded like a user turn.
	disp := &dispatcher{run: sr, timeout: c.Agents.Defaults.GetTurnTimeout(), agent: deps.AgentID}

	// file_import may only read what the agent's own file tools can.
	allowImport := importAllowed(c, agentCfg, workspace)

	// The runner is built here and injected, one per agent for the life of the
	// process, so a run in progress survives a config reload; this
	// registration's dispatcher is swapped into it (see runnerFor).
	// A temporary agent (a sub-agent clone acting as its source) uses the
	// source's runner as it is, without pointing it at its own dispatcher, so
	// creating, rebuilding or deleting a clone changes nothing about it.
	var (
		run  *runner.Runner
		swap *swapDispatcher
	)
	if cd.TempAgent {
		run, swap = sharedRunner(deps.AgentID, disp, mcfg, mlog)
	} else {
		run, swap = runnerFor(deps.AgentID, runnerSpec{base: base, runCfg: runCfg, refDirs: refDirs, modes: modes},
			disp, mcfg, mlog)
	}
	// A run's completion notices go to the agent's conversation through the
	// loop's late-result delivery and are confirmed to Maestro once stored, so
	// they survive a restart; without that delivery (outside the agent loop)
	// they go to the call's Notify as before.
	var (
		target  func(*toolspec.ToolCall, mmaestro.CompletionInfo) json.RawMessage
		deliver func(mmaestro.Delivery)
	)
	if cd.ResultCallback != nil {
		h := noticeHost{dataDir: c.DataDir(), base: base, run: run, deliver: cd.ResultCallback}
		target = completionTarget(h.dataDir, base, deps.AgentID, cd.ResultCallback)
		deliver = h.deliverNotice
	}
	p := &mmaestro.Provider{}
	defs := p.RegisterTools(toolspec.Deps{
		Cfg:       mcfg,
		AgentID:   deps.AgentID,
		Workspace: workspace,
		Host: mmaestro.HostDeps{
			CompletionTarget: target,
			Deliver:          deliver,
			Logger:           mlog,
			Runner:           run,
			Dispatcher:       swap,
			ImportAllowed:    allowImport,
			// Tasks may name knowledge-base records to insert into their
			// prompts only when the agent has knowledge bases.
			Knowledge: knowledgeFor(c, deps.AgentID, workspace),
			// The billing code of the work calling task_run or
			// task_dispatch, asked while the call is handled. Maestro sets
			// it on the runner, which a clone shares with its source, so it
			// resolves the caller from the call's own context.
			Billing: callerBilling(cd),
		},
	})

	// Maestro is available to sub-agents too (a worker may run its own taskset);
	// unbounded re-entry is prevented by MaxSpawnDepth in the Spawner, not by
	// withholding the tools.
	logger.InfoCF("maestro", "maestro tools enabled for agent",
		map[string]any{"agent": deps.AgentID, "tools": len(defs), "base": base, "timeout": disp.timeout.String()})
	return defs
}

// callerBilling is the billing resolver Maestro is given: the agent loop's,
// resolved from the call's own scope, else (outside the loop) this agent's.
func callerBilling(cd tools.ToolDeps) func(context.Context) string {
	if cd.CallerBilling != nil {
		return cd.CallerBilling
	}
	return cd.BillingOf
}

// isNilRunner reports whether sr is nil, including a typed nil pointer stored
// in the interface (which a plain == nil comparison would miss).
func isNilRunner(sr global.SyncRunner) bool {
	if sr == nil {
		return true
	}
	v := reflect.ValueOf(sr)
	return v.Kind() == reflect.Pointer && v.IsNil()
}

// alertMaestroDisabled reports an agent whose Maestro tools could not be set
// up; it has them enabled and gets none. Repeats per agent collapse.
func alertMaestroDisabled(agentID, base string, err error) {
	alerts.Send(alerter.Alert{
		Title:       "Maestro tools disabled",
		Description: "agent " + agentID + ": " + base + " could not be prepared, so the agent has no Maestro tools",
		Details:     err.Error(),
		EventID:     "maestro:" + agentID,
	})
}
