/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package global

import "testing"

func TestNoOwnerIdentity(t *testing.T) {
	id := NoOwnerIdentity("acme")
	if id.Agent != NoOwnerAgent || id.BillingCode != "acme" || id.Name == "" {
		t.Errorf("NoOwnerIdentity = %+v", id)
	}
	if DefaultBilling != "default" || MemoryBilling != "memory" {
		t.Errorf("codes = %q, %q", DefaultBilling, MemoryBilling)
	}
}
