/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package tools

import (
	"context"
	"sync"
)

// A background tool's late result is in memory until the turn it re-enters
// has stored it in the agent's conversation. A tool whose result must
// survive a restart in between (agent_spawn) registers a receipt on the
// call's context; the host that delivers the late result hands the receipt
// on with the message (bus.InboundMessage.OnStored), and the receiving turn
// calls it once the message is stored.

// resultReceiptKey carries a call's receipt slot.
type resultReceiptKey struct{}

// resultReceipt is the receipt of one call's late result.
type resultReceipt struct {
	mu sync.Mutex
	fn func()
}

// withResultReceiptSlot returns ctx with an empty receipt slot, which the
// call's tool fills (SetResultReceipt).
func withResultReceiptSlot(ctx context.Context) context.Context {
	return context.WithValue(ctx, resultReceiptKey{}, &resultReceipt{})
}

// WithResultReceipt returns ctx carrying fn as the receipt of a late result
// delivered on it: for a callback that delivers a result itself, outside a
// tool call.
func WithResultReceipt(ctx context.Context, fn func()) context.Context {
	return context.WithValue(ctx, resultReceiptKey{}, &resultReceipt{fn: fn})
}

// SetResultReceipt records fn as the receipt of the late result of the call
// on ctx. It reports false when ctx has no receipt slot: the call's host
// does not hand receipts on, so fn will never be called.
func SetResultReceipt(ctx context.Context, fn func()) bool {
	r, ok := ctx.Value(resultReceiptKey{}).(*resultReceipt)
	if !ok {
		return false
	}
	r.mu.Lock()
	r.fn = fn
	r.mu.Unlock()
	return true
}

// ResultReceipt returns the receipt of the late result delivered on ctx, nil
// when there is none.
func ResultReceipt(ctx context.Context) func() {
	r, ok := ctx.Value(resultReceiptKey{}).(*resultReceipt)
	if !ok {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fn
}
