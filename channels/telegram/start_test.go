/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package telegram

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.bison9.com/agency/bus"
	"go.bison9.com/agency/config"
)

// Start does not wait for getMe: with the API never answering it, Start
// still returns, and Stop does too.
func TestStart_DoesNotWaitForGetMe(t *testing.T) {
	getMe := make(chan struct{}, 1)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Errorf("read request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			select {
			case getMe <- struct{}{}:
			default:
			}
			<-release // never answered while the test runs
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			select {
			case <-r.Context().Done():
			case <-release:
			}
		default:
			if _, err := w.Write([]byte(`{"ok":true,"result":true}`)); err != nil {
				t.Errorf("write response: %v", err)
			}
		}
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})

	ch, err := NewTelegramChannelFromConfig(config.TelegramBotConfig{Token: testToken, BaseURL: srv.URL}, bus.NewMessageBus())
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan error, 1)
	go func() { started <- ch.Start(context.Background()) }()
	select {
	case err := <-started:
		if err != nil {
			t.Fatalf("Start = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Start waited for getMe")
	}
	select {
	case <-getMe:
	case <-time.After(5 * time.Second):
		t.Fatal("getMe was never asked")
	}
	if err := ch.Stop(context.Background()); err != nil {
		t.Fatalf("Stop = %v", err)
	}
}
