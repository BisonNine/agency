/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package gateway

import (
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"go.bison9.com/agency/agent"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/health"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/tools/fusion"
)

// handlerRegistrar is the channel-manager surface needed to populate the
// shared mux on boot and on config reload. Defined as an interface here only
// so a test can substitute a fake that captures the rebuilt mux.
type handlerRegistrar interface {
	RegisterHandlers(mux *http.ServeMux, healthServer *health.Server)
}

// muxSwapper is the gateway-level surface used to install a freshly-built mux
// without touching the underlying listener. Real callers pass *httpHost; tests
// substitute a fake that captures the mux for assertion.
type muxSwapper interface {
	SetMux(mux *http.ServeMux)
}

// rebuildSharedHTTPServer builds a new shared health.Server, populates a fresh
// mux with the merged WebUI routes, channel webhook handlers, and the message
// route, then atomically swaps it into the gateway's httpHost. The listener
// itself is NEVER recreated here — that lives in httpHost across reloads, so
// in-flight WebUI WebSocket connections survive a config reload.
//
// Both setupAndStartServices (boot) and restartServices (config reload) go
// through this seam so neither the message route nor the WebUI's /api/*
// routes can disappear after a reload — the route-disappears 404 bug fixed in
// e32731eb is the canonical regression.
func rebuildSharedHTTPServer(services *gatewayServices, host string, port int, cm handlerRegistrar, swapper muxSwapper, al *agent.AgentLoop) {
	services.HealthServer = health.NewServer(host, port)
	mux := buildMergedMux(services.WebServer)
	cm.RegisterHandlers(mux, services.HealthServer)
	RegisterMessageRoute(services.HealthServer, al)
	// al is always non-nil in production (boot + reload both pass the running
	// loop); the nil guard covers unit tests that exercise this seam directly.
	if al != nil {
		RegisterFusionOAuthRoutes(services.HealthServer, al.GetConfig())
	}
	swapper.SetMux(mux)
}

// RegisterFusionOAuthRoutes mounts the fusion OAuth API on the shared HTTP
// server so the agency-auth OAuth flow can deliver tokens. Like RegisterMessageRoute
// it must run on every rebuild (boot + config reload) or the routes silently
// disappear after a reload. When the fusion engine can't be built the handler is
// nil and nothing is mounted.
//
// The handler carries its own internal mux matching the full request path, so a
// Go 1.22 subtree prefix ("/api/v1/") suffices. "/ping" is mounted separately
// because agency-auth pings <external-url>/ping to verify connectivity, and it
// does not collide with the health server's /health and /ready routes.
func RegisterFusionOAuthRoutes(server *health.Server, c *config.Config) {
	h := fusion.OAuthHandler(c)
	if h == nil {
		return
	}
	server.Handle("/api/v1/", h.ServeHTTP)
	server.Handle("/ping", h.ServeHTTP)
}

// RegisterMessageRoute registers POST /api/message/{token} on the shared HTTP
// server: an authenticated way for an external party to deliver a message into
// an agent's active conversation. It must be called both during initial gateway
// boot and after every config reload, because restartServices rebuilds the
// shared mux from scratch — without re-registration the route silently
// disappears and every request returns 404. Returns 401 when no valid token is
// found.
//
// The token is a rotating per-agent token (msgtoken). Today the agent is not
// told about it, so the endpoint is dormant; it exists so a future "notify an
// agent" feature can use it without re-deriving this delivery path.
func RegisterMessageRoute(server *health.Server, agentLoop *agent.AgentLoop) {
	server.Handle("POST /api/message/{token}", func(w http.ResponseWriter, r *http.Request) {
		token := r.PathValue("token")

		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, "failed to read body", http.StatusBadRequest)
			return
		}
		content := strings.TrimSpace(string(body))
		if content == "" {
			http.Error(w, "empty body", http.StatusBadRequest)
			return
		}

		agentID, retryAfter, decision := agentLoop.CheckMessageToken(token)
		switch decision {
		case agent.MsgTokenValid:
			// Accepted — fall through to delivery below.
		case agent.MsgTokenRateLimited:
			// Round the remaining block time UP to whole seconds so Retry-After
			// never tells the caller to retry before the block actually clears.
			secs := max(int(math.Ceil(retryAfter.Seconds())), 1)
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			logger.WarnCF("message", "Rejected external message: token rate-limited",
				map[string]any{"agent": agentID, "remote_addr": r.RemoteAddr, "retry_after_s": secs})
			http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
			return
		case agent.MsgTokenInvalid:
			logger.WarnCF("message", "Rejected external message with invalid or expired token",
				map[string]any{"remote_addr": r.RemoteAddr, "body_len": len(content)})
			http.Error(w, "invalid or expired token", http.StatusUnauthorized)
			return
		}

		logger.InfoCF("message", "Accepted external message",
			map[string]any{"agent": agentID, "remote_addr": r.RemoteAddr, "body_len": len(content)})

		if err := agentLoop.HandleExternalMessage(r.Context(), agentID, content); err != nil {
			logger.WarnCF("message", "Failed to deliver external message",
				map[string]any{"agent": agentID, "error": err.Error()})
			// A missing default channel is a configuration precondition, not a
			// server fault — report it as such (with the reason) so the external
			// caller can act, instead of a bare 500.
			if errors.Is(err, agent.ErrNoDefaultChannel) || errors.Is(err, agent.ErrHumanAgent) {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			http.Error(w, "failed to deliver message", http.StatusInternalServerError)
			return
		}

		w.WriteHeader(http.StatusAccepted)
	})
}
