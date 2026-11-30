/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { createFileRoute } from "@tanstack/react-router"

import { AgentsPage } from "@/components/agents/agents-page"

export const Route = createFileRoute("/agents")({
  component: AgentsPage,
})
