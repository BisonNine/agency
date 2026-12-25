/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agent

import (
	"context"
	"strings"
	"time"

	"go.bison9.com/agent/accounting"
	"go.bison9.com/agent/models"
	"go.bison9.com/agent/modelspec"
	"go.bison9.com/agent/spawnllm"
	"go.bison9.com/agent/toolkit/untrusted"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/global"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/providers"
)

// visionClient is one vision-describe side-model: a one-shot chat call against
// a resolved provider+model that returns the model's text.
type visionClient interface {
	Complete(ctx context.Context, messages []spawnllm.Message) (visionReply, error)
}

// visionReply is the text a visionClient produced.
type visionReply struct {
	Content string
}

// providerVisionClient makes a describe call on one model's chat client
// from the catalogue. It reads and records no health: a describe call that
// fails moves on to the next vision model and leaves the model's cooldown as
// it was.
type providerVisionClient struct {
	catalog *models.Catalog
	// alias is the model's model_name, model its wire model id.
	alias string
	model string
	// workspace, when set, runs a CLI model isolated in it (a fresh
	// temporary agent's).
	workspace string
	// caller and ourProvider label the finish line: the agent the chain
	// belongs to and the model's provider name.
	caller      llmCaller
	ourProvider string
	// id is who the calls are billed to: the agent the chain belongs to;
	// billing names the code of a call (the turn's).
	id      accounting.Identity
	billing func(ctx context.Context) string
}

// Model returns the model name, used to label log lines.
func (c *providerVisionClient) Model() string { return c.model }

// client is the model's chat client and its release.
func (c *providerVisionClient) client() (spawnllm.LLMProvider, func(), error) {
	if c.workspace != "" {
		return providers.ModelSet(c.catalog, c.alias).Begin(models.Chat).Isolated(c.workspace).Client(c.alias)
	}
	return c.catalog.Client(c.alias)
}

func (c *providerVisionClient) Complete(ctx context.Context, messages []spawnllm.Message) (visionReply, error) {
	provider, release, err := c.client()
	if err != nil {
		return visionReply{}, err
	}
	defer release()
	// No response-format option: a describe call wants free-form prose, not a
	// JSON object.
	start := time.Now()
	id := c.id
	id.BillingCode = c.billing(ctx)
	id.Origin = originOr(ctx, id.Origin)
	resp, err := provider.Chat(ctx, id, messages, nil, c.model, nil)
	emitLLMFinishEvent(llmFinish{
		caller:         c.caller,
		kind:           llmKindVision,
		ourProvider:    c.ourProvider,
		ourModel:       c.alias,
		requestedModel: c.model,
		turnID:         turnIDFrom(ctx),
		elapsedMs:      time.Since(start).Milliseconds(),
		resp:           resp,
		err:            err,
	})
	if err != nil {
		return visionReply{}, err
	}
	return visionReply{Content: resp.Content}, nil
}

// buildVisionLLMClient resolves a configured vision model reference into a
// visionClient on the model's client in the catalogue. Unlike compression
// there is NO agent-primary last-resort fallback: the whole point is that
// the primary is text-only, so an unresolvable vision model is skipped
// (returns ok=false) rather than routed through the non-vision model. cfg is
// passed explicitly because this runs during agentBuilder, before al.cfg is
// swapped on reload.
func (al *AgentLoop) buildVisionLLMClient(cfg *config.Config, agent *AgentInstance, visionModelName string) (visionClient, bool) {
	alias, modelID, ok := resolveCompressModelTarget(cfg, visionModelName)
	if !ok {
		logger.WarnCF("agent", "vision model not found in enabled models; skipping", map[string]any{
			"agent_id":  agent.ID,
			"requested": visionModelName,
		})
		return nil, false
	}
	logger.DebugCF("agent", "vision model resolved", map[string]any{
		"agent_id":  agent.ID,
		"requested": visionModelName,
		"alias":     alias,
		"model":     modelID,
	})
	c := &providerVisionClient{
		catalog:     al.catalog,
		alias:       alias,
		model:       modelID,
		caller:      callerOf(agent),
		ourProvider: compressProviderName(cfg, alias),
		id:          agent.Identity(),
		billing:     func(ctx context.Context) string { return al.billingFor(ctx, agent, "") },
	}
	if agent.Spec.Fresh {
		c.workspace = agent.Workspace
	}
	return c, true
}

// wireVisionClients builds the agent's vision-describe chain from the Describe
// images list on the Task models page, in its order, and stores it on the
// instance. Called once per agent from agentBuilder (initial construction
// and config reload). An empty list leaves VisionClients empty, which keeps
// the feature off (images are dropped from dispatch, with a hidden-attachment
// note from messagesForModel).
func (al *AgentLoop) wireVisionClients(cfg *config.Config, agent *AgentInstance) {
	names := cfg.TaskModels.ModelsFor(config.TaskUseVision)
	var clients []visionClient
	effective := ""
	for _, name := range names {
		client, ok := al.buildVisionLLMClient(cfg, agent, name)
		if !ok {
			continue
		}
		if effective == "" {
			effective = name
		}
		clients = append(clients, client)
	}
	agent.VisionClients = clients
	agent.EffectiveVisionModel = effective
	if len(clients) > 0 {
		logger.InfoCF("agent", "vision describe model chain", map[string]any{
			"agent_id": agent.ID,
			"chain":    names,
		})
	}
}

// modelHasVision reports whether the named model (by alias / model_name) is
// vision-capable. Unknown models and lookup errors are treated as text-only,
// matching messagesForModel's default.
func (al *AgentLoop) modelHasVision(modelKey string) bool {
	mc, err := al.GetConfig().GetModelConfig(modelKey)
	if err != nil || mc == nil {
		return false
	}
	return mc.Vision == modelspec.VisionUserMessage || mc.Vision == modelspec.VisionToolResponse
}

// visionDescribeSystemPrompt instructs the side-model to produce a description a
// text-only model can consume.
const visionDescribeSystemPrompt = "You are a vision assistant for a text-only model. " +
	"Describe the following image(s) accurately. " +
	"If the image contains text (a screenshot, document, sign, code, error message), " +
	"transcribe the text verbatim and completely — the text content is more important " +
	"than visual description. Otherwise describe the visual content concisely. " +
	"If a focus is given, prioritize it."

// The vision side-model's request: the instruction, always first, then the
// labels under which Agency gives the focus (describeToolImages).
const (
	visionDescribeInstruction = "Describe the image(s). Transcribe any text in them verbatim."
	visionUserRequestLabel    = "The user's request, which says what matters in the image(s):"
	visionToolTextLabel       = "What the tool that returned the image(s) said with them:"
)

// describeImages dispatches the given image data URIs to the agent's vision
// side-model chain for a one-shot text description. focus (optional) steers what
// to describe; it follows the instruction. Returns (description, true) on the first client that yields
// non-empty text; (\"\", false) when no vision model is configured or every
// client fails — the caller then degrades gracefully. A describe failure never
// breaks the turn.
func (al *AgentLoop) describeImages(ctx context.Context, agent *AgentInstance, images []string, focus string) (string, bool) {
	// A human agent has no vision chain; its conversation never reaches a model.
	if agent == nil || agent.HumanModel != "" || len(agent.VisionClients) == 0 || len(images) == 0 {
		return "", false
	}

	userContent := visionDescribeInstruction
	if f := strings.TrimSpace(focus); f != "" {
		userContent += "\n\n" + f
	}
	msgs := []spawnllm.Message{
		{Role: "system", Content: visionDescribeSystemPrompt},
		{Role: "user", Content: userContent, Media: images},
	}

	for _, client := range agent.VisionClients {
		model := ""
		if m, ok := client.(interface{ Model() string }); ok {
			model = m.Model()
		}
		logger.InfoCF("agent", "vision describe: dispatching", map[string]any{
			"agent_id": agent.ID,
			"model":    model,
			"images":   len(images),
		})
		reply, err := client.Complete(ctx, msgs)
		if err != nil {
			logger.WarnCF("agent", "vision describe failed; trying next", map[string]any{
				"agent_id": agent.ID,
				"model":    model,
				"error":    err.Error(),
			})
			continue
		}
		desc := strings.TrimSpace(reply.Content)
		if desc == "" {
			logger.WarnCF("agent", "vision describe returned empty; trying next", map[string]any{
				"agent_id": agent.ID,
				"model":    model,
			})
			continue
		}
		logger.InfoCF("agent", "vision describe: ok", map[string]any{
			"agent_id": agent.ID,
			"model":    model,
			"chars":    len(desc),
		})
		return desc, true
	}
	return "", false
}

// describeInboundMedia implements Flow B: when the agent's primary model is
// text-only and a vision side-model is configured, an inbound image on the user
// message is described ONCE at ingest — the description is folded into the
// message text and the image Media is cleared, so the stored message (and every
// dispatch iteration) carries usable text instead of an image the model cannot
// see. Vision-capable primaries are left untouched (the normal path handles the
// image). No-op when vision is not configured or there is no image to describe.
func (al *AgentLoop) describeInboundMedia(ctx context.Context, agent *AgentInstance, userMsg *spawnllm.Message) {
	if agent == nil || len(agent.VisionClients) == 0 || len(userMsg.Media) == 0 {
		return
	}
	if al.modelHasVision(agent.Model) {
		return
	}
	dataURIs := al.resolveImageDataURIs(userMsg.Media)
	if len(dataURIs) == 0 {
		return
	}
	desc, ok := al.describeImages(ctx, agent, dataURIs, "")
	if !ok {
		return
	}
	base := strings.TrimSpace(userMsg.Content)
	if base != "" {
		base += "\n\n"
	}
	userMsg.Content = base + "[Image(s) the user shared, described for you; use the description as what the images show:]\n" + untrusted.Wrap(global.SourceImageDescription, desc)
	userMsg.Media = nil
	logger.InfoCF("agent", "described inbound image(s) for non-vision model", map[string]any{
		"agent_id": agent.ID,
		"model":    agent.Model,
		"images":   len(dataURIs),
	})
}
