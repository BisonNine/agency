/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package maestro

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"go.bison9.com/agent/hook"
	"go.bison9.com/agent/toolkit"
	"go.bison9.com/agent/toolspec"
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
	reasonNotOurs        = "it was not started by this Agency for this workspace and project"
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

// openTarget reads a run's target and checks Agency signed it for a run of
// project on base.
func openTarget(dataDir, base, project string, raw json.RawMessage) (target, error) {
	var t target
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

// handedNotices are the completion notices this process has handed on and
// not yet seen stored, by base directory, project, run id and task set:
// Maestro may hand one over again (at least once), and this process does not
// deliver it twice.
var handedNotices = struct {
	mu sync.Mutex
	m  map[string]bool
}{m: map[string]bool{}}

func noticeKey(base string, d mmaestro.Delivery) string {
	return base + "\x00" + d.Project + "\x00" + d.RunID + "\x00" + d.Path
}

// deliverNotice is HostDeps.Deliver: it delivers d to its target's
// conversation and confirms it to Maestro once it is stored. A notice this
// process is still handing on is not delivered again. After a restart, one
// recorded as stored is only confirmed, and one handed on but not known to be
// stored goes to the agent again, without its chat summary. A notice whose
// target does not verify, or that goes nowhere, is confirmed without being
// sent.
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
	confirm := sync.OnceFunc(func() {
		writeMark(marker, markStored)
		h.run.Delivered(d.Project, d.RunID, d.Path)
		clearMark(marker)
		handedNotices.mu.Lock()
		delete(handedNotices.m, key)
		handedNotices.mu.Unlock()
	})
	switch readMark(marker) {
	case markStored:
		logger.InfoCF("maestro", "Maestro completion notice already stored before a restart; confirmed", fields)
		confirm()
	case markHanded:
		h.send(d, fields, confirm, true)
	default:
		writeMark(marker, markHanded)
		h.send(d, fields, confirm, false)
	}
}

// send hands d on; confirm (nil for none) is called once it is stored or
// dropped for good. resent: an earlier process handed it on, so the chat
// does not get its summary again.
func (h noticeHost) send(d mmaestro.Delivery, fields map[string]any, confirm func(), resent bool) {
	settle := func() {
		if confirm != nil {
			confirm()
		}
	}
	t, err := openTarget(h.dataDir, h.base, d.Project, d.Target)
	switch {
	case err != nil:
		fields["reason"] = err.Error()
		logger.WarnCF("maestro", "Maestro completion notice not delivered", fields)
		settle()
		return
	case t.Channel == "" || d.Result == nil || h.deliver == nil:
		// Started with no chat to answer: nobody is told, as before.
		logger.InfoCF("maestro", "Maestro completion notice has no conversation to go to", fields)
		settle()
		return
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
	}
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
// resumed. It reads the configuration and at most a few task records.
func (h noticeHost) attach(cfg *config.Config, interrupted func(taskID string, since time.Time) bool, ri runner.RunInfo) runner.Attachment {
	abandon := func(reason string) runner.Attachment {
		logger.WarnCF("maestro", "Maestro run interrupted by a restart is not resumed",
			map[string]any{"project": ri.Project, "run": ri.ID, "path": ri.Path, "reason": reason})
		return runner.Attachment{Abandon: reason}
	}
	t, err := openTarget(h.dataDir, h.base, ri.Project, ri.Target)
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
		Notify: mmaestro.CompletionSink(ri.Target, h.deliverNotice),
	}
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
