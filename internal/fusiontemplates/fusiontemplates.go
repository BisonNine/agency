/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Package fusiontemplates carries the Fusion service definitions shipped with
// this version and keeps the data directory's fusion-templates/ folder equal
// to them.
//
// The templates are embedded, so a binary alone carries them. Nothing loads
// them from the folder: an operator copies or links one into fusion/ to use
// it. clock.json is ours; every other file is vendored from the MCPFusion
// module's configs/ and configs/examples/ folders, less the exclusions the
// Makefile names (refreshed by `make update-deps`, and a test fails when the
// set or a file differs from the module version in go.mod).
package fusiontemplates

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"go.bison9.com/agency/fileutil"
)

//go:embed files/*.json
var shipped embed.FS

// filesDir is the embedded folder holding the templates.
const filesDir = "files"

// ManifestName is the file in the templates folder listing, one per line, the
// templates Agency wrote there, so a template no longer shipped is removed
// and a file the operator added is not.
const ManifestName = ".shipped"

// Names returns the shipped template file names, sorted.
func Names() []string {
	entries, err := shipped.ReadDir(filesDir)
	if err != nil {
		return nil // the embedded folder always exists
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	return names
}

// Read returns the shipped template name.
func Read(name string) ([]byte, error) {
	return shipped.ReadFile(path.Join(filesDir, name))
}

// Changes is what Refresh did to the folder.
type Changes struct {
	Written []string // templates created or replaced
	Removed []string // templates shipped earlier and no longer
}

// Empty reports whether Refresh changed nothing.
func (c Changes) Empty() bool { return len(c.Written) == 0 && len(c.Removed) == 0 }

// Refresh makes dir hold exactly the shipped templates: it creates dir with
// dirMode when missing, writes each template whose content differs from the
// shipped one (atomically, with fileMode), removes a template the manifest
// lists that is no longer shipped, and rewrites the manifest when it changes.
// A file neither shipped nor in the manifest is the operator's and is left
// alone. A run with nothing to change writes nothing. Each failure is
// reported and the rest still done.
func Refresh(dir string, dirMode, fileMode os.FileMode) (Changes, error) {
	var ch Changes
	if fi, err := os.Lstat(dir); err == nil && !fi.IsDir() {
		return ch, fmt.Errorf("fusion templates: %s is not a folder", dir)
	}
	if err := fileutil.MkdirAllExact(dir, dirMode); err != nil {
		return ch, fmt.Errorf("fusion templates: %w", err)
	}

	names := Names()
	var errs []error
	for _, old := range readManifest(dir) {
		if slices.Contains(names, old) {
			continue
		}
		p := filepath.Join(dir, old)
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue // already gone, or not a file Agency wrote
		}
		if err := os.Remove(p); err != nil {
			errs = append(errs, fmt.Errorf("fusion templates: remove %s: %w", old, err))
			continue
		}
		ch.Removed = append(ch.Removed, old)
	}

	for _, name := range names {
		data, err := Read(name)
		if err != nil {
			errs = append(errs, fmt.Errorf("fusion templates: %s: %w", name, err))
			continue
		}
		written, err := writeIfChanged(filepath.Join(dir, name), data, fileMode)
		if err != nil {
			errs = append(errs, fmt.Errorf("fusion templates: %s: %w", name, err))
			continue
		}
		if written {
			ch.Written = append(ch.Written, name)
		}
	}

	manifest := []byte(strings.Join(names, "\n") + "\n")
	if _, err := writeIfChanged(filepath.Join(dir, ManifestName), manifest, fileMode); err != nil {
		errs = append(errs, fmt.Errorf("fusion templates: manifest: %w", err))
	}
	return ch, errors.Join(errs...)
}

// writeIfChanged writes data to p unless p is already a regular file holding
// exactly data. It reports whether it wrote.
func writeIfChanged(p string, data []byte, mode os.FileMode) (bool, error) {
	if fi, err := os.Lstat(p); err == nil && fi.Mode().IsRegular() {
		if cur, rerr := os.ReadFile(p); rerr == nil && bytes.Equal(cur, data) { //nolint:gosec // p is a fixed name in the data directory
			return false, nil
		}
	}
	if err := fileutil.WriteFileAtomic(p, data, mode); err != nil {
		return false, err
	}
	return true, nil
}

// readManifest returns the file names the manifest in dir lists, keeping only
// plain names of files directly in dir. A missing or unreadable manifest
// lists nothing.
func readManifest(dir string) []string {
	data, err := os.ReadFile(filepath.Join(dir, ManifestName)) //nolint:gosec // fixed name in the data directory
	if err != nil {
		return nil
	}
	var out []string
	for line := range strings.SplitSeq(string(data), "\n") {
		name := strings.TrimSpace(line)
		if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") || !fs.ValidPath(name) {
			continue
		}
		out = append(out, name)
	}
	return out
}
