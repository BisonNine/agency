/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package classifier

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.bison9.com/agency/internal/dotpath"
)

// decodeDefinition parses a definition strictly: it must be one JSON object
// and every key must be known.
func decodeDefinition(raw []byte) (*Definition, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, &ValidationError{Issues: []string{"The definition must be a JSON object."}}
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var def Definition
	if err := dec.Decode(&def); err != nil {
		return nil, &ValidationError{Issues: []string{"The definition is not valid: " + strings.TrimPrefix(err.Error(), "json: ") + "."}}
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, &ValidationError{Issues: []string{"The definition must be one JSON object, with nothing after it."}}
	}
	return &def, nil
}

// ToolPrefix starts the name of every classifier tool as the host mounts
// them (classifier_list, classifier_update, ...).
const ToolPrefix = "classifier_"

// IsClassifierTool reports whether tool is one of the classifier tools,
// which a classifier may not call: not as its source, fetch or any action.
func IsClassifierTool(tool string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(tool)), ToolPrefix)
}

// ClassifierToolRefusal is the sentence refusing a classifier tool where a
// classifier names one. field is where the definition names it (source,
// fetch, actions.<category>); "" when it is not known.
func ClassifierToolRefusal(tool, field string) string {
	if field == "" {
		return tool + " can't be used by a classifier."
	}
	return tool + " can't be used by a classifier (" + field + ")."
}

// idRuleText is the id rule for messages.
const idRuleText = "letters, digits, - and _, starting with a letter or digit, at most 64 characters"

// ValidateStatic checks a definition on its own and against the install's
// maximums and minimum interval c (a zero value is no limit). It returns a *ValidationError
// with one sentence per issue, naming the key (and the maximum), or nil.
func ValidateStatic(def *Definition, c Ceilings) error {
	var issues []string
	add := func(format string, a ...any) { issues = append(issues, fmt.Sprintf(format, a...)) }
	over := func(key string, got, limit int, unit string) {
		if limit > 0 && got > limit {
			add("%s is %d%s; this install allows %d.", key, got, unit, limit)
		}
	}
	nonNegative := func(key string, v int) bool {
		if v < 0 {
			add("%s must be 0 (the default) or more.", key)
			return false
		}
		return true
	}

	switch {
	case strings.TrimSpace(def.ID) == "":
		add("id is required.")
	case !ValidID(def.ID):
		add("id %q must use only %s.", def.ID, idRuleText)
	}
	if def.Trigger.EverySeconds <= 0 {
		add("trigger.every_seconds must be 1 or more.")
	} else if c.MinEverySeconds > 0 && def.Trigger.EverySeconds < c.MinEverySeconds {
		add("trigger.every_seconds is %d seconds; this install allows at least %d.", def.Trigger.EverySeconds, c.MinEverySeconds)
	}

	// Source.
	if strings.TrimSpace(def.Source.Tool) == "" {
		add("source.tool is required.")
	} else if IsClassifierTool(def.Source.Tool) {
		add("%s", ClassifierToolRefusal(def.Source.Tool, "source"))
	}
	if strings.TrimSpace(def.Source.ID) == "" {
		add("source.id is required.")
	} else if !validPath(def.Source.ID) {
		add("source.id %q is not a dot-path.", def.Source.ID)
	}
	if def.Source.Items != "" && !validPath(def.Source.Items) {
		add("source.items %q is not a dot-path.", def.Source.Items)
	}
	issues = append(issues, checkPlaceholders(def.Source.Args, "source.args", nil, nil)...)
	issues = append(issues, checkPaging(def.Source, c)...)

	// Fetch.
	var fields map[string]string
	if f := def.Fetch; f != nil {
		fields = f.Fields
		if strings.TrimSpace(f.Tool) == "" {
			add("fetch.tool is required.")
		} else if IsClassifierTool(f.Tool) {
			add("%s", ClassifierToolRefusal(f.Tool, "fetch"))
		}
		if len(f.Fields) == 0 {
			add("fetch.fields needs at least one field.")
		}
		for _, name := range sortedKeys(f.Fields) {
			if !ValidID(name) {
				add("fetch.fields name %q must use only %s.", name, idRuleText)
			}
			if !validPath(f.Fields[name]) {
				add("fetch.fields.%s: %q is not a dot-path.", name, f.Fields[name])
			}
		}
		seen := map[string]bool{}
		for _, name := range f.HTML {
			if _, ok := f.Fields[name]; !ok {
				add("fetch.html names %q, which is not a key of fetch.fields.", name)
			}
			if seen[name] {
				add("fetch.html names %q twice.", name)
			}
			seen[name] = true
		}
		if nonNegative("fetch.max_chars", f.MaxChars) {
			over("fetch.max_chars", f.MaxChars, c.MaxItemChars, " characters")
		}
		issues = append(issues, checkPlaceholders(f.Args, "fetch.args", []string{placeholderItem}, nil)...)
	}

	// Classify.
	markdown := def.Classify.InstructionsFile != "" || def.Classify.InstructionsDir != ""
	if strings.TrimSpace(def.Classify.Instructions) == "" && !markdown {
		add("classify.instructions is required unless classify.instructions_file or classify.instructions_dir is set.")
	}
	issues = append(issues, checkInstructionsPaths(def.Classify)...)
	if c.MaxRules > 0 && len(def.Classify.Rules) > c.MaxRules {
		add("classify.rules has %d rules; this install allows %d.", len(def.Classify.Rules), c.MaxRules)
	}
	promptChars := utf8.RuneCountInString(def.Classify.Instructions)
	for i, r := range def.Classify.Rules {
		if strings.TrimSpace(r) == "" {
			add("classify.rules[%d] is empty.", i)
		}
		promptChars += utf8.RuneCountInString(r)
	}
	if c.MaxPromptChars > 0 && promptChars > c.MaxPromptChars {
		add("classify.instructions and classify.rules have %d characters together; this install allows %d.", promptChars, c.MaxPromptChars)
	}
	if len(def.Classify.Categories) == 0 {
		add("classify.categories needs at least one category.")
	}
	names := map[string]bool{}
	for i, cat := range def.Classify.Categories {
		switch {
		case !ValidID(cat.Name):
			add("classify.categories[%d].name %q must use only %s.", i, cat.Name, idRuleText)
		case equalFoldASCII(cat.Name, Unclassified):
			add("classify.categories[%d].name %q is reserved.", i, cat.Name)
		case names[NormalizeID(cat.Name)]:
			add("classify.categories[%d].name %q is used twice.", i, cat.Name)
		}
		names[NormalizeID(cat.Name)] = true
	}

	// Actions.
	for _, name := range sortedKeys(def.Actions) {
		a := def.Actions[name]
		if _, ok := def.categoryNamed(name); !ok || name != categoryName(def, name) {
			add("actions.%s names no category.", name)
		}
		if strings.TrimSpace(a.Tool) == "" {
			add("actions.%s.tool is required.", name)
		} else if IsClassifierTool(a.Tool) {
			add("%s", ClassifierToolRefusal(a.Tool, "actions."+name))
		}
		issues = append(issues, checkPlaceholders(a.Args, "actions."+name+".args",
			[]string{placeholderItem, placeholderFetched, placeholderCategory}, fields)...)
	}

	// Limits, retention, report.
	if nonNegative("limits.items_per_run", def.Limits.ItemsPerRun) {
		over("limits.items_per_run", def.Limits.ItemsPerRun, c.MaxItemsPerRun, "")
	}
	if nonNegative("limits.parallel", def.Limits.Parallel) {
		over("limits.parallel", def.Limits.Parallel, c.MaxParallel, "")
	}
	nonNegative("limits.stop_after_failures", def.Limits.StopAfterFailures)
	nonNegative("limits.max_attempts", def.Limits.MaxAttempts)
	if nonNegative("activity_hours", def.ActivityHours) {
		over("activity_hours", def.ActivityHours, c.MaxActivityHours, " hours")
	}
	if def.Report.Summary != "" && !slices.Contains(summaryValues, def.Report.Summary) {
		add("report.summary must be %s.", strings.Join(quoteAll(summaryValues), ", "))
	}

	if len(issues) == 0 {
		return nil
	}
	return &ValidationError{Issues: issues}
}

// categoryName is the exact name of the category matching name ignoring
// case, or "".
func categoryName(def *Definition, name string) string {
	c, _ := def.categoryNamed(name)
	return c.Name
}

// grantIssue is a tool the definition names that the agent cannot use, in
// its role: the source, the fetch, or the action of categories.
type grantIssue struct {
	role       string
	categories []string // an action's categories, in name order
	tool       string
	err        error // the host's refusal, naming the tool
}

// String is the issue as one sentence: "action for category urgent: tool
// mail_move is not available to agent alice."
func (g grantIssue) String() string {
	label := g.role
	switch len(g.categories) {
	case 0:
	case 1:
		label = roleLabel(g.role, g.categories[0])
	default:
		label += " for categories " + strings.Join(g.categories, ", ")
	}
	return label + ": " + strings.TrimSuffix(g.err.Error(), ".") + "."
}

// missingGrants checks that agentID has every tool the definition names
// (design 6.1c), each tool asked once, and returns the ones it lacks in
// order: the source, the fetch, then the actions by tool in category order.
func missingGrants(def *Definition, agentID string, tools ToolRunner) []grantIssue {
	checked := map[string]error{}
	has := func(tool string) error {
		err, ok := checked[tool]
		if !ok {
			err = tools.Has(agentID, tool)
			checked[tool] = err
		}
		return err
	}
	var out []grantIssue
	if t := def.Source.Tool; t != "" {
		if err := has(t); err != nil {
			out = append(out, grantIssue{role: roleSource, tool: t, err: err})
		}
	}
	if def.Fetch != nil && def.Fetch.Tool != "" {
		if err := has(def.Fetch.Tool); err != nil {
			out = append(out, grantIssue{role: roleFetch, tool: def.Fetch.Tool, err: err})
		}
	}
	byTool := map[string]int{} // index in out of an action tool's issue
	for _, name := range sortedKeys(def.Actions) {
		t := def.Actions[name].Tool
		if t == "" {
			continue
		}
		err := has(t)
		if err == nil {
			continue
		}
		if i, ok := byTool[t]; ok {
			out[i].categories = append(out[i].categories, name)
			continue
		}
		byTool[t] = len(out)
		out = append(out, grantIssue{role: roleAction, categories: []string{name}, tool: t, err: err})
	}
	return out
}

// grantsError is the refusal of the issues, one sentence each; nil for none.
func grantsError(issues []grantIssue) error {
	if len(issues) == 0 {
		return nil
	}
	ve := &ValidationError{}
	for _, g := range issues {
		ve.Issues = append(ve.Issues, g.String())
	}
	return ve
}

// validateGrants checks that agentID has every tool the definition names;
// the issues name the role and the tool.
func validateGrants(def *Definition, agentID string, tools ToolRunner) error {
	return grantsError(missingGrants(def, agentID, tools))
}

// listedItem is one element of the source's list with its id.
type listedItem struct {
	index int
	id    string
	value any
}

// sourcePage is one call of the source tool: its decoded result and its
// elements with their ids, in source order.
type sourcePage struct {
	result any
	items  []listedItem
}

// callSource calls the source tool as agentID with args and returns the
// page. It fails when the result is not JSON, when source.items is not a
// list, or when an element's source.id resolves to nothing (naming the
// element's index).
func callSource(ctx context.Context, def *Definition, agentID string, tools ToolRunner, args map[string]any) (sourcePage, error) {
	ctx = withDefinition(ctx, def)
	result, err := tools.Call(ctx, agentID, def.Source.Tool, args)
	if err != nil {
		return sourcePage{}, &toolError{role: roleSource, tool: def.Source.Tool, err: err}
	}
	decoded, err := decodeJSON(result)
	if err != nil {
		return sourcePage{}, &notJSONError{role: roleSource, tool: def.Source.Tool, parseErr: err, result: result}
	}
	list, ok := dotpath.Get(decoded, def.Source.Items).([]any)
	if !ok {
		where := "its result"
		if def.Source.Items != "" {
			where = "source.items " + strconv.Quote(def.Source.Items)
		}
		return sourcePage{}, fmt.Errorf("source %s returned no list at %s", def.Source.Tool, where)
	}
	items := make([]listedItem, 0, len(list))
	for i, el := range list {
		id, ok := itemID(dotpath.Get(el, def.Source.ID))
		if !ok {
			return sourcePage{}, fmt.Errorf("source.id %q resolves to nothing in element %d of the source's list", def.Source.ID, i)
		}
		items = append(items, listedItem{index: i, id: id, value: el})
	}
	return sourcePage{result: decoded, items: items}, nil
}

// itemID turns a selected id into its string: a non-empty string or a
// number (its exact digits).
func itemID(v any) (string, bool) {
	switch id := v.(type) {
	case string:
		if strings.TrimSpace(id) == "" {
			return "", false
		}
		return id, true
	case json.Number:
		return id.String(), true
	default:
		return "", false
	}
}

// decodeJSON decodes a tool result keeping numbers exact (json.Number).
func decodeJSON(s string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data")
	}
	return v, nil
}

// plainArgs is a definition's static arguments as passed to a tool (a copy,
// so a tool cannot change the definition).
func plainArgs(args map[string]any) map[string]any {
	out := make(map[string]any, len(args))
	for k, v := range args {
		out[k] = plainJSON(v)
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func quoteAll(list []string) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = strconv.Quote(s)
	}
	return out
}
