//go:build !unix

/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package files

import "os"

// readOpenFlags open a file for reading. Platforms without O_NONBLOCK open
// as usual; the regular-file check after the open still applies.
const readOpenFlags = os.O_RDONLY

// hostOpenFlags are readOpenFlags; such platforms rely on the same-file
// check after the open.
const hostOpenFlags = readOpenFlags
