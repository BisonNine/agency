/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package device

import (
	"context"
	"errors"
	"net"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"go.bison9.com/agency/bus"
	"go.bison9.com/agency/channels"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/internal/testalerts"
	"go.bison9.com/agency/utils"
)

// configPort is the port the tests configure. Nothing binds it: bindFreePorts
// binds each listener on a port the kernel picks, so a port freed between
// tests (or between a channel's stop and its re-bind) cannot be taken by
// another process meanwhile.
const configPort = 42330

// listenRecorder wraps listenTCP: it records each address the channel asks
// for, binds it on a free port instead, keeps every listener it hands out (so
// the test can reach and kill the live one) and can fail a given number of
// binds first.
type listenRecorder struct {
	mu        sync.Mutex
	requested []string
	listeners []net.Listener
	failNext  int
	binds     int
}

func (r *listenRecorder) listen(addr string) (net.Listener, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.binds++
	r.requested = append(r.requested, addr)
	if r.failNext > 0 {
		r.failNext--
		return nil, errors.New("bind: address already in use")
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		return nil, err
	}
	r.listeners = append(r.listeners, ln)
	return ln, nil
}

func (r *listenRecorder) last() net.Listener {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.listeners[len(r.listeners)-1]
}

// addr is the address the live (latest) listener is bound to.
func (r *listenRecorder) addr() string { return r.last().Addr().String() }

func (r *listenRecorder) bindCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.binds
}

// requestedAddrs is every address the channel asked to bind, in order.
func (r *listenRecorder) requestedAddrs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.requested)
}

// bindFreePorts routes the channel's binds through a new recorder until the
// test ends.
func bindFreePorts(t *testing.T) *listenRecorder {
	t.Helper()
	rec := &listenRecorder{}
	prev := listenTCP
	listenTCP = rec.listen
	t.Cleanup(func() { listenTCP = prev })
	return rec
}

// installSeams routes binds through a recorder, as bindFreePorts, and makes
// re-listen waits immediate.
func installSeams(t *testing.T) *listenRecorder {
	t.Helper()
	rec := bindFreePorts(t)
	prevAfter := retryAfter
	retryAfter = func(time.Duration) <-chan time.Time {
		ch := make(chan time.Time, 1)
		ch <- time.Time{}
		return ch
	}
	t.Cleanup(func() { retryAfter = prevAfter })
	return rec
}

func canConnect(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
	if err != nil {
		return false
	}
	utils.CloseQuietly(conn)
	return true
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestDeviceListenerRestartsAfterServeError: when the listener dies the
// channel alerts once, re-binds (retrying a failed bind), and serves again.
// Stop then ends the loop and frees the port.
func TestDeviceListenerRestartsAfterServeError(t *testing.T) {
	rec := installSeams(t)

	dc, err := NewDeviceChannel(config.DeviceChannelConfig{Enabled: true, Host: "127.0.0.1", Port: configPort}, t.TempDir(), false, bus.NewMessageBus(), "", nil)
	if err != nil {
		t.Fatalf("NewDeviceChannel: %v", err)
	}
	alerts := &testalerts.Recorder{}
	dc.SetAlerter(alerts)
	if err := dc.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitFor(t, "initial listener", func() bool { return canConnect(rec.addr()) })

	// Kill the live listener: Serve's Accept fails and the loop must re-bind.
	// The first re-bind is refused (port in use) and must be retried.
	rec.mu.Lock()
	rec.failNext = 1
	rec.mu.Unlock()
	if err := rec.last().Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "listener restored", func() bool { return rec.bindCount() >= 3 && canConnect(rec.addr()) })

	got := alerts.Alerts()
	if len(got) != 1 {
		t.Fatalf("alerts = %d, want exactly 1: %+v", len(got), got)
	}
	if got[0].Title != "Channel receive loop stopped" {
		t.Fatalf("alert title = %q", got[0].Title)
	}
	if !dc.IsRunning() {
		t.Fatal("channel should still report running across a listener restart")
	}

	if err := dc.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	select {
	case <-dc.loopDone:
	default:
		t.Fatal("Stop returned before the serve loop exited")
	}
	if canConnect(rec.addr()) {
		t.Fatal("listener still accepting after Stop")
	}
	if n := rec.bindCount(); n != 3 {
		t.Fatalf("binds after Stop = %d, want 3 (no re-listen after stop)", n)
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(configPort))
	if got := rec.requestedAddrs(); !slices.Equal(got, []string{addr, addr, addr}) {
		t.Fatalf("bound %v, want the configured address each time", got)
	}
}

// TestDeviceListenerStopsOnContextCancel: cancelling the context Start was
// given shuts the listener down without an alert; the loop does not re-bind.
func TestDeviceListenerStopsOnContextCancel(t *testing.T) {
	rec := installSeams(t)

	dc, err := NewDeviceChannel(config.DeviceChannelConfig{Enabled: true, Host: "127.0.0.1", Port: configPort}, t.TempDir(), false, bus.NewMessageBus(), "", nil)
	if err != nil {
		t.Fatalf("NewDeviceChannel: %v", err)
	}
	alerts := &testalerts.Recorder{}
	dc.SetAlerter(alerts)
	ctx, cancel := context.WithCancel(context.Background())
	if err := dc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	addr := rec.addr()
	waitFor(t, "initial listener", func() bool { return canConnect(addr) })

	cancel()
	select {
	case <-dc.loopDone:
	case <-time.After(5 * time.Second):
		t.Fatal("serve loop did not exit on context cancel")
	}
	if canConnect(addr) {
		t.Fatal("listener still accepting after context cancel")
	}
	if n := len(alerts.Alerts()); n != 0 {
		t.Fatalf("alerts = %d, want 0 for an intentional stop", n)
	}
	if n := rec.bindCount(); n != 1 {
		t.Fatalf("binds = %d, want 1", n)
	}
	if err := dc.Stop(context.Background()); err != nil {
		t.Fatalf("Stop after cancel: %v", err)
	}
}

// The listener's plain HTTP side times out idle keep-alive connections and
// bounds request headers, so unauthenticated clients cannot hold descriptors
// open; a hijacked WebSocket is unaffected (those fields do not apply to it).
func TestNewDeviceServer_IdleAndHeaderLimits(t *testing.T) {
	srv := newDeviceServer("127.0.0.1:0", nil)
	if srv.IdleTimeout != channels.DeviceIdleTimeout || srv.IdleTimeout <= 0 {
		t.Errorf("IdleTimeout = %v, want %v", srv.IdleTimeout, channels.DeviceIdleTimeout)
	}
	if srv.MaxHeaderBytes != channels.DeviceMaxHeaderBytes || srv.MaxHeaderBytes <= 0 {
		t.Errorf("MaxHeaderBytes = %d, want %d", srv.MaxHeaderBytes, channels.DeviceMaxHeaderBytes)
	}
	if srv.ReadHeaderTimeout <= 0 {
		t.Error("ReadHeaderTimeout must stay set")
	}
	if srv.ReadTimeout != 0 || srv.WriteTimeout != 0 {
		t.Error("Read/WriteTimeout must stay zero: WebSockets manage their own deadlines")
	}
}
