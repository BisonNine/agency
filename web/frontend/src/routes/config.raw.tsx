/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { createFileRoute } from "@tanstack/react-router"

import { RawConfigPage } from "@/components/config/raw-config-page"

export const Route = createFileRoute("/config/raw")({
  component: RawConfigPage,
})
