/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package gateway

import (
	"testing"

	"go.bison9.com/agency/internal/backup"
)

// The restore refuses to run while the gateway holds its lock; both packages
// must agree on the file it is held on.
func TestLockFileNameMatchesBackupPackage(t *testing.T) {
	if lockFileName != backup.LockFileName {
		t.Fatalf("gateway lock %q != backup.LockFileName %q", lockFileName, backup.LockFileName)
	}
}
