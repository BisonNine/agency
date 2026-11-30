/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package providers

import (
	"go.bison9.com/agent/accounting"

	"go.bison9.com/agency/global"
)

// testIdentity is who the tests' model calls are billed to.
var testIdentity = accounting.Identity{Agent: "alice", Name: "Alice", BillingCode: global.DefaultBilling}
