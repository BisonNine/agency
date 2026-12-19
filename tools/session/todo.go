/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package session

import (
	"fmt"
	"time"

	"go.bison9.com/agent/toolspec"

	"go.bison9.com/agency/internal/todolist"
	"go.bison9.com/agency/logger"
)

// todoTool is the bare name of the task list tool: session_todo once the
// provider is mounted.
const todoTool = "todo"

const todoDescription = "Your task list for the work in this conversation: the steps you plan, the one you are on, the ones that are done. " +
	"Use it for work with several steps, such as a change across several files. " +
	"Pass items to replace the list (always the whole list): mark a step in_progress when you start it and done when it is finished and checked. " +
	"Call it without items to read the list, for example to see where you are after a long stretch of work. " +
	"The list is yours: the user does not see it. It stays with the conversation until you replace it; an empty items list clears it."

// Texts the tool answers with.
const (
	todoNoSession = "There is no conversation to keep a task list for."
	todoFailed    = "The task list could not be saved."
	todoUnread    = "The task list could not be read."
)

// todoDefinition is the task list tool over sessionsDir (the agent's
// sessions directory; "" in the deps-free enumeration, where the handler is
// never called with a session).
func todoDefinition(sessionsDir string) toolspec.ToolDefinition {
	return toolspec.ToolDefinition{
		Name:        todoTool,
		Description: todoDescription,
		RawSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"items": map[string]any{
					"type":        "array",
					"description": fmt.Sprintf("The whole list, in order (at most %d items). Leave it out to read the list.", todolist.MaxItems),
					"maxItems":    todolist.MaxItems,
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"text": map[string]any{
								"type":        "string",
								"description": fmt.Sprintf("The step, in a few words (at most %d characters).", todolist.MaxTextRunes),
							},
							"status": map[string]any{
								"type":        "string",
								"enum":        []any{todolist.Pending, todolist.InProgress, todolist.Done},
								"description": "pending (the default), in_progress or done.",
							},
						},
						"required": []string{"text"},
					},
				},
			},
		},
		SessionScoped: true,
		Category:      "session",
		// Two writes of the list in one response apply in call order.
		Exclusive: true,
		// In the default set, and one of the coding tools.
		DefaultAllow: new(true),
		Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
			if call.Session == "" || sessionsDir == "" {
				return &toolspec.Result{IsError: true, ForLLM: todoNoSession}, nil
			}
			raw, given := call.Args["items"]
			if !given || raw == nil {
				items, err := todolist.Load(sessionsDir, call.Session)
				if err != nil {
					logger.WarnCF("tools", "Task list not read",
						map[string]any{"agent_id": call.AgentID, "session_key": call.Session, "error": err.Error()})
					return &toolspec.Result{IsError: true, ForLLM: todoUnread, Err: err}, nil //nolint:nilerr // the failure is the tool's answer
				}
				return &toolspec.Result{ForLLM: todolist.Render(items), Silent: true}, nil
			}
			items, err := todolist.Parse(raw)
			if err != nil {
				return &toolspec.Result{IsError: true, ForLLM: err.Error()}, nil //nolint:nilerr // a malformed list is the model's error, answered as a tool result
			}
			if err := todolist.Save(sessionsDir, call.Session, items, time.Now()); err != nil {
				logger.WarnCF("tools", "Task list not saved",
					map[string]any{"agent_id": call.AgentID, "session_key": call.Session, "error": err.Error()})
				return &toolspec.Result{IsError: true, ForLLM: todoFailed, Err: err}, nil //nolint:nilerr // the failure is the tool's answer
			}
			return &toolspec.Result{ForLLM: todolist.Render(items), Silent: true}, nil
		},
	}
}
