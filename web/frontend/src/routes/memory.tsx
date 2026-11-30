/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { createFileRoute } from "@tanstack/react-router"

import { MemoryPage } from "@/components/memory/memory-page"

export const Route = createFileRoute("/memory")({
  component: MemoryPage,
})
