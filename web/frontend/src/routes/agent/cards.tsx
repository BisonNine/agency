/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { createFileRoute } from "@tanstack/react-router"

import { CardsPage } from "@/components/cards/cards-page"

export const Route = createFileRoute("/agent/cards")({
  component: CardsPage,
})
