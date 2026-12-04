/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { createFileRoute } from "@tanstack/react-router"

import { SkillsPage } from "@/components/skills/skills-page"

export const Route = createFileRoute("/agent/skills")({
  component: SkillsPage,
})
