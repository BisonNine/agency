/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package agentreg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	cogmemstore "go.bison9.com/agent/cogmem/store"

	"go.bison9.com/agency/cogmemhost"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/fileutil"
	"go.bison9.com/agency/global"
	"go.bison9.com/agency/internal/perms"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/routing"
)

// TempDirName is the directory under <AGENCY_HOME>/internal that holds the
// temporary agents, one <uuid> directory each.
const TempDirName = "temp"

// StateFileName is the file under <AGENCY_HOME>/internal that lists the
// temporary agents that survive a restart (those without an ephemeral
// memory).
const StateFileName = "temp_agents.json"

// Option is an option for both CreateClone and CreateFresh.
type Option func(*createOptions)

func (f Option) applyClone(o *createOptions) { f(o) }
func (f Option) applyFresh(o *createOptions) { f(o) }

// CloneOption configures CreateClone: an Option, CloneModel, CloneModels or
// WithCardPrompt.
type CloneOption interface{ applyClone(o *createOptions) }

// FreshOption configures CreateFresh: an Option, WithSystemPrompt,
// WithoutMemory or SingleShot.
type FreshOption interface{ applyFresh(o *createOptions) }

// cloneOnly is an option only CreateClone takes.
type cloneOnly func(*createOptions)

func (f cloneOnly) applyClone(o *createOptions) { f(o) }

// freshOnly is an option only CreateFresh takes.
type freshOnly func(*createOptions)

func (f freshOnly) applyFresh(o *createOptions) { f(o) }

type createOptions struct {
	ttl time.Duration
	// clone makes the agent a clone of source.
	clone     bool
	source    string
	ephemeral bool
	owner     string
	purpose   string
	// cloneModel replaces a clone's model list with this one model.
	cloneModel string
	// cloneModels replaces a clone's model list with this list, unless
	// cloneModel is set.
	cloneModels []string
	// cardPrompt is a clone's own rendered character card (Spec.CardPrompt).
	cardPrompt string
	// The fresh-agent options.
	systemPrompt    string
	hasSystemPrompt bool
	noMemory        bool
	singleShot      bool
}

// mode is the fresh agent's mode the options select: single-shot wins over
// no memory, and memory is the default.
func (o createOptions) mode() Mode {
	switch {
	case o.singleShot:
		return ModeSingleShot
	case o.noMemory:
		return ModeNoMemory
	default:
		return ModeMemory
	}
}

// OwnedBy records the agent that creates the temporary agent (Spec.Owner),
// so that agent can be told apart from others after a restart.
func OwnedBy(agentID string) Option {
	return func(o *createOptions) { o.owner = routing.NormalizeAgentID(agentID) }
}

// WithPurpose records what the temporary agent is created for
// (Spec.Purpose), so the host can tell it apart later, across restarts.
func WithPurpose(purpose string) Option { return func(o *createOptions) { o.purpose = purpose } }

// CloneModel makes a clone run on model, one of its source's models, instead
// of its source's list.
func CloneModel(model string) CloneOption {
	return cloneOnly(func(o *createOptions) { o.cloneModel = strings.TrimSpace(model) })
}

// CloneModels makes a clone run on models, in order, instead of its source's
// list: the source's worker models. Entries are trimmed and blank ones
// dropped; a CloneModel wins over it.
func CloneModels(models []string) CloneOption {
	var list []string
	for _, m := range models {
		if m = strings.TrimSpace(m); m != "" {
			list = append(list, m)
		}
	}
	return cloneOnly(func(o *createOptions) { o.cloneModels = list })
}

// WithCardPrompt gives a clone its own character card: text, the card
// rendered by the host, replaces whatever card its source has in the clone's
// prompt (Spec.CardPrompt). Blank text is ignored.
func WithCardPrompt(text string) CloneOption {
	return cloneOnly(func(o *createOptions) { o.cardPrompt = strings.TrimSpace(text) })
}

// Temp sets how long the agent may sit idle before the sweep deletes it
// (default DefaultTTL).
func Temp(ttl time.Duration) Option { return func(o *createOptions) { o.ttl = ttl } }

// EphemeralMemory makes the agent's memory read-only to the loop: recalled
// from, but nothing is observed into it or consolidated. An ephemeral agent
// is not saved across restarts.
func EphemeralMemory() Option { return func(o *createOptions) { o.ephemeral = true } }

// WithSystemPrompt sets a fresh agent's whole system prompt (default
// DefaultSystemPrompt).
func WithSystemPrompt(text string) FreshOption {
	return freshOnly(func(o *createOptions) { o.systemPrompt, o.hasSystemPrompt = text, true })
}

// WithoutMemory gives a fresh agent no cognitive memory; it still keeps its
// conversation.
func WithoutMemory() FreshOption { return freshOnly(func(o *createOptions) { o.noMemory = true }) }

// SingleShot makes a fresh agent keep nothing: no memory, and every turn
// starts on a blank context (the system prompt and the new message only).
func SingleShot() FreshOption { return freshOnly(func(o *createOptions) { o.singleShot = true }) }

// CreateClone adds a clone of the config agent sourceID and returns its UUID
// id: the same workspace, tools, models and configuration (always its
// source's current ones), its own conversation, and a snapshot of the
// source's memory. The memory snapshot and the build run outside the
// registry's lock, so creations run in parallel.
func (r *Registry[T]) CreateClone(sourceID string, opts ...CloneOption) (string, error) {
	id, _, err := r.create(config.AgentConfig{}, cloneOptions(sourceID, opts), false)
	return id, err
}

// CreateCloneInTurn is CreateClone with a turn already begun on the new
// agent, before anything else can see it, so it cannot be deleted, disposed
// or replaced before its first turn; end ends that turn.
func (r *Registry[T]) CreateCloneInTurn(sourceID string, opts ...CloneOption) (id string, end func(), err error) {
	return r.create(config.AgentConfig{}, cloneOptions(sourceID, opts), true)
}

// CreateFresh adds a fresh temporary agent and returns its UUID id: cfg (its
// id ignored) with an empty workspace of its own under
// <AGENCY_HOME>/internal/temp/<uuid>/workspace, no tools, no prompt files and
// no skills. Its system prompt is WithSystemPrompt's text or
// DefaultSystemPrompt, and its mode (ModeMemory unless WithoutMemory or
// SingleShot) decides its cognitive memory, overriding cfg.Cogmem.
func (r *Registry[T]) CreateFresh(cfg config.AgentConfig, opts ...FreshOption) (string, error) {
	o := createOptions{ttl: DefaultTTL}
	for _, opt := range opts {
		opt.applyFresh(&o)
	}
	id, _, err := r.create(cfg, o, false)
	return id, err
}

// cloneOptions are the options of a clone of sourceID.
func cloneOptions(sourceID string, opts []CloneOption) createOptions {
	o := createOptions{ttl: DefaultTTL}
	for _, opt := range opts {
		opt.applyClone(&o)
	}
	o.clone, o.source = true, sourceID
	return o
}

// create adds a temporary agent: a clone of o.source when o.clone is set (cfg is then
// unused), otherwise a fresh agent with cfg.
func (r *Registry[T]) create(cfg config.AgentConfig, o createOptions, inTurn bool) (string, func(), error) {
	if o.ttl <= 0 {
		return "", nil, fmt.Errorf("agentreg: TTL must be positive, got %s", o.ttl)
	}
	if o.hasSystemPrompt && strings.TrimSpace(o.systemPrompt) == "" {
		return "", nil, errors.New("agentreg: the system prompt is empty")
	}

	// Held for reading from reading the configuration to inserting the agent:
	// a reload either finished before (this agent is built against its
	// configuration) or starts after (and rebuilds this agent). Creations do
	// not wait for each other.
	r.reloadMu.RLock()
	defer r.reloadMu.RUnlock()

	r.mu.RLock()
	closed, current, build := r.closed, r.cfg, r.build
	var src *entry[T]
	if o.clone {
		if se, ok := r.entries[routing.NormalizeAgentID(o.source)]; ok && se.spec.Origin == OriginConfig {
			src = se
		}
	}
	r.mu.RUnlock()
	if closed {
		return "", nil, ErrClosed
	}

	root, err := r.root()
	if err != nil {
		return "", nil, err
	}
	id := uuid.NewString()
	stateDir := filepath.Join(root, id)
	spec, err := r.newTempSpec(cfg, o, src, id, stateDir)
	if err != nil {
		return "", nil, err
	}
	spec.Owner, spec.Purpose = o.owner, o.purpose
	if err = refuseHuman(current, spec); err != nil {
		return "", nil, err
	}
	if missing := missingModels(current, spec.Config); len(missing) > 0 {
		return "", nil, fmt.Errorf("agentreg: model(s) %v are not configured", missing)
	}
	if err = fileutil.MkdirAllExact(spec.StateDir, perms.SecretModes().Dir); err != nil {
		removeDir(spec.StateDir) // whatever part of it was made
		return "", nil, fmt.Errorf("agentreg: create %s: %w", spec.StateDir, err)
	}
	if src != nil {
		snapshotMemory(src.spec, spec)
	}
	// Not the creating call's context: the agent outlives the call (and the
	// turn) that created it.
	inst, err := build(context.Background(), current, spec)
	if err != nil {
		removeDir(spec.StateDir)
		return "", nil, fmt.Errorf("agentreg: build %s: %w", spec.Label(), err)
	}

	e := &entry[T]{inst: inst, spec: spec, meta: newMeta(r.clock.Now(), o.ttl)}
	if inTurn {
		e.meta.busy.Add(1)
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		closeQuietly(inst, spec)
		removeDir(spec.StateDir)
		return "", nil, ErrClosed
	}
	r.entries[id] = e
	r.mu.Unlock()

	if r.inserted != nil {
		r.inserted(spec, inst)
	}
	if persisted(spec) {
		r.persist()
	}
	logger.InfoCF("agent", "Created temporary agent", map[string]any{
		"agent_id": id, "agent": spec.Label(), "source": spec.SourceID,
		"ephemeral_memory": spec.Ephemeral, "ttl": o.ttl.String(), "mode": string(spec.Mode),
	})
	end := func() {}
	if inTurn {
		end = r.endTurn(e)
	}
	return id, end, nil
}

// newTempSpec is the spec of a new temporary agent: a clone of src when the
// options make a clone, otherwise a fresh agent with cfg.
func (r *Registry[T]) newTempSpec(cfg config.AgentConfig, o createOptions, src *entry[T], id, stateDir string) (Spec, error) {
	if o.clone {
		if src == nil {
			return Spec{}, fmt.Errorf("%w: clone source %q is not a configured agent", ErrNotFound, o.source)
		}
		spec, err := cloneSpec(src.spec, id, stateDir, o.ephemeral)
		if err != nil {
			return Spec{}, err
		}
		spec.CardPrompt = o.cardPrompt
		// The caller checks the models are the source's; create checks
		// they are configured.
		spec.CloneModel = o.cloneModel
		if o.cloneModel == "" {
			spec.CloneModels = slices.Clone(o.cloneModels)
		}
		spec.Config.Models = cloneModels(spec.Config.Models, spec.CloneModel, spec.CloneModels)
		return spec, nil
	}
	ac, err := copyAgentConfig(cfg)
	if err != nil {
		return Spec{}, err
	}
	prompt := DefaultSystemPrompt
	if o.hasSystemPrompt {
		prompt = o.systemPrompt
	}
	return freshSpec(ac, id, stateDir, o.mode(), prompt, o.ephemeral), nil
}

// freshSpec is the spec of a fresh temporary agent with configuration ac. The
// mode decides the cognitive memory, whatever ac says.
func freshSpec(ac config.AgentConfig, id, stateDir string, mode Mode, prompt string, ephemeral bool) Spec {
	ac.ID, ac.Default = id, false
	memory := mode == ModeMemory
	ac.Cogmem = &memory
	return Spec{
		ID: id, Config: &ac, Origin: OriginTemp, StateDir: stateDir,
		Workspace: freshWorkspace(stateDir), Ephemeral: ephemeral, Fresh: true,
		Mode: mode, SystemPrompt: prompt,
	}
}

// cloneSpec is the spec of a clone of src: a copy of src's current
// configuration with the clone's id, src's workspace, its own state dir.
func cloneSpec(src Spec, id, stateDir string, ephemeral bool) (Spec, error) {
	ac, err := copyAgentConfig(*src.Config)
	if err != nil {
		return Spec{}, err
	}
	ac.ID, ac.Default = id, false
	return Spec{
		ID: id, Config: &ac, Origin: OriginTemp, SourceID: src.ID,
		Workspace: src.Workspace, StateDir: stateDir, Ephemeral: ephemeral,
	}, nil
}

// cloneModels is a clone's model list: only model when one is set, else a
// copy of models when it names any, else its source's.
func cloneModels(source []string, model string, models []string) []string {
	switch {
	case model != "":
		return []string{model}
	case len(models) > 0:
		return slices.Clone(models)
	default:
		return source
	}
}

// freshWorkspace is a fresh temporary agent's own workspace.
func freshWorkspace(stateDir string) string { return filepath.Join(stateDir, "workspace") }

// persisted reports whether an agent is saved across restarts: a temporary
// agent whose memory is not ephemeral.
func persisted(spec Spec) bool { return spec.Origin == OriginTemp && !spec.Ephemeral }

func removeDir(path string) {
	if err := os.RemoveAll(path); err != nil {
		logger.WarnCF("agent", "Failed to remove temporary agent directory",
			map[string]any{"path": path, "error": err.Error()})
	}
}

// snapshotMemory copies the source's cognitive memory into the clone's state
// directory. Best-effort: a source without memory gives the clone an empty one.
func snapshotMemory(src, dst Spec) {
	from := cogmemstore.DBPath(cogmemhost.Dir(src.StateDir))
	if _, err := os.Stat(from); err != nil {
		return
	}
	dir := cogmemhost.Dir(dst.StateDir)
	if err := fileutil.MkdirAllExact(dir, perms.SecretModes().Dir); err != nil {
		logger.WarnCF("agent", "clone memory snapshot dir failed",
			map[string]any{"agent": dst.Label(), "error": err.Error()})
		return
	}
	to := cogmemstore.DBPath(dir)
	if err := cogmemstore.Snapshot(context.Background(), from, to); err != nil {
		logger.WarnCF("agent", "clone memory snapshot failed",
			map[string]any{"agent": dst.Label(), "error": err.Error()})
	}
}

// copyAgentConfig deep-copies an agent configuration.
func copyAgentConfig(ac config.AgentConfig) (config.AgentConfig, error) {
	var out config.AgentConfig
	b, err := json.Marshal(ac)
	if err != nil {
		return out, fmt.Errorf("agentreg: copy agent config: %w", err)
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return out, fmt.Errorf("agentreg: copy agent config: %w", err)
	}
	return out, nil
}

// Delete removes a temporary agent: the host releases what it caches for it,
// its instance is closed and its directory removed. It refuses a config agent
// and an agent that is in a turn. Only the map update takes the registry's
// lock.
func (r *Registry[T]) Delete(id string) error {
	return r.deleteEntry(routing.NormalizeAgentID(id), "deleted")
}

// DeleteWhenIdle is Delete for an agent that may be in a turn: an idle one
// is deleted now, one in a turn as soon as its last turn ends (it then
// returns ErrDeletePending, wrapped). It refuses what Delete refuses, except
// an agent in a turn. A pending deletion is not saved: an agent whose turn
// is ended by the service stopping is restored at the next start.
func (r *Registry[T]) DeleteWhenIdle(id string) error {
	id = routing.NormalizeAgentID(id)
	r.mu.RLock()
	e, ok := r.entries[id]
	switch {
	case r.closed:
		r.mu.RUnlock()
		return ErrClosed
	case !ok:
		r.mu.RUnlock()
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	case e.spec.Origin != OriginTemp:
		r.mu.RUnlock()
		return fmt.Errorf("%w: %s", ErrNotTemp, id)
	}
	// Marked before the attempt: a turn that ends (or starts and ends)
	// meanwhile sees the mark and deletes it.
	e.meta.deleteWhenIdle.Store(true)
	r.mu.RUnlock()
	err := r.deleteEntry(id, "deleted")
	switch {
	case errors.Is(err, ErrBusy):
		logger.InfoCF("agent", "Temporary agent is in a turn; it is deleted when the turn ends",
			map[string]any{"agent_id": id, "label": e.spec.Label()})
		return fmt.Errorf("%w: %s", ErrDeletePending, e.spec.Label())
	case errors.Is(err, ErrNotFound):
		return nil // a turn ending meanwhile deleted it
	}
	return err
}

// deleteDeferred deletes an agent DeleteWhenIdle marked, once its turn has
// ended. An agent already gone, or back in a turn (whose end retries), is
// left as it is.
func (r *Registry[T]) deleteDeferred(id string) {
	err := r.deleteEntry(id, "deleted after its turn")
	if err != nil && !errors.Is(err, ErrBusy) && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrClosed) {
		logger.WarnCF("agent", "Temporary agent could not be deleted after its turn",
			map[string]any{"agent_id": id, "error": err.Error()})
	}
}

func (r *Registry[T]) deleteEntry(id, reason string) error {
	r.mu.Lock()
	e, ok := r.entries[id]
	switch {
	case r.closed:
		r.mu.Unlock()
		return ErrClosed
	case !ok:
		r.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	case e.spec.Origin != OriginTemp:
		r.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrNotTemp, id)
	case e.meta.busy.Load() > 0:
		r.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrBusy, e.spec.Label())
	}
	delete(r.entries, id)
	r.mu.Unlock()

	if r.retire != nil {
		if err := r.retire(e.spec, e.inst); err != nil {
			r.putBack(e)
			return fmt.Errorf("agentreg: delete %s: %w", e.spec.Label(), err)
		}
	}
	r.closeAndRemove(e, reason)
	if persisted(e.spec) {
		r.persist()
	}
	return nil
}

// Sweep deletes every temporary agent that is not in a turn and has been idle
// longer than its TTL, or that the current configuration can no longer build,
// and retries releasing the replaced instances the host could not release
// before. It returns how many agents it deleted.
func (r *Registry[T]) Sweep(now time.Time) int {
	type victim struct{ id, reason string }
	var victims []victim
	r.mu.RLock()
	for _, id := range r.tempIDsLocked() {
		e := r.entries[id]
		if e.meta.busy.Load() > 0 {
			continue
		}
		if idle := now.Sub(e.meta.last()); idle > e.meta.ttl {
			victims = append(victims, victim{id, "idle " + idle.Round(time.Second).String()})
			continue
		}
		// Only a configuration that can no longer build it deletes it; a
		// failure to derive its spec says nothing about that.
		if _, gone, err := r.respec(r.cfg, e.spec, r.entries); err == nil && gone != "" {
			victims = append(victims, victim{id, gone})
		}
	}
	r.mu.RUnlock()
	r.retryOrphans()

	deleted := 0
	for _, v := range victims {
		if err := r.deleteEntry(v.id, v.reason); err != nil {
			logger.WarnCF("agent", "Temporary agent sweep skipped an agent",
				map[string]any{"agent_id": v.id, "error": err.Error()})
			continue
		}
		deleted++
	}
	return deleted
}

// RunSweeper sweeps every interval until stop is closed.
func (r *Registry[T]) RunSweeper(stop <-chan struct{}, interval time.Duration) {
	ticker := r.clock.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C():
			r.Sweep(r.clock.Now())
		}
	}
}

// tempPaths returns where temporary agents live and the file that lists them.
// Without a data directory (a bare test configuration) they live under the
// agents base directory when that is absolute, otherwise the system temp
// directory, and are not persisted.
func tempPaths(cfg *config.Config) (root, statePath string) {
	if dataDir := cfg.DataDir(); dataDir != "" {
		internal := filepath.Join(dataDir, global.InternalDir)
		return filepath.Join(internal, TempDirName), filepath.Join(internal, StateFileName)
	}
	if base := cfg.BaseDir(); filepath.IsAbs(base) {
		return filepath.Join(base, ".temp-agents"), ""
	}
	return filepath.Join(os.TempDir(), "agency-temp-agents"), ""
}

// ConfigWorkspace is a config agent's workspace: its configured workspace
// (relative to the data directory when not absolute), or <base_dir>/<id>,
// with the routing-default agent (empty or "main" id) at <base_dir>/default.
func ConfigWorkspace(cfg *config.Config, ac *config.AgentConfig) string {
	if ac != nil && strings.TrimSpace(ac.Workspace) != "" {
		return config.ResolvePath(cfg.DataDir(), strings.TrimSpace(ac.Workspace))
	}
	id := "default"
	if ac != nil {
		if nid := routing.NormalizeAgentID(ac.ID); nid != routing.DefaultAgentID {
			id = nid
		}
	}
	return filepath.Join(cfg.BaseDir(), id)
}
