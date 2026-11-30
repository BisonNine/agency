/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package agent

import (
	"strings"
	"testing"

	"go.bison9.com/agent/ctxengine"
)

func TestSummarizeEvictions(t *testing.T) {
	t.Run("single resource collapses to one line with count", func(t *testing.T) {
		ev := make([]ctxengine.EvictionEvent, 0, 8)
		for range 8 {
			ev = append(ev, ctxengine.EvictionEvent{Tool: "file_read_bytes", Resource: "files/novels/outline.md", Bytes: 65692, Reason: "superseded"})
		}
		got := summarizeEvictions(ev)
		want := "🧹 Context evicted 8 read(s) 513 KB — outline.md ×8"
		if got != want {
			t.Fatalf("got %q\nwant %q", got, want)
		}
	})

	t.Run("multiple resources ordered by count", func(t *testing.T) {
		ev := []ctxengine.EvictionEvent{
			{Resource: "a.md", Bytes: 100},
			{Resource: "b.md", Bytes: 100},
			{Resource: "a.md", Bytes: 100},
		}
		got := summarizeEvictions(ev)
		if !strings.Contains(got, "a.md ×2") || !strings.Contains(got, "b.md ×1") {
			t.Fatalf("missing per-resource counts: %q", got)
		}
		if !strings.HasPrefix(got, "🧹 Context evicted 3 read(s) 300 B") {
			t.Fatalf("bad header/bytes: %q", got)
		}
	})

	t.Run("caps to top resources with +N more", func(t *testing.T) {
		ev := []ctxengine.EvictionEvent{
			{Resource: "a", Bytes: 1},
			{Resource: "b", Bytes: 1},
			{Resource: "c", Bytes: 1},
			{Resource: "d", Bytes: 1},
			{Resource: "e", Bytes: 1},
		}
		got := summarizeEvictions(ev)
		if !strings.Contains(got, "+2 more") {
			t.Fatalf("expected '+2 more' for 5 distinct resources: %q", got)
		}
	})
}
