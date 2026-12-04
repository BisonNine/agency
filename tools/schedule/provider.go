/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package schedule

import (
	"go.bison9.com/agent/toolkit"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/tools"
)

// Provider is the singleton ToolProvider for schedule tools.
// Note: the cron tool is registered dynamically via agentLoop.RegisterTool() in
// the gateway after the MCP server starts. The provider's Build() is called by the
// normal provider loop but the gateway also calls RegisterTool for the cron tool
// to handle re-registration on config reload.
var Provider scheduleProvider

type scheduleProvider struct{}

// Namespace matches the tool it emits (cron_schedule), so the declared namespace
// lines up with the tool name rather than diverging ("schedule" vs "cron_*").
func (p scheduleProvider) Namespace() string   { return "cron" }
func (p scheduleProvider) Description() string { return "Cron scheduling and job management" }
func (p scheduleProvider) Category() string    { return "schedule" }
func (p scheduleProvider) ConfigKey() string   { return "cron" }

func (p scheduleProvider) Available(cfg *config.Config) (bool, string) {
	return true, ""
}

func (p scheduleProvider) Describe() []tools.ToolDescriptor {
	return []tools.ToolDescriptor{
		{Name: "cron_schedule", Description: "Schedule one-time or recurring reminders, jobs, and shell commands.", DefaultEnabled: true},
	}
}

func (p scheduleProvider) Build(deps tools.ToolDeps) []toolkit.Tool {
	// The cron tool is created externally (in gateway/services.go) due to its
	// dependency on CronService and AgentLoop, then registered via
	// agentLoop.RegisterTool(). This provider intentionally returns nil —
	// the gateway wiring handles cron tool construction and registration.
	return nil
}
