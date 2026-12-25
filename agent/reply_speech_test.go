/******************************************************************************
 * Copyright (c) 2026 Bison9 Software                                         *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agent

import (
	"context"
	"slices"
	"strings"
	"testing"

	"go.bison9.com/agent/modelspec"

	"go.bison9.com/agency/config"
)

// pcmFormat asks each speech API for raw PCM in its own terms.
func TestPCMFormat(t *testing.T) {
	for protocol, want := range map[string]string{
		"openai-chat":                "pcm",
		modelspec.ElevenLabsProtocol: "pcm_16000",
		modelspec.GeminiProtocol:     "",
	} {
		if got := pcmFormat(protocol); got != want {
			t.Errorf("pcmFormat(%s) = %q, want %q", protocol, got, want)
		}
	}
}

// SpeakReply goes down the Text to speech list as a speech call naming no
// model does: tts-1 (first, with its tts_defaults voice) answers MP3, which
// is refused, so gemini-tts (second) speaks. Bob, who has no speech grant,
// is served the same.
func TestSpeakReply_FallsBackDownTheList(t *testing.T) {
	e := newTaskHostEnv(t)
	e.sync()
	ctx := context.Background()
	for _, agentID := range []string{"alice", "bob"} {
		before := len(e.vendor.calls())
		sp, err := e.al.SpeakReply(ctx, agentID, "agent:"+agentID+":main", "Hello")
		if err != nil || sp.SampleRate != 16000 || !slices.Equal(sp.PCM, []byte{1, 0, 2, 0}) {
			t.Fatalf("%s: %+v, %v; want gemini-tts's PCM", agentID, sp, err)
		}
		calls := e.vendor.calls()[before:]
		if len(calls) != 2 || calls[0] != "/v1/audio/speech" || !strings.Contains(calls[1], ":generateContent") {
			t.Errorf("%s: calls = %v, want tts-1 then gemini-tts", agentID, calls)
		}
		bodies := e.vendor.bodiesSince(before)
		if !strings.Contains(bodies[0], `"response_format":"pcm"`) || !strings.Contains(bodies[0], `"voice":"alloy"`) {
			t.Errorf("%s: tts-1 body = %s, want pcm and its tts_defaults voice", agentID, bodies[0])
		}
	}
}

// A model that fails outright hands on to the next too; ElevenLabs is
// asked for pcm_16000 with its tts_defaults voice.
func TestSpeakReply_FailureHandsOn(t *testing.T) {
	e := newTaskHostEnv(t, func(c *config.Config) {
		c.TaskModels.TTSModels = []config.TTSTaskModel{
			{Model: "gemini-tts"},
			{Model: "eleven", TTSDefaults: &config.TTSDefaults{Voice: "v1"}},
		}
	})
	e.vendor.mu.Lock()
	e.vendor.fail[":generateContent"] = 500
	e.vendor.mu.Unlock()
	e.sync()
	sp, err := e.al.SpeakReply(context.Background(), "alice", "agent:alice:main", "Hi")
	if err != nil || sp.SampleRate != 16000 || !slices.Equal(sp.PCM, []byte{9, 0, 8, 0, 7, 0}) {
		t.Fatalf("SpeakReply = %+v, %v; want eleven's PCM", sp, err)
	}
	if calls := e.vendor.calls(); calls[len(calls)-1] != "/v1/text-to-speech/v1" {
		t.Errorf("calls = %v, want eleven with voice v1 last", calls)
	}
}

// With every model failing the last one's error is returned; with no model
// in the list none is called. ReplyAudioProblem says so from the
// configuration.
func TestSpeakReply_NoModelSpeaks(t *testing.T) {
	e := newTaskHostEnv(t, func(c *config.Config) {
		c.TaskModels.TTSModels = []config.TTSTaskModel{{Model: "tts-1", TTSDefaults: &config.TTSDefaults{Voice: "alloy"}}}
	})
	e.sync()
	ctx := context.Background()
	if _, err := e.al.SpeakReply(ctx, "alice", "agent:alice:main", "Hi"); err == nil ||
		err.Error() != "the model returned MP3 audio, not raw PCM" {
		t.Errorf("only an MP3 model = %v", err)
	}
	if got := e.al.ReplyAudioProblem(); got != "" {
		t.Errorf("ReplyAudioProblem with tts-1 = %q", got)
	}
	e.cfg.TaskModels.TTSModels = nil
	e.sync()
	before := len(e.vendor.calls())
	if _, err := e.al.SpeakReply(ctx, "alice", "agent:alice:main", "Hi"); err == nil ||
		!strings.HasPrefix(err.Error(), "no model in Text to speech was called") {
		t.Errorf("empty list = %v", err)
	}
	if calls := e.vendor.calls()[before:]; len(calls) != 0 {
		t.Errorf("empty list called %v", calls)
	}
	if got := e.al.ReplyAudioProblem(); got != "no model in Text to speech" {
		t.Errorf("ReplyAudioProblem with an empty list = %q", got)
	}
}

// VoiceRepliesOn follows the agent's voice_replies (absent: on) from the
// current configuration, not its speech grant.
func TestVoiceRepliesOn(t *testing.T) {
	e := newTaskHostEnv(t)
	if !e.al.VoiceRepliesOn("alice") || !e.al.VoiceRepliesOn("bob") {
		t.Error("absent voice_replies is off")
	}
	e.cfg.AgentByID("alice").VoiceReplies = new(false)
	e.cfg.AgentByID("bob").VoiceReplies = new(true)
	if e.al.VoiceRepliesOn("alice") || !e.al.VoiceRepliesOn("bob") {
		t.Errorf("alice (off) %v, bob (on) %v", e.al.VoiceRepliesOn("alice"), e.al.VoiceRepliesOn("bob"))
	}
	if !e.cfg.AgentByID("alice").TaskModels.TTS || e.cfg.AgentByID("bob").TaskModels != nil {
		t.Error("the speech grants changed")
	}
}

// mp3Frames is two MPEG-1 Layer III frames, 128 kbit/s at 44.1 kHz, no
// padding: 417 bytes each.
func mp3Frames() []byte {
	frame := make([]byte, 417)
	copy(frame, []byte{0xff, 0xfb, 0x90, 0x00})
	return append(slices.Clone(frame), frame...)
}

// Audio that is evidently not raw PCM, though the API was asked for PCM and
// named no media type, is refused, not played as noise; PCM whose first
// sample merely looks like an MPEG sync word is not.
func TestEncodedAudio(t *testing.T) {
	for name, c := range map[string]struct {
		data []byte
		want string
	}{
		"wav":               {[]byte("RIFF\x24\x00\x00\x00WAVEfmt "), "WAV"},
		"mp3 id3":           {[]byte("ID3\x04\x00\x00"), "MP3"},
		"mp3 frames":        {mp3Frames(), "MP3"},
		"ogg":               {[]byte("OggS\x00\x02"), "Ogg"},
		"flac":              {[]byte("fLaC\x00\x00"), "FLAC"},
		"one mp3 header":    {mp3Frames()[:417], ""},
		"pcm":               {[]byte{0x01, 0x00, 0xfe, 0xff, 0x00, 0x00}, ""},
		"silence":           {make([]byte, 64), ""},
		"short":             {[]byte{0xff}, ""},
		"first sample -1":   {append([]byte{0xff, 0xff}, make([]byte, 900)...), ""},
		"first sample -5":   {append([]byte{0xfb, 0xff, 0xfb, 0xff}, make([]byte, 900)...), ""},
		"sample -1 then -1": {[]byte{0xff, 0xff, 0xff, 0xff, 0x00, 0x00}, ""},
	} {
		if got := encodedAudio(c.data); got != c.want {
			t.Errorf("%s: encodedAudio = %q, want %q", name, got, c.want)
		}
	}
	// No first sample alone is taken for an encoded format.
	for v := -32768; v < 32768; v++ {
		b := append([]byte{byte(uint16(int16(v))), byte(uint16(int16(v)) >> 8)}, make([]byte, 1000)...)
		if got := encodedAudio(b); got != "" {
			t.Fatalf("PCM starting with sample %d refused as %s", v, got)
		}
	}
}

// An ElevenLabs model asked for pcm_16000 that answers MP3 with no media
// type is refused; audio declared PCM is never sniffed (Gemini's L16 that
// starts like two MPEG frames is accepted).
func TestSpeakReply_RefusesEncodedAudio(t *testing.T) {
	only := func(model, voice string) func(*config.Config) {
		return func(c *config.Config) {
			c.TaskModels.TTSModels = []config.TTSTaskModel{{Model: model, TTSDefaults: &config.TTSDefaults{Voice: voice}}}
		}
	}
	e := newTaskHostEnv(t, only("eleven", "v1"))
	e.vendor.mu.Lock()
	e.vendor.elevenAudio = []byte("ID3\x04\x00\x00fake-mp3")
	e.vendor.mu.Unlock()
	e.sync()
	_, err := e.al.SpeakReply(context.Background(), "alice", "agent:alice:main", "Hi")
	if err == nil || !strings.Contains(err.Error(), "the model returned MP3 audio, not raw PCM") {
		t.Errorf("SpeakReply = %v, want refused as MP3", err)
	}
	e.vendor.mu.Lock()
	e.vendor.elevenAudio = mp3Frames()
	e.vendor.mu.Unlock()
	if _, err = e.al.SpeakReply(context.Background(), "alice", "agent:alice:main", "Hi"); err == nil ||
		!strings.Contains(err.Error(), "MP3") {
		t.Errorf("undeclared MPEG frames = %v, want refused as MP3", err)
	}
	g := newTaskHostEnv(t, only("gemini-tts", "Kore"))
	g.vendor.mu.Lock()
	g.vendor.geminiAudio = mp3Frames()
	g.vendor.mu.Unlock()
	g.sync()
	sp, err := g.al.SpeakReply(context.Background(), "alice", "agent:alice:main", "Hi")
	if err != nil || len(sp.PCM) != len(mp3Frames()) {
		t.Errorf("declared PCM = %v, %v; want accepted unsniffed", sp, err)
	}
}

// bodiesSince is the request bodies the vendor received from call n on.
func (v *vendorServer) bodiesSince(n int) []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([]string(nil), v.bodies[n:]...)
}

// A model whose entry sets no voice on a provider that needs one is skipped
// without a call: tts-1 (OpenAI-style, no voice) is passed over for
// gemini-tts, which needs none. With only such models, nothing is called,
// the reply fails saying why, and ReplyAudioProblem (what hello-ok answers
// replyAudio from) is set.
func TestSpeakReply_SkipsEntryWithoutNeededVoice(t *testing.T) {
	e := newTaskHostEnv(t, func(c *config.Config) {
		c.TaskModels.TTSModels = []config.TTSTaskModel{{Model: "tts-1"}, {Model: "gemini-tts"}}
	})
	e.sync()
	ctx := context.Background()
	before := len(e.vendor.calls())
	sp, err := e.al.SpeakReply(ctx, "alice", "agent:alice:main", "Hello")
	if err != nil || sp.SampleRate != 16000 {
		t.Fatalf("SpeakReply = %+v, %v; want gemini-tts's PCM", sp, err)
	}
	if calls := e.vendor.calls()[before:]; len(calls) != 1 || !strings.Contains(calls[0], ":generateContent") {
		t.Errorf("calls = %v, want gemini-tts only", calls)
	}
	if got := e.al.ReplyAudioProblem(); got != "" {
		t.Errorf("ReplyAudioProblem with gemini-tts usable = %q", got)
	}

	e.cfg.TaskModels.TTSModels = []config.TTSTaskModel{{Model: "tts-1"}, {Model: "eleven", TTSDefaults: &config.TTSDefaults{Format: "pcm_16000"}}}
	e.sync()
	before = len(e.vendor.calls())
	if _, err = e.al.SpeakReply(ctx, "alice", "agent:alice:main", "Hello"); err == nil ||
		err.Error() != "eleven: no voice is set, and this provider needs one" {
		t.Errorf("SpeakReply with no usable model = %v", err)
	}
	if calls := e.vendor.calls()[before:]; len(calls) != 0 {
		t.Errorf("models without a voice were called: %v", calls)
	}
	if got := e.al.ReplyAudioProblem(); got != "no usable model in Text to speech" {
		t.Errorf("ReplyAudioProblem = %q, want no usable model", got)
	}
}
