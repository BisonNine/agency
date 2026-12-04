/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { createFileRoute } from "@tanstack/react-router"

import { ChannelPage } from "@/components/channels/channel-page"

export const Route = createFileRoute("/channels/$name")({
  component: ChannelPage,
})
