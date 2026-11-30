/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package main

import "net"

func netListen(addr string) (net.Listener, error) { return net.Listen("tcp", addr) }
