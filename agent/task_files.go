/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agent

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf8"

	toolsagents "go.bison9.com/agency/tools/agents"
	"go.bison9.com/agency/tools/files"
	toolsmsg "go.bison9.com/agency/tools/msg"
	"go.bison9.com/agency/utils"
)

// taskFileHost reads the files a sub-agent's task takes (agent_spawn's
// files without a kind) with the spawning agent's file permission, as the
// task models' inputs are read: only for an agent granted a file-reading
// tool, each opened once through its sandbox and checked. On top of that a
// file must be text, lie in the agent's files/ folder with links resolved,
// and stay within the task-file limits.
type taskFileHost struct {
	al *AgentLoop
}

var _ toolsagents.TaskFileReader = (*taskFileHost)(nil)

// ReadTaskFiles implements toolsagents.TaskFileReader.
func (h *taskFileHost) ReadTaskFiles(agentID, workspace string, paths []string) ([]toolsagents.TaskFile, error) {
	cfg := h.al.GetConfig()
	if cfg == nil {
		return nil, errLoopNotReady
	}
	if a := cfg.AgentByID(agentID); a == nil || !toolsmsg.CanReadFiles(a) {
		return nil, errors.New("You can only use files you're allowed to read.") //nolint:staticcheck // ST1005: user-facing sentence
	}
	ws, err := filepath.Abs(workspace)
	if err != nil {
		return nil, err
	}
	filesRoot, err := filepath.EvalSymlinks(filepath.Join(ws, toolsagents.TaskFilesDir))
	if err != nil {
		return nil, fmt.Errorf("Can't use %q: you can't read it, or it does not exist.", paths[0]) //nolint:staticcheck // ST1005: user-facing sentence
	}
	reader := files.NewReader(cfg, ws)
	out := make([]toolsagents.TaskFile, 0, len(paths))
	total := 0
	for _, p := range paths {
		text, err := h.readOne(reader, filesRoot, p)
		if err != nil {
			return nil, err
		}
		if total += len(text); total > toolsagents.MaxTaskFilesBytes {
			return nil, fmt.Errorf("The files are more than the limit of %d bytes together.", toolsagents.MaxTaskFilesBytes) //nolint:staticcheck // ST1005: user-facing sentence
		}
		out = append(out, toolsagents.TaskFile{Path: p, Text: text, Untrusted: reader.Untrusted(p)})
	}
	return out, nil
}

// readOne returns the text of the task file p, which must lead into
// filesRoot (the agent's files/ folder, links resolved).
func (h *taskFileHost) readOne(reader *files.Reader, filesRoot, p string) (string, error) {
	f, abs, problem := toolsmsg.OpenReadable(reader, p, toolsagents.MaxTaskFileBytes, "use")
	if problem != "" {
		return "", errors.New(problem)
	}
	defer utils.CloseQuietly(f)
	// The open file must be the one the path names inside files/: a link
	// leading elsewhere the agent may read (skills/, an allowed folder) is
	// refused, not followed.
	outside := fmt.Errorf("Can't use %q: only files in %s/ can be given to a sub-agent.", p, toolsagents.TaskFilesDir) //nolint:staticcheck // ST1005: user-facing sentence
	target, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", outside
	}
	if rel, relErr := filepath.Rel(filesRoot, target); relErr != nil || rel == "." || !filepath.IsLocal(rel) {
		return "", outside
	}
	named, err := os.Stat(target)
	opened, statErr := f.Stat()
	if err != nil || statErr != nil || !os.SameFile(named, opened) {
		return "", fmt.Errorf("Can't use %q: it changed while it was being checked.", p) //nolint:staticcheck // ST1005: user-facing sentence
	}
	data, err := readAtMost(f, toolsagents.MaxTaskFileBytes)
	if err != nil {
		return "", fmt.Errorf("Can't use %q: %w.", p, err) //nolint:staticcheck // ST1005: user-facing sentence
	}
	if !utf8.Valid(data) || bytes.ContainsRune(data, 0) {
		return "", fmt.Errorf("Can't use %q: it is not a text file.", p) //nolint:staticcheck // ST1005: user-facing sentence
	}
	return string(data), nil
}
