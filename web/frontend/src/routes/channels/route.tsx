/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { createFileRoute } from "@tanstack/react-router"

import { ChannelsLayout } from "@/components/channels/channels-layout"

export const Route = createFileRoute("/channels")({
  component: ChannelsLayout,
})
