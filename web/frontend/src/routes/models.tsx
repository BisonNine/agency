/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { createFileRoute } from "@tanstack/react-router"

import { ModelsPage } from "@/components/models/models-page"

export const Route = createFileRoute("/models")({
  component: ModelsPage,
})
