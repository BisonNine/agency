/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package report

import (
	"slices"
	"strconv"
	"strings"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/voice"
)

// Item names of the task-model assessment rows; the WebUI links them to the
// Task models page (assessmentLinks).
const (
	itemSTT        = "Speech to text"
	itemVision     = "Vision"
	itemReplyAudio = "Device voice replies"
)

// taskModelsLink is the WebUI page where the task model lists are kept.
const taskModelsLink = "/task-models"

// taskModelsTable is one row per list, in page order: its models in
// fallback order and those whose provider cannot serve the use (known from
// the protocol), highlighted. In Text to speech, an entry that sets no voice
// on a provider that needs one is named there too, with why.
func taskModelsTable(cfg *config.Config) Table {
	t := Table{Caption: "Task models", Columns: []string{"List", "Models", "Provider cannot serve"}}
	for _, use := range config.TaskUses {
		bad := cfg.TaskModelsUnsupported(use)
		if use == config.TaskUseTTS {
			bad = nil
			for _, name := range cfg.TaskModels.ModelsFor(use) {
				switch p := cfg.TaskModelProblem(name, use); {
				case p == config.TTSNoVoiceProblem:
					bad = append(bad, name+" ("+p+")")
				case slices.Contains(cfg.TaskModelsUnsupported(use), name):
					bad = append(bad, name)
				}
			}
		}
		if len(bad) > 0 {
			t.Highlight = append(t.Highlight, len(t.Rows))
		}
		t.Rows = append(t.Rows, row(use.Label(), joinOr(cfg.TaskModels.ModelsFor(use), none), joinOr(bad, "")))
	}
	return t
}

// taskModelAssessment is the assessment rows for the built-in uses whose
// list is empty: incoming voice messages are not transcribed and images are
// not described for text-only models until one is. A state, not a finding,
// so no action mark.
//
// When the list has models but none can be used the row is marked and names
// each with why: transcription by the transcriber's own rules
// (voice.TranscriptionStatus), vision by the configuration
// (Config.TaskModelProblem).
func taskModelAssessment(cfg *config.Config) []assessRow {
	var rows []assessRow
	if len(cfg.TaskModels.ModelsFor(config.TaskUseSTT)) == 0 {
		rows = append(rows, assessRow{false, itemSTT, "No model in " + config.TaskUseSTT.Label() + "."})
	} else if st := voice.TranscriptionStatus(cfg); len(st.Usable) == 0 {
		rows = append(rows, assessRow{true, itemSTT, noUsableModel(st.Unusable)})
	}
	vision := cfg.TaskModels.ModelsFor(config.TaskUseVision)
	if len(vision) == 0 {
		rows = append(rows, assessRow{false, itemVision, "No model in " + config.TaskUseVision.Label() + "."})
	} else {
		var unusable []voice.UnusableModel
		for _, name := range vision {
			if p := cfg.TaskModelProblem(name, config.TaskUseVision); p != "" {
				unusable = append(unusable, voice.UnusableModel{Model: name, Reason: p})
			}
		}
		if len(unusable) == len(vision) {
			rows = append(rows, assessRow{true, itemVision, noUsableModel(unusable)})
		}
	}
	return rows
}

// noUsableModel is the status of a use whose listed models are all
// unusable, naming each with why.
func noUsableModel(models []voice.UnusableModel) string {
	parts := make([]string, len(models))
	for i, m := range models {
		parts[i] = m.Model + " (" + m.Reason + ")"
	}
	return "No usable model: " + strings.Join(parts, ", ") + "."
}

// classifyNote is the classifier model status when the Classification list
// is empty, naming where to fix it.
const classifyNote = "No model in Classification; add one on the Task models page."

// taskModelGrant is the kinds of task model the agent may use through
// agent_spawn, by their labels, or "off"; a grant is marked ignored when
// the agent lacks agent_spawn, which is how it uses them.
func taskModelGrant(a *config.AgentConfig) string {
	var kinds []string
	for _, use := range config.TaskSpawnUses {
		if a.TaskModelAllowed(use) {
			kinds = append(kinds, use.Label())
		}
	}
	if len(kinds) == 0 {
		return "off"
	}
	out := strings.Join(kinds, ", ")
	if !a.IsToolAllowed(spawnTool) {
		out += " (ignored: no agent_spawn)"
	}
	return out
}

// spawnTool is the tool an agent calls task models with.
const spawnTool = "agent_spawn"

// replyAudioRow is the device voice replies row: off with why when Text to
// speech has no model, marked naming each model and why when none of them
// can be used, else on with the models in fallback order and the length
// limit, naming the agents that have voice replies switched off.
func replyAudioRow(cfg *config.Config) assessRow {
	names := cfg.TaskModels.ModelsFor(config.TaskUseTTS)
	if len(names) == 0 {
		return assessRow{false, itemReplyAudio, "Off: no " + config.TaskUseTTS.Label() + " model is set on the Task models page."}
	}
	var usable []string
	var unusable []voice.UnusableModel
	for _, name := range names {
		if p := cfg.TaskModelProblem(name, config.TaskUseTTS); p != "" {
			unusable = append(unusable, voice.UnusableModel{Model: name, Reason: p})
		} else {
			usable = append(usable, name)
		}
	}
	if len(usable) == 0 {
		return assessRow{true, itemReplyAudio, noUsableModel(unusable)}
	}
	models := "model " + usable[0]
	if len(usable) > 1 {
		models = "models " + strings.Join(usable, ", ") + " in that order"
	}
	limit := "no length limit"
	if s := cfg.Channels.Device.ReplyAudioMaxSeconds(); s > 0 {
		limit = "up to " + strconv.Itoa(s) + " seconds a reply"
	}
	var off []string
	for _, a := range enabledAgents(cfg) {
		if !a.VoiceRepliesOn() && !cfg.IsHumanAgent(a.ID) {
			off = append(off, a.ID)
		}
	}
	status := "On for devices that ask: " + models + ", " + limit
	if len(off) > 0 {
		status += "; off for " + strings.Join(agentNames(cfg, off), ", ")
	}
	return assessRow{false, itemReplyAudio, status + "."}
}
