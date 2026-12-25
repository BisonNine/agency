/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Package todolist is the task list an agent keeps for one conversation
// (the session_todo tool): its items, the rules they must meet, the text a
// model reads, and the file it is kept in beside the conversation's archive.
package todolist

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"go.bison9.com/agent/ctxengine/memory"

	"go.bison9.com/agency/internal/perms"
)

// The statuses of an item.
const (
	Pending    = "pending"
	InProgress = "in_progress"
	Done       = "done"
)

const (
	// MaxItems is the most items a list holds.
	MaxItems = 50
	// MaxTextRunes is the longest an item's text may be.
	MaxTextRunes = 500
	// suffix is the list's file extension, after the session's file name.
	suffix = ".todo.json"
)

// Item is one step of a list.
type Item struct {
	Text   string `json:"text"`
	Status string `json:"status"`
}

// file is a list as stored.
type file struct {
	SessionKey string    `json:"session_key"`
	UpdatedAt  time.Time `json:"updated_at"`
	Items      []Item    `json:"items"`
}

// Path is the file the list of the session key is kept in, in dir (the
// agent's sessions directory): the session's file name, as its archive has
// it, with the list's suffix.
func Path(dir, key string) string {
	return filepath.Join(dir, memory.SanitizeSessionKey(key)+suffix)
}

// Parse reads a list from a tool call's "items" argument: a list of objects
// with a text and an optional status (pending when left out). The error says
// what to correct.
func Parse(raw any) ([]Item, error) {
	list, ok := raw.([]any)
	if !ok {
		return nil, errors.New("items must be a list of {text, status}")
	}
	if len(list) > MaxItems {
		return nil, fmt.Errorf("too many items: %d (at most %d)", len(list), MaxItems)
	}
	items := make([]Item, 0, len(list))
	for i, entry := range list {
		m, ok := entry.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("item %d must be an object with a text and a status", i+1)
		}
		text, _ := m["text"].(string) //nolint:errcheck // a missing or non-string text is reported as empty
		text = strings.TrimSpace(text)
		if text == "" {
			return nil, fmt.Errorf("item %d has no text", i+1)
		}
		if n := utf8.RuneCountInString(text); n > MaxTextRunes {
			return nil, fmt.Errorf("item %d is too long: %d characters (at most %d)", i+1, n, MaxTextRunes)
		}
		status := Pending
		if s, given := m["status"]; given && s != nil {
			str, isText := s.(string)
			if !isText {
				str = "?"
			}
			switch strings.ToLower(strings.TrimSpace(str)) {
			case Pending, "":
			case InProgress, "in progress", "in-progress":
				status = InProgress
			case Done, "completed", "complete":
				status = Done
			default:
				return nil, fmt.Errorf("item %d: status must be %s, %s or %s", i+1, Pending, InProgress, Done)
			}
		}
		items = append(items, Item{Text: text, Status: status})
	}
	return items, nil
}

// Render is the list as a model reads it.
func Render(items []Item) string {
	if len(items) == 0 {
		return "The task list is empty."
	}
	done := 0
	for _, it := range items {
		if it.Status == Done {
			done++
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Task list (%d of %d done):", done, len(items))
	for i, it := range items {
		label := "pending"
		switch it.Status {
		case InProgress:
			label = "in progress"
		case Done:
			label = "done"
		}
		fmt.Fprintf(&b, "\n%d. [%s] %s", i+1, label, it.Text)
	}
	return b.String()
}

// Load returns the list of the session key in dir; no list is an empty one.
func Load(dir, key string) ([]Item, error) {
	data, err := os.ReadFile(Path(dir, key))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f file
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("task list file is damaged: %w", err)
	}
	// Two keys can share a file name; the list of another session is not ours.
	if f.SessionKey != key {
		return nil, nil
	}
	return f.Items, nil
}

// Save stores items as the list of the session key in dir, with the modes
// the agents area gives the file. An empty list removes the file.
func Save(dir, key string, items []Item, now time.Time) error {
	if len(items) == 0 {
		return Remove(dir, key)
	}
	data, err := json.MarshalIndent(file{SessionKey: key, UpdatedAt: now.UTC(), Items: items}, "", "  ") //nolint:gosec // G117: a session key names a conversation; it is not a secret
	if err != nil {
		return err
	}
	return perms.CurrentPolicy().WriteFile(Path(dir, key), append(data, '\n'))
}

// Remove deletes the list of the session key in dir, if there is one. It is
// called wherever a session's archive is deleted.
func Remove(dir, key string) error {
	if err := os.Remove(Path(dir, key)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
