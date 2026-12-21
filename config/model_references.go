/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package config

import (
	"fmt"
	"slices"
)

// modelRef is one place a model alias is referenced from. Exactly one of
// slice and scalar is set.
type modelRef struct {
	where  string    // human label, e.g. `agents.list[alice].models`
	agent  string    // the agent's DisplayName for a per-agent site, empty otherwise
	slice  *[]string // set for list sites
	scalar *string   // set for scalar sites
	own    bool      // the agent's own model list (agents.list[x].models)
	role   string    // what a model at the site is, for messages ("a vision model")
}

// DanglingModelReference is one reference to a model that does not exist: the
// labelled site it lives at, the alias it names and, for a per-agent site, the
// agent's DisplayName (what the alert names it by).
type DanglingModelReference struct {
	Site  string
	Alias string
	Agent string
}

// modelRefSites visits every site that references a model alias exactly once,
// so rename, remove and validate cannot drift apart. Pointers are into c.
func (c *Config) modelRefSites() []modelRef {
	d := &c.Agents.Defaults
	sites := []modelRef{
		{where: "agents.defaults.models", slice: &d.Models, role: "a default model"},
		{where: "summarization.models", slice: &c.Summarization.Models, role: "a summarization model"},
	}
	for _, use := range TaskUses {
		for _, name := range taskModelFields(&c.TaskModels, use) {
			sites = append(sites, modelRef{where: "task_models." + string(use) + "[" + *name + "]", scalar: name, role: "a task model"})
		}
	}
	// A reply_audio model given by its id names no model_name: it follows
	// the model through a rename by itself, so it is no site.
	if ra := c.Channels.Device.ReplyAudio; ra != nil {
		if _, byID := c.ModelNameByID(ra.Model); !byID {
			sites = append(sites, modelRef{where: replyAudioModelSite, scalar: &ra.Model, role: "a text-to-speech model"})
		}
	}
	for i := range c.Agents.List {
		a := &c.Agents.List[i]
		sites = append(sites,
			modelRef{where: fmt.Sprintf("agents.list[%s].models", a.ID), agent: a.DisplayName(), slice: &a.Models, own: true},
			modelRef{where: fmt.Sprintf("agents.list[%s].summarization_models", a.ID), agent: a.DisplayName(), slice: &a.SummarizationModels, role: "a summarization model"},
		)
		if a.Subagents != nil {
			sites = append(sites, modelRef{where: fmt.Sprintf("agents.list[%s].subagents.models", a.ID), agent: a.DisplayName(), slice: &a.Subagents.Models, role: "a worker model"})
		}
		if a.Classifiers != nil {
			sites = append(sites, modelRef{where: fmt.Sprintf("agents.list[%s].classifiers.model", a.ID), agent: a.DisplayName(), scalar: &a.Classifiers.Model, role: "a classifier model"})
		}
	}
	return sites
}

// values returns the aliases held at the site, empty entries included.
func (r modelRef) values() []string {
	if r.slice != nil {
		return *r.slice
	}
	return []string{*r.scalar}
}

// ModelReferences returns the labelled sites that reference alias.
func (c *Config) ModelReferences(alias string) []string {
	var refs []string
	for _, site := range c.modelRefSites() {
		if slices.Contains(site.values(), alias) {
			refs = append(refs, site.where)
		}
	}
	return refs
}

// modelNameSets reports which aliases exist in Models and which have at least
// one enabled entry. An older config may still repeat an alias, so "exists"
// means at least one entry with that model_name.
func (c *Config) modelNameSets() (exists, enabled map[string]bool) {
	exists = make(map[string]bool, len(c.Models))
	enabled = make(map[string]bool, len(c.Models))
	for i := range c.Models {
		exists[c.Models[i].ModelName] = true
		if c.Models[i].Enabled {
			enabled[c.Models[i].ModelName] = true
		}
	}
	return exists, enabled
}

// ValidateModelReferences reports every reference to an alias that is not an
// enabled model. Missing aliases are returned as errors; references to a model
// that exists but is disabled are returned separately as warnings. Empty
// entries are skipped (the resolver skips them too).
func (c *Config) ValidateModelReferences() (errs []error, warnings []string) {
	exists, enabled := c.modelNameSets()
	for _, site := range c.modelRefSites() {
		for _, v := range site.values() {
			switch {
			case v == "":
			case !exists[v]:
				errs = append(errs, fmt.Errorf("%s: model %q does not exist", site.where, v))
			case !enabled[v]:
				warnings = append(warnings, fmt.Sprintf("%s: model %q is disabled", site.where, v))
			}
		}
	}
	return errs, warnings
}

// PruneDanglingModelReferences removes every reference to an alias that does
// not exist in Models (disabled models are left alone) and returns what it
// removed. Scalars are blanked; list entries are deleted, not blanked. It
// mutates the in-memory config only — it never writes to disk.
func (c *Config) PruneDanglingModelReferences() []DanglingModelReference {
	exists, _ := c.modelNameSets()
	var removed []DanglingModelReference
	for _, site := range c.modelRefSites() {
		if site.scalar != nil {
			if v := *site.scalar; v != "" && !exists[v] {
				removed = append(removed, DanglingModelReference{Site: site.where, Alias: v, Agent: site.agent})
				*site.scalar = ""
			}
			continue
		}
		kept := (*site.slice)[:0]
		for _, v := range *site.slice {
			if v != "" && !exists[v] {
				removed = append(removed, DanglingModelReference{Site: site.where, Alias: v, Agent: site.agent})
				continue
			}
			kept = append(kept, v)
		}
		*site.slice = kept
	}
	c.dropBlankTaskModels()
	return removed
}

// danglingModelReferences returns every reference to an alias that does not
// exist in Models, without changing c. Empty entries are skipped.
func (c *Config) danglingModelReferences() []DanglingModelReference {
	exists, _ := c.modelNameSets()
	var out []DanglingModelReference
	for _, site := range c.modelRefSites() {
		for _, v := range site.values() {
			if v != "" && !exists[v] {
				out = append(out, DanglingModelReference{Site: site.where, Alias: v, Agent: site.agent})
			}
		}
	}
	return out
}

// newDanglingModelReferences returns the missing-model references in next
// that before does not already have (same site, same alias), as errors in the
// form ValidateModelReferences uses. A reference that was already dangling is
// not reported, so a save that leaves an old one alone is not blocked by it.
func newDanglingModelReferences(before, next *Config) []error {
	return newProblems(before.danglingModelReferences(), next.danglingModelReferences(),
		func(ref DanglingModelReference) DanglingModelReference { return ref },
		func(ref DanglingModelReference) error {
			return fmt.Errorf("%s: model %q does not exist", ref.Site, ref.Alias)
		})
}
