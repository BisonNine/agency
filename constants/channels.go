/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Package constants provides shared constants across the codebase.
package constants

// internalChannels defines channels that are used for internal communication
// and should not be exposed to external users or recorded as last active channel.
var internalChannels = map[string]struct{}{
	"cli":      {},
	"system":   {},
	"subagent": {},
	"recovery": {},
	// AgentMessageChannel carries agent-to-agent asks: their replies go back
	// to the asker, never to a channel.
	AgentMessageChannel: {},
}

// AgentMessageChannel is the channel of a turn started by an ask (an
// agent_message with a wait, /ask, or the forum): the final reply is handed
// to the asker and anything else the turn publishes on it is dropped.
const AgentMessageChannel = "agent_message"

// SubagentChannel is the channel of a sub-agent's turn: its final reply is
// the result handed to the agent that spawned it.
const SubagentChannel = "subagent"

// RepliesToAgent reports whether a turn on channel answers another agent (an
// ask or a sub-agent task) rather than a chat.
func RepliesToAgent(channel string) bool {
	return channel == AgentMessageChannel || channel == SubagentChannel
}

// IsInternalChannel returns true if the channel is an internal channel.
func IsInternalChannel(channel string) bool {
	_, found := internalChannels[channel]
	return found
}
