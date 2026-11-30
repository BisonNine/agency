/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package agent

import (
	"go.bison9.com/agent/hook"

	toolsagents "go.bison9.com/agency/tools/agents"
	toolsshell "go.bison9.com/agency/tools/shell"
)

// backgroundRunning counts what owner (an agent id; a clone's work is its
// source's) has running in the background: its sub-agent and task-model
// tasks and its shell jobs.
func (al *AgentLoop) backgroundRunning(owner string) int {
	return len(toolsagents.RunningTasks(al.tasks, owner)) + toolsshell.Host.Running(owner)
}

// cancelBackground cancels everything agent runs in the background (/cancel
// all): every task, cascading to the tasks they started (the path of
// agent_cancel with all), and every shell job. It returns how many it
// stopped.
func (al *AgentLoop) cancelBackground(agent *AgentInstance) int {
	owner := agent.toolIdentity()
	n := toolsshell.Host.StopAll(owner)
	if mgr := al.spawnManagerOf(owner); mgr != nil {
		return n + mgr.CancelAllWith(errCancelledByUser).Cancelled
	}
	return n + len(toolsagents.TasksOf(al.tasks, owner).CancelAll(errCancelledByUser).Cancelled)
}

// TaskRegistrar is the process's task registry as the agent agentID sees
// it: a clone's tasks are its source's.
func (al *AgentLoop) TaskRegistrar(agentID string) hook.TaskRegistrar {
	owner := agentID
	if a, ok := al.GetRegistry().Get(agentID); ok {
		owner = a.toolIdentity()
	}
	return toolsagents.TasksOf(al.tasks, owner)
}

// spawnManagerOf is the sub-agent manager of the config agent id, which
// also holds its clones' tasks; nil when it has none.
func (al *AgentLoop) spawnManagerOf(id string) *toolsagents.SubagentManager {
	if a, ok := al.GetRegistry().Get(id); ok && a.spawnMgr != nil {
		return a.spawnMgr
	}
	return nil
}
