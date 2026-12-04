/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { createFileRoute } from "@tanstack/react-router"

import { SetupWizard } from "@/components/setup/setup-wizard"

export const Route = createFileRoute("/setup")({
  component: SetupWizard,
})
