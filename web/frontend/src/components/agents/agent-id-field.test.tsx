/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { fireEvent, render, screen } from "@testing-library/react"
import { useState } from "react"
import { describe, expect, it, vi } from "vitest"

import cases from "../../../../../config/testdata/agent_id_cases.json"
import { AgentIdField } from "./agent-id-field"
import {
  agentIdProblem,
  isValidAgentId,
  newAgentIdProblem,
  normalizeAgentId,
  sameAgentId,
} from "./agent-model"

// t resolves keys against the English strings, so the tests read what an
// operator sees.
vi.mock("react-i18next", async () => {
  const en = (await import("@/i18n/locales/en.json")).default as Record<
    string,
    unknown
  >
  const t = (key: string) => {
    const value = key
      .split(".")
      .reduce<unknown>(
        (o, k) => (o as Record<string, unknown> | undefined)?.[k],
        en,
      )
    return typeof value === "string" ? value : key
  }
  return { useTranslation: () => ({ t }) }
})

function Harness({ initial = "" }: { initial?: string }) {
  const [value, setValue] = useState(initial)
  return (
    <AgentIdField value={value} existingIds={["bob"]} onChange={setValue} />
  )
}

describe("agentIdProblem", () => {
  it("accepts valid ids in either case", () => {
    for (const id of [
      "alice",
      "Bob",
      "bOB",
      "bob-2",
      "a_b",
      "main",
      "MAIN",
      "b".repeat(32),
      "temp2",
      "template",
    ]) {
      expect(agentIdProblem(id)).toBeNull()
    }
  })

  it("gives the sentence the server gives", () => {
    const long = "a".repeat(65)
    expect(agentIdProblem("Alice.Smith")).toBe(
      'Agent id "Alice.Smith" may use only letters, digits, - and _; use "Alice-Smith".',
    )
    expect(agentIdProblem(" alice")).toBe(
      'Agent id " alice" may use only letters, digits, - and _; use "alice".',
    )
    expect(agentIdProblem("-alice")).toBe(
      'Agent id "-alice" must start with a letter or digit; use "alice".',
    )
    expect(agentIdProblem(long)).toBe(
      `Agent id "${long}" is longer than 32 characters; use "${"a".repeat(32)}".`,
    )
    expect(agentIdProblem("b".repeat(33))).toBe(
      `Agent id "${"b".repeat(33)}" is longer than 32 characters; use "${"b".repeat(32)}".`,
    )
    expect(agentIdProblem("temp")).toBe(
      'Agent id "temp" is reserved; use "temp-2".',
    )
    expect(agentIdProblem("Temp")).toBe(
      'Agent id "Temp" is reserved; use "Temp-2".',
    )
    expect(agentIdProblem("TEMP")).toBe(
      'Agent id "TEMP" is reserved; use "TEMP-2".',
    )
    expect(agentIdProblem("!!!")).toBe(
      'Agent id "!!!" may use only letters, digits, - and _.',
    )
    expect(agentIdProblem("")).toBe(
      'An agent has no id; give it one, such as "alice".',
    )
  })

  it("normalizes as config.NormalizeAgentID does", () => {
    expect(normalizeAgentId("  Bob.Smith  ")).toBe("bob-smith")
    expect(normalizeAgentId("Bob")).toBe("bob")
    expect(normalizeAgentId("")).toBe("main")
    expect(normalizeAgentId("_x")).toBe("x")
    expect(normalizeAgentId("", "agent")).toBe("agent")
  })

  it("keeps a temporary agent's UUID id as it is", () => {
    const uuid = "0b6f2c1e-4a5d-4e8f-9a1b-2c3d4e5f6a7b"
    expect(isValidAgentId(uuid)).toBe(true)
    expect(normalizeAgentId(uuid)).toBe(uuid)
    expect(sameAgentId(uuid, uuid.toUpperCase())).toBe(true)
  })
})

// The table config/agent_id_rule_test.go checks the Go rule against, so the
// two copies cannot drift.
describe("agent id rule (shared cases)", () => {
  it.each(cases)("$input", (c) => {
    const { input, normalized, valid, problem } = c
    const taken = "taken" in c ? c.taken : []
    expect(isValidAgentId(input)).toBe(valid)
    expect(normalizeAgentId(input)).toBe(normalized)
    expect(agentIdProblem(input, taken)).toBe(problem)
  })
})

describe("newAgentIdProblem", () => {
  it("refuses an id another agent has, as the server does", () => {
    expect(newAgentIdProblem("alice", ["alice", "bob"])).toBe(
      'Agent id "alice" is used twice; give each agent its own id.',
    )
    expect(newAgentIdProblem("carol", ["alice", "bob"])).toBeNull()
    expect(newAgentIdProblem("Alice", ["alice"])).toBe(
      'Agent ids "alice" and "Alice" name the same agent; give each agent its own id.',
    )
    expect(newAgentIdProblem("Alice.B", ["alice"])).toBe(
      agentIdProblem("Alice.B"),
    )
  })

  it("suggests an id no agent has yet", () => {
    expect(newAgentIdProblem("bob smith", ["Bob-Smith"])).toBe(
      'Agent id "bob smith" may use only letters, digits, - and _; use "bob-smith-2".',
    )
  })
})

describe("sameAgentId", () => {
  it("compares ids ignoring case", () => {
    expect(sameAgentId("Bob", "bob")).toBe(true)
    expect(sameAgentId("bOB", "BOB")).toBe(true)
    expect(sameAgentId("bob", "alice")).toBe(false)
    expect(sameAgentId("", "main")).toBe(false)
  })
})

describe("AgentIdField", () => {
  it("shows the refusal for an id already in use", () => {
    render(<Harness />)
    fireEvent.change(screen.getByLabelText("Agent ID"), {
      target: { value: "bob" },
    })
    expect(
      screen.getByText(
        'Agent id "bob" is used twice; give each agent its own id.',
      ),
    ).toBeTruthy()
    expect(screen.getByPlaceholderText("Agent ID (e.g. alice)")).toBeTruthy()
  })

  it("shows the refusal for an id in use in another case", () => {
    render(<Harness />)
    fireEvent.change(screen.getByLabelText("Agent ID"), {
      target: { value: "BOB" },
    })
    expect(
      screen.getByText(
        'Agent ids "bob" and "BOB" name the same agent; give each agent its own id.',
      ),
    ).toBeTruthy()
  })

  it("shows the refusal while the id is invalid", () => {
    render(<Harness />)
    const input = screen.getByLabelText("Agent ID")
    expect(screen.queryByText(/Agent id/)).toBeNull()

    fireEvent.change(input, { target: { value: "Alice Smith" } })
    expect(
      screen.getByText(
        'Agent id "Alice Smith" may use only letters, digits, - and _; use "Alice-Smith".',
      ),
    ).toBeTruthy()
    expect(input.getAttribute("aria-invalid")).toBe("true")

    fireEvent.change(input, { target: { value: "Alice" } })
    expect(screen.queryByText(/Agent id/)).toBeNull()
    expect(input.getAttribute("aria-invalid")).toBe("false")
  })
})
