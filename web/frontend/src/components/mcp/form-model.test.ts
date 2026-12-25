/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { describe, expect, it } from "vitest"

import { blankServer, serversFromConfig, serversToPatch } from "./form-model"

function configWith(server: Record<string, unknown>) {
  return { tools: { mcp: { servers: { alice: server } } } }
}

describe("tls_skip_verify", () => {
  it("is off when the key is absent", () => {
    const [s] = serversFromConfig(
      configWith({ enabled: true, type: "http", url: "https://alice.example" }),
    )
    expect(s.tlsSkipVerify).toBe(false)
  })

  it("loads true and saves it back", () => {
    const servers = serversFromConfig(
      configWith({
        enabled: true,
        type: "http",
        url: "https://alice.example",
        tls_skip_verify: true,
      }),
    )
    expect(servers[0].tlsSkipVerify).toBe(true)
    const patch = serversToPatch(servers, servers)
    expect(patch.alice).toMatchObject({ tls_skip_verify: true })
  })

  it("sends an explicit false to turn it off", () => {
    const server = {
      ...blankServer(),
      name: "alice",
      url: "https://alice.example",
    }
    const patch = serversToPatch([server], [])
    expect(patch.alice).toMatchObject({ tls_skip_verify: false })
  })

  it("is sent as false for a stdio server", () => {
    const server = {
      ...blankServer(),
      name: "bob",
      type: "stdio" as const,
      command: "npx",
      tlsSkipVerify: true,
    }
    const patch = serversToPatch([server], [])
    expect(patch.bob).toMatchObject({ tls_skip_verify: false })
  })
})

// The patch is a JSON merge patch: an omitted key keeps its stored value, so
// every field the form shows as empty or off must be sent as null or false.
describe("clearing a setting", () => {
  const stdio = {
    enabled: true,
    type: "stdio",
    command: "npx",
    args: ["-y", "alice-mcp"],
    env: { ALICE_TOKEN: "t", BOB_TOKEN: "u" },
    env_file: "alice.env",
    reveal_together: true,
  }
  const http = {
    enabled: true,
    type: "http",
    url: "https://bob.example/mcp",
    headers: { Authorization: "Bearer x", "X-Bob": "1" },
    tls_skip_verify: true,
    reveal_together: true,
  }

  function edit(server: Record<string, unknown>, change: object) {
    const baseline = serversFromConfig(configWith(server))
    const next = [{ ...baseline[0], ...change }]
    return serversToPatch(next, baseline).alice as Record<string, unknown>
  }

  it("turns off reveal together", () => {
    expect(edit(http, { revealTogether: false })).toMatchObject({
      reveal_together: false,
    })
  })

  it("deletes all headers", () => {
    expect(edit(http, { headers: "" })).toMatchObject({ headers: null })
  })

  it("deletes a removed header and keeps the others", () => {
    expect(edit(http, { headers: "Authorization: Bearer x" })).toMatchObject({
      headers: { Authorization: "Bearer x", "X-Bob": null },
    })
  })

  it("deletes all env entries, the env file, and the arguments", () => {
    expect(edit(stdio, { env: "", envFile: "", args: "" })).toMatchObject({
      env: null,
      env_file: null,
      args: null,
    })
  })

  it("deletes a removed env entry and keeps the others", () => {
    expect(edit(stdio, { env: "ALICE_TOKEN=t" })).toMatchObject({
      env: { ALICE_TOKEN: "t", BOB_TOKEN: null },
    })
  })

  it("clears the http settings when the type changes to stdio", () => {
    expect(edit(http, { type: "stdio", command: "npx" })).toEqual({
      enabled: true,
      type: "stdio",
      command: "npx",
      args: null,
      env: null,
      env_file: null,
      url: null,
      headers: null,
      tls_skip_verify: false,
      reveal_together: true,
    })
  })

  it("clears the stdio settings when the type changes to http", () => {
    expect(
      edit(stdio, { type: "http", url: "https://alice.example/mcp" }),
    ).toEqual({
      enabled: true,
      type: "http",
      command: null,
      args: null,
      env: null,
      env_file: null,
      url: "https://alice.example/mcp",
      headers: null,
      tls_skip_verify: false,
      reveal_together: true,
    })
  })
})
