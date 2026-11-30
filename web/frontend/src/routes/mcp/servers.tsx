/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { createFileRoute } from "@tanstack/react-router"

import { MCPServersPage } from "@/components/mcp/mcp-servers-page"

export const Route = createFileRoute("/mcp/servers")({
  component: MCPServersPage,
})
