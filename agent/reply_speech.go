/******************************************************************************
 * Copyright (c) 2026 Bison9 Software                                         *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime"
	"strings"
	"time"

	"go.bison9.com/agent/accounting"
	"go.bison9.com/agent/models"
	"go.bison9.com/agent/modelspec"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/internal/audit"
	"go.bison9.com/agency/logger"
	toolsagents "go.bison9.com/agency/tools/agents"
)

// ReplySpeech is a reply spoken for a device: 16-bit signed little-endian
// mono PCM at SampleRate.
type ReplySpeech struct {
	PCM        []byte
	SampleRate int
}

// ReplyAudioProblem says why no device voice reply can be spoken now, from
// the current configuration: "" when Text to speech has a usable model.
func (al *AgentLoop) ReplyAudioProblem() string {
	cfg := al.GetConfig()
	if cfg == nil {
		return errLoopNotReady.Error()
	}
	return cfg.VoiceReplyProblem()
}

// VoiceRepliesOn reports whether agentID's replies are spoken to the
// devices that ask for audio (config.Config.VoiceRepliesOn), from the
// current configuration.
func (al *AgentLoop) VoiceRepliesOn(agentID string) bool {
	cfg := al.GetConfig()
	return cfg != nil && cfg.VoiceRepliesOn(agentID)
}

// SpeakReply speaks a device reply's text as an agent_spawn speech call that
// names no model is made: down agentID's Text to speech list in order (a
// model in cooldown is not called), each model with its tts_defaults voice,
// until one answers with raw PCM; a model that fails, or answers in any
// other form, hands on to the next. A model whose entry sets no voice on a
// provider that needs one (config.TaskModelsConfig.TTSVoiceMissing) is
// skipped without a call. Each call is billed to agentID under the
// billing code and origin of its session sessionKey, its cost counted,
// logged and audited as a device voice reply. The model is asked for raw
// PCM in its API's terms. agentID needs no speech grant of its own.
func (al *AgentLoop) SpeakReply(ctx context.Context, agentID, sessionKey, text string) (*ReplySpeech, error) {
	cfg := al.GetConfig()
	if cfg == nil {
		return nil, errLoopNotReady
	}
	id := al.replyIdentity(ctx, agentID, sessionKey)
	h := &taskModelHost{al: al, id: id}
	chain := al.catalog.Set(agentID).Begin(taskPurpose(config.TaskUseTTS))

	var out *ReplySpeech
	var lastErr error
	_, _, doErr := chain.Do(ctx, func(ctx context.Context, c models.Candidate) error {
		if cfg.TaskModels.TTSVoiceMissing(c.Name, c.ProviderSpec.Protocol) {
			lastErr = errors.New(c.Name + ": " + config.TTSNoVoiceProblem)
			return lastErr
		}
		req := toolsagents.TaskModelRequest{Kind: toolsagents.TaskKindTTS, Prompt: text, Format: pcmFormat(c.ProviderSpec.Protocol)}
		start := al.clk().Now()
		o, err := h.call(ctx, cfg, chain, agentID, id, c.Name, &c.Spec, &c.ProviderSpec, req, nil)
		if o != nil && o.cost != nil {
			al.recordSpend(*o.cost)
		}
		var sp *ReplySpeech
		if err == nil {
			sp, err = replyPCM(o)
		}
		if err != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		fields := map[string]any{
			"agent_id": agentID, "kind": toolsagents.TaskKindTTS, "use": "device voice reply", "model": c.Name,
			"duration_ms": al.clk().Since(start).Milliseconds(),
		}
		if err != nil {
			msg := redactSecrets(err.Error())
			fields["outcome"], fields["error"] = "error", msg
			logger.InfoCF("agent", "Task model call", fields)
			h.audit(agentID, toolsagents.TaskKindTTS, c.Name, audit.OutcomeError, "device voice reply: "+msg)
			lastErr = errors.New(msg)
			return err
		}
		fields["outcome"], fields["usage"] = "ok", usageText(o.usage, nil)
		if o.cost != nil {
			fields["cost_usd"] = *o.cost
		}
		logger.InfoCF("agent", "Task model call", fields)
		h.audit(agentID, toolsagents.TaskKindTTS, c.Name, audit.OutcomeOK,
			fmt.Sprintf("device voice reply: %d characters, %s of audio", len([]rune(text)), pcmDuration(len(sp.PCM), sp.SampleRate)))
		out = sp
		return nil
	}, models.WithClassify(taskVerdict))

	switch {
	case doErr == nil:
		return out, nil
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case lastErr != nil:
		return nil, lastErr
	default:
		return nil, fmt.Errorf("no model in %s was called: %w", config.TaskUseTTS.Label(), doErr)
	}
}

// replyPCM is the speech a call returned as raw PCM with its rate, or why
// it is refused: audio in any other form would be played as noise.
func replyPCM(o *callOutput) (*ReplySpeech, error) {
	kind, rate := audioKind(o.audioType, o.format)
	var enc string
	if !declaresPCM(o.audioType) {
		// Sniffed only when the provider did not say it is PCM.
		enc = encodedAudio(o.audio)
	}
	if kind == "pcm" && enc == "" {
		return &ReplySpeech{PCM: o.audio[:len(o.audio)&^1], SampleRate: rate}, nil
	}
	if enc == "" {
		enc = orUnknownType(o.audioType)
	}
	return nil, fmt.Errorf("the model returned %s audio, not raw PCM", enc)
}

// replyIdentity is who a device voice reply is billed to: the agent that
// replied, with the billing code and origin of its session.
func (al *AgentLoop) replyIdentity(ctx context.Context, agentID, sessionKey string) accounting.Identity {
	if r := al.GetRegistry(); r != nil {
		if inst, ok := r.Get(agentID); ok && inst != nil {
			return al.identityFor(ctx, inst, sessionKey)
		}
	}
	id := al.identityOf(agentID, al.billingFor(ctx, nil, sessionKey))
	id.Origin = originOr(ctx, id.Origin)
	return id
}

// pcmFormat is the output format, in the API's own terms, that asks a
// speech API of protocol for raw 16-bit PCM: ElevenLabs at 16 kHz (no
// resampling needed), OpenAI-style "pcm" (24 kHz); Gemini returns PCM
// whatever is asked and takes no format.
func pcmFormat(protocol string) string {
	switch protocol {
	case modelspec.ElevenLabsProtocol:
		return "pcm_16000"
	case modelspec.GeminiProtocol:
		return ""
	default:
		return "pcm"
	}
}

// encodedAudio names the encoded format audio evidently is, by its first
// bytes: "" when it may be raw PCM. A provider that ignores the PCM asked
// for and names no media type would otherwise be played as noise. Only
// formats whose start cannot be mistaken for PCM are named: a magic
// number, or two consecutive valid MPEG audio frame headers.
func encodedAudio(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte("RIFF")):
		return "WAV"
	case bytes.HasPrefix(b, []byte("ID3")):
		return "MP3"
	case bytes.HasPrefix(b, []byte("OggS")):
		return "Ogg"
	case bytes.HasPrefix(b, []byte("fLaC")):
		return "FLAC"
	}
	if n := mpegFrameLen(b); n > 0 && mpegFrameLen(b[min(n, len(b)):]) > 0 {
		return "MP3"
	}
	return ""
}

// mpegBitrates are the MPEG audio bitrates in kbit/s by version (1, 2 and
// 2.5 share the second table) and layer (I, II, III), indexes 1 to 14.
var mpegBitrates = [2][3][15]int{
	{
		{0, 32, 64, 96, 128, 160, 192, 224, 256, 288, 320, 352, 384, 416, 448},
		{0, 32, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384},
		{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320},
	},
	{
		{0, 32, 48, 56, 64, 80, 96, 112, 128, 144, 160, 176, 192, 224, 256},
		{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160},
		{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160},
	},
}

// mpegFrameLen is the length of the MPEG audio frame whose header b starts
// with, or 0 when b does not start with a valid header.
func mpegFrameLen(b []byte) int {
	if len(b) < 4 || b[0] != 0xff || b[1]&0xe0 != 0xe0 {
		return 0
	}
	version, layerBits := (b[1]>>3)&3, (b[1]>>1)&3
	brIdx, srIdx, pad := int(b[2]>>4), int((b[2]>>2)&3), int((b[2]>>1)&1)
	if version == 1 || layerBits == 0 || brIdx == 0 || brIdx == 15 || srIdx == 3 {
		return 0
	}
	layer := 3 - int(layerBits) // 0: I, 1: II, 2: III
	rates := map[byte][3]int{3: {44100, 48000, 32000}, 2: {22050, 24000, 16000}, 0: {11025, 12000, 8000}}
	rate := rates[version][srIdx]
	table := 0
	if version != 3 {
		table = 1
	}
	bitrate := mpegBitrates[table][layer][brIdx] * 1000
	switch {
	case layer == 0:
		return (12*bitrate/rate + pad) * 4
	case layer == 2 && version != 3:
		return 72*bitrate/rate + pad
	default:
		return 144*bitrate/rate + pad
	}
}

// declaresPCM reports whether contentType is a provider's own statement
// that the audio is raw PCM: audio/L16 (Gemini sends it, with the rate).
// audio/pcm is not taken as one: the SDK fills it in from the format
// requested when a provider sends no media type (ElevenLabs), so it says
// nothing about what came back.
func declaresPCM(contentType string) bool {
	mt, _, err := mime.ParseMediaType(contentType)
	return err == nil && strings.EqualFold(mt, "audio/l16")
}

// pcmDuration is how long n bytes of 16-bit mono PCM at rate play for.
func pcmDuration(n, rate int) time.Duration {
	if rate <= 0 {
		return 0
	}
	return (time.Duration(n/2) * time.Second / time.Duration(rate)).Round(100 * time.Millisecond)
}

// orUnknownType is a media type for a message, "unknown" when empty.
func orUnknownType(t string) string {
	if t == "" {
		return "unknown"
	}
	return t
}
