# Providers, models and fallback

This page explains how Agency picks a model for each request and what happens when a model fails.

## Providers and models

A **provider** is a named endpoint. It holds what is shared by everything reached through it:

| Field | Config key | Meaning |
|---|---|---|
| Name | `name` | A unique name. Models refer to the provider by it. |
| Protocol | `protocol` | The wire protocol: `openai-chat`, `openai-responses`, `azure`, `anthropic` (same as `anthropic-messages`), one of the CLI protocols (`claude-cli`, `codex-cli`, `antigravity-cli`, `cursor-cli`, `opencode-cli`), `human` (see [Human agents](../agents/human-agents.md)), or `gemini` or `elevenlabs` for speech [task models](./task-models.md#gemini-and-elevenlabs) only. |
| Base URL | `base_url` | Required for the HTTP protocols; optional for `gemini` and `elevenlabs` (the vendor's own). Not used by CLI providers, and removed from them when the configuration is saved. |
| API Key | `api_key` | The key for a cloud service. CLI providers sign in on their own and need none. |
| HTTP Proxy | `proxy` | Optional outbound proxy. |

A **model** is one way of calling one model through one provider:

| Field (Models page) | Config key | Meaning |
|---|---|---|
| Model Alias / Model Name | `model_name` | The name you and your agents use, for example `Claude Sonnet 5.5`. Agents, the default model list and the memory and vision chains all refer to models by this name. |
| Model Identifier / Model ID | `model` | The id the endpoint expects, exactly as the vendor writes it, for example `gpt-5.5`. No protocol prefix. |
| Provider | `provider` | The provider's name. |
| (switch on the card) | `enabled` | Off means Agency ignores the model everywhere. |

Because the alias and the id are separate, you can have several models on the same vendor model with different settings. The built-in catalogue does this for Grok: `Grok 4.7`, `Grok 4.7 High`, and `Grok 4.7 Medium` all call `grok-4.7` with a different reasoning effort.

Renaming a model on the Models page updates every agent and setting that names it. A model that an agent or setting still names cannot be deleted; the refusal lists where it is used.

### Ready, configured and enabled

- On the **Providers** page, a provider card shows **Configured** when it can be used: an HTTP provider has an API key, and a CLI provider's program was found.
- On the **Models** page, a model is **Configured** when its provider has a key, when it is a CLI model, or when it is on a local server (`localhost`, `127.0.0.1`, `::1` or `0.0.0.0`) that currently lists the model. See [Local models](./local-models.md).
- A model is used only when it is **enabled** (the switch on its card).

The model pickers on the **Agents** and **System** pages offer only configured models (the Agents page only enabled ones as well). A disabled model is skipped even where it is still named.

## Which model an agent uses

Each agent has an ordered list of models. On the **Agents** page (see [Creating and editing agents](../agents/creating.md)) it is shown as **Models (tried in order)**; in `config.json` it is `agents.list[].models`. An agent with no list of its own uses the default list, `agents.defaults.models`, which is **Default models** on the **System** page.

- The first model in the list is the one normally used.
- The others are the **fallback chain**: when a model fails in a way another model could fix, Agency tries the next one in the same turn.
- **Set as default** on a model card on the Models page puts that model first in the default list.
- A model in the list that is not in the model list or is disabled is skipped. When none is left, the agent has no model: its turns fail with "no model configured", and **Check up** marks it. It never runs on the default model instead.

In a chat, `/model` lists the agent's models and `/model <n>` switches the conversation to model number `n`.

From a shell, `agency model` shows the default model and the enabled models; `agency model <model_name>` makes that model the default.

### When Agency moves to the next model

Agency moves on for failures another model might not have: rate limits, an exhausted balance or rejected key, a timeout, a server error, an overloaded service, a model the endpoint no longer serves, or a request the endpoint rejected as malformed. For an error it cannot classify, Agency stops and reports it instead of trying the rest.

If a server answers with a short `Retry-After` (3 seconds or less), Agency waits and retries the same model once before moving on.

While it falls back, the person in the chat sees a short notice, for example:

```
⚠️ Claude Sonnet 5.5 error HTTP 429 (rate limited).
Trying OpenAI GPT 5.5…
```

If every model fails, the reply starts with `All models failed` and lists each model with its reason.

### Model names are unique

No two models may have the same `model_name`. Names are compared exactly, including upper and lower case, ignoring spaces at either end. The Models page refuses a name already in use, and a saved configuration with a repeated name is refused, naming both entries.

Older releases accepted a repeated name in `config.json` but only ever used one of the entries. If your file still has one, Agency starts and keeps using that entry (the first enabled one with the name); it ignores the others and logs `ignoring model with a duplicate name` for each at start and on every reload. Rename or delete the extra entries on the Models page. Until you do, the **Ignored models** row on [Check up](../admin/checkup.md) lists them.

### Model ids

Every model in `config.json` also has an `id`: six lowercase hexadecimal characters, such as `3fa9c1`. Agency assigns it when it first loads a model without one (at start, on a reload, or when the model is added or the configuration saved) and writes it to `config.json`; it never changes after that, also when the model is renamed. You don't see it on the Models page and have no reason to set it: leave it alone, and don't edit or copy it. Agents can give a model's id to `agent_spawn` instead of its name, which is short and hard to mistype, and `agent_models` lists the ids of the models they may use; Agency's log lines about tasks and sub-agents show it as `model_id`.

An agent names a model only by its name or its id, never by the provider's API model string (the entry's `model`, such as the vendor's own model identifier): several entries may share one, and an agent must not reach a model you have not given it that way. This holds for `agent_spawn` (both modes), a Maestro task's `llm_model_id` and `qa_llm_model_id`, and the models of forum participants; a value that names none of the models the agent may use is refused and never sent to a provider.

A model entry whose `id` is not six lowercase hexadecimal characters, or is the same as an earlier entry's (for example after copying an entry in `config.json`), is ignored and listed on [Check up](../admin/checkup.md) under **Ignored models**. Delete that entry's `id` line and Agency assigns it a new one. A copy saved through the WebUI's raw configuration or the API (`PUT` or `PATCH /api/config`) with another entry's `id` is given a new one; a malformed `id` saved that way is refused.

## Cooldowns

A model that keeps failing is taken out of rotation for a while, so each turn does not wait on it again. This is a **cooldown**. While a model is cooling down, Agency skips it and goes straight to the next model in the chain.

Cooldowns are tracked per provider and model id. Two aliases on the same provider and model id, such as `Grok 4.7` and `Grok 4.7 High`, share one cooldown. Different models on the same provider do not affect each other. Cooldowns are kept in memory and cleared when Agency restarts.

How long a model is parked depends on the HTTP status of the failure, or on the model call timing out:

| Failure | Config key (minutes) | Default |
|---|---|---|
| 401, 402, 403: key rejected or out of credit | `cooldown.billing_auth_minutes` | 30, from the first failure |
| 429: rate limited | `cooldown.rate_limit_minutes` | 10 |
| 400: request rejected | `cooldown.bad_request_minutes` | 0 (never cooled) |
| Other 4xx, such as 404 | `cooldown.client_error_minutes` | 10 |
| 5xx: server error | `cooldown.server_error_minutes` | 10 |
| The model call timed out: no data for its `request_timeout` on a streamed chat call, or the whole `request_timeout` used on a speech, transcription, image or CLI call | `cooldown.server_error_minutes` | 10 |

Except for billing and key failures, the first three failures in a row park the model for 1, 3 and 5 minutes; only the fourth uses the time in the table. A success resets the count. A 413 (request too large) and any other failure with no HTTP status, such as a refused connection, never cause a cooldown. A timeout does: a model that sends nothing for its `request_timeout`, or a provider that cannot be reached in time. A turn you stop, or one that runs past the agent's `turn_timeout`, is not held against the model: only the model call's own timeout is. A `Retry-After` from the server is honoured up to 5 minutes.

A model in cooldown is skipped while another model in the list can be used. When every model in the list is in cooldown, a model whose cooldown came from its own timeout is tried anyway, in list order; a model in cooldown for any other reason is not. So an agent, a task-model list or a sub-agent with only one model that is slow keeps using it, while a list with other models uses those first. An answer ends the cooldown; another timeout makes it longer, as any repeated failure does.

In each key, 0 means the default and a negative number turns cooldown off for that kind of failure. These keys are not on a WebUI page; set them in `config.json` (see [Configuration file](../reference/configuration.md)) (the **Raw config** button on the System page) under a top-level `cooldown` block:

```json
"cooldown": {
  "rate_limit_minutes": 5
}
```

### What you see

- In the chat: `⚠️ Claude Sonnet 5.5 unavailable — rate limited (retry in 7m). Using OpenAI GPT 5.5.` Several skipped models are summed up on one line.
- Operator [alerts](../admin/alerts.md): one when a model is parked for a key or billing failure (raised on the first such failure), and one when a model is parked after repeated failures of another kind, once the 1, 3 and 5 minute steps are used up. A model that stays broken is parked again each time its cooldown ends, but the alert is sent once and then at most once a day; when the model answers again, one "Model working again" alert says so.
- Chat commands: `/cooldowns list` shows parked models; `/cooldowns clear` clears all of them, and `/cooldowns clear <provider>/<model>` clears one. `/retry` clears all cooldowns and resends your last message.

## Context window and output length

| Setting | Where | Default |
|---|---|---|
| Context window, in tokens | **Context Window (tokens)** on the model (`context_window`); otherwise `agents.defaults.context_window` | 128000 |
| Maximum reply length, in tokens | **Max Output Tokens** on the model (`max_tokens`); otherwise **Max tokens** on the System page (`agents.defaults.max_tokens`) | 32768 |

The context window tells Agency how much conversation fits in one request. Agency compacts the conversation (summarizes older messages) when it fills a share of this window, so set it to the model's real size: too large and requests start failing as "context too large"; too small and the agent forgets sooner than it needs to.

Some endpoints call the output limit `max_completion_tokens`. Agency sends that name automatically for model ids containing `gpt-5`, `o1` or `glm`; for others, set **Max Tokens Field** on the model.

## Request timeout

The request timeout is how long Agency waits for a model.

1. **Request Timeout (s)** on the model (`request_timeout`), if set.
2. Otherwise **Request timeout (s)** on the System page (`agents.defaults.request_timeout`), 300 seconds by default.
3. If that is 0, a built-in 120 seconds.

For API models (OpenAI-compatible, OpenAI Responses, Azure and Anthropic providers), Agency streams every reply, and the request timeout is the most time without any data from the model: the wait for the reply to start, and each pause while it arrives. A slow model that keeps sending can take longer in all; one that sends nothing for that long fails with "no data from the model for 300 seconds" (with your timeout), and the next model is tried.

For CLI models, and for speech, transcription and image generation through the Images API, the request timeout is a limit on the whole call. The CLI models are created with 3600 seconds, because a CLI runs a whole job of its own in one call.

Every turn is also bounded by **Turn timeout (s)** on the System page (`agents.defaults.turn_timeout`, 900 seconds by default), which covers all model calls and tools of the turn. It applies to CLI models too: a CLI job that should run longer than 15 minutes needs a longer turn timeout. A call that times out counts as a failure and the next model is tried. A model whose request timeout is longer than the turn timeout shows a note at its **Request Timeout (s)** field, with a link to the turn timeout.

## Models used on the side

Besides the agent's own models, the memory chain is set on the **System** page and the vision chain on the [Task models](./task-models.md) page.

### Memory models

**Memory models** (`summarization.models`) summarize older conversation when the context fills, and consolidate the agent's long-term memory (see [Conversation and memory](../agents/memory.md)). For each agent, Agency tries:

1. the agent's own **Memory models (optional)** on the Agents page (`agents.list[].summarization_models`),
2. then the global **Memory models**,
3. then the agent's own first model.

A memory model that is not in the model list or is disabled is skipped. To use a model there, add it on the Models page first.

Use this to put summarizing on a cheaper model, or on one that will not refuse the agent's subject matter.

### Vision models

A model can see images only when its **Vision (tool-result images)** setting (`vision`) is not **Off**:

- **User message** (`user_message`): images are added as a follow-up message. Works on chat-completion models.
- **Tool response** (`tool_response`): images are attached to the tool result itself. The OpenAI Responses API (`openai-responses`) and xAI accept this; plain OpenAI chat does not, so use **User message** there.

When an agent's model is set to **Off** and it receives an image, Agency sends the image to the models in **Describe images** on the [Task models](./task-models.md) page, in order, for a text description and gives the agent that description. While that list is empty, images are dropped for such models.

## Other model settings

| Setting | Config key | Notes |
|---|---|---|
| Tools Enabled | `no_tools` (inverted) | Turn off for a model that cannot call tools. The model then gets no tools at all. |
| Strict Role Alternation | `strict_alternation` | For chat-only models that reject system and tool messages, such as Gemma. Pair it with Tools Enabled off. |
| Reasoning Effort | `reasoning_effort` | `none`, `low`, `medium` or `high`, for models that accept it. See [Cloud APIs](./cloud-apis.md#reasoning-effort). |
| Extra Request Body | `extra_body` | See [Cloud APIs](./cloud-apis.md#extra-request-body-and-drop-request-fields). |
| Drop Request Fields | `drop_params` | See [Cloud APIs](./cloud-apis.md#extra-request-body-and-drop-request-fields). |
| Workspace Path | `workspace` | CLI models only. See [CLI providers](./cli-providers.md#where-the-cli-runs). |

The model form also shows **Thinking Level** (`thinking_level`), which turns on Anthropic's extended thinking. It applies to models on the `anthropic` and `anthropic-messages` protocols; on any other model Agency ignores it and logs a warning.

Every level other than `off` turns on adaptive thinking: Claude decides how much to think, and the level is the effort it puts in.

| Level | Effort |
|---|---|
| `off` (or empty) | No thinking. |
| `adaptive` | The model's default effort. |
| `low` | Low |
| `medium` | Medium |
| `high` | High |
| `xhigh` | Extra high |
| `max` | Maximum |

Newer Claude models always think adaptively, so `off` cannot turn their thinking off entirely. While thinking is on, no temperature is sent.
