/******************************************************************************
 * Copyright (c) 2026 Bison9 Software                                         *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package config

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"go.bison9.com/agent/modelspec"
)

// Absent, the section is off with the defaults; max_seconds 0 is no limit.
func TestDeviceReplyAudioAccessors(t *testing.T) {
	var d DeviceChannelConfig
	if d.ReplyAudioModel() != "" || d.ReplyAudioVoice() != "" || d.ReplyAudioMaxSeconds() != DefaultReplyAudioMaxSeconds {
		t.Errorf("absent: model %q voice %q max %d", d.ReplyAudioModel(), d.ReplyAudioVoice(), d.ReplyAudioMaxSeconds())
	}
	if DefaultReplyAudioMaxSeconds != 120 {
		t.Errorf("default max_seconds = %d, want 120", DefaultReplyAudioMaxSeconds)
	}
	d.ReplyAudio = &DeviceReplyAudioConfig{Model: " tts ", Voice: " nova ", MaxSeconds: new(0)}
	if d.ReplyAudioModel() != "tts" || d.ReplyAudioVoice() != "nova" || d.ReplyAudioMaxSeconds() != 0 {
		t.Errorf("set: model %q voice %q max %d", d.ReplyAudioModel(), d.ReplyAudioVoice(), d.ReplyAudioMaxSeconds())
	}
}

// replyAudioTestConfig has a speech model "tts" (in Text to speech) and a
// chat model "m" that is not.
func replyAudioTestConfig() *Config {
	cfg := taskModelsTestConfig()
	cfg.Models = append(cfg.Models,
		modelspec.Model{ModelName: "tts", Model: "gpt-4o-mini-tts", Provider: "openai", Enabled: true},
		modelspec.Model{ModelName: "tts-off", Model: "tts-1", Provider: "openai", Enabled: false},
	)
	cfg.TaskModels.TTSModels = []TTSTaskModel{{Model: "tts"}, {Model: "tts-off"}, {Model: "cc"}}
	cfg.assignModelIDs(nil)
	return cfg
}

func TestReplyAudioProblem(t *testing.T) {
	cfg := replyAudioTestConfig()
	id := cfg.Models[slices.IndexFunc(cfg.Models, func(m modelspec.Model) bool { return m.ModelName == "tts" })].ID
	for _, c := range []struct{ value, want string }{
		{"", ""},
		{"tts", ""},
		{id, ""},
		{"m", "not in Text to speech on the Task models page"},
		{"nope", "not in Text to speech on the Task models page"},
		{"tts-off", "disabled on the Models page"},
	} {
		cfg.Channels.Device.ReplyAudio = &DeviceReplyAudioConfig{Model: c.value}
		if got := cfg.ReplyAudioProblem(); got != c.want {
			t.Errorf("ReplyAudioProblem(%q) = %q, want %q", c.value, got, c.want)
		}
	}
	if got := cfg.ReplyAudioModelName(id); got != "tts" {
		t.Errorf("ReplyAudioModelName(id) = %q, want tts", got)
	}
	if got := cfg.ReplyAudioModelProblem(" "); got != "no model is set" {
		t.Errorf("ReplyAudioModelProblem(blank) = %q", got)
	}
}

// A negative max_seconds is refused at load and on save; 0 and more are
// accepted.
func TestStore_ReplyAudioMaxSecondsValidated(t *testing.T) {
	s := newTestStore(t)
	err := s.Update(func(c *Config) error {
		c.Channels.Device.ReplyAudio = &DeviceReplyAudioConfig{MaxSeconds: new(-1)}
		return nil
	})
	var ve *ValidationError
	if !errors.As(err, &ve) || !strings.Contains(err.Error(), "reply_audio.max_seconds must be 0") {
		t.Errorf("Update with a negative max_seconds = %v, want a ValidationError", err)
	}
	if s.Current().Channels.Device.ReplyAudio != nil {
		t.Error("a refused update was applied")
	}
	for _, n := range []int{0, 30} {
		if err := s.Update(func(c *Config) error {
			c.Channels.Device.ReplyAudio = &DeviceReplyAudioConfig{MaxSeconds: new(n)}
			return nil
		}); err != nil {
			t.Errorf("max_seconds %d refused: %v", n, err)
		}
	}
}

// A save that points voice replies at a model that can't speak is refused;
// a usable one is accepted; a problem already there does not block an
// unrelated save.
func TestStore_ReplyAudioModelRefused(t *testing.T) {
	s := newTestStore(t)
	if err := s.Update(func(c *Config) error {
		c.Models = append(c.Models, modelspec.Model{ModelName: "tts", Model: "tts-1", Provider: "openai", Enabled: true})
		c.TaskModels.TTSModels = []TTSTaskModel{{Model: "tts"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	err := s.Update(func(c *Config) error {
		c.Channels.Device.ReplyAudio = &DeviceReplyAudioConfig{Model: "m"}
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "Device voice replies can't use model m: not in Text to speech on the Task models page.") {
		t.Errorf("Update with a chat model = %v", err)
	}
	if err = s.Update(func(c *Config) error {
		c.Channels.Device.ReplyAudio = &DeviceReplyAudioConfig{Model: "tts"}
		return nil
	}); err != nil {
		t.Fatalf("a usable model was refused: %v", err)
	}
	// Taking the model out of Text to speech makes the problem: refused.
	err = s.Update(func(c *Config) error {
		c.TaskModels.TTSModels = nil
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "Device voice replies can't use model tts") {
		t.Errorf("removing the model from Text to speech = %v, want refused", err)
	}
	// A model that does not exist is refused as a dangling reference.
	if err := s.Update(func(c *Config) error {
		c.Channels.Device.ReplyAudio.Model = "ghost"
		return nil
	}); err == nil || !strings.Contains(err.Error(), "channels.device.reply_audio.model") {
		t.Errorf("a missing model = %v, want refused naming the key", err)
	}
}

// reply_audio.model is a model reference: listed, followed by a rename and
// blanked when its model is gone; an id is left alone.
func TestReplyAudioModelReference(t *testing.T) {
	cfg := replyAudioTestConfig()
	cfg.Channels.Device.ReplyAudio = &DeviceReplyAudioConfig{Model: "tts", Voice: "nova"}
	if got := cfg.ModelReferences("tts"); !slices.Contains(got, "channels.device.reply_audio.model") {
		t.Fatalf("ModelReferences(tts) = %v", got)
	}
	cfg.RenameModelReferences("tts", "speech")
	if got := cfg.Channels.Device.ReplyAudio.Model; got != "speech" {
		t.Errorf("after rename model = %q, want speech", got)
	}
	cfg.Channels.Device.ReplyAudio.Model = "ghost"
	removed := cfg.PruneDanglingModelReferences()
	if !slices.ContainsFunc(removed, func(r DanglingModelReference) bool {
		return r.Site == "channels.device.reply_audio.model" && r.Alias == "ghost"
	}) {
		t.Errorf("prune removed %v, want the reply_audio model", removed)
	}
	if got := cfg.Channels.Device.ReplyAudio; got.Model != "" || got.Voice != "nova" {
		t.Errorf("after prune = %+v, want the model blank, the voice kept", got)
	}
	id := cfg.Models[0].ID
	cfg.Channels.Device.ReplyAudio.Model = id
	if errs, _ := cfg.ValidateModelReferences(); len(errs) != 0 {
		t.Errorf("a model id is reported dangling: %v", errs)
	}
}
