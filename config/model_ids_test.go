/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.bison9.com/agent/modelspec"
)

func TestValidModelID(t *testing.T) {
	for _, tc := range []struct {
		id   string
		want bool
	}{
		{"3fa9c1", true},
		{"000000", true},
		{"3FA9C1", false},
		{"3fa9c", false},
		{"3fa9c12", false},
		{"3fa9cg", false},
		{" 3fa9c1", false},
		{"", false},
	} {
		if got := ValidModelID(tc.id); got != tc.want {
			t.Errorf("ValidModelID(%q) = %v, want %v", tc.id, got, tc.want)
		}
	}
}

// Every entry without an id gets a valid one, unique in the config; an
// entry with one keeps it; an entry of the config before the save lends its
// id to the entry of the same name that came back without it.
func TestAssignModelIDs(t *testing.T) {
	cfg := &Config{Models: []modelspec.Model{
		{ModelName: "Alpha"}, {ModelName: "Beta", ID: "aaaaaa"}, {ModelName: "Gamma"},
	}}
	assigned := cfg.assignModelIDs(nil)
	if len(assigned) != 2 || assigned[0] != 0 || assigned[1] != 2 {
		t.Fatalf("assigned = %v, want [0 2]", assigned)
	}
	seen := map[string]bool{}
	for _, m := range cfg.Models {
		if !ValidModelID(m.ID) || seen[m.ID] {
			t.Fatalf("ids %+v are not valid and unique", cfg.Models)
		}
		seen[m.ID] = true
	}
	if cfg.Models[1].ID != "aaaaaa" {
		t.Fatalf("an existing id changed: %q", cfg.Models[1].ID)
	}
	if again := cfg.assignModelIDs(nil); len(again) != 0 {
		t.Fatalf("a config with every id assigned %v again", again)
	}

	prev := cfg
	next := &Config{Models: []modelspec.Model{{ModelName: "Gamma"}, {ModelName: "Beta"}, {ModelName: "Delta"}}}
	next.assignModelIDs(prev)
	if next.Models[0].ID != prev.Models[2].ID || next.Models[1].ID != "aaaaaa" {
		t.Fatalf("ids not kept by name: %+v (before %+v)", next.Models, prev.Models)
	}
	if id := next.Models[2].ID; !ValidModelID(id) || id == prev.Models[0].ID {
		t.Fatalf("the new entry got %q; want a fresh id, not the removed Alpha's %q", id, prev.Models[0].ID)
	}
}

func TestModelNameByID(t *testing.T) {
	cfg := &Config{Models: []modelspec.Model{{ModelName: "Alpha", ID: "3fa9c1"}, {ModelName: "Beta", ID: "7b20e4"}}}
	for _, tc := range []struct {
		in, want string
		ok       bool
	}{
		{"7b20e4", "Beta", true},
		{" 3FA9C1 ", "Alpha", true},
		{"000000", "", false},
		{"Alpha", "", false},
	} {
		got, ok := cfg.ModelNameByID(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ModelNameByID(%q) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
	if got := cfg.ModelID("Beta"); got != "7b20e4" {
		t.Errorf("ModelID(Beta) = %q", got)
	}
}

// writeIDsConfig writes body as config.json in a new data directory.
func writeIDsConfig(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("AGENCY_HOME", dir)
	p := filepath.Join(dir, "config.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// fileModels returns the models list of the config file at path, raw.
func fileModels(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Models
}

const idsConfig = `{
  "an_unknown_key": {"kept": true},
  "providers": [{"name": "p", "protocol": "openai-chat", "base_url": "https://api.example.com/v1", "api_key": "env:ALICE_KEY"}],
  "models": [
    {"model_name": "Alpha", "model": "a-1", "provider": "p", "enabled": true},
    {"id": "7b20e4", "model_name": "Beta", "model": "b-1", "provider": "p", "enabled": true}
  ]
}`

// At load, the entries without an id get one, written into the file and
// nothing else of it changed; a second pass writes nothing.
func TestStore_SaveModelIDs(t *testing.T) {
	t.Setenv("ALICE_KEY", "sk-alice-0123456789")
	path := writeIDsConfig(t, idsConfig)
	s, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	names, err := s.SaveModelIDs()
	if err != nil || len(names) != 1 || names[0] != "Alpha" {
		t.Fatalf("SaveModelIDs = %v, %v; want [Alpha]", names, err)
	}
	models := fileModels(t, path)
	id, isString := models[0]["id"].(string)
	if !isString || !ValidModelID(id) || models[1]["id"] != "7b20e4" {
		t.Fatalf("file models = %v", models)
	}
	if got := s.Current().Models[0].ID; got != id {
		t.Fatalf("current id %q, file id %q", got, id)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, keep := range []string{`"an_unknown_key"`, `"env:ALICE_KEY"`} {
		if !strings.Contains(string(data), keep) {
			t.Fatalf("the write lost %s:\n%s", keep, data)
		}
	}
	if strings.Contains(string(data), "sk-alice") {
		t.Fatalf("the write copied a secret into the file:\n%s", data)
	}

	if err = os.Chmod(path, 0o400); err != nil { // a write would fail
		t.Fatal(err)
	}
	again, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	names, err = again.SaveModelIDs()
	if err != nil || len(names) != 0 {
		t.Fatalf("second SaveModelIDs = %v, %v; want nothing written", names, err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(data) || again.Current().Models[0].ID != id {
		t.Fatal("a config with every id was rewritten or changed")
	}
}

// A file that cannot be written keeps the ids in the running config.
func TestStore_SaveModelIDs_Unwritable(t *testing.T) {
	path := writeIDsConfig(t, strings.Replace(idsConfig, `"env:ALICE_KEY"`, `"sk-0123456789"`, 1))
	s, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	names, err := s.SaveModelIDs()
	if err == nil || len(names) != 1 {
		t.Fatalf("SaveModelIDs = %v, %v; want Alpha and the write error", names, err)
	}
	if !ValidModelID(s.Current().Models[0].ID) {
		t.Fatalf("the running config has no id: %+v", s.Current().Models[0])
	}
}

// A file without its own models list runs on the built-in ones: they are
// written with their ids, so the ids last.
func TestStore_SaveModelIDs_BuiltInModels(t *testing.T) {
	path := writeIDsConfig(t, `{"an_unknown_key": 1}`)
	s, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	names, err := s.SaveModelIDs()
	if err != nil || len(names) == 0 || len(names) != len(s.Current().Models) {
		t.Fatalf("SaveModelIDs = %v, %v", names, err)
	}
	models := fileModels(t, path)
	if len(models) != len(s.Current().Models) {
		t.Fatalf("file has %d models, want %d", len(models), len(s.Current().Models))
	}
	for i, m := range models {
		if m["id"] != s.Current().Models[i].ID {
			t.Fatalf("file model %d id %v, running %q", i, m["id"], s.Current().Models[i].ID)
		}
	}
}

// Every save gives a new entry an id; a rename keeps it, and so does a save
// that writes the models back without their ids.
func TestStore_UpdateKeepsModelIDs(t *testing.T) {
	s := newTestStore(t)
	add := func(c *Config) error {
		c.Models = append(c.Models, modelspec.Model{ModelName: "n", Model: "gpt-4o-mini", Provider: "openai", Enabled: true})
		return nil
	}
	if err := s.Update(add); err != nil {
		t.Fatal(err)
	}
	ids := []string{s.Current().Models[0].ID, s.Current().Models[1].ID}
	if !ValidModelID(ids[0]) || !ValidModelID(ids[1]) || ids[0] == ids[1] {
		t.Fatalf("ids after a save: %q", ids)
	}
	if err := s.Update(func(c *Config) error {
		c.RenameModelReferences(c.Models[1].ModelName, "renamed")
		c.Models[1].ModelName = "renamed"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := s.Current().Models[1].ID; got != ids[1] {
		t.Fatalf("rename changed the id: %q -> %q", ids[1], got)
	}
	if err := s.Update(func(c *Config) error {
		for i := range c.Models {
			c.Models[i].ID = ""
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := []string{s.Current().Models[0].ID, s.Current().Models[1].ID}; got[0] != ids[0] || got[1] != ids[1] {
		t.Fatalf("ids written back without them changed: %q -> %q", ids, got)
	}
	fromDisk, err := LoadConfig(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	if fromDisk.Models[0].ID != ids[0] || fromDisk.Models[1].ID != ids[1] {
		t.Fatalf("ids on disk %q %q, want %q", fromDisk.Models[0].ID, fromDisk.Models[1].ID, ids)
	}
}

// A hand-edited id that is malformed or repeats an earlier entry's makes
// the entry ignored, with why; it is not replaced.
func TestIgnoredModels_BadIDs(t *testing.T) {
	cfg := &Config{
		Providers: []modelspec.Provider{{Name: "p", Protocol: "openai-chat", BaseURL: "https://api.example.com/v1"}},
		Models: []modelspec.Model{
			{ID: "3fa9c1", ModelName: "Alpha", Model: "a", Provider: "p", Enabled: true},
			{ID: "3FA9C1", ModelName: "Beta", Model: "b", Provider: "p", Enabled: true},
			{ID: "3fa9c1", ModelName: "Gamma", Model: "c", Provider: "p", Enabled: true},
			{ModelName: "Delta", Model: "d", Provider: "p", Enabled: true},
		},
	}
	got := cfg.IgnoredModels()
	if len(got) != 2 {
		t.Fatalf("IgnoredModels = %+v, want Beta and Gamma", got)
	}
	if got[0].Index != 1 || got[0].Reason != ModelInvalid || !strings.Contains(got[0].Err.Error(), `id "3FA9C1" is not 6 lowercase hexadecimal characters`) {
		t.Errorf("Beta: %+v", got[0])
	}
	if got[1].Index != 2 || got[1].Reason != ModelDuplicateID || got[1].UsedIndex != 0 {
		t.Errorf("Gamma: %+v", got[1])
	}
	if err := cfg.ValidateModels(); err == nil || !strings.Contains(err.Error(), "models[1]") {
		t.Errorf("ValidateModels = %v, want models[1] refused", err)
	}
	run, err := cfg.Clone()
	if err != nil {
		t.Fatal(err)
	}
	run.PruneInvalid()
	if len(run.Models) != 2 || run.Models[0].ModelName != "Alpha" || run.Models[1].ModelName != "Delta" || run.Models[0].ID != "3fa9c1" {
		t.Fatalf("pruned models = %+v", run.Models)
	}
	if cfg.ModelIDToKeep(0) != "3fa9c1" || cfg.ModelIDToKeep(1) != "" || cfg.ModelIDToKeep(2) != "" {
		t.Fatalf("ModelIDToKeep = %q %q %q", cfg.ModelIDToKeep(0), cfg.ModelIDToKeep(1), cfg.ModelIDToKeep(2))
	}
}

// A save that copies an entry with its id gives the copy a new id and leaves
// the original's; a repeat the config already had (a hand-edited file) is
// left for invalidEntries to ignore.
func TestAssignModelIDs_CopiedEntry(t *testing.T) {
	prev := &Config{Models: []modelspec.Model{{ModelName: "Alpha", ID: "3fa9c1"}}}
	next := &Config{Models: []modelspec.Model{{ModelName: "Copy", ID: "3fa9c1"}, {ModelName: "Alpha", ID: "3fa9c1"}}}
	next.assignModelIDs(prev)
	if next.Models[1].ID != "3fa9c1" || !ValidModelID(next.Models[0].ID) || next.Models[0].ID == "3fa9c1" {
		t.Fatalf("after copying Alpha: %+v; want Alpha's id kept and a new one for the copy", next.Models)
	}

	handEdited := &Config{Models: []modelspec.Model{{ModelName: "Alpha", ID: "3fa9c1"}, {ModelName: "Beta", ID: "3fa9c1"}}}
	again, err := handEdited.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if assigned := again.assignModelIDs(handEdited); len(assigned) != 0 || again.Models[1].ID != "3fa9c1" {
		t.Fatalf("a repeat already in the config was changed: %+v", again.Models)
	}
}
