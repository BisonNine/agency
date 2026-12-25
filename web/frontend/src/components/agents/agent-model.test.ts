/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { describe, expect, it } from "vitest"

import toolGrantCases from "../../../../../config/testdata/tool_grant_cases.json"
import {
  BUILTIN_MAX_TOOL_ITERATIONS,
  CODING_TOOLS,
  agentsPayload,
  applyMaestroEdits,
  cliBypassWarnings,
  fusionAccessView,
  internalToolsSummary,
  maestroEditsFromAgent,
  maestroFromRaw,
  maestroPayload,
  mayMessageRows,
  mcpAccessEntries,
  mcpAccessView,
  parseAgent,
  parseAgentsConfig,
  shellAllowed,
  skillsSummary,
  toggleAccessEntry,
  toggleAllowAgent,
  toggleClassifiers,
  toggleKnowledge,
  toolDenied,
  toolGranted,
  withAllAgents,
  withCodingTools,
  withShellAllowed,
} from "./agent-model"

describe("maestro block", () => {
  it("parses the object form and drops invalid values", () => {
    expect(
      maestroFromRaw({
        enabled: true,
        max_concurrent: 3,
        rate_limit_requests: 0,
        rate_limit_period: "x",
        allow_parallel: false,
      }),
    ).toEqual({
      enabled: true,
      max_concurrent: 3,
      rate_limit_requests: undefined,
      rate_limit_period: undefined,
      allow_parallel: false,
    })
  })

  it("treats the retired boolean form as a disabled block", () => {
    expect(maestroFromRaw(true)).toEqual({ enabled: false })
    expect(maestroFromRaw(false)).toEqual({ enabled: false })
    expect(maestroFromRaw(undefined)).toBeUndefined()
    expect(maestroFromRaw(null)).toBeUndefined()
  })

  it("sends enabled always and the rest only when set", () => {
    expect(maestroPayload({ enabled: true })).toEqual({ enabled: true })
    expect(
      maestroPayload({
        enabled: false,
        max_concurrent: 2,
        rate_limit_requests: 4,
        rate_limit_period: 30,
        allow_parallel: false,
      }),
    ).toEqual({
      enabled: false,
      max_concurrent: 2,
      rate_limit_requests: 4,
      rate_limit_period: 30,
      allow_parallel: false,
    })
    // allow_parallel true is the default and stays implicit.
    expect(maestroPayload({ enabled: true, allow_parallel: true })).toEqual({
      enabled: true,
    })
  })

  it("round-trips runner edits into the block without touching enabled", () => {
    const agent = {
      id: "a",
      maestro: { enabled: true, max_concurrent: 2, allow_parallel: false },
    }
    const edits = maestroEditsFromAgent(agent)
    expect(edits).toEqual({
      maxConcurrent: 2,
      rateLimitRequests: undefined,
      rateLimitPeriod: undefined,
      allowParallel: false,
    })
    expect(
      applyMaestroEdits(agent.maestro, {
        ...edits,
        allowParallel: true,
        rateLimitPeriod: 90,
      }),
    ).toEqual({
      enabled: true,
      max_concurrent: 2,
      rate_limit_requests: undefined,
      rate_limit_period: 90,
      allow_parallel: undefined,
    })
    // No block: edits never create one (the enabled switch does).
    expect(applyMaestroEdits(undefined, edits)).toBeUndefined()
  })
})

describe("mcp access", () => {
  const servers = ["fusion", "GitHub"]

  it("checks configured servers case-insensitively", () => {
    expect(mcpAccessView(["Fusion"], servers)).toEqual([
      { name: "fusion", checked: true, configured: true },
      { name: "GitHub", checked: false, configured: true },
    ])
  })

  it("shows an entry that names no configured server checked and flagged", () => {
    const rows = mcpAccessView(["oldserver", "fusion_trello"], servers)
    expect(rows.slice(2)).toEqual([
      { name: "oldserver", checked: true, configured: false },
      { name: "fusion_trello", checked: true, configured: false },
    ])
  })

  it("drops blank entries and round-trips the rest", () => {
    const rows = mcpAccessView([" ", "fusion", "old"], servers)
    expect(mcpAccessEntries(rows)).toEqual(["fusion", "old"])
  })

  it("unchecking removes the entry", () => {
    const rows = mcpAccessView(["fusion", "github"], servers).map((s) =>
      s.name === "fusion" ? { ...s, checked: false } : s,
    )
    expect(mcpAccessEntries(rows)).toEqual(["GitHub"])
  })

  it("leaves entries owned by a Fusion service to the Fusion list", () => {
    const rows = mcpAccessView(
      ["github", "forecast", "microsoft365_calendar", "old"],
      servers,
      ["forecast", "microsoft365"],
    )
    expect(rows.slice(2)).toEqual([
      { name: "old", checked: true, configured: false },
    ])
  })
})

describe("fusion services", () => {
  const services = ["microsoft365", "forecast"]

  it("checks named services case-insensitively and ignores MCP entries", () => {
    expect(fusionAccessView(["FORECAST", "github"], services)).toEqual([
      { name: "microsoft365", checked: false, configured: true },
      { name: "forecast", checked: true, configured: true },
    ])
  })

  it("shows a group within a service as its own unflagged row", () => {
    const rows = fusionAccessView(["microsoft365_calendar"], services)
    expect(rows).toEqual([
      { name: "microsoft365", checked: false, configured: true },
      { name: "forecast", checked: false, configured: true },
      { name: "microsoft365_calendar", checked: true, configured: true },
    ])
  })

  it("ticking a service adds it beside the MCP entries", () => {
    expect(toggleAccessEntry(["github"], "forecast")).toEqual(["github", "forecast"])
  })

  it("a name that is both a server and a service is one entry shown in both lists", () => {
    const servers = ["docbox", "github"]
    const both = ["docbox", ...services]
    let entries = ["docbox"]
    expect(mcpAccessView(entries, servers, both)[0]).toEqual({
      name: "docbox",
      checked: true,
      configured: true,
    })
    expect(fusionAccessView(entries, both)[0]).toEqual({
      name: "docbox",
      checked: true,
      configured: true,
    })
    // Unticking it in either list removes the one entry, so both rows clear.
    entries = toggleAccessEntry(entries, "docbox")
    expect(entries).toEqual([])
    expect(mcpAccessView(entries, servers, both)[0].checked).toBe(false)
    expect(fusionAccessView(entries, both)[0].checked).toBe(false)
    // Ticking it again restores both.
    entries = toggleAccessEntry(entries, "docbox")
    expect(fusionAccessView(entries, both)[0].checked).toBe(true)
  })

  it("toggling removes case-insensitively and never duplicates", () => {
    expect(toggleAccessEntry(["FORECAST", "github"], "forecast")).toEqual(["github"])
    expect(toggleAccessEntry(["github"], "github")).toEqual([])
  })
})

describe("cli bypass warnings", () => {
  const models = [
    {
      model_name: "Claude CLI Opus",
      provider: "Claude CLI",
      extra_args: ["--dangerously-skip-permissions", "--no-chrome"],
    },
    {
      model_name: "Codex",
      provider: "Codex CLI",
      extra_args: ["--dangerously-bypass-approvals-and-sandbox"],
    },
    { model_name: "OR Flash", provider: "OpenRouter" },
  ]
  const providers = [
    { name: "Claude CLI", protocol: "claude-cli" },
    { name: "Codex CLI", protocol: "codex-cli", bypass_restrictions: true },
    { name: "OpenRouter", protocol: "openai-chat" },
  ]
  const clis = [
    { protocol: "claude-cli", bypass_args: ["--dangerously-skip-permissions"] },
    {
      protocol: "codex-cli",
      bypass_args: ["--dangerously-bypass-approvals-and-sandbox"],
    },
  ]

  it("flags a model whose bypass flag is dropped because the provider setting is off", () => {
    expect(
      cliBypassWarnings(
        ["Claude CLI Opus", "Codex", "OR Flash"],
        [],
        models,
        providers,
        clis,
      ),
    ).toEqual([
      {
        model: "Claude CLI Opus",
        provider: "Claude CLI",
        flag: "--dangerously-skip-permissions",
      },
    ])
  })

  it("falls back to the default chain when the agent has none", () => {
    expect(
      cliBypassWarnings([], ["Claude CLI Opus"], models, providers, clis),
    ).toHaveLength(1)
    expect(
      cliBypassWarnings([], ["OR Flash"], models, providers, clis),
    ).toEqual([])
  })

  it("is quiet for unknown models, HTTP providers and missing data", () => {
    expect(cliBypassWarnings(["Nope"], [], models, providers, clis)).toEqual([])
    expect(
      cliBypassWarnings(["Claude CLI Opus"], [], undefined, undefined, []),
    ).toEqual([])
  })
})

describe("agentsPayload", () => {
  // Keys the Agents page has no control for. PATCH /api/config replaces
  // agents.list wholesale, so each of them must come back in the payload.
  const unedited = (id: string) => ({
    workspace: `/srv/${id}`,
    subagents: { allow_agents: ["alice", "bob"], models: ["fast"] },
    memory: { enabled: true, prompt_budget_tokens: 900 },
    compression: { min_percent: 40 },
    context_eviction: { keep_turns: 3 },
    archive_message_count: 500,
    archive_days: 30,
    summary_max_count: 7,
    summary_retention_days: 90,
    archive_content_max_bytes: 4096,
    a_key_added_later: { nested: [1, 2] },
  })
  const loaded = {
    agents: {
      defaults: { models: ["fast"] },
      list: [
        {
          id: "alice",
          name: "Alice",
          models: ["fast", "slow"],
          tools: ["file_read"],
          maestro: { enabled: true, max_concurrent: 2, a_runner_key: 9 },
          ...unedited("alice"),
        },
        { id: "bob", name: "Bob", tools: ["*"], ...unedited("bob") },
      ],
    },
  }

  it("keeps every field the page does not edit, for every agent", () => {
    const cfg = parseAgentsConfig(loaded)
    // An edit to Alice, as handleSaveAgent applies it: the entry is spread
    // and only the edited fields are replaced.
    const list = (cfg.list ?? []).map((a) =>
      a.id === "alice"
        ? {
            ...a,
            models: undefined,
            tools: ["file_read", "file_write"],
            maestro: { ...a.maestro!, max_concurrent: 4 },
          }
        : a,
    )
    const out = agentsPayload({ ...cfg, list }) as {
      agents: { list: Record<string, unknown>[] }
    }
    const byId = Object.fromEntries(out.agents.list.map((a) => [a.id, a]))

    for (const id of ["alice", "bob"]) {
      expect(byId[id]).toMatchObject(unedited(id))
    }
    expect(byId.alice.subagents).toEqual({
      allow_agents: ["alice", "bob"],
      models: ["fast"],
    })
    expect(byId.bob.workspace).toBe("/srv/bob")

    // The edits themselves land, and a cleared field is removed rather than
    // resurrected from the loaded copy.
    expect(byId.alice.tools).toEqual(["file_read", "file_write"])
    expect(byId.alice).not.toHaveProperty("models")
    expect(byId.alice.maestro).toEqual({
      enabled: true,
      max_concurrent: 4,
      a_runner_key: 9,
    })
    expect(byId.bob.tools).toEqual(["*"])
    expect(byId.bob).not.toHaveProperty("maestro")
  })

  it("writes Agent interaction into subagents.allow_agents, keeping models", () => {
    const cfg = parseAgentsConfig(loaded)
    const edit = (allow: string[]) =>
      (
        agentsPayload({
          ...cfg,
          list: (cfg.list ?? []).map((a) =>
            a.id === "alice" ? { ...a, allow_agents: allow } : a,
          ),
        }) as { agents: { list: Record<string, unknown>[] } }
      ).agents.list[0]
    expect(edit(["*"]).subagents).toEqual({
      allow_agents: ["*"],
      models: ["fast"],
    })
    expect(edit([]).subagents).toEqual({ models: ["fast"] })
  })

  it("adds no subagents block for an agent without one", () => {
    const cfg = parseAgentsConfig({ agents: { list: [{ id: "alice" }] } })
    const list = (cfg.list ?? []).map((a) => ({ ...a, allow_agents: [] }))
    const out = agentsPayload({ ...cfg, list }) as {
      agents: { list: Record<string, unknown>[] }
    }
    expect(out.agents.list[0]).not.toHaveProperty("subagents")
    const bob = agentsPayload({
      ...cfg,
      list: (cfg.list ?? []).map((a) => ({ ...a, allow_agents: ["Bob"] })),
    }) as { agents: { list: Record<string, unknown>[] } }
    expect(bob.agents.list[0].subagents).toEqual({ allow_agents: ["Bob"] })
  })

  it("loads subagents.models into subagent_models", () => {
    const cfg = parseAgentsConfig(loaded)
    expect(cfg.list?.[0].subagent_models).toEqual(["fast"])
    const none = parseAgentsConfig({ agents: { list: [{ id: "alice" }] } })
    expect(none.list?.[0].subagent_models).toEqual([])
  })

  it("writes Sub-Agent models into subagents.models and omits it when empty, keeping the rest", () => {
    // A block with a key neither box edits: it must survive both ways.
    const cfg = parseAgentsConfig({
      agents: {
        list: [
          {
            id: "alice",
            subagents: {
              allow_agents: ["bob"],
              models: ["fast"],
              a_key_added_later: true,
            },
          },
        ],
      },
    })
    const edit = (models: string[]) =>
      (
        agentsPayload({
          ...cfg,
          list: (cfg.list ?? []).map((a) => ({
            ...a,
            subagent_models: models,
          })),
        }) as { agents: { list: Record<string, unknown>[] } }
      ).agents.list[0]
    expect(edit(["slow", "fast"]).subagents).toEqual({
      allow_agents: ["bob"],
      models: ["slow", "fast"],
      a_key_added_later: true,
    })
    expect(edit([]).subagents).toEqual({
      allow_agents: ["bob"],
      a_key_added_later: true,
    })
  })

  it("adds no subagents block when Sub-Agent models and Agent interaction are both empty", () => {
    const cfg = parseAgentsConfig({ agents: { list: [{ id: "alice" }] } })
    const out = agentsPayload({
      ...cfg,
      list: (cfg.list ?? []).map((a) => ({
        ...a,
        allow_agents: [],
        subagent_models: [],
      })),
    }) as { agents: { list: Record<string, unknown>[] } }
    expect(out.agents.list[0]).not.toHaveProperty("subagents")
    const only = agentsPayload({
      ...cfg,
      list: (cfg.list ?? []).map((a) => ({ ...a, subagent_models: ["fast"] })),
    }) as { agents: { list: Record<string, unknown>[] } }
    expect(only.agents.list[0].subagents).toEqual({ models: ["fast"] })
  })

  it("toggling Allow forum on Alice writes forum and keeps everything else", () => {
    const toggle = (cfg: ReturnType<typeof parseAgentsConfig>) =>
      // As handleToggleForum applies it: only Alice's forum flag flips.
      (
        agentsPayload({
          ...cfg,
          list: (cfg.list ?? []).map((a) =>
            a.id === "alice" ? { ...a, forum: !a.forum } : a,
          ),
        }) as { agents: { list: Record<string, unknown>[] } }
      ).agents.list

    const on = Object.fromEntries(
      toggle(parseAgentsConfig(loaded)).map((a) => [a.id, a]),
    )
    expect(on.alice.forum).toBe(true)
    expect(on.bob).not.toHaveProperty("forum")
    for (const id of ["alice", "bob"]) {
      expect(on[id]).toMatchObject(unedited(id))
      expect(on[id].subagents).toEqual({
        allow_agents: ["alice", "bob"],
        models: ["fast"],
      })
      expect(on[id].workspace).toBe(`/srv/${id}`)
    }
    expect(on.alice.models).toEqual(["fast", "slow"])
    expect(on.alice.maestro).toEqual({
      enabled: true,
      max_concurrent: 2,
      a_runner_key: 9,
    })

    // Loaded with forum on, the switch reads it and turning it off removes it.
    const withForum = structuredClone(loaded)
    Object.assign(withForum.agents.list[0], { forum: true })
    const cfgOn = parseAgentsConfig(withForum)
    expect(cfgOn.list?.[0].forum).toBe(true)
    const off = Object.fromEntries(toggle(cfgOn).map((a) => [a.id, a]))
    expect(off.alice).not.toHaveProperty("forum")
    expect(off.alice).toMatchObject(unedited("alice"))
    expect(off.bob).toMatchObject(unedited("bob"))

    // A save that does not touch forum keeps it on.
    const kept = agentsPayload(cfgOn) as {
      agents: { list: Record<string, unknown>[] }
    }
    expect(kept.agents.list[0].forum).toBe(true)
  })

  it("toggling Allow character card tools on Alice writes ccv3 and keeps everything else", () => {
    const toggle = (cfg: ReturnType<typeof parseAgentsConfig>) =>
      // As handleToggleCCv3 applies it: only Alice's ccv3 flag flips.
      (
        agentsPayload({
          ...cfg,
          list: (cfg.list ?? []).map((a) =>
            a.id === "alice" ? { ...a, ccv3: !a.ccv3 } : a,
          ),
        }) as { agents: { list: Record<string, unknown>[] } }
      ).agents.list

    const on = Object.fromEntries(
      toggle(parseAgentsConfig(loaded)).map((a) => [a.id, a]),
    )
    expect(on.alice.ccv3).toBe(true)
    expect(on.bob).not.toHaveProperty("ccv3")
    for (const id of ["alice", "bob"]) {
      expect(on[id]).toMatchObject(unedited(id))
      expect(on[id].workspace).toBe(`/srv/${id}`)
    }
    expect(on.alice.models).toEqual(["fast", "slow"])

    // Loaded with ccv3 on, the switch reads it and turning it off removes it.
    const withCCv3 = structuredClone(loaded)
    Object.assign(withCCv3.agents.list[0], { ccv3: true })
    const cfgOn = parseAgentsConfig(withCCv3)
    expect(cfgOn.list?.[0].ccv3).toBe(true)
    const off = Object.fromEntries(toggle(cfgOn).map((a) => [a.id, a]))
    expect(off.alice).not.toHaveProperty("ccv3")
    expect(off.alice).toMatchObject(unedited("alice"))

    // A save that does not touch ccv3 keeps it on.
    const kept = agentsPayload(cfgOn) as {
      agents: { list: Record<string, unknown>[] }
    }
    expect(kept.agents.list[0].ccv3).toBe(true)
  })

  it("toggling Voice replies to devices on Alice writes voice_replies false, and on again omits it", () => {
    const toggle = (cfg: ReturnType<typeof parseAgentsConfig>) =>
      // As handleToggleVoiceReplies applies it: only Alice's switch flips.
      (
        agentsPayload({
          ...cfg,
          list: (cfg.list ?? []).map((a) =>
            a.id === "alice"
              ? { ...a, voice_replies: a.voice_replies === false }
              : a,
          ),
        }) as { agents: { list: Record<string, unknown>[] } }
      ).agents.list

    // Absent reads as on.
    const cfg = parseAgentsConfig(loaded)
    expect(cfg.list?.map((a) => a.voice_replies)).toEqual([true, true])
    const off = Object.fromEntries(toggle(cfg).map((a) => [a.id, a]))
    expect(off.alice.voice_replies).toBe(false)
    expect(off.bob).not.toHaveProperty("voice_replies")
    for (const id of ["alice", "bob"]) {
      expect(off[id]).toMatchObject(unedited(id))
    }

    // Loaded off, the switch reads it; a save that does not touch it keeps
    // it; turning it on removes the key.
    const withOff = structuredClone(loaded)
    Object.assign(withOff.agents.list[0], { voice_replies: false })
    const cfgOff = parseAgentsConfig(withOff)
    expect(cfgOff.list?.[0].voice_replies).toBe(false)
    const kept = agentsPayload(cfgOff) as {
      agents: { list: Record<string, unknown>[] }
    }
    expect(kept.agents.list[0].voice_replies).toBe(false)
    const on = Object.fromEntries(toggle(cfgOff).map((a) => [a.id, a]))
    expect(on.alice).not.toHaveProperty("voice_replies")
    expect(on.alice).toMatchObject(unedited("alice"))

    // An explicit true loads as on and is saved as absent (the default).
    const withOn = structuredClone(loaded)
    Object.assign(withOn.agents.list[0], { voice_replies: true })
    const saved = agentsPayload(parseAgentsConfig(withOn)) as {
      agents: { list: Record<string, unknown>[] }
    }
    expect(saved.agents.list[0]).not.toHaveProperty("voice_replies")
  })

  it("toggling Allow classifiers writes the agent's first model, and off drops the block", () => {
    const toggle = (cfg: ReturnType<typeof parseAgentsConfig>, id: string) =>
      // As handleToggleClassifiers applies it.
      Object.fromEntries(
        (
          agentsPayload({
            ...cfg,
            list: (cfg.list ?? []).map((a) =>
              a.id === id ? toggleClassifiers(a, cfg.defaults.models ?? []) : a,
            ),
          }) as { agents: { list: Record<string, unknown>[] } }
        ).agents.list.map((a) => [a.id, a]),
      )

    const cfg = parseAgentsConfig(loaded)
    const on = toggle(cfg, "alice")
    expect(on.alice.classifiers).toEqual({ enabled: true, model: "fast" })
    expect(on.alice).toMatchObject(unedited("alice"))
    expect(on.bob).not.toHaveProperty("classifiers")
    // Bob has no models of his own: the first default model.
    expect(toggle(cfg, "bob").bob.classifiers).toEqual({
      enabled: true,
      model: "fast",
    })

    // A model already set is kept when the switch goes on.
    const withModel = structuredClone(loaded)
    Object.assign(withModel.agents.list[0], {
      classifiers: { enabled: false, model: "slow" },
    })
    expect(
      toggle(parseAgentsConfig(withModel), "alice").alice.classifiers,
    ).toEqual({ enabled: true, model: "slow" })

    // Loaded on, the switch reads it, a save keeps it and turning it off
    // removes the block.
    const enabled = structuredClone(loaded)
    Object.assign(enabled.agents.list[0], {
      classifiers: { enabled: true, model: "slow" },
    })
    const cfgOn = parseAgentsConfig(enabled)
    expect(cfgOn.list?.[0].classifiers).toEqual({
      enabled: true,
      model: "slow",
    })
    const kept = agentsPayload(cfgOn) as {
      agents: { list: Record<string, unknown>[] }
    }
    expect(kept.agents.list[0].classifiers).toEqual({
      enabled: true,
      model: "slow",
    })
    const off = toggle(cfgOn, "alice")
    expect(off.alice).not.toHaveProperty("classifiers")
    expect(off.alice).toMatchObject(unedited("alice"))
  })

  it("setting a character card on Alice writes it and clearing it omits the key", () => {
    const setCard = (
      cfg: ReturnType<typeof parseAgentsConfig>,
      id: string | undefined,
    ) =>
      // As handleCharacterCardChange applies it: "" becomes undefined.
      (
        agentsPayload({
          ...cfg,
          list: (cfg.list ?? []).map((a) =>
            a.id === "alice" ? { ...a, character_card: id || undefined } : a,
          ),
        }) as { agents: { list: Record<string, unknown>[] } }
      ).agents.list

    const set = Object.fromEntries(
      setCard(parseAgentsConfig(loaded), "sage").map((a) => [a.id, a]),
    )
    expect(set.alice.character_card).toBe("sage")
    expect(set.bob).not.toHaveProperty("character_card")
    expect(set.alice).toMatchObject(unedited("alice"))
    expect(set.bob).toMatchObject(unedited("bob"))

    // Loaded with a card, the select reads it; clearing removes the key, and
    // a save that does not touch it keeps it.
    const withCard = structuredClone(loaded)
    Object.assign(withCard.agents.list[0], { character_card: "sage" })
    const cfgOn = parseAgentsConfig(withCard)
    expect(cfgOn.list?.[0].character_card).toBe("sage")
    const kept = agentsPayload(cfgOn) as {
      agents: { list: Record<string, unknown>[] }
    }
    expect(kept.agents.list[0].character_card).toBe("sage")
    const cleared = Object.fromEntries(setCard(cfgOn, "").map((a) => [a.id, a]))
    expect(cleared.alice).not.toHaveProperty("character_card")
    expect(cleared.alice).toMatchObject(unedited("alice"))
  })

  it("keeps a human agent's hidden settings on save", () => {
    // The card hides skills, tools, summarization and cogmem for a human
    // agent; a save of what it does show must not lose them.
    const hidden = {
      skills: ["triage"],
      tools: ["file_read"],
      mcp_tools: ["docbox"],
      deny_tools: ["shell_exec"],
      summarization_models: ["fast"],
      cogmem: false,
    }
    const cfg = parseAgentsConfig({
      agents: {
        list: [
          {
            id: "bob",
            name: "Bob",
            models: ["human"],
            ...hidden,
            ...unedited("bob"),
          },
        ],
      },
    })
    const list = (cfg.list ?? []).map((a) => ({
      ...a,
      message: { window_minutes: 5, window_count: 3 },
    }))
    const out = agentsPayload({ ...cfg, list }) as {
      agents: { list: Record<string, unknown>[] }
    }
    expect(out.agents.list[0]).toMatchObject({
      ...hidden,
      ...unedited("bob"),
      models: ["human"],
      message: { window_minutes: 5, window_count: 3 },
    })
  })

  it("the shell_exec box adds and removes only the explicit shell_exec entry", () => {
    // As the card applies it: the tools list goes through withShellAllowed
    // and the rest of the agent is the loaded entry.
    const save = (
      cfg: ReturnType<typeof parseAgentsConfig>,
      id: string,
      allowed: boolean,
    ) =>
      Object.fromEntries(
        (
          agentsPayload({
            ...cfg,
            list: (cfg.list ?? []).map((a) =>
              a.id === id
                ? { ...a, tools: withShellAllowed(a.tools ?? [], allowed) }
                : a,
            ),
          }) as { agents: { list: Record<string, unknown>[] } }
        ).agents.list.map((a) => [a.id, a]),
      )

    const cfg = parseAgentsConfig(loaded)
    // "*" alone does not include shell_exec.
    expect(
      shellAllowed(cfg.list?.find((a) => a.id === "bob")?.tools ?? []),
    ).toBe(false)

    // On for Bob, whose tools are "*": the explicit entry is added beside it.
    const on = save(cfg, "bob", true)
    expect(on.bob.tools).toEqual(["*", "shell_exec"])
    expect(on.alice.tools).toEqual(["file_read"])
    for (const id of ["alice", "bob"]) {
      expect(on[id]).toMatchObject(unedited(id))
    }
    expect(on.bob.name).toBe("Bob")
    expect(on.alice.maestro).toEqual({
      enabled: true,
      max_concurrent: 2,
      a_runner_key: 9,
    })

    // Reloaded, the box reads it; turning it off removes only that entry.
    const reloaded = parseAgentsConfig({
      agents: { list: Object.values(on) },
    })
    const bob = reloaded.list?.find((a) => a.id === "bob")
    expect(shellAllowed(bob?.tools ?? [])).toBe(true)
    const off = save(reloaded, "bob", false)
    expect(off.bob.tools).toEqual(["*"])
    expect(off.bob).toMatchObject(unedited("bob"))

    // On for Alice, with an explicit list.
    const aliceOn = save(cfg, "alice", true)
    expect(aliceOn.alice.tools).toEqual(["file_read", "shell_exec"])
    expect(aliceOn.alice).toMatchObject(unedited("alice"))
  })

  // An agent has only the tools and skills its lists name: an absent and an
  // empty list both mean none and are saved without the key.
  it("reads an absent tools or skills list as none", () => {
    const cfg = parseAgentsConfig({
      agents: {
        list: [{ id: "alice" }, { id: "bob", tools: [], skills: [] }],
      },
    })
    const [alice, bob] = cfg.list ?? []
    expect(alice.tools).toEqual([])
    expect(alice.skills).toEqual([])
    expect(bob.tools).toEqual([])
    expect(bob.skills).toEqual([])
    const out = (
      agentsPayload(cfg) as { agents: { list: Record<string, unknown>[] } }
    ).agents.list
    expect(out[0]).not.toHaveProperty("tools")
    expect(out[0]).not.toHaveProperty("skills")
    expect(out[1]).not.toHaveProperty("tools")
    expect(out[1]).not.toHaveProperty("skills")
  })

  it("ticking shell_exec on an agent with no tools grants only the shell", () => {
    expect(withShellAllowed([], true)).toEqual(["shell_exec"])
    expect(withShellAllowed(["shell_exec"], false)).toEqual([])
  })

  it("skillsSummary labels an empty list No skills", () => {
    expect(skillsSummary([])).toBe("No skills")
    expect(skillsSummary(["*"])).toBe("All skills")
    expect(skillsSummary(["weather"])).toBe("1 skill selected")
    expect(skillsSummary(["weather", "news"])).toBe("2 skills selected")
  })

  it("internalToolsSummary labels an empty list No tools", () => {
    expect(internalToolsSummary(["file_read", "msg_send"])).toEqual({
      text: "2 granted",
      none: false,
    })
    expect(internalToolsSummary([])).toEqual({ text: "No tools", none: true })
    // shell_exec is a tool like any other in the count.
    expect(internalToolsSummary(["shell_exec"])).toEqual({
      text: "1 granted",
      none: false,
    })
    expect(internalToolsSummary(["*"])).toEqual({
      text: "all granted",
      none: false,
    })
  })

  it("shellAllowed and withShellAllowed match the entry case-insensitively", () => {
    expect(shellAllowed(["Shell_Exec"])).toBe(true)
    expect(shellAllowed([" shell_exec "])).toBe(true)
    expect(shellAllowed(["*"])).toBe(false)
    expect(shellAllowed(["shell_*"])).toBe(false)
    expect(shellAllowed([])).toBe(false)
    expect(withShellAllowed(["*", "SHELL_EXEC"], false)).toEqual(["*"])
    // Turning it on twice keeps one entry.
    expect(withShellAllowed(["*", "shell_exec"], true)).toEqual([
      "*",
      "shell_exec",
    ])
    expect(withShellAllowed([], true)).toEqual(["shell_exec"])
    expect(withShellAllowed(["shell_*"], false)).toEqual(["shell_*"])
  })

  it("toolDenied follows the deny_tools matching rule", () => {
    const denied = (deny: string[]) => toolDenied(deny, "shell_exec")
    expect(denied(["shell_exec"])).toBe(true)
    expect(denied(["SHELL_EXEC"])).toBe(true)
    expect(denied(["shell_*"])).toBe(true)
    expect(denied(["*"])).toBe(true)
    expect(denied(["shell"])).toBe(false)
    expect(denied(["file_*"])).toBe(false)
    expect(denied([])).toBe(false)
    expect(toolDenied(["file_e*"], "file_edit")).toBe(true)
  })

  it("reads and writes an allowed folder's note, trimmed, absent when blank", () => {
    const a = parseAgent({
      id: "alice",
      allowed_folders: [
        { path: "/opt/audio/in", note: "inbound audio notes" },
        { path: "/srv/src", note: "" },
      ],
    })
    expect(a.allowed_folders).toEqual([
      { path: "/opt/audio/in", notify: false, note: "inbound audio notes" },
      { path: "/srv/src", notify: false },
    ])
    const out = agentsPayload({
      defaults: {},
      list: [
        {
          ...a,
          allowed_folders: [
            { path: "/opt/audio/in", note: "  inbound audio notes  " },
            { path: "/srv/src", note: "   " },
          ],
        },
      ],
    }) as { agents: { list: Record<string, unknown>[] } }
    expect(out.agents.list[0].allowed_folders).toEqual([
      { path: "/opt/audio/in", note: "inbound audio notes" },
      { path: "/srv/src" },
    ])
  })

  it("reads and writes allowed folders, dropping blank rows", () => {
    const a = parseAgent({
      id: "alice",
      allowed_folders: [
        { path: "/srv/src", notify: true },
        { path: "/srv/ref" },
      ],
    })
    expect(a.allowed_folders).toEqual([
      { path: "/srv/src", notify: true },
      { path: "/srv/ref", notify: false },
    ])
    const out = agentsPayload({
      defaults: {},
      list: [
        {
          ...a,
          allowed_folders: [
            ...(a.allowed_folders ?? []),
            { path: "  ", notify: true },
          ],
        },
      ],
    }) as { agents: { list: Record<string, unknown>[] } }
    expect(out.agents.list[0].allowed_folders).toEqual([
      { path: "/srv/src", notify: true },
      { path: "/srv/ref" },
    ])
    expect(out.agents.list[0]).not.toHaveProperty("mounts")
  })

  it("reads and writes the knowledge block, dropping blank shared rows", () => {
    const a = parseAgent({
      id: "alice",
      knowledge: {
        enabled: true,
        shared: [
          { name: "pentesting", path: "/opt/okf/pentesting", write: false },
          { name: "team", path: "/srv/team", write: true },
        ],
      },
    })
    expect(a.knowledge).toEqual({
      enabled: true,
      shared: [
        { name: "pentesting", path: "/opt/okf/pentesting" },
        { name: "team", path: "/srv/team", write: true },
      ],
    })
    const out = agentsPayload({
      defaults: {},
      list: [
        {
          ...a,
          knowledge: {
            enabled: true,
            shared: [
              ...(a.knowledge?.shared ?? []),
              { name: " ", path: "" },
              { name: " notes ", path: "" },
            ],
          },
        },
      ],
    }) as { agents: { list: Record<string, unknown>[] } }
    // A half-filled row is sent so the server can refuse it by name.
    expect(out.agents.list[0].knowledge).toEqual({
      enabled: true,
      shared: [
        { name: "pentesting", path: "/opt/okf/pentesting" },
        { name: "team", path: "/srv/team", write: true },
        { name: "notes", path: "" },
      ],
    })
  })

  it("keeps a switched-off block only while something is shared", () => {
    const off = (shared: { name: string; path: string }[]) =>
      (
        agentsPayload({
          defaults: {},
          list: [{ id: "alice", knowledge: { enabled: false, shared } }],
        }) as { agents: { list: Record<string, unknown>[] } }
      ).agents.list[0]
    expect(off([])).not.toHaveProperty("knowledge")
    expect(off([{ name: "x", path: "/x" }]).knowledge).toEqual({
      enabled: false,
      shared: [{ name: "x", path: "/x" }],
    })
    expect(parseAgent({ id: "alice", knowledge: [] }).knowledge).toBeUndefined()
    expect(parseAgent({ id: "alice" }).knowledge).toBeUndefined()
  })

  it("turns the knowledge switch over, keeping the shared list", () => {
    const shared = [{ name: "x", path: "/x" }]
    const on = toggleKnowledge({
      id: "alice",
      knowledge: { enabled: false, shared },
    })
    expect(on.knowledge).toEqual({ enabled: true, shared })
    expect(toggleKnowledge(on).knowledge).toEqual({ enabled: false, shared })
    expect(toggleKnowledge({ id: "bob" }).knowledge).toEqual({
      enabled: true,
      shared: [],
    })
  })

  it("writes an agent added on the page from its edited fields only", () => {
    const out = agentsPayload({
      defaults: {},
      list: [{ id: "bob", name: "Bob", tools: [] }],
    }) as { agents: { list: Record<string, unknown>[] } }
    expect(out.agents.list).toEqual([
      {
        id: "bob",
        name: "Bob",
        message: null,
        mcp_tools: [],
        deny_tools: [],
        allowed_folders: [],
      },
    ])
    expect(out).not.toHaveProperty("agents.defaults")
  })
})

describe("agent temperature", () => {
  const payload = (cfg: ReturnType<typeof parseAgentsConfig>) =>
    (agentsPayload(cfg) as { agents: { list: Record<string, unknown>[] } })
      .agents.list[0]

  it("leaves an unset temperature out of the saved payload", () => {
    const cfg = parseAgentsConfig({ agents: { list: [{ id: "alice" }] } })
    expect(cfg.list?.[0].temperature).toBeUndefined()
    expect(payload(cfg)).not.toHaveProperty("temperature")
  })

  it("removes a cleared temperature rather than keeping the loaded one", () => {
    const cfg = parseAgentsConfig({
      agents: { list: [{ id: "alice", temperature: 0.4 }] },
    })
    expect(payload(cfg).temperature).toBe(0.4)
    const cleared = {
      ...cfg,
      list: (cfg.list ?? []).map((a) => ({ ...a, temperature: undefined })),
    }
    expect(payload(cleared)).not.toHaveProperty("temperature")
  })
})

describe("agent max_tool_iterations", () => {
  const payload = (cfg: ReturnType<typeof parseAgentsConfig>) =>
    (agentsPayload(cfg) as { agents: { list: Record<string, unknown>[] } })
      .agents.list[0]

  it("reads the default and the agent's own value", () => {
    const cfg = parseAgentsConfig({
      agents: {
        defaults: { max_tool_iterations: 50 },
        list: [{ id: "alice", max_tool_iterations: 120 }],
      },
    })
    expect(cfg.defaults.max_tool_iterations).toBe(50)
    expect(cfg.list?.[0].max_tool_iterations).toBe(120)
    expect(payload(cfg).max_tool_iterations).toBe(120)
  })

  it("falls back to the server's built-in cap when no default is set", () => {
    for (const defaults of [{}, { max_tool_iterations: 0 }]) {
      const cfg = parseAgentsConfig({
        agents: { defaults, list: [{ id: "alice" }] },
      })
      expect(cfg.defaults.max_tool_iterations).toBe(BUILTIN_MAX_TOOL_ITERATIONS)
    }
    expect(BUILTIN_MAX_TOOL_ITERATIONS).toBe(20)
  })

  it("leaves an unset value out of the saved payload", () => {
    const cfg = parseAgentsConfig({ agents: { list: [{ id: "alice" }] } })
    expect(cfg.list?.[0].max_tool_iterations).toBeUndefined()
    expect(payload(cfg)).not.toHaveProperty("max_tool_iterations")
  })

  it("removes a cleared value rather than keeping the loaded one", () => {
    const cfg = parseAgentsConfig({
      agents: { list: [{ id: "alice", max_tool_iterations: 80 }] },
    })
    const cleared = {
      ...cfg,
      list: (cfg.list ?? []).map((a) => ({
        ...a,
        max_tool_iterations: undefined,
      })),
    }
    expect(payload(cleared)).not.toHaveProperty("max_tool_iterations")
  })

  it("treats zero, negative and fractional values as unset", () => {
    for (const v of [0, -5, 2.5, "12"]) {
      const cfg = parseAgentsConfig({
        agents: { list: [{ id: "alice", max_tool_iterations: v }] },
      })
      expect(cfg.list?.[0].max_tool_iterations).toBeUndefined()
      expect(payload(cfg)).not.toHaveProperty("max_tool_iterations")
    }
  })
})

describe("Agent interaction", () => {
  const agents = [
    { id: "alice", name: "Alice" },
    { id: "bob", name: "Bob" },
  ]

  it("lists the other agents and leaves the agent itself out", () => {
    expect(mayMessageRows([], "alice", agents)).toEqual([
      { id: "bob", label: "Bob", checked: false, configured: true },
    ])
  })

  it("shows an entry naming the agent itself as a not-configured row", () => {
    expect(mayMessageRows(["Alice", "bob"], "alice", agents)).toEqual([
      { id: "bob", label: "Bob", checked: true, configured: true },
      { id: "Alice", label: "Alice", checked: true, configured: false },
    ])
  })

  it("collapses entries that differ only in case", () => {
    expect(mayMessageRows(["Bob", "bob"], "alice", agents)).toEqual([
      { id: "bob", label: "Bob", checked: true, configured: true },
    ])
    expect(mayMessageRows(["Ghost", "ghost"], "alice", agents)).toEqual([
      { id: "bob", label: "Bob", checked: false, configured: true },
      { id: "Ghost", label: "Ghost", checked: true, configured: false },
    ])
  })

  it('"*" checks every other agent and keeps named entries visible', () => {
    expect(mayMessageRows(["*", "bob", "ghost"], "alice", agents)).toEqual([
      { id: "bob", label: "Bob", checked: true, configured: true },
      { id: "ghost", label: "ghost", checked: true, configured: false },
    ])
  })

  it('All agents writes only "*" and turning it off keeps named entries', () => {
    expect(withAllAgents(["bob"], true)).toEqual(["*"])
    expect(withAllAgents(["*", "bob"], false)).toEqual(["bob"])
    expect(withAllAgents(["*"], false)).toEqual([])
  })

  it("toggling removes every case variant and adds the id once", () => {
    expect(toggleAllowAgent(["Bob", "alice", "bob"], "BOB")).toEqual(["alice"])
    expect(toggleAllowAgent(["alice"], "bob")).toEqual(["alice", "bob"])
    expect(toggleAllowAgent([], "Bob")).toEqual(["Bob"])
  })
})

describe("toolGranted", () => {
  // The table config.AgentConfig.IsToolAllowed is checked against
  // (config/tool_grant_cases_test.go).
  it.each(toolGrantCases)(
    "tools $tools, deny_tools $deny_tools: $tool -> $allowed",
    ({ tools, deny_tools, tool, allowed }) => {
      expect(toolGranted(tools, deny_tools, tool)).toBe(allowed)
    },
  )
})

describe("Coding tools", () => {
  it("is the twelve tools", () => {
    expect(CODING_TOOLS).toEqual([
      "file_list",
      "file_glob",
      "file_read_lines",
      "file_search_lines",
      "file_edit_lines",
      "file_insert_lines",
      "file_delete_lines",
      "file_edit",
      "file_write",
      "shell_exec",
      "agent_spawn",
      "session_todo",
    ])
  })

  it("adds all twelve to an empty list", () => {
    expect(withCodingTools([])).toEqual(CODING_TOOLS)
  })

  it("only adds: what is granted stays, and nothing is repeated", () => {
    expect(withCodingTools(["time_now", "file_list"])).toEqual([
      "time_now",
      "file_list",
      ...CODING_TOOLS.filter((n) => n !== "file_list"),
    ])
    const once = withCodingTools(["web_fetch"])
    expect(withCodingTools(once)).toEqual(once)
    // Entries match in any case.
    expect(withCodingTools(["FILE_EDIT", "Shell_Exec"])).not.toContain(
      "file_edit",
    )
  })

  it('counts "*" and prefix entries, except for shell_exec', () => {
    // "*" grants every tool but the shell, which only its own entry grants.
    expect(withCodingTools(["*"])).toEqual(["*", "shell_exec"])
    expect(withCodingTools(["*", "shell_exec"])).toEqual(["*", "shell_exec"])
    expect(withCodingTools(["file_*"])).toEqual([
      "file_*",
      "shell_exec",
      "agent_spawn",
      "session_todo",
    ])
  })
})
