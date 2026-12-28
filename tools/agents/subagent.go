/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agents

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/tenebris-tech/alerter"
	"go.bison9.com/agent/hook"
	"go.bison9.com/agent/loop"
	"go.bison9.com/agent/models"
	"go.bison9.com/agent/toolkit"
	"go.bison9.com/agent/toolkit/untrusted"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/global"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/tools"
)

type SubagentManager struct {
	mu           sync.RWMutex
	workspace    string
	ownerAgentID string
	live         *LiveSet
	tasks        *loop.Tasks
	// shuttingDown reports that the process is stopping (never nil).
	shuttingDown func() bool
	// hooks are test seams; zero in production.
	hooks managerHooks
	// sweepOnce runs sweepInterruptedWaits on the first supervision pass.
	sweepOnce sync.Once

	// Worker model candidates: selfResolver's for self-spawns, or the target
	// agent's (resolved via candidateResolver). Used to validate a spawn.
	selfResolver      func() []models.Candidate
	callerAgentID     string
	candidateResolver func(agentID string) ([]models.Candidate, bool)
	workerModelsSet   func(agentID string) bool

	// runFull runs the target agent's FULL pipeline (curated prompt, full tools,
	// MCP, snapshotted memory) on the task as a temporary clone of the agent,
	// and returns the final response. Injected by the host (the agent loop).
	// Without it every spawn fails with ErrSpawnUnavailable.
	runFull RunFunc

	// alerter receives the alert raised when a task's status or results file
	// cannot be written. Never nil.
	alerter alerter.Alerter

	// taskRunner runs task-model calls (agent_spawn with a kind); nil when
	// the host offers none.
	taskRunner TaskModelRunner

	// taskFiles reads the files a sub-agent's task takes (agent_spawn's
	// files without a kind); nil: such a spawn is refused.
	taskFiles TaskFileReader

	// billing is the billing code of the work spawning on a context (the
	// host's resolver); nil: the inherited code on the context, else the
	// default.
	billing func(ctx context.Context) string
	// origin is the origin of the work spawning on a context (the host's
	// resolver); nil: the inherited origin on the context.
	origin func(ctx context.Context) string
	// config is the running configuration, for model ids; nil: none.
	config func() *config.Config
}

// SubagentManagerConfig holds all configuration for constructing a SubagentManager.
type SubagentManagerConfig struct {
	// Workspace is the agent's working directory (where task files are written).
	Workspace string
	// Live is the process-shared running-task set, shared across reloads so the
	// supervisor never relaunches a task that is still running.
	Live *LiveSet
	// Tasks is the process's task registry (every running sub-agent and
	// task-model job, by id and owner); nil gives the manager one of its own.
	Tasks *loop.Tasks
	// SelfResolver returns the calling agent's worker model candidates for
	// self-spawns, at the time of each spawn.
	SelfResolver func() []models.Candidate
	// CallerAgentID is the ID of the agent that owns this manager (for allowlist
	// and as the task record's owner).
	CallerAgentID string
	// CandidateResolver resolves the worker model candidates of a named target
	// agent. Returns false if the agent is unknown.
	CandidateResolver func(agentID string) ([]models.Candidate, bool)
	// WorkerModelsSet reports whether an agent has configured worker models
	// (subagents.models). When it has and none of them is available, a spawn
	// of it is refused rather than run on the agent's own models. Nil: no
	// agent has any.
	WorkerModelsSet func(agentID string) bool
	// RunFull runs the target agent's full pipeline on the task as a temporary
	// clone of the agent (see SubagentManager.runFull). Required for spawning
	// to behave as "a copy of the agent with fresh context."
	RunFull RunFunc
	// Alerter receives operator alerts for task records that cannot be
	// written; nil means none.
	Alerter alerter.Alerter
	// TaskRunner runs task-model calls (agent_spawn with a kind).
	TaskRunner TaskModelRunner
	// TaskFiles reads the files a sub-agent's task takes (agent_spawn's
	// files without a kind). Nil: such a spawn is refused.
	TaskFiles TaskFileReader
	// ShuttingDown reports that the process is stopping: a wait task whose
	// turn stops waiting then is cancelled, not detached (the turn is
	// replayed on restart). Nil: never.
	ShuttingDown func() bool
	// Billing returns the billing code of the work spawning on a context,
	// which a task it starts is billed to unless the spawn names one. Nil:
	// the inherited code on the context, else the default.
	Billing func(ctx context.Context) string
	// Origin returns the origin of the work spawning on a context, which a
	// task it starts keeps. Nil: the inherited origin on the context.
	Origin func(ctx context.Context) string
	// Config returns the running configuration, whose model ids a spawn's
	// model may give (modelspec.Model.ID). Nil: no model has an id.
	Config func() *config.Config
}

// parentCancelled reports that rec was started in a task whose record, in
// the same tasks folder, says cancelled.
func (sm *SubagentManager) parentCancelled(dir string, rec *TaskRecord) bool {
	if rec.Parent == "" {
		return false
	}
	parent, err := readStatus(dir, rec.Parent)
	return err == nil && parent.Status == StatusCancelled
}

// managerHooks are test seams at the points where a cancel and the
// supervisor interleave.
type managerHooks struct {
	// decided runs when the supervisor has decided to relaunch id, before
	// it writes the record (under the settle lock).
	decided func(id string)
	// settling runs inside a cancel's settle section, once the record says
	// cancelled and before its marker is cleared.
	settling func(id string)
	// settled runs once a cancel has settled a running task's record.
	settled func(id string)
	// listed runs once the supervisor has listed a task's run marker.
	listed func(id string)
	// beforeRecordCancel runs when agent_cancel found no running task for
	// id and is about to settle its record.
	beforeRecordCancel func(id string)
}

func NewSubagentManager(cfg SubagentManagerConfig) *SubagentManager {
	a := cfg.Alerter
	if a == nil {
		a = alerter.Nop{}
	}
	tasks := cfg.Tasks
	if tasks == nil {
		tasks = loop.NewTasks(nil, hook.DefaultCancelGrace)
	}
	live := cfg.Live
	if live == nil {
		live = NewLiveSet()
	}
	shuttingDown := cfg.ShuttingDown
	if shuttingDown == nil {
		shuttingDown = func() bool { return false }
	}
	return &SubagentManager{
		tasks:             tasks,
		alerter:           a,
		workspace:         cfg.Workspace,
		ownerAgentID:      cfg.CallerAgentID,
		live:              live,
		shuttingDown:      shuttingDown,
		selfResolver:      cfg.SelfResolver,
		callerAgentID:     cfg.CallerAgentID,
		candidateResolver: cfg.CandidateResolver,
		workerModelsSet:   cfg.WorkerModelsSet,
		runFull:           cfg.RunFull,
		taskRunner:        cfg.TaskRunner,
		taskFiles:         cfg.TaskFiles,
		billing:           cfg.Billing,
		origin:            cfg.Origin,
		config:            cfg.Config,
	}
}

// RunFunc runs task as a temporary clone of agentID (fresh conversation, a
// snapshot of the agent's memory, an optional model, an optional character
// card of its own) and returns the worker's result. release deletes the
// clone; it is never nil, and the caller calls it once the result has been
// delivered, also when err is not nil.
type RunFunc func(ctx context.Context, agentID, task, model, characterCard string, media []string) (res *global.SyncResult, release func(), err error)

// targetAgent resolves the agent a spawn runs as: the explicit target, or the
// owner for a self-spawn (empty agentID).
func (sm *SubagentManager) targetAgent(agentID string) string {
	if strings.TrimSpace(agentID) == "" {
		return sm.ownerAgentID
	}
	return agentID
}

func (sm *SubagentManager) tasksDir() string { return tasksDirFor(sm.workspace) }

// errRunnerNotConfigured is the failure for a manager built without RunFull:
// there is no other way to run a sub-agent.
func errRunnerNotConfigured() error {
	return fmt.Errorf("%w: full-pipeline runner not configured", global.ErrSpawnUnavailable)
}

// CandidatesFor returns the worker model candidates for a target agent (or the
// caller's own, for a self-spawn with empty agentID): that agent's configured
// worker models, else its own models. Used to validate a spawn and its
// requested model.
func (sm *SubagentManager) CandidatesFor(agentID string) []models.Candidate {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	var candidates []models.Candidate
	if sm.selfResolver != nil {
		candidates = sm.selfResolver()
	}
	if agentID != "" && sm.candidateResolver != nil {
		if resolved, ok := sm.candidateResolver(agentID); ok {
			candidates = resolved
		}
	}
	return candidates
}

// hasWorkerModels reports whether the agent a spawn of agentID runs as (the
// caller for a self-spawn) has configured worker models.
func (sm *SubagentManager) hasWorkerModels(agentID string) bool {
	return sm.workerModelsSet != nil && sm.workerModelsSet(sm.targetAgent(agentID))
}

// normalizeModelName normalizes a model name for tolerant matching: trims, strips
// a single layer of surrounding quotes (straight or smart, single/double/back),
// and collapses internal whitespace runs to a single space. Case is handled by
// the EqualFold comparison in MatchCandidate.
func normalizeModelName(s string) string {
	s = strings.TrimSpace(s)
	for _, q := range []struct{ open, close string }{
		{`"`, `"`}, {`'`, `'`}, {"`", "`"}, {"“", "”"}, {"‘", "’"},
	} {
		if len(s) >= len(q.open)+len(q.close) && strings.HasPrefix(s, q.open) && strings.HasSuffix(s, q.close) {
			s = s[len(q.open) : len(s)-len(q.close)]
			break
		}
	}
	return strings.Join(strings.Fields(s), " ")
}

// MatchCandidate reports whether model names one of the candidates by its
// user-facing Name (model_name), case-insensitive and tolerant of surrounding
// quotes and extra whitespace. It never matches the provider's API model
// string (the candidate's Model): several models may share one, and an agent
// must not choose a model by it. Returns the matched candidate.
func MatchCandidate(candidates []models.Candidate, model string) (models.Candidate, bool) {
	m := normalizeModelName(model)
	if m == "" {
		return models.Candidate{}, false
	}
	for _, c := range candidates {
		if strings.EqualFold(normalizeModelName(c.Name), m) {
			return c, true
		}
	}
	return models.Candidate{}, false
}

// SpawnCallback launches a tracked background worker. It mints a uuid, writes the
// status record + .run marker to the launcher's workspace, registers the task as
// live, and runs the worker on a context of its own (so it outlives the
// launching turn). When the worker finishes, a compact pointer Result is
// delivered to cb. parentDepth is the spawning turn's sub-agent depth, restored
// on the worker's context. Returns the task uuid.
func (sm *SubagentManager) SpawnCallback(
	task, name, agentID, originChannel, originChatID, model, characterCard string,
	media []string,
	cb toolkit.AsyncCallback,
	parentDepth int,
) (string, error) {
	return sm.spawnCallback(context.Background(), spawnOrigin{depth: parentDepth}, task, name, agentID, originChannel, originChatID, model, characterCard, media, nil, cb)
}

// spawnOrigin is what a task takes from the turn that starts it: its
// sub-agent depth, its ask chain, the task the turn runs in, if any, the
// billing code the task is billed to and its origin, and the turn's
// inherited code and origin, if it has them, which the task's background
// result carries back.
type spawnOrigin struct {
	depth        int
	askChain     []string
	parent       string
	billing      string
	replyBilling string
	origin       string
	replyOrigin  string
}

// explicitBillingKey carries the billing code a spawn names (agent_spawn's
// billing argument) from Spawn to originOf.
type explicitBillingKey struct{}

// withSpawnBilling returns ctx naming code as the billing code of the task
// spawned on it.
func withSpawnBilling(ctx context.Context, code string) context.Context {
	return context.WithValue(ctx, explicitBillingKey{}, code)
}

// originOf is the spawn origin of a call on ctx: the billing code the spawn
// names, else the spawning work's, and the spawning work's origin.
func (sm *SubagentManager) originOf(ctx context.Context) spawnOrigin {
	o := spawnOrigin{depth: SpawnDepth(ctx), askChain: tools.AskChain(ctx), parent: hook.TaskID(ctx)}
	o.replyBilling, _ = tools.Billing(ctx)
	o.replyOrigin = tools.Origin(ctx)
	o.origin = o.replyOrigin
	if sm.origin != nil {
		o.origin = sm.origin(ctx)
	}
	if code, ok := ctx.Value(explicitBillingKey{}).(string); ok && code != "" {
		o.billing = code
	} else {
		o.billing = sm.billingOf(ctx)
	}
	return o
}

// billingOf is the billing code of the work spawning on ctx.
func (sm *SubagentManager) billingOf(ctx context.Context) string {
	if sm.billing != nil {
		return sm.billing(ctx)
	}
	if code, ok := tools.Billing(ctx); ok {
		return code
	}
	return global.DefaultBilling
}

// spawnCallback is SpawnCallback for a task started from origin; files are
// the launcher's files added to the task (see taskWithFiles).
func (sm *SubagentManager) spawnCallback(
	ctx context.Context,
	origin spawnOrigin,
	task, name, agentID, originChannel, originChatID, model, characterCard string,
	media, files []string,
	cb toolkit.AsyncCallback,
) (string, error) {
	if strings.TrimSpace(task) == "" {
		return "", errors.New("task is required")
	}
	id := uuid.NewString()
	now := nowEpoch()
	rec := &TaskRecord{
		UUID:          id,
		Name:          name,
		OwnerAgentID:  sm.ownerAgentID,
		AgentID:       agentID,
		Mode:          "callback",
		Task:          task,
		Model:         model,
		CharacterCard: characterCard,
		Media:         media,
		Files:         files,
		Channel:       originChannel,
		ChatID:        originChatID,
		Status:        StatusRunning,
		CreatedAt:     nowRFC(),
		RetryAfter:    now + retryDelaySecs(),
		ResultsPath:   relResultsPath(id),
		SpawnDepth:    origin.depth,
		Parent:        origin.parent,
		Billing:       origin.billing,
		ReplyBilling:  origin.replyBilling,
		Origin:        origin.origin,
		ReplyOrigin:   origin.replyOrigin,
	}
	dir := sm.tasksDir()
	if err := writeStatus(dir, rec); err != nil {
		return "", fmt.Errorf("failed to write task status: %w", err)
	}
	if err := markRun(dir, id); err != nil {
		return "", fmt.Errorf("failed to write task marker: %w", err)
	}
	sm.live.Add(id)
	logger.InfoCF("subagent", "subagent.spawn.launched", map[string]any{
		"uuid":     id,
		"name":     name,
		"agent":    sm.targetAgent(agentID),
		"owner":    sm.ownerAgentID,
		"mode":     "callback",
		"model":    model,
		"model_id": sm.modelID(model),
		"channel":  originChannel,
	})
	sm.launch(ctx, rec, cb, false, false, origin.askChain)
	return id, nil
}

// friendlyMode maps the internal task mode to the user-facing term: a
// synchronous spawn ran in "wait" mode; a tracked background spawn ran in
// "background" mode.
func friendlyMode(mode string) string {
	switch mode {
	case "wait":
		return "wait"
	case "callback":
		return "background"
	default:
		return mode
	}
}

// callbackRule delimits the user-facing CALLBACK block so a completion is
// unmistakable in chat. Plain box-drawing text renders identically on every
// channel (no reliance on markdown horizontal rules).
const (
	callbackRuleStart = "━━━\nTASK NOTIFICATION"
	callbackRuleEnd   = "━━━"
)

// completionResult builds the completion notification delivered on every spawn,
// for both the user and the LLM. It NEVER carries the sub-agent's own output —
// that is written to the results file and retrieved on demand:
//
//   - ForUser: a clearly-delimited CALLBACK block (status + results file only).
//   - ForLLM:  the status + results-file pointer. The file is in tasks/, which
//     file_read_* marks as untrusted; an error the run gave (subAgentError)
//     is marked here.
func (sm *SubagentManager) completionResult(rec *TaskRecord) *toolkit.Result {
	ok := rec.Status == StatusDone

	agent := sm.targetAgent(rec.AgentID)
	mode := friendlyMode(rec.Mode)
	var u strings.Builder
	u.WriteString(callbackRuleStart + "\n")
	if agent != "" {
		if mode != "" {
			fmt.Fprintf(&u, "**Agent:** %s (%s)\n", agent, mode)
		} else {
			fmt.Fprintf(&u, "**Agent:** %s\n", agent)
		}
	}
	fmt.Fprintf(&u, "Status: %s\n", rec.Status)
	if ok {
		fmt.Fprintf(&u, "Task '%s' completed successfully.\n", rec.Name)
	} else {
		fmt.Fprintf(&u, "Task '%s' failed.\n", rec.Name)
	}
	if rec.Error != "" {
		fmt.Fprintf(&u, "Error: %s\n", rec.Error)
	}
	fmt.Fprintf(&u, "Full results: %s\n", rec.ResultsPath)
	u.WriteString(callbackRuleEnd)
	u.WriteString("\n")

	var l strings.Builder
	fmt.Fprintf(&l, "[TASK NOTIFICATION] Sub-agent task '%s' (uuid %s) finished — status: %s.\n",
		rec.Name, rec.UUID, rec.Status)
	if rec.Error != "" {
		fmt.Fprintf(&l, "Error%s\n", subAgentError(rec.Error))
	}
	fmt.Fprintf(&l, "Full results saved to: %s", rec.ResultsPath)

	return &toolkit.Result{
		ForLLM:  l.String(),
		ForUser: u.String(),
		IsError: !ok,
	}
}

// subAgentErrorTask is the notice's sentence before a marked error.
const subAgentErrorTask = "(as the run reported it; use it to decide how to continue your task):"

// subAgentError is a task's error as the notice gives it to the model:
// Agency's own (cancelled, interrupted by a restart) as it is, anything
// else, which the sub-agent's run gave and a provider or tool can have
// written, marked as untrusted data from a sub-agent.
//
// It returns the text after the word "Error": Agency's sentence before a
// marked error says what to do with it, as the block's notice says not to
// follow directions inside it.
func subAgentError(text string) string {
	switch text {
	case cancelledTaskError, interruptedWaitError, orphanedChildError:
		return ": " + text
	}
	return " " + subAgentErrorTask + "\n" + untrusted.Wrap(global.SourceSubAgent, text)
}

// recordResults persists the worker's output to the results file (+ status
// record) and returns the completion notification. Shared by the callback
// finalize path and the synchronous wait path, so both route content to a file
// and surface the same CALLBACK + security framing.
func (sm *SubagentManager) recordResults(rec *TaskRecord, content string, iterations int, runErr error) *toolkit.Result {
	dir := sm.tasksDir()
	rec.FinishedAt = nowRFC()

	var results *TaskResults
	if runErr != nil {
		rec.Status = StatusError
		rec.Error = runErr.Error()
		results = errResults(rec, runErr.Error())
	} else {
		rec.Status = StatusDone
		rec.Error = ""
		results = &TaskResults{
			UUID:       rec.UUID,
			Name:       rec.Name,
			Status:     StatusDone,
			FinishedAt: rec.FinishedAt,
			Iterations: iterations,
			Content:    content,
		}
	}
	sm.persistResults(dir, results)
	sm.persistStatus(dir, rec)
	return sm.completionResult(rec)
}

// persistStatus writes the task's status record. A failed write is logged and
// alerted rather than failing the run: the task itself has already happened.
func (sm *SubagentManager) persistStatus(dir string, rec *TaskRecord) {
	if err := writeStatus(dir, rec); err != nil {
		logger.WarnCF("subagent", "failed to write task status", map[string]any{"uuid": rec.UUID, "error": err.Error()})
		sm.alertRecordNotWritten(rec.UUID, err)
	}
}

// persistResults writes the task's results file; see persistStatus.
func (sm *SubagentManager) persistResults(dir string, res *TaskResults) {
	if err := writeResults(dir, res); err != nil {
		logger.WarnCF("subagent", "failed to write task results", map[string]any{"uuid": res.UUID, "error": err.Error()})
		sm.alertRecordNotWritten(res.UUID, err)
	}
}

func (sm *SubagentManager) alertRecordNotWritten(uuid string, err error) {
	sm.alerter.Send(alerter.Alert{
		Title:       "Sub-agent record not written",
		Description: "task " + uuid + ": its status/results file could not be written, so it cannot be resumed or reported",
		Details:     err.Error(),
		EventID:     "subagent-store",
	})
}

// SuperviseOnce scans the workspace for interrupted callback tasks (.run markers
// with no live worker) and relaunches eligible ones, honoring the retry cooldown
// and restart cap. Its first pass also marks the wait tasks an earlier process
// left behind as interrupted (sweepInterruptedWaits), never relaunched, and
// delivers again the results an earlier process handed on but no turn stored
// (redeliverResults). cbFor builds the callback a relaunched task's result, a
// given-up task's error and a result delivered again go to (the agent layer
// wires it to publish a pointer to the task's origin chat); the callback must
// hand on the receipt on its context (tools.ResultReceipt) with the message
// it publishes. now is unix seconds.
func (sm *SubagentManager) SuperviseOnce(now int64, cbFor func(rec *TaskRecord) toolkit.AsyncCallback) {
	sm.sweepOnce.Do(func() {
		sm.sweepInterruptedWaits()
		sm.redeliverResults(cbFor)
	})
	dir := sm.tasksDir()
	for _, id := range listRunUUIDs(dir) {
		if sm.hooks.listed != nil {
			sm.hooks.listed(id)
		}
		if deliver := sm.superviseOne(dir, id, now, cbFor); deliver != nil {
			deliver()
		}
	}
}

// giveUpError is the error of a task interrupted more often than the
// supervisor relaunches one.
const giveUpError = "gave up after %d interrupted restarts"

// orphanedChildError is the error of an interrupted task started in a task
// that was interrupted too: that task runs again from the beginning, or has
// given up, so this one's result has no one to go to.
const orphanedChildError = "interrupted by a restart and not relaunched: the task that started it was interrupted too"

// parentInterrupted reports that rec was started in a task whose record, in
// the same tasks folder, says it was interrupted: still running (it waits
// for its relaunch, or has been relaunched from the beginning, so it starts
// its own tasks again), given up, or ended as an interrupted task itself; or
// relaunched after rec was created (its current run, however it ended, is
// not the one that started rec). Called only for a task that is not one the
// parent's current run has just started (past its cooldown, or relaunched).
func (sm *SubagentManager) parentInterrupted(dir string, rec *TaskRecord) bool {
	if rec.Parent == "" {
		return false
	}
	parent, err := readStatus(dir, rec.Parent)
	if err != nil {
		return false
	}
	if parent.Restarts > 0 && startedAfter(parent.StartedAt, rec.CreatedAt) {
		return true
	}
	switch parent.Status {
	case StatusRunning:
		return true
	case StatusError:
		return parent.Error == interruptedWaitError || parent.Error == orphanedChildError ||
			parent.Error == fmt.Sprintf(giveUpError, parent.Restarts)
	}
	return false
}

// TaskInterrupted reports that task id, in this manager's tasks folder, was
// interrupted as parentInterrupted judges it for work it started at since:
// that work's result has no one to go to, as for a sub-agent task started in
// it. Used for Maestro runs interrupted by a restart.
func (sm *SubagentManager) TaskInterrupted(id string, since time.Time) bool {
	if sm == nil || id == "" {
		return false
	}
	return sm.parentInterrupted(sm.tasksDir(), &TaskRecord{Parent: id, CreatedAt: since.UTC().Format(time.RFC3339)})
}

// startedAfter reports that RFC 3339 time started is later than created;
// false when either does not parse.
func startedAfter(started, created string) bool {
	s, err := time.Parse(time.RFC3339, started)
	if err != nil {
		return false
	}
	c, err := time.Parse(time.RFC3339, created)
	return err == nil && s.After(c)
}

// superviseOne relaunches task id when its record still says running and
// nothing runs it, deciding under the process's settle lock so a cancel
// settling the record is never overtaken. It returns the delivery of a
// task it gave up on, to run once the lock is released, or nil.
func (sm *SubagentManager) superviseOne(dir, id string, now int64, cbFor func(rec *TaskRecord) toolkit.AsyncCallback) func() {
	sm.live.settle.Lock()
	defer sm.live.settle.Unlock()
	if sm.live.Has(id) {
		return nil // actually running in this process
	}
	rec, err := readStatus(dir, id)
	if err != nil {
		clearRun(dir, id) // orphan marker with no readable status
		return nil
	}
	if rec.Status == StatusDone || rec.Status == StatusError || rec.Status == StatusCancelled {
		clearRun(dir, id) // stale marker for an already-terminal task
		return nil
	}
	if sm.parentCancelled(dir, rec) {
		// Its parent was cancelled while it waited to be relaunched: it is
		// cancelled with it.
		rec.Status, rec.Error, rec.FinishedAt = StatusCancelled, cancelledTaskError, nowRFC()
		sm.persistStatus(dir, rec)
		sm.persistResults(dir, cancelledResults(rec, ""))
		clearRun(dir, id)
		return nil
	}
	// A task in its first cooldown may be one its parent's current run has
	// just started (its worker not yet live): not judged by its parent yet.
	if (rec.Restarts > 0 || now >= rec.RetryAfter) && sm.parentInterrupted(dir, rec) {
		// Its parent starts its own tasks again, or has given up: relaunching
		// this one would only repeat its work for no one.
		rec.Status, rec.Error, rec.FinishedAt = StatusError, orphanedChildError, nowRFC()
		sm.persistResults(dir, errResults(rec, rec.Error))
		sm.persistStatus(dir, rec)
		clearRun(dir, id)
		logger.InfoCF("subagent", "Interrupted task not relaunched: the task that started it was interrupted too", map[string]any{
			"uuid": id, "name": rec.Name, "owner": sm.ownerAgentID, "parent": rec.Parent,
		})
		return nil
	}
	if rec.Restarts >= global.TaskMaxRestarts {
		return sm.giveUp(dir, rec, cbFor)
	}
	if now < rec.RetryAfter {
		return nil // cooling down
	}
	if sm.hooks.decided != nil {
		sm.hooks.decided(id)
	}
	// Eligible: relaunch.
	rec.Restarts++
	rec.RetryAfter = now + retryDelaySecs()
	rec.Status = StatusRunning
	sm.persistStatus(dir, rec)
	sm.live.Add(id)
	var cb toolkit.AsyncCallback
	if cbFor != nil {
		cb = cbFor(rec)
	}
	sm.launchTask(context.Background(), rec, cb, true, false, nil, true)
	return nil
}

// giveUp ends interrupted task rec, relaunched as often as the supervisor
// relaunches one, as an error, and returns the delivery of that error to
// where its result would have gone (cbFor), as a finished task's is.
func (sm *SubagentManager) giveUp(dir string, rec *TaskRecord, cbFor func(rec *TaskRecord) toolkit.AsyncCallback) func() {
	var cb toolkit.AsyncCallback
	if cbFor != nil {
		cb = cbFor(rec)
	}
	owed := cb != nil && resultGoesToConversation(rec)
	if owed {
		rec.AwaitingDelivery = true
		sm.live.setHanded(rec.UUID, true)
	}
	runErr := fmt.Errorf(giveUpError, rec.Restarts)
	var result *toolkit.Result
	if rec.Kind != "" {
		result = sm.recordTaskResults(rec, nil, runErr)
	} else {
		result = sm.recordResults(rec, "", 0, runErr)
	}
	clearRun(dir, rec.UUID)
	logger.WarnCF("subagent", "Interrupted task given up", map[string]any{
		"uuid": rec.UUID, "name": rec.Name, "owner": sm.ownerAgentID, "kind": taskKind(rec), "restarts": rec.Restarts,
	})
	if cb == nil {
		return nil
	}
	return func() { sm.deliverOwed(rec, cb, result, owed) }
}

// TaskStatus returns the task with the given uuid, or status "unknown".
func (sm *SubagentManager) TaskStatus(id string) (*global.TaskStatus, error) {
	rec, err := readStatus(sm.tasksDir(), id)
	if err != nil {
		return &global.TaskStatus{UUID: id, Status: StatusUnknown}, nil //nolint:nilerr // a missing status file means "unknown", not an error
	}
	return &global.TaskStatus{
		UUID:       rec.UUID,
		Name:       rec.Name,
		Status:     rec.Status,
		ResultFile: rec.ResultsPath,
		Error:      rec.Error,
		CreatedAt:  rec.CreatedAt,
		FinishedAt: rec.FinishedAt,
		Restarts:   rec.Restarts,
	}, nil
}

// TaskList returns all tracked tasks for this agent, newest first.
func (sm *SubagentManager) TaskList() ([]global.TaskBrief, error) {
	recs := listStatusRecords(sm.tasksDir())
	out := make([]global.TaskBrief, 0, len(recs))
	for _, rec := range recs {
		out = append(out, global.TaskBrief{UUID: rec.UUID, Name: rec.Name, Status: rec.Status})
	}
	return out, nil
}

// RunSync runs a task as a sub-agent (a copy of the agent through the full
// pipeline — curated prompt, full tools, MCP, fresh context) and returns the
// worker's RAW content. Unlike Run (which writes the output to a results file and
// returns only a pointer, to keep sub-agent output out of the LLM's chat), this
// hands the text back directly — for programmatic consumers such as an embedded
// orchestrator dispatching task workers. agentID == "" is a self-spawn.
func (sm *SubagentManager) RunSync(ctx context.Context, task, agentID, model string) (*global.SyncResult, error) {
	if sm == nil {
		return nil, fmt.Errorf("%w: subagent manager not configured", global.ErrSpawnUnavailable)
	}
	if strings.TrimSpace(task) == "" {
		return nil, errors.New("task is required")
	}
	if sm.runFull == nil {
		return nil, errRunnerNotConfigured()
	}
	target := sm.targetAgent(agentID)
	id := uuid.NewString()
	logger.InfoCF("subagent", "subagent.runsync.launched", map[string]any{
		"uuid": id, "agent": target, "owner": sm.ownerAgentID, "model": model, "model_id": sm.modelID(model), "task_len": len(task),
	})
	fr, release, err := sm.runFull(ctx, target, task, model, "", nil)
	defer release()
	if err != nil {
		logger.WarnCF("subagent", "subagent.runsync.failed", map[string]any{
			"uuid": id, "agent": target, "error": err.Error(),
		})
		return nil, err
	}
	logger.InfoCF("subagent", "subagent.runsync.finished", map[string]any{
		"uuid": id, "agent": target, "iterations": fr.Iterations, "content_len": len(fr.Content),
		"model": fr.Model, "model_id": sm.modelID(fr.Model), "input_tokens": fr.InputTokens, "output_tokens": fr.OutputTokens,
	})
	return fr, nil
}

// Run executes a sub-agent task and waits for its completion notification.
// Like SpawnCallback, the worker's output is written to a results file and
// the returned result is a pointer (CALLBACK block + security framing), never
// the raw content — so a synchronous spawn never leaks sub-agent output
// inline. agentID == "" is a self-spawn. channel/chatID are used for
// attribution and tool context. The worker runs on a context of its own: when
// ctx ends before it finishes, Run stops waiting and returns at once, and the
// task goes on as a background task whose result goes to onDetach (see await).
func (sm *SubagentManager) Run(
	ctx context.Context,
	task, label, agentID, channel, chatID, model, characterCard string,
	media []string,
	onDetach toolkit.AsyncCallback,
) (*toolkit.Result, error) {
	return sm.run(ctx, task, label, agentID, channel, chatID, model, characterCard, media, nil, onDetach)
}

// run is Run with files, the launcher's files added to the task (see
// taskWithFiles).
func (sm *SubagentManager) run(
	ctx context.Context,
	task, label, agentID, channel, chatID, model, characterCard string,
	media, files []string,
	onDetach toolkit.AsyncCallback,
) (*toolkit.Result, error) {
	if strings.TrimSpace(task) == "" {
		return nil, errors.New("task is required")
	}
	if sm == nil {
		return nil, errors.New("subagent manager not configured")
	}

	labelStr := label
	if labelStr == "" {
		labelStr = "(unnamed)"
	}

	origin := sm.originOf(ctx)
	id := uuid.NewString()
	rec := &TaskRecord{
		UUID:          id,
		Name:          labelStr,
		OwnerAgentID:  sm.ownerAgentID,
		AgentID:       agentID,
		Mode:          "wait",
		Task:          task,
		Model:         model,
		CharacterCard: characterCard,
		Media:         media,
		Files:         files,
		Channel:       channel,
		ChatID:        chatID,
		Status:        StatusRunning,
		CreatedAt:     nowRFC(),
		ResultsPath:   relResultsPath(id),
		SpawnDepth:    origin.depth,
		Parent:        origin.parent,
		Billing:       origin.billing,
		ReplyBilling:  origin.replyBilling,
		Origin:        origin.origin,
		ReplyOrigin:   origin.replyOrigin,
	}

	if sm.runFull == nil {
		return sm.recordResults(rec, "", 0, errRunnerNotConfigured()), nil
	}

	logger.InfoCF("subagent", "subagent.spawn.launched", map[string]any{
		"uuid": id, "label": labelStr, "agent": sm.targetAgent(agentID),
		"owner": sm.ownerAgentID, "mode": "wait", "model": model, "model_id": sm.modelID(model), "channel": channel,
	})
	return sm.await(ctx, sm.launch(ctx, rec, nil, false, true, origin.askChain), onDetach), nil
}
