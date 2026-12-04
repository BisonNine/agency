/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package report

import (
	"path/filepath"
	"strings"
)

// itemHomeDir is the row shown when the process's home directory is the
// data directory or inside it.
const itemHomeDir = "Home directory"

// homeDirLink is the manual section that says how to move the home.
const homeDirLink = "/manual/getting-started/install.html#home-directory-in-the-data-directory"

// homeDirRow is the assessment row for a home directory inside the data
// directory: the CLIs the process starts see that home, and the data
// directory's files lose their execute bits at every start. ok is false
// (no row) when either is empty or the home lies elsewhere.
func homeDirRow(homeDir, dataDir string) (row assessRow, ok bool) {
	if strings.TrimSpace(homeDir) == "" || strings.TrimSpace(dataDir) == "" {
		return assessRow{}, false
	}
	if !pathWithin(resolvedPath(homeDir), resolvedPath(dataDir)) {
		return assessRow{}, false
	}
	return assessRow{
		true, itemHomeDir,
		"Home directory is inside the data directory (" + dataDir + "); CLI providers may not run.",
	}, true
}

// resolvedPath is p cleaned, with the links resolved in the longest leading
// part of it that exists, so a path that does not exist yet compares on the
// same footing as one that does.
func resolvedPath(p string) string {
	p = filepath.Clean(p)
	rest := ""
	for dir := p; ; {
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return p
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
	}
}

// pathWithin reports whether p is dir or a descendant of it, by path
// component: /opt/agency2 is not within /opt/agency.
func pathWithin(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
