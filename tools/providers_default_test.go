/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package tools

import (
	"slices"
	"testing"

	"go.bison9.com/agent/toolkit"

	"go.bison9.com/agency/config"
)

type defaultEnabledTestProvider struct{ descs []ToolDescriptor }

func (p defaultEnabledTestProvider) Namespace() string                       { return "ztest_defaulton" }
func (p defaultEnabledTestProvider) Description() string                     { return "" }
func (p defaultEnabledTestProvider) Category() string                        { return "test" }
func (p defaultEnabledTestProvider) ConfigKey() string                       { return "ztest" }
func (p defaultEnabledTestProvider) Available(*config.Config) (bool, string) { return true, "" }
func (p defaultEnabledTestProvider) Build(ToolDeps) []toolkit.Tool           { return nil }
func (p defaultEnabledTestProvider) Describe() []ToolDescriptor              { return p.descs }

// TestDefaultEnabledToolNames verifies the single source of truth for
// "tools on by default": only DefaultEnabled descriptors are returned, across
// registered providers and the static descriptors.
func TestDefaultEnabledToolNames(t *testing.T) {
	RegisterProvider(defaultEnabledTestProvider{descs: []ToolDescriptor{
		{Name: "ztest_on", DefaultEnabled: true},
		{Name: "ztest_off", DefaultEnabled: false},
	}})

	names := DefaultEnabledToolNames()
	has := func(n string) bool {
		return slices.Contains(names, n)
	}

	if !has("ztest_on") {
		t.Error("DefaultEnabled provider tool ztest_on missing from result")
	}
	if has("ztest_off") {
		t.Error("DefaultEnabled=false tool ztest_off must not be included")
	}
	// find_tools_* are intentionally NOT default-enabled (only useful when MCP
	// tool discovery is on), so they must be absent from the baseline set.
	if has("find_tools_regex") {
		t.Error("find_tools_regex is not DefaultEnabled and must not be in the baseline")
	}
	if has("find_tools_bm25") {
		t.Error("find_tools_bm25 is not DefaultEnabled and must not be in the baseline")
	}
}
