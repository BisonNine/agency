/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package files

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/utils"
)

// Writer writes files on an agent's behalf through exactly the fileSystem
// stack the file write tools use: the workspace sandbox, the allow-write
// patterns, the write folder (agents.defaults.workspace_write_subdir, with
// links resolved) and the allowed folders. A path a Writer may write is a
// path file_write would write, refused with the same words otherwise.
//
// Non-tool writers (common_get) use this so they cannot write where the
// agent's file tools could not.
type Writer struct {
	workspace string
	restrict  bool
	subdir    string
	allow     []*regexp.Regexp
}

// NewWriter builds a Writer for an agent's workspace from the config, as the
// file tools are built from it.
func NewWriter(c *config.Config, workspace string) *Writer {
	w := &Writer{workspace: workspace}
	if c != nil {
		w.restrict = c.Agents.Defaults.RestrictToWorkspace
		w.subdir = c.Agents.Defaults.WorkspaceWriteSubdir
		w.allow = compilePatterns(c.Tools.AllowWritePaths)
	}
	return w
}

// Folder is the agent's write folder relative to the workspace: the
// configured write subdir, or "" for the workspace itself.
func (w *Writer) Folder() string { return w.subdir }

// WriteTools are the file tools whose grant lets an agent have other tools
// create files for it (agent_spawn's output).
var WriteTools = []string{"file_write"}

// CanWriteFiles reports whether agent has one of WriteTools.
func CanWriteFiles(agent *config.AgentConfig) bool {
	return slices.ContainsFunc(WriteTools, agent.IsToolAllowed)
}

// anchor is path as the write fileSystem takes it: unrestricted writes go
// straight to the host, so a relative path is anchored at the workspace,
// not the process's working directory.
func (w *Writer) anchor(path string) string {
	if !w.restrict && !filepath.IsAbs(path) {
		return filepath.Join(w.workspace, path)
	}
	return path
}

// writeFs builds the write fileSystem for one operation, per call as Reader
// builds it, so it sees the allowed folders the file tools registered after
// the Writer was made.
func (w *Writer) writeFs() fileSystem {
	return buildWriteFs(w.workspace, w.restrict, w.subdir, w.allow)
}

// WriteFile writes data to path, a workspace-relative path, with exactly
// mode, creating missing folders as the file tools create them.
func (w *Writer) WriteFile(path string, data []byte, mode os.FileMode) error {
	return w.writeFs().WriteFileMode(w.anchor(path), data, mode)
}

// CheckNew returns why a new file could not be created at path, as
// CreateFile would create it: a place the agent's file tools may not write
// (outside the workspace or the write folder, through a link leading out, a
// read-only allowed folder), or something already there (fs.ErrExist). Nil
// when it can be; the write itself can still fail.
func (w *Writer) CheckNew(path string) error {
	fsys, p := w.writeFs(), w.anchor(path)
	// Something already there (a link too, dangling or not) is said first:
	// it is why the file can't be created wherever it leads.
	_, statErr := fsys.Lstat(p)
	if statErr == nil {
		return fs.ErrExist
	}
	if err := checkWrite(fsys, p); err != nil {
		return err
	}
	if errors.Is(statErr, fs.ErrNotExist) {
		return nil
	}
	return statErr
}

// CheckWrite returns the refusal the agent's file tools give a write to path
// (outside the workspace or the write folder, through a link leading out, a
// read-only allowed folder), whether or not something is there; nil when
// there is none.
func (w *Writer) CheckWrite(path string) error {
	return checkWrite(w.writeFs(), w.anchor(path))
}

// CreateFile writes data to a new file at path, never replacing one (an
// existing file is fs.ErrExist), with the mode the file tools give a new
// file there, creating missing folders as they create them. The file is
// never seen holding part of data. The one exception is a regular file
// whose content has one of the SHA-256 digests (lower-case hex) in
// replaceable: the caller wrote it, and it is replaced atomically. It holds
// the file's lock as the file tools that change a file do, so a file_write
// of the same path waits and then finds the file there.
func (w *Writer) CreateFile(path string, data []byte, replaceable []string) error {
	fsys, p := w.writeFs(), w.anchor(path)
	defer lockFiles(fsys, p)()
	abs := p
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(w.workspace, abs)
	}
	mode := modePolicy().ModesFor(filepath.Clean(abs)).File
	err := fsys.WriteFileExclMode(p, data, mode)
	if len(replaceable) == 0 || !errors.Is(err, fs.ErrExist) || !slices.Contains(replaceable, digestOf(fsys, p)) {
		return err
	}
	return fsys.WriteFileMode(p, data, mode)
}

// Owns reports whether the file at path is a regular file whose content has
// one of digests (Digest), as CreateFile's replaceable would replace it.
func (w *Writer) Owns(path string, digests []string) bool {
	if len(digests) == 0 {
		return false
	}
	return slices.Contains(digests, digestOf(w.writeFs(), w.anchor(path)))
}

// Digest is the SHA-256 digest of data as CreateFile's replaceable lists it.
func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// digestOf is the SHA-256 digest (lower-case hex) of the regular file at p;
// "" for anything else (a link, a folder, a file it can't read).
func digestOf(fsys fileSystem, p string) string {
	if info, err := fsys.Lstat(p); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	f, err := fsys.Open(p)
	if err != nil {
		return ""
	}
	defer utils.CloseQuietly(f)
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Describe is err as an agent may read it: the paths it names inside the
// workspace (as configured or with its links resolved) are given relative
// to it, as the agent names them.
func (w *Writer) Describe(err error) string {
	text := err.Error()
	if w.workspace == "" {
		return text
	}
	roots := []string{filepath.Clean(w.workspace)}
	if resolved, rerr := filepath.EvalSymlinks(w.workspace); rerr == nil && resolved != roots[0] {
		roots = append(roots, resolved)
	}
	for _, root := range roots {
		text = strings.ReplaceAll(text, root+string(filepath.Separator), "")
	}
	return text
}
