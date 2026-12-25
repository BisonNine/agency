//go:build unix

/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package files

import (
	"os"
	"strconv"
	"syscall"
)

// fileID is the identity of the file info describes (its device and inode),
// or "" when info does not carry one.
func fileID(info os.FileInfo) string {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return "id:" + strconv.FormatUint(uint64(st.Dev), 10) + ":" + strconv.FormatUint(uint64(st.Ino), 10) //nolint:unconvert // Dev and Ino differ in width across unix platforms
}
