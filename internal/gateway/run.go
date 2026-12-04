/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package gateway

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/tenebris-tech/alerter"
	"go.bison9.com/agent/clock"

	"go.bison9.com/agency/agent"
	"go.bison9.com/agency/alerts"
	"go.bison9.com/agency/app"
	"go.bison9.com/agency/bus"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/dump"
	"go.bison9.com/agency/global"
	"go.bison9.com/agency/internal"
	"go.bison9.com/agency/internal/layout"
	"go.bison9.com/agency/internal/perms"
	"go.bison9.com/agency/internal/pidfile"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/providers"
	"go.bison9.com/agency/servicetoken"
)

// gatewayCmd runs the gateway until it is stopped: a signal, a core service
// that died, or a restart request.
func gatewayCmd(debug bool) error {
	baseDir := internal.GetAgencyHome()
	logPath := startFileLogging(baseDir)

	// The PID lock is taken before connecting to any external service: if
	// another instance is already running this exits at once with a clear
	// error.
	lockFile, err := acquireLock(baseDir)
	if err != nil {
		return fmt.Errorf("startup aborted: %w", err)
	}
	defer releaseLock(lockFile)

	logger.InfoCF("gateway", "Starting", map[string]any{"app": app.Name(), "version": app.Version()})

	configPath := internal.GetConfigPath()
	store, cfg, bootDanglingRefs, err := openBootConfig(baseDir, configPath)
	if err != nil {
		return err
	}
	// Shared by boot, the watcher and the forced reload so a missing-model
	// reference alerts once per process, not once per reload.
	refAlerts := &modelRefAlerts{}

	// Lay out the data directory before anything
	// below opens the files it holds.
	layout.Prepare(cfg)
	applyLoggingConfig(cfg, logPath, debug)
	// Every model call is recorded from here on; shutdownGateway closes the
	// record once the agent loop has stopped.
	startAccounting(cfg, baseDir)
	warnNoDefaultModel(context.Background(), cfg, "No model configured, starting in unconfigured state")

	registerToolProviders()

	// Operator alerts: parked models, unreachable MCP servers, channels that
	// give up, failed jobs and reloads. Closed in shutdownGateway. Installed
	// before anything that can raise one at startup: an alert sent before
	// Set reaches the no-op default and is lost.
	operatorAlerter, alertsPath := newAlerter(baseDir, cfg.PermissionModes(config.AreaLogs))
	alerts.Set(operatorAlerter)
	refAlerts.report(operatorAlerter, bootDanglingRefs)

	providers.LogBypassEnabled(cfg)
	openAuditLog(baseDir)
	// A core service that dies after startup takes the process down through
	// here, so the service manager restarts it; see fatal.go.
	fatal := newFatalNotifier(operatorAlerter)
	msgBus := bus.NewMessageBus()
	// The forum service exists before the loop builds the agents' tools.
	forumHost := agent.NewForumHost()
	forumSvc := newForumService(forumHost)
	// Closed here on any return before the services own it; from then on
	// shutdownGateway closes it.
	forumOwned := true
	defer func() {
		if forumOwned {
			closeForums(forumSvc)
		}
	}()
	// So does the classifier service, closed the same way.
	classifierHost := agent.NewClassifierHost()
	classifierSvc := newClassifierService(classifierHost)
	classifierOwned := true
	defer func() {
		if classifierOwned {
			closeClassifiers(classifierSvc)
		}
	}()
	// And the knowledge-base store.
	knowledgeStore, err := newKnowledgeStore()
	if err != nil {
		return err
	}
	knowledgeOwned := true
	defer func() {
		if knowledgeOwned {
			closeKnowledge(knowledgeStore)
		}
	}()
	agentLoop, err := newGatewayAgentLoop(cfg, msgBus, forumHost, classifierHost, operatorAlerter)
	if err != nil {
		return err
	}

	// Record the pid so `agency status` can find THIS instance. Scoped to the data
	// directory because one binary runs several gateways on a host, and a CLI
	// command already resolves AGENCY_HOME to find the config. Written before the
	// services start, so an instance that is accepting connections is always
	// visible through the file (the usual daemon order); the deferred removal
	// still cleans up if startup fails below. Non-fatal: a gateway that cannot
	// write the file should still serve.
	if werr := pidfile.Write(cfg.DataDir()); werr != nil {
		logger.WarnCF("gateway", "could not write the pid file; `"+app.BinaryName()+" status` will not see this instance",
			map[string]any{"error": werr.Error()})
	}
	defer pidfile.Remove(cfg.DataDir())

	services, err := setupAndStartServices(cfg, agentLoop, msgBus, configPath, store, fatal)
	if err != nil {
		return err
	}
	services.Forum = forumSvc
	forumOwned = false
	services.Classifiers = classifierSvc
	classifierOwned = false
	services.Knowledge = knowledgeStore
	knowledgeOwned = false
	wireGatewayAPI(services, agentLoop, fatal, alertsPath)

	logger.InfoF(app.ShortName()+" started", map[string]any{"http": services.HTTPHost.HTTPAddrs(), "https": services.HTTPHost.HTTPSAddrs()})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Daily log rotation: roll agency.log/error.log at local midnight (and on
	// startup if agency.log predates today), pruning archives past retention.
	startLogRotation(ctx, logPath, cfg.Logging.RetentionDays, agentLoop.Alerter())

	go func() {
		if runErr := agentLoop.Run(ctx); runErr != nil {
			fatal.fatalService("agent-loop", runErr)
		}
	}()
	recoverForums(ctx, forumSvc, forumHost.Scopes, agentLoop.Started(), nil)
	startClassifiers(ctx, classifierSvc, agentLoop.Started(), nil)
	bindShellTools(ctx, agentLoop)

	run, stopWatchers := startGatewayRun(cfg, debug, agentLoop, services, msgBus, store, refAlerts, fatal)
	defer stopWatchers()
	return run.loop(ctx)
}

// openBootConfig opens the config store, refuses a config file more open than
// security.permissions.root.file_mode allows (a tighter one is set to it),
// writes any security.permissions key the file lacks, builds the runtime copy
// the gateway starts on, then holds the data directory to the permission
// modes that config sets. The store is the live configuration from here on,
// shared with the WebUI API so a save through it and the gateway's own reads
// never disagree. The runtime works on a pruned private copy; the store keeps
// the full on-disk config so invalid entries can be repaired through the
// WebUI. References to models that no longer exist are removed from the file.
func openBootConfig(baseDir, configPath string) (*config.Store, *config.Config, modelRefPrune, error) {
	store, err := openConfigStore(configPath)
	if err != nil {
		return nil, nil, modelRefPrune{}, fmt.Errorf("error loading config: %w", err)
	}
	// Before anything writes the file: a save would replace a loose file
	// with a correct one and hide that something else changed it.
	if err = perms.CheckConfig(configPath, store.Current().PermissionModes(config.AreaRoot).File, permsLogger()); err != nil {
		return nil, nil, modelRefPrune{}, fmt.Errorf("startup aborted: %w", err)
	}
	savePermissionDefaults(store)
	cfg, dangling, err := runtimeConfig(store)
	if err != nil {
		return nil, nil, modelRefPrune{}, fmt.Errorf("error loading config: %w", err)
	}
	warnOtherAccess(cfg)
	perms.SetPolicy(perms.PolicyFor(cfg))
	if err := enforceDataDirPerms(baseDir, perms.PolicyFor(cfg)); err != nil {
		return nil, nil, modelRefPrune{}, err
	}
	return store, cfg, dangling, nil
}

// startGatewayRun prepares the main loop and starts what it waits on: the
// config watcher, the reload API trigger and the service-token file watcher.
// The returned function stops the watchers.
func startGatewayRun(
	cfg *config.Config,
	debug bool,
	agentLoop *agent.AgentLoop,
	services *gatewayServices,
	msgBus *bus.MessageBus,
	store *config.Store,
	refAlerts *modelRefAlerts,
	fatal *fatalNotifier,
) (*gatewayRun, func()) {
	run := &gatewayRun{
		agentLoop: agentLoop,
		services:  services,
		msgBus:    msgBus,
		store:     store,
		refAlerts: refAlerts,
		fatal:     fatal,
	}
	reloadInterval := cfg.ConfigReloadInterval()
	logger.InfoF("Config reload watcher", map[string]any{"interval": reloadInterval.String()})
	var stopWatch func()
	run.configReloads, stopWatch, run.markConfigApplied = setupConfigWatcherPolling(store, reloadInterval,
		time.Duration(global.ConfigReloadDebounceSeconds)*time.Second, debug, agentLoop.Alerter(), refAlerts)
	run.forceReloads = setReloadTrigger(services)

	// Watch the service-token state file so `agency token` changes activate live
	// (writes are atomic, so no debounce is needed).
	var stopSvcWatch func()
	run.serviceTokenChanges, stopSvcWatch = setupFileChangeWatcher(clock.Real, servicetoken.Path(cfg.DataDir()), reloadInterval)
	return run, func() {
		stopSvcWatch()
		stopWatch()
	}
}

// startFileLogging enables file logging as early as possible, so startup,
// config load, prune warnings and any fatal error are captured in agency.log,
// not just on the console or journal. It returns the log file's path; the configured
// format and level are applied once the config is loaded
// (applyLoggingConfig).
func startFileLogging(baseDir string) string {
	logPath := filepath.Join(baseDir, "logs", global.LogFileName)
	logger.SetErrorLogLevel(logger.ParseLevel(global.ErrorLogLevel))
	if err := logger.EnableFileLogging(logPath, false); err != nil {
		logger.WarnCF("gateway", "Failed to enable file logging", map[string]any{"path": logPath, "error": err.Error()})
	}
	return logPath
}

// applyLoggingConfig applies the configured logging; the debug flag
// overrides the level. Log files created from here on take the logs modes.
func applyLoggingConfig(cfg *config.Config, logPath string, debug bool) {
	logModes := cfg.PermissionModes(config.AreaLogs)
	logger.SetFileModes(logModes.Dir, logModes.File)
	if cfg.Logging.File {
		if logErr := logger.EnableFileLogging(logPath, cfg.Logging.JSON); logErr != nil {
			logger.WarnCF("gateway", "Failed to enable file logging", map[string]any{"path": logPath, "error": logErr.Error()})
		}
	} else {
		logger.DisableFileLogging()
	}
	if !cfg.Logging.Console {
		logger.DisableConsole()
	}
	if debug {
		logger.SetLevel(logger.DEBUG)
		logger.DebugC("gateway", "Debug mode enabled")
	} else if cfg.Logging.Level != "" {
		logger.SetLevel(logger.ParseLevel(cfg.Logging.Level))
	}
	logger.SetLogMessageContent(cfg.Logging.LogMessageContent)
}

// warnNoDefaultModel logs, as a WARN with msg, why the agents' default
// model cannot be called, when it cannot.
func warnNoDefaultModel(ctx context.Context, cfg *config.Config, msg string) {
	if err := providers.CheckDefaultModel(ctx, cfg); err != nil {
		logger.WarnCF("gateway", msg, map[string]any{"detail": err.Error()})
	}
}

// newGatewayAgentLoop creates the agent loop, binds the forum and classifier
// hosts to it and logs what it started with. It refuses a configuration
// without a default agent.
func newGatewayAgentLoop(
	cfg *config.Config,
	msgBus *bus.MessageBus,
	forumHost *agent.ForumHost,
	classifierHost *agent.ClassifierHost,
	operatorAlerter alerter.Alerter,
) (*agent.AgentLoop, error) {
	agentLoop, err := agent.NewAgentLoop(context.Background(), cfg, msgBus, agent.OwnsDataDir())
	if err != nil {
		return nil, fmt.Errorf("error creating agent loop: %w", err)
	}
	forumHost.Bind(agentLoop)
	classifierHost.Bind(agentLoop)
	agentLoop.SetAlerter(operatorAlerter)
	logModes := cfg.PermissionModes(config.AreaLogs)
	agentLoop.SetDumpsDir(dump.Dir{
		Path:     filepath.Join(internal.GetAgencyHome(), "logs", "dumps"),
		DirMode:  logModes.Dir,
		FileMode: logModes.File,
	})

	startupInfo := agentLoop.GetStartupInfo()
	if len(startupInfo) == 0 {
		return nil, errors.New("no default agent configured — add at least one entry to agents.list in your config")
	}
	var toolsInfo, skillsInfo map[string]any
	if v, ok := startupInfo["tools"].(map[string]any); ok {
		toolsInfo = v
	}
	if v, ok := startupInfo["skills"].(map[string]any); ok {
		skillsInfo = v
	}
	logger.InfoCF("agent", "Agent initialized",
		map[string]any{
			"tools_count":      toolsInfo["count"],
			"skills_total":     skillsInfo["total"],
			"skills_available": skillsInfo["available"],
		})
	return agentLoop, nil
}

// wireGatewayAPI hands the WebUI API what only the running gateway has: the
// alerts file the Logs page tails, the alerter, and the restart request
// (POST /api/system/restart: a clean shutdown with a non-zero exit, for the
// service manager to start the gateway again).
func wireGatewayAPI(services *gatewayServices, agentLoop *agent.AgentLoop, fatal *fatalNotifier, alertsPath string) {
	api := services.WebServer.APIHandler()
	api.SetAlertsPath(alertsPath)
	api.SetAlerter(agentLoop.Alerter())
	api.SetRestart(fatal.requestRestart)
}

// setReloadTrigger lets POST /api/gateway/reload apply config changes at
// once, bypassing the watcher's debounce, so a WebUI save is not left out of
// the running config for the debounce window. The trigger sends a response
// channel on the returned channel and blocks until the reload completes.
func setReloadTrigger(services *gatewayServices) chan chan error {
	forceReload := make(chan chan error, 1)
	if services.WebServer == nil {
		return forceReload
	}
	services.WebServer.APIHandler().SetReloadTrigger(func() error {
		done := make(chan error, 1)
		select {
		case forceReload <- done:
			return <-done
		case <-time.After(5 * time.Second):
			return errors.New(app.ShortName() + " is busy; reload not accepted")
		}
	})
	return forceReload
}

// gatewayRun is the running gateway's main loop: what it waits on and what
// it acts on.
type gatewayRun struct {
	agentLoop *agent.AgentLoop
	services  *gatewayServices
	msgBus    *bus.MessageBus
	store     *config.Store
	refAlerts *modelRefAlerts
	fatal     *fatalNotifier

	configReloads       chan *config.Config
	markConfigApplied   func(configFileState)
	forceReloads        chan chan error
	serviceTokenChanges <-chan struct{}
}

// notifySignals is signal.Notify; replaced in tests, which deliver the signal
// themselves.
var notifySignals = signal.Notify

// loop waits for signals, failures and config or token changes until the
// gateway stops; the error is the exit reason.
func (r *gatewayRun) loop(ctx context.Context) error {
	// SIGTERM as well as SIGINT: systemd stops a unit with SIGTERM, whose
	// default disposition kills the process without the clean shutdown below.
	// SIGHUP reloads the configuration now (`network` sends it); the PID file
	// says so only once the signal is handled, since unhandled it ends the
	// process.
	sigChan := make(chan os.Signal, 1)
	notifySignals(sigChan, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	if err := pidfile.MarkReloadable(r.agentLoop.GetConfig().DataDir()); err != nil {
		logger.WarnCF("gateway", "PID file not updated; a command-line change applies at the next config check", map[string]any{"error": err.Error()})
	}

	for {
		select {
		case sig := <-sigChan:
			if sig == syscall.SIGHUP {
				if err := r.forceReload(ctx, "by signal"); err != nil {
					logger.Errorf("Config reload failed: %v", err)
				}
				continue
			}
			logger.Info("Shutting down...")
			shutdownGateway(r.services, r.agentLoop, true) //nolint:contextcheck // shutdown runs on its own bounded contexts, so it completes whatever the run context does
			return nil

		case failure := <-r.fatal.failed:
			// Same shutdown as SIGTERM; the failure becomes the exit reason and
			// NewGatewayCommand exits non-zero on it. fatalService has armed a
			// timer that exits regardless should this hang.
			logger.Info("Shutting down after a core service stopped...")
			shutdownGateway(r.services, r.agentLoop, true) //nolint:contextcheck // shutdown runs on its own bounded contexts, so it completes whatever the run context does
			return failure

		case restart := <-r.fatal.restart:
			// POST /api/system/restart: the same shutdown, and a non-zero exit
			// so the service manager starts the gateway again.
			logger.Info("Shutting down to restart...")
			shutdownGateway(r.services, r.agentLoop, true) //nolint:contextcheck // shutdown runs on its own bounded contexts, so it completes whatever the run context does
			return restart

		case newCfg := <-r.configReloads:
			r.reload(ctx, newCfg)

		case done := <-r.forceReloads:
			done <- r.forceReload(ctx, "via API")

		case <-r.serviceTokenChanges:
			logger.Info("🔑 Service-token file changed, reloading service tokens...")
			syncServiceTokensFromDisk(r.agentLoop.GetConfig(), r.agentLoop, r.services.MCPServer)
		}
	}
}

// reload applies a config the watcher validated, alerting when that fails.
func (r *gatewayRun) reload(ctx context.Context, newCfg *config.Config) {
	err := handleConfigReload(ctx, r.agentLoop, newCfg, r.services, r.msgBus)
	if err == nil {
		return
	}
	logger.Errorf("Config reload failed: %v", err)
	r.agentLoop.Alerter().Send(alerter.Alert{
		Title:       "Config reload failed",
		Description: "the reload was aborted part way; check the " + app.ShortName() + " log, services may not all be running",
		Details:     err.Error(),
		EventID:     "config",
	})
}

// forceReload applies the config file now, for the reload API and SIGHUP; by
// says which ("via API", "by signal").
func (r *gatewayRun) forceReload(ctx context.Context, by string) error {
	logger.Info("Forced config reload requested " + by)
	// Taken before reading, so a change written while this reload runs is
	// newer than what the watcher is told was applied.
	applied := configFileStateOf(r.store.Path())
	if _, err := r.store.Reload(); err != nil {
		return err
	}
	newCfg, dangling, err := runtimeConfig(r.store)
	if err != nil {
		return err
	}
	r.refAlerts.report(r.agentLoop.Alerter(), dangling)
	if err := handleConfigReload(ctx, r.agentLoop, newCfg, r.services, r.msgBus); err != nil {
		return err
	}
	// The watcher must not fire a second, disruptive reload for the same
	// change.
	r.markConfigApplied(applied)
	return nil
}
