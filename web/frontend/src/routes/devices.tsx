/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { createFileRoute } from "@tanstack/react-router"

import { DevicesPage } from "@/components/devices/devices-page"

export const Route = createFileRoute("/devices")({
  component: DevicesPage,
})
