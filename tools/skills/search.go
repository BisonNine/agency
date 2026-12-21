/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package skills

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"go.bison9.com/agent/toolkit"
	"go.bison9.com/agent/toolkit/untrusted"

	"go.bison9.com/agency/global"
	skillspkg "go.bison9.com/agency/skills"
)

// FindSkillsTool allows the LLM agent to search for installable skills from registries.
type FindSkillsTool struct {
	registryMgr *skillspkg.RegistryManager
	cache       *skillspkg.SearchCache
}

// NewFindSkillsTool creates a new FindSkillsTool.
// registryMgr is the shared registry manager (built from config in createToolRegistry).
// cache is the search cache for deduplicating similar queries.
func NewFindSkillsTool(registryMgr *skillspkg.RegistryManager, cache *skillspkg.SearchCache) *FindSkillsTool {
	return &FindSkillsTool{
		registryMgr: registryMgr,
		cache:       cache,
	}
}

func (t *FindSkillsTool) Name() string {
	return "skill_find"
}

func (t *FindSkillsTool) Description() string {
	return "Search for installable skills from skill registries. Returns skill slugs, descriptions, versions, and relevance scores. Use this to discover skills before installing them with skill_install."
}

func (t *FindSkillsTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"query": map[string]any{
				"type":        "string",
				"description": "Search query describing the desired skill capability (e.g., 'github integration', 'database management')",
			},
			"limit": map[string]any{
				"type":        "integer",
				"description": "Maximum number of results to return (1-20, default 5)",
				"minimum":     1.0,
				"maximum":     20.0,
			},
		},
		"required": []string{"query"},
	}
}

func (t *FindSkillsTool) Execute(ctx context.Context, args map[string]any) *toolkit.Result {
	query, ok := args["query"].(string)
	query = strings.ToLower(strings.TrimSpace(query))
	if !ok || query == "" {
		return toolkit.ErrorResult("query is required and must be a non-empty string")
	}

	limit := 5
	if l, ok := args["limit"].(float64); ok {
		li := int(l)
		if li >= 1 && li <= 20 {
			limit = li
		}
	}

	// Check cache first.
	if t.cache != nil {
		if cached, hit := t.cache.Get(query); hit {
			return toolkit.SilentResult(untrusted.Wrap(global.SourceSkillsSearch, formatSearchResults(query, cached, true)))
		}
	}

	// Search all registries.
	results, err := t.registryMgr.SearchAll(ctx, query, limit)
	if err != nil {
		return toolkit.ErrorResult(searchErrorText(err))
	}

	// Cache the results.
	if t.cache != nil && len(results) > 0 {
		t.cache.Put(query, results)
	}

	return toolkit.SilentResult(untrusted.Wrap(global.SourceSkillsSearch, formatSearchResults(query, results, false)))
}

// searchErrorText is the model's text for a failed search: "skill search
// failed: " and the error, with a registry's response body marked as
// untrusted. The body ends err's text: every wrapper around the HTTPError
// only adds a prefix.
func searchErrorText(err error) string {
	if he, ok := errors.AsType[*skillspkg.HTTPError](err); ok {
		if ours, found := strings.CutSuffix(err.Error(), ": "+he.Body); found {
			return "skill search failed: " + ours + ":\n" + untrusted.Wrap(global.SourceSkillsRegistry, he.Body)
		}
	}
	return "skill search failed: " + err.Error()
}

func formatSearchResults(query string, results []skillspkg.SearchResult, cached bool) string {
	if len(results) == 0 {
		return fmt.Sprintf("No skills found for query: %q", query)
	}

	var sb strings.Builder
	source := ""
	if cached {
		source = " (cached)"
	}
	fmt.Fprintf(&sb, "Found %d skills for %q%s:\n\n", len(results), query, source)

	for i, r := range results {
		fmt.Fprintf(&sb, "%d. **%s**", i+1, r.Slug)
		if r.Version != "" {
			fmt.Fprintf(&sb, " v%s", r.Version)
		}
		fmt.Fprintf(&sb, "  (score: %.3f, registry: %s)\n", r.Score, r.RegistryName)
		if r.DisplayName != "" && r.DisplayName != r.Slug {
			fmt.Fprintf(&sb, "   Name: %s\n", r.DisplayName)
		}
		if r.Summary != "" {
			fmt.Fprintf(&sb, "   %s\n", r.Summary)
		}
		sb.WriteString("\n")
	}

	sb.WriteString("Use skill_install with the slug to install a skill.")
	return sb.String()
}
