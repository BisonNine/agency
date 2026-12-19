//go:build !unix

/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package files

import "os"

// fileID is "" on platforms where a file's identity is not read from its
// info: files are then locked by their cleaned path.
func fileID(os.FileInfo) string { return "" }
