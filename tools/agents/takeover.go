/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agents

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"time"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/logger"
)

// A wait task's turn is replayed after a restart, never the task itself: a
// wait task that had claimed its output file (its record on disk, no run
// marker) is left behind by the process that ran it. The next call of its
// owner naming the same output takes the file over; until then the
// supervisor's first pass marks the record interrupted.

// interruptedWaitError is the error of a wait task the process stopped
// while a turn waited for it.
const interruptedWaitError = "interrupted by a restart; a task a turn waited for is not relaunched"

// processStarted is when this process started: a record created before it
// belongs to an earlier process.
var processStarted = time.Now()

// leftBehind reports whether rec is a wait task with an output file that no
// process will finish: not final (or marked interrupted), no run marker, and
// not running here.
func (sm *SubagentManager) leftBehind(dir string, rec *TaskRecord) bool {
	if rec.Mode != "wait" || rec.Output == "" || !config.SameAgentID(rec.OwnerAgentID, sm.ownerAgentID) {
		return false
	}
	if rec.Status != StatusRunning && (rec.Status != StatusError || rec.Error != interruptedWaitError) {
		return false
	}
	if sm.live.Has(rec.UUID) {
		return false
	}
	_, err := os.Stat(runPath(dir, rec.UUID))
	return errors.Is(err, fs.ErrNotExist)
}

// orphanedOutputs returns the digests of the texts that wait tasks left
// behind by an earlier process claimed for output, and those tasks' uuids.
func (sm *SubagentManager) orphanedOutputs(output string) (digests, uuids []string) {
	dir := sm.tasksDir()
	for _, rec := range listStatusRecords(dir) {
		if rec.Output != output || !sm.leftBehind(dir, rec) {
			continue
		}
		uuids = append(uuids, rec.UUID)
		for _, d := range rec.OutputDigests {
			if !slices.Contains(digests, d) {
				digests = append(digests, d)
			}
		}
	}
	return digests, uuids
}

// supersede ends the left-behind tasks uuids, whose output task by has taken
// over: cancelled, naming it.
func (sm *SubagentManager) supersede(uuids []string, by string) {
	dir := sm.tasksDir()
	sm.live.settle.Lock()
	defer sm.live.settle.Unlock()
	for _, id := range uuids {
		rec, err := readStatus(dir, id)
		if err != nil || !sm.leftBehind(dir, rec) {
			continue
		}
		rec.Status, rec.Error, rec.FinishedAt = StatusCancelled, "superseded by task "+by, nowRFC()
		sm.persistStatus(dir, rec)
		sm.persistResults(dir, cancelledResults(rec, ""))
		logger.InfoCF("subagent", "Task left behind by a restart superseded", map[string]any{
			"uuid": id, "by": by, "owner": sm.ownerAgentID, "output": rec.Output,
		})
	}
}

// sweepInterruptedWaits marks the wait tasks an earlier process left
// running as interrupted, so their status says so.
func (sm *SubagentManager) sweepInterruptedWaits() {
	dir := sm.tasksDir()
	before := processStarted.Truncate(time.Second)
	sm.live.settle.Lock()
	defer sm.live.settle.Unlock()
	for _, rec := range listStatusRecords(dir) {
		created, err := time.Parse(time.RFC3339, rec.CreatedAt)
		if err != nil || !created.Before(before) || rec.Status != StatusRunning || !sm.leftBehind(dir, rec) {
			continue
		}
		rec.Status, rec.Error, rec.FinishedAt = StatusError, interruptedWaitError, nowRFC()
		sm.persistResults(dir, errResults(rec, rec.Error))
		sm.persistStatus(dir, rec)
	}
}
