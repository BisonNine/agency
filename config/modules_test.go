/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"go.bison9.com/agency/app"
)

func modulesWith(t *testing.T, id string, on bool) *app.Modules {
	t.Helper()
	m, err := (*app.Modules)(nil).With(id, on)
	if err != nil {
		t.Fatal(err)
	}
	return &m
}

// With no modules block Maestro and Forum follow the agent's own switch, as
// before the master switches existed. With a module off, no agent has its
// suite, whatever the agent's own switch says; other suites are untouched.
func TestModules_GateTheAgentSuites(t *testing.T) {
	cfg := &Config{Agents: AgentsConfig{List: []AgentConfig{
		{ID: "alice", Maestro: &MaestroConfig{Enabled: true}, Forum: true, Fusion: true},
		{ID: "bob"},
	}}}
	alice := &cfg.Agents.List[0]

	if !cfg.ModuleEnabled(app.ModuleMaestro) || !cfg.ModuleEnabled(app.ModuleForum) {
		t.Fatal("no modules block: Maestro and Forum should be on")
	}
	if !cfg.AgentSuiteEnabled("alice", "maestro") || !cfg.AgentSuiteEnabled("alice", "forum") ||
		!cfg.AgentHasMaestro("alice") || !cfg.MaestroOn(alice) || !cfg.ForumOn(alice) {
		t.Fatal("no modules block: Alice should have Maestro and Forum")
	}
	if cfg.AgentSuiteEnabled("bob", "maestro") || cfg.AgentSuiteEnabled("bob", "forum") || cfg.AgentHasMaestro("bob") {
		t.Fatal("Bob's own switches are off: he should have neither")
	}

	cfg.Modules = modulesWith(t, app.ModuleMaestro, false)
	if cfg.AgentSuiteEnabled("alice", "maestro") || cfg.AgentHasMaestro("alice") || cfg.MaestroOn(alice) {
		t.Error("Maestro module off: Alice still has Maestro")
	}
	if !cfg.AgentSuiteEnabled("alice", "forum") || !cfg.ForumOn(alice) {
		t.Error("Maestro module off: Alice lost Forum")
	}
	if !cfg.AgentSuiteEnabled("alice", "fusion") {
		t.Error("Maestro module off: Alice lost Fusion, which is not a module")
	}

	cfg.Modules = modulesWith(t, app.ModuleForum, false)
	if cfg.AgentSuiteEnabled("alice", "forum") || cfg.ForumOn(alice) {
		t.Error("Forum module off: Alice still has Forum")
	}
	if !cfg.AgentHasMaestro("alice") {
		t.Error("Forum module off: Alice lost Maestro")
	}
	if cfg.ForumOn(nil) || cfg.MaestroOn(nil) {
		t.Error("a nil agent has a module")
	}
	var none *Config
	if none.ModuleEnabled(app.ModuleMaestro) {
		t.Error("a nil config has a module on")
	}
	if cfg.ModuleEnabled("nosuch") {
		t.Error("an unknown module is on")
	}
}

// A config file without the block loads with every module at its default and
// saves without one. A block that sets one switch off keeps it off through a
// save and a load, and through Clone; the module it does not name stays on.
func TestModules_LoadSaveClone(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"agents":{"list":[{"id":"alice","forum":true}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Modules != nil || !cfg.ModuleEnabled(app.ModuleForum) {
		t.Fatalf("no block: Modules = %+v", cfg.Modules)
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if _, ok := doc["modules"]; ok {
		t.Fatal("a config with no modules block was saved with one")
	}

	if err := os.WriteFile(path, []byte(`{"agents":{"list":[{"id":"alice","forum":true}]},"modules":{"forum":false}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ModuleEnabled(app.ModuleForum) || !cfg.ModuleEnabled(app.ModuleMaestro) {
		t.Fatalf("forum off in the file: Modules = %+v", cfg.Modules)
	}
	if cfg.AgentSuiteEnabled("alice", "forum") {
		t.Error("forum off in the file: Alice has the forum suite")
	}
	clone, err := cfg.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if clone.ModuleEnabled(app.ModuleForum) || !clone.ModuleEnabled(app.ModuleMaestro) {
		t.Fatalf("clone: Modules = %+v", clone.Modules)
	}
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	again, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if again.ModuleEnabled(app.ModuleForum) || !again.ModuleEnabled(app.ModuleMaestro) {
		t.Fatalf("after save and load: Modules = %+v", again.Modules)
	}
}

// Every module id is a known config key; a misspelt one is reported.
func TestModules_ConfigKeys(t *testing.T) {
	var doc any
	if err := json.Unmarshal([]byte(`{"modules":{"maestro":true,"forum":false,"forums":true}}`), &doc); err != nil {
		t.Fatal(err)
	}
	unknown := unknownConfigKeys(doc)
	if !slices.Equal(unknown, []string{"modules.forums"}) {
		t.Fatalf("unknown keys = %v, want only modules.forums", unknown)
	}
}
