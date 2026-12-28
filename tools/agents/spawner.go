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

	"go.bison9.com/agent/accounting"
	"go.bison9.com/agent/toolkit"
	"go.bison9.com/agent/toolspec"

	"go.bison9.com/agency/global"
)

// Spawner is the robust sub-agent launcher injected via Deps.Spawn. It wraps a
// SubagentManager and exposes the two launch modes (callback / wait) through the
// transport-neutral global.Spawner interface, plus task inspection
// (global.TaskInspector), so the internal spawn tool and any external/MCP tool
// launch and query workers through the same path.
type Spawner struct {
	mgr            *SubagentManager
	allowlistCheck func(targetAgentID string) bool
	// cardExists, when set, reports whether a character card exists in the
	// library, so a spawn on a missing card is refused with the card's name
	// before anything is created.
	cardExists func(id string) bool
	// maxDepth is the sub-agent recursion bound; 0 falls back to
	// DefaultMaxSpawnDepth (see maxSpawnDepth).
	maxDepth int
}

// Compile-time checks.
var (
	_ global.Spawner       = (*Spawner)(nil)
	_ global.TaskInspector = (*Spawner)(nil)
)

// NewSpawner builds a Spawner over the given manager.
func NewSpawner(mgr *SubagentManager) *Spawner {
	return &Spawner{mgr: mgr}
}

// SetAllowlistChecker installs the targeted-spawn authorization check. Self-spawns
// (empty TargetAgentID) are always allowed; targeted spawns must pass this check.
func (s *Spawner) SetAllowlistChecker(check func(targetAgentID string) bool) {
	s.allowlistCheck = check
}

// SetCardChecker installs the character-card existence check used for
// SpawnRequest.CharacterCard.
func (s *Spawner) SetCardChecker(exists func(id string) bool) { s.cardExists = exists }

// SetMaxDepth sets the sub-agent recursion bound (agents.defaults.max_subagent_depth).
// A value <= 0 restores the default (DefaultMaxSpawnDepth).
func (s *Spawner) SetMaxDepth(d int) { s.maxDepth = d }

// maxSpawnDepth returns the effective recursion bound.
func (s *Spawner) maxSpawnDepth() int {
	if s.maxDepth > 0 {
		return s.maxDepth
	}
	return DefaultMaxSpawnDepth
}

// Spawn launches a worker per req.Mode. See global.Spawner.
func (s *Spawner) Spawn(ctx context.Context, req global.SpawnRequest) (*toolspec.Result, error) {
	if s == nil || s.mgr == nil {
		return &toolspec.Result{IsError: true, ForLLM: "spawn is not available"}, nil
	}
	// Bound recursion: a sub-agent already at the depth bound may not spawn
	// deeper, nor call a task model.
	if limit := s.maxSpawnDepth(); SpawnDepth(ctx) >= limit {
		return &toolspec.Result{IsError: true, ForLLM: fmt.Sprintf(
			"maximum sub-agent depth (%d) reached; this task is already nested %d level(s) deep and cannot spawn further sub-agents",
			limit, SpawnDepth(ctx))}, nil
	}

	// A billing code the spawn names is the task's, and its tasks', instead
	// of the spawning work's.
	if req.Billing != "" {
		if err := accounting.CheckBillingCode(req.Billing); err != nil {
			return &toolspec.Result{IsError: true, ForLLM: invalidBillingText, Err: err}, nil //nolint:nilerr // an invalid code is the model's error, answered as a tool result
		}
		ctx = withSpawnBilling(ctx, req.Billing)
	}

	// A kind makes it a task-model call: no agent, no tools, no depth level.
	if strings.TrimSpace(req.Kind) != "" {
		return s.spawnTask(ctx, req)
	}
	if strings.TrimSpace(req.Output) != "" {
		return &toolspec.Result{IsError: true, ForLLM: OutputKindsRefusal}, nil
	}
	if req.Voice != "" || req.Format != "" {
		return &toolspec.Result{IsError: true, ForLLM: "voice and format are for task models: give kind too."}, nil
	}
	if strings.TrimSpace(req.Task) == "" {
		return &toolspec.Result{IsError: true, ForLLM: "task is required and must be a non-empty string"}, nil
	}

	// Authorize targeted spawns. Self-spawns are authorized by the caller already
	// holding the spawn capability.
	if s.allowlistCheck != nil && req.TargetAgentID != "" && !s.allowlistCheck(req.TargetAgentID) {
		return &toolspec.Result{IsError: true, ForLLM: fmt.Sprintf("not allowed to spawn agent '%s'", req.TargetAgentID)}, nil
	}

	// The worker runs on the executing agent's worker models (self-spawn → the
	// caller's; targeted → the target's).
	model, problem := s.workerModel(req.TargetAgentID, req.Model)
	if problem != "" {
		return &toolspec.Result{IsError: true, ForLLM: problem}, nil
	}
	req.Model = model

	// A character card must exist; the worker is created with it rendered.
	if card := strings.TrimSpace(req.CharacterCard); card != "" && s.cardExists != nil && !s.cardExists(card) {
		return &toolspec.Result{IsError: true, ForLLM: fmt.Sprintf("Character card %q does not exist.", card)}, nil
	}

	// Files are the caller's, added to the worker's task: checked now, so a
	// file that can't be used refuses the spawn, and read again at launch.
	if _, err := s.mgr.readTaskFiles(req.Files); err != nil {
		return &toolspec.Result{IsError: true, ForLLM: err.Error(), Err: toolkit.Refusal(err)}, nil
	}

	channel := req.Channel
	if channel == "" {
		channel = "cli"
	}
	chatID := req.ChatID
	if chatID == "" {
		chatID = "direct"
	}

	switch req.Mode {
	case global.SpawnAndWait:
		res, err := s.mgr.run(ctx, req.Task, req.Label, req.TargetAgentID, channel, chatID, req.Model, strings.TrimSpace(req.CharacterCard), req.Media, req.Files, onResultCallback(req.OnResult))
		if err != nil {
			return &toolspec.Result{IsError: true, ForLLM: fmt.Sprintf("subagent execution failed: %v", err)}, nil
		}
		return toolkit.ResultToSpec(res), nil

	default: // global.SpawnCallback
		name := strings.TrimSpace(req.Name)
		if name == "" {
			name = strings.TrimSpace(req.Label)
		}
		if name == "" {
			return &toolspec.Result{IsError: true, ForLLM: "name is required for callback mode (a short identifier for the task)"}, nil
		}
		id, err := s.mgr.spawnCallback(ctx, s.mgr.originOf(ctx), req.Task, name, req.TargetAgentID, channel, chatID, req.Model, strings.TrimSpace(req.CharacterCard), req.Media, req.Files, onResultCallback(req.OnResult))
		if err != nil {
			return &toolspec.Result{IsError: true, ForLLM: fmt.Sprintf("failed to spawn subagent: %v", err)}, nil
		}
		msg := fmt.Sprintf("Spawned background task '%s' (uuid: %s). It runs in the background; "+
			"you'll be notified on completion with a pointer to the result file, or poll agent_status with uuid=%q.",
			name, id, id)
		return toolkit.ResultToSpec(toolkit.AsyncResult(msg)), nil
	}
}

// invalidBillingText refuses a spawn whose billing code is not one.
const invalidBillingText = "Invalid billing code: use 1 to 64 letters, digits, '-', '_' or '.'."

// onResultCallback adapts a spawn request's OnResult to the manager's
// callback; nil when there is none.
func onResultCallback(onResult func(*toolspec.Result)) toolkit.AsyncCallback {
	if onResult == nil {
		return nil
	}
	return func(_ context.Context, r *toolkit.Result) { onResult(toolkit.ResultToSpec(r)) }
}

// TaskStatus implements global.TaskInspector.
func (s *Spawner) TaskStatus(uuid string) (*global.TaskStatus, error) {
	if s == nil || s.mgr == nil {
		return nil, errors.New("spawn is not available")
	}
	return s.mgr.TaskStatus(uuid)
}

// TaskList implements global.TaskInspector.
func (s *Spawner) TaskList() ([]global.TaskBrief, error) {
	if s == nil || s.mgr == nil {
		return nil, errors.New("spawn is not available")
	}
	return s.mgr.TaskList()
}

// RunSync runs a task as a self-spawned sub-agent and returns the worker's raw
// content. Implements global.SyncRunner for embedded orchestrators (e.g. Maestro)
// that dispatch task workers and consume the text directly.
func (s *Spawner) RunSync(ctx context.Context, task, model string) (*global.SyncResult, error) {
	if s == nil || s.mgr == nil {
		return nil, global.ErrSpawnUnavailable
	}
	// Bound recursion: a Maestro worker that is itself already at the depth bound
	// may not dispatch a further layer of workers.
	if limit := s.maxSpawnDepth(); SpawnDepth(ctx) >= limit {
		return nil, fmt.Errorf("%w: maximum sub-agent depth (%d) reached; cannot dispatch further sub-agents", global.ErrSpawnDepthExceeded, limit)
	}
	// Same check as Spawn, for a self-spawn.
	model, problem := s.workerModel("", model)
	if problem != "" {
		return nil, fmt.Errorf("%w: %s", global.ErrModelNotAvailable, problem)
	}
	return s.mgr.RunSync(ctx, task, "", model)
}

// workerModel returns the model a spawn of agentID (the caller for a
// self-spawn) runs, or says why it cannot run: the agent has configured
// worker models and none is available, or the requested model is not one of
// its worker models. A model given by its id is returned as its name; any
// other is returned as given. This is the security boundary: an agent's
// worker only runs a model the agent is configured to give it.
func (s *Spawner) workerModel(agentID, model string) (string, string) {
	cands := s.mgr.CandidatesFor(agentID)
	if len(cands) == 0 && s.mgr.hasWorkerModels(agentID) {
		return "", fmt.Sprintf("no worker model is available for agent %q; check its worker models", s.mgr.targetAgent(agentID))
	}
	if strings.TrimSpace(model) == "" {
		return model, ""
	}
	c, ok := s.mgr.matchWorkerModel(cands, model)
	if !ok {
		return "", fmt.Sprintf("model %q is not available for agent %q; choose one of its worker models, by id or by name:\n%s%s",
			model, s.mgr.targetAgent(agentID), ModelChoices(s.mgr.candidateChoices(cands)), s.mgr.modelsToolHint())
	}
	if _, byName := MatchCandidate(cands, model); !byName {
		return c.Name, ""
	}
	return model, ""
}
