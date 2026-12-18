/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/
import { createFileRoute } from "@tanstack/react-router"

import { ModulesPage } from "@/components/modules/modules-page"

export const Route = createFileRoute("/modules")({
  component: ModulesPage,
})
