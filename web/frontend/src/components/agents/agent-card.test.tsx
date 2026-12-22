/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react"
import { describe, expect, it, vi } from "vitest"

import { AgentCard } from "./agent-card"

// t resolves keys against the English strings, so the tests read what an
// operator sees.
vi.mock("react-i18next", async () => {
  const en = (await import("@/i18n/locales/en.json")).default as Record<
    string,
    unknown
  >
  const t = (key: string, opts?: Record<string, unknown>) => {
    const value = key
      .split(".")
      .reduce<unknown>(
        (o, k) => (o as Record<string, unknown> | undefined)?.[k],
        en,
      )
    if (typeof value !== "string") return key
    return value.replace(/\{\{(\w+)\}\}/g, (_, name: string) =>
      String(opts?.[name] ?? ""),
    )
  }
  return { useTranslation: () => ({ t }) }
})

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to }: { children: React.ReactNode; to: string }) => (
    <a href={to}>{children}</a>
  ),
}))

vi.mock("./message-tokens-section", () => ({
  MessageTokensSection: () => null,
}))

function renderCard(
  extra: Partial<React.ComponentProps<typeof AgentCard>> = {},
) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={qc}>
      <AgentCard
        label="alice"
        enabled
        selectedModels={[]}
        skills={[]}
        tools={[]}
        availableSkills={[]}
        availableTools={{ tools: [], default_tools: [] }}
        models={[]}
        allowedFolders={[
          { path: "/srv/src", notify: true },
          { path: "/srv/ref", notify: false },
        ]}
        onAllowedFoldersChange={() => {}}
        onModelsChange={() => {}}
        onSkillsChange={() => {}}
        onToolsChange={() => {}}
        {...extra}
      />
    </QueryClientProvider>,
  )
}

// Every switch and setting the card can show, wired so each one renders.
const allSettings: Partial<React.ComponentProps<typeof AgentCard>> = {
  onMessageChange: () => {},
  onTemperatureChange: () => {},
  onMaxToolIterationsChange: () => {},
  onEventRetentionDaysChange: () => {},
  onRetiredRetentionDaysChange: () => {},
  onShareCommonChange: () => {},
  onGlobalCronChange: () => {},
  onMaestroChange: () => {},
  onClassifiersChange: () => {},
  onTaskModelGrantChange: () => {},
  onFusionChange: () => {},
  onForumChange: () => {},
  onCharacterCardChange: () => {},
  onCCv3Change: () => {},
  onCogmemChange: () => {},
  onSummarizationModelsChange: () => {},
  onSubagentModelsChange: () => {},
  onSetDefaultBinding: () => {},
}

// Settings that do nothing for an agent that represents a person.
const personIgnores = [
  "Allow classifiers",
  "Allow task models",
  "Allow forum",
  "Allow character card tools",
  "Character card",
  "Fusion (REST-API tools)",
  "Maestro",
  "Global cron",
  "Cognitive memory",
  "Share common directory",
  "Temperature",
  "Maximum tool steps per turn",
  "Event memory retention (days)",
  "Retired memory retention (days)",
  "Rotating Tokens",
  "Allowed folders",
  "Memory models (optional)",
  "Sub-Agent models (tried in order)",
]

describe("AgentCard allowed folders", () => {
  it("shows one row per folder with its path and notify box, and no name or write control", () => {
    renderCard()
    expect(screen.getByText("Allowed folders")).toBeTruthy()
    expect(
      screen.getByText(
        "File tools can use these folders; write access follows file permissions.",
      ),
    ).toBeTruthy()
    const paths = screen.getAllByLabelText("Folder path") as HTMLInputElement[]
    expect(paths.map((p) => p.value)).toEqual(["/srv/src", "/srv/ref"])
    const notify = screen.getAllByRole("checkbox", {
      name: "Notify on new files",
    })
    expect(notify.map((c) => c.getAttribute("aria-checked"))).toEqual([
      "true",
      "false",
    ])
    expect(screen.queryByText(/write/i, { selector: "label" })).toBeNull()
  })

  it("shows each folder's note and writes an edited one", () => {
    const onChange = vi.fn()
    renderCard({
      allowedFolders: [
        { path: "/opt/audio/in", note: "inbound audio notes" },
        { path: "/srv/src" },
      ],
      onAllowedFoldersChange: onChange,
    })
    const notes = screen.getAllByRole("textbox", {
      name: "Note",
    }) as HTMLInputElement[]
    expect(notes.map((n) => n.value)).toEqual(["inbound audio notes", ""])
    expect(notes[0].maxLength).toBe(100)
    fireEvent.change(notes[1], { target: { value: "sources" } })
    expect(onChange).toHaveBeenLastCalledWith([
      { path: "/opt/audio/in", note: "inbound audio notes" },
      { path: "/srv/src", note: "sources" },
    ])
  })

  it("adds an empty row and removes a row", () => {
    const onChange = vi.fn()
    renderCard({ onAllowedFoldersChange: onChange })
    fireEvent.click(screen.getByText("Add folder"))
    expect(onChange).toHaveBeenLastCalledWith([
      { path: "/srv/src", notify: true },
      { path: "/srv/ref", notify: false },
      { path: "", notify: false },
    ])
    fireEvent.click(screen.getAllByLabelText("Remove folder")[0])
    expect(onChange).toHaveBeenLastCalledWith([
      { path: "/srv/ref", notify: false },
    ])
  })
})

describe("AgentCard ignored allowed folders", () => {
  it("marks a skipped folder in its row with why", () => {
    renderCard({
      allowedFolders: [
        { path: "/srv/src", notify: false },
        { path: "notes", notify: false },
        { path: "/srv/gone", notify: false },
        { path: "/srv/a\nb", notify: false },
      ],
      ignoredFolders: [
        { agent: "alice", path: "notes", reason: "not_absolute" },
        { agent: "alice", path: "/srv/gone", reason: "not_found" },
        { agent: "alice", path: "/srv/a\nb", reason: "line_break" },
      ],
    })
    const notes = screen.getAllByTestId("ignored-folder")
    expect(notes.map((n) => n.textContent)).toEqual([
      "Ignored: not an absolute path",
      "Ignored: folder not found",
      "Ignored: path contains a line break",
    ])
  })

  it("shows no note when no folder is ignored", () => {
    renderCard()
    expect(screen.queryAllByTestId("ignored-folder")).toHaveLength(0)
  })
})

describe("AgentCard voice replies", () => {
  it("shows the switch on by default, with its hint, and reports a flip", () => {
    const onToggle = vi.fn()
    renderCard({ onVoiceRepliesChange: onToggle })
    const sw = screen.getByRole("switch", { name: "Voice replies to devices" })
    expect(sw.getAttribute("aria-checked")).toBe("true")
    expect(
      screen.getByText(
        "Speak replies to devices that ask for audio, using the first working model in the Text to speech list.",
      ),
    ).toBeTruthy()
    fireEvent.click(sw)
    expect(onToggle).toHaveBeenCalledWith(false)
  })

  it("shows the switch off when voice_replies is false", () => {
    renderCard({ voiceReplies: false, onVoiceRepliesChange: vi.fn() })
    expect(
      screen
        .getByRole("switch", { name: "Voice replies to devices" })
        .getAttribute("aria-checked"),
    ).toBe("false")
  })

  it("is not shown for a human agent", () => {
    renderCard({ human: true, onVoiceRepliesChange: vi.fn() })
    expect(
      screen.queryByRole("switch", { name: "Voice replies to devices" }),
    ).toBeNull()
  })
})

describe("AgentCard knowledge bases", () => {
  const shared = [
    { name: "pentesting", path: "/opt/okf/pentesting" },
    { name: "team", path: "/srv/team", write: true },
  ]

  it("shows the switch and the shared rows with their columns", () => {
    const onToggle = vi.fn()
    renderCard({
      knowledge: true,
      onKnowledgeChange: onToggle,
      sharedKnowledge: shared,
      onSharedKnowledgeChange: vi.fn(),
    })
    fireEvent.click(
      screen.getByRole("switch", { name: "Allow knowledge bases" }),
    )
    expect(onToggle).toHaveBeenCalled()
    expect(screen.getByText("Shared knowledge bases")).toBeTruthy()
    const names = screen.getAllByLabelText("Name") as HTMLInputElement[]
    const folders = screen.getAllByLabelText("Folder") as HTMLInputElement[]
    expect(names.map((n) => n.value)).toEqual(["pentesting", "team"])
    expect(folders.map((f) => f.value)).toEqual([
      "/opt/okf/pentesting",
      "/srv/team",
    ])
    const write = screen.getAllByRole("checkbox", { name: "Allow writing" })
    expect(write.map((c) => c.getAttribute("aria-checked"))).toEqual([
      "false",
      "true",
    ])
    expect(screen.queryByTestId("shared-knowledge-unused")).toBeNull()
  })

  it("edits, adds and removes rows", () => {
    const onChange = vi.fn()
    renderCard({
      onKnowledgeChange: vi.fn(),
      sharedKnowledge: shared,
      onSharedKnowledgeChange: onChange,
    })
    fireEvent.change(screen.getAllByLabelText("Name")[0], {
      target: { value: "pt" },
    })
    expect(onChange).toHaveBeenLastCalledWith([
      { name: "pt", path: "/opt/okf/pentesting" },
      shared[1],
    ])
    fireEvent.click(
      screen.getAllByRole("checkbox", { name: "Allow writing" })[0],
    )
    expect(onChange).toHaveBeenLastCalledWith([
      { ...shared[0], write: true },
      shared[1],
    ])
    fireEvent.click(screen.getByText("Add knowledge base"))
    expect(onChange).toHaveBeenLastCalledWith([
      ...shared,
      { name: "", path: "" },
    ])
    fireEvent.click(screen.getAllByLabelText("Remove knowledge base")[1])
    expect(onChange).toHaveBeenLastCalledWith([shared[0]])
  })

  it("says the list is not used while the switch is off", () => {
    renderCard({
      knowledge: false,
      onKnowledgeChange: vi.fn(),
      sharedKnowledge: shared,
      onSharedKnowledgeChange: vi.fn(),
    })
    expect(screen.getByTestId("shared-knowledge-unused").textContent).toBe(
      "Not used: knowledge bases are off for this agent.",
    )
  })

  it("has no note when the switch is off and nothing is shared", () => {
    renderCard({
      onKnowledgeChange: vi.fn(),
      onSharedKnowledgeChange: vi.fn(),
    })
    expect(screen.queryByTestId("shared-knowledge-unused")).toBeNull()
  })

  it("marks a row whose folder is missing and shows the server's refusal", () => {
    renderCard({
      knowledge: true,
      onKnowledgeChange: vi.fn(),
      sharedKnowledge: shared,
      onSharedKnowledgeChange: vi.fn(),
      missingKnowledge: [{ agent: "alice", name: "team", path: "/srv/team" }],
      knowledgeRefusal:
        'Alice has more than one shared knowledge base named "team".',
    })
    const missing = screen.getAllByTestId("shared-knowledge-missing")
    expect(missing.map((m) => m.textContent)).toEqual(["Folder not found"])
    expect(screen.getByTestId("shared-knowledge-refusal").textContent).toBe(
      'Alice has more than one shared knowledge base named "team".',
    )
  })

  it("is not shown for a human agent", () => {
    renderCard({
      human: true,
      onKnowledgeChange: vi.fn(),
      onSharedKnowledgeChange: vi.fn(),
    })
    expect(screen.queryByText("Allow knowledge bases")).toBeNull()
  })
})

describe("AgentCard character card", () => {
  it("warns when the saved card is not in the library", () => {
    renderCard({
      ...allSettings,
      characterCard: "ghost",
      availableCards: [{ id: "alice", name: "Alice" }],
    })
    const note = screen.getByTestId("character-card-missing")
    expect(note.textContent).toContain(
      "This card does not exist in the library.",
    )
    expect(note.querySelector("a")?.getAttribute("href")).toBe("/agent/cards")
    expect(screen.queryByText("ghost (missing)")).not.toBeNull()
  })

  it("shows no warning for a card the library has", () => {
    renderCard({
      ...allSettings,
      characterCard: "alice",
      availableCards: [{ id: "alice", name: "Alice" }],
    })
    expect(screen.queryByTestId("character-card-missing")).toBeNull()
    expect(screen.queryByText("Alice (alice)")).not.toBeNull()
  })

  it("shows no warning when no card is set", () => {
    renderCard({ ...allSettings, characterCard: "" })
    expect(screen.queryByTestId("character-card-missing")).toBeNull()
  })
})

describe("AgentCard classifiers", () => {
  const withSwitch = (
    classifiers: boolean,
    classifierModel: string,
  ): Partial<React.ComponentProps<typeof AgentCard>> => ({
    ...allSettings,
    classifiers,
    classifierModel,
    classifierModels: ["fast", "slow"],
    onClassifierModelChange: () => {},
  })

  it("shows the model selector only while the switch is on", () => {
    renderCard(withSwitch(false, ""))
    expect(screen.queryByText("Classifier model")).toBeNull()
  })

  it("shows the model with no warning when the agent can use it", () => {
    renderCard(withSwitch(true, "fast"))
    expect(screen.queryByText("Classifier model")).not.toBeNull()
    expect(screen.queryByTestId("classifier-model-unusable")).toBeNull()
  })

  it("hands the switch over to the page, on and off", () => {
    const changes: boolean[] = []
    for (const on of [false, true]) {
      renderCard({
        ...withSwitch(on, on ? "fast" : ""),
        onClassifiersChange: (v) => changes.push(v),
      })
      fireEvent.click(screen.getByRole("switch", { name: "Allow classifiers" }))
      cleanup()
    }
    expect(changes).toEqual([true, false])
  })

  it("shows no classifier settings without a handler", () => {
    renderCard({
      ...withSwitch(true, "fast"),
      onClassifiersChange: undefined,
    })
    expect(screen.queryByText("Allow classifiers")).toBeNull()
    expect(screen.queryByText("Classifier model")).toBeNull()
  })

  it("marks a model that is not in Classification where it is set", () => {
    renderCard(withSwitch(true, "gone"))
    expect(screen.getByTestId("classifier-model-unusable").textContent).toBe(
      "Not in Classification, so its classifiers fail. Pick another.",
    )
    expect(screen.queryByText("gone (not in Classification)")).not.toBeNull()
    expect(screen.queryByTestId("classifier-no-classify-models")).toBeNull()
  })

  it("links to Task models when Classification is empty", () => {
    renderCard({ ...withSwitch(false, ""), classifierModels: [] })
    const note = screen.getByTestId("classifier-no-classify-models")
    expect(note.textContent).toBe(
      "No model in Classification. Add one on Task models.",
    )
    expect(note.querySelector("a")?.getAttribute("href")).toBe("/task-models")
  })
})

describe("AgentCard for a person", () => {
  it("shows every setting for an ordinary agent", () => {
    renderCard(allSettings)
    const missing = personIgnores.filter((l) => screen.queryByText(l) === null)
    expect(missing).toEqual([])
  })

  it("hides the settings that have no effect for a person", () => {
    renderCard({ ...allSettings, human: true })
    const shown = personIgnores.filter((l) => screen.queryByText(l) !== null)
    expect(shown).toEqual([])
    expect(
      screen.queryByText("Represents a person: answers are typed by hand."),
    ).not.toBeNull()
    // The default channel is where the person is asked: it stays.
    expect(screen.queryByText("Default Channel")).not.toBeNull()
  })

  it("names the page a human-agent note links to", () => {
    renderCard({
      human: true,
      humanNotes: [
        {
          agent: "bob",
          kind: "not_running",
          message: "Bob has no chat.",
          link: "/channels",
        },
      ],
    })
    const note = screen.getByTestId("human-agent-problem")
    expect(note.textContent).toBe("Not running: Bob has no chat. Channels")
    expect(note.querySelector("a")?.getAttribute("href")).toBe("/channels")
  })

  // An agent has only the tools its list names: an empty list is labelled
  // "No tools", and "Default tools" writes the standard set into the list,
  // leaving shell_exec as it was.
  const catalog = {
    tools: [
      { name: "file_read", description: "" },
      { name: "msg_send", description: "" },
      { name: "web_fetch", description: "" },
    ],
    default_tools: ["file_read", "msg_send"],
  }

  it("labels an agent with no tools", () => {
    renderCard({ availableTools: catalog, tools: [] })
    expect(screen.queryByText("Internal tools: No tools")).not.toBeNull()
  })

  it("Default tools writes the standard set into the list", () => {
    const onToolsChange = vi.fn()
    renderCard({ availableTools: catalog, tools: [], onToolsChange })
    fireEvent.click(screen.getByRole("button", { name: "Default tools" }))
    expect(onToolsChange).toHaveBeenCalledWith(["file_read", "msg_send"])
  })

  it("Default tools keeps shell commands allowed", () => {
    const onToolsChange = vi.fn()
    renderCard({
      availableTools: catalog,
      tools: ["web_fetch", "shell_exec"],
      onToolsChange,
    })
    fireEvent.click(screen.getByRole("button", { name: "Default tools" }))
    expect(onToolsChange).toHaveBeenCalledWith([
      "file_read",
      "msg_send",
      "shell_exec",
    ])
  })

  describe("Coding tools and shell_exec", () => {
    const coding = [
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
    ]
    const codingCatalog = {
      tools: [...coding, "time_now", "web_fetch"].map((name) => ({
        name,
        description: "",
      })),
      default_tools: ["time_now", "web_fetch"],
    }
    const codingButton = () =>
      screen.getByRole("button", { name: "Coding tools" })
    const shellBox = () => screen.getByRole("checkbox", { name: "shell_exec" })

    it("the button adds all twelve and keeps what is granted", () => {
      const onToolsChange = vi.fn()
      renderCard({
        availableTools: codingCatalog,
        tools: ["time_now", "file_glob"],
        onToolsChange,
      })
      fireEvent.click(codingButton())
      expect(onToolsChange).toHaveBeenLastCalledWith([
        "time_now",
        "file_glob",
        ...coding.filter((n) => n !== "file_glob"),
      ])
    })

    it("the button adds nothing already granted and removes nothing", () => {
      const onToolsChange = vi.fn()
      renderCard({
        availableTools: codingCatalog,
        tools: coding,
        onToolsChange,
      })
      fireEvent.click(codingButton())
      expect(onToolsChange).toHaveBeenLastCalledWith(coding)
      cleanup()
      // "*" and a prefix grant the others; only the shell is added by name.
      renderCard({ availableTools: codingCatalog, tools: ["*"], onToolsChange })
      fireEvent.click(codingButton())
      expect(onToolsChange).toHaveBeenLastCalledWith(["*", "shell_exec"])
      cleanup()
      renderCard({
        availableTools: codingCatalog,
        tools: ["file_*", "agent_spawn"],
        onToolsChange,
      })
      fireEvent.click(codingButton())
      expect(onToolsChange).toHaveBeenLastCalledWith([
        "file_*",
        "agent_spawn",
        "shell_exec",
        "session_todo",
      ])
    })

    it("shell_exec is a row of its own, off by default, with a warning", () => {
      const onToolsChange = vi.fn()
      renderCard({ availableTools: codingCatalog, tools: ["*"], onToolsChange })
      // "*" does not grant the shell.
      expect(shellBox().getAttribute("aria-checked")).toBe("false")
      const warning = screen.getByTestId("shell-warning")
      expect(warning.getAttribute("title")).toBe(
        "Full access to this app's account",
      )
      expect(screen.getByTestId("tool-row-shell_exec").contains(warning)).toBe(
        true,
      )
      fireEvent.click(shellBox())
      expect(onToolsChange).toHaveBeenLastCalledWith(["*", "shell_exec"])
      cleanup()
      renderCard({
        availableTools: codingCatalog,
        tools: ["web_fetch", "shell_exec"],
        onToolsChange,
      })
      expect(shellBox().getAttribute("aria-checked")).toBe("true")
      fireEvent.click(shellBox())
      expect(onToolsChange).toHaveBeenLastCalledWith(["web_fetch"])
    })

    it("Default tools does not add shell_exec", () => {
      const onToolsChange = vi.fn()
      renderCard({ availableTools: codingCatalog, tools: [], onToolsChange })
      fireEvent.click(screen.getByRole("button", { name: "Default tools" }))
      expect(onToolsChange).toHaveBeenLastCalledWith(["time_now", "web_fetch"])
    })

    it("marks a ticked tool that Denied tools blocks on its row", () => {
      renderCard({
        availableTools: codingCatalog,
        tools: ["shell_exec", "file_edit", "file_glob"],
        denyTools: ["shell_*", "file_edit"],
        onDenyToolsChange: () => {},
      })
      for (const name of ["shell_exec", "file_edit"]) {
        expect(screen.getByTestId(`tool-row-${name}`).textContent).toContain(
          "Ignored: blocked by Denied tools.",
        )
      }
      expect(
        screen.getByTestId("tool-row-file_glob").textContent,
      ).not.toContain("blocked")
      expect(screen.queryByRole("switch", { name: /shell/i })).toBeNull()
    })
  })

  it("asks before deleting an agent", () => {
    const onDelete = vi.fn()
    renderCard({ name: "Alice", onDelete })
    fireEvent.click(screen.getByRole("button", { name: "Delete agent alice" }))
    expect(onDelete).not.toHaveBeenCalled()
    expect(screen.getByText("Delete Alice?")).toBeTruthy()
    expect(screen.getByText("Its files stay on disk.")).toBeTruthy()
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }))
    expect(onDelete).not.toHaveBeenCalled()
    expect(screen.queryByText("Delete Alice?")).toBeNull()

    fireEvent.click(screen.getByRole("button", { name: "Delete agent alice" }))
    fireEvent.click(screen.getByRole("button", { name: "Delete" }))
    expect(onDelete).toHaveBeenCalledTimes(1)
  })
})

describe("AgentCard Agent interaction", () => {
  const agents = [
    { id: "alice", name: "Alice" },
    { id: "Bob" },
    { id: "carol", name: "Carol" },
  ]
  const mayMessage = (
    extra: Partial<React.ComponentProps<typeof AgentCard>> = {},
  ) => {
    const onAllowAgentsChange = vi.fn()
    renderCard({
      name: "Alice",
      configuredAgents: agents,
      onAllowAgentsChange,
      ...extra,
    })
    return onAllowAgentsChange
  }
  const box = (label: string) =>
    screen.getByRole("checkbox", { name: label }) as HTMLElement

  it("lists the other agents by name, else id, with the saved ones ticked", () => {
    mayMessage({ allowAgents: ["bob"] })
    expect(screen.queryByText("Agent interaction")).not.toBeNull()
    expect(screen.queryByRole("checkbox", { name: "Alice" })).toBeNull()
    expect(box("Bob").getAttribute("aria-checked")).toBe("true")
    expect(box("Carol").getAttribute("aria-checked")).toBe("false")
    expect(box("All agents").getAttribute("aria-checked")).toBe("false")
  })

  it("saves a ticked agent by its configured id and keeps the rest", () => {
    const onChange = mayMessage({ allowAgents: ["BOB"] })
    fireEvent.click(box("Carol"))
    expect(onChange).toHaveBeenLastCalledWith(["BOB", "carol"])
    fireEvent.click(box("Bob"))
    expect(onChange).toHaveBeenLastCalledWith(["carol"])
  })

  it('All agents writes ["*"] and ticks every agent', () => {
    const onChange = mayMessage({ allowAgents: ["bob"] })
    fireEvent.click(box("All agents"))
    expect(onChange).toHaveBeenLastCalledWith(["*"])
    expect(box("Carol").getAttribute("aria-checked")).toBe("true")
  })

  it("keeps an entry that names no other agent visible and removable", () => {
    const onChange = mayMessage({ allowAgents: ["dave", "bob"] })
    expect(box("dave").getAttribute("aria-checked")).toBe("true")
    expect(screen.queryByText("(not another configured agent)")).not.toBeNull()
    fireEvent.click(box("dave"))
    expect(onChange).toHaveBeenLastCalledWith(["bob"])
  })

  it("says the agent can message no one when the tool is granted", () => {
    mayMessage({ tools: ["agent_message"], allowAgents: [] })
    expect(screen.getByTestId("may-message-note").textContent).toBe(
      "Alice can't message any agent yet.",
    )
  })

  it("says the list has no effect without the tool", () => {
    mayMessage({ tools: ["file_read"], allowAgents: ["bob"] })
    expect(screen.getByTestId("may-message-note").textContent).toBe(
      "No effect until agent_message is ticked above.",
    )
  })

  it("treats a denied agent_message as not granted", () => {
    mayMessage({
      tools: ["*"],
      denyTools: ["agent_*"],
      allowAgents: ["bob"],
    })
    expect(screen.getByTestId("may-message-note").textContent).toBe(
      "No effect until agent_message is ticked above.",
    )
  })

  it("shows no no-effect note when agent_spawn reads the list", () => {
    mayMessage({ tools: ["agent_spawn"], allowAgents: ["bob"] })
    expect(screen.queryByTestId("may-message-note")).toBeNull()
  })

  it("shows no no-effect note when the forum reads the list", () => {
    mayMessage({ forum: true, allowAgents: ["bob"] })
    expect(screen.queryByTestId("may-message-note")).toBeNull()
  })

  it("shows no note when the tool and the list agree", () => {
    mayMessage({ tools: ["agent_message"], allowAgents: ["bob"] })
    expect(screen.queryByTestId("may-message-note")).toBeNull()
  })
})

describe("AgentCard Sub-Agent models", () => {
  const model = (name: string, index: number) =>
    ({
      index,
      model_name: name,
      model: name,
      provider: "p",
      enabled: true,
      configured: true,
      is_default: false,
    }) as React.ComponentProps<typeof AgentCard>["models"][number]
  const models = [model("fast", 0), model("slow", 1)]

  it("lists the saved worker models in order and says they are exclusive", () => {
    renderCard({
      models,
      subagentModels: ["slow", "fast"],
      onSubagentModelsChange: () => {},
    })
    const section = screen
      .getByText("Sub-Agent models (tried in order)")
      .closest("div")!
    const rows = [...section.querySelectorAll(".font-mono")].map(
      (el) => el.textContent,
    )
    expect(rows).toEqual(["slow", "fast"])
    expect(
      screen.queryByText(
        "Sub-agents this agent starts run on these models and no others.",
      ),
    ).not.toBeNull()
    expect(screen.queryByText("Sub-agents use the models above.")).toBeNull()
  })

  it("says workers use the agent's own models when the list is empty", () => {
    renderCard({ models, onSubagentModelsChange: () => {} })
    expect(
      screen.queryByText("Sub-agents use the models above."),
    ).not.toBeNull()
    expect(screen.queryByText("Add sub-agent model…")).not.toBeNull()
  })

  it("adding a model reports the new list", () => {
    const onChange = vi.fn()
    renderCard({
      models,
      subagentModels: ["fast"],
      onSubagentModelsChange: onChange,
    })
    const section = screen
      .getByText("Sub-Agent models (tried in order)")
      .closest("div")!
    const add = within(section).getByRole("combobox")
    fireEvent.keyDown(add, { key: "ArrowDown" })
    fireEvent.click(screen.getByRole("option", { name: "slow" }))
    expect(onChange).toHaveBeenCalledWith(["fast", "slow"])
  })

  it("removing a model reports the list without it", () => {
    const onChange = vi.fn()
    renderCard({
      models,
      subagentModels: ["fast", "slow"],
      onSubagentModelsChange: onChange,
    })
    const section = screen
      .getByText("Sub-Agent models (tried in order)")
      .closest("div")!
    fireEvent.click(within(section).getAllByTitle("Remove")[0])
    expect(onChange).toHaveBeenCalledWith(["slow"])
  })
})

describe("AgentCard task models", () => {
  it("ticks the granted kinds and hands a change to the page", () => {
    const changes: [string, boolean][] = []
    renderCard({
      ...allSettings,
      taskModelGrant: { image: true },
      taskKindsWithModels: ["text", "image", "tts", "stt"],
      onTaskModelGrantChange: (kind, on) => changes.push([kind, on]),
    })
    const images = screen.getByLabelText("Allow task models: Images")
    expect(images.getAttribute("data-state")).toBe("checked")
    const text = screen.getByLabelText("Allow task models: Text")
    expect(text.getAttribute("data-state")).toBe("unchecked")
    fireEvent.click(text)
    fireEvent.click(images)
    expect(changes).toEqual([
      ["text", true],
      ["image", false],
    ])
    expect(screen.queryByTestId("task-grant-no-model-text")).toBeNull()
  })

  it("links to Task models for a kind whose list is empty, naming the list", () => {
    renderCard({ ...allSettings, taskKindsWithModels: ["text"] })
    expect(screen.queryByTestId("task-grant-no-model-text")).toBeNull()
    const note = screen.getByTestId("task-grant-no-model-stt")
    expect(note.textContent).toBe(
      "No model in Transcription. Add one on Task models.",
    )
    expect(note.querySelector("a")?.getAttribute("href")).toBe("/task-models")
    expect(screen.getByTestId("task-grant-no-model-image").textContent).toBe(
      "No model in Generate images. Add one on Task models.",
    )
    expect(screen.getByTestId("task-grant-no-model-tts").textContent).toBe(
      "No model in Text to speech. Add one on Task models.",
    )
  })
})

describe("AgentCard task models and agent_spawn", () => {
  it("says the boxes need agent_spawn when the agent lacks it", () => {
    renderCard({ ...allSettings, taskKindsWithModels: ["text"] })
    expect(screen.getByTestId("task-models-no-spawn").textContent).toBe(
      "Needs the agent_spawn tool.",
    )
  })

  it("says nothing when the agent has agent_spawn", () => {
    renderCard({
      ...allSettings,
      tools: ["agent_spawn"],
      taskKindsWithModels: ["text"],
    })
    expect(screen.queryByTestId("task-models-no-spawn")).toBeNull()
  })

  it("says it again when agent_spawn is denied", () => {
    renderCard({
      ...allSettings,
      tools: ["agent_spawn"],
      denyTools: ["agent_*"],
    })
    expect(screen.queryByTestId("task-models-no-spawn")).not.toBeNull()
  })
})

describe("AgentCard task models while saving", () => {
  it("disables the boxes while a grant change is saved", () => {
    const changes: string[] = []
    renderCard({
      ...allSettings,
      taskModelsSaving: true,
      onTaskModelGrantChange: (kind) => changes.push(kind),
    })
    for (const label of [
      "Text",
      "Images",
      "Speech (TTS)",
      "Transcription (STT)",
    ]) {
      const box = screen.getByLabelText(`Allow task models: ${label}`)
      expect(box.hasAttribute("disabled")).toBe(true)
      fireEvent.click(box)
    }
    expect(changes).toEqual([])
  })

  it("enables them again once saved", () => {
    renderCard({ ...allSettings, taskModelsSaving: false })
    expect(
      screen
        .getByLabelText("Allow task models: Images")
        .hasAttribute("disabled"),
    ).toBe(false)
  })
})

describe("AgentCard maximum tool steps", () => {
  it("shows the value and the default, and clearing it reports undefined", () => {
    const onChange = vi.fn()
    renderCard({
      maxToolIterations: 120,
      defaultMaxToolIterations: 50,
      onMaxToolIterationsChange: onChange,
    })
    const input = screen.getByLabelText(
      "Maximum tool steps per turn",
    ) as HTMLInputElement
    expect(input.value).toBe("120")
    expect(input.placeholder).toBe("50")
    expect(screen.getByText("(blank uses the default, 50)")).toBeTruthy()

    fireEvent.change(input, { target: { value: "80" } })
    expect(onChange).toHaveBeenLastCalledWith(80)
    fireEvent.change(input, { target: { value: "" } })
    expect(onChange).toHaveBeenLastCalledWith(undefined)
  })

  it("shows the server's built-in cap when no default is given", () => {
    renderCard({ onMaxToolIterationsChange: () => {} })
    expect(screen.getByText("(blank uses the default, 20)")).toBeTruthy()
  })
})
