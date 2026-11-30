/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package config

import (
	"slices"
	"testing"
)

func TestShellJobsFolderAlwaysReadable(t *testing.T) {
	if !slices.Contains(AlwaysReadableWorkspaceDirs, ShellJobsDir) {
		t.Errorf("AlwaysReadableWorkspaceDirs = %v, lacks %s", AlwaysReadableWorkspaceDirs, ShellJobsDir)
	}
}
