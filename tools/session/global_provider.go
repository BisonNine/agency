/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Package session mounts the session tools from the sessiontools package as a
// Agency tool provider. The package defines the tools with BARE names
// ("messages", "search", ...); the aggregator publishes them under the
// "session" namespace as "session_messages" and so on.
//
// This file is the only Agency-specific glue: it recovers the agent loop's
// closures and workspace from tools.ToolDeps, builds a sessiontools.Host, and
// routes the tools' diagnostics into Agency's logger.
package session

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"

	sessiontools "go.bison9.com/agent/ctxengine/tools"
	"go.bison9.com/agent/toolkit"
	"go.bison9.com/agent/toolspec"

	"go.bison9.com/agency/app"
	"go.bison9.com/agency/constants"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/tools"
)

// GlobalProvider exposes the session tools through the global layer.
var GlobalProvider globalSessionProvider

type globalSessionProvider struct{}

// Namespace/Description/Available satisfy toolspec.HostMeta. Session tools are
// always available; per-tool gating happens via the config-driven enabled map.
func (globalSessionProvider) Namespace() string   { return "session" }
func (globalSessionProvider) Description() string { return "Session history and management tools" }

func (globalSessionProvider) Available(cfg any) (bool, string) { return true, "" }

func (globalSessionProvider) RegisterTools(deps toolspec.Deps) []toolspec.ToolDefinition {
	// Recover Agency's rich, strongly-typed dependencies. A deps-free enumeration
	// (Describe) passes a zero Deps, so cd is the zero ToolDeps: the sessions
	// directory is empty and the closures are nil, and every handler reports
	// itself unavailable instead of touching disk or the agent loop.
	var cd tools.ToolDeps
	if v, ok := deps.Host.(tools.ToolDeps); ok {
		cd = v
	}

	host := sessiontools.Host{
		Compact: cd.CompactFn,
		Clear:   cd.ClearFn,
		// The tools' own lines keep the component the host has always given
		// them; the archives they open log as "memory".
		Logger: logger.SDKAs("tools", "session-tools"),
	}
	if dir := cd.EffectiveStateDir(); dir != "" {
		host.SessionsDir = filepath.Join(dir, "sessions")
	}
	if cd.SessionInfoFn != nil {
		host.SessionInfo = func(ctx context.Context, sessionKey string) (*sessiontools.SessionInfo, error) {
			info, err := cd.SessionInfoFn(ctx, sessionKey)
			if err != nil || info == nil {
				return info, err
			}
			// Static server identity so "connection info" reports the running build.
			info.Server = app.Name() + " " + app.Version()
			info.OS = runtime.GOOS + "/" + runtime.GOARCH
			return info, nil
		}
	}
	// host.SessionsDir is "" in the deps-free enumeration.
	return append(refuseClearInAsk(sessiontools.Definitions(host)), todoDefinition(host.SessionsDir))
}

// errClearInAsk refuses session_clear in an asked turn: the conversation is
// the agent's one conversation, and clearing it would hand the asker's message
// to a fresh turn the asker is not waiting for.
var errClearInAsk = errors.New("session_clear is not available while answering another agent's message")

// errClearAmbiguous refuses session_clear over the MCP host while more than
// one turn of the conversation runs: the restarted turn would have no chat to
// answer.
var errClearAmbiguous = errors.New("the conversation can't be cleared now: this agent is answering more than one conversation")

// refuseClearInAsk wraps the clear tool's handler so it is refused, as an
// expected refusal, in an asked turn (its tool channel is the ask),
// in-process and over MCP alike, and over MCP while the call can't be tied
// to one turn.
func refuseClearInAsk(defs []toolspec.ToolDefinition) []toolspec.ToolDefinition {
	for i := range defs {
		if defs[i].Name != "clear" || defs[i].Handler == nil {
			continue
		}
		next := defs[i].Handler
		defs[i].Handler = func(call *toolspec.ToolCall) (*toolspec.Result, error) {
			if toolkit.Channel(call.Ctx) == constants.AgentMessageChannel {
				return &toolspec.Result{IsError: true, ForLLM: errClearInAsk.Error(), Err: toolkit.Refusal(errClearInAsk)}, nil
			}
			if _, problem := tools.TurnChat(call.Ctx); problem == tools.ChatAmbiguous {
				return &toolspec.Result{IsError: true, ForLLM: errClearAmbiguous.Error(), Err: toolkit.Refusal(errClearAmbiguous)}, nil
			}
			return next(call)
		}
	}
	return defs
}
