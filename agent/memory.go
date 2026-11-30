/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package agent

import (
	"os"
	"path/filepath"

	"go.bison9.com/agency/fileutil"
	"go.bison9.com/agency/internal/perms"
	"go.bison9.com/agency/logger"
)

// MemoryStore reads the agent's curated long-term memory file, MEMORY.md, at the
// workspace root. MEMORY.md is human-authored and injected into the agent prompt;
// learned memory lives in cognitive memory (cogmem), not in files.
type MemoryStore struct {
	workspace  string
	memoryFile string
}

// NewMemoryStore creates a MemoryStore for the workspace's MEMORY.md.
func NewMemoryStore(workspace string) *MemoryStore {
	return &MemoryStore{
		workspace:  workspace,
		memoryFile: filepath.Join(workspace, "MEMORY.md"),
	}
}

// ReadLongTerm reads MEMORY.md, returning "" if the file does not exist.
func (ms *MemoryStore) ReadLongTerm() string {
	data, err := os.ReadFile(ms.memoryFile)
	if err == nil {
		return string(data)
	}
	if !os.IsNotExist(err) {
		logger.WarnCF("agent", "memory: failed to read long-term memory",
			map[string]any{"path": ms.memoryFile, "error": err.Error()})
	}
	return ""
}

// WriteLongTerm overwrites MEMORY.md atomically.
func (ms *MemoryStore) WriteLongTerm(content string) error {
	// Atomic write with sync for flash reliability, with the file mode of the
	// workspace's area (security.permissions).
	return fileutil.WriteFileAtomic(ms.memoryFile, []byte(content), perms.CurrentPolicy().ModesFor(ms.memoryFile).File)
}

// GetMemoryContext returns MEMORY.md formatted for the agent prompt, or "" when
// there is no long-term memory file.
func (ms *MemoryStore) GetMemoryContext() string {
	longTerm := ms.ReadLongTerm()
	if longTerm == "" {
		return ""
	}
	return "## Long-term Memory\n\n" + longTerm
}
