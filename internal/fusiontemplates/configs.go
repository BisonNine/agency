/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package fusiontemplates

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"go.bison9.com/agency/fileutil"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/utils"
)

// BackupSuffix is appended to a config's name for the copy kept when
// UpdateConfigs replaces it. The Fusion engine loads only "*.json", so a
// "<name>.json.bak" is never loaded.
const BackupSuffix = ".bak"

// Stage names the step at which updating a config failed.
type Stage string

const (
	StageFolder  Stage = "folder"  // the folder is not writable
	StageRead    Stage = "read"    // the config could not be read
	StageBackup  Stage = "backup"  // the backup could not be written; the config is unchanged
	StageReplace Stage = "replace" // the backup was written but the config could not be replaced
)

// ConfigFailure is a config UpdateConfigs could not update. The config is
// left as it was.
type ConfigFailure struct {
	Name  string
	Stage Stage
	Err   error
}

// ConfigUpdate is what UpdateConfigs did to the Fusion config folder.
type ConfigUpdate struct {
	// Replaced are the configs replaced by the shipped template; each
	// previous version is kept as name+BackupSuffix.
	Replaced []string
	// Failed are the configs that differ from the shipped template and
	// could not be updated.
	Failed []ConfigFailure
	// Links are the symbolic links named like a template whose content is
	// not the shipped template (or cannot be read). Links are never changed.
	Links []string
}

// Empty reports whether there is nothing to report.
func (u ConfigUpdate) Empty() bool {
	return len(u.Replaced) == 0 && len(u.Failed) == 0 && len(u.Links) == 0
}

// UpdateConfigs brings every regular file in dir whose name is a shipped
// template's name, and whose content differs from that template, up to date:
// it first copies the file to name+BackupSuffix (replacing an earlier
// backup), then replaces the file with the template, each through a
// temporary file in dir and a rename, with the file's mode and owner. A file
// equal to the template is not touched. When the backup cannot be written
// the file is not replaced. Symbolic links, folders and every other name are
// left alone. A missing dir is nothing to update.
func UpdateConfigs(dir string) ConfigUpdate {
	var u ConfigUpdate
	writable, checked := false, false
	for _, name := range Names() {
		p := filepath.Join(dir, name)
		fi, err := os.Lstat(p)
		if err != nil {
			continue // absent, or the folder is missing or unreadable
		}
		shipped, err := Read(name)
		if err != nil {
			continue // the embedded set always holds its own names
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			cur, rerr := os.ReadFile(p) //nolint:gosec // a fixed template name in the Fusion folder
			if rerr != nil || !bytes.Equal(cur, shipped) {
				u.Links = append(u.Links, name)
			}
			continue
		}
		if !fi.Mode().IsRegular() {
			continue
		}
		cur, err := os.ReadFile(p) //nolint:gosec // a fixed template name in the Fusion folder
		if err != nil {
			u.Failed = append(u.Failed, ConfigFailure{Name: name, Stage: StageRead, Err: err})
			continue
		}
		if bytes.Equal(cur, shipped) {
			continue
		}
		if !checked {
			writable, checked = fileutil.Writable(dir), true
		}
		if !writable {
			u.Failed = append(u.Failed, ConfigFailure{Name: name, Stage: StageFolder, Err: errors.New("the folder is not writable")})
			continue
		}
		if f := replaceConfig(p, cur, shipped, fi); f != nil {
			f.Name = name
			u.Failed = append(u.Failed, *f)
			continue
		}
		u.Replaced = append(u.Replaced, name)
	}
	return u
}

// replaceConfig writes old to p+BackupSuffix, checks it, then writes shipped
// to p. Both take fi's mode and owner.
func replaceConfig(p string, old, shipped []byte, fi os.FileInfo) *ConfigFailure {
	backup := p + BackupSuffix
	if err := writeLike(backup, old, fi); err != nil {
		return &ConfigFailure{Stage: StageBackup, Err: err}
	}
	got, err := os.ReadFile(backup) //nolint:gosec // the backup just written beside a template-named config
	if err != nil {
		return &ConfigFailure{Stage: StageBackup, Err: err}
	}
	if !bytes.Equal(got, old) {
		return &ConfigFailure{Stage: StageBackup, Err: errors.New("the backup does not hold the file's content")}
	}
	if err := writeLike(p, shipped, fi); err != nil {
		return &ConfigFailure{Stage: StageReplace, Err: err}
	}
	return nil
}

// writeLike atomically writes data to p, with like's permission bits and,
// when they differ from the process's, like's owner and group: a temporary
// file in p's folder (never named *.json), synced, then renamed over p, and
// the folder synced. On failure p is unchanged and the temporary file
// removed.
func writeLike(p string, data []byte, like os.FileInfo) (err error) {
	dir := filepath.Dir(p)
	tmp, err := os.CreateTemp(dir, ".agency-fusion-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() {
		if err != nil {
			utils.CloseQuietly(tmp)
			if rmErr := os.Remove(tmpPath); rmErr != nil {
				err = errors.Join(err, rmErr)
			}
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Chmod(like.Mode().Perm()); err != nil {
		return err
	}
	if err = matchOwner(tmp, like); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmpPath, p); err != nil {
		return err
	}
	if d, derr := os.Open(dir); derr == nil { //nolint:gosec // fsync of the config's own folder
		// The rename is done; an unsynced folder entry is not a failure.
		if serr := d.Sync(); serr != nil {
			logger.DebugCF("fusion-templates", "folder sync failed", map[string]any{"dir": dir, "error": serr.Error()})
		}
		utils.CloseQuietly(d)
	}
	return nil
}

// matchOwner gives f like's owner and group when they differ from f's.
func matchOwner(f *os.File, like os.FileInfo) error {
	want, ok := like.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	have, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || (have.Uid == want.Uid && have.Gid == want.Gid) {
		return nil
	}
	if err := f.Chown(int(want.Uid), int(want.Gid)); err != nil {
		return fmt.Errorf("keep the owner: %w", err)
	}
	return nil
}
