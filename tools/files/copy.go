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
	"os"
	"path/filepath"
	"regexp"

	"go.bison9.com/agent/toolkit"
)

type CopyFileTool struct {
	sysFs fileSystem
}

func NewCopyFileTool(workspace string, restrict bool, allowPaths ...[]*regexp.Regexp) *CopyFileTool {
	return NewCopyFileToolScoped(workspace, restrict, "", allowPaths...)
}

// NewCopyFileToolScoped constructs a CopyFileTool whose writes are confined to
// <workspace>/<writeSubdir> (reads stay workspace-wide). An empty writeSubdir
// yields the legacy whole-workspace behaviour.
func NewCopyFileToolScoped(workspace string, restrict bool, writeSubdir string, allowPaths ...[]*regexp.Regexp) *CopyFileTool {
	var patterns []*regexp.Regexp
	if len(allowPaths) > 0 {
		patterns = allowPaths[0]
	}
	return &CopyFileTool{sysFs: buildWriteFs(workspace, restrict, writeSubdir, patterns)}
}

func (t *CopyFileTool) Name() string {
	return "file_copy"
}

func (t *CopyFileTool) Description() string {
	return "Copy a file from source_path to destination_path (parent directories created as needed). Preserves source file mode. Refuses directories."
}

func (t *CopyFileTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"source_path": map[string]any{
				"type":        "string",
				"description": "Workspace-relative path of the file to copy.",
			},
			"destination_path": map[string]any{
				"type":        "string",
				"description": "Workspace-relative path to copy the file to.",
			},
			"overwrite": map[string]any{
				"type":        "boolean",
				"description": "If true, replace destination when it exists. If false (default), error when destination exists.",
				"default":     false,
			},
			"display": map[string]any{
				"type":        "boolean",
				"description": "If true, after the operation, send the copied content to the user as a fenced block separated by `---` markers.",
				"default":     false,
			},
		},
		"required": []string{"source_path", "destination_path"},
	}
}

func (t *CopyFileTool) Execute(ctx context.Context, args map[string]any) *toolkit.Result {
	src, ok := args["source_path"].(string)
	if !ok || src == "" {
		return toolkit.ErrorResult("source_path is required")
	}
	dst, ok := args["destination_path"].(string)
	if !ok || dst == "" {
		return toolkit.ErrorResult("destination_path is required")
	}
	overwrite := getBoolArg(args, "overwrite", false)

	// Neither file changes under the copy: see lockFiles.
	defer lockFiles(t.sysFs, src, dst)()
	data, err := copyFileViaFs(t.sysFs, src, dst, overwrite)
	if err != nil {
		return errResult(err)
	}

	forLLM := fmt.Sprintf("File copied: %s -> %s", src, dst)
	if getBoolArg(args, "display", false) {
		return &toolkit.Result{
			ForLLM:  forLLM,
			ForUser: displayBody("", string(data)),
		}
	}
	return toolkit.SilentResult(forLLM)
}

// copyFileViaFs copies src to dst through fsys, preserving source mode bits.
func copyFileViaFs(fsys fileSystem, src, dst string, overwrite bool) ([]byte, error) {
	if filepath.Clean(src) == filepath.Clean(dst) {
		return nil, fmt.Errorf("source and destination resolve to the same file: %s", filepath.Clean(src))
	}

	srcInfo, err := fsys.Stat(src)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || os.IsNotExist(err) {
			return nil, fmt.Errorf("source file not found: %s", src)
		}
		return nil, fmt.Errorf("failed to stat source: %w", err)
	}
	if srcInfo.IsDir() {
		return nil, fmt.Errorf("source is a directory; file_copy copies files only (file_move moves folders): %s", src)
	}

	dstInfo, dstErr := fsys.Stat(dst)
	if dstErr == nil {
		if dstInfo.IsDir() {
			return nil, fmt.Errorf("destination is a directory; refusing to overwrite: %s", dst)
		}
		if !overwrite {
			return nil, fmt.Errorf("destination already exists; pass overwrite=true to replace: %s", dst)
		}
	} else if !errors.Is(dstErr, fs.ErrNotExist) && !os.IsNotExist(dstErr) {
		return nil, fmt.Errorf("failed to stat destination: %w", dstErr)
	}

	data, err := fsys.ReadFile(src)
	if err != nil {
		return nil, err
	}
	if err := fsys.WriteFileMode(dst, data, srcInfo.Mode().Perm()); err != nil {
		return nil, err
	}
	return data, nil
}
