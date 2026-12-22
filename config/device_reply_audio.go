/******************************************************************************
 * Copyright (c) 2026 Bison9 Software                                         *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package config

import (
	"errors"
)

// DeviceReplyAudioConfig is channels.device.reply_audio: the length limit of
// the voice replies spoken to the devices that ask for them. Voice replies
// themselves need no setting: they are spoken with the Text to speech list
// of the Task models page, for every agent whose voice_replies is not off.
type DeviceReplyAudioConfig struct {
	// MaxSeconds caps the spoken length of one reply. Absent is
	// DefaultReplyAudioMaxSeconds; 0 is no limit; negative is refused at
	// load and on save.
	MaxSeconds *int `json:"max_seconds,omitempty"`
}

// DefaultReplyAudioMaxSeconds is the default of
// channels.device.reply_audio.max_seconds.
const DefaultReplyAudioMaxSeconds = 120

// ReplyAudioMaxSeconds is reply_audio.max_seconds with absent at its
// default; 0 means no limit.
func (d DeviceChannelConfig) ReplyAudioMaxSeconds() int {
	if d.ReplyAudio == nil || d.ReplyAudio.MaxSeconds == nil {
		return DefaultReplyAudioMaxSeconds
	}
	return *d.ReplyAudio.MaxSeconds
}

// validateReplyAudio refuses a negative max_seconds.
func (d DeviceChannelConfig) validateReplyAudio() error {
	if d.ReplyAudio != nil && d.ReplyAudio.MaxSeconds != nil && *d.ReplyAudio.MaxSeconds < 0 {
		return errors.New("channels.device.reply_audio.max_seconds must be 0 (no limit) or more.") //nolint:staticcheck // ST1005: user-facing sentence
	}
	return nil
}

// VoiceReplyProblem says why device voice replies can't be spoken, judged
// from the configuration alone: "" when Text to speech on the Task models
// page has a model TaskModelProblem finds nothing wrong with.
func (c *Config) VoiceReplyProblem() string {
	names := c.TaskModels.ModelsFor(TaskUseTTS)
	if len(names) == 0 {
		return "no model in " + TaskUseTTS.Label()
	}
	for _, name := range names {
		if c.TaskModelProblem(name, TaskUseTTS) == "" {
			return ""
		}
	}
	return "no usable model in " + TaskUseTTS.Label()
}

// VoiceRepliesOn reports whether the agent's replies are spoken to the
// devices that ask for audio: voice_replies, absent meaning on. A nil agent
// (one with no agents.list entry) has the default.
func (a *AgentConfig) VoiceRepliesOn() bool {
	return a == nil || a.VoiceReplies == nil || *a.VoiceReplies
}

// VoiceRepliesOn reports whether agentID's replies are spoken to the devices
// that ask for audio: its switch is on and it is not a human agent (no model
// ever sees a person's conversation, so a person's replies are not spoken).
func (c *Config) VoiceRepliesOn(agentID string) bool {
	return c.AgentByID(agentID).VoiceRepliesOn() && !c.IsHumanAgent(agentID)
}
