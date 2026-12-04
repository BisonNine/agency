/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Package cogmem mounts the cognitive-memory tools from the agent SDK's cogmem
// package (go.bison9.com/agent/cogmem/tools) as an Agency tool provider. It
// defines the tools with BARE names ("domain_get", "memory_create", ...); the
// aggregator publishes them under the "cogmem" namespace as
// "cogmem_domain_get" and so on.
//
// Every tool operates on the agent's one memory, <state dir>/cogmem: the
// workspace for a config agent, the agent's own directory for a temporary one
// (a sub-agent clone works on its snapshot of its source's memory there, and
// never reaches the source's). Cognitive memory is ON by default: every agent
// gets these tools unless its `cogmem` flag is false.
package cogmem

import (
	cogmemtools "go.bison9.com/agent/cogmem/tools"
	"go.bison9.com/agent/toolspec"

	"go.bison9.com/agency/cogmemhost"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/tools"
)

// GlobalProvider exposes the cognitive-memory tools through the global layer.
var GlobalProvider globalCogmemProvider

type globalCogmemProvider struct{}

// Namespace/Description/Available satisfy toolspec.HostMeta. The tools are always
// available (the store is created on demand); access is gated per-agent via the
// cogmem suite flag.
func (globalCogmemProvider) Namespace() string { return "cogmem" }

func (globalCogmemProvider) Description() string {
	return "Cognitive memory: durable domains and hooks"
}

func (globalCogmemProvider) Available(cfg any) (bool, string) { return true, "" }

// Suite marks cognitive memory as an all-or-nothing tool suite gated by the
// per-agent `cogmem` flag (default ON), not the per-tool allowlist.
func (globalCogmemProvider) Suite() string { return "cogmem" }

// consolidateTrigger is installed by the gateway once the background
// consolidation manager is running. Nil until then, in which case the
// consolidate tool reports that no worker is available.
var consolidateTrigger func(agentID, sessionKey string)

// SetConsolidateTrigger installs the (non-blocking) consolidation trigger.
func SetConsolidateTrigger(fn func(agentID, sessionKey string)) { consolidateTrigger = fn }

func (globalCogmemProvider) RegisterTools(deps toolspec.Deps) []toolspec.ToolDefinition {
	// Recover Agency's rich, strongly-typed dependencies. A deps-free enumeration
	// (Describe) passes a zero Deps, so cd is the zero ToolDeps and workspace is
	// empty — handlers guard on an empty session/workspace and never touch disk
	// during cataloguing.
	var cd tools.ToolDeps
	if v, ok := deps.Host.(tools.ToolDeps); ok {
		cd = v
	}
	workspace := cd.Workspace
	// Config is needed to validate a memory's file attachment against the agent's
	// read permissions; nil during deps-free enumeration, where no handler runs.
	var cfg *config.Config
	if v, ok := deps.Cfg.(*config.Config); ok {
		cfg = v
	}

	dir := cogmemhost.Dir(cd.EffectiveStateDir())
	modes := config.Modes{Dir: config.DefaultDirMode, File: config.DefaultFileMode}
	if cfg != nil {
		modes = cfg.AgentModes(dir)
	}
	host := cogmemtools.Host{
		Dir:          dir,
		Workspace:    workspace,
		StoreOptions: cogmemhost.StoreOptions(modes),
		CheckAttachment: func(ref string) (int64, error) {
			return cogmemhost.Check(cfg, workspace, ref)
		},
	}
	// An ephemeral memory (a sub-agent's snapshot of its source's memory) is
	// never consolidated: nothing is observed into it and it is deleted with
	// the sub-agent.
	if !cd.EphemeralMemory {
		// Read the trigger at call time, not registration time: the gateway
		// installs it after the tool providers are registered.
		host.Consolidate = func(agentID, sessionKey string) {
			if consolidateTrigger != nil {
				consolidateTrigger(agentID, sessionKey)
			}
		}
	}
	return cogmemtools.Definitions(host)
}
