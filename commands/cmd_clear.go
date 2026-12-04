/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package commands

import (
	"context"
	"fmt"
)

func clearCommand() Definition {
	return Definition{
		Name:        "clear",
		Aliases:     []string{"reset"},
		Description: "Clear the active conversation (long-term memory preserved)",
		Usage:       "/clear",
		Handler: func(_ context.Context, req Request, rt *Runtime) error {
			if rt == nil || rt.ClearHistory == nil {
				return req.Reply(unavailableMsg)
			}
			var cancelNote string
			if rt.CancelPending != nil {
				if skipped := rt.CancelPending(false).Skipped; skipped > 0 {
					cancelNote = fmt.Sprintf(" (%d pending message(s) cancelled)", skipped)
				}
			}
			if err := rt.ClearHistory(); err != nil {
				return req.Reply("Failed to clear chat history: " + err.Error())
			}
			return req.Reply("Context cleared, but long-term memory preserved." + cancelNote)
		},
	}
}
