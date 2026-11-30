/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

// Package forum mounts the forum package's tools under the "forum" namespace
// (forum_models, forum_launch, ...), gated by the agent's `forum` switch, and
// supplies the per-agent forum.ToolHost: the caller's scope
// (<workspace>/forums), the refusal inside a forum turn, and the agent's own
// file-read permissions for source files.
package forum

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"

	"go.bison9.com/agent/toolspec"

	"go.bison9.com/agency/config"
	forumpkg "go.bison9.com/agency/forum"
	"go.bison9.com/agency/forum/forumfs"
	"go.bison9.com/agency/global"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/tools"
	toolsagents "go.bison9.com/agency/tools/agents"
	"go.bison9.com/agency/tools/files"
)

// Suite is the forum suite's name: the per-agent switch (`forum`) and the
// tool-name prefix.
const Suite = "forum"

// service is the process's one forum service (SetService).
var service atomic.Pointer[forumpkg.Service]

// SetService installs the forum service the tools run on. The gateway calls
// it once, before the agent loop builds any agent's tools; without it no
// agent gets forum tools.
func SetService(svc *forumpkg.Service) { service.Store(svc) }

// GlobalProvider mounts the forum tools. It is an all-or-nothing suite gated
// by the per-agent `forum` switch (default off).
var GlobalProvider globalForumProvider

type globalForumProvider struct{}

func (globalForumProvider) Namespace() string { return Suite }
func (globalForumProvider) Description() string {
	return "Forums: set up and run structured discussions among agents"
}
func (globalForumProvider) Available(any) (bool, string) { return true, "" }

// Suite marks the forum tools as a suite gated by the agent's `forum` switch.
func (globalForumProvider) Suite() string { return Suite }

func (globalForumProvider) RegisterTools(deps toolspec.Deps) []toolspec.ToolDefinition {
	c, ok := deps.Cfg.(*config.Config)
	if !ok || c == nil {
		// Enumeration pass: the suite is one toggle, not catalogue entries.
		return nil
	}
	if !c.AgentSuiteEnabled(deps.AgentID, Suite) {
		return nil
	}
	host, ok := deps.Host.(tools.ToolDeps)
	if !ok || host.TempPurpose == tools.TempPurposeForum {
		// A forum participant never gets forum tools (Scope refuses them
		// too, should one be called through another path).
		return nil
	}
	svc := service.Load()
	if svc == nil {
		// Only the gateway runs forums (`agency agent` has no service).
		logger.DebugCF("forum", "no forum service in this process; no forum tools",
			map[string]any{"agent": deps.AgentID})
		return nil
	}
	if host.Workspace == "" {
		logger.WarnCF("forum", "no workspace for agent; forum tools disabled",
			map[string]any{"agent": deps.AgentID})
		return nil
	}
	return forumpkg.Tools(svc, &toolHost{
		cfg:       c,
		agentID:   deps.AgentID,
		workspace: host.Workspace,
		purpose:   host.TempPurpose,
		billing:   host.BillingOf,
		origin:    host.OriginOf,
	})
}

// toolHost is forum.ToolHost for one agent instance. agentID is the identity
// its tools act as (a clone's is its source's); purpose marks a temporary
// agent a forum created.
type toolHost struct {
	cfg       *config.Config
	agentID   string
	workspace string
	purpose   string
	// billing is the billing code of the work making a call, origin its
	// origin.
	billing func(context.Context) string
	origin  func(context.Context) string
}

var _ forumpkg.ToolHost = (*toolHost)(nil)

// Scope refuses a call by a temporary agent a forum created with
// forum.ErrForumTurn, a call from a turn at the maximum sub-agent depth
// (where every forum ask runs) with forum.ErrForumDepth, and a call by an
// agent without the `forum` switch; otherwise it is the agent and its
// <workspace>/forums.
func (h *toolHost) Scope(call *toolspec.ToolCall) (forumpkg.Scope, error) {
	if h.purpose == tools.TempPurposeForum {
		return forumpkg.Scope{}, fmt.Errorf("agent %s is a forum participant: %w", h.agentID, forumpkg.ErrForumTurn)
	}
	if call != nil && call.Ctx != nil {
		if depth, limit := toolsagents.SpawnDepth(call.Ctx), h.cfg.Agents.Defaults.GetMaxSubagentDepth(); depth >= limit {
			return forumpkg.Scope{}, fmt.Errorf("agent %s at sub-agent depth %d of %d: %w", h.agentID, depth, limit, forumpkg.ErrForumDepth)
		}
	}
	if !h.cfg.AgentSuiteEnabled(h.agentID, Suite) {
		return forumpkg.Scope{}, fmt.Errorf("forum tools are not enabled for agent %s", h.agentID)
	}
	base, err := filepath.Abs(filepath.Join(h.workspace, forumfs.BaseDirName))
	if err != nil {
		return forumpkg.Scope{}, fmt.Errorf("forum directory of agent %s: %w", h.agentID, err)
	}
	scope := forumpkg.Scope{AgentID: h.agentID, BaseDirectory: base, Billing: global.DefaultBilling}
	if h.billing != nil && call != nil && call.Ctx != nil {
		scope.Billing = h.billing(call.Ctx)
	}
	if h.origin != nil && call != nil && call.Ctx != nil {
		scope.OriginAgent = h.origin(call.Ctx)
	}
	return scope, nil
}

// ResolveFile resolves ref the way the agent's file tools would read it:
// relative to the workspace (maestro/... included), or absolute in one of its
// allowed folders.
func (h *toolHost) ResolveFile(agentID, ref string) (string, error) {
	if err := h.same(agentID); err != nil {
		return "", err
	}
	abs, err := files.NewReader(h.cfg, h.workspace).Resolve(ref)
	if err != nil {
		return "", errors.New("the agent may not read it or it does not exist")
	}
	return abs, nil
}

// ReadAllowed reports whether the agent's file tools may read absPath.
func (h *toolHost) ReadAllowed(agentID, absPath string) error {
	if err := h.same(agentID); err != nil {
		return err
	}
	err := files.NewReader(h.cfg, h.workspace).Allowed(absPath)
	switch {
	case err == nil, errors.Is(err, fs.ErrNotExist):
		// Permission holds; a missing file is the caller's to report.
		return nil
	default:
		return errors.New("its file permissions do not allow it")
	}
}

// OpenFile opens absPath through the agent's file sandbox (files.Reader.Open).
func (h *toolHost) OpenFile(agentID, absPath string) (*os.File, error) {
	if err := h.same(agentID); err != nil {
		return nil, err
	}
	f, err := files.NewReader(h.cfg, h.workspace).Open(absPath)
	if err != nil {
		return nil, errors.New("the agent may not read it or it does not exist")
	}
	return f, nil
}

// same refuses a question about any agent but the one the host is for.
func (h *toolHost) same(agentID string) error {
	if !config.SameAgentID(agentID, h.agentID) {
		return fmt.Errorf("agent %s is not agent %s", agentID, h.agentID)
	}
	return nil
}
