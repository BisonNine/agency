/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package commands

import (
	"context"
	"fmt"
)

func startCommand() Definition {
	return Definition{
		Name:        "start",
		Description: "Start the bot",
		Usage:       "/start",
		Handler: func(_ context.Context, req Request, rt *Runtime) error {
			if rt != nil && rt.AgentName != "" {
				return req.Reply(fmt.Sprintf("Hello! I am %s.", rt.AgentName))
			}
			return req.Reply("Hello!")
		},
	}
}
