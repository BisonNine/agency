/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { createFileRoute } from "@tanstack/react-router"

import { MCPConfigPage } from "@/components/mcp/mcp-page"

export const Route = createFileRoute("/mcp/config")({
  component: MCPConfigPage,
})
