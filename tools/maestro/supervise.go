/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package maestro

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"go.bison9.com/agent/hook"
	"go.bison9.com/agent/toolkit"
	"go.bison9.com/agent/toolspec"
	mglobal "go.bison9.com/maestro/global"
	mmaestro "go.bison9.com/maestro/pkg/maestro"
	"go.bison9.com/maestro/runner"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/global"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/tools"
	toolsagents "go.bison9.com/agency/tools/agents"
)

// A Maestro run (task_run, task_dispatch) outlives the call that started it,
// and may outlive the process: Maestro keeps a record of it in the agent's
// workspace with a target, which says as whom it runs and where its
// completion notices go, and resumes it after a restart when the host asks
// (Supervise). The target is signed (runstate.go): one Agency did not make for
// that workspace and project is never acted on. Each notice goes to the
// agent's conversation through tools.ToolDeps.ResultCallback, and Maestro is
// told it was delivered (Runner.Delivered) only once the message is stored
// (the receipt), so a restart in between hands it over again: to the agent,
// without the chat summary.

// noticeSender is who a Maestro completion notice comes from in the agent's
// conversation: the tool that started the run, as for any late tool result.
const noticeSender = "async:maestro_task_run"

// Reasons a run interrupted by a restart is not resumed, shown in task_status.
const (
	reasonNotOurs        = "its record was not written by this Agency for this workspace and project (changed, copied, or its project renamed while it was stopped)"
	reasonUnchecked      = "who started it cannot be checked now (Agency's Maestro signing key cannot be read); tried again later"
	reasonAgentGone      = "the agent that started it no longer exists"
	reasonNoMaestro      = "the agent that started it no longer has Maestro"
	reasonOtherWorkspace = "the agent that started it does not work in this workspace"
	reasonParentStopped  = "the task that started it was interrupted too"
)

// target is a run's completion target as Maestro keeps it: as whom the run
// works (agent, depth, billing code, origin), where its notices go (an empty
// channel: nowhere), the task the call that started it ran in (hook.TaskID),
// and Agency's signature over all of it (Nonce, Tag).
type target struct {
	tools.ResultTarget
	Parent string `json:"parent,omitempty"`
	Nonce  string `json:"nonce"`
	Tag    string `json:"tag"`
}

// resultDeliverFunc is tools.ToolDeps.ResultCallback.
type resultDeliverFunc = func(ctx context.Context, sender string, t tools.ResultTarget, r *toolkit.Result) error

// noticeHost is what delivers the notices of the runs of one base directory.
type noticeHost struct {
	dataDir string // Agency's data directory: the signing key and notice markers
	base    string // the runner's base directory
	run     *runner.Runner
	deliver resultDeliverFunc
}

// completionTarget is HostDeps.CompletionTarget for agentID's tools on base:
// the signed target of a run started by call, always set inside the agent
// loop (deliver set), so the run resumes as agentID after a restart. A call
// with no chat to answer (no Notify, or an MCP call with no turn) gets a
// target with no channel: its notices go nowhere, as they did. Outside the
// agent loop it is nil, and the notices go to the call's Notify.
func completionTarget(dataDir, base, agentID string, deliver resultDeliverFunc) func(*toolspec.ToolCall) json.RawMessage {
	return func(call *toolspec.ToolCall) json.RawMessage {
		if deliver == nil || call == nil {
			return nil
		}
		ctx := call.Ctx
		if ctx == nil {
			ctx = context.Background()
		}
		project, ok := call.Args["project"].(string)
		if !ok {
			return nil // task_run and task_dispatch require it
		}
		billing, _ := tools.Billing(ctx)
		t := target{
			Agent: agentID, Depth: toolsagents.SpawnDepth(ctx), Billing: billing, Origin: tools.Origin(ctx),
			Parent: hook.TaskID(ctx),
		}
		if call.Notify != nil && call.Channel != "" && call.ChatID != "" {
			t.Channel, t.ChatID = call.Channel, call.ChatID
		}
		project = canonicalProject(base, project)
		if err := signTarget(dataDir, base, project, &t); err != nil {
			logger.WarnCF("maestro", "Maestro run target not signed; the run will not resume after a restart",
				map[string]any{"agent": agentID, "project": project, "error": err.Error()})
			return nil
		}
		b, err := json.Marshal(t)
		if err != nil {
			return nil
		}
		return b
	}
}

// canonicalProject is the name of project's directory under base as it is
// listed, which is what Maestro names it when it recovers the run (it lists
// only directories): on a case-insensitive file system "AUDIT" names the
// directory "audit". A project that does not exist keeps its name.
func canonicalProject(base, project string) string {
	dir := filepath.Join(base, mglobal.DefaultProjectsDir)
	want, err := os.Stat(filepath.Join(dir, project))
	if err != nil || project == "" {
		return project
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return project
	}
	for _, e := range entries {
		if e.IsDir() && e.Name() == project {
			return project
		}
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.EqualFold(e.Name(), project) {
			continue
		}
		if fi, err := os.Stat(filepath.Join(dir, e.Name())); err == nil && os.SameFile(fi, want) {
			return e.Name()
		}
	}
	return project
}

// openTarget reads a run's target and checks Agency signed it for a run of
// project on base. The error is errTargetForged, or a *keyError when the key
// cannot be read and nothing can be told.
func openTarget(dataDir, base, project string, raw json.RawMessage) (target, error) {
	var t target
	if err := keyHealthy(dataDir); err != nil {
		return t, err
	}
	if len(raw) == 0 {
		return t, errTargetForged
	}
	if err := json.Unmarshal(raw, &t); err != nil {
		return t, errTargetForged
	}
	if err := verifyTarget(dataDir, base, project, t); err != nil {
		return t, err
	}
	if t.Agent == "" {
		return t, errTargetForged
	}
	return t, nil
}

// loggedOnce holds the keys of the lines logged once per process.
var loggedOnce sync.Map

// logOnce runs log the first time this process sees key.
func logOnce(key string, log func()) {
	if _, seen := loggedOnce.LoadOrStore(key, true); !seen {
		log()
	}
}

// handedNotices are the completion notices this process has handed on and
// not yet seen stored, by base directory, project, run id and task set:
// Maestro may hand one over again (at least once), and this process does not
// deliver it twice.
var handedNotices = struct {
	mu sync.Mutex
	m  map[string]bool
}{m: map[string]bool{}}

// noticeKey names a notice: base directory, project (as on disk), run id and
// task set.
func noticeKey(base string, d mmaestro.Delivery) string {
	return base + "\x00" + canonicalProject(base, d.Project) + "\x00" + d.RunID + "\x00" + d.Path
}

// deliverNotice is HostDeps.Deliver: the notices of runs of this process,
// made by Maestro in memory, so their project, run id and task set are the
// run's own. It delivers d to its target's conversation and confirms it to
// Maestro once it is stored. A notice this process is still handing on is
// not delivered again. After a restart, one recorded as stored is only
// confirmed, and one handed on but not known to be stored goes to the agent
// again, without its chat summary. A notice whose target does not verify, or
// that goes nowhere, is confirmed without being sent; one that cannot be
// checked (the key) stays owed.
func (h noticeHost) deliverNotice(d mmaestro.Delivery) {
	fields := map[string]any{"project": d.Project, "run": d.RunID, "path": d.Path}
	if d.RunID == "" {
		// Maestro could not read its own payload: nothing identifies it, so
		// nothing de-duplicates or confirms it.
		h.send(d, fields, nil, false)
		return
	}
	key := noticeKey(h.base, d)
	handedNotices.mu.Lock()
	if handedNotices.m[key] {
		handedNotices.mu.Unlock()
		logger.InfoCF("maestro", "Maestro completion notice handed over again; not delivered twice", fields)
		return
	}
	handedNotices.m[key] = true
	handedNotices.mu.Unlock()

	marker := noticeMarker(h.dataDir, key)
	var (
		markMu    sync.Mutex
		confirmed bool
	)
	confirm := sync.OnceFunc(func() {
		markMu.Lock()
		confirmed = true
		markMu.Unlock()
		writeMark(marker, markStored)
		h.run.Delivered(d.Project, d.RunID, d.Path)
		clearMark(marker)
		handedNotices.mu.Lock()
		delete(handedNotices.m, key)
		handedNotices.mu.Unlock()
	})
	mark := readMark(marker)
	if mark == markStored {
		logger.InfoCF("maestro", "Maestro completion notice already stored before a restart; confirmed", fields)
		confirm()
		return
	}
	handedOn := h.send(d, fields, confirm, mark == markHanded)
	if !handedOn {
		// Not handed on: it is owed, and this process may try it again.
		handedNotices.mu.Lock()
		delete(handedNotices.m, key)
		handedNotices.mu.Unlock()
		return
	}
	// Noted only once the agent has it, so a notice that never reached the
	// agent is not taken for a repeat after a restart.
	markMu.Lock()
	if !confirmed && mark == "" {
		writeMark(marker, markHanded)
	}
	markMu.Unlock()
}

// deliverRecovered is the completion sink of the run ri recovered from its
// record: it reads the payload from the record, which the agent's tools can
// write, so a notice is acted on only for the run whose record holds it
// (Maestro names ri by the record's directory and file). Any other is
// dropped, and only (ri.Project, ri.ID, its task set) is confirmed.
func (h noticeHost) deliverRecovered(ri runner.RunInfo, d mmaestro.Delivery) {
	if d.Project != ri.Project || d.RunID != ri.ID || d.RunID == "" {
		logOnce("foreign\x00"+h.base+"\x00"+ri.Project+"\x00"+ri.ID+"\x00"+d.Path, func() {
			logger.WarnCF("maestro", "Maestro completion notice in a run record names another run; not delivered",
				map[string]any{"project": ri.Project, "run": ri.ID, "path": d.Path, "names_project": d.Project, "names_run": d.RunID})
		})
		h.run.Delivered(ri.Project, ri.ID, d.Path)
		return
	}
	h.deliverNotice(d)
}

// send hands d on and reports whether the agent has it; confirm (nil for
// none) is called once it is stored or dropped for good. resent: an earlier
// process handed it on, so the chat does not get its summary again.
func (h noticeHost) send(d mmaestro.Delivery, fields map[string]any, confirm func(), resent bool) bool {
	settle := func() {
		if confirm != nil {
			confirm()
		}
	}
	t, err := openTarget(h.dataDir, h.base, canonicalProject(h.base, d.Project), d.Target)
	ke, isKeyErr := errors.AsType[*keyError](err)
	switch {
	case isKeyErr:
		fields["error"] = ke.Error()
		logger.ErrorCF("maestro", "Maestro completion notice not checked; it stays owed", fields)
		return false
	case err != nil:
		fields["reason"] = err.Error()
		logger.WarnCF("maestro", "Maestro completion notice not delivered", fields)
		settle()
		return false
	case t.Channel == "" || d.Result == nil || h.deliver == nil:
		// Started with no chat to answer: nobody is told, as before.
		logger.InfoCF("maestro", "Maestro completion notice has no conversation to go to", fields)
		settle()
		return false
	}
	res := toolkit.ResultFromSpec(d.Result, nil)
	res.Silent = res.Silent || resent
	ctx := context.Background()
	if confirm != nil {
		ctx = tools.WithResultReceipt(ctx, confirm)
	}
	if err := h.deliver(ctx, noticeSender, t.ResultTarget, res); err != nil {
		// It stays owed: Maestro hands it over again after a restart.
		fields["error"] = err.Error()
		logger.WarnCF("maestro", "Maestro completion notice could not be handed to the agent; it is delivered again after a restart", fields)
		return false
	}
	return true
}

// dispatcherKey carries the dispatcher a resumed run dispatches through.
type dispatcherKey struct{}

// withDispatcher returns ctx naming d as the dispatcher of the run on it,
// whichever runner of its base directory resumes it (agents sharing a
// workspace share its runs).
func withDispatcher(ctx context.Context, d *swapDispatcher) context.Context {
	return context.WithValue(ctx, dispatcherKey{}, d)
}

// Supervise resumes the Maestro runs interrupted by a restart, once per base
// directory, on one of its runners: every Maestro-enabled agent has one, built
// when its tools are registered. It is the task supervisor's Maestro pass, on
// its schedule and limits: a run is resumed at most global.TaskMaxRestarts
// times, global.TaskRetryDelay after it last started, then given up, and its
// caller is told. A run is resumed only as the agent its signed target names,
// and not when that agent is gone, works in another workspace, or started it
// in a task that was interrupted too (interrupted reports that of a task id,
// wherever its record is). Completion notices owed from before the restart
// are delivered again. deliver delivers the notices; cfg is the current
// configuration. It returns once every resumed run has started.
func Supervise(cfg *config.Config, deliver resultDeliverFunc, interrupted func(taskID string, since time.Time) bool) {
	type baseRunner struct {
		base string
		run  *runner.Runner
	}
	runners.mu.Lock()
	ids := make([]string, 0, len(runners.byAgent))
	for id := range runners.byAgent {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var list []baseRunner
	seen := map[string]bool{}
	for _, id := range ids {
		e := runners.byAgent[id]
		if seen[e.spec.base] {
			continue
		}
		seen[e.spec.base] = true
		list = append(list, baseRunner{base: e.spec.base, run: e.runner})
	}
	runners.mu.Unlock()

	dataDir := ""
	if cfg != nil {
		dataDir = cfg.DataDir()
	}
	// Recover calls Attach and the sinks on this goroutine: no lock is held.
	for _, br := range list {
		h := noticeHost{dataDir: dataDir, base: br.base, run: br.run, deliver: deliver}
		br.run.Recover(runner.RecoverOptions{
			Resume:      true,
			MaxResumes:  global.TaskMaxRestarts,
			ResumeDelay: global.TaskRetryDelay,
			Attach: func(ri runner.RunInfo) runner.Attachment {
				return h.attach(cfg, interrupted, ri)
			},
		})
	}
}

// attach is RecoverOptions.Attach for the runs on h.base: the context and sink
// of the interrupted run ri, rebuilt from its signed target, or why it is not
// resumed. It reads the configuration and at most a few task records. A
// target that cannot be checked (the key) changes nothing: the run and its
// notices are kept for a later pass.
func (h noticeHost) attach(cfg *config.Config, interrupted func(taskID string, since time.Time) bool, ri runner.RunInfo) runner.Attachment {
	abandon := func(reason string) runner.Attachment {
		logOnce("abandon\x00"+h.base+"\x00"+ri.Project+"\x00"+ri.ID+"\x00"+reason, func() {
			logger.WarnCF("maestro", "Maestro run interrupted by a restart is not resumed",
				map[string]any{"project": ri.Project, "run": ri.ID, "path": ri.Path, "reason": reason})
		})
		return runner.Attachment{Abandon: reason}
	}
	t, err := openTarget(h.dataDir, h.base, ri.Project, ri.Target)
	if ke, ok := errors.AsType[*keyError](err); ok {
		logOnce("key\x00"+ke.Error(), func() {
			logger.ErrorCF("maestro", "Maestro runs interrupted by a restart are left as they are", map[string]any{"error": ke.Error()})
		})
		return h.hold(ri)
	}
	if err != nil {
		return abandon(reasonNotOurs)
	}
	if cfg == nil || cfg.AgentByID(t.Agent) == nil {
		return abandon(reasonAgentGone)
	}
	if !cfg.AgentHasMaestro(t.Agent) {
		return abandon(reasonNoMaestro)
	}
	disp, base := agentRunner(t.Agent)
	if disp == nil || base != h.base {
		return abandon(reasonOtherWorkspace)
	}
	if t.Parent != "" && interrupted != nil && interrupted(t.Parent, ri.StartedAt) {
		return abandon(reasonParentStopped)
	}

	ctx := toolsagents.WithSpawnDepth(context.Background(), t.Depth)
	ctx = tools.WithBilling(ctx, t.Billing)
	ctx = tools.WithOrigin(ctx, t.Origin)
	ctx = withDispatcher(ctx, disp)
	return runner.Attachment{
		Ctx:    ctx,
		Notify: mmaestro.CompletionSink(ri.Target, func(d mmaestro.Delivery) { h.deliverRecovered(ri, d) }),
	}
}

// hold is the attachment that leaves ri as it is, for a later pass: no sink
// keeps a run that owes notices or was stopped (Maestro keeps it), and a
// reason keeps one that would otherwise resume (asked again next pass). Which
// one is read from its record: a run with no sink and nothing owed would
// resume telling nobody, and one with a reason and notices owed would lose
// them.
func (h noticeHost) hold(ri runner.RunInfo) runner.Attachment {
	recPath := filepath.Join(h.base, mglobal.DefaultProjectsDir, ri.Project, mglobal.RunsDir, ri.ID+mglobal.RunRecordSuffix)
	data, err := os.ReadFile(recPath) //nolint:gosec // the record Maestro is recovering, under the runner's base
	var rec runner.RunRecord
	if err == nil {
		err = json.Unmarshal(data, &rec)
	}
	_, markErr := os.Stat(strings.TrimSuffix(recPath, mglobal.RunRecordSuffix) + mglobal.RunStopSuffix)
	owesOrStopped := err == nil && (len(rec.Outbox) > 0 || rec.Stopping || markErr == nil ||
		rec.State == mglobal.RunStateStopped || rec.State == mglobal.RunStateAwaitingDelivery || rec.State == mglobal.RunStateGivenUp)
	if owesOrStopped {
		return runner.Attachment{}
	}
	return runner.Attachment{Abandon: reasonUnchecked}
}

// agentRunner is the dispatcher and base directory of agentID's runner, nil
// and "" when it has none.
func agentRunner(agentID string) (*swapDispatcher, string) {
	runners.mu.Lock()
	defer runners.mu.Unlock()
	for id, e := range runners.byAgent {
		if config.SameAgentID(id, agentID) {
			return e.disp, e.spec.base
		}
	}
	return nil, ""
}
