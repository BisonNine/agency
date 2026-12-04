/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { useRouterState } from "@tanstack/react-router"
import type { ReactNode } from "react"
import { Toaster } from "sonner"

import { AppHeader } from "@/components/app-header"
import { AppSidebar } from "@/components/app-sidebar"
import { ConnectionBanner } from "@/components/connection-banner"
import { SidebarProvider } from "@/components/ui/sidebar"
import { TooltipProvider } from "@/components/ui/tooltip"

export function AppLayout({ children }: { children: ReactNode }) {
  // The setup wizard is a focused, full-screen onboarding flow — it renders
  // without the sidebar/header chrome so first-run users aren't distracted by
  // navigation into a not-yet-configured app. The login page likewise: there
  // is nothing to navigate to without a session.
  //
  // The SidebarProvider stays mounted on every route. During a navigation to
  // /login (a session that expired while a page was open) the outgoing page,
  // which uses the sidebar hook, can still be rendered for one frame after the
  // path has changed; dropping the provider on that frame threw
  // "useSidebar must be used within a SidebarProvider". Only the chrome is
  // conditional.
  const pathname = useRouterState({ select: (s) => s.location.pathname })
  const chromeless = pathname === "/setup" || pathname === "/login"

  return (
    <TooltipProvider>
      <SidebarProvider className="flex h-dvh flex-col overflow-hidden">
        {chromeless ? (
          <div className="bg-background h-dvh overflow-y-auto">{children}</div>
        ) : (
          <>
            <AppHeader />
            <ConnectionBanner />

            <div className="flex flex-1 overflow-hidden">
              <AppSidebar />
              <div className="flex w-full flex-col overflow-hidden">
                <main className="flex min-h-0 w-full max-w-full flex-1 flex-col overflow-hidden">
                  {children}
                </main>
              </div>
            </div>
          </>
        )}
        <Toaster position="bottom-center" />
      </SidebarProvider>
    </TooltipProvider>
  )
}
