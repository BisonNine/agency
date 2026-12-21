/******************************************************************************
 * Copyright (c) 2026 Bison9 Software                                         *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.bison9.com/agent/accounting"
	"go.bison9.com/agent/models"
	"go.bison9.com/agent/modelspec"

	"go.bison9.com/agency/internal/audit"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/providers"
	toolsagents "go.bison9.com/agency/tools/agents"
)

// ReplySpeech is a reply spoken for a device: 16-bit signed little-endian
// mono PCM at SampleRate.
type ReplySpeech struct {
	PCM        []byte
	SampleRate int
}

// ReplyAudioProblem says why model (channels.device.reply_audio.model: a
// model name or id) can't speak device voice replies now, from the current
// configuration; "" when it can.
func (al *AgentLoop) ReplyAudioProblem(model string) string {
	cfg := al.GetConfig()
	if cfg == nil {
		return errLoopNotReady.Error()
	}
	return cfg.ReplyAudioModelProblem(model)
}

// SpeakReply speaks a device reply's text with model (a name or id in Text
// to speech on the Task models page) and voice (empty: the model's
// tts_defaults voice), as agent_spawn's speech calls are made: one call on
// the model's chain (a model in cooldown is not called), billed to agentID
// under the billing code and origin of its session sessionKey, its cost
// counted, logged and audited as a task-model call. The model is asked for
// raw PCM in its API's terms; audio in any other form is refused.
func (al *AgentLoop) SpeakReply(ctx context.Context, agentID, sessionKey, model, voiceName, text string) (*ReplySpeech, error) {
	cfg := al.GetConfig()
	if cfg == nil {
		return nil, errLoopNotReady
	}
	if problem := cfg.ReplyAudioModelProblem(model); problem != "" {
		return nil, errors.New(problem)
	}
	name := cfg.ReplyAudioModelName(model)
	id := al.replyIdentity(ctx, agentID, sessionKey)
	h := &taskModelHost{al: al, id: id}
	req := toolsagents.TaskModelRequest{Kind: toolsagents.TaskKindTTS, Prompt: text, Voice: voiceName}
	chain := providers.ModelSet(al.catalog, name).Begin(models.Chat)

	start := al.clk().Now()
	var out *callOutput
	var callErr error
	_, _, doErr := chain.Do(ctx, func(ctx context.Context, c models.Candidate) error {
		req.Format = pcmFormat(c.ProviderSpec.Protocol)
		o, err := h.call(ctx, cfg, chain, agentID, id, c.Name, &c.Spec, &c.ProviderSpec, req, nil)
		if o != nil && o.cost != nil {
			al.recordSpend(*o.cost)
		}
		if err != nil {
			callErr = err
			return err
		}
		out = o
		return nil
	}, models.WithClassify(taskVerdict))
	fields := map[string]any{
		"agent_id": agentID, "kind": toolsagents.TaskKindTTS, "use": "device voice reply", "model": name,
		"duration_ms": al.clk().Since(start).Milliseconds(),
	}

	var err error
	switch {
	case doErr == nil:
		var rate int
		var kind string
		kind, rate = audioKind(out.audioType, out.format)
		if kind == "pcm" {
			pcm := out.audio[:len(out.audio)&^1]
			fields["outcome"], fields["usage"] = "ok", usageText(out.usage, nil)
			if out.cost != nil {
				fields["cost_usd"] = *out.cost
			}
			logger.InfoCF("agent", "Task model call", fields)
			h.audit(agentID, toolsagents.TaskKindTTS, name, audit.OutcomeOK,
				fmt.Sprintf("device voice reply: %d characters, %s of audio", len([]rune(text)), pcmDuration(len(pcm), rate)))
			return &ReplySpeech{PCM: pcm, SampleRate: rate}, nil
		}
		err = fmt.Errorf("the model returned %s audio, not raw PCM", orUnknownType(out.audioType))
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case callErr != nil:
		err = errors.New(redactSecrets(callErr.Error()))
	default:
		err = fmt.Errorf("model %s was not called: %w", name, doErr)
	}
	fields["outcome"], fields["error"] = "error", err.Error()
	logger.InfoCF("agent", "Task model call", fields)
	h.audit(agentID, toolsagents.TaskKindTTS, name, audit.OutcomeError, "device voice reply: "+err.Error())
	return nil, err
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
