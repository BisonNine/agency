/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agent

import (
	"strings"
	"testing"
)

func TestToolActivitySummary(t *testing.T) {
	cases := []struct {
		desc    string
		tool    string
		args    map[string]any
		want    string // exact expected breadcrumb
		notWant string // must NOT appear (privacy)
	}{
		{
			desc: "read line range uses the real tool name",
			tool: "file_read_lines",
			args: map[string]any{"path": "files/novels/natalie1/outline.md", "start_line": 1.0, "line_count": 250.0},
			want: "🔧 `file_read_lines` 1–250 `outline.md`",
		},
		{
			desc: "read no count shows full default range",
			tool: "file_read_lines",
			args: map[string]any{"path": "outline.md", "start_line": 1214.0},
			want: "🔧 `file_read_lines` 1214–1463 `outline.md`",
		},
		{
			desc: "read bytes",
			tool: "file_read_bytes",
			args: map[string]any{"path": "outline.md", "offset": 4096.0},
			want: "🔧 `file_read_bytes` `outline.md`",
		},
		{
			desc:    "edit lines hides replacement text",
			tool:    "file_edit_lines",
			args:    map[string]any{"path": "outline.md", "start": 10.0, "end": 12.0, "replace": "SECRET NEW PROSE"},
			want:    "🔧 `file_edit_lines` 10–12 `outline.md`",
			notWant: "SECRET",
		},
		{
			desc:    "file_edit hides old/new text",
			tool:    "file_edit",
			args:    map[string]any{"path": "a.md", "old_text": "secret old", "new_text": "secret new"},
			want:    "🔧 `file_edit` `a.md`",
			notWant: "secret",
		},
		{
			desc:    "file_write hides content",
			tool:    "file_write",
			args:    map[string]any{"path": "b.md", "content": "TOP SECRET BODY"},
			want:    "🔧 `file_write` `b.md`",
			notWant: "SECRET",
		},
		{
			desc: "file_mkdir shows the folder name",
			tool: "file_mkdir",
			args: map[string]any{"path": "files/projects/alice"},
			want: "🔧 `file_mkdir` `alice`",
		},
		{
			desc: "file_rmdir shows the folder name",
			tool: "file_rmdir",
			args: map[string]any{"path": "files/projects/bob", "sure": true, "recursive": true},
			want: "🔧 `file_rmdir` `bob`",
		},
		{
			desc:    "web_fetch shows host only",
			tool:    "web_fetch",
			args:    map[string]any{"url": "https://example.com/path?q=secretquery"},
			want:    "🔧 `web_fetch` `example.com`",
			notWant: "secretquery",
		},
		{
			desc: "file_list default path",
			tool: "file_list",
			args: map[string]any{},
			want: "🔧 `file_list` `.`",
		},
		{
			desc: "mcp namespace stripped",
			tool: "mcp__www__browser_click",
			args: nil,
			want: "🔧 `browser_click`",
		},
		{
			desc: "underscored tool name is backticked (not italicised by telegram)",
			tool: "mcp__agency__cogmem_memory_create",
			args: nil,
			want: "🔧 `cogmem_memory_create`",
		},
		{
			desc:    "secret-keyed arg is never shown",
			tool:    "some_unknown_tool",
			args:    map[string]any{"secret_arg": "leak me"},
			want:    "🔧 `some_unknown_tool`",
			notWant: "leak me",
		},
		{
			desc: "get_tool_details shows the target tool name",
			tool: "mcp__agency__get_tool_details",
			args: map[string]any{"name": "forecast_city_get"},
			want: "🔧 `get_tool_details` `forecast_city_get`",
		},
		{
			desc: "mcp tool shows short scalar args in key order",
			tool: "mcp__wx__forecast_city_hourly",
			args: map[string]any{"city": "Ottawa", "hours": 24.0},
			want: "🔧 `forecast_city_hourly` `Ottawa` `24`",
		},
		{
			desc:    "generic detail skips content and over-long args",
			tool:    "some_tool",
			args:    map[string]any{"city": "Ottawa", "content": "a body", "note": strings.Repeat("x", 60)},
			want:    "🔧 `some_tool` `Ottawa`",
			notWant: "body",
		},
	}

	for _, c := range cases {
		got := toolActivitySummary(c.tool, c.args)
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.desc, got, c.want)
		}
		if c.notWant != "" && strings.Contains(got, c.notWant) {
			t.Errorf("%s: breadcrumb leaked %q: %q", c.desc, c.notWant, got)
		}
	}
}

func TestToolActivitySummary_EmptyName(t *testing.T) {
	if got := toolActivitySummary("", nil); got != "" {
		t.Fatalf("empty name should yield empty summary, got %q", got)
	}
}
