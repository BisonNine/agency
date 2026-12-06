/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package webui

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"go.bison9.com/agency/bus"
	"go.bison9.com/agency/channels"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/identity"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/utils"
)

// webuiConn represents a single WebSocket connection.
type webuiConn struct {
	id        string
	conn      *websocket.Conn
	sessionID string
	// username is the WebUI login account that opened the connection; empty
	// when it was opened with the channel token instead of a session.
	username string
	writeMu  sync.Mutex
	closed   atomic.Bool
}

// errConnClosed is returned by writeJSON on a connection already closed.
var errConnClosed = errors.New("connection closed")

// connGone reports whether a write error means the browser has gone or is
// going (closed tab, dropped network, close handshake under way) rather than
// a fault on this side, such as a message that does not encode.
func connGone(err error) bool {
	var closeErr *websocket.CloseError
	return errors.Is(err, errConnClosed) ||
		errors.Is(err, websocket.ErrCloseSent) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrClosedPipe) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.As(err, &closeErr)
}

// writeJSON sends a JSON message to the connection with write locking.
func (pc *webuiConn) writeJSON(v any) error {
	if pc.closed.Load() {
		return errConnClosed
	}
	pc.writeMu.Lock()
	defer pc.writeMu.Unlock()
	return pc.conn.WriteJSON(v)
}

// send writes v and logs at debug when the write fails: the peer is gone or
// going, and the read loop observes that on its own.
func (pc *webuiConn) send(v any) {
	if err := pc.writeJSON(v); err != nil {
		logger.DebugCF("webui", "Write to connection failed", map[string]any{
			"conn_id": pc.id,
			"error":   err.Error(),
		})
	}
}

// setReadDeadline applies a read deadline and logs at debug when the conn
// refuses it; the next read fails in that case, which ends the loop anyway.
func (pc *webuiConn) setReadDeadline(t time.Time) {
	if err := pc.conn.SetReadDeadline(t); err != nil {
		logger.DebugCF("webui", "Set read deadline failed", map[string]any{
			"conn_id": pc.id,
			"error":   err.Error(),
		})
	}
}

// close closes the connection.
func (pc *webuiConn) close() {
	if pc.closed.CompareAndSwap(false, true) {
		utils.CloseQuietly(pc.conn)
	}
}

// WebUIChannel implements the WebUI channel.
// It serves as the reference implementation for all optional capability interfaces.
type WebUIChannel struct {
	*channels.BaseChannel
	config      config.WebUIConfig
	upgrader    websocket.Upgrader
	connections sync.Map // connID → *webuiConn
	connCount   atomic.Int32
	// operatorName returns operator.name, the sender's name for every
	// message when set (else the connection's login username); injected by
	// SetOperatorName before Start, nil when not.
	operatorName func() string
	ctx          context.Context
	cancel       context.CancelFunc
}

// TokenSubprotocol is the WebSocket subprotocol name that marks the second
// offered subprotocol as the channel token. A browser cannot set an
// Authorization header on a WebSocket handshake, so this is how the token
// reaches the server without going in the URL, where it would be captured by
// access logs, Referer headers and browser history.
//
// The client offers ["agency-token", "<token>"]; the server echoes only
// "agency-token", never the token.
const TokenSubprotocol = "agency-token"

// maxMessageBytes caps one inbound WebSocket message. The socket carries chat
// text and control messages only; a larger frame closes the connection. The
// token is checked on the HTTP request before the upgrade, so every frame read
// here is already authenticated.
const maxMessageBytes = 1 << 20

// sessionValidator reports whether a WebSocket handshake carries a live WebUI
// login session, and the session's username. The gateway installs it with
// SetSessionValidator; until then (and in tests) only the channel token
// authenticates.
var sessionValidator atomic.Pointer[func(*http.Request) (string, bool)]

// SetSessionValidator installs the login-session check the channel consults
// before the token: the browser holds a session cookie from /api/auth/login
// and nothing else, so this is how the bundled UI reaches the chat socket.
// The channel is built by the channel manager from config, which is why this
// is a package-level hook rather than a constructor argument. The username it
// returns names the sender of the connection's messages.
func SetSessionValidator(fn func(*http.Request) (string, bool)) {
	if fn == nil {
		sessionValidator.Store(nil)
		return
	}
	sessionValidator.Store(&fn)
}

// originAllowed implements the WebSocket origin policy, which is what stands
// between this socket and a cross-site WebSocket hijack: any page in the
// browser can open a WebSocket to localhost, and unlike fetch, it is not
// stopped by CORS.
//
// The policy is SAME ORIGIN — the Origin's host must match the Host the
// request was sent to. Same-origin rather than a fixed list because the
// operator may reach the UI as localhost, a LAN address, or a proxied
// hostname, and all of those are legitimately "this UI talking to itself".
// A request with no Origin header at all is not a browser, so it is allowed
// and left to authentication.
func originAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true // not a browser; the session or token is the gate
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

// metadataKeys are the metadata keys a WebUI message carries to the agents.
var metadataKeys = channels.WithMetadataKeys("session_id", "conn_id")

// NewWebUIChannel creates a new WebUI channel.
func NewWebUIChannel(cfg config.WebUIConfig, messageBus *bus.MessageBus) (*WebUIChannel, error) {
	if cfg.Token == "" {
		return nil, errors.New("webui token is required")
	}

	base := channels.NewBaseChannel("webui", cfg, messageBus, cfg.AllowFrom, metadataKeys)

	return &WebUIChannel{
		BaseChannel: base,
		config:      cfg,
		upgrader: websocket.Upgrader{
			CheckOrigin: originAllowed,
			// The browser WebSocket API cannot set request headers, so the token
			// travels as a subprotocol instead of a query parameter (see
			// authenticate). Advertising the name here makes gorilla echo it in
			// the handshake response — required, or the browser aborts the
			// connection — while the token itself, offered second, is not echoed.
			Subprotocols:    []string{TokenSubprotocol},
			ReadBufferSize:  1024,
			WriteBufferSize: 1024,
		},
	}, nil
}

// Start implements Channel.
func (c *WebUIChannel) Start(ctx context.Context) error {
	logger.InfoC("webui", "Starting WebUI channel")
	c.ctx, c.cancel = context.WithCancel(ctx)
	c.SetRunning(true)
	logger.InfoC("webui", "WebUI channel started")
	return nil
}

// Stop implements Channel.
func (c *WebUIChannel) Stop(ctx context.Context) error {
	logger.InfoC("webui", "Stopping WebUI channel")
	c.SetRunning(false)

	// Close all connections
	c.connections.Range(func(key, value any) bool {
		if pc, ok := value.(*webuiConn); ok {
			pc.close()
		}
		c.connections.Delete(key)
		return true
	})

	if c.cancel != nil {
		c.cancel()
	}

	logger.InfoC("webui", "WebUI channel stopped")
	return nil
}

// WebhookPath implements channels.WebhookHandler.
func (c *WebUIChannel) WebhookPath() string { return "/webui/" }

// ServeHTTP implements http.Handler for the shared HTTP server.
func (c *WebUIChannel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/webui")

	switch path {
	case "/ws", "/ws/":
		c.handleWebSocket(w, r)
	default:
		http.NotFound(w, r)
	}
}

// Send implements Channel — sends a message to the appropriate WebSocket connection.
func (c *WebUIChannel) Send(ctx context.Context, msg bus.OutboundMessage) error {
	if !c.IsRunning() {
		return channels.ErrNotRunning
	}

	outMsg := newMessage(TypeMessageCreate, map[string]any{
		"content": msg.Content,
	})

	return c.broadcastToSession(msg.ChatID, outMsg)
}

// EditMessage implements channels.MessageEditor.
func (c *WebUIChannel) EditMessage(ctx context.Context, chatID string, messageID string, content string) error {
	outMsg := newMessage(TypeMessageUpdate, map[string]any{
		"message_id": messageID,
		"content":    content,
	})
	return c.broadcastToSession(chatID, outMsg)
}

// StartTyping implements channels.TypingCapable.
func (c *WebUIChannel) StartTyping(ctx context.Context, chatID string) (func(), error) {
	startMsg := newMessage(TypeTypingStart, nil)
	if err := c.broadcastToSession(chatID, startMsg); err != nil {
		return func() {}, err
	}
	return func() {
		stopMsg := newMessage(TypeTypingStop, nil)
		if err := c.broadcastToSession(chatID, stopMsg); err != nil {
			logger.DebugCF("webui", "Typing stop broadcast failed", map[string]any{
				"chat_id": chatID,
				"error":   err.Error(),
			})
		}
	}, nil
}

// SendPlaceholder implements channels.PlaceholderCapable.
// It sends a placeholder message via the WebUI channel that will later be
// edited to the actual response via EditMessage (channels.MessageEditor).
func (c *WebUIChannel) SendPlaceholder(ctx context.Context, chatID string) (string, error) {
	if !c.config.Placeholder.Enabled {
		return "", nil
	}

	text := c.config.Placeholder.Text
	if text == "" {
		text = "Thinking... 💭"
	}

	msgID := uuid.New().String()
	outMsg := newMessage(TypeMessageCreate, map[string]any{
		"content":    text,
		"message_id": msgID,
	})

	if err := c.broadcastToSession(chatID, outMsg); err != nil {
		return "", err
	}

	return msgID, nil
}

// broadcastToSession sends a message to all connections with a matching session.
func (c *WebUIChannel) broadcastToSession(chatID string, msg WebUIMessage) error {
	// chatID format: "webui:<sessionID>"
	sessionID := strings.TrimPrefix(chatID, "webui:")
	msg.SessionID = sessionID

	// A connection that is closed, or whose write fails because the browser
	// went away, does not count: the session is then offline, not failing.
	var sent bool
	var fault error
	c.connections.Range(func(key, value any) bool {
		pc, ok := value.(*webuiConn)
		if !ok || pc.sessionID != sessionID || pc.closed.Load() {
			return true
		}
		err := pc.writeJSON(msg)
		switch {
		case err == nil:
			sent = true
		case connGone(err) || pc.closed.Load():
			logger.DebugCF("webui", "Write to closing connection failed", map[string]any{
				"conn_id": pc.id,
				"error":   err.Error(),
			})
		default:
			logger.DebugCF("webui", "Write to connection failed", map[string]any{
				"conn_id": pc.id,
				"error":   err.Error(),
			})
			fault = err
		}
		return true
	})

	switch {
	case sent:
		return nil
	case fault != nil:
		return fmt.Errorf("write to session %s failed: %w: %w", sessionID, fault, channels.ErrSendFailed)
	default:
		// No browser has this session open: the recipient is offline.
		return fmt.Errorf("no open browser session %s: %w", sessionID, channels.ErrRecipientOffline)
	}
}

// handleWebSocket upgrades the HTTP connection and manages the WebSocket lifecycle.
func (c *WebUIChannel) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	if !c.IsRunning() {
		http.Error(w, "channel not running", http.StatusServiceUnavailable)
		return
	}

	// Authenticate
	username, ok := c.authenticate(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	// Check connection limit
	maxConns := c.config.MaxConnections
	if maxConns <= 0 {
		maxConns = 100
	}
	// Reserve the slot before the upgrade, so handshakes in progress at the
	// same time are counted against the limit too. readLoop releases it.
	if int(c.connCount.Add(1)) > maxConns {
		c.connCount.Add(-1)
		http.Error(w, "too many connections", http.StatusServiceUnavailable)
		return
	}

	conn, err := c.upgrader.Upgrade(w, r, nil)
	if err != nil {
		c.connCount.Add(-1)
		logger.ErrorCF("webui", "WebSocket upgrade failed", map[string]any{
			"error": err.Error(),
		})
		return
	}
	conn.SetReadLimit(maxMessageBytes)

	// Determine session ID from query param or generate one
	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		sessionID = uuid.New().String()
	}

	pc := &webuiConn{
		id:        uuid.New().String(),
		conn:      conn,
		sessionID: sessionID,
		username:  username,
	}

	c.connections.Store(pc.id, pc)

	logger.InfoCF("webui", "WebSocket client connected", map[string]any{
		"conn_id":    pc.id,
		"session_id": sessionID,
	})

	go c.readLoop(pc)
}

// authenticate admits a WebSocket handshake that carries a WebUI login session
// (the browser's cookie, checked through SetSessionValidator) or the channel
// token as a Bearer header or subprotocol (non-browser clients). The token is
// never accepted from the URL: a query string is recorded by proxies, access
// logs and browser history. The username is the login session's; a token
// client has none.
func (c *WebUIChannel) authenticate(r *http.Request) (username string, ok bool) {
	if validate := sessionValidator.Load(); validate != nil {
		if user, ok := (*validate)(r); ok {
			return user, true
		}
	}

	token := c.config.Token
	if token == "" {
		return "", false
	}

	// Check Authorization header
	auth := r.Header.Get("Authorization")
	if after, ok := strings.CutPrefix(auth, "Bearer "); ok {
		if subtle.ConstantTimeCompare([]byte(after), []byte(token)) == 1 {
			return "", true
		}
	}

	// Subprotocol form: ["agency-token", "<token>"].
	for _, proto := range websocket.Subprotocols(r) {
		if proto == TokenSubprotocol {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(proto), []byte(token)) == 1 {
			return "", true
		}
	}

	return "", false
}

// readLoop reads messages from a WebSocket connection.
func (c *WebUIChannel) readLoop(pc *webuiConn) {
	defer func() {
		pc.close()
		c.connections.Delete(pc.id)
		c.connCount.Add(-1)
		logger.InfoCF("webui", "WebSocket client disconnected", map[string]any{
			"conn_id":    pc.id,
			"session_id": pc.sessionID,
		})
	}()

	readTimeout := time.Duration(c.config.ReadTimeout) * time.Second
	if readTimeout <= 0 {
		readTimeout = 60 * time.Second
	}

	pc.setReadDeadline(time.Now().Add(readTimeout))
	pc.conn.SetPongHandler(func(appData string) error {
		pc.setReadDeadline(time.Now().Add(readTimeout))
		return nil
	})

	// Start ping ticker
	pingInterval := time.Duration(c.config.PingInterval) * time.Second
	if pingInterval <= 0 {
		pingInterval = 30 * time.Second
	}
	go c.pingLoop(pc, pingInterval)

	for {
		select {
		case <-c.ctx.Done():
			return
		default:
		}

		_, rawMsg, err := pc.conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
				logger.DebugCF("webui", "WebSocket read error", map[string]any{
					"conn_id": pc.id,
					"error":   err.Error(),
				})
			}
			return
		}

		pc.setReadDeadline(time.Now().Add(readTimeout))

		var msg WebUIMessage
		if err := json.Unmarshal(rawMsg, &msg); err != nil {
			errMsg := newError("invalid_message", "failed to parse message")
			pc.send(errMsg)
			continue
		}

		c.handleMessage(pc, msg)
	}
}

// pingLoop sends periodic ping frames to keep the connection alive.
func (c *WebUIChannel) pingLoop(pc *webuiConn, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			if pc.closed.Load() {
				return
			}
			pc.writeMu.Lock()
			err := pc.conn.WriteMessage(websocket.PingMessage, nil)
			pc.writeMu.Unlock()
			if err != nil {
				return
			}
		}
	}
}

// handleMessage processes an inbound WebUI channel message.
func (c *WebUIChannel) handleMessage(pc *webuiConn, msg WebUIMessage) {
	switch msg.Type {
	case TypePing:
		pong := newMessage(TypePong, nil)
		pong.ID = msg.ID
		pc.send(pong)

	case TypeMessageSend:
		c.handleMessageSend(pc, msg)

	default:
		errMsg := newError("unknown_type", "unknown message type: "+msg.Type)
		pc.send(errMsg)
	}
}

// handleMessageSend processes an inbound message.send from a client.
func (c *WebUIChannel) handleMessageSend(pc *webuiConn, msg WebUIMessage) {
	content, ok := msg.Payload["content"].(string)
	if !ok || strings.TrimSpace(content) == "" {
		errMsg := newError("empty_content", "message content is empty")
		pc.send(errMsg)
		return
	}

	sessionID := msg.SessionID
	if sessionID == "" {
		sessionID = pc.sessionID
	}

	chatID := "webui:" + sessionID
	senderID := "webui-user"

	peer := bus.Peer{Kind: "direct", ID: "webui:" + sessionID}

	metadata := map[string]string{
		"platform":   "webui",
		"session_id": sessionID,
		"conn_id":    pc.id,
	}

	logger.DebugCF("webui", "Received message", map[string]any{
		"session_id": sessionID,
		"preview":    truncate(content, 50),
	})

	sender := bus.SenderInfo{
		Platform:    "webui",
		PlatformID:  senderID,
		CanonicalID: identity.BuildCanonicalID("webui", senderID),
		DisplayName: c.senderName(pc),
	}

	if !c.Admit(sender, chatID, true) {
		return
	}

	c.HandleMessage(c.ctx, peer, msg.ID, senderID, chatID, content, nil, metadata, sender)
}

// senderName is the display name of a message sent on pc: operator.name when
// set, else the login username the connection was opened with ("" for a
// token client).
func (c *WebUIChannel) senderName(pc *webuiConn) string {
	if c.operatorName != nil {
		if name := strings.TrimSpace(c.operatorName()); name != "" {
			return name
		}
	}
	return pc.username
}

// SetOperatorName sets the function returning operator.name, read on every
// message so a config reload is seen at once. Call before Start.
func (c *WebUIChannel) SetOperatorName(fn func() string) { c.operatorName = fn }

// truncate truncates a string to maxLen runes.
func truncate(s string, maxLen int) string {
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen]) + "..."
}
