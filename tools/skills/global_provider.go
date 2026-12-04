/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package skills

import (
	"time"

	"go.bison9.com/agent/toolkit"
	"go.bison9.com/agent/toolspec"

	"go.bison9.com/agency/config"
	skillspkg "go.bison9.com/agency/skills"
)

// GlobalProvider exposes the skill tools through the transport-neutral global
// layer with BARE names ("find", "install"). The aggregator mounts it under the
// "skill" namespace, so the published names are "skill_find" / "skill_install".
// It reuses the existing FindSkillsTool / InstallSkillTool logic and converts the
// result at the boundary, so behaviour is unchanged.
var GlobalProvider globalSkillProvider

type globalSkillProvider struct{}

// Namespace/Description/Available satisfy toolspec.HostMeta. Available gates the
// whole package on the skills registry being enabled (the old package-level
// gate); when false the host reports the tools as blocked.
func (globalSkillProvider) Namespace() string   { return "skill" }
func (globalSkillProvider) Description() string { return "Skill discovery and installation" }

func (globalSkillProvider) Available(cfg any) (bool, string) {
	c, ok := cfg.(*config.Config)
	if !ok || c == nil {
		return false, "requires_skills"
	}
	if !c.Tools.Skills.Registry.Enabled {
		return false, "requires_skills"
	}
	return true, ""
}

func (globalSkillProvider) RegisterTools(deps toolspec.Deps) []toolspec.ToolDefinition {
	// Construct the shared registry manager only when real config is present.
	// Enumeration (Describe) passes a zero Deps; handlers are never called then,
	// so leaving mgr/cache nil is safe.
	var mgr *skillspkg.RegistryManager
	var cache *skillspkg.SearchCache
	workspace := deps.Workspace
	if c, ok := deps.Cfg.(*config.Config); ok && c != nil {
		mgr = skillspkg.NewRegistryManagerFromConfig(skillspkg.RegistryConfig{
			MaxConcurrentSearches: c.Tools.Skills.MaxConcurrentSearches,
			ClawHub:               skillspkg.ClawHubConfig(c.Tools.Skills.Registries.ClawHub),
		})
		cache = skillspkg.NewSearchCache(
			c.Tools.Skills.SearchCache.MaxSize,
			time.Duration(c.Tools.Skills.SearchCache.TTLSeconds)*time.Second,
		)
	}

	find := NewFindSkillsTool(mgr, cache)
	install := NewInstallSkillTool(mgr, workspace)

	return []toolspec.ToolDefinition{
		{
			Name:        "find",
			Description: "Search for installable skills from skill registries. Returns skill slugs, descriptions, versions, and relevance scores. Use this to discover skills before installing them with skill_install.",
			Parameters: []toolspec.Parameter{
				{Name: "query", Type: "string", Required: true, Description: "Search query describing the desired skill capability (e.g., 'github integration', 'database management')"},
				{Name: "limit", Type: "integer", Description: "Maximum number of results to return (1-20, default 5)", Minimum: new(float64(1)), Maximum: new(float64(20))},
			},
			Category: "skills",
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				return toolkit.ResultToSpec(find.Execute(call.Ctx, call.Args)), nil
			},
		},
		{
			Name:        "install",
			Description: "Install a skill from a registry by slug. Downloads and extracts the skill into the workspace. Use skill_find first to discover available skills.",
			Parameters: []toolspec.Parameter{
				{Name: "slug", Type: "string", Required: true, Description: "The unique slug of the skill to install (e.g., 'github', 'docker-compose')"},
				{Name: "registry", Type: "string", Required: true, Description: "Registry to install from (required, e.g., 'clawhub')"},
				{Name: "version", Type: "string", Description: "Specific version to install (optional, defaults to latest)"},
				{Name: "force", Type: "boolean", Description: "Force reinstall if skill already exists (default false)"},
			},
			Category: "skills",
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				return toolkit.ResultToSpec(install.Execute(call.Ctx, call.Args)), nil
			},
		},
	}
}
