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

// SpeakReply returns raw PCM with its rate from a model that gives it, by
// name; refuses audio in another form and a model not in Text to
// speech; and needs no speech permission of the agent (Bob has none).
func TestSpeakReply(t *testing.T) {
	e := newTaskHostEnv(t)
	e.sync()
	ctx := context.Background()

	sp, err := e.al.SpeakReply(ctx, "bob", "agent:bob:main", "gemini-tts", "", "Hello Bob")
	if err != nil || sp.SampleRate != 16000 || !slices.Equal(sp.PCM, []byte{1, 0, 2, 0}) {
		t.Fatalf("gemini: %+v, %v", sp, err)
	}

	sp, err = e.al.SpeakReply(ctx, "alice", "agent:alice:main", "eleven", "", "Hi")
	if err != nil || sp.SampleRate != 16000 || !slices.Equal(sp.PCM, []byte{9, 0, 8, 0, 7, 0}) {
		t.Fatalf("eleven: %+v, %v", sp, err)
	}
	if calls := e.vendor.calls(); calls[len(calls)-1] != "/v1/text-to-speech/v1" {
		t.Errorf("eleven path = %v", calls)
	}

	// The OpenAI-style model is asked for pcm with the call's voice; the
	// fake answers MP3, which is refused.
	_, err = e.al.SpeakReply(ctx, "alice", "agent:alice:main", "tts-1", "nova", "Hi")
	if err == nil || !strings.Contains(err.Error(), "the model returned MP3 audio, not raw PCM") {
		t.Errorf("mp3 = %v, want refused", err)
	}
	if body := e.vendor.lastBody(); !strings.Contains(body, `"response_format":"pcm"`) || !strings.Contains(body, `"voice":"nova"`) {
		t.Errorf("speech body = %s, want pcm and the voice", body)
	}

	if _, err = e.al.SpeakReply(ctx, "alice", "agent:alice:main", "chat-a", "", "Hi"); err == nil ||
		err.Error() != "not in Text to speech on the Task models page" {
		t.Errorf("chat model = %v", err)
	}
	if got := e.al.ReplyAudioProblem("chat-a"); got != "not in Text to speech on the Task models page" {
		t.Errorf("ReplyAudioProblem(chat-a) = %q", got)
	}
	if got := e.al.ReplyAudioProblem("eleven"); got != "" {
		t.Errorf("ReplyAudioProblem(eleven) = %q", got)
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
	e := newTaskHostEnv(t)
	e.vendor.mu.Lock()
	e.vendor.elevenAudio = []byte("ID3\x04\x00\x00fake-mp3")
	e.vendor.mu.Unlock()
	e.sync()
	_, err := e.al.SpeakReply(context.Background(), "alice", "agent:alice:main", "eleven", "", "Hi")
	if err == nil || !strings.Contains(err.Error(), "the model returned MP3 audio, not raw PCM") {
		t.Errorf("SpeakReply = %v, want refused as MP3", err)
	}
	e.vendor.mu.Lock()
	e.vendor.elevenAudio = mp3Frames()
	e.vendor.geminiAudio = mp3Frames()
	e.vendor.mu.Unlock()
	if _, err = e.al.SpeakReply(context.Background(), "alice", "agent:alice:main", "eleven", "", "Hi"); err == nil ||
		!strings.Contains(err.Error(), "MP3") {
		t.Errorf("undeclared MPEG frames = %v, want refused as MP3", err)
	}
	sp, err := e.al.SpeakReply(context.Background(), "alice", "agent:alice:main", "gemini-tts", "", "Hi")
	if err != nil || len(sp.PCM) != len(mp3Frames()) {
		t.Errorf("declared PCM = %v, %v; want accepted unsniffed", sp, err)
	}
}
