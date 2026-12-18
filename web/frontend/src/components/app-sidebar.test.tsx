/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/
import { fireEvent, render, screen, waitFor } from "@testing-library/react"
import { describe, expect, it, vi } from "vitest"

import { logout } from "@/api/auth"
import { SidebarProvider } from "@/components/ui/sidebar"
import { TooltipProvider } from "@/components/ui/tooltip"
import { setProductNames } from "@/store/product"

import { AppSidebar } from "./app-sidebar"

vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}))

// The sidebar links everywhere; the router is not mounted here.
vi.mock("@tanstack/react-router", () => ({
  Link: ({
    children,
    to,
    ...rest
  }: {
    children: React.ReactNode
    to: string
  }) => (
    <a href={to} {...rest}>
      {children}
    </a>
  ),
  useRouterState: () => ({ location: { pathname: "/agents" } }),
}))

vi.mock("@/api/auth", () => ({ logout: vi.fn() }))
vi.mock("@/api/system", () => ({
  getVersion: vi.fn().mockResolvedValue({ version: "1.2.3" }),
}))
vi.mock("@/hooks/use-sidebar-channels", () => ({
  useSidebarChannels: () => ({ channelItems: [] }),
}))
vi.mock("@/lib/agency-chat-controller", () => ({ teardownChatStore: vi.fn() }))

async function renderSidebar() {
  // The product name comes from the server; the sidebar holds none of its own.
  setProductNames({ name: "Alice" })
  const view = render(
    <TooltipProvider>
      <SidebarProvider>
        <AppSidebar />
      </SidebarProvider>
    </TooltipProvider>,
  )
  // The footer version lands asynchronously; wait for it so the state
  // update happens inside the test.
  await screen.findByText("Alice v1.2.3")
  return view
}

describe("AppSidebar", () => {
  it("names the product from the server in the footer", async () => {
    await renderSidebar()
    expect(screen.getByTestId("nav-product").textContent).toBe("Alice v1.2.3")
  })

  it("renders Chat as a direct link, not a disclosure group", async () => {
    await renderSidebar()

    const chat = screen.getByTestId("nav-chat")
    expect(chat.tagName).toBe("A")
    expect(chat.getAttribute("href")).toBe("/")
    expect(chat.textContent).toBe("navigation.chat")
    expect(screen.queryByRole("button", { name: "navigation.chat" })).toBeNull()

    // The groups with several children are still disclosure controls.
    const models = screen.getByRole("button", {
      name: "navigation.model_group",
    })
    expect(models.getAttribute("aria-expanded")).not.toBeNull()
  })

  it("links the manual in a new tab", async () => {
    await renderSidebar()

    const manual = screen.getByTestId("nav-manual")
    expect(manual.tagName).toBe("A")
    expect(manual.getAttribute("href")).toBe("/manual/")
    expect(manual.getAttribute("target")).toBe("_blank")
    expect(manual.getAttribute("rel")).toContain("noopener")
    expect(manual.textContent).toBe("navigation.manual")
  })

  // Sign out is an entry of the menu, right after Check up, not a small
  // control beside the version in the footer.
  it("has Sign out in the menu after Check up", async () => {
    await renderSidebar()

    const signOut = screen.getByTestId("nav-logout")
    expect(signOut.tagName).toBe("BUTTON")
    expect(signOut.textContent).toBe("auth.logout")

    const report = screen.getByTestId("nav-report")
    expect(report.textContent).toBe("navigation.report")
    const menu = report.closest("ul")
    expect(menu).not.toBeNull()
    expect(signOut.closest("ul")).toBe(menu)
    const entries = Array.from(menu!.children)
    expect(entries.indexOf(signOut.closest("li")!)).toBe(
      entries.indexOf(report.closest("li")!) + 1,
    )

    // The footer line is the product and version only.
    const product = screen.getByTestId("nav-product")
    expect(product.querySelector("button")).toBeNull()
    expect(product.parentElement!.contains(signOut)).toBe(false)
  })

  it("signs out when Sign out is clicked", async () => {
    // jsdom cannot navigate; the redirect is not what this checks.
    const assign = vi.fn()
    const original = window.location
    Object.defineProperty(window, "location", {
      configurable: true,
      value: { ...original, assign },
    })
    try {
      await renderSidebar()
      fireEvent.click(screen.getByTestId("nav-logout"))
      await waitFor(() => expect(logout).toHaveBeenCalledTimes(1))
      await waitFor(() => expect(assign).toHaveBeenCalledTimes(1))
    } finally {
      Object.defineProperty(window, "location", {
        configurable: true,
        value: original,
      })
    }
  })

  // Tools are granted per agent on the Agents page; there is no Tools page.
  it("has no Tools entry", async () => {
    const { container } = await renderSidebar()

    // Open every group and nested group, so every link is rendered.
    for (;;) {
      const closed = container.querySelector('[aria-expanded="false"]')
      if (!closed) break
      fireEvent.click(closed)
    }
    expect(container.querySelector('a[href="/agents"]')).not.toBeNull()
    expect(container.querySelector('a[href="/mcp/servers"]')).not.toBeNull()
    // Modules sits with the other install-wide settings.
    expect(container.querySelector('a[href="/modules"]')?.textContent).toBe(
      "navigation.modules",
    )

    expect(screen.queryByText("navigation.tools")).toBeNull()
    expect(container.querySelector('a[href="/tools"]')).toBeNull()
    expect(container.querySelector('a[href^="/agent/tools"]')).toBeNull()
  })
})
