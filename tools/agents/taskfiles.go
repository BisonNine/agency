/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agents

import (
	"errors"
	"fmt"
	"strings"

	"go.bison9.com/agent/toolkit/untrusted"

	"go.bison9.com/agency/global"
)

// A sub-agent's task files (agent_spawn's files without a kind) are text
// files of the spawning agent, read with its file permission and added to
// the task the worker starts with.
const (
	// TaskFilesDir is the workspace folder a sub-agent's task files must be in.
	TaskFilesDir = "files"
	// MaxTaskFileBytes is the most one task file of a sub-agent may hold.
	MaxTaskFileBytes = 256 << 10
	// MaxTaskFilesBytes is the most a sub-agent's task files may hold together.
	MaxTaskFilesBytes = 1 << 20
)

// TaskFile is one file added to a sub-agent's task.
type TaskFile struct {
	// Path is the file as the spawn named it (a workspace path).
	Path string
	// Text is its content.
	Text string
	// Untrusted says the file is in a folder whose contents Agency does not
	// trust (files/tool-output/): the worker reads it as data, as the file
	// tools would give it.
	Untrusted bool
}

// TaskFileReader reads a sub-agent's task files for the spawning agent. The
// host (the agent loop) implements it.
type TaskFileReader interface {
	// ReadTaskFiles returns the files at paths (workspace paths), in order.
	// The error is the refusal, a sentence for the agent: it may not read
	// files, a path is not a readable text file inside TaskFilesDir, or a
	// limit is exceeded.
	ReadTaskFiles(agentID, workspace string, paths []string) ([]TaskFile, error)
}

// errTaskFilesUnavailable refuses files on a manager built without a reader.
var errTaskFilesUnavailable = errors.New("Files can't be given to a sub-agent here.") //nolint:staticcheck // ST1005: user-facing sentence

// readTaskFiles reads the spawning agent's files for a sub-agent's task.
func (sm *SubagentManager) readTaskFiles(paths []string) ([]TaskFile, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	if sm.taskFiles == nil {
		return nil, errTaskFilesUnavailable
	}
	return sm.taskFiles.ReadTaskFiles(sm.ownerAgentID, sm.workspace, paths)
}

// taskFilesIntro is Agency's sentence between a task and its files: it says
// whose they are and what to do with them, outside any untrusted block.
const taskFilesIntro = "The agent that gave you this task attached the files below; use them to do the task. " +
	"Each is shown under its path in that agent's workspace."

// taskWithFiles is the task a worker starts with: the instructions, then
// each file under its path. A file from an untrusted folder is a marked
// block.
func taskWithFiles(task string, taskFiles []TaskFile) string {
	if len(taskFiles) == 0 {
		return task
	}
	var b strings.Builder
	b.WriteString(task)
	b.WriteString("\n\n")
	b.WriteString(taskFilesIntro)
	for _, f := range taskFiles {
		text := f.Text
		if f.Untrusted {
			text = untrusted.Wrap(global.SourceUntrustedFile, text)
		}
		fmt.Fprintf(&b, "\n\n--- %s ---\n%s\n--- end of %s ---", f.Path, text, f.Path)
	}
	return b.String()
}
