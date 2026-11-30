/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package commands

import (
	"context"
	"errors"

	"go.bison9.com/agent/ctxengine"
)

func compactCommand() Definition {
	return Definition{
		Name:        "compact",
		Description: "Summarize and compress the conversation history",
		Usage:       "/compact",
		Handler: func(ctx context.Context, req Request, rt *Runtime) error {
			if rt == nil || rt.CompactHistory == nil {
				return req.Reply(unavailableMsg)
			}
			report, err := rt.CompactHistory(ctx)
			// The report describes the full outcome (per-model attempts + a
			// success/failure/nothing final line), so prefer it verbatim.
			if report != "" {
				return req.Reply(report)
			}
			if err != nil {
				if errors.Is(err, ctxengine.ErrNothingToCompress) {
					return req.Reply("Already compact — nothing to summarize.")
				}
				return req.Reply("Failed to compact history: " + err.Error())
			}
			return req.Reply("Conversation history compacted.")
		},
	}
}
