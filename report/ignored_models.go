/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package report

import (
	"strconv"
	"strings"

	"go.bison9.com/agency/config"
)

// itemIgnoredModels is the row listing the model entries the running
// instance ignores; the WebUI links it to the Models page (assessmentLinks).
const itemIgnoredModels = "Ignored models"

// modelsLink is the WebUI page where model entries are renamed, fixed and
// deleted.
const modelsLink = "/models"

// ignoredModelsRow is the marked row naming every model entry in the config
// that the running instance drops (config.Config.IgnoredModels, the rule
// PruneInvalid applies at start and reload), each with why. cfg is the
// configuration as it is in the file: the running copy is already pruned.
// ok is false (no row) when nothing is ignored.
func ignoredModelsRow(cfg *config.Config) (row assessRow, ok bool) {
	ignored := cfg.IgnoredModels()
	if len(ignored) == 0 {
		return assessRow{}, false
	}
	parts := make([]string, len(ignored))
	for i, m := range ignored {
		parts[i] = modelEntryLabel(m.Model.ModelName, m.Model.Model, m.Model.Provider, m.Index) + ": " + ignoredModelReason(cfg, m)
	}
	return assessRow{
		true, itemIgnoredModels,
		"Not used: " + strings.Join(parts, "; ") + ". Rename, fix, or delete them on the Models page.",
	}, true
}

// ignoredModelReason is why an entry is ignored, in plain words.
func ignoredModelReason(cfg *config.Config, m config.IgnoredModel) string {
	switch m.Reason {
	case config.ModelDuplicateName:
		used := cfg.Models[m.UsedIndex]
		return "only one entry named " + strconv.Quote(m.Model.ModelName) + " is used, the one with " +
			modelDetail(used.Model, used.Provider)
	case config.ModelDuplicateID:
		earlier := cfg.Models[m.UsedIndex]
		return "its id " + strconv.Quote(m.Model.ID) + " is also the id of " +
			modelEntryLabel(earlier.ModelName, earlier.Model, earlier.Provider, m.UsedIndex) +
			"; remove this entry's \"id\" in config.json and a new one is assigned"
	case config.ModelUnknownProvider:
		if m.ProviderIgnored {
			return "its provider " + strconv.Quote(m.Model.Provider) + " is invalid and not used"
		}
		return "its provider " + strconv.Quote(m.Model.Provider) + " does not exist"
	default:
		// Validation errors name the model first; the label already does.
		return strings.TrimPrefix(m.Err.Error(), "model "+strconv.Quote(m.Model.ModelName)+": ")
	}
}

// modelEntryLabel names a model entry so that two with the same name can be
// told apart: its quoted name (or its 1-based position when it has none),
// then its model and provider where set.
func modelEntryLabel(name, model, provider string, index int) string {
	label := strconv.Quote(name)
	if strings.TrimSpace(name) == "" {
		label = "unnamed entry " + strconv.Itoa(index+1)
	}
	if detail := modelDetail(model, provider); detail != "" {
		label += " (" + detail + ")"
	}
	return label
}

// modelDetail is an entry's model and provider, where set.
func modelDetail(model, provider string) string {
	var detail []string
	if model != "" {
		detail = append(detail, "model "+model)
	}
	if provider != "" {
		detail = append(detail, "provider "+provider)
	}
	return strings.Join(detail, ", ")
}
