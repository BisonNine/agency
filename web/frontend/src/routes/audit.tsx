/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { createFileRoute } from "@tanstack/react-router"

import { AuditPage } from "@/components/audit/audit-page"

export const Route = createFileRoute("/audit")({
  component: AuditPage,
})
