//go:build unix

/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package fileutil

import "golang.org/x/sys/unix"

// Writable reports whether the process's account may write path, as the
// kernel decides it now (access(2) with W_OK).
func Writable(path string) bool {
	return unix.Access(path, unix.W_OK) == nil
}
