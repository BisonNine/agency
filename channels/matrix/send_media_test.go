/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package matrix

import (
	"context"
	"errors"
	"testing"

	"maunium.net/go/mautrix"

	"go.bison9.com/agency/bus"
	"go.bison9.com/agency/channels"
	"go.bison9.com/agency/media"
)

// A part whose file is gone fails the send instead of being skipped, so the
// sender never takes it for delivered.
func TestSendMedia_MissingFileFails(t *testing.T) {
	c := &MatrixChannel{BaseChannel: channels.NewBaseChannel("matrix", nil, nil, nil), client: &mautrix.Client{}}
	c.SetMediaStore(media.NewFileMediaStore())
	c.SetRunning(true)

	err := c.SendMedia(context.Background(), bus.OutboundMediaMessage{
		Channel: "matrix", ChatID: "!room:matrix.test",
		Parts: []bus.MediaPart{{Type: "file", Ref: "media://missing", Filename: "a.txt"}},
	})
	if !errors.Is(err, channels.ErrSendFailed) {
		t.Fatalf("SendMedia = %v, want ErrSendFailed", err)
	}
}
