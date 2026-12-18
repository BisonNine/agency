/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { fireEvent, render, screen, waitFor } from "@testing-library/react"
import { afterEach, describe, expect, it, vi } from "vitest"

import { SidebarProvider } from "@/components/ui/sidebar"

import { ModulesPage } from "./modules-page"

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, vars?: Record<string, string>) =>
      vars ? `${key} ${JSON.stringify(vars)}` : key,
  }),
}))

function renderPage() {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  // SidebarProvider because PageHeader reads the sidebar context.
  return render(
    <QueryClientProvider client={qc}>
      <SidebarProvider>
        <ModulesPage />
      </SidebarProvider>
    </QueryClientProvider>,
  )
}

// A module the page has never heard of: the page lists what the server sends.
const sample = {
  modules: [
    {
      id: "maestro",
      name: "Maestro",
      description: "Task orchestration.",
      enabled: true,
      default: true,
    },
    {
      id: "kanban",
      name: "Kanban",
      description: "Boards and cards.",
      enabled: false,
      default: false,
    },
  ],
}

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  })
}

afterEach(() => {
  vi.restoreAllMocks()
})

describe("ModulesPage", () => {
  it("lists every module the server sends, with its switch", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(json(sample))
    renderPage()

    const list = await screen.findByTestId("modules-list")
    expect(list.children).toHaveLength(2)
    expect(screen.getByTestId("module-maestro").textContent).toContain(
      "Task orchestration.",
    )
    expect(screen.getByTestId("module-kanban").textContent).toContain("Kanban")

    const on = screen.getByTestId("module-maestro-switch")
    const off = screen.getByTestId("module-kanban-switch")
    expect(on.getAttribute("aria-checked")).toBe("true")
    expect(off.getAttribute("aria-checked")).toBe("false")
    expect(screen.getByTestId("module-maestro-state").textContent).toBe(
      "pages.modules.on",
    )
    expect(screen.getByTestId("module-kanban-state").textContent).toBe(
      "pages.modules.off",
    )
    // Each switch is named by its module.
    expect(screen.getByRole("switch", { name: /Maestro/ })).toBe(on)
    expect(screen.getByRole("switch", { name: /Kanban/ })).toBe(off)
  })

  it("turns a module off and shows the state the server answers with", async () => {
    const after = {
      modules: [{ ...sample.modules[0], enabled: false }, sample.modules[1]],
    }
    const fetchMock = vi
      .spyOn(globalThis, "fetch")
      .mockImplementation(async (_input, init) =>
        init?.method === "PUT" ? json(after) : json(sample),
      )
    renderPage()

    fireEvent.click(await screen.findByTestId("module-maestro-switch"))
    await waitFor(() =>
      expect(
        screen
          .getByTestId("module-maestro-switch")
          .getAttribute("aria-checked"),
      ).toBe("false"),
    )
    const put = fetchMock.mock.calls.find(([, init]) => init?.method === "PUT")
    expect(put?.[0]).toBe("/api/modules/maestro")
    expect(put?.[1]?.body).toBe(JSON.stringify({ enabled: false }))
    expect(screen.queryByTestId("modules-error")).toBeNull()
  })

  it("turns a module on", async () => {
    const after = {
      modules: [sample.modules[0], { ...sample.modules[1], enabled: true }],
    }
    const fetchMock = vi
      .spyOn(globalThis, "fetch")
      .mockImplementation(async (_input, init) =>
        init?.method === "PUT" ? json(after) : json(sample),
      )
    renderPage()

    fireEvent.click(await screen.findByTestId("module-kanban-switch"))
    await waitFor(() =>
      expect(
        screen.getByTestId("module-kanban-switch").getAttribute("aria-checked"),
      ).toBe("true"),
    )
    const put = fetchMock.mock.calls.find(([, init]) => init?.method === "PUT")
    expect(put?.[0]).toBe("/api/modules/kanban")
    expect(put?.[1]?.body).toBe(JSON.stringify({ enabled: true }))
  })

  it("keeps the switch and says why when the change is refused", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (_input, init) =>
      init?.method === "PUT"
        ? json({ errors: ["The disk is full."] }, 500)
        : json(sample),
    )
    renderPage()

    fireEvent.click(await screen.findByTestId("module-maestro-switch"))
    const err = await screen.findByTestId("modules-error")
    expect(err.textContent).toContain("The disk is full.")
    expect(
      screen.getByTestId("module-maestro-switch").getAttribute("aria-checked"),
    ).toBe("true")
  })

  it("says so when the list cannot be loaded", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(json({}, 500))
    renderPage()
    expect(await screen.findByText("pages.modules.load_error")).toBeTruthy()
    expect(screen.queryByTestId("modules-list")).toBeNull()
  })
})
