/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package report

import (
	"context"
	"testing"

	"go.bison9.com/agent/modelspec"

	"go.bison9.com/agency/config"
)

// ignoredModelsConfig has one valid model and the given extra entries, on a
// valid provider "p" and an invalid one "stale".
func ignoredModelsConfig(extra ...modelspec.Model) *config.Config {
	return &config.Config{
		Providers: []modelspec.Provider{
			{Name: "p", Protocol: "openai-chat", BaseURL: "https://api.example.com/v1"},
			{Name: "stale", Protocol: "openai", BaseURL: "https://api.example.com/v1"},
		},
		Models: append([]modelspec.Model{{ModelName: "alice-fast", Model: "m-1", Provider: "p", Enabled: true}}, extra...),
	}
}

// TestIgnoredModelsRow: one marked row names every ignored entry with why,
// and there is none when nothing is ignored.
func TestIgnoredModelsRow(t *testing.T) {
	const tail = ". Rename, fix, or delete them on the Models page."
	for _, tc := range []struct {
		name  string
		extra []modelspec.Model
		want  string // status; "" means no row
	}{
		{name: "clean", want: ""},
		{
			name:  "duplicate name",
			extra: []modelspec.Model{{ModelName: "alice-fast", Model: "m-2", Provider: "p", Enabled: true}},
			want:  `Not used: "alice-fast" (model m-2, provider p): only one entry named "alice-fast" is used, the one with model m-1, provider p` + tail,
		},
		{
			name: "duplicate name, the later enabled entry is used",
			extra: []modelspec.Model{
				{ModelName: "bob", Model: "b-off", Provider: "p", Enabled: false},
				{ModelName: "bob", Model: "b-on", Provider: "p", Enabled: true},
			},
			want: `Not used: "bob" (model b-off, provider p): only one entry named "bob" is used, the one with model b-on, provider p` + tail,
		},
		{
			name:  "provider does not exist",
			extra: []modelspec.Model{{ModelName: "bob", Model: "b-1", Provider: "ghost", Enabled: true}},
			want:  `Not used: "bob" (model b-1, provider ghost): its provider "ghost" does not exist` + tail,
		},
		{
			name:  "provider invalid",
			extra: []modelspec.Model{{ModelName: "bob", Model: "b-1", Provider: "stale", Enabled: true}},
			want:  `Not used: "bob" (model b-1, provider stale): its provider "stale" is invalid and not used` + tail,
		},
		{
			name:  "invalid entry",
			extra: []modelspec.Model{{ModelName: "bob", Model: "b-1", Provider: "p", ReasoningEffort: "max", Enabled: true}},
			want:  `Not used: "bob" (model b-1, provider p): invalid reasoning_effort "max" (valid: none, low, medium, high, or omit)` + tail,
		},
		{
			name:  "no name",
			extra: []modelspec.Model{{Model: "b-1", Provider: "p", Enabled: true}},
			want:  `Not used: unnamed entry 2 (model b-1, provider p): model_name is required` + tail,
		},
		{
			name: "duplicate id",
			extra: []modelspec.Model{
				{ID: "3fa9c1", ModelName: "bob", Model: "b-1", Provider: "p", Enabled: true},
				{ID: "3fa9c1", ModelName: "carol", Model: "c-1", Provider: "p", Enabled: true},
			},
			want: `Not used: "carol" (model c-1, provider p): its id "3fa9c1" is also the id of "bob" (model b-1, provider p); ` +
				`remove this entry's "id" in config.json and a new one is assigned` + tail,
		},
		{
			name:  "malformed id",
			extra: []modelspec.Model{{ID: "3FA9C1", ModelName: "bob", Model: "b-1", Provider: "p", Enabled: true}},
			want: `Not used: "bob" (model b-1, provider p): id "3FA9C1" is not 6 lowercase hexadecimal characters; ` +
				`remove the entry's "id" in config.json and a new one is assigned` + tail,
		},
		{
			name: "several, in config order",
			extra: []modelspec.Model{
				{ModelName: "bob", Model: "b-1", Provider: "ghost", Enabled: true},
				{ModelName: "alice-fast", Model: "m-2", Provider: "p", Enabled: true},
			},
			want: `Not used: "bob" (model b-1, provider ghost): its provider "ghost" does not exist; ` +
				`"alice-fast" (model m-2, provider p): only one entry named "alice-fast" is used, the one with model m-1, provider p` + tail,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, ok := ignoredModelsRow(ignoredModelsConfig(tc.extra...))
			if ok != (tc.want != "") {
				t.Fatalf("shown = %v, want %v (%+v)", ok, tc.want != "", r)
			}
			if !ok {
				return
			}
			if !r.action || r.item != itemIgnoredModels || r.status != tc.want {
				t.Errorf("row = %+v\nwant action, %q, %q", r, itemIgnoredModels, tc.want)
			}
		})
	}
}

// TestAssess_IgnoredModelsRow: Check Up carries the row, marked and linked to
// the Models page, only while an entry is ignored.
func TestAssess_IgnoredModelsRow(t *testing.T) {
	find := func(a Assessment) (AssessmentRow, bool) {
		for _, r := range a.Assessment {
			if r.Item == itemIgnoredModels {
				return r, true
			}
		}
		return AssessmentRow{}, false
	}
	env := fixtureEnv(realTempDir(t))
	dup := ignoredModelsConfig(modelspec.Model{ModelName: "alice-fast", Model: "m-2", Provider: "p", Enabled: true})
	r, ok := find(Assess(context.Background(), dup, env))
	if !ok {
		t.Fatal("no Ignored models row for a duplicate name")
	}
	if !r.Action || r.Link != modelsLink {
		t.Errorf("row = %+v, want marked and linked to %s", r, modelsLink)
	}
	if _, ok := find(Assess(context.Background(), ignoredModelsConfig(), env)); ok {
		t.Error("Ignored models row shown for a clean config")
	}
}
