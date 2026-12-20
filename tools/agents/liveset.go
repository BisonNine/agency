/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agents

import "sync"

// LiveSet tracks the uuids of callback tasks with a live worker goroutine in
// THIS process. It is shared across every SubagentManager built by one AgentLoop
// (including across config reloads) so the supervisor never relaunches a task
// that is still running on an older manager. After a process restart the set is
// empty, so leftover .run markers are correctly seen as interrupted.
type LiveSet struct {
	mu sync.Mutex
	m  map[string]struct{}
	// settle serialises, across every manager of the process, the
	// supervisor's relaunch decisions with the cancels that settle a record
	// (cancelRun, cancelRecord).
	settle sync.Mutex
	// handed holds the uuids of finished tasks whose result this process
	// has handed on for delivery and whose receiving turn has not yet
	// stored it: their records await delivery, but no restart came between,
	// so the supervisor must not deliver them again.
	handed map[string]struct{}
}

// NewLiveSet returns an empty LiveSet.
func NewLiveSet() *LiveSet {
	return &LiveSet{m: make(map[string]struct{}), handed: make(map[string]struct{})}
}

// Add marks a uuid as running.
func (l *LiveSet) Add(uuid string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.m[uuid] = struct{}{}
	l.mu.Unlock()
}

// Remove clears a uuid's running mark.
func (l *LiveSet) Remove(uuid string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	delete(l.m, uuid)
	l.mu.Unlock()
}

// Has reports whether a uuid is currently running.
func (l *LiveSet) Has(uuid string) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	_, ok := l.m[uuid]
	l.mu.Unlock()
	return ok
}

// setHanded records whether this process has handed uuid's result on for
// delivery (on) or its receiving turn has stored it (off).
func (l *LiveSet) setHanded(uuid string, on bool) {
	if l == nil {
		return
	}
	l.mu.Lock()
	if on {
		l.handed[uuid] = struct{}{}
	} else {
		delete(l.handed, uuid)
	}
	l.mu.Unlock()
}

// wasHanded reports whether this process has handed uuid's result on for
// delivery and it has not yet been stored.
func (l *LiveSet) wasHanded(uuid string) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	_, ok := l.handed[uuid]
	l.mu.Unlock()
	return ok
}
