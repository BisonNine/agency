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
		"exactly as in the file (copy it from file_read_lines)."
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
		"required": []string{"path", "old_text", "new_text"},
	}
}

func (t *EditFileTool) Execute(ctx context.Context, args map[string]any) *toolkit.Result {
	path, ok := args["path"].(string)
	if !ok {
		return toolkit.ErrorResult("path is required")
	}

	oldText, ok := args["old_text"].(string)
	if !ok {
		return toolkit.ErrorResult("old_text is required")
	}

	newText, ok := args["new_text"].(string)
	if !ok {
		return toolkit.ErrorResult("new_text is required")
	}

	// Refused before matching or backing up, so the answer is the refusal.
	if err := checkWrite(t.sysFs, path); err != nil {
		return errResult(err)
	}
	content, err := t.sysFs.ReadFile(path)
	if err != nil {
		return errResult(err)
	}
	newContent, err := replaceEditContent(content, oldText, newText)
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
