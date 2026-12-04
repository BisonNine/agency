/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package web

import (
	"go.bison9.com/agent/toolkit"
	"go.bison9.com/agent/toolspec"

	"go.bison9.com/agency/config"
)

// GlobalProvider exposes the web tools through the transport-neutral global
// layer with BARE names ("search", "fetch"). The aggregator mounts it under the
// "web" namespace, so the published names are "web_search" / "web_fetch". It
// reuses the existing WebSearchTool / WebFetchTool logic and converts the result
// at the boundary, so behaviour is unchanged.
var GlobalProvider globalWebProvider

type globalWebProvider struct{}

// Namespace/Description/Available satisfy toolspec.HostMeta.
func (globalWebProvider) Namespace() string   { return "web" }
func (globalWebProvider) Description() string { return "Web search and fetch operations" }

func (globalWebProvider) Available(cfg any) (bool, string) {
	return true, ""
}

func (globalWebProvider) RegisterTools(deps toolspec.Deps) []toolspec.ToolDefinition {
	// Construct the real tool instances only when real config is present.
	// Enumeration (Describe) passes a zero Deps; handlers are never called then,
	// so leaving the instances nil is safe. Static metadata below is derived from
	// zero-value instances, whose Description()/Parameters() return static literals.
	var search *WebSearchTool
	var fetch *WebFetchTool

	var c *config.Config
	if v, ok := deps.Cfg.(*config.Config); ok {
		c = v
	}

	if c != nil {
		if s, err := NewWebSearchTool(WebSearchToolOptions{
			BraveAPIKeys:         config.MergeAPIKeys(c.Tools.Web.Brave.APIKey, c.Tools.Web.Brave.APIKeys),
			BraveMaxResults:      c.Tools.Web.Brave.MaxResults,
			BraveEnabled:         c.Tools.Web.Brave.Enabled,
			TavilyAPIKeys:        config.MergeAPIKeys(c.Tools.Web.Tavily.APIKey, c.Tools.Web.Tavily.APIKeys),
			TavilyBaseURL:        c.Tools.Web.Tavily.BaseURL,
			TavilyMaxResults:     c.Tools.Web.Tavily.MaxResults,
			TavilyEnabled:        c.Tools.Web.Tavily.Enabled,
			DuckDuckGoMaxResults: c.Tools.Web.DuckDuckGo.MaxResults,
			DuckDuckGoEnabled:    c.Tools.Web.DuckDuckGo.Enabled,
			PerplexityAPIKeys: config.MergeAPIKeys(
				c.Tools.Web.Perplexity.APIKey,
				c.Tools.Web.Perplexity.APIKeys,
			),
			PerplexityMaxResults: c.Tools.Web.Perplexity.MaxResults,
			PerplexityEnabled:    c.Tools.Web.Perplexity.Enabled,
			SearXNGBaseURL:       c.Tools.Web.SearXNG.BaseURL,
			SearXNGMaxResults:    c.Tools.Web.SearXNG.MaxResults,
			SearXNGEnabled:       c.Tools.Web.SearXNG.Enabled,
			GLMSearchAPIKey:      c.Tools.Web.GLMSearch.APIKey,
			GLMSearchBaseURL:     c.Tools.Web.GLMSearch.BaseURL,
			GLMSearchEngine:      c.Tools.Web.GLMSearch.SearchEngine,
			GLMSearchMaxResults:  c.Tools.Web.GLMSearch.MaxResults,
			GLMSearchEnabled:     c.Tools.Web.GLMSearch.Enabled,
			Proxy:                c.Tools.Web.Proxy,
		}); err == nil {
			search = s
		}
		if f, err := NewWebFetchToolWithProxy(50000, c.Tools.Web.Proxy, c.Tools.Web.FetchLimitBytes); err == nil {
			fetch = f
		}
	}

	return []toolspec.ToolDefinition{
		{
			Name:         "search",
			Description:  (&WebSearchTool{}).Description(),
			RawSchema:    (&WebSearchTool{}).Parameters(),
			Category:     "web",
			DefaultAllow: new(true),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				// search is nil when no web-search provider is configured/enabled.
				// The tool is still advertised, so guard here and report it to the
				// model rather than dereferencing a nil receiver (which segfaults).
				if search == nil {
					return toolkit.ResultToSpec(toolkit.ErrorResult(
						"web search is not configured on this server (no search provider is enabled)")), nil
				}
				return toolkit.ResultToSpec(search.Execute(call.Ctx, call.Args)), nil
			},
		},
		{
			Name:         "fetch",
			Description:  (&WebFetchTool{}).Description(),
			RawSchema:    (&WebFetchTool{}).Parameters(),
			Category:     "web",
			DefaultAllow: new(true),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				if fetch == nil {
					return toolkit.ResultToSpec(toolkit.ErrorResult(
						"web fetch is not configured on this server")), nil
				}
				return toolkit.ResultToSpec(fetch.Execute(call.Ctx, call.Args)), nil
			},
		},
	}
}
