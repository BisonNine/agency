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

  it("is not sent for a stdio server", () => {
    const server = {
      ...blankServer(),
      name: "bob",
      type: "stdio" as const,
      command: "npx",
      tlsSkipVerify: true,
    }
    const patch = serversToPatch([server], [])
    expect(patch.bob).not.toHaveProperty("tls_skip_verify")
  })
})
