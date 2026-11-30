/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { describe, expect, it } from "vitest"

import { SETUP_DISMISSED_KEY } from "./dismissed"

describe("setup dismissed key", () => {
  it("is named after the product", () => {
    expect(SETUP_DISMISSED_KEY).toBe("agency.setupDismissed")
  })
})
