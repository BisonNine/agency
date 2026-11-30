/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package channels_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tenebris-tech/alerter"
	"go.bison9.com/agent/clock"

	"go.bison9.com/agency/channels"
	"go.bison9.com/agency/channels/telegram"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/logger"
)

type recorder struct {
	mu     sync.Mutex
	alerts []alerter.Alert
}

func (r *recorder) Send(a alerter.Alert) {
	r.mu.Lock()
	r.alerts = append(r.alerts, a)
	r.mu.Unlock()
}
func (r *recorder) Normal(string, string, ...string)    {}
func (r *recorder) Urgent(string, string, ...string)    {}
func (r *recorder) Emergency(string, string, ...string) {}
func (r *recorder) Close(context.Context) error         { return nil }

// syncBuffer is a bytes.Buffer safe for the concurrent writes of several
// logging goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (r *recorder) snapshot() []alerter.Alert {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]alerter.Alert(nil), r.alerts...)
}

// A Telegram bot whose API server drops every connection raises a
// "Telegram down" alert whose details, like the logs, carry no bot token.
func TestTelegramDownAlert_NoToken(t *testing.T) {
	const token = "1234567890:secretSECRETsecretSECRETsecretSECRE"
	secret := strings.SplitN(token, ":", 2)[1]

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("response writer cannot be hijacked")
			return
		}
		conn, _, err := hj.Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()

	var buf syncBuffer
	restore := logger.RedirectForTest(&buf)
	defer restore()

	ch, err := telegram.NewTelegramChannelFromConfig(config.TelegramBotConfig{
		ID: "redact", Token: token, BaseURL: srv.URL,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	ch.SetAlerter(rec)
	ch.SetPlatform("telegram")
	fc := clock.NewFake(time.Now())
	channels.SetConnClock(ch.BaseChannel, fc)
	if err := ch.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	stop := func() {
		if err := ch.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	}
	defer stop()

	// The first failed connection starts the outage's alert timer; the
	// alert is raised once the window has passed.
	waitCtx, cancelWait := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelWait()
	if err := fc.BlockUntil(waitCtx, 1); err != nil {
		t.Fatalf("the bot never reported a failed connection: %v", err)
	}
	fc.Advance(channels.ConnDownAlertAfter)
	var down *alerter.Alert
	for _, a := range rec.snapshot() {
		if a.Title == "Telegram down: telegram-redact" {
			down = &a
		}
	}
	if down == nil {
		t.Fatalf("no Telegram down alert; alerts %+v", rec.snapshot())
	}
	if !strings.Contains(down.Details, "telegram-redact") || !strings.Contains(down.Details, "bot<redacted>") {
		t.Fatalf("details should name the bot and the redacted error: %q", down.Details)
	}
	if strings.Contains(down.Details, secret) {
		t.Fatalf("alert details carry the bot token: %q", down.Details)
	}
	stop() // flush the poll loop's last log lines before reading them
	if strings.Contains(buf.String(), secret) {
		t.Fatal("logs carry the bot token")
	}
}

// A Telegram bot whose polls fail gets a down alert that carries the bot
// check: getMe's failure and the messages waiting.
func TestTelegramDownAlert_BotCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/getWebhookInfo") {
			w.Header().Set("Content-Type", "application/json")
			if _, err := w.Write([]byte(`{"ok":true,"result":{"url":"","has_custom_certificate":false,"pending_update_count":3}}`)); err != nil {
				t.Errorf("writing response: %v", err)
			}
			return
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	ch, err := telegram.NewTelegramChannelFromConfig(config.TelegramBotConfig{
		ID: "alice", Token: "1234567890:secretSECRETsecretSECRETsecretSECRE", BaseURL: srv.URL,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ch.SetOwner(ch)
	rec := &recorder{}
	ch.SetAlerter(rec)
	ch.SetPlatform("telegram")
	fc := clock.NewFake(time.Now())
	channels.SetConnClock(ch.BaseChannel, fc)
	if err := ch.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := ch.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	}()

	waitCtx, cancelWait := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelWait()
	if err := fc.BlockUntil(waitCtx, 1); err != nil {
		t.Fatalf("the bot never reported a failed connection: %v", err)
	}
	fc.Advance(channels.ConnDownAlertAfter)
	alerts := rec.snapshot()
	if len(alerts) != 1 {
		t.Fatalf("want one down alert, got %+v", alerts)
	}
	want := "Channels: telegram-alice\nLast error: telego: getUpdates: internal execution: request call: internal server error: 502\n" +
		"Bot check: failing (502)\nWaiting messages: 3"
	if alerts[0].Details != want {
		t.Fatalf("details = %q, want %q", alerts[0].Details, want)
	}
}
