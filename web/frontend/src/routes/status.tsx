/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { createFileRoute } from "@tanstack/react-router"

import { StatusPage } from "@/components/status/status-page"

export const Route = createFileRoute("/status")({
  component: StatusPage,
})
