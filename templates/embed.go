/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Package templates embeds the default agent workspace template files.
// These are copied into a new agent workspace on first creation.
package templates

import "embed"

//go:embed *.md channels all:skills
var FS embed.FS
