/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package gateway

import (
	"go.bison9.com/agency/agent"
	"go.bison9.com/agency/devices"
)

// defaultAgentTarget resolves where USB device notifications go: the default
// agent's default channel (its default binding, as cron output uses). It reads
// the live config and registry on every call, so a reload's new default takes
// effect without rebuilding the device service.
func defaultAgentTarget(al *agent.AgentLoop) devices.TargetFunc {
	return func() (string, string, bool) {
		cfg := al.GetConfig()
		if cfg == nil {
			return "", "", false
		}
		channel, chatID, _, ok := cfg.CronTarget(al.GetRegistry().DefaultID())
		return channel, chatID, ok
	}
}
