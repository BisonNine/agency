//go:build !unix

/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package fileutil

// Writable reports true: without access(2) the write itself decides.
func Writable(string) bool { return true }
