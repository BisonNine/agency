/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package fusion

import (
	"net/http"
	"sync"

	"github.com/tenebris-tech/alerter"
	mcpfusion "go.bison9.com/mcpfusion/fusion"

	"go.bison9.com/agency/alerts"
	"go.bison9.com/agency/app"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/global"
	"go.bison9.com/agency/logger"
)

// One shared Fusion engine for the whole process. fusion.New starts a background
// connection-cleanup goroutine, and RegisterTools runs on every registry
// (re)build, so a per-agent/per-rebuild engine would leak goroutines. Per-agent
// isolation is preserved instead by keying token storage on the tenant
// (agentID), passed to ToolSpecDefinitions. Config-folder changes need a restart
// (process-stable metadata, matching MCPFusion).
var (
	engineOnce sync.Once
	engine     *mcpfusion.Fusion
)

// sharedEngine returns the process-wide Fusion engine, building it once from the
// fusion config folder and a shared SQLite-backed DataStore. Returns nil (after
// logging) when the DataStore cannot be opened or the engine cannot be built, so
// the provider yields no tools.
func sharedEngine(c *config.Config) *mcpfusion.Fusion {
	engineOnce.Do(func() {
		ds, err := NewSQLiteDataStore(c.FusionTokensPath())
		if err != nil {
			logger.ErrorCF("fusion", "failed to open fusion token store; fusion tools disabled",
				map[string]any{"path": c.FusionTokensPath(), "error": err.Error()})
			alerts.Send(alerter.Alert{
				Title:       "Fusion token store unavailable",
				Description: c.FusionTokensPath() + ": every Google and Microsoft tool is disabled until " + app.ShortName() + " is restarted with a readable store",
				Details:     err.Error(),
				EventID:     "fusion",
			})
			return
		}

		// Fusion events flow into the main Agency log (component "fusion") via an
		// adapter, rather than a separate fusion.log file, so all logging is
		// unified under Agency's format, levels, and rotation.
		//
		// Option order matters: WithLogger first, because WithDataStore and
		// WithConfigDir use f.logger during construction.
		eng, err := mcpfusion.New(
			mcpfusion.WithLogger(newFusionLogAdapter()),
			mcpfusion.WithDataStore(ds),
			mcpfusion.WithConfigDir(c.FusionPath()),
			// External URL + command name are advertised to the agency-auth OAuth
			// utility so it can reach this gateway's mounted OAuth API.
			mcpfusion.WithExternalURL(c.Gateway.EffectiveExternalURL()),
			mcpfusion.WithAuthCommandName(global.AuthHelperBinaryName),
		)
		if err != nil {
			logger.ErrorCF("fusion", "failed to build fusion engine; fusion tools disabled",
				map[string]any{"error": err.Error()})
			return
		}
		engine = eng
	})
	return engine
}

// OAuthHandler returns the fusion OAuth API handler (with its built-in
// auth-code -> tenant middleware) for the gateway to mount on the shared HTTP
// server, or nil when the engine could not be built (so no routes are mounted).
func OAuthHandler(c *config.Config) http.Handler {
	e := sharedEngine(c)
	if e == nil {
		return nil
	}
	return e.OAuthHandler()
}

// ConfigWarnings returns the warnings MCPFusion gave while loading the
// fusion config folder (rules it ignores, each naming its file, tool and
// parameter), or nil when there are none or the engine could not be built.
// The engine logged each at WARN when it loaded the folder.
func ConfigWarnings(c *config.Config) []mcpfusion.ConfigWarning {
	e := sharedEngine(c)
	if e == nil {
		return nil
	}
	return e.ConfigWarnings()
}
