/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package api

import (
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/tenebris-tech/alerter"

	"go.bison9.com/agency/channels/device"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/internal/mcpreg"
	"go.bison9.com/agency/internal/tlscert"
	"go.bison9.com/agency/web/backend/middleware"
)

// Handler serves HTTP API requests.
type Handler struct {
	configPath   string
	serverPort   int
	serverPublic bool

	// store is the live configuration every handler reads and writes: one
	// in-memory config, saved under a lock, shared with the gateway when it
	// passes its own store in (NewHandlerWithStore). NewHandler(configPath)
	// opens one from the file on first use; a load failure is reported to that
	// request and retried by the next.
	storeMu sync.Mutex
	store   *config.Store

	// lanIPv4s lists this machine's LAN addresses for the device pairing
	// code; nil means device.LANIPv4s (tests set it).
	lanIPv4s func() []string

	// encryptedMatrixRooms lists the Matrix rooms seen to be encrypted for
	// Check Up; nil means matrix.EncryptedRooms (tests set it).
	encryptedMatrixRooms func() []string

	// reloadTrigger, when set by the gateway, forces an immediate config reload
	// (bypassing the mtime-debounce). Guarded because it's set at startup on one
	// goroutine and read on HTTP-handler goroutines.
	reloadMu      sync.Mutex
	reloadTrigger func() error
	// alertsPath is the alerts log the gateway writes (SetAlertsPath); empty
	// when alerting is disabled. Guarded by reloadMu.
	alertsPath string
	// alerter raises operator alerts from handlers (SetAlerter); a no-op until
	// the gateway sets it. Guarded by reloadMu.
	alerter alerter.Alerter
	// msgTokenLoop is the live AgentLoop the message-token endpoints operate on
	// (injected via SetMessageTokenLoop). Guarded by reloadMu since it is set at
	// startup on one goroutine and read on HTTP-handler goroutines.
	msgTokenLoop messageTokenLoop
	// secmsgLinker resolves a configured secmsg channel name to its live linker
	// so the WebUI QR pairing panel can reach the running channel instance
	// (injected via SetSecMsgLinker). Guarded by reloadMu like the fields above.
	secmsgLinker SecMsgLinkerLookup
	// deviceDisconnect closes a removed device's open connections on the
	// running device channel (SetDeviceDisconnector). Guarded by reloadMu.
	deviceDisconnect func(deviceID string)
	// mcpStatusLoop is the live AgentLoop the MCP status endpoint reads outbound
	// connection state from (injected via SetMCPStatusLoop). Guarded by reloadMu.
	mcpStatusLoop mcpStatusLoop
	// sessionReleaser closes the running loop's handles on a session before
	// DELETE /api/sessions removes its archive (SetSessionReleaser). Nil until
	// the gateway sets it. Guarded by reloadMu.
	sessionReleaser func(sessionKey string) error
	// auth is the gateway's login session store (SetAuth); nil until the
	// gateway sets it, which the auth endpoints report as "no admin account".
	// Guarded by reloadMu.
	auth *middleware.AuthStore
	// loginLimiter applies the failed-login lockout. Owned by the handler for
	// its lifetime; safe for concurrent use.
	loginLimiter *middleware.LoginLimiter
	// bootListeners and tlsManager are the running gateway's listener
	// settings and HTTPS certificate manager (SetBootListeners,
	// SetTLSManager; see tls.go). Guarded by reloadMu.
	bootListeners *config.ListenerSettings
	tlsManager    *tlscert.Manager
	// proxyWatch records forwarded requests from a proxy that is not trusted
	// (SetProxyWatch); nil until the gateway sets it. Guarded by reloadMu.
	proxyWatch *middleware.ProxyWatch
	// restartHook is the gateway's clean-shutdown-and-exit path (SetRestart);
	// nil until the gateway sets it. serviceManagedFn overrides the
	// service-manager check in tests; nil means the real environment check.
	// Both guarded by reloadMu.
	restartHook      func()
	serviceManagedFn func() bool

	// deviceStore caches the pairing DB handle. It used to be opened and closed
	// per request, which re-ran the WAL pragma, the schema and a failing
	// ALTER TABLE on every call and raced the device channel for the same file.
	// deviceStorePath records which file the cached handle belongs to, so a data
	// dir change on config reload reopens rather than serving the old database.
	deviceMu        sync.Mutex
	deviceStore     *device.Store
	deviceStorePath string

	// registrar registers the tool server in the CLIs; nil means the shared
	// one for the service user's CLIs (cliRegistrar). Tests set it.
	registrar *mcpreg.Registrar
}

// SetReloadTrigger wires the gateway's force-reload function into the handler so
// POST /api/gateway/reload can apply config changes immediately.
func (h *Handler) SetReloadTrigger(fn func() error) {
	h.reloadMu.Lock()
	h.reloadTrigger = fn
	h.reloadMu.Unlock()
}

func (h *Handler) reloadFunc() func() error {
	h.reloadMu.Lock()
	defer h.reloadMu.Unlock()
	return h.reloadTrigger
}

// SetAlerter routes the handlers' operator alerts to a; nil restores the no-op.
func (h *Handler) SetAlerter(a alerter.Alerter) {
	h.reloadMu.Lock()
	h.alerter = a
	h.reloadMu.Unlock()
}

func (h *Handler) alerterRef() alerter.Alerter {
	h.reloadMu.Lock()
	defer h.reloadMu.Unlock()
	if h.alerter == nil {
		return alerter.Nop{}
	}
	return h.alerter
}

// NewHandler creates an API handler that opens its own config.Store on
// configPath. The gateway uses NewHandlerWithStore so the API and the gateway
// share one in-memory configuration; this constructor serves tests and tools
// that have only the path.
func NewHandler(configPath string) *Handler {
	return &Handler{
		configPath:   configPath,
		serverPort:   config.DefaultGatewayPort,
		loginLimiter: middleware.NewLoginLimiter(time.Now),
	}
}

// NewHandlerWithStore creates an API handler on an existing config store, so
// every handler reads and writes the same configuration the gateway runs on.
func NewHandlerWithStore(store *config.Store) *Handler {
	h := NewHandler(store.Path())
	h.store = store
	return h
}

// configStore returns the handler's config store, opening it from configPath
// on first use when none was injected.
func (h *Handler) configStore() (*config.Store, error) {
	h.storeMu.Lock()
	defer h.storeMu.Unlock()
	if h.store != nil {
		return h.store, nil
	}
	st, err := config.NewStore(h.configPath)
	if err != nil {
		return nil, err
	}
	h.store = st
	return st, nil
}

// currentConfig returns the live configuration. It is shared: read it, do not
// change it — changes go through updateConfig.
func (h *Handler) currentConfig() (*config.Config, error) {
	st, err := h.configStore()
	if err != nil {
		return nil, err
	}
	return st.Current(), nil
}

// updateConfig applies fn to the live configuration under the store's write
// lock, saving and publishing the result (see config.Store.Update), and records
// one config_write audit row naming the top-level keys the save changed. A
// callback that fails, or reports config.ErrUnchanged, records nothing; so does
// a save made outside a request (r is nil).
func (h *Handler) updateConfig(r *http.Request, fn func(cfg *config.Config) error) error {
	st, err := h.configStore()
	if err != nil {
		return err
	}
	var keys []string
	saved := false
	err = st.Update(func(cfg *config.Config) error {
		// cfg is the store's private clone; snapshot it before fn changes
		// (or, for PUT /api/config, replaces) it.
		before := topLevelJSON(cfg)
		if ferr := fn(cfg); ferr != nil {
			return ferr
		}
		keys = diffTopLevelKeys(before, topLevelJSON(cfg))
		saved = true
		return nil
	})
	if err == nil && saved && r != nil {
		recordConfigWrite(r, keys)
	}
	return err
}

// httpError is an error raised inside an updateConfig callback that already
// knows how the request should fail (a 404 for an index out of range, a 400
// for a validation failure). writeUpdateError sends it as-is.
type httpError struct {
	status int
	msg    string
}

func (e *httpError) Error() string { return e.msg }

func badRequest(format string, args ...any) error {
	return &httpError{status: http.StatusBadRequest, msg: fmt.Sprintf(format, args...)}
}

func notFound(format string, args ...any) error {
	return &httpError{status: http.StatusNotFound, msg: fmt.Sprintf(format, args...)}
}

func conflict(format string, args ...any) error {
	return &httpError{status: http.StatusConflict, msg: fmt.Sprintf(format, args...)}
}

// writeUpdateError reports an updateConfig failure as JSON {"errors": [...]}:
// an *httpError carries its own status, a *config.ValidationError is the
// client's doing (400, one entry per refusal), anything else is a failed save
// (500). Every 400 is in the validation_error shape validateConfig findings
// use.
func writeUpdateError(w http.ResponseWriter, err error) {
	if herr, ok := errors.AsType[*httpError](err); ok {
		if herr.status == http.StatusBadRequest {
			writeValidationErrors(w, []string{herr.msg})
			return
		}
		writeJSON(w, herr.status, map[string]any{"errors": []string{herr.msg}})
		return
	}
	if verr, ok := errors.AsType[*config.ValidationError](err); ok {
		writeValidationErrors(w, verr.Messages())
		return
	}
	writeJSON(w, http.StatusInternalServerError, map[string]any{
		"errors": []string{fmt.Sprintf("Failed to save config: %v", err)},
	})
}

// writeValidationErrors answers 400 with one entry per refused setting.
func writeValidationErrors(w http.ResponseWriter, errs []string) {
	writeJSON(w, http.StatusBadRequest, map[string]any{
		"status": "validation_error",
		"errors": errs,
	})
}

// SetServerOptions stores the current backend listen options. serverPublic
// mirrors the gateway's all-interfaces bind and feeds the WebUI WebSocket URL
// host (see gateway_host.go); serverPort records the active listen port.
func (h *Handler) SetServerOptions(port int, public bool) {
	h.serverPort = port
	h.serverPublic = public
}

// RegisterRoutes binds all API endpoint handlers to the ServeMux.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	// Login, logout and session status (exempt from the auth middleware)
	h.registerAuthRoutes(mux)

	// Config CRUD
	h.registerConfigRoutes(mux)

	// WebUI Channel (WebSocket chat)
	h.registerWebUIRoutes(mux)

	// Gateway process lifecycle
	h.registerGatewayRoutes(mux)

	// Session erase (DELETE /api/sessions)
	h.registerSessionRoutes(mux)

	// Cognitive-memory browser (read-only)
	h.registerMemoryRoutes(mux)

	// OAuth login and credential management

	// Named provider management
	h.registerProviderRoutes(mux)

	// Model list management
	h.registerModelRoutes(mux)

	// Channel catalog (for frontend navigation/config pages)
	h.registerChannelRoutes(mux)

	// SecMsg (secure-messaging daemon) device linking / QR pairing
	h.registerSecMsgRoutes(mux)

	// Outbound MCP client connection status (live health of external servers)
	h.registerMCPStatusRoutes(mux)

	// Skills and tools support/actions
	h.registerSkillRoutes(mux)
	h.registerCardRoutes(mux)

	// Running Agency build version (shown in the WebUI sidebar footer)
	h.registerVersionRoutes(mux)

	// Configuration report (PDF)
	h.registerReportRoutes(mux)

	// Audit log (tool calls, config writes, auth events)
	h.registerAuditRoutes(mux)

	// Agent tool catalog
	h.registerAgentRoutes(mux)

	// CLI-agent detection (claude/codex/gemini on PATH) for the setup wizard
	h.registerSystemCLIRoutes(mux)
	h.registerSystemStatusRoutes(mux)
	h.registerSystemRestartRoutes(mux)

	// First-run setup status (drives the wizard redirect)
	h.registerSetupStatusRoutes(mux)

	// External-device gateway onboarding + pairing management
	h.registerDeviceRoutes(mux)

	// Named message-API tokens (per-agent, long-lived webhook tokens)
	h.registerMessageTokenRoutes(mux)

	// Task models: the models used for single calls, one ordered list per use
	h.registerTaskModelRoutes(mux)
	h.registerModuleRoutes(mux)

	// HTTP/HTTPS listener settings, certificate check and regeneration
	h.registerTLSRoutes(mux)
}
