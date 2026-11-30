/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"go.bison9.com/agency/fileutil"
	"go.bison9.com/agency/logger"
)

// State represents the persistent state for a workspace.
type State struct {
	// Timestamp is the last time this state was updated
	Timestamp time.Time `json:"timestamp"`

	// PendingTurns records, per session key, where the turn now in flight came
	// from and how often recovery has replayed it. An entry exists only while
	// the session store's pending-turn flag is set.
	PendingTurns map[string]PendingTurn `json:"pending_turns,omitempty"`
}

// PendingTurn is the source of an in-flight turn, kept so a restart can replay
// the interrupted message and deliver the reply where the user is waiting.
type PendingTurn struct {
	Channel  string `json:"channel"`
	ChatID   string `json:"chat_id"`
	Attempts int    `json:"attempts,omitempty"` // recovery replays so far
	// MessageID, ReplyRequired, SpawnDepth, Billing and Origin are carried
	// back onto the replayed message (see bus.MetaReplyRequired,
	// bus.MetaSpawnDepth, bus.MetaBilling, bus.MetaOrigin). Billing is the
	// turn's inherited billing code, as the turn last set it; empty when it
	// billed to its session's code. Origin is the turn's inherited origin;
	// empty when it had none.
	MessageID     string `json:"message_id,omitempty"`
	ReplyRequired bool   `json:"reply_required,omitempty"`
	SpawnDepth    int    `json:"spawn_depth,omitempty"`
	Billing       string `json:"billing,omitempty"`
	Origin        string `json:"origin_agent,omitempty"`
}

// Manager manages persistent state with atomic saves.
type Manager struct {
	workspace string
	state     *State
	mu        sync.RWMutex
	stateFile string
	fileMode  os.FileMode
}

// NewManager creates a new state manager for the given workspace. The state
// directory is created with exactly dirMode and the state file written with
// exactly fileMode (the agents area's modes).
func NewManager(workspace string, dirMode, fileMode os.FileMode) *Manager {
	stateDir := filepath.Join(workspace, "state")
	stateFile := filepath.Join(stateDir, "state.json")
	oldStateFile := filepath.Join(workspace, "state.json")

	// Create state directory if it doesn't exist
	if err := fileutil.MkdirAllExact(stateDir, dirMode); err != nil {
		logger.WarnCF("state", "failed to create state directory",
			map[string]any{"path": stateDir, "error": err.Error()})
	}

	sm := &Manager{
		workspace: workspace,
		stateFile: stateFile,
		state:     &State{},
		fileMode:  fileMode,
	}

	// Try to load from new location first
	if _, err := os.Stat(stateFile); os.IsNotExist(err) { //nolint:gosec // workspace path from agent config
		// New file doesn't exist, try migrating from old location
		if data, err := os.ReadFile(oldStateFile); err == nil { //nolint:gosec // legacy state file under the agent workspace
			if err := json.Unmarshal(data, sm.state); err == nil {
				// Migrate to new location
				if err := sm.saveAtomic(); err != nil {
					logger.WarnCF("state", "failed to save state",
						map[string]any{"error": err.Error()})
				}
				logger.InfoCF("state", "migrated state",
					map[string]any{"from": oldStateFile, "to": stateFile})
			}
		}
	} else {
		// Load from new location
		if err := sm.load(); err != nil {
			logger.WarnCF("state", "failed to load state",
				map[string]any{"error": err.Error()})
		}
	}

	return sm
}

// SetPendingTurn records the source of the turn in flight for sessionKey and
// saves the state. It keeps the existing Attempts count so a recovery replay
// does not reset its own counter; pass the returned record back to
// SetPendingTurn with Attempts changed to update the count.
func (sm *Manager) SetPendingTurn(sessionKey string, pt PendingTurn) error {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	if sm.state.PendingTurns == nil {
		sm.state.PendingTurns = make(map[string]PendingTurn)
	}
	if pt.Attempts == 0 {
		pt.Attempts = sm.state.PendingTurns[sessionKey].Attempts
	}
	sm.state.PendingTurns[sessionKey] = pt
	sm.state.Timestamp = time.Now()

	if err := sm.saveAtomic(); err != nil {
		return fmt.Errorf("failed to save state atomically: %w", err)
	}
	return nil
}

// GetPendingTurn returns the recorded source of sessionKey's in-flight turn.
func (sm *Manager) GetPendingTurn(sessionKey string) (PendingTurn, bool) {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	pt, ok := sm.state.PendingTurns[sessionKey]
	return pt, ok
}

// ClearPendingTurn forgets sessionKey's in-flight turn and saves the state.
// A no-op when nothing is recorded.
func (sm *Manager) ClearPendingTurn(sessionKey string) error {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	if _, ok := sm.state.PendingTurns[sessionKey]; !ok {
		return nil
	}
	delete(sm.state.PendingTurns, sessionKey)
	sm.state.Timestamp = time.Now()

	if err := sm.saveAtomic(); err != nil {
		return fmt.Errorf("failed to save state atomically: %w", err)
	}
	return nil
}

// GetTimestamp returns the timestamp of the last state update.
func (sm *Manager) GetTimestamp() time.Time {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return sm.state.Timestamp
}

// saveAtomic performs an atomic save using temp file + rename.
// This ensures that the state file is never corrupted:
// 1. Write to a temp file
// 2. Sync to disk (critical for SD cards/flash storage)
// 3. Rename temp file to target (atomic on POSIX systems)
// 4. If rename fails, cleanup the temp file
//
// Must be called with the lock held.
func (sm *Manager) saveAtomic() error {
	// Use unified atomic write utility with explicit sync for flash storage
	// reliability, with the agents area's file mode.
	data, err := json.MarshalIndent(sm.state, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal state: %w", err)
	}

	return fileutil.WriteFileAtomic(sm.stateFile, data, sm.fileMode)
}

// load loads the state from disk.
func (sm *Manager) load() error {
	data, err := os.ReadFile(sm.stateFile)
	if err != nil {
		// File doesn't exist yet, that's OK
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to read state file: %w", err)
	}

	if err := json.Unmarshal(data, sm.state); err != nil {
		return fmt.Errorf("failed to unmarshal state: %w", err)
	}

	return nil
}
