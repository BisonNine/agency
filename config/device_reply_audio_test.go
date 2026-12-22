/******************************************************************************
 * Copyright (c) 2026 Bison9 Software                                         *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package config

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"go.bison9.com/agent/modelspec"
)

// Absent, max_seconds is its default; 0 is no limit.
func TestDeviceReplyAudioMaxSeconds(t *testing.T) {
	var d DeviceChannelConfig
	if d.ReplyAudioMaxSeconds() != DefaultReplyAudioMaxSeconds || DefaultReplyAudioMaxSeconds != 120 {
		t.Errorf("absent: max %d, default %d; want 120", d.ReplyAudioMaxSeconds(), DefaultReplyAudioMaxSeconds)
	}
	d.ReplyAudio = &DeviceReplyAudioConfig{MaxSeconds: new(0)}
	if d.ReplyAudioMaxSeconds() != 0 {
		t.Errorf("set to 0: max %d", d.ReplyAudioMaxSeconds())
	}
}

// replyAudioTestConfig has a speech model "tts", a disabled one "tts-off"
// (both OpenAI-style, which need a voice), a Gemini one "gemini-tts", which
// needs none, and a CLI model "cc", whose provider can't speak.
func replyAudioTestConfig() *Config {
	cfg := taskModelsTestConfig()
	cfg.Providers = append(cfg.Providers, modelspec.Provider{Name: "google", Protocol: modelspec.GeminiProtocol, APIKey: "gk-test-0123456789"})
	cfg.Models = append(cfg.Models,
		modelspec.Model{ModelName: "tts", Model: "gpt-4o-mini-tts", Provider: "openai", Enabled: true},
		modelspec.Model{ModelName: "tts-off", Model: "tts-1", Provider: "openai", Enabled: false},
		modelspec.Model{ModelName: "gemini-tts", Model: "gemini-tts", Provider: "google", Enabled: true},
	)
	return cfg
}

// Voice replies need one usable model in Text to speech, in any position.
func TestVoiceReplyProblem(t *testing.T) {
	for _, c := range []struct {
		name string
		tts  []TTSTaskModel
		want string
	}{
		{"empty", nil, "no model in Text to speech"},
		{"blank entry only", []TTSTaskModel{{Model: " "}}, "no model in Text to speech"},
		{"none usable", []TTSTaskModel{{Model: "tts-off"}, {Model: "cc"}, {Model: "ghost"}}, "no usable model in Text to speech"},
		{"usable first", []TTSTaskModel{{Model: "tts", TTSDefaults: &TTSDefaults{Voice: "alloy"}}}, ""},
		{"usable second", []TTSTaskModel{{Model: "tts-off"}, {Model: "tts", TTSDefaults: &TTSDefaults{Voice: "alloy"}}}, ""},
		{"no voice where one is needed", []TTSTaskModel{{Model: "tts", TTSDefaults: &TTSDefaults{Format: "pcm"}}}, "no usable model in Text to speech"},
		{"gemini needs no voice", []TTSTaskModel{{Model: "tts"}, {Model: "gemini-tts"}}, ""},
	} {
		cfg := replyAudioTestConfig()
		cfg.TaskModels.TTSModels = c.tts
		if got := cfg.VoiceReplyProblem(); got != c.want {
			t.Errorf("%s: VoiceReplyProblem = %q, want %q", c.name, got, c.want)
		}
	}
}

// voice_replies is on unless false; a human agent's replies are never
// spoken; the speech grant plays no part.
func TestVoiceRepliesOn(t *testing.T) {
	var none *AgentConfig
	if !none.VoiceRepliesOn() {
		t.Error("an agent with no entry is off")
	}
	cfg := replyAudioTestConfig()
	cfg.Providers = append(cfg.Providers, modelspec.Provider{Name: "People", Protocol: HumanProtocol})
	cfg.Models = append(cfg.Models, modelspec.Model{ModelName: "Bob (human)", Model: "bob", Provider: "People", Enabled: true})
	cfg.Agents.List = []AgentConfig{
		{ID: "alice", Name: "Alice", Default: true},
		{ID: "alice-on", VoiceReplies: new(true)},
		{ID: "alice-off", VoiceReplies: new(false), TaskModels: &AgentTaskModels{TTS: true}},
		{ID: "bob", Name: "Bob", Models: []string{"Bob (human)"}},
	}
	for id, want := range map[string]bool{"alice": true, "ALICE": true, "alice-on": true, "alice-off": false, "bob": false, "unlisted": true} {
		if got := cfg.VoiceRepliesOn(id); got != want {
			t.Errorf("VoiceRepliesOn(%s) = %v, want %v", id, got, want)
		}
	}
}

// voice_replies survives a save and a load: absent stays absent, true and
// false are kept.
func TestStore_VoiceRepliesRoundTrip(t *testing.T) {
	s := newTestStore(t)
	if err := s.Update(func(c *Config) error {
		c.Agents.List = append(c.Agents.List, AgentConfig{ID: "alice", VoiceReplies: new(false)}, AgentConfig{ID: "bob", VoiceReplies: new(true)})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Agents struct {
			List []map[string]any `json:"list"`
		} `json:"agents"`
	}
	if err = json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"main": nil, "alice": false, "bob": true}
	for _, a := range doc.Agents.List {
		id, _ := a["id"].(string) //nolint:errcheck // a missing id fails below
		if got, ok := a["voice_replies"]; got != want[id] || ok != (want[id] != nil) {
			t.Errorf("%s: voice_replies in the file = %v (present %v), want %v", id, got, ok, want[id])
		}
	}
	loaded, err := LoadConfig(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	for id, on := range map[string]bool{"main": true, "alice": false, "bob": true} {
		if got := loaded.VoiceRepliesOn(id); got != on {
			t.Errorf("after load VoiceRepliesOn(%s) = %v, want %v", id, got, on)
		}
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

// A config.json that still has the removed reply_audio.model and .voice
// loads (they are reported as unknown keys, as any key the schema lacks),
// keeping max_seconds; a save does not write them back.
func TestLoad_RemovedReplyAudioKeys(t *testing.T) {
	s := newTestStore(t)
	raw, err := os.ReadFile(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err = json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	channels, _ := doc["channels"].(map[string]any) //nolint:errcheck // checked below
	dev, _ := channels["device"].(map[string]any)   //nolint:errcheck // checked below
	if dev == nil {
		t.Fatalf("no channels.device in %s", raw)
	}
	dev["reply_audio"] = map[string]any{"model": "tts-1", "voice": "alloy", "max_seconds": 30}
	if raw, err = json.Marshal(doc); err != nil {
		t.Fatal(err)
	}
	if got := unknownConfigKeys(doc); len(got) != 2 || got[0] != "channels.device.reply_audio.model" || got[1] != "channels.device.reply_audio.voice" {
		t.Errorf("unknown keys = %v, want the two removed ones", got)
	}
	if err = os.WriteFile(s.Path(), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(s.Path())
	if err != nil {
		t.Fatalf("load with the removed keys: %v", err)
	}
	if got := cfg.Channels.Device.ReplyAudioMaxSeconds(); got != 30 {
		t.Errorf("max_seconds = %d, want 30", got)
	}
	if err = SaveConfig(s.Path(), cfg); err != nil {
		t.Fatal(err)
	}
	if raw, err = os.ReadFile(s.Path()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"voice": "alloy"`) || strings.Contains(string(raw), `"model": "tts-1"`) {
		t.Errorf("a save wrote the removed keys back: %s", raw)
	}
}
