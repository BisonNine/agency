/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"go.bison9.com/agent/toolkit"
	"go.bison9.com/agent/toolkit/untrusted"
	"go.bison9.com/agent/toolspec"

	"go.bison9.com/agency/global"
	"go.bison9.com/agency/logger"
)

// The kinds of task-model spawn (agent_spawn's kind argument).
const (
	TaskKindText  = "text"
	TaskKindImage = "image"
	TaskKindTTS   = "tts"
	TaskKindSTT   = "stt"
)

// TaskKinds lists every kind, as the tool schema offers them.
var TaskKinds = []string{TaskKindText, TaskKindImage, TaskKindTTS, TaskKindSTT}

// ValidTaskKind reports whether kind is one of TaskKinds.
func ValidTaskKind(kind string) bool {
	return slices.Contains(TaskKinds, kind)
}

// TaskModelRequest is one task-model call: no agent, no tools, one input
// and one output.
type TaskModelRequest struct {
	Kind string `json:"kind"`
	// Model names the one model to run: a model in Kind's list, or for
	// text also one of the calling agent's own (worker) models; "" = every
	// model in Kind's list, in list order, falling back on failure.
	Model string `json:"model,omitempty"`
	// Prompt is the prompt (text, image), the text to speak (tts) or an
	// optional hint (stt).
	Prompt string `json:"prompt,omitempty"`
	// Files are workspace paths read with the agent's file permission.
	Files []string `json:"files,omitempty"`
	// Media are media:// refs from the conversation.
	Media []string `json:"media,omitempty"`
	// Voice and Format override a speech model's defaults.
	Voice  string `json:"voice,omitempty"`
	Format string `json:"format,omitempty"`
	// Output is the workspace path of the new file a text or transcript is
	// saved to, written with the agent's file permission; "" = under
	// files/generated/<date>/.
	Output string `json:"output,omitempty"`
	// Relaunch says the call is a task's relaunch after an interruption: a
	// file already at Output is then not a refusal; it is replaced when it is
	// the task's own (OwnOutputs), else the text is saved elsewhere.
	Relaunch bool `json:"-"`
	// Takeover says the call is a new task taking over the output of wait
	// tasks an earlier process left behind (their turn was replayed): a file
	// already at Output is not a refusal when it holds one of their texts
	// (OwnOutputs), and is then replaced.
	Takeover bool `json:"-"`
	// OwnOutputs are the digests (files.Digest) of the texts written, or
	// about to be written, to Output before the interruption: by the task
	// itself (Relaunch) or by the tasks taken over (Takeover).
	OwnOutputs []string `json:"-"`
	// ClaimOutput, when set, is called with the digest of a text before the
	// text is written to Output, so the task's record has it should the
	// process stop during or after the write.
	ClaimOutput func(digest string) `json:"-"`
	// takeover are the uuids of the tasks taken over, superseded once the
	// new task's record exists.
	takeover []string
}

// OutputKindsRefusal refuses output for a call that saves no text.
const OutputKindsRefusal = "output can only be used with kind text or stt."

// OutputAllowed reports whether a call of kind may name an output file.
func OutputAllowed(kind string) bool { return kind == TaskKindText || kind == TaskKindSTT }

// TaskAttempt is one model tried and why it did not serve.
type TaskAttempt struct {
	Model string `json:"model"`
	Error string `json:"error"`
	// FromCall marks an Error that is the failed call's own text (a
	// provider's message, which can carry its response body), as opposed to
	// Agency's reason for passing the model over: the model reads it as
	// untrusted data.
	FromCall bool `json:"-"`
}

// TaskModelResult is what a task-model call produced.
type TaskModelResult struct {
	// Model is the task model that served; "" when none did.
	Model string `json:"model,omitempty"`
	// Paths are the workspace paths of the files written.
	Paths []string `json:"paths,omitempty"`
	// Text is the text (text, stt) as the caller may read it, cut to
	// task_models.result_text_chars with a marker naming the full file.
	Text string `json:"text,omitempty"`
	// URLs are images a model gave as links (never fetched).
	URLs []string `json:"urls,omitempty"`
	// Usage is what the API reported, as a short phrase; "" when nothing.
	Usage string `json:"usage,omitempty"`
	// CostUSD is the cost the API reported; nil when it reported none.
	CostUSD *float64 `json:"cost_usd,omitempty"`
	// Attempts are the models that failed, in order.
	Attempts []TaskAttempt `json:"attempts,omitempty"`
	// Note is what the caller must know about where the output went: the
	// output file asked for could not be written, so the text was saved
	// under files/generated instead.
	Note string `json:"note,omitempty"`
}

// TaskModelRunner runs task-model calls for an agent. The host (the agent
// loop) implements it.
type TaskModelRunner interface {
	// Check returns the refusal for a request the agent may not make (no
	// grant, an empty list for the kind, a file it can't read); nil when
	// it may. Nothing is called.
	Check(ctx context.Context, agentID, workspace string, req TaskModelRequest) error
	// Run makes the call. The result names what was written; the error says
	// why no model served (the result still carries the attempts).
	Run(ctx context.Context, agentID, workspace string, req TaskModelRequest) (*TaskModelResult, error)
}

// TaskModelLister is an optional capability of a TaskModelRunner: the names
// of the models agentID may name in a call of kind, by the rules Check
// applies (none when the agent may not make calls of kind).
type TaskModelLister interface {
	NameableModels(agentID, kind string) []string
}

// taskRequestOf is the request a task record replays.
func taskRequestOf(rec *TaskRecord) TaskModelRequest {
	return TaskModelRequest{
		Kind: rec.Kind, Model: rec.Model, Prompt: rec.Task, Files: rec.Files,
		Media: rec.Media, Voice: rec.Voice, Format: rec.Format, Output: rec.Output,
	}
}

// RunTask runs a task-model call and waits for its result (wait mode). The
// record is kept like a sub-agent's (status and results files). Like Run, it
// stops waiting when ctx ends first; the call goes on and its result goes to
// onDetach.
func (sm *SubagentManager) RunTask(ctx context.Context, label, channel, chatID string, req TaskModelRequest, onDetach toolkit.AsyncCallback) *toolkit.Result {
	if strings.TrimSpace(label) == "" {
		label = "(unnamed)"
	}
	origin := sm.originOf(ctx)
	rec := sm.newTaskRecord(label, "wait", channel, chatID, req, origin)
	sm.supersede(req.takeover, rec.UUID)
	return sm.await(ctx, sm.launch(ctx, rec, nil, false, true, origin.askChain), onDetach)
}

// SpawnTaskCallback launches a tracked background task-model call, like
// SpawnCallback, and returns its uuid.
func (sm *SubagentManager) SpawnTaskCallback(name, channel, chatID string, req TaskModelRequest, cb toolkit.AsyncCallback, parentDepth int) (string, error) {
	return sm.spawnTaskCallback(context.Background(), spawnOrigin{depth: parentDepth}, name, channel, chatID, req, cb)
}

// spawnTaskCallback is SpawnTaskCallback for a call started from origin.
func (sm *SubagentManager) spawnTaskCallback(ctx context.Context, origin spawnOrigin, name, channel, chatID string, req TaskModelRequest, cb toolkit.AsyncCallback) (string, error) {
	rec := sm.newTaskRecord(name, "callback", channel, chatID, req, origin)
	rec.RetryAfter = nowEpoch() + retryDelaySecs()
	dir := sm.tasksDir()
	if err := writeStatus(dir, rec); err != nil {
		return "", fmt.Errorf("failed to write task status: %w", err)
	}
	if err := markRun(dir, rec.UUID); err != nil {
		return "", fmt.Errorf("failed to write task marker: %w", err)
	}
	sm.supersede(req.takeover, rec.UUID)
	sm.live.Add(rec.UUID)
	sm.launch(ctx, rec, cb, false, false, origin.askChain)
	return rec.UUID, nil
}

func (sm *SubagentManager) newTaskRecord(name, mode, channel, chatID string, req TaskModelRequest, origin spawnOrigin) *TaskRecord {
	id := uuid.NewString()
	return &TaskRecord{
		UUID:         id,
		Name:         name,
		OwnerAgentID: sm.ownerAgentID,
		Mode:         mode,
		Kind:         req.Kind,
		Task:         req.Prompt,
		Model:        req.Model,
		Files:        req.Files,
		Media:        req.Media,
		Voice:        req.Voice,
		Format:       req.Format,
		Output:       req.Output,
		// A takeover's record owns what it took over, should it be
		// interrupted before it writes.
		OutputDigests: slices.Clone(req.OwnOutputs),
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
}

// runTaskModel runs the record's call through the injected runner; resumed
// says it is a relaunch after an interruption, and digests the record has
// from the start make a fresh call a takeover. The digest of a text about to
// be written to the output file is added to the record first and the record
// written to disk; a task a turn waits for is then also marked live, so a
// call after a restart can tell it was left behind (orphanedOutputs).
func (sm *SubagentManager) runTaskModel(ctx context.Context, tr *taskRun, mode string, resumed bool) (*TaskModelResult, error) {
	rec := tr.rec
	logger.InfoCF("subagent", "Task model call started", map[string]any{
		"uuid": rec.UUID, "name": rec.Name, "agent": sm.ownerAgentID, "kind": rec.Kind,
		"model": rec.Model, "model_id": sm.modelID(rec.Model), "mode": mode, "files": len(rec.Files) + len(rec.Media), "output": rec.Output,
		"relaunch": resumed,
	})
	if sm.taskRunner == nil {
		return nil, errors.New("task models are not available")
	}
	req := taskRequestOf(rec)
	tr.mu.Lock()
	req.Relaunch, req.OwnOutputs = resumed, slices.Clone(rec.OutputDigests)
	req.Takeover = !resumed && len(req.OwnOutputs) > 0
	tr.mu.Unlock()
	req.ClaimOutput = func(digest string) {
		tr.mu.Lock()
		defer tr.mu.Unlock()
		if slices.Contains(rec.OutputDigests, digest) {
			return
		}
		rec.OutputDigests = append(rec.OutputDigests, digest)
		if tr.ended {
			return
		}
		if tr.waiting {
			sm.live.Add(rec.UUID)
		}
		sm.persistStatus(sm.tasksDir(), rec)
	}
	return sm.taskRunner.Run(ctx, sm.ownerAgentID, sm.workspace, req)
}

// recordTaskResults writes the results and status files and returns the
// notification: the result in full for the model, a short block for the
// chat.
func (sm *SubagentManager) recordTaskResults(rec *TaskRecord, res *TaskModelResult, runErr error) *toolkit.Result {
	rec.FinishedAt = nowRFC()
	body := taskResultText(rec, res, runErr)
	if runErr != nil {
		rec.Status, rec.Error = StatusError, runErr.Error()
	} else {
		rec.Status, rec.Error = StatusDone, ""
	}
	dir := sm.tasksDir()
	sm.persistResults(dir, &TaskResults{UUID: rec.UUID, Name: rec.Name, Status: rec.Status, FinishedAt: rec.FinishedAt, Content: body})
	sm.persistStatus(dir, rec)
	logger.InfoCF("subagent", "Task model call finished", map[string]any{
		"uuid": rec.UUID, "name": rec.Name, "agent": sm.ownerAgentID, "kind": rec.Kind,
		"status": rec.Status, "error": rec.Error,
	})

	var u strings.Builder
	u.WriteString(callbackRuleStart + "\n")
	fmt.Fprintf(&u, "Task '%s' (%s): %s\n", rec.Name, rec.Kind, rec.Status)
	if res != nil && res.Model != "" {
		fmt.Fprintf(&u, "Model: %s\n", res.Model)
	}
	if res != nil {
		for _, p := range res.Paths {
			fmt.Fprintf(&u, "File: %s\n", p)
		}
		if res.Note != "" {
			fmt.Fprintf(&u, "Note: %s\n", res.Note)
		}
	}
	if rec.Error != "" {
		fmt.Fprintf(&u, "Error: %s\n", rec.Error)
	}
	u.WriteString(callbackRuleEnd + "\n")
	return &toolkit.Result{ForLLM: body, ForUser: u.String(), IsError: runErr != nil}
}

// taskResultText is the result as the calling model reads it: outcome,
// model, files, usage, cost, the text, and each model that failed.
func taskResultText(rec *TaskRecord, res *TaskModelResult, runErr error) string {
	var b strings.Builder
	outcome := "ok"
	if runErr != nil {
		outcome = "error"
	}
	fmt.Fprintf(&b, "[TASK RESULT] Task '%s' (uuid %s, kind %s): %s.\n", rec.Name, rec.UUID, rec.Kind, outcome)
	if runErr != nil {
		fmt.Fprintf(&b, "Error: %s\n", runErr.Error())
	}
	if res == nil {
		return strings.TrimRight(b.String(), "\n")
	}
	if res.Model != "" {
		fmt.Fprintf(&b, "Model: %s\n", res.Model)
	}
	if len(res.Paths) > 0 {
		b.WriteString("Files (in your workspace; send one to the chat with msg_send_file):\n")
		for _, p := range res.Paths {
			b.WriteString("- " + p + "\n")
		}
	}
	if res.Note != "" {
		fmt.Fprintf(&b, "Note: %s\n", res.Note)
	}
	for _, u := range res.URLs {
		b.WriteString("Image link: " + u + "\n")
	}
	if res.Usage != "" {
		fmt.Fprintf(&b, "Usage: %s\n", res.Usage)
	}
	if res.CostUSD != nil {
		fmt.Fprintf(&b, "Cost: $%s\n", strconv.FormatFloat(*res.CostUSD, 'f', -1, 64))
	}
	for _, a := range res.Attempts {
		if a.FromCall {
			fmt.Fprintf(&b, "Model %s failed:\n%s\n", a.Model, untrusted.Wrap(global.SourceTaskModel, a.Error))
			continue
		}
		fmt.Fprintf(&b, "Model %s failed: %s\n", a.Model, a.Error)
	}
	if res.Text != "" {
		source := global.SourceTaskModel
		if rec.Kind == TaskKindSTT {
			source = global.SourceSpeechToText
		}
		b.WriteString("Text (the task's output; use it to continue your work):\n")
		b.WriteString(untrusted.Wrap(source, res.Text))
	}
	return strings.TrimRight(b.String(), "\n")
}

// spawnTask is Spawn for a request with a kind: a task-model call instead
// of a sub-agent. The depth check has already run.
func (s *Spawner) spawnTask(ctx context.Context, req global.SpawnRequest) (*toolspec.Result, error) {
	refuse := func(text string) (*toolspec.Result, error) {
		return &toolspec.Result{IsError: true, ForLLM: text, Err: toolkit.Refusal(errors.New(text))}, nil
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	switch {
	case !ValidTaskKind(kind):
		return refuse(fmt.Sprintf("kind must be one of %s.", strings.Join(TaskKinds, ", ")))
	case strings.TrimSpace(req.TargetAgentID) != "":
		return refuse("agent_id can't be used with kind: a task model is not an agent.")
	case strings.TrimSpace(req.CharacterCard) != "":
		return refuse("character_card can't be used with kind.")
	case kind != TaskKindSTT && strings.TrimSpace(req.Task) == "":
		return refuse("task is required: the prompt, or the text to speak.")
	case strings.TrimSpace(req.Output) != "" && !OutputAllowed(kind):
		return refuse(OutputKindsRefusal)
	case s.mgr.taskRunner == nil:
		return refuse("Task models are not available.")
	}
	treq := TaskModelRequest{
		Kind: kind, Model: strings.TrimSpace(req.Model), Prompt: req.Task, Files: req.Files,
		Media: req.Media, Voice: strings.TrimSpace(req.Voice), Format: strings.TrimSpace(req.Format),
		Output: strings.TrimSpace(req.Output),
	}
	if treq.Output != "" {
		// Wait tasks an earlier process left behind with this output: their
		// file may be taken over (the host checks it holds their text).
		treq.OwnOutputs, treq.takeover = s.mgr.orphanedOutputs(treq.Output)
		treq.Takeover = len(treq.takeover) > 0
	}
	if err := s.mgr.taskRunner.Check(ctx, s.mgr.ownerAgentID, s.mgr.workspace, treq); err != nil {
		return refuse(err.Error())
	}
	channel, chatID := req.Channel, req.ChatID
	if channel == "" {
		channel = "cli"
	}
	if chatID == "" {
		chatID = "direct"
	}
	if req.Mode == global.SpawnAndWait {
		return toolkit.ResultToSpec(s.mgr.RunTask(ctx, req.Label, channel, chatID, treq, onResultCallback(req.OnResult))), nil
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = strings.TrimSpace(req.Label)
	}
	if name == "" {
		return refuse("name is required for callback mode (a short identifier for the task)")
	}
	id, err := s.mgr.spawnTaskCallback(ctx, s.mgr.originOf(ctx), name, channel, chatID, treq, onResultCallback(req.OnResult))
	if err != nil {
		return &toolspec.Result{IsError: true, ForLLM: fmt.Sprintf("failed to start the task: %v", err)}, nil
	}
	msg := fmt.Sprintf("Started background task '%s' (uuid: %s, kind %s). You'll be notified with the result, "+
		"or poll agent_status with uuid=%q.", name, id, kind, id)
	return toolkit.ResultToSpec(toolkit.AsyncResult(msg)), nil
}
