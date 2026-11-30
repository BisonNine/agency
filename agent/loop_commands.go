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
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.bison9.com/agent/ctxengine/memory"

	"go.bison9.com/agency/bus"
	"go.bison9.com/agency/commands"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/routing"
	"go.bison9.com/agency/tools"
	"go.bison9.com/agency/utils"
)

func (al *AgentLoop) handleCommand(
	ctx context.Context,
	msg bus.InboundMessage,
	agent *AgentInstance,
	opts *processOptions,
) (string, bool) {
	if !commands.HasCommandPrefix(msg.Content) {
		return "", false
	}

	if al.cmdRegistry == nil {
		cmdName, _ := commands.ParseCommandName(msg.Content)
		if cmdName != "" {
			return "Unknown command: /" + cmdName, true
		}
		return "Unknown command.", true
	}

	rt := al.buildCommandsRuntime(ctx, agent, opts, msg)
	executor := commands.NewExecutor(al.cmdRegistry, rt)

	var commandReply string
	result := executor.Execute(ctx, commands.Request{
		Channel:  msg.Channel,
		ChatID:   msg.ChatID,
		SenderID: msg.SenderID,
		Text:     msg.Content,
		Reply: func(text string) error {
			commandReply = text
			return nil
		},
	})

	switch result.Outcome {
	case commands.OutcomeHandled:
		if result.Err != nil {
			return mapCommandError(result), true
		}
		if commandReply != "" {
			return commandReply, true
		}
		return "", true
	default:
		if result.Command != "" {
			return fmt.Sprintf("Unknown command: /%s. Type /help for available commands.", result.Command), true
		}
		return "Unknown command. Type /help for available commands.", true
	}
}

// buildCommandsRuntime is the Runtime the commands of msg run with: what
// every command may use, and the hooks bound to agent and its session when
// there is an agent.
func (al *AgentLoop) buildCommandsRuntime(
	ctx context.Context, agent *AgentInstance, opts *processOptions, msg bus.InboundMessage,
) *commands.Runtime {
	registry := al.GetRegistry()
	cfg := al.GetConfig()
	rt := &commands.Runtime{
		Config:          cfg,
		ListAgentIDs:    registry.List,
		ListDefinitions: al.cmdRegistry.Definitions,
		GetEnabledChannels: func() []string {
			if al.channelManager == nil {
				return nil
			}
			return al.channelManager.GetEnabledChannels()
		},
		GetSessionChannels: func() []string {
			if cfg == nil || agent == nil {
				return nil
			}
			return sessionChannelsForAgent(cfg.Bindings, agent.ID)
		},
		GetArchiveStats: func() (int, time.Time, time.Time) {
			if agent == nil || opts == nil {
				return 0, time.Time{}, time.Time{}
			}
			return archiveStats(archiveDBPath(agent.StateDir, opts.SessionKey))
		},
		GetMemoryStatus: func() string {
			if agent == nil || opts == nil {
				return ""
			}
			return al.cogmemSessionStatus(ctx, agent, opts.SessionKey)
		},
		SwitchChannel: func(value string) error {
			if al.channelManager == nil {
				return errors.New("channel manager not initialized")
			}
			if _, exists := al.channelManager.GetChannel(value); !exists && value != "cli" {
				return fmt.Errorf("channel '%s' not found or not enabled", value)
			}
			return nil
		},
		Uptime: func() time.Duration { return time.Since(al.startedAt) },
		AskAgent: func(ctx context.Context, target, text string) string {
			// The ask is billed to the code of the session it was typed in,
			// from that session's origin.
			if agent != nil && opts != nil {
				ctx = tools.WithBilling(ctx, al.billingFor(ctx, agent, opts.SessionKey))
				ctx = tools.WithOrigin(ctx, originFor(ctx, agent))
			}
			return al.commandAsk(ctx, msg, target, text)
		},
		WhisperAgent: func(ctx context.Context, target, text string) string {
			return al.commandWhisper(ctx, msg, target, text)
		},
		GetSessionStats: func() (int, int, int) {
			if agent == nil || agent.Sessions == nil || opts == nil {
				return 0, 0, 0
			}
			history := agent.Sessions.GetHistory(opts.SessionKey)
			summary := agent.Sessions.GetSummary(opts.SessionKey)
			return len(history), al.estimateTokens(history), len(summary)
		},
	}
	if agent != nil {
		rt.AgentName = agent.DisplayName()
		rt.GetContextWindow = func() int {
			if opts == nil {
				return agent.ContextWindow
			}
			return al.sessionLimits(agent, opts.SessionKey).contextWindow
		}
		al.addModelHooks(rt, cfg, agent, opts)
		al.addSessionToggleHooks(rt, agent, opts)
		al.addHistoryHooks(rt, agent, opts, msg) //nolint:contextcheck // compaction reporter: ctxengine's callback has no context, so it publishes on its own
		al.addCooldownHooks(rt)
		al.addTokenQuotaHooks(rt, agent)
	}
	return rt
}

// archiveStats reads the message count and time span of the session archive
// at path; zero when it cannot be opened.
func archiveStats(path string) (int, time.Time, time.Time) {
	store, err := memory.OpenReadOnly(path, logger.SDK())
	if err != nil {
		return 0, time.Time{}, time.Time{}
	}
	defer utils.CloseQuietly(store)
	count, first, last, statsErr := store.Stats()
	if statsErr != nil {
		logger.WarnCF("agent", "Failed to read archive stats", map[string]any{"path": path, "error": statsErr.Error()})
	}
	return count, first, last
}

// addModelHooks lets commands show and switch the session's model.
func (al *AgentLoop) addModelHooks(rt *commands.Runtime, cfg *config.Config, agent *AgentInstance, opts *processOptions) {
	rt.GetModelInfo = func() (name, provider, protocol, apiBase string) {
		return al.activeModelInfo(cfg, agent, opts)
	}
	rt.GetAgentModels = func() ([]commands.ModelEntry, int) {
		names := al.chatModelNames(agent)
		entries := make([]commands.ModelEntry, 0, len(names))
		for _, name := range names {
			e := commands.ModelEntry{Name: name}
			if info, ok := al.catalog.Get(name); ok {
				e.Provider = info.Provider.Name
			}
			entries = append(entries, e)
		}
		active := 0
		if opts != nil {
			active = al.getActiveModelIndex(agent, opts.SessionKey)
		}
		return entries, active
	}
	rt.SetActiveModel = func(idx int) (string, error) {
		if opts == nil {
			return "", errors.New("process options not available")
		}
		if err := al.setActiveModelIndex(agent, opts.SessionKey, idx); err != nil {
			return "", err
		}
		return al.chatModelNames(agent)[idx], nil
	}
}

// activeModelInfo describes the model active for this session (the /model
// selection, not just the agent's first candidate, so /status and /show
// model reflect the current choice). The provider name, wire protocol and
// base URL come from the model's named provider.
func (al *AgentLoop) activeModelInfo(cfg *config.Config, agent *AgentInstance, opts *processOptions) (name, provider, protocol, apiBase string) {
	sessionKey := ""
	if opts != nil {
		sessionKey = opts.SessionKey
	}
	active := al.activeModelName(agent, sessionKey)
	if active == "" {
		return "none", "", "", "" // no usable model: its turns fail
	}
	name = active
	if mc, err := cfg.GetModelConfig(active); err == nil && mc != nil {
		if mc.ModelName != "" {
			name = mc.ModelName
		} else if mc.Model != "" {
			name = mc.Model
		}
		if prov, perr := cfg.GetProvider(mc.Provider); perr == nil && prov != nil {
			provider = prov.Name
			protocol = prov.Protocol
			apiBase = prov.BaseURL
		}
	}
	return name, provider, protocol, apiBase
}

// addSessionToggleHooks lets commands read and set the session's
// /reasoning and /tools switches.
func (al *AgentLoop) addSessionToggleHooks(rt *commands.Runtime, agent *AgentInstance, opts *processOptions) {
	rt.GetExposeReasoning = func() bool {
		if opts == nil {
			return false
		}
		return al.getExposeReasoning(agent, opts.SessionKey)
	}
	rt.SetExposeReasoning = func(on bool) {
		if opts == nil {
			return
		}
		al.setExposeReasoning(agent, opts.SessionKey, on)
	}
	rt.GetShowToolActivity = func() bool {
		if opts == nil {
			return false
		}
		return al.getShowToolActivity(agent, opts.SessionKey)
	}
	rt.SetShowToolActivity = func(on bool) {
		if opts == nil {
			return
		}
		al.setShowToolActivity(agent, opts.SessionKey, on)
	}
}

// addHistoryHooks lets commands clear, compact and retry the session's
// conversation and learn what /cancel did.
func (al *AgentLoop) addHistoryHooks(rt *commands.Runtime, agent *AgentInstance, opts *processOptions, msg bus.InboundMessage) {
	rt.ClearHistory = func() error {
		return al.clearHistory(agent, opts, msg)
	}
	rt.CompactHistory = func(ctx context.Context) (string, error) {
		if opts == nil {
			return "", errors.New("process options not available")
		}
		cm, releaseCM := al.getContextManager(agent, opts.SessionKey) //nolint:contextcheck // compaction reporter: ctxengine's callback has no context, so it publishes on its own
		defer releaseCM()
		err := cm.Compact(ctx)
		report := ""
		if r := cm.LastCompactionReport(); r != nil {
			report = r.String()
		}
		return report, err
	}
	if opts != nil {
		sessionKey := opts.SessionKey
		rt.CancelPending = func(all bool) commands.CancelOutcome {
			running, skipped := al.takeCancelResult(sessionKey)
			o := commands.CancelOutcome{Agent: cancelName(agent), Running: running, Skipped: skipped, All: all}
			if all {
				o.Cancelled = al.cancelBackground(agent)
			} else {
				o.StillRunning = al.backgroundRunning(agent.toolIdentity())
			}
			return o
		}
	}
	rt.RetriggerLastMessage = func(ctx context.Context) error {
		return al.retriggerLastMessage(ctx, agent, opts, msg)
	}
}

// clearHistory runs /clear: the session is reset, its token reissued, and
// the agent told its context was cleared so it can re-orient.
func (al *AgentLoop) clearHistory(agent *AgentInstance, opts *processOptions, msg bus.InboundMessage) error {
	if opts == nil {
		return errors.New("process options not available")
	}
	if agent.Sessions == nil {
		return errors.New("sessions not initialized for agent")
	}
	cm, releaseCM := al.getContextManager(agent, opts.SessionKey)
	defer releaseCM()
	if err := cm.Reset(context.Background()); err != nil {
		logger.WarnCF("agent", "clear: Reset failed", map[string]any{
			"session_key": opts.SessionKey,
			"error":       err.Error(),
		})
		return err
	}
	// The model receives the fresh session token in the next dispatch's
	// system prompt.
	al.reissueSessionToken(agent, opts.SessionKey)
	// The same notice an agent-initiated clear delivers, minus a handoff. The
	// reset already happened above, so no reset metadata is set.
	notice := bus.InboundMessage{
		Channel:    msg.Channel,
		ChatID:     msg.ChatID,
		SenderID:   "system",
		SessionKey: opts.SessionKey,
		Content:    wrapClearNotice(""),
		Peer:       msg.Peer,
		Internal:   true,
		Metadata:   map[string]string{metadataKeyPreresolvedAgentID: agent.ID},
	}
	if agent.HumanModel != "" {
		return nil // a person gets no notice: it would be posted to them
	}
	go func() {
		pubCtx, cancel := context.WithTimeout(context.Background(), publishTimeout)
		defer cancel()
		if err := al.bus.PublishInbound(pubCtx, notice); err != nil {
			logger.WarnCF("agent", "clear: failed to publish clear notice", map[string]any{
				"session_key": opts.SessionKey, "error": err.Error(),
			})
		}
	}()
	return nil
}

// retriggerLastMessage runs /retry: the session's last user message is
// published again as a retry.
func (al *AgentLoop) retriggerLastMessage(ctx context.Context, agent *AgentInstance, opts *processOptions, msg bus.InboundMessage) error {
	if agent == nil || agent.Sessions == nil || opts == nil {
		return errors.New("session not available")
	}
	history := agent.Sessions.GetHistory(opts.SessionKey)
	lastUserMsg := ""
	for _, h := range slices.Backward(history) {
		if h.Role == "user" && h.Content != "" {
			lastUserMsg = h.Content
			break
		}
	}
	if lastUserMsg == "" {
		return errors.New("no previous message to retry")
	}
	retrigger := bus.InboundMessage{
		Channel:  msg.Channel,
		ChatID:   msg.ChatID,
		SenderID: msg.SenderID,
		Content:  lastUserMsg,
		Peer:     msg.Peer,
		IsRetry:  true,
		Internal: true,
	}
	go func() {
		pubCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), publishTimeout)
		defer cancel()
		if err := al.bus.PublishInbound(pubCtx, retrigger); err != nil {
			logger.WarnCF("agent", "Failed to retrigger message after /retry",
				map[string]any{"error": err.Error()})
		}
	}()
	return nil
}

// addCooldownHooks lets commands list and clear the catalogue's model
// cooldowns.
func (al *AgentLoop) addCooldownHooks(rt *commands.Runtime) {
	rt.ResetCooldown = func() { al.clearCooldowns() }
	rt.ClearCooldown = func(provider, model string) bool { return al.clearCooldown(provider, model) }
	rt.ListCooldowns = func() []commands.CooldownEntry { return al.listCooldowns() }
}

// addTokenQuotaHooks lets commands show and reset the agent's message-token
// quotas. They are scoped to THIS agent by its normalized id (the id the
// named-token store and message API key on).
func (al *AgentLoop) addTokenQuotaHooks(rt *commands.Runtime, agent *AgentInstance) {
	quotaAgentID := routing.NormalizeAgentID(agent.ID)
	rt.ListTokenQuota = func() []commands.TokenQuotaEntry {
		snap := al.MessageTokenQuota(quotaAgentID)
		out := make([]commands.TokenQuotaEntry, 0, len(snap))
		for _, q := range snap {
			out = append(out, commands.TokenQuotaEntry{
				Name:           q.Name,
				RatePerMin:     q.RatePerMin,
				BlockMinutes:   q.BlockMinutes,
				HitsInWindow:   q.HitsInWindow,
				Blocked:        q.Blocked,
				BlockRemaining: q.BlockRemaining,
			})
		}
		return out
	}
	rt.ResetTokenQuota = func(name string) int {
		return al.ResetMessageTokenBlocks(quotaAgentID, name)
	}
}

// sessionChannelsForAgent returns the distinct channel names that route to
// agentID via the supplied bindings. The result is the per-agent channel
// surface area — used by /status to avoid leaking the full daemon-wide
// channel list to callers on unrelated channels. Channel names are returned
// in the order they first appear in bindings; comparisons are case-insensitive
// for dedup but original casing is preserved in the output.
func sessionChannelsForAgent(bindings []config.AgentBinding, agentID string) []string {
	target := routing.NormalizeAgentID(agentID)
	seen := make(map[string]struct{})
	var out []string
	for _, b := range bindings {
		if !config.SameAgentID(b.AgentID, target) {
			continue
		}
		ch := strings.TrimSpace(b.Match.Channel)
		if ch == "" {
			continue
		}
		key := strings.ToLower(ch)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, ch)
	}
	return out
}

// archiveDBPath returns the on-disk path of the SQLite archive for a session
// of the agent whose state directory is stateDir.
func archiveDBPath(stateDir, sessionKey string) string {
	return memory.ArchivePath(filepath.Join(stateDir, sessionsDirName), sessionKey)
}

func mapCommandError(result commands.ExecuteResult) string {
	if result.Command == "" {
		return fmt.Sprintf("Failed to execute command: %v", result.Err)
	}
	return fmt.Sprintf("Failed to execute /%s: %v", result.Command, result.Err)
}

// metaSessionReset, when set to "true" on an inbound message's Metadata, tells
// processMessage to clear the session (preserving the archive) before handling
// the message. Set by session_clear so the reset happens at a clean turn
// boundary instead of mid-turn.
const metaSessionReset = "session_reset"

// selfClearCooldown rate-limits agent-initiated session_clear per session to
// prevent a clear→continue→clear runaway loop.
const selfClearCooldown = 10 * time.Second

// wrapClearNotice builds the system notice delivered to the agent on the fresh
// turn after a clear, optionally appending a self-authored handoff note.
func wrapClearNotice(handoff string) string {
	const base = "[System notice] Your active conversation was just cleared. Your long-term memory is " +
		"preserved — retrieve past messages with session_messages / session_search and past summaries " +
		"with session_summary_get."
	if h := strings.TrimSpace(handoff); h != "" {
		return base + "\n\nHandoff note you left yourself before clearing:\n" + h
	}
	return base
}

// allowSelfClear reports whether an agent-initiated session_clear may proceed for
// the session now, enforcing selfClearCooldown to bound runaway loops.
func (al *AgentLoop) allowSelfClear(sessionKey string) bool {
	now := time.Now()
	if v, ok := al.lastSelfClear.Load(sessionKey); ok {
		if last, ok := v.(time.Time); ok && now.Sub(last) < selfClearCooldown {
			return false
		}
	}
	al.lastSelfClear.Store(sessionKey, now)
	return true
}

// cancelName names agent in a /cancel reply: its display name, or a clone's
// label ("alice (clone 1a2b3c4d)").
func cancelName(agent *AgentInstance) string {
	if agent.Spec.IsClone() {
		return agent.Label()
	}
	return agent.DisplayName()
}
