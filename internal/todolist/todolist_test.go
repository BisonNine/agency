/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package todolist

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	got, err := Parse([]any{
		map[string]any{"text": "  Read the handler  ", "status": "done"},
		map[string]any{"text": "Change it", "status": "In Progress"},
		map[string]any{"text": "Run the tests"},
		map[string]any{"text": "Report", "status": nil},
		map[string]any{"text": "Tidy", "status": "completed"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []Item{
		{"Read the handler", Done}, {"Change it", InProgress}, {"Run the tests", Pending}, {"Report", Pending}, {"Tidy", Done},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Parse = %+v, want %+v", got, want)
	}
	if got, err := Parse([]any{}); err != nil || len(got) != 0 {
		t.Fatalf("an empty list: %+v, %v", got, err)
	}

	tooMany := make([]any, MaxItems+1)
	for i := range tooMany {
		tooMany[i] = map[string]any{"text": "x"}
	}
	bad := []struct {
		name string
		raw  any
		want string
	}{
		{"not a list", "read the handler", "items must be a list"},
		{"too many", tooMany, "too many items: 51 (at most 50)"},
		{"not an object", []any{"read"}, "item 1 must be an object"},
		{"no text", []any{map[string]any{"text": "a"}, map[string]any{"status": "done"}}, "item 2 has no text"},
		{"blank text", []any{map[string]any{"text": "   "}}, "item 1 has no text"},
		{"text not a string", []any{map[string]any{"text": 7}}, "item 1 has no text"},
		{"too long", []any{map[string]any{"text": strings.Repeat("é", MaxTextRunes+1)}}, "item 1 is too long: 501 characters (at most 500)"},
		{"unknown status", []any{map[string]any{"text": "a", "status": "blocked"}}, "item 1: status must be pending, in_progress or done"},
		{"status not a string", []any{map[string]any{"text": "a", "status": true}}, "item 1: status must be"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse(tc.raw); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse error = %v, want one containing %q", err, tc.want)
			}
		})
	}
}

func TestRender(t *testing.T) {
	if got := Render(nil); got != "The task list is empty." {
		t.Fatalf("empty list renders as %q", got)
	}
	got := Render([]Item{{"Read the handler", Done}, {"Change it", InProgress}, {"Run the tests", Pending}})
	want := "Task list (1 of 3 done):\n1. [done] Read the handler\n2. [in progress] Change it\n3. [pending] Run the tests"
	if got != want {
		t.Fatalf("Render = %q, want %q", got, want)
	}
}

// A list is kept per session beside the session's archive, survives being
// read again, is replaced whole, and goes when it is emptied or removed.
func TestSaveLoadRemove(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sessions")
	const alice, bob = "agent:alice:slack:direct:U1", "agent:bob:slack:direct:U1"
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)

	if items, err := Load(dir, alice); err != nil || items != nil {
		t.Fatalf("no list yet: %+v, %v", items, err)
	}
	first := []Item{{"Read the handler", Done}, {"Change it", Pending}}
	if err := Save(dir, alice, first, now); err != nil {
		t.Fatal(err)
	}
	if got := filepath.Base(Path(dir, alice)); got != "agent_alice_slack_direct_U1.todo.json" {
		t.Fatalf("file name = %q", got)
	}
	if items, err := Load(dir, alice); err != nil || !slices.Equal(items, first) {
		t.Fatalf("Load = %+v, %v", items, err)
	}
	if items, err := Load(dir, bob); err != nil || items != nil {
		t.Fatalf("Bob reads Alice's list: %+v", items)
	}
	second := []Item{{"Change it", Done}}
	if err := Save(dir, alice, second, now); err != nil {
		t.Fatal(err)
	}
	if items, err := Load(dir, alice); err != nil || !slices.Equal(items, second) {
		t.Fatalf("the list was not replaced: %+v", items)
	}

	// An empty list removes the file; removing again is not an error.
	if err := Save(dir, alice, nil, now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(Path(dir, alice)); !os.IsNotExist(err) {
		t.Fatalf("an emptied list left its file: %v", err)
	}
	if err := Remove(dir, alice); err != nil {
		t.Fatal(err)
	}
}

// Two session keys that share a file name do not read each other's list,
// and a damaged file is an error, not an empty list.
func TestLoad_OtherSessionAndDamage(t *testing.T) {
	dir := t.TempDir()
	if err := Save(dir, "agent:alice/x", []Item{{"a", Pending}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if Path(dir, "agent:alice/x") != Path(dir, "agent:alice_x") {
		t.Skip("the keys do not share a file name on this platform")
	}
	if items, err := Load(dir, "agent:alice_x"); err != nil || items != nil {
		t.Fatalf("a list of another session was read: %+v, %v", items, err)
	}
	if err := os.WriteFile(Path(dir, "agent:carol"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir, "agent:carol"); err == nil {
		t.Fatal("a damaged file read as an empty list")
	}
}
