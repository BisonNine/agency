/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { createFileRoute, redirect } from "@tanstack/react-router"

import { getSetupStatus } from "@/api/system"
import { ChatPage } from "@/components/chat/chat-page"
import { SETUP_DISMISSED_KEY } from "@/components/setup/dismissed"

export const Route = createFileRoute("/")({
  // First-run convenience: send a fresh, never-saved install straight to the
  // setup wizard. Suppressed once the user has cancelled the wizard this session
  // (so cancelling doesn't bounce them right back), and never blocks chat on a
  // transient API error.
  beforeLoad: async () => {
    try {
      if (sessionStorage.getItem(SETUP_DISMISSED_KEY)) return
    } catch {
      // sessionStorage unavailable — fall through and check setup status.
    }
    let needsSetup = false
    try {
      needsSetup = (await getSetupStatus()).needs_setup
    } catch {
      // Leave needsSetup false: a transient API error must never redirect the
      // user away from chat. (Re-assigning false here was redundant — the
      // initialiser already covers it — and eslint 10's no-useless-assignment
      // says so.)
    }
    if (needsSetup) throw redirect({ to: "/setup" })
  },
  component: ChatPage,
})
