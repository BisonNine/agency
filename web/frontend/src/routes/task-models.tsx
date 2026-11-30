/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { createFileRoute } from "@tanstack/react-router"

import { TaskModelsPage } from "@/components/task-models/task-models-page"

export const Route = createFileRoute("/task-models")({
  component: TaskModelsPage,
})
