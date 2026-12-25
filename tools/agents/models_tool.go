/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"go.bison9.com/agent/toolspec"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/global"
)

// ModelUseAgent is the use agent_models gives a model a self-spawned
// sub-agent may run on (agent_spawn without kind).
const ModelUseAgent = "agent"

// modelUses are the uses agent_models lists, in its order.
var modelUses = append([]string{ModelUseAgent}, TaskKinds...)

var _ global.ModelLister = (*Spawner)(nil)

// SpawnModels implements global.ModelLister: the models agent_spawn accepts
// in 'model' from the owning agent, by the rules Spawn applies (the worker
// candidates of a self-spawn; for each task kind the models the task-model
// host lets it name), each once, in the order the uses list them. kind ""
// lists every use.
func (s *Spawner) SpawnModels(ctx context.Context, kind string) ([]global.SpawnModel, error) {
	if s == nil || s.mgr == nil {
		return nil, global.ErrSpawnUnavailable
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != "" && !slices.Contains(modelUses, kind) {
		return nil, fmt.Errorf("kind must be one of %s.", strings.Join(modelUses, ", ")) //nolint:staticcheck // ST1005: user-facing sentence
	}
	// Spawn refuses every call at the depth bound, so no model can be used.
	if limit := s.maxSpawnDepth(); SpawnDepth(ctx) >= limit {
		return nil, fmt.Errorf("maximum sub-agent depth (%d) reached; this task can't spawn sub-agents or call task models", limit)
	}
	var cfg *config.Config
	if s.mgr.config != nil {
		cfg = s.mgr.config()
	}
	var out []global.SpawnModel
	at := map[string]int{}
	add := func(name, provider, use string) {
		if i, ok := at[name]; ok {
			if !slices.Contains(out[i].Uses, use) {
				out[i].Uses = append(out[i].Uses, use)
			}
			return
		}
		at[name] = len(out)
		out = append(out, global.SpawnModel{ID: s.mgr.modelID(name), Name: name, Provider: provider, Uses: []string{use}})
	}
	if kind == "" || kind == ModelUseAgent {
		for _, c := range s.mgr.CandidatesFor("") {
			name := c.Name
			if name == "" {
				name = c.Model
			}
			add(name, c.Provider, ModelUseAgent)
		}
	}
	lister, canList := s.mgr.taskRunner.(TaskModelLister)
	for _, k := range TaskKinds {
		if !canList || (kind != "" && kind != k) {
			continue
		}
		for _, name := range lister.NameableModels(s.mgr.ownerAgentID, k) {
			add(name, modelProvider(cfg, name), k)
		}
	}
	return out, nil
}

// modelProvider is the provider of the model named name, "" when there is
// none.
func modelProvider(cfg *config.Config, name string) string {
	if cfg == nil {
		return ""
	}
	if mc, err := cfg.GetModelConfig(name); err == nil {
		return mc.Provider
	}
	return ""
}

// ModelsToolHint is the line a refusal that lists models ends with when
// agentID has agent_models, "" otherwise.
func ModelsToolHint(cfg *config.Config, agentID string) string {
	if cfg == nil || !cfg.AgentByID(agentID).IsToolAllowed(config.AgentModelsTool) {
		return ""
	}
	return "\n" + config.AgentModelsTool + " lists every model you can use."
}

// modelsToolDescription is agent_models' description.
const modelsToolDescription = "List the models you can give agent_spawn as 'model', each with its id, name, provider and " +
	"uses: 'agent' for a sub-agent of yourself (agent_spawn without kind and agent_id; the first is the default), or " +
	"a kind (text, image, tts, stt) for a task-model call of that kind. Give either the id or the name to agent_spawn. " +
	"A sub-agent of another agent (agent_id) runs on that agent's worker models instead. Give 'kind' to list one use only."

func modelsToolSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"kind": map[string]any{
				"type":        "string",
				"description": "Optional: list only the models for this use",
				"enum":        modelUses,
			},
		},
	}
}

// modelsTool is agent_models: the models the caller may give agent_spawn.
func modelsTool(lister global.ModelLister) toolspec.ToolDefinition {
	return toolspec.ToolDefinition{
		Name:        strings.TrimPrefix(config.AgentModelsTool, "agent_"),
		Description: modelsToolDescription,
		RawSchema:   modelsToolSchema(),
		Category:    "agents",
		Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
			if lister == nil {
				return &toolspec.Result{IsError: true, ForLLM: "model list not available"}, nil
			}
			list, err := lister.SpawnModels(call.Ctx, strArg(call.Args, "kind"))
			if err != nil {
				return &toolspec.Result{IsError: true, ForLLM: err.Error(), Err: err}, nil //nolint:nilerr // a refusal is the model's error, answered as a tool result
			}
			if list == nil {
				list = []global.SpawnModel{}
			}
			b, err := json.Marshal(map[string]any{"models": list})
			if err != nil {
				return &toolspec.Result{IsError: true, ForLLM: fmt.Sprintf("model list encode failed: %v", err)}, nil
			}
			return &toolspec.Result{ForLLM: string(b), Silent: true}, nil
		},
	}
}
