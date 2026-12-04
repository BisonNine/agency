/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { createFileRoute } from "@tanstack/react-router"

import { MCPLayout } from "@/components/mcp/mcp-layout"

export const Route = createFileRoute("/mcp")({
  component: MCPLayout,
})
