/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package app

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// Every bool field of Modules has exactly one row in moduleList whose id is
// the field's json tag and whose accessor returns that field, and the other
// way round. Adding a field without a row (or a row without a field) fails
// here, not at run time.
func TestModules_FieldsAndListAgree(t *testing.T) {
	typ := reflect.TypeFor[Modules]()
	fields := map[string]int{}
	for i := range typ.NumField() {
		f := typ.Field(i)
		if f.Type.Kind() != reflect.Bool {
			t.Errorf("Modules.%s is %s; every field is a bool switch", f.Name, f.Type)
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "" || strings.Contains(tag, ",") {
			t.Errorf("Modules.%s json tag %q: want the bare module id (no omitempty: off must be written)", f.Name, tag)
		}
		fields[tag] = i
	}
	seen := map[string]bool{}
	for _, mod := range ModuleList() {
		if seen[mod.ID] {
			t.Errorf("module %q is listed twice", mod.ID)
		}
		seen[mod.ID] = true
		if mod.Name == "" || mod.Description == "" {
			t.Errorf("module %q needs a name and a description", mod.ID)
		}
		idx, ok := fields[mod.ID]
		if !ok {
			t.Errorf("module %q has no Modules field with that json tag", mod.ID)
			continue
		}
		var m Modules
		*mod.field(&m) = true
		v := reflect.ValueOf(m)
		for i := range typ.NumField() {
			if got, want := v.Field(i).Bool(), i == idx; got != want {
				t.Errorf("module %q: its accessor set field %s = %v", mod.ID, typ.Field(i).Name, got)
			}
		}
	}
	for tag := range fields {
		if !seen[tag] {
			t.Errorf("Modules field %q has no row in moduleList", tag)
		}
	}
}

// The modules that existed before the switches did are on by default, so an
// install that upgrades keeps them.
func TestModules_Defaults(t *testing.T) {
	d := DefaultModules()
	if !d.Maestro || !d.Forum {
		t.Fatalf("defaults = %+v, want Maestro and Forum on", d)
	}
	var none *Modules
	for _, id := range []string{ModuleMaestro, ModuleForum} {
		if !none.Enabled(id) {
			t.Errorf("nil Modules: %s is off, want its default (on)", id)
		}
		if !IsModule(id) {
			t.Errorf("IsModule(%q) = false", id)
		}
	}
	if none.Enabled("nosuch") || IsModule("nosuch") || IsModule("fusion") {
		t.Error("an id that names no module is reported as one")
	}
	if got := none.Resolved(); got != d {
		t.Errorf("nil Resolved = %+v, want %+v", got, d)
	}
}

// On and off both read back, a nil receiver starts from the defaults, and an
// unknown id is refused.
func TestModules_WithAndEnabled(t *testing.T) {
	var none *Modules
	off, err := none.With(ModuleForum, false)
	if err != nil {
		t.Fatal(err)
	}
	if off.Enabled(ModuleForum) || !off.Enabled(ModuleMaestro) {
		t.Fatalf("after forum off: %+v", off)
	}
	on, err := off.With(ModuleForum, true)
	if err != nil {
		t.Fatal(err)
	}
	if !on.Enabled(ModuleForum) {
		t.Fatalf("after forum on again: %+v", on)
	}
	if off.Enabled(ModuleForum) {
		t.Error("With changed its receiver")
	}
	if _, err := none.With("nosuch", true); err == nil {
		t.Error("With accepted an unknown module")
	}
}

// A block that names only some modules leaves the others at their defaults;
// off is written out, so it survives a save and a load; unknown keys are
// ignored.
func TestModules_JSON(t *testing.T) {
	var m Modules
	if err := json.Unmarshal([]byte(`{"forum": false, "later": true}`), &m); err != nil {
		t.Fatal(err)
	}
	if !m.Maestro || m.Forum {
		t.Fatalf("partial block = %+v, want maestro on (default), forum off", m)
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"maestro":true,"forum":false}` {
		t.Fatalf("marshal = %s", data)
	}
	var back Modules
	if err := json.Unmarshal(data, &back); err != nil || back != m {
		t.Fatalf("round trip = %+v, %v", back, err)
	}
	// Decoding into a value that already has switches set does not keep them.
	stale := Modules{Maestro: false, Forum: false}
	if err := json.Unmarshal([]byte(`{}`), &stale); err != nil || stale != DefaultModules() {
		t.Fatalf("empty block over a set value = %+v, %v", stale, err)
	}
	if err := json.Unmarshal([]byte(`{"forum": "yes"}`), &m); err == nil {
		t.Error("a non-boolean switch was accepted")
	}
}
