/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { createFileRoute } from "@tanstack/react-router"

import { ProvidersPage } from "@/components/providers/providers-page"

export const Route = createFileRoute("/providers")({
  component: ProvidersPage,
})
