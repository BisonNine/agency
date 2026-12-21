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
	if err == nil || !strings.Contains(err.Error(), "the model returned audio/mpeg audio, not raw PCM") {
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
