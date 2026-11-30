/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package agent

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tenebris-tech/alerter"
	"go.bison9.com/agent/clock"
	"go.bison9.com/agent/cogmem/consolidate"
	"go.bison9.com/agent/hook"
	"go.bison9.com/agent/loop"
	"go.bison9.com/agent/models"
	"go.bison9.com/agent/toolkit"

	"go.bison9.com/agency/agentreg"
	"go.bison9.com/agency/alerts"
	"go.bison9.com/agency/bus"
	"go.bison9.com/agency/channels"
	"go.bison9.com/agency/commands"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/dump"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/media"
	"go.bison9.com/agency/msgtoken"
	"go.bison9.com/agency/providers"
	"go.bison9.com/agency/state"
	"go.bison9.com/agency/tools"
	toolsagents "go.bison9.com/agency/tools/agents"
	"go.bison9.com/agency/voice"
)

type AgentLoop struct {
	bus      *bus.MessageBus
	cfg      *config.Config
	registry *AgentRegistry
	running  atomic.Bool
	// stopping is set by Stop, before the turns are cancelled: work a
	// stopped turn leaves behind is not carried on (a wait task is
	// cancelled, not detached).
	stopping atomic.Bool
	// started is closed once Run has begun serving (see Started).
	started         chan struct{}
	startedOnce     sync.Once
	contextManagers sync.Map
	// deferredCompactions holds the agentID:sessionKey of each deferred age
	// compaction running in the background (runDeferredCompaction), so a
	// session never has two.
	deferredCompactions sync.Map
	channelManager      *channels.Manager
	mediaStore          media.MediaStore
	// transcriber is swapped by the gateway on every reload while turns
	// read it: always read it once, through currentTranscriber.
	transcriber atomic.Pointer[transcriberSlot]
	cmdRegistry *commands.Registry
	mcp         mcpRuntime
	mu          sync.RWMutex
	// activeRequests counts the turns and model calls in flight, for WaitTurns.
	activeRequests sync.WaitGroup
	// catalog is the process's model catalogue: every provider and model,
	// their clients and health, and each agent's models by purpose. The
	// pointer never changes; a reload that changes models hands it a new
	// catalogue (Adopt). catalogs builds them; catalogDigest is the digest of
	// the configuration the running one was built from (reloads are
	// serialized, so it needs no lock).
	catalog       *models.Catalog
	catalogs      *providers.CatalogBuilder
	catalogDigest string
	// assignMu serialises what states agents' lists in the catalogue
	// (assignOne, reconcileAll, adoptFor, removeSet). It is never held
	// across a model call. While it is held, the only locks taken are the
	// registry's own read lock and al.mu for reading; nothing that creates
	// agents or reloads is called under it.
	assignMu sync.Mutex
	// reloading serialises ReloadConfig: one reload decides, commits and
	// states its lists before the next starts.
	reloading sync.Mutex
	// listsGate keeps turns from choosing a model while a reload's agents
	// are visible but their lists are not yet stated: the reload write-locks
	// it in its commit and releases it once the adopt or reconcile is done;
	// selectTurnModel, setActiveModelIndex and agentInserted read-lock it.
	// Lock order: registry reload lock → registry lock → listsGate →
	// assignMu. A reader takes no registry lock while it holds listsGate
	// (the selection store reads selectionAgents, not the registry), and no
	// model call is made under it. assignMu's holders (reconcileAll,
	// adoptFor, removeSet) do read the registry: safe because the commit,
	// the only holder of the registry lock that waits on either, is kept
	// from them by the reload serialisation and, for agentInserted (which
	// also reads the registry and al.mu under the gate), by the registry
	// reload lock its creation holds. The gate stays held over the
	// registry's post-commit teardown, so turn starts wait for that too.
	// Only chat selection is gated.
	listsGate sync.RWMutex
	// selectionAgents is the instance each set was last stated for, by
	// agent id: what the selection store reads and writes choices through.
	selectionAgents sync.Map
	// unretired are the instances, by agent id and oldest first, whose sets
	// were stated and that are not retired yet. unretiredMu guards it and is
	// a leaf: nothing else is locked while it is held.
	unretiredMu sync.Mutex
	unretired   map[string][]*AgentInstance
	// removeSetHook and removeSetDone, when set (tests only), run in
	// removeSet once it has found that the registry still holds the retired
	// instance's id, and when it returns.
	removeSetHook func(inst *AgentInstance)
	removeSetDone func(inst *AgentInstance)
	// alerter receives operator alerts (parked models, dead MCP servers, …);
	// nil until SetAlerter, in which case Alerter() hands out a Nop.
	alerterMu       sync.RWMutex
	alerter         alerter.Alerter
	messageManagers map[string]*msgtoken.Manager // agentID -> manager (nil entry means disabled)
	// namedTokens holds the long-lived, user-named message-API tokens (one store
	// for all agents, persisted under internal/message-api-tokens.json). It is
	// separate from the rotating messageManagers: named tokens never expire and
	// are minted/revoked from the WebUI. The same instance is shared with the API
	// handler so a mint/revoke is visible to ValidateMessageToken immediately.
	namedTokens *msgtoken.NamedStore
	// agentStates holds the restart-recovery state managers of config
	// agents, by workspace (one manager per state file), made on first use so
	// an agent a reload adds gets one too. Guarded by agentStatesMu.
	agentStatesMu sync.Mutex
	agentStates   map[string]*state.Manager
	// sessions holds the per-session dispatch state (session scope key →
	// *sessionState): the goroutine running the session's turns, the messages
	// queued behind it and the /cancel bookkeeping. The scope key is resolved via
	// resolveMessageRoute before dispatch so that multiple channel:chatID pairs
	// that map to the same agent session share one entry and never process
	// concurrently. sessionsMu guards the map and every entry's refs/lastUsed;
	// pruneSessions drops entries idle for sessionIdleTTL with no holder.
	sessionsMu sync.Mutex
	sessions   map[string]*sessionState
	// turnSem bounds the turns running at once across all sessions
	// (agents.defaults.max_concurrent_turns); nil = unlimited.
	turnSem chan struct{}
	// spend sums dispatch cost per UTC day for the daily-spend alert.
	spend         dailySpend
	lastSelfClear sync.Map // session key → time.Time, rate-limits session_clear
	dumpsDir      dump.Dir
	startedAt     time.Time

	// exposeReasoning caches the per-session "expose reasoning to the user" flag
	// (write-through to CompactionState). Key = agent.ID + "\x00" + sessionKey.
	exposeReasoningMu    sync.Mutex
	exposeReasoningCache map[string]bool

	// showToolActivity caches the per-session "post tool-call breadcrumbs" flag
	// (write-through to CompactionState). Same key scheme.
	showToolActivityMu    sync.Mutex
	showToolActivityCache map[string]bool

	// sessionBilling caches each session's billing code (write-through to
	// CompactionState.BillingCode). Same key scheme; a value is a string.
	sessionBilling sync.Map

	// sessionTokenIssuer issues and revokes per-session MCP tokens. Wired in
	// once via SetSessionTokenIssuer with the process-lifetime store every MCP
	// server shares; nil when the MCP host is not configured.
	sessionTokenIssuer SessionTokenIssuer

	// cogmemManager schedules background cognitive-memory consolidation. Wired in
	// from the gateway at startup via SetCogmemManager; nil when cognitive memory
	// is not in use. Only ever consulted for cognitive agents (those allowed the
	// cogmem tools), so non-cognitive agents are entirely unaffected.
	cogmemManager *consolidate.Manager

	// Context manager idle eviction.
	// evictStop is closed by Close() to signal the eviction goroutine to exit.
	// evictTTL is the idle TTL after which an unused context manager is evicted.
	// evictInterval is how often the eviction pass runs.
	evictStop     chan struct{}
	evictTTL      time.Duration
	evictInterval time.Duration

	// mcpRetryStop is closed by Close() to stop the background MCP reconnect loop
	// (mcpRetryLoop), which recovers servers whose initial connect failed.
	mcpRetryStop chan struct{}

	// Background-task supervision. taskLive is the process-shared running-task
	// set, shared by every per-agent SubagentManager (across reloads) so the
	// supervisor never relaunches a task that is still running. Each config
	// agent's current manager hangs off its instance (spawnMgr). superStop is
	// closed by Close() to stop the supervisor goroutine.
	taskLive  *toolsagents.LiveSet
	superStop chan struct{}
	// tasks is the process's task registry: every running sub-agent and
	// task-model job on a context of its own, by id and owner. Every agent
	// instance and clone shares it (Spec.Tasks), so tasks outlive a reload.
	tasks *loop.Tasks

	// sweepWG tracks the temporary-agent sweeper, stopped by evictStop.
	sweepWG sync.WaitGroup

	// extraTools are the host-built tools added with RegisterTool, kept so a
	// temporary agent created later gets them too.
	extraToolsMu sync.Mutex
	extraTools   []toolkit.Tool

	// stopRun cancels the context Run derives for every turn it starts, with
	// errShuttingDown as the cause; set by Run, called by Stop. Guarded by
	// runMu.
	runMu   sync.Mutex
	stopRun context.CancelCauseFunc
	// runCtx is the context Run serves under (nil until Run), for background
	// work that must stop with the service (/ask). Guarded by runMu.
	runCtx context.Context

	// asks are the asks (Ask) waiting for their reply; whispers the messages
	// held for each agent's next message (Whisper).
	asks     askRegistry
	whispers whisperStore
	waits    waitGraph

	// humans holds the requests waiting for a person's answer (human agents).
	humans humanDesk
	// clock is what the loop's timing runs on: the turn budget, the asks,
	// the requests to people, retry backoffs, the session pruners, the
	// temporary-agent sweep (through registryClock) and the wait for a
	// replaced provider (nil: the system clock). Tests substitute a
	// clock.Fake; it is set before the loop runs anything and never after.
	clock clock.Clock
	// onWait, when set (tests only), is called as a turn starts to wait for
	// a resource another holds: a concurrent-turn slot, or a person busy
	// with another request. Like clock it is set before the loop runs
	// anything and never after, so turns read it without a lock.
	onWait func(waitKind)
	// dismisser clears a chat's indicators for a person's answer, which gets
	// no reply of its own: the channel manager (SetChannelManager); tests
	// substitute a fake.
	dismisser inboundDismisser
	// chatHolder holds a chat's typing, reaction and placeholder for a
	// turn's whole life: the channel manager (SetChannelManager); tests
	// substitute a fake.
	chatHolder chatHolder
	// fileChannels says which channels can send files: the channel manager
	// (SetChannelManager); tests substitute a fake.
	fileChannels fileChannels
	// storeFaults holds the session-store alerts to one when a store starts
	// refusing writes and one a day while it keeps refusing them (see
	// alertStoreFault).
	storeFaults alerts.Incidents
}

// clk is the clock the loop's timing runs on (AgentLoop.clock).
func (al *AgentLoop) clk() clock.Clock { return clock.Or(al.clock) }

// registryClock is the loop's clock as the agent registry's: each call goes
// to the clock the loop has at that moment, so a test that puts a fake on
// the loop after building it also moves the registry's idle times and sweep.
type registryClock struct{ al *AgentLoop }

func (c registryClock) Now() time.Time                         { return c.al.clk().Now() }
func (c registryClock) Since(t time.Time) time.Duration        { return c.al.clk().Since(t) }
func (c registryClock) Until(t time.Time) time.Duration        { return c.al.clk().Until(t) }
func (c registryClock) Sleep(d time.Duration)                  { c.al.clk().Sleep(d) }
func (c registryClock) After(d time.Duration) <-chan time.Time { return c.al.clk().After(d) }
func (c registryClock) NewTimer(d time.Duration) clock.Timer   { return c.al.clk().NewTimer(d) }
func (c registryClock) NewTicker(d time.Duration) clock.Ticker { return c.al.clk().NewTicker(d) }

func (c registryClock) AfterFunc(d time.Duration, f func()) clock.Timer {
	return c.al.clk().AfterFunc(d, f)
}

func (c registryClock) WithTimeout(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return c.al.clk().WithTimeout(parent, d)
}

func (c registryClock) WithDeadline(parent context.Context, deadline time.Time) (context.Context, context.CancelFunc) {
	return c.al.clk().WithDeadline(parent, deadline)
}

// errShuttingDown is the cause Stop gives the turn context. A turn ended by it
// is an interrupted turn: no reply is sent and its pending-turn flag is kept,
// so it is replayed when the gateway starts again.
var errShuttingDown error = &turnCauseError{text: "the service is shutting down", kind: hook.ErrShutdown}

// turnCause is one of the host's cancel causes: its own text, and the hook
// cause it is (errors.Is), which decides how the turn engine ends the turn.
type turnCauseError struct {
	text string
	kind error
}

func (c *turnCauseError) Error() string { return c.text }
func (c *turnCauseError) Unwrap() error { return c.kind }

// shuttingDown reports whether ctx was cancelled by Stop.
func shuttingDown(ctx context.Context) bool {
	return errors.Is(context.Cause(ctx), errShuttingDown)
}

// SessionTokenIssuer issues and revokes SST-prefixed session tokens used by
// session-scoped MCP tools (get_session_messages, search_session_messages).
// mcpserver.SessionTokenStore satisfies this interface.
type SessionTokenIssuer interface {
	// Issue generates and stores a new token for the given session. Returns
	// the SST<64hex> token, or "" on failure.
	Issue(agentID, sessionKey, archiveDir string) string
	// Revoke removes the token for a given session key.
	Revoke(sessionKey string)
	// RevokeAgent removes all tokens for a given agent.
	RevokeAgent(agentID string)
	// SetDepth records the sub-agent depth of the turn starting on sessionKey,
	// so MCP tool calls made with the session's token (CLI providers) run at
	// it. No-op when the sessionKey is unknown.
	SetDepth(sessionKey string, depth int)
	// SetTurnScope records the ask chain of the turn starting on sessionKey
	// (see tools.AskChain), the task it runs in (hook.TaskID) and its
	// inherited billing code (tools.InheritedBillingOf, nil for none) and
	// origin (tools.Origin, held in a value of the turn's own, nil for
	// none), so MCP tool calls made with the session's token carry them.
	// No-op when the sessionKey is unknown.
	SetTurnScope(sessionKey string, askChain []string, taskID string, billing *tools.InheritedBilling, origin *string)
	// EndTurnScope removes a turn's inherited billing code and origin (the
	// values given to SetTurnScope) from the session's token when the turn
	// ends, unless a later turn's replaced them.
	EndTurnScope(sessionKey string, billing *tools.InheritedBilling, origin *string)
	// BeginTurn records a turn of sessionKey whose final reply goes to chatID
	// on channel until the returned end is called, so MCP tool calls made
	// with the session's token (CLI providers) send their output for "the
	// current chat" (msg_send, msg_send_file, ForUser text, background
	// results) to that chat, as in-process tool calls do.
	BeginTurn(sessionKey, channel, chatID string) (end func())
}

// publishTimeout bounds handing one message to the bus, so a full queue
// delays a turn or a background delivery by at most this much.
const publishTimeout = 5 * time.Second

const (
	defaultResponse               = "I've completed processing but have no response to give. Increase `max_tool_iterations` in config.json."
	metadataKeyAccountID          = "account_id"
	metadataKeyGuildID            = "guild_id"
	metadataKeyTeamID             = "team_id"
	metadataKeyParentPeerKind     = "parent_peer_kind"
	metadataKeyParentPeerID       = "parent_peer_id"
	metadataKeyPreresolvedAgentID = "preresolved_agent_id"
)

// LoopOption configures NewAgentLoop.
type LoopOption func(*loopOptions)

type loopOptions struct {
	ownsDataDir bool
}

// OwnsDataDir marks the loop as the data directory's owner: the process that
// holds agency.lock (the gateway). Only the owner restores the saved temporary
// agents at start, removes stale temporary-agent directories and writes
// internal/temp_agents.json. Without it (`agency agent` running beside the
// service) the loop's temporary agents are kept in memory only and the
// service's are left alone.
func OwnsDataDir() LoopOption { return func(o *loopOptions) { o.ownsDataDir = true } }

func NewAgentLoop(
	ctx context.Context,
	cfg *config.Config,
	msgBus *bus.MessageBus,
	opts ...LoopOption,
) (*AgentLoop, error) {
	var lo loopOptions
	for _, opt := range opts {
		opt(&lo)
	}
	// The model alerts every catalogue reports to, for the life of the loop.
	modelAlerts := providers.NewModelAlerts()

	// Load the long-lived named message-API token store from the data dir. An
	// empty data dir (only happens in tests that build a bare Config) yields an
	// in-memory-only store so nothing is written to a relative path. A load error
	// (e.g. unreadable state file) is non-fatal: fall back to an empty in-memory
	// store so the gateway still boots; named tokens are then unusable until the
	// file is fixed, but rotating tokens and everything else keep working.
	namedTokenPath := ""
	if cfg.DataDir() != "" {
		namedTokenPath = msgtoken.NamedTokenPath(cfg.DataDir())
	}
	namedTokens, err := msgtoken.NewNamedStore(namedTokenPath)
	if err != nil {
		logger.WarnCF("message", "Failed to load named message-token store, starting empty",
			map[string]any{"error": err.Error()})
		alerts.Send(alerter.Alert{
			Title:       "Named message-token store unreadable",
			Description: namedTokenPath + ": named tokens do not work, and the next change overwrites the file",
			Details:     err.Error(),
			EventID:     "msgtoken:named",
		})
		namedTokens, err = msgtoken.NewNamedStore("")
		if err != nil {
			logger.ErrorCF("message", "Failed to create empty named message-token store",
				map[string]any{"error": err.Error()})
		}
	}

	al := &AgentLoop{
		bus:                   msgBus,
		cfg:                   cfg,
		cmdRegistry:           commands.NewRegistry(commands.BuiltinDefinitions()),
		agentStates:           make(map[string]*state.Manager),
		namedTokens:           namedTokens,
		sessions:              make(map[string]*sessionState),
		startedAt:             time.Now(),
		evictStop:             make(chan struct{}),
		started:               make(chan struct{}),
		mcpRetryStop:          make(chan struct{}),
		evictTTL:              defaultEvictTTL,
		evictInterval:         defaultEvictInterval,
		exposeReasoningCache:  make(map[string]bool),
		showToolActivityCache: make(map[string]bool),
		taskLive:              toolsagents.NewLiveSet(),
		superStop:             make(chan struct{}),
	}
	if n := cfg.Agents.Defaults.MaxConcurrentTurns; n > 0 {
		al.turnSem = make(chan struct{}, n)
	}
	// The catalogue runs on the loop's clock, so a test that puts a fake on
	// the loop moves cooldowns too.
	al.tasks = loop.NewTasks(registryClock{al}, hook.DefaultCancelGrace)
	al.catalogs = providers.NewCatalogBuilder(modelAlerts, registryClock{al})
	al.catalogs.SetSelectionStore(sessionSelections{al})
	al.catalog = al.catalogs.Build(cfg)
	al.catalogDigest = catalogDigest(cfg)

	// Build the registry: every config agent, then the temporary agents saved
	// by the previous run. The builder registers each agent's tools (session
	// closures, spawn/subagent, msg with shared MessageTool), so it runs once
	// al exists.
	registry, err := agentreg.New(ctx, cfg, agentreg.Hooks[*AgentInstance]{
		Build:    al.agentBuilder(),
		Retire:   al.retireAgent,
		Inserted: al.agentInserted,
		Closed:   al.agentClosed,
		Clock:    registryClock{al},
		Owner:    lo.ownsDataDir,
	})
	if err != nil {
		return nil, err
	}
	al.registry = registry
	al.reconcileAll(registry)

	// Per-agent state managers and message-token managers: config agents only.
	for _, agentID := range registry.List() {
		al.stateManager(agentID)
	}
	al.messageManagers = buildMessageManagers(registry, cfg)

	return al, nil
}

func (al *AgentLoop) Run(ctx context.Context) error {
	al.running.Store(true)
	al.startedOnce.Do(func() {
		if al.started != nil {
			close(al.started)
		}
	})

	// Every turn runs under this context, so Stop can abort the model requests,
	// CLI subprocesses and tool calls still in flight.
	ctx, stopRun := context.WithCancelCause(ctx)
	defer stopRun(nil)
	al.runMu.Lock()
	al.stopRun = stopRun
	al.runCtx = ctx
	al.runMu.Unlock()

	al.ensureMCPInitialized(ctx)

	// Start the background context-manager eviction goroutine.
	go al.evictContextManagers() //nolint:contextcheck // idle eviction closes managers on a fresh context so the archive flush completes regardless of the run context

	// Drop dispatch state for sessions that have been idle for an hour.
	go al.pruneSessions()

	// Delete temporary agents idle past their TTL (and any the configuration
	// can no longer build). One pass now catches those that expired while the
	// process was down.
	al.registry.Sweep(al.clk().Now())
	al.sweepWG.Go(func() { al.registry.RunSweeper(al.evictStop, agentreg.SweepInterval) })

	// Start the background MCP reconnect loop, which recovers desired servers whose
	// initial connect failed (so a transiently-down upstream needs no restart).
	go al.mcpRetryLoop(ctx)

	// Start the background task supervisor: periodically relaunches interrupted
	// callback tasks (.run markers with no live worker).
	go al.superviseTasks(ctx)

	al.recoverPendingTurns(ctx)

	for al.running.Load() {
		select {
		case <-ctx.Done():
			return nil
		default:
			msg, ok := al.bus.ConsumeInbound(ctx)
			if !ok {
				if ctx.Err() == nil {
					// The bus closed: nothing can arrive any more (Close
					// already dropped what was buffered). Polling it would
					// spin, and returning would cancel the turns in flight
					// as failures; wait for Stop, which ends them as a
					// shutdown, so Stop then WaitTurns behaves as always.
					logger.InfoCF("agent", "Message bus closed; the agent loop waits for shutdown", nil)
					<-ctx.Done()
					return nil
				}
				continue
			}
			al.dispatchInbound(ctx, msg)
		}
	}

	return nil
}

// Started is closed once Run has begun: from then on asks are accepted
// (the forum resumes its forums only after that).
func (al *AgentLoop) Started() <-chan struct{} { return al.started }

// runContext is the context Run serves under, or nil before Run.
func (al *AgentLoop) runContext() context.Context {
	al.runMu.Lock()
	defer al.runMu.Unlock()
	return al.runCtx
}

// dispatchInbound hands one inbound message to its session goroutine. A
// person's answer to a waiting request is taken here instead, in arrival
// order, before any goroutine could race it (human agents); a message that
// finds nothing waiting here is never retried as an answer later.
func (al *AgentLoop) dispatchInbound(ctx context.Context, msg bus.InboundMessage) {
	if al.takeHumanAnswer(ctx, msg) {
		return
	}
	al.activeRequests.Add(1)
	go al.processSessionMessage(ctx, msg)
}

// Stop ends Run and cancels the turns in flight. A cancelled turn is left
// pending, so it is replayed on the next start.
func (al *AgentLoop) Stop() {
	al.stopping.Store(true)
	// No task starts from now on; the running ones end without being
	// cancelled, so their records relaunch them after the restart.
	al.tasks.Shutdown(errShuttingDown)
	al.running.Store(false)
	al.runMu.Lock()
	stopRun := al.stopRun
	al.runMu.Unlock()
	if stopRun != nil {
		stopRun(errShuttingDown)
	}
}

// WaitTurns blocks until every turn and model request the loop started has
// returned, or until ctx ends, whose error it then returns. Call it after Stop
// and after Run has returned: a turn Stop cancelled may still be unwinding
// and writing to its session.
func (al *AgentLoop) WaitTurns(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		al.activeRequests.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// BeginMCPShutdown stops the MCP liveness probes and refuses reconnects, so
// servers the stop signal killed are not respawned while the gateway shuts
// down. The first step of a shutdown; Close closes the servers.
func (al *AgentLoop) BeginMCPShutdown() {
	if mgr := al.mcp.peekManager(); mgr != nil {
		mgr.BeginShutdown()
	}
}

// Close releases resources held by agent session stores. Call after Stop.
// Closing the sessions and the MCP servers shares ctx as their time budget:
// what is still busy when it ends is logged and abandoned, since the process
// is exiting.
func (al *AgentLoop) Close(ctx context.Context) {
	// Signal the eviction goroutine to stop and drain all remaining managers.
	// Use a non-blocking close in case Close() is called before Run().
	select {
	case <-al.evictStop:
		// already closed
	default:
		close(al.evictStop)
	}
	select {
	case <-al.mcpRetryStop:
		// already closed
	default:
		close(al.mcpRetryStop)
	}
	select {
	case <-al.superStop:
		// already closed
	default:
		close(al.superStop)
	}
	start := time.Now()
	al.drainContextManagers(ctx)
	logger.Infof("Shutdown: sessions closed in %.1fs", time.Since(start).Seconds())

	if mcpManager := al.mcp.takeManager(); mcpManager != nil {
		start = time.Now()
		if err := mcpManager.Close(ctx); err != nil {
			logger.ErrorCF("agent", "Failed to close MCP manager",
				map[string]any{
					"error": err.Error(),
				})
		}
		logger.Infof("Shutdown: MCP servers closed in %.1fs", time.Since(start).Seconds())
	}

	for _, mgr := range al.messageManagers {
		mgr.Stop()
	}

	// The sweeper stopped with evictStop; wait for a sweep in progress so it
	// cannot close an agent the registry closes next. Close runs once.
	al.sweepWG.Wait()
	al.GetRegistry().Close()
}

// SetSessionTokenIssuer wires the MCP session token store into the
// agent loop so that session tokens are issued when a new ContextManager is
// created and revoked on eviction or session clear.
func (al *AgentLoop) SetSessionTokenIssuer(sti SessionTokenIssuer) {
	al.mu.Lock()
	defer al.mu.Unlock()
	al.sessionTokenIssuer = sti
}

// SetCogmemManager wires the cognitive-memory consolidation manager into the
// agent loop. The loop notifies it (OnMessage) on archive writes for cognitive
// agents only. Nil → cognitive memory inert (non-cognitive agents are never
// affected regardless).
func (al *AgentLoop) SetCogmemManager(mgr *consolidate.Manager) {
	al.mu.Lock()
	defer al.mu.Unlock()
	al.cogmemManager = mgr
}

func (al *AgentLoop) SetChannelManager(cm *channels.Manager) {
	al.channelManager = cm
	if cm != nil {
		al.dismisser = cm
		al.chatHolder = cm
		al.fileChannels = cm
	} else {
		al.dismisser = nil
		al.chatHolder = nil
		al.fileChannels = nil
	}
}

// ReloadConfig rebuilds the agents against cfg and swaps it in, with proper
// synchronization. It uses a context to allow timeout control from the
// caller. Returns an error if the reload fails or context is canceled.
func (al *AgentLoop) ReloadConfig(ctx context.Context, cfg *config.Config) error {
	if cfg == nil {
		return errors.New("config cannot be nil")
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("context canceled before registry creation: %w", err)
	}

	al.reloading.Lock()
	defer al.reloading.Unlock()
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("context canceled before registry creation: %w", err)
	}
	registry := al.GetRegistry()

	// A reload that changes what the catalogue is built from (catalogDigest)
	// adopts a new catalogue: its models start with no cooldown. Any other
	// reload keeps the running catalogue, and with it the cooldowns; every
	// agent's lists are stated anew either way.
	digest := catalogDigest(cfg)
	committed, err := al.reloadRegistry(ctx, registry, cfg)
	if committed {
		// The commit took listsGate: no turn chooses a model until the new
		// agents' lists are stated. Stated even when the reload then
		// failed; a reload that did not commit changes no list.
		al.stateListsAfterCommit(registry, cfg, digest)
	}
	if err != nil {
		return err
	}

	// Whispers held for an agent the new configuration removed are dropped;
	// rebuilt agents keep theirs.
	al.whispers.prune(func(id string) bool {
		_, ok := registry.Get(id)
		return ok
	})
	al.replaceMessageManagers(registry, cfg)

	// Have cached ContextManagers rebuilt from the new config, since per-session
	// config is baked in at creation (notably the summarization model chain).
	// Idle sessions are evicted now; sessions in use keep their manager and
	// session token until released, then rebuild on their next access.
	al.invalidateContextManagers(ctx)

	logger.InfoCF("agent", "Provider and config reloaded successfully",
		map[string]any{
			"model": cfg.Agents.Defaults.DefaultModelName(),
		})

	return nil
}

// reloadRegistry rebuilds every agent against the new config (config agents
// from the config, temporary agents against it too), each with its tools
// registered the same way as at start. Nothing changes
// until all are built; then the registry swaps them in one step and, in the
// same step, the config is swapped here, so readers see a consistent pair. A
// ctx that ends first returns at once: the rebuild is abandoned (the commit
// refuses) and closes what it built. Whichever of the commit and the
// abandonment comes first wins. Panics are recovered and reported as a
// failed reload. committed says whether the registry swapped the agents in.
func (al *AgentLoop) reloadRegistry(
	ctx context.Context,
	registry *AgentRegistry,
	cfg *config.Config,
) (committed bool, err error) {
	const (
		reloadPending int32 = iota
		reloadCommitted
		reloadAbandoned
	)
	var outcome atomic.Int32
	done := make(chan error, 1)
	go func() {
		var err error
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("panic during registry creation: %v", r)
				logger.ErrorCF("agent", "Panic during registry creation",
					map[string]any{"panic": r})
			}
			done <- err
		}()
		err = registry.Reload(ctx, cfg, al.agentBuilder(), func() bool {
			if !outcome.CompareAndSwap(reloadPending, reloadCommitted) {
				return false
			}
			// Released by stateListsAfterCommit: committed is reported
			// on every path from here.
			al.listsGate.Lock()
			al.mu.Lock()
			al.cfg = cfg
			al.mu.Unlock()
			return true
		})
	}()
	select {
	case err := <-done:
		if err != nil {
			return outcome.Load() == reloadCommitted, fmt.Errorf("registry creation failed: %w", err)
		}
	case <-ctx.Done():
		if outcome.CompareAndSwap(reloadPending, reloadAbandoned) {
			return false, fmt.Errorf("context canceled during registry creation: %w", ctx.Err())
		}
		// The swap already happened: finish the reload.
		if err := <-done; err != nil {
			return true, fmt.Errorf("registry creation failed: %w", err)
		}
	}
	return true, nil
}

// replaceMessageManagers rebuilds the callback managers against the new
// registry and config, so tokens are no longer validated against the old
// config (e.g. an agent whose callbacks were since disabled), and stops the
// superseded ones. Their tokens persist on disk and are reloaded by the
// rebuilt manager for still-enabled agents.
func (al *AgentLoop) replaceMessageManagers(registry *AgentRegistry, cfg *config.Config) {
	newCallbackManagers := buildMessageManagers(registry, cfg)
	al.mu.Lock()
	oldCallbackManagers := al.messageManagers
	al.messageManagers = newCallbackManagers
	al.mu.Unlock()
	for _, mgr := range oldCallbackManagers {
		mgr.Stop()
	}
}

// GetRegistry returns the current registry (thread-safe)
func (al *AgentLoop) GetRegistry() *AgentRegistry {
	al.mu.RLock()
	defer al.mu.RUnlock()
	return al.registry
}

// GetConfig returns the current config (thread-safe)
func (al *AgentLoop) GetConfig() *config.Config {
	al.mu.RLock()
	defer al.mu.RUnlock()
	return al.cfg
}

// SetMediaStore injects a MediaStore for media lifecycle management. Tools
// that send files reach it through the loop (SendFiles) when they run.
func (al *AgentLoop) SetMediaStore(s media.MediaStore) {
	al.mediaStore = s
}

// transcriberSlot holds the current transcriber (nil: transcription off).
type transcriberSlot struct{ t voice.Transcriber }

// SetTranscriber injects a voice transcriber for agent-level audio
// transcription; nil turns it off. Safe while turns are transcribing: a
// turn keeps the transcriber it read.
func (al *AgentLoop) SetTranscriber(t voice.Transcriber) {
	al.transcriber.Store(&transcriberSlot{t: t})
}

// currentTranscriber is the transcriber now set, or nil.
func (al *AgentLoop) currentTranscriber() voice.Transcriber {
	if s := al.transcriber.Load(); s != nil {
		return s.t
	}
	return nil
}

// SetDumpsDir configures the directory where diagnostic dump files are written.
// An empty Path disables dumping.
func (al *AgentLoop) SetDumpsDir(dir dump.Dir) { al.dumpsDir = dir }

// GetStartupInfo returns information about loaded tools and skills for logging.
func (al *AgentLoop) GetStartupInfo() map[string]any {
	info := make(map[string]any)

	registry := al.GetRegistry()
	agent := registry.Default()
	if agent == nil {
		return info
	}

	// Tools info
	toolsList := agent.Tools.List()
	info["tools"] = map[string]any{
		"count": len(toolsList),
		"names": toolsList,
	}

	// Skills info
	info["skills"] = agent.ContextBuilder.GetSkillsInfo()

	// Agents info
	info["agents"] = map[string]any{
		"count": len(registry.List()),
		"ids":   registry.List(),
	}

	return info
}

// SetAlerter installs the operator alerter: on the model alerts (the
// catalogue's and the task models' cooldowns), and on anything created later
// that alerts (the MCP manager). Call once at startup.
func (al *AgentLoop) SetAlerter(a alerter.Alerter) {
	al.alerterMu.Lock()
	al.alerter = a
	al.alerterMu.Unlock()
	if al.catalogs != nil {
		al.catalogs.Alerts().SetAlerter(a)
	}
}

// CloseModels closes the model catalogue: no model call is made after it,
// the calls in flight are waited for until ctx ends, and the clients the
// catalogue built are closed. For a full shutdown.
func (al *AgentLoop) CloseModels(ctx context.Context) error {
	return al.catalog.Close(ctx)
}

// Alerter returns the installed alerter, or a Nop when none was installed, so
// callers never check for nil.
func (al *AgentLoop) Alerter() alerter.Alerter {
	al.alerterMu.RLock()
	defer al.alerterMu.RUnlock()
	if al.alerter == nil {
		return alerter.Nop{}
	}
	return al.alerter
}
