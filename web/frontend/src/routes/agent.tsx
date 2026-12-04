/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { createFileRoute } from "@tanstack/react-router"

import { AgentLayout } from "@/components/agents/agent-layout"

export const Route = createFileRoute("/agent")({
  component: AgentLayout,
})
