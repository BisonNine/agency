/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package files

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"

	"go.bison9.com/agent/toolkit"
)

// EditFileTool edits a file by replacing old_text with new_text.
// The old_text must exist exactly in the file.
type EditFileTool struct {
	sysFs fileSystem
}

// NewEditFileTool creates a new EditFileTool with optional directory restriction.
func NewEditFileTool(workspace string, restrict bool, allowPaths ...[]*regexp.Regexp) *EditFileTool {
	return NewEditFileToolScoped(workspace, restrict, "", allowPaths...)
}

// NewEditFileToolScoped constructs an EditFileTool whose writes are confined to
// <workspace>/<writeSubdir> (reads stay workspace-wide). An empty writeSubdir
// yields the legacy whole-workspace behaviour.
func NewEditFileToolScoped(workspace string, restrict bool, writeSubdir string, allowPaths ...[]*regexp.Regexp) *EditFileTool {
	var patterns []*regexp.Regexp
	if len(allowPaths) > 0 {
		patterns = allowPaths[0]
	}
	return &EditFileTool{sysFs: buildWriteFs(workspace, restrict, writeSubdir, patterns)}
}

func (t *EditFileTool) Name() string {
	return "file_edit"
}

func (t *EditFileTool) Description() string {
	return "Change text in a file: replaces old_text with new_text. old_text must appear exactly once, " +
		"exactly as in the file (copy it from file_read_lines). To make several changes to one file, " +
		"pass edits instead: they are applied in order, and all of them or none."
}

func (t *EditFileTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "The file path to edit",
			},
			"old_text": map[string]any{
				"type":        "string",
				"description": "The exact text to find and replace",
			},
			"new_text": map[string]any{
				"type":        "string",
				"description": "The text to replace with",
			},
			"edits": map[string]any{
				"type": "array",
				"description": fmt.Sprintf("Several changes to this file in one call, instead of old_text and new_text (1 to %d). "+
					"They are applied in order, each to the file as the earlier ones left it, so each old_text must appear "+
					"exactly once at that point. If any cannot be applied the file is left unchanged.", MaxEdits),
				"minItems": 1,
				"maxItems": MaxEdits,
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"old_text": map[string]any{"type": "string", "description": "The exact text to find and replace"},
						"new_text": map[string]any{"type": "string", "description": "The text to replace with"},
					},
					"required": []string{"old_text", "new_text"},
				},
			},
			"display": map[string]any{
				"type":        "boolean",
				"description": "If true, after the operation, send the written/edited/appended content to the user as a fenced block separated by `---` markers.",
				"default":     false,
			},
			"backup": map[string]any{
				"type":        "boolean",
				"description": "If true and the target file exists, copy it to <file>.NNNN (next unused 4-digit suffix, starting at 0001) before modification. Silently skipped when the target does not exist.",
				"default":     false,
			},
		},
		// old_text and new_text, or edits: Execute says which is missing.
		"required": []string{"path"},
	}
}

// MaxEdits is the most changes one file_edit call makes.
const MaxEdits = 50

// textEdit is one replacement of a file_edit call.
type textEdit struct {
	oldText, newText string
}

// editsFromArgs reads a file_edit call's changes: old_text and new_text, or
// edits. The error says what to pass.
func editsFromArgs(args map[string]any) ([]textEdit, error) {
	_, hasOld := args["old_text"]
	_, hasNew := args["new_text"]
	list, hasList := args["edits"]
	if hasList && list == nil {
		hasList = false
	}
	if !hasList {
		oldText, ok := args["old_text"].(string)
		if !ok {
			return nil, errors.New("old_text is required")
		}
		newText, ok := args["new_text"].(string)
		if !ok {
			return nil, errors.New("new_text is required")
		}
		return []textEdit{{oldText, newText}}, nil
	}
	if hasOld || hasNew {
		return nil, errors.New("pass either old_text and new_text, or edits, not both")
	}
	items, ok := list.([]any)
	if !ok {
		return nil, errors.New("edits must be a list of {old_text, new_text}")
	}
	if len(items) == 0 {
		return nil, errors.New("edits is empty: nothing to change")
	}
	if len(items) > MaxEdits {
		return nil, fmt.Errorf("too many edits: %d (at most %d in one call)", len(items), MaxEdits)
	}
	edits := make([]textEdit, 0, len(items))
	for i, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("edit %d must be an object with old_text and new_text", i+1)
		}
		oldText, ok := m["old_text"].(string)
		if !ok {
			return nil, fmt.Errorf("edit %d: old_text is required", i+1)
		}
		newText, ok := m["new_text"].(string)
		if !ok {
			return nil, fmt.Errorf("edit %d: new_text is required", i+1)
		}
		edits = append(edits, textEdit{oldText, newText})
	}
	return edits, nil
}

// applyEdits applies edits to content in order, each to the content the
// earlier ones left. With more than one, an error names the edit that could
// not be applied; the caller writes nothing then.
func applyEdits(content []byte, edits []textEdit) ([]byte, error) {
	for i, e := range edits {
		next, err := replaceEditContent(content, e.oldText, e.newText)
		if err != nil {
			if len(edits) == 1 {
				return nil, err
			}
			return nil, fmt.Errorf("edit %d of %d could not be applied, so the file was left unchanged: %w", i+1, len(edits), err)
		}
		content = next
	}
	return content, nil
}

func (t *EditFileTool) Execute(ctx context.Context, args map[string]any) *toolkit.Result {
	path, ok := args["path"].(string)
	if !ok {
		return toolkit.ErrorResult("path is required")
	}
	edits, err := editsFromArgs(args)
	if err != nil {
		return toolkit.ErrorResult(err.Error())
	}

	// Refused before matching or backing up, so the answer is the refusal.
	if refusal := checkWrite(t.sysFs, path); refusal != nil {
		return errResult(refusal)
	}
	// Held from the read to the write: see lockFiles.
	defer lockFiles(t.sysFs, path)()
	content, err := t.sysFs.ReadFile(path)
	if err != nil {
		return errResult(err)
	}
	newContent, err := applyEdits(content, edits)
	if err != nil {
		return errResult(err)
	}

	if getBoolArg(args, "backup", false) {
		if _, err := backupExistingFile(t.sysFs, path); err != nil {
			return errResult(err)
		}
	}

	if err := t.sysFs.WriteFile(path, newContent); err != nil {
		return errResult(err)
	}
	forLLM := "File edited: " + path
	newText := edits[0].newText
	if len(edits) > 1 {
		forLLM = fmt.Sprintf("File edited: %s (%d edits)", path, len(edits))
		parts := make([]string, len(edits))
		for i, e := range edits {
			parts[i] = e.newText
		}
		newText = strings.Join(parts, "\n")
	}
	if getBoolArg(args, "display", false) {
		return &toolkit.Result{
			ForLLM:  forLLM,
			ForUser: displayBody(displayHeader("Edited", path), newText),
		}
	}
	return toolkit.SilentResult(forLLM)
}

type AppendFileTool struct {
	sysFs fileSystem
}

func NewAppendFileTool(workspace string, restrict bool, allowPaths ...[]*regexp.Regexp) *AppendFileTool {
	return NewAppendFileToolScoped(workspace, restrict, "", allowPaths...)
}

// NewAppendFileToolScoped constructs an AppendFileTool whose writes are confined
// to <workspace>/<writeSubdir> (reads stay workspace-wide). An empty writeSubdir
// yields the legacy whole-workspace behaviour.
func NewAppendFileToolScoped(workspace string, restrict bool, writeSubdir string, allowPaths ...[]*regexp.Regexp) *AppendFileTool {
	var patterns []*regexp.Regexp
	if len(allowPaths) > 0 {
		patterns = allowPaths[0]
	}
	return &AppendFileTool{sysFs: buildWriteFs(workspace, restrict, writeSubdir, patterns)}
}

func (t *AppendFileTool) Name() string {
	return "file_append"
}

func (t *AppendFileTool) Description() string {
	return "Append content to the end of a file (parent directories created as needed)"
}

func (t *AppendFileTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "The file path to append to",
			},
			"content": map[string]any{
				"type":        "string",
				"description": "The content to append",
			},
			"display": map[string]any{
				"type":        "boolean",
				"description": "If true, after the operation, send the written/edited/appended content to the user as a fenced block separated by `---` markers.",
				"default":     false,
			},
			"backup": map[string]any{
				"type":        "boolean",
				"description": "If true and the target file exists, copy it to <file>.NNNN (next unused 4-digit suffix, starting at 0001) before modification. Silently skipped when the target does not exist.",
				"default":     false,
			},
		},
		"required": []string{"path", "content"},
	}
}

func (t *AppendFileTool) Execute(ctx context.Context, args map[string]any) *toolkit.Result {
	path, ok := args["path"].(string)
	if !ok {
		return toolkit.ErrorResult("path is required")
	}

	content, ok := args["content"].(string)
	if !ok {
		return toolkit.ErrorResult("content is required")
	}

	if err := checkWrite(t.sysFs, path); err != nil {
		return errResult(err)
	}
	// Held from the read to the write: see lockFiles.
	defer lockFiles(t.sysFs, path)()
	if getBoolArg(args, "backup", false) {
		if _, err := backupExistingFile(t.sysFs, path); err != nil {
			return errResult(err)
		}
	}

	if err := appendFile(t.sysFs, path, content); err != nil {
		return errResult(err)
	}
	forLLM := "Appended to " + path
	if getBoolArg(args, "display", false) {
		return &toolkit.Result{
			ForLLM:  forLLM,
			ForUser: displayBody(displayHeader("Appended", path), content),
		}
	}
	return toolkit.SilentResult(forLLM)
}

// appendFile reads the existing content (if any) via sysFs, appends new content, and writes back.
func appendFile(sysFs fileSystem, path, appendContent string) error {
	content, err := sysFs.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	content = append(content, []byte(appendContent)...)
	return sysFs.WriteFile(path, content)
}

// replaceEditContent handles the core logic of finding and replacing a single occurrence of oldText.
func replaceEditContent(content []byte, oldText, newText string) ([]byte, error) {
	contentStr := string(content)

	if !strings.Contains(contentStr, oldText) {
		return nil, errors.New("old_text not found — it must match the file exactly, including whitespace and indentation. " +
			"If you have the line numbers from file_read_lines, use file_edit_lines(path, start[, end], replace) instead")
	}

	count := strings.Count(contentStr, oldText)
	if count > 1 {
		return nil, fmt.Errorf("old_text appears %d times. Please provide more context to make it unique", count)
	}

	newContent := strings.Replace(contentStr, oldText, newText, 1)
	return []byte(newContent), nil
}
