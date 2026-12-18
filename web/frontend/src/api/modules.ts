/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/
// API client for the Modules page: the major features compiled into the
// binary, each with one switch for the whole install. The server owns the
// list; this file names no module.
import { errorMessage } from "./error-message"

export interface ModuleState {
  /** The module's id: its key in the `modules` block of config.json. */
  id: string
  name: string
  description: string
  enabled: boolean
  /** The switch's value when config.json does not set it. */
  default: boolean
}

export interface ModulesResponse {
  modules: ModuleState[]
}

async function request<T>(path: string, options?: RequestInit): Promise<T> {
  const res = await fetch(path, options)
  if (!res.ok) {
    throw new Error(await errorMessage(res))
  }
  return res.json() as Promise<T>
}

export function getModules(): Promise<ModulesResponse> {
  return request<ModulesResponse>("/api/modules")
}

/** Turns one module on or off; answers with every module's state. */
export function setModule(
  id: string,
  enabled: boolean,
): Promise<ModulesResponse> {
  return request<ModulesResponse>(`/api/modules/${encodeURIComponent(id)}`, {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ enabled }),
  })
}
