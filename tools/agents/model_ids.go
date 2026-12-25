/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agents

import (
	"strings"

	"go.bison9.com/agent/models"
)

// An agent may give agent_spawn's model as a model's name or as its id, the
// six hex characters Agency assigns every model entry (config.ValidModelID):
// a short handle that is hard to mistype. A name is matched first; the same
// rules decide which models the agent may use either way.

// ModelChoice is a model an agent may name, as a refusal lists it.
type ModelChoice struct {
	ID   string
	Name string
}

// ModelChoices renders choices one per line, each indented, as "<id>  <name>"
// (the name alone for a model without an id), for a refusal to end with.
func ModelChoices(choices []ModelChoice) string {
	lines := make([]string, len(choices))
	for i, c := range choices {
		if c.ID == "" {
			lines[i] = "  " + c.Name
		} else {
			lines[i] = "  " + c.ID + "  " + c.Name
		}
	}
	return strings.Join(lines, "\n")
}

// modelID returns the id of the model named name, "" when it has none or
// there is no configuration. A name that is itself a model's id gives that
// id, so a log line names the model either way.
func (sm *SubagentManager) modelID(name string) string {
	if sm.config == nil || strings.TrimSpace(name) == "" {
		return ""
	}
	cfg := sm.config()
	if cfg == nil {
		return ""
	}
	if id := cfg.ModelID(strings.TrimSpace(name)); id != "" {
		return id
	}
	if _, ok := cfg.ModelNameByID(name); ok {
		return strings.ToLower(strings.TrimSpace(name))
	}
	return ""
}

// matchWorkerModel resolves model among a spawn's worker candidates: by name
// first (MatchCandidate), else by the model's id; never by the provider's API
// model string.
func (sm *SubagentManager) matchWorkerModel(cands []models.Candidate, model string) (models.Candidate, bool) {
	if c, ok := MatchCandidate(cands, model); ok {
		return c, true
	}
	if sm.config == nil {
		return models.Candidate{}, false
	}
	cfg := sm.config()
	if cfg == nil {
		return models.Candidate{}, false
	}
	name, ok := cfg.ModelNameByID(normalizeModelName(model))
	if !ok {
		return models.Candidate{}, false
	}
	for _, c := range cands {
		if c.Name == name {
			return c, true
		}
	}
	return models.Candidate{}, false
}

// candidateChoices are cands as a refusal lists them, each with its id.
func (sm *SubagentManager) candidateChoices(cands []models.Candidate) []ModelChoice {
	out := make([]ModelChoice, len(cands))
	for i, c := range cands {
		name := c.Name
		if name == "" {
			name = c.Model
		}
		out[i] = ModelChoice{ID: sm.modelID(c.Name), Name: name}
	}
	return out
}

// modelsToolHint is ModelsToolHint for the owning agent.
func (sm *SubagentManager) modelsToolHint() string {
	if sm.config == nil {
		return ""
	}
	return ModelsToolHint(sm.config(), sm.ownerAgentID)
}
