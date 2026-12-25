/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package config

import (
	"slices"
	"testing"

	"go.bison9.com/agent/modelspec"
)

func TestValidateProvider_IgnoresOtherInvalidEntries(t *testing.T) {
	cfg := &Config{Providers: []modelspec.Provider{
		{Name: "stale", Protocol: "openai", BaseURL: "https://x/v1"},     // invalid (renamed protocol)
		{Name: "good", Protocol: "openai-chat", BaseURL: "https://x/v1"}, // valid
	}}
	// The valid provider validates fine even though another entry is invalid —
	// this is what lets the WebUI fix providers one at a time.
	if err := cfg.ValidateProvider(1); err != nil {
		t.Errorf("ValidateProvider(good) = %v, want nil", err)
	}
	// The invalid provider still reports its own reason.
	if err := cfg.ValidateProvider(0); err == nil {
		t.Error("ValidateProvider(stale) = nil, want unknown-protocol error")
	}
	// Duplicate names are still rejected.
	cfg.Providers = append(cfg.Providers, modelspec.Provider{Name: "good", Protocol: "openai-chat", BaseURL: "https://y/v1"})
	if err := cfg.ValidateProvider(2); err == nil {
		t.Error("ValidateProvider(dup) = nil, want duplicate-name error")
	}
	// Out-of-range index is an error, not a panic.
	if err := cfg.ValidateProvider(99); err == nil {
		t.Error("ValidateProvider(99) = nil, want out-of-range error")
	}
}

func TestPruneInvalid(t *testing.T) {
	cfg := &Config{
		Providers: []modelspec.Provider{
			{Name: "good", Protocol: "openai-chat", BaseURL: "https://api.example.com/v1"},
			{Name: "stale", Protocol: "openai", BaseURL: "https://api.example.com/v1"}, // unknown protocol
			{Name: "nobase", Protocol: "openai-chat"},                                  // http protocol missing base_url
			{Name: "", Protocol: "openai-chat", BaseURL: "https://x/v1"},               // empty name
		},
		Models: []modelspec.Model{
			{ModelName: "ok", Model: "gpt-4o", Provider: "good", Enabled: true},
			{ModelName: "orphan", Model: "m", Provider: "stale", Enabled: true},  // provider pruned
			{ModelName: "missing", Model: "m", Provider: "ghost", Enabled: true}, // provider never existed
		},
	}

	dp, dm := cfg.PruneInvalid()
	if dp != 3 {
		t.Errorf("droppedProviders = %d, want 3", dp)
	}
	if dm != 2 {
		t.Errorf("droppedModels = %d, want 2", dm)
	}
	if len(cfg.Providers) != 1 || cfg.Providers[0].Name != "good" {
		t.Errorf("survivor providers = %+v, want [good]", cfg.Providers)
	}
	if len(cfg.Models) != 1 || cfg.Models[0].ModelName != "ok" {
		t.Errorf("survivor models = %+v, want [ok]", cfg.Models)
	}

	// Idempotent: a clean config prunes nothing.
	if dp2, dm2 := cfg.PruneInvalid(); dp2 != 0 || dm2 != 0 {
		t.Errorf("second prune dropped %d providers / %d models, want 0/0", dp2, dm2)
	}
}

// A name an older config repeats keeps the entry that ran before names had to
// be unique: the first valid, enabled one (else the first valid one). The
// others are dropped like any invalid model.
func TestPruneInvalid_DuplicateModelNames(t *testing.T) {
	cfg := &Config{
		Providers: []modelspec.Provider{
			{Name: "p", Protocol: "openai-chat", BaseURL: "https://api.example.com/v1"},
		},
		Models: []modelspec.Model{
			{ModelName: "a", Model: "a-1", Provider: "p", Enabled: true},
			{ModelName: "a", Model: "a-2", Provider: "p", Enabled: true},
			{ModelName: "b", Model: "b-off", Provider: "p", Enabled: false},
			{ModelName: "b", Model: "b-on", Provider: "p", Enabled: true},
			{ModelName: "c", Model: "c-bad", Provider: "ghost", Enabled: true}, // unknown provider
			{ModelName: "c", Model: "c-good", Provider: "p", Enabled: true},
			{ModelName: "d", Model: "d-1", Provider: "p", Enabled: false},
			{ModelName: "d ", Model: "d-2", Provider: "p", Enabled: false},
		},
	}

	_, dm := cfg.PruneInvalid()
	if dm != 4 {
		t.Errorf("droppedModels = %d, want 4", dm)
	}
	got := make([]string, 0, len(cfg.Models))
	for _, m := range cfg.Models {
		got = append(got, m.Model)
	}
	if want := []string{"a-1", "b-on", "c-good", "d-1"}; !slices.Equal(got, want) {
		t.Fatalf("survivor models = %v, want %v", got, want)
	}
	if err := cfg.ValidateModels(); err != nil {
		t.Fatalf("pruned config does not validate: %v", err)
	}
}

func TestRenameModelReferences(t *testing.T) {
	cfg := &Config{
		Agents: AgentsConfig{
			Defaults: AgentDefaults{
				Models: []string{"old", "old", "keep"},
			},
			List: []AgentConfig{
				{ID: "a", Models: []string{"keep", "old"}, SummarizationModels: []string{"old", "y"}},
			},
		},
		Summarization: SummarizationConfig{Models: []string{"z", "old"}},
		TaskModels:    TaskModelsConfig{VisionModels: []TaskModelRef{{Model: "old"}, {Model: "x"}}, STTModels: []TaskModelRef{{Model: "old"}}},
	}

	cfg.RenameModelReferences("old", "new")

	if cfg.Agents.Defaults.Models[0] != "new" || cfg.Agents.Defaults.Models[1] != "new" {
		t.Errorf("defaults model not repointed: %v", cfg.Agents.Defaults.Models)
	}
	if cfg.Agents.Defaults.Models[2] != "keep" {
		t.Error("unrelated model entry should be untouched")
	}
	if tm := cfg.TaskModels; !slices.Equal(tm.ModelsFor(TaskUseVision), []string{"new", "x"}) || !slices.Equal(tm.ModelsFor(TaskUseSTT), []string{"new"}) {
		t.Errorf("task models not repointed: %+v", tm)
	}
	if cfg.Summarization.Models[1] != "new" {
		t.Errorf("summarization chain not repointed: %v", cfg.Summarization.Models)
	}
	if cfg.Agents.List[0].Models[1] != "new" || cfg.Agents.List[0].SummarizationModels[0] != "new" {
		t.Errorf("per-agent refs not repointed: %v / %v", cfg.Agents.List[0].Models, cfg.Agents.List[0].SummarizationModels)
	}

	// No-op cases.
	before := cfg.Agents.Defaults.Models[0]
	cfg.RenameModelReferences("", "x")
	cfg.RenameModelReferences("new", "new")
	if cfg.Agents.Defaults.Models[0] != before {
		t.Error("no-op rename mutated config")
	}
}

// IgnoredModels names exactly the entries PruneInvalid drops, each with why.
func TestIgnoredModels(t *testing.T) {
	cfg := &Config{
		Providers: []modelspec.Provider{
			{Name: "p", Protocol: "openai-chat", BaseURL: "https://api.example.com/v1"},
			{Name: "stale", Protocol: "openai", BaseURL: "https://api.example.com/v1"}, // unknown protocol
		},
		Models: []modelspec.Model{
			{ModelName: "a", Model: "a-1", Provider: "p", Enabled: true},
			{ModelName: "a", Model: "a-2", Provider: "p", Enabled: true},
			{ModelName: "b", Model: "b-off", Provider: "p", Enabled: false},
			{ModelName: "b", Model: "b-on", Provider: "p", Enabled: true},
			{ModelName: "c", Model: "c-1", Provider: "ghost", Enabled: true},
			{ModelName: "d", Model: "d-1", Provider: "stale", Enabled: true},
			{ModelName: "e", Provider: "p", Enabled: true}, // no model id
		},
	}

	got := cfg.IgnoredModels()
	type want struct {
		index, used     int
		reason          IgnoredModelReason
		providerIgnored bool
	}
	wants := []want{
		{index: 1, used: 0, reason: ModelDuplicateName},
		{index: 2, used: 3, reason: ModelDuplicateName},
		{index: 4, reason: ModelUnknownProvider},
		{index: 5, reason: ModelUnknownProvider, providerIgnored: true},
		{index: 6, reason: ModelInvalid},
	}
	if len(got) != len(wants) {
		t.Fatalf("IgnoredModels() = %+v, want %d entries", got, len(wants))
	}
	for i, w := range wants {
		g := got[i]
		if g.Index != w.index || g.Reason != w.reason || g.ProviderIgnored != w.providerIgnored {
			t.Errorf("entry %d = {Index:%d Reason:%d ProviderIgnored:%v}, want %+v", i, g.Index, g.Reason, g.ProviderIgnored, w)
		}
		if w.reason == ModelDuplicateName && g.UsedIndex != w.used {
			t.Errorf("entry %d UsedIndex = %d, want %d", i, g.UsedIndex, w.used)
		}
		if w.reason == ModelInvalid && g.Err == nil {
			t.Errorf("entry %d Err = nil, want the validation error", i)
		}
		if g.Model.Model != cfg.Models[g.Index].Model {
			t.Errorf("entry %d Model = %q, want the entry at Index", i, g.Model.Model)
		}
	}

	// The same rule as PruneInvalid: what it drops is what IgnoredModels lists.
	pruned, err := cfg.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if _, dm := pruned.PruneInvalid(); dm != len(got) {
		t.Errorf("PruneInvalid dropped %d models, IgnoredModels lists %d", dm, len(got))
	}
	if left := pruned.IgnoredModels(); len(left) != 0 {
		t.Errorf("IgnoredModels() after pruning = %+v, want none", left)
	}
}
