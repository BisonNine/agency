/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package mcpserver

import (
	"context"
	"testing"
	"time"

	"go.bison9.com/agent/toolkit"

	"go.bison9.com/agency/bus"
	"go.bison9.com/agency/tools"
)

// A call's late result is re-injected with the receipt its tool registered
// on the call's context, and without one when it registered none.
func TestPublishMCPAsyncToLLM_HandsOnTheReceipt(t *testing.T) {
	rec := sessionRecord{agentID: "alice", sessionKey: "agent:alice:main"}
	dest := tools.ReplyChat{Channel: "slack", ChatID: "C9"}
	for _, tc := range []struct {
		name string
		set  bool
	}{{"receipt registered", true}, {"none registered", false}} {
		t.Run(tc.name, func(t *testing.T) {
			msgBus := bus.NewMessageBus()
			called := 0
			ctx := tools.CallContext(context.Background(), "slack", "C9")
			if tc.set {
				tools.SetResultReceipt(ctx, func() { called++ })
			}
			publishMCPAsyncToLLM(ctx, msgBus, rec, dest, "agent_spawn", &toolkit.Result{ForLLM: "done"}, 0)
			waitCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			m, ok := msgBus.ConsumeInbound(waitCtx)
			if !ok {
				t.Fatal("no re-injected message")
			}
			if (m.OnStored != nil) != tc.set {
				t.Fatalf("receipt present = %v, want %v", m.OnStored != nil, tc.set)
			}
			if tc.set {
				m.OnStored()
				if called != 1 {
					t.Fatalf("receipt called %d times", called)
				}
			}
		})
	}
}
