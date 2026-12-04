/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package slack

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/slack-go/slack"

	"go.bison9.com/agency/bus"
	"go.bison9.com/agency/channels"
)

// Send says why Slack refused a message: a conversation the app cannot post
// to is ErrRecipientNotFound, a request Slack rejects as invalid (empty text,
// too long, bad blocks) is ErrSendFailed so it is not retried; any other API
// error stays ErrTemporary.
func TestSend_ClassifiesAPIErrors(t *testing.T) {
	tests := []struct {
		name string
		body string
		want error
	}{
		{"channel not found", `{"ok":false,"error":"channel_not_found"}`, channels.ErrRecipientNotFound},
		{"not in channel", `{"ok":false,"error":"not_in_channel"}`, channels.ErrRecipientNotFound},
		{"archived", `{"ok":false,"error":"is_archived"}`, channels.ErrRecipientNotFound},
		{"no text", `{"ok":false,"error":"no_text"}`, channels.ErrSendFailed},
		{"too long", `{"ok":false,"error":"msg_too_long"}`, channels.ErrSendFailed},
		{"invalid blocks", `{"ok":false,"error":"invalid_blocks"}`, channels.ErrSendFailed},
		{"invalid arguments", `{"ok":false,"error":"invalid_arguments"}`, channels.ErrSendFailed},
		{"internal error", `{"ok":false,"error":"internal_error"}`, channels.ErrTemporary},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if _, err := io.WriteString(w, tt.body); err != nil {
					t.Errorf("write response: %v", err)
				}
			}))
			t.Cleanup(srv.Close)

			c := &SlackChannel{
				BaseChannel: channels.NewBaseChannel("slack", nil, nil, nil),
				api:         slack.New("xoxb-test", slack.OptionAPIURL(srv.URL+"/")),
			}
			c.SetRunning(true)
			err := c.Send(context.Background(), bus.OutboundMessage{Channel: "slack", ChatID: "C123", Content: "hello"})
			if !errors.Is(err, tt.want) {
				t.Fatalf("Send = %v, want %v", err, tt.want)
			}
			// Slack's reason stays in the text that is logged and alerted.
			var apiErr slack.SlackErrorResponse
			if !errors.As(err, &apiErr) || !strings.Contains(err.Error(), apiErr.Err) {
				t.Errorf("Send = %q, want it to keep Slack's error", err)
			}
		})
	}
}
