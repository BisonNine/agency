/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { createFileRoute } from "@tanstack/react-router"

import { ReportPage } from "@/components/report/report-page"

export const Route = createFileRoute("/report")({
  component: ReportPage,
})
