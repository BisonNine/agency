/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/
import { fireEvent, render, screen } from "@testing-library/react"
import { describe, expect, it, vi } from "vitest"

import { SidebarProvider } from "@/components/ui/sidebar"
import { TooltipProvider } from "@/components/ui/tooltip"

import { AppHeader } from "./app-header"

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
}))

const toggleTheme = vi.fn()
vi.mock("@/hooks/use-theme.ts", () => ({
  useTheme: () => ({ theme: "dark", toggleTheme }),
}))

function renderHeader() {
  return render(
    <TooltipProvider>
      <SidebarProvider>
        <AppHeader />
      </SidebarProvider>
    </TooltipProvider>,
  )
}

describe("AppHeader", () => {
  // The manual is linked from the sidebar; the header links nowhere outside
  // the WebUI.
  it("has no link that leaves the WebUI", () => {
    const { container } = renderHeader()
    expect(container.querySelector('a[target="_blank"]')).toBeNull()
    expect(container.querySelector('a[href^="http"]')).toBeNull()
  })

  it("keeps the theme switch", () => {
    renderHeader()
    fireEvent.click(
      screen.getByRole("button", { name: "Switch to light theme" }),
    )
    expect(toggleTheme).toHaveBeenCalledTimes(1)
  })
})
