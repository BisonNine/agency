/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { Navigate, Outlet, useRouterState } from "@tanstack/react-router"

export function AgentLayout() {
  const pathname = useRouterState({
    select: (state) => state.location.pathname,
  })

  if (pathname === "/agent") {
    return <Navigate to="/agent/skills" />
  }

  return <Outlet />
}
