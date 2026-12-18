/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package app

import (
	"encoding/json"
	"fmt"
)

// A module is a major feature compiled into the binary that the operator
// turns on or off for the whole install (the Modules page, the `modules`
// block of config.json). A module that is off is absent: its tools are not
// given to any agent, whatever the agent's own switch says.
//
// To add a module:
//
//  1. add a bool field to Modules, with its id as the json tag;
//  2. add a row to moduleList, in the order the Modules page shows them;
//  3. gate the feature on config.Config.ModuleEnabled(id). A tool suite
//     whose Suite() name is the module id is gated already
//     (config.Config.AgentSuiteEnabled).
//
// Nothing else lists modules: the config block, the API and the page are
// built from these two. TestModules_FieldsAndListAgree fails when they differ.

// Module ids, as they are written in config.json and the API.
const (
	ModuleMaestro = "maestro"
	ModuleForum   = "forum"
)

// Modules holds the master switch of every module. Read it through Enabled,
// which is safe on a nil receiver (no `modules` block: every module at its
// default).
type Modules struct {
	Maestro bool `json:"maestro"`
	Forum   bool `json:"forum"`
}

// Module describes one module for the config block, the API and the page.
type Module struct {
	// ID is the config key and the API id.
	ID string
	// Name is what the operator sees.
	Name string
	// Description is one or two sentences for the Modules page: what the
	// module is, and what turning it off does.
	Description string
	// Default is the switch's value when config.json does not set it. A
	// module that existed before the switch did is on; a new one is off.
	Default bool
	// field returns the module's switch in m.
	field func(m *Modules) *bool
}

// moduleList is every module, in the order the Modules page shows them.
var moduleList = []Module{
	{
		ID:   ModuleMaestro,
		Name: "Maestro",
		Description: "Task orchestration: projects, playbooks and tasks that an agent plans and runs. " +
			"Each agent also has its own Maestro switch on the Agents page; with the module off, no agent has the Maestro tools.",
		Default: true,
		field:   func(m *Modules) *bool { return &m.Maestro },
	},
	{
		ID:   ModuleForum,
		Name: "Forum",
		Description: "Structured discussions between agents, set up and run by an agent. " +
			"Each agent also has its own forum switch on the Agents page; with the module off, no agent has the forum tools. " +
			"A forum that is already running finishes.",
		Default: true,
		field:   func(m *Modules) *bool { return &m.Forum },
	},
}

// ModuleList returns every module, in display order.
func ModuleList() []Module {
	return append([]Module(nil), moduleList...)
}

// IsModule reports whether id names a module.
func IsModule(id string) bool {
	_, ok := moduleByID(id)
	return ok
}

func moduleByID(id string) (Module, bool) {
	for _, mod := range moduleList {
		if mod.ID == id {
			return mod, true
		}
	}
	return Module{}, false
}

// DefaultModules returns every module at its default.
func DefaultModules() Modules {
	var m Modules
	for _, mod := range moduleList {
		*mod.field(&m) = mod.Default
	}
	return m
}

// Resolved returns a copy of m, or every module at its default when m is nil.
func (m *Modules) Resolved() Modules {
	if m == nil {
		return DefaultModules()
	}
	return *m
}

// Enabled reports whether module id is on. A nil receiver means no `modules`
// block: the module's default. An id that names no module is off.
func (m *Modules) Enabled(id string) bool {
	mod, ok := moduleByID(id)
	if !ok {
		return false
	}
	if m == nil {
		return mod.Default
	}
	return *mod.field(m)
}

// With returns a copy of m (nil: the defaults) with module id set to on.
func (m *Modules) With(id string, on bool) (Modules, error) {
	mod, ok := moduleByID(id)
	if !ok {
		return Modules{}, fmt.Errorf("unknown module %q", id)
	}
	out := m.Resolved()
	*mod.field(&out) = on
	return out, nil
}

// UnmarshalJSON reads a `modules` block. A module the block does not name
// keeps its default, so a config file written before a module existed gets
// that module's default, not off. Keys that name no module are ignored.
func (m *Modules) UnmarshalJSON(data []byte) error {
	type plain Modules
	p := plain(DefaultModules())
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	*m = Modules(p)
	return nil
}
