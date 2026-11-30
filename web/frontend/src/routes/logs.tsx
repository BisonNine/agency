/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { createFileRoute } from "@tanstack/react-router"

import { LogsPage } from "@/components/logs/logs-page"

export const Route = createFileRoute("/logs")({
  component: LogsPage,
})
