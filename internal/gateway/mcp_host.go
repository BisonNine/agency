/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package gateway

import (
	"fmt"
	"os"

	"github.com/tenebris-tech/alerter"

	"go.bison9.com/agency/agent"
	"go.bison9.com/agency/app"
	"go.bison9.com/agency/bus"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/mcpserver"
	"go.bison9.com/agency/servicetoken"
	"go.bison9.com/agency/tools"
)

// mcpVisibilityList resolves a per-endpoint tools/list visibility filter. Empty
// means "advertise the full union of every agent's allowed tools" ("*") — parity
// with the internal API path, gated per-agent at execution time (tools/call
// resolves the session_token and enforces that agent's config + ACL). A non-empty
// list coarsely narrows what the endpoint advertises; to expose NO tools, disable
// mcp_host instead.
func mcpVisibilityList(patterns []string) []string {
	if len(patterns) > 0 {
		return patterns
	}
	return []string{"*"}
}

// startMCPServer starts the MCP server if enabled and wires it into services
// and the agent loop. Called on both initial startup and config reload.
func startMCPServer(cfg *config.Config, agentLoop *agent.AgentLoop, msgBus *bus.MessageBus, services *gatewayServices) error {
	if !cfg.MCPHostEffectivelyEnabled() {
		return nil
	}
	autoStarted := !cfg.MCPHost.Enabled
	defaultAgent := agentLoop.GetRegistry().Default()
	if defaultAgent == nil || defaultAgent.Tools == nil {
		logger.WarnC("mcpserver", "MCP host enabled but no default agent registry available — skipping start")
		return nil
	}

	agentRegistries, agentWorkspaces := configAgentTools(agentLoop)
	ensureSessionTokenStore(services, agentLoop)

	srv, err := mcpserver.New(
		mcpserver.WithSessionTokenStore(services.SessionTokens),
		mcpserver.WithAgentRegistries(agentRegistries),
		// A sub-agent clone on a CLI provider calls its tools back through the
		// host under its own id; clones are created after the host starts.
		mcpserver.WithAgentLookup(tempAgentTools(agentLoop)),
		mcpserver.WithTaskRegistrar(agentLoop.TaskRegistrar),
		mcpserver.WithAgentWorkspaces(agentWorkspaces),
		mcpserver.WithListen(cfg.MCPHost.Listen),
		mcpserver.WithEndpointPath(cfg.MCPHost.EndpointPath),
		mcpserver.WithInternalAllowlist(mcpVisibilityList(cfg.MCPHost.InternalTools)),
		mcpserver.WithExternalAllowlist(mcpVisibilityList(cfg.MCPHost.ExternalTools)),
		mcpserver.WithMessageBus(msgBus),
		mcpserver.WithToolActivityNotifier(agentLoop.ToolActivityLine),
		// A tool's own output reaches the chat only with stream_tool_activity,
		// as in the agent loop.
		mcpserver.WithToolOutput(func() bool { return agentLoop.GetConfig().Agents.Defaults.StreamToolActivity }),
		mcpserver.WithAlerter(agentLoop.Alerter()),
		mcpserver.WithOnServeError(services.fatal.handlerFor("mcpserver")),
	)
	if err != nil {
		return fmt.Errorf("error creating MCP server: %w", err)
	}
	// Tokens are loaded before the listener opens, so a request that reaches
	// the host never finds a valid token missing.
	registerTestSessionToken(agentLoop, srv)

	// Load persisted long-lived service tokens (agency token CLI) into the store.
	// Runs at boot and on every config reload (this function rebuilds the server);
	// the file watcher in the main loop also re-syncs on demand.
	syncServiceTokensFromDisk(cfg, agentLoop, srv)

	if err := srv.Start(); err != nil {
		return fmt.Errorf("error starting MCP server: %w", err)
	}
	services.MCPServer = srv
	// The host catalogue follows the agent registries from here on: when an
	// external MCP server's tools are re-registered, the loop asks the host to
	// refresh, so a renamed tool reaches external clients without a restart.
	agentLoop.SetMCPHost(srv)

	logger.InfoCF("mcpserver", "MCP host started",
		map[string]any{
			"listen":       srv.Listen(),
			"endpoint":     srv.EndpointPath(),
			"auto_enabled": autoStarted,
		})

	return nil
}

// configAgentTools returns the tool registry and workspace of every config
// agent, by id.
func configAgentTools(agentLoop *agent.AgentLoop) (map[string]*tools.ToolRegistry, map[string]string) {
	agentRegistries := make(map[string]*tools.ToolRegistry)
	agentWorkspaces := make(map[string]string)
	for _, agentID := range agentLoop.GetRegistry().List() {
		a, ok := agentLoop.GetRegistry().Get(agentID)
		if !ok || a.Tools == nil {
			continue
		}
		agentRegistries[agentID] = a.Tools
		agentWorkspaces[agentID] = a.Workspace
	}
	return agentRegistries, agentWorkspaces
}

// ensureSessionTokenStore creates the process-wide session-token store on
// first use and hands it to the agent loop.
func ensureSessionTokenStore(services *gatewayServices, agentLoop *agent.AgentLoop) {
	if services.SessionTokens != nil {
		return
	}
	services.SessionTokens = mcpserver.NewSessionTokenStore()
	// A sub-agent clone's late async results go to its source agent.
	services.SessionTokens.SetHomeResolver(func(agentID string) string {
		reg := agentLoop.GetRegistry()
		if !reg.IsTemp(agentID) {
			return ""
		}
		return reg.HomeID(agentID)
	})
	agentLoop.SetSessionTokenIssuer(services.SessionTokens)
}

// tempAgentTools looks up a temporary agent's tool registry by id.
func tempAgentTools(agentLoop *agent.AgentLoop) func(agentID string) (*tools.ToolRegistry, bool) {
	return func(agentID string) (*tools.ToolRegistry, bool) {
		reg := agentLoop.GetRegistry()
		if !reg.IsTemp(agentID) {
			return nil, false
		}
		a, ok := reg.Get(agentID)
		if !ok || a.Tools == nil {
			return nil, false
		}
		return a.Tools, true
	}
}

// registerTestSessionToken registers AGENCY_MCP_TEST_TOKEN, when set, as a
// session token of the default agent (for the integration tests).
func registerTestSessionToken(agentLoop *agent.AgentLoop, srv *mcpserver.MCPServer) {
	testTok := os.Getenv("AGENCY_MCP_TEST_TOKEN")
	if testTok == "" {
		return
	}
	defaultAgentID := agentLoop.GetRegistry().DefaultID()
	if defaultAgentID == "" {
		logger.WarnC("mcpserver", "AGENCY_MCP_TEST_TOKEN set but no default agent found — skipping registration")
		return
	}
	if da, ok := agentLoop.GetRegistry().Get(defaultAgentID); ok && da != nil {
		srv.SessionTokens().Register(testTok, defaultAgentID, "test-session", da.SessionsDir())
		logger.InfoCF("mcpserver", "Test session token registered",
			map[string]any{"agent": defaultAgentID})
	}
}

// syncServiceTokensFromDisk loads the persisted per-agent service tokens and
// reconciles them into the live store (registers present, revokes removed),
// each bound to its agent's dedicated headless service session. Unknown agents
// are skipped. Used at boot and by the service-token file watcher, so a
// `agency token` change activates without a restart. A missing/empty file is
// normal (it clears any previously-loaded service tokens).
func syncServiceTokensFromDisk(cfg *config.Config, agentLoop *agent.AgentLoop, srv *mcpserver.MCPServer) {
	if srv == nil || cfg == nil {
		return
	}
	path := servicetoken.Path(cfg.DataDir())
	tokens, err := servicetoken.Load(path)
	if err != nil {
		logger.WarnCF("mcpserver", "failed to load service tokens; skipping",
			map[string]any{"path": path, "error": err.Error()})
		agentLoop.Alerter().Send(alerter.Alert{
			Title:       "Service tokens not loaded",
			Description: path + ": external MCP clients using `" + app.BinaryName() + " token` credentials are rejected (or keep the previously loaded set) until the file is fixed",
			Details:     err.Error(),
			EventID:     "service-tokens",
		})
		return
	}
	srv.SessionTokens().SyncServiceTokens(tokens, func(agentID string) string {
		da, ok := agentLoop.GetRegistry().GetConfigured(agentID)
		if !ok || da == nil {
			logger.WarnCF("mcpserver", "service token for unknown agent; skipping",
				map[string]any{"agent": agentID})
			return ""
		}
		return da.SessionsDir()
	})
}
