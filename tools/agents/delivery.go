/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agents

import (
	"context"
	"errors"

	"go.bison9.com/agent/toolkit"

	"go.bison9.com/agency/constants"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/tools"
)

// A background task's result is handed on in memory and becomes durable only
// once the turn it re-enters has stored it in the agent's conversation. Its
// record says so meanwhile (TaskRecord.AwaitingDelivery, set when the task
// ends, cleared by the receipt, resultStored), and the supervisor's first
// pass after a restart delivers the result of each record that still says
// so. The process's LiveSet remembers the results it has handed on itself
// (handed), so a pass never delivers one of those a second time.

// resultGoesToConversation reports whether rec's background result is
// stored in a conversation: its chat is not on an internal channel, whose
// results are only logged, or it is an asked turn's, whose results go to
// the agent's main conversation.
func resultGoesToConversation(rec *TaskRecord) bool {
	return rec.Channel == constants.AgentMessageChannel || !constants.IsInternalChannel(rec.Channel)
}

// receiptFor is the receipt of task id's result (resultStored).
func (sm *SubagentManager) receiptFor(id string) func() {
	return func() { sm.resultStored(id) }
}

// resultStored is told that task id's result is stored in the conversation
// it went to, or dropped for good: its record no longer awaits delivery.
func (sm *SubagentManager) resultStored(id string) {
	dir := sm.tasksDir()
	sm.live.settle.Lock()
	defer sm.live.settle.Unlock()
	defer sm.live.setHanded(id, false)
	rec, err := readStatus(dir, id)
	if err != nil || !rec.AwaitingDelivery {
		return
	}
	rec.AwaitingDelivery = false
	sm.persistStatus(dir, rec)
}

// deliverOwed hands result to cb as the result of rec, which awaits
// delivery when owed, with the receipt on the callback's context.
func (sm *SubagentManager) deliverOwed(rec *TaskRecord, cb toolkit.AsyncCallback, result *toolkit.Result, owed bool) {
	if cb == nil {
		return
	}
	ctx := context.Background()
	if owed {
		ctx = tools.WithResultReceipt(ctx, sm.receiptFor(rec.UUID))
	}
	cb(ctx, result)
}

// redeliverResults delivers through cbFor the result of each finished task
// whose record still awaits delivery and that this process has not handed
// on: an earlier process handed it on and stopped before the turn it went
// to stored it. The chat is not sent the result again (Silent); the agent
// is.
func (sm *SubagentManager) redeliverResults(cbFor func(rec *TaskRecord) toolkit.AsyncCallback) {
	if cbFor == nil {
		return
	}
	dir := sm.tasksDir()
	var owed []*TaskRecord
	sm.live.settle.Lock()
	for _, rec := range listStatusRecords(dir) {
		if !rec.AwaitingDelivery || rec.Status == StatusRunning || sm.live.wasHanded(rec.UUID) {
			continue
		}
		sm.live.setHanded(rec.UUID, true)
		owed = append(owed, rec)
	}
	sm.live.settle.Unlock()
	for _, rec := range owed {
		logger.InfoCF("subagent", "Task result delivered again: a restart came before it was stored", map[string]any{
			"uuid": rec.UUID, "name": rec.Name, "owner": sm.ownerAgentID, "kind": taskKind(rec), "status": rec.Status,
		})
		result := sm.storedResult(dir, rec)
		result.Silent = true
		sm.deliverOwed(rec, cbFor(rec), result, true)
	}
}

// storedResult is the notification of finished task rec, as it was
// delivered when the task ended: a sub-agent's from its record, a task
// model's from its results file.
func (sm *SubagentManager) storedResult(dir string, rec *TaskRecord) *toolkit.Result {
	if rec.Kind == "" {
		return sm.completionResult(rec)
	}
	isError := rec.Status != StatusDone
	if res, err := readResults(dir, rec.UUID); err == nil && res.Content != "" {
		return &toolkit.Result{ForLLM: res.Content, IsError: isError}
	}
	var runErr error
	if rec.Error != "" {
		runErr = errors.New(rec.Error)
	}
	return &toolkit.Result{ForLLM: taskResultText(rec, nil, runErr), IsError: isError}
}
