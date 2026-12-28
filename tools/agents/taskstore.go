/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agents

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"go.bison9.com/agency/global"
	"go.bison9.com/agency/internal/perms"
	"go.bison9.com/agency/logger"
)

// Task statuses persisted in <uuid>-status.json.
const (
	StatusRunning = "running"
	StatusDone    = "done"
	StatusError   = "error"
	// StatusCancelled: the task was cancelled (agent_cancel, /cancel all)
	// before it finished.
	StatusCancelled = "cancelled"
	// StatusUnknown is never persisted; it is what a status lookup returns when no
	// record exists for a uuid.
	StatusUnknown = "unknown"
)

const (
	tasksSubdir = "tasks"
	statusSuf   = "-status.json"
	resultsSuf  = "-results.json"
	runSuf      = ".run"
)

// interruptionNote is prepended to a task's instructions when the supervisor
// relaunches it after an interruption. Resume re-runs from the beginning.
const interruptionNote = "NOTE: this task was interrupted (process restart or crash) and is being resumed from the beginning. Before repeating any side-effecting work (sending messages, creating or deleting data, etc.), verify what was already completed."

// TaskRecord is the full, replayable record of one callback task. It is
// persisted to <uuid>-status.json in the launcher's workspace.
type TaskRecord struct {
	UUID         string `json:"uuid"`
	Name         string `json:"name"`
	OwnerAgentID string `json:"owner_agent_id"`
	AgentID      string `json:"agent_id"` // target executor; "" = self
	Mode         string `json:"mode"`
	Task         string `json:"task"`
	Model        string `json:"model,omitempty"` // requested model (alias); "" = agent default
	// CharacterCard is the card the worker runs with instead of the agent's
	// own ("" = the agent's); persisted so a relaunch keeps it.
	CharacterCard string `json:"character_card,omitempty"`
	// Media holds media:// refs attached to the worker's initial message. Refs
	// are in-memory store entries, so a supervisor relaunch after a process
	// restart will fail ref resolution — the task then errors with a clear message.
	Media       []string `json:"media,omitempty"`
	Channel     string   `json:"channel"`
	ChatID      string   `json:"chat_id"`
	Status      string   `json:"status"`
	CreatedAt   string   `json:"created_at"`
	StartedAt   string   `json:"started_at,omitempty"`
	FinishedAt  string   `json:"finished_at,omitempty"`
	Restarts    int      `json:"restarts"`
	RetryAfter  int64    `json:"retry_after"` // unix secs; earliest relaunch
	Error       string   `json:"error,omitempty"`
	ResultsPath string   `json:"results_path"`
	// SpawnDepth is the sub-agent depth of the agent that spawned this task (0 =
	// spawned by a primary turn). Persisted so the depth survives the detached
	// async context and process restarts; the worker runs at SpawnDepth+1.
	SpawnDepth int `json:"spawn_depth,omitempty"`
	// Kind is set for a task-model call (text, image, tts, stt) instead of
	// a sub-agent; Task is then its prompt and Files, Voice, Format and
	// Output its other arguments. Without a Kind, Files are the launcher's
	// files added to the sub-agent's task, read at each launch.
	Kind   string   `json:"kind,omitempty"`
	Files  []string `json:"files,omitempty"`
	Voice  string   `json:"voice,omitempty"`
	Format string   `json:"format,omitempty"`
	Output string   `json:"output,omitempty"`
	// OutputDigests are the SHA-256 digests of the texts the task wrote, or
	// was about to write, to Output: each is recorded before its write, so
	// after an interruption a file at Output with one of them is known to be
	// the task's own, and its relaunch replaces it.
	OutputDigests []string `json:"output_digests,omitempty"`
	// Parent is the id of the task this one was started in (a worker's own
	// task); empty for a task a turn started. Cancelling the parent
	// cancels it too.
	Parent string `json:"parent,omitempty"`
	// Billing is the billing code the task's model calls, and the work it
	// starts, are billed to: the spawn's billing argument, else the spawning
	// work's code; changed by the task's own billing tool call, so a
	// relaunch keeps it. Empty in a record written before billing codes,
	// which runs under the default code.
	Billing string `json:"billing,omitempty"`
	// ReplyBilling is the inherited billing code of the turn that started
	// the task, carried by the task's background result into the turn it
	// re-enters; empty when that turn billed to its session's own code.
	ReplyBilling string `json:"reply_billing,omitempty"`
	// Origin is the origin of the task's work, beside Billing: the id of the
	// agent at the top of the chain of work that spawned it, never changed.
	// Empty in a record written before origins, whose work then has its own
	// agent's.
	Origin string `json:"origin_agent,omitempty"`
	// ReplyOrigin is the inherited origin of the turn that started the task,
	// beside ReplyBilling; empty when that turn had none.
	ReplyOrigin string `json:"reply_origin_agent,omitempty"`
	// AwaitingDelivery marks a finished background task whose result has
	// been handed on but not yet stored in the conversation it goes to; it
	// is cleared once it is. The supervisor's first pass after a restart
	// delivers the result of each record that still has it. Only a task
	// whose result goes to a conversation sets it: never a wait task (its
	// result returns in the call), a cancelled one (it sends none) or one
	// whose result has no chat. A record written before it existed counts as
	// delivered.
	AwaitingDelivery bool `json:"awaiting_delivery,omitempty"`
}

// TaskResults is the worker's output payload, persisted to <uuid>-results.json.
type TaskResults struct {
	UUID       string `json:"uuid"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	FinishedAt string `json:"finished_at"`
	Iterations int    `json:"iterations,omitempty"`
	Content    string `json:"content"`
	// Incomplete marks the output of a task cancelled before it finished.
	Incomplete bool `json:"incomplete,omitempty"`
}

// tasksDirFor returns the tasks directory under a workspace.
func tasksDirFor(workspace string) string {
	return filepath.Join(workspace, tasksSubdir)
}

// relResultsPath is the workspace-relative results pointer handed to the agent.
func relResultsPath(uuid string) string {
	return filepath.ToSlash(filepath.Join(tasksSubdir, uuid+resultsSuf))
}

func statusPath(dir, uuid string) string  { return filepath.Join(dir, uuid+statusSuf) }
func resultsPath(dir, uuid string) string { return filepath.Join(dir, uuid+resultsSuf) }
func runPath(dir, uuid string) string     { return filepath.Join(dir, uuid+runSuf) }

// writeJSONAtomic writes v as indented JSON to path atomically (temp file in
// the same dir + fsync + rename) so a crash never leaves a half-written file.
// The file, and the tasks folder when it is created, take exactly their
// area's modes (perms.CurrentPolicy).
func writeJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return perms.CurrentPolicy().WriteFile(path, data)
}

// writeStatus persists a task record.
func writeStatus(dir string, rec *TaskRecord) error {
	return writeJSONAtomic(statusPath(dir, rec.UUID), rec)
}

// readStatus loads a task record by uuid.
func readStatus(dir, uuid string) (*TaskRecord, error) {
	data, err := os.ReadFile(statusPath(dir, uuid))
	if err != nil {
		return nil, err
	}
	var rec TaskRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

// readResults loads a task's results file.
func readResults(dir, uuid string) (*TaskResults, error) {
	data, err := os.ReadFile(resultsPath(dir, uuid))
	if err != nil {
		return nil, err
	}
	var res TaskResults
	if err := json.Unmarshal(data, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// writeResults persists the worker output payload.
func writeResults(dir string, res *TaskResults) error {
	return writeJSONAtomic(resultsPath(dir, res.UUID), res)
}

// markRun creates the <uuid>.run liveness marker.
func markRun(dir, uuid string) error {
	return perms.CurrentPolicy().WriteFile(runPath(dir, uuid), nil)
}

// clearRun deletes the <uuid>.run marker (idempotent).
func clearRun(dir, uuid string) {
	if err := os.Remove(runPath(dir, uuid)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		logger.WarnCF("subagent", "failed to clear run marker", map[string]any{"uuid": uuid, "error": err.Error()})
	}
}

// listRunUUIDs returns the uuids that currently have a .run marker.
func listRunUUIDs(dir string) []string {
	matches, err := filepath.Glob(filepath.Join(dir, "*"+runSuf))
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		base := filepath.Base(m)
		out = append(out, strings.TrimSuffix(base, runSuf))
	}
	return out
}

// listStatusRecords returns every task record in the directory, newest first.
func listStatusRecords(dir string) []*TaskRecord {
	matches, err := filepath.Glob(filepath.Join(dir, "*"+statusSuf))
	if err != nil {
		return nil
	}
	recs := make([]*TaskRecord, 0, len(matches))
	for _, m := range matches {
		base := filepath.Base(m)
		uuid := strings.TrimSuffix(base, statusSuf)
		if rec, err := readStatus(dir, uuid); err == nil {
			recs = append(recs, rec)
		}
	}
	sort.Slice(recs, func(i, j int) bool {
		return recs[i].CreatedAt > recs[j].CreatedAt
	})
	return recs
}

// nowRFC returns the current time in RFC3339.
func nowRFC() string { return time.Now().UTC().Format(time.RFC3339) }

// nowEpoch returns the current unix time in seconds.
func nowEpoch() int64 { return time.Now().Unix() }

// retryDelaySecs is the supervisor retry cooldown in whole seconds.
func retryDelaySecs() int64 { return int64(global.TaskRetryDelay / time.Second) }

// errResults builds a TaskResults for a failed task.
func errResults(rec *TaskRecord, msg string) *TaskResults {
	return &TaskResults{
		UUID:       rec.UUID,
		Name:       rec.Name,
		Status:     StatusError,
		FinishedAt: rec.FinishedAt,
		Content:    "Error: " + msg,
	}
}
