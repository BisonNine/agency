/******************************************************************************
 * Copyright (c) 2026 Bison9 Software                                         *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package config

import (
	"errors"
	"strings"
)

// DeviceReplyAudioConfig is channels.device.reply_audio: voice replies for
// the devices that declare they can play them. Off unless Model is set.
type DeviceReplyAudioConfig struct {
	// Model names the text-to-speech model, by its model name or its
	// 6-character id; it must be in Text to speech on the Task models page.
	Model string `json:"model,omitempty"`
	// Voice is the voice to speak with; empty uses the model's tts_defaults
	// voice.
	Voice string `json:"voice,omitempty"`
	// MaxSeconds caps the spoken length of one reply. Absent is
	// DefaultReplyAudioMaxSeconds; 0 is no limit; negative is refused at
	// load and on save.
	MaxSeconds *int `json:"max_seconds,omitempty"`
}

// DefaultReplyAudioMaxSeconds is the default of
// channels.device.reply_audio.max_seconds.
const DefaultReplyAudioMaxSeconds = 120

// replyAudioModelSite is how messages and the model reference sites name
// channels.device.reply_audio.model.
const replyAudioModelSite = "channels.device.reply_audio.model"

// ReplyAudioModel is reply_audio.model, trimmed; "" when voice replies are
// off.
func (d DeviceChannelConfig) ReplyAudioModel() string {
	if d.ReplyAudio == nil {
		return ""
	}
	return strings.TrimSpace(d.ReplyAudio.Model)
}

// ReplyAudioVoice is reply_audio.voice, trimmed.
func (d DeviceChannelConfig) ReplyAudioVoice() string {
	if d.ReplyAudio == nil {
		return ""
	}
	return strings.TrimSpace(d.ReplyAudio.Voice)
}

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

// ReplyAudioModelName resolves value, a reply_audio.model (a model name or
// a model id), to the model's name: the model whose id it is, else value
// itself, trimmed.
func (c *Config) ReplyAudioModelName(value string) string {
	value = strings.TrimSpace(value)
	if name, ok := c.ModelNameByID(value); ok {
		return name
	}
	return value
}

// ReplyAudioProblem says why device voice replies can't be spoken with the
// configured model, judged from the configuration alone: "" when they are
// off (no model) or the model can be used. The model must be in Text to
// speech on the Task models page, and TaskModelProblem must find nothing.
func (c *Config) ReplyAudioProblem() string {
	value := c.Channels.Device.ReplyAudioModel()
	if value == "" {
		return ""
	}
	return c.ReplyAudioModelProblem(value)
}

// ReplyAudioModelProblem is ReplyAudioProblem for the reply_audio.model
// value (a model name or id); a blank value names no model.
func (c *Config) ReplyAudioModelProblem(value string) string {
	if strings.TrimSpace(value) == "" {
		return "no model is set"
	}
	return c.replyAudioProblemFor(c.ReplyAudioModelName(value))
}

// replyAudioProblemFor is ReplyAudioProblem for the model named name.
func (c *Config) replyAudioProblemFor(name string) string {
	if !c.TaskModels.Has(name, TaskUseTTS) {
		return "not in " + TaskUseTTS.Label() + " on the Task models page"
	}
	return c.TaskModelProblem(name, TaskUseTTS)
}

// newReplyAudioProblems is Store.Update's refusal of a reply_audio model
// that can't speak, only when this update brings the problem about (as for
// the other model rules, one already in the file does not block an
// unrelated save). A model that does not exist at all is
// newDanglingModelReferences' to refuse.
func newReplyAudioProblems(before, next *Config) []error {
	type problem struct{ model, reason string }
	of := func(c *Config) []problem {
		value := c.Channels.Device.ReplyAudioModel()
		if value == "" {
			return nil
		}
		name := c.ReplyAudioModelName(value)
		if p := c.replyAudioProblemFor(name); p != "" && p != "not on the Models page" {
			return []problem{{name, p}}
		}
		return nil
	}
	return newProblems(of(before), of(next), func(p problem) problem { return p },
		func(p problem) error {
			return errors.New("Device voice replies can't use model " + p.model + ": " + p.reason + ".")
		})
}
