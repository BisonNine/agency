/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

// Package backup writes a dated tarball of everything Agency needs to come back
// on a new host — config.json, the cron jobs file, internal/ (tokens and the device
// pairing database), credentials.json, tls/ and cards/ (the character-card
// library) when present, each agent's forums, Maestro data, classifiers and
// own knowledge bases (okf/), and every SQLite
// database under AGENCY_HOME (session archives, cognitive memory, the fusion
// OAuth store) — and restores one. It is driven on a nightly schedule by the
// gateway, on demand from the WebUI, and by `agency backup` / `agency restore`.
//
// SQLite files are never copied with plain file I/O: a live WAL database is
// two files plus a lock, and a byte copy of the main file can miss committed
// rows or be torn. Each database is checked with PRAGMA quick_check and then
// copied with VACUUM INTO on a read-only connection, which takes a consistent
// snapshot without disturbing the running store.
package backup

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tenebris-tech/alerter"

	"go.bison9.com/agency/alerts"
	"go.bison9.com/agency/classifier/classifierfs"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/forum/forumfs"
	"go.bison9.com/agency/global"
	"go.bison9.com/agency/internal/pidfile"
	"go.bison9.com/agency/kbhost"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/utils"
)

const (
	// ArchivePrefix and ArchiveSuffix frame the archive name:
	// agency-backup-YYYYMMDD-HHMMSS.tar.gz.
	ArchivePrefix = "agency-backup-"
	ArchiveSuffix = ".tar.gz"

	// ManifestName is the first entry in every archive: what was backed up,
	// from where, and when.
	ManifestName = "manifest.json"

	// ManifestVersion is bumped when the archive layout changes.
	ManifestVersion = 1

	// externalAgentsPrefix is where agent workspaces live inside the archive
	// when agents.base_dir points outside AGENCY_HOME; the manifest records the
	// real directory so a restore can put them back.
	externalAgentsPrefix = "external/agents/"

	// dateLayout is the legacy per-day backup folder name (kept for pruning
	// folders written by versions before the tarball).
	dateLayout = "20060102"

	// stampLayout is the archive's timestamp.
	stampLayout = "20060102-150405"

	// restoreBackupPrefix names the directory a restore moves the replaced
	// files into: <AGENCY_HOME>/restore-backup-<stamp>/.
	restoreBackupPrefix = "restore-backup-"

	// restoreStagingPrefix names the directory a restore extracts into before
	// checking and swapping: <AGENCY_HOME>/.restore-staging-<stamp>/.
	restoreStagingPrefix = ".restore-staging-"

	credentialsFile = "credentials.json"
	tlsDir          = "tls"
	cardsDir        = config.CardsDirName
	internalDir     = global.InternalDir
	configFile      = "config.json"
	cronJobsFile    = "jobs.json"
)

// ExcludedDirs are directory names skipped anywhere in the database walk: the
// media staging cache, logs, the backup destination itself, per-agent scratch
// space, and the per-sub-agent memory snapshots earlier versions left under
// cogmem/. Nothing in them is needed to bring an install back.
var ExcludedDirs = [...]string{"media", "logs", "backup", "tmp", "subagents"}

// Temporary agents (sub-agent clones and the like) live under
// internal/temp/<uuid> and are listed in internal/temp_agents.json. They are
// run-time scratch, deleted after their run or when idle, and are never
// archived: a restore starts without them.
const (
	tempAgentsDir  = internalDir + "/temp/"
	tempAgentsList = internalDir + "/temp_agents.json"
)

// isTempAgentPath reports whether an archive name belongs to the temporary
// agents (internal/temp/ and their list), which are never backed up.
func isTempAgentPath(name string) bool {
	return name == tempAgentsList || strings.HasPrefix(name, tempAgentsDir)
}

// excludedPrefixes are top-level directory name prefixes skipped in the walk:
// what a restore leaves behind, and its own staging area.
var excludedPrefixes = [...]string{restoreBackupPrefix, restoreStagingPrefix}

// dbExtensions marks a file as a SQLite database. Sidecar files (-wal, -shm,
// -journal) do not match and are never archived: VACUUM INTO folds the WAL in.
var dbExtensions = [...]string{".db", ".sqlite", ".sqlite3"}

// Source is what a backup reads.
type Source struct {
	Home       string // AGENCY_HOME
	ConfigPath string // config.json (normally <Home>/config.json)
	CronDir    string // holds jobs.json
	AgentsDir  string // agent workspaces; walked separately only when outside Home
	// Modes are the destination directory's and the archive's modes
	// (security.permissions.backup); a zero field means 0700 or 0600.
	Modes config.Modes
}

// Options tune a run. The zero value is what the nightly scheduler uses.
type Options struct {
	// Dest is the directory the archive is written to. Empty means
	// backup.dest from the config, or <AGENCY_HOME>/backup when that is unset.
	Dest string
	// Alerter receives the alert for a database that failed quick_check.
	// nil means the process default.
	Alerter alerter.Alerter
}

// Manifest is the archive's manifest.json.
type Manifest struct {
	Version   int       `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	Home      string    `json:"agency_home"`
	AgentsDir string    `json:"agents_dir,omitempty"` // set only when outside agency_home
	Files     []string  `json:"files"`                // archive paths, in archive order
	// Plain lists the archive paths with a database extension that were
	// copied byte for byte (forum files), so a restore does not check them
	// as SQLite databases.
	Plain []string `json:"plain,omitempty"`
}

// Skipped is a database left out of the archive because it failed quick_check.
type Skipped struct {
	Path string
	Err  error
}

// Result describes a finished run.
type Result struct {
	Archive string    // the tarball's path
	Bytes   int64     // its size
	Files   int       // entries written, not counting the manifest
	Skipped []Skipped // databases left out
}

// entry is one file to archive: where it is read from, and its archive path.
type entry struct {
	src  string // file on disk
	name string // path inside the archive (slash-separated)
	db   bool   // copy with VACUUM INTO rather than plain read
}

// Run writes <dest>/agency-backup-<stamp>.tar.gz from src. dest is created and
// set to src.Modes.Dir (default 0700); the archive is src.Modes.File (default
// 0600). Databases that fail quick_check are
// skipped (recorded in Result.Skipped and alerted), never fatal: one bad file
// must not cost the operator the rest of the backup.
func Run(src Source, dest string, now time.Time, a alerter.Alerter) (*Result, error) {
	if a == nil {
		a = alerts.Default()
	}
	dirMode, fileMode := src.Modes.Dir, src.Modes.File
	if dirMode == 0 {
		dirMode = config.DefaultDirMode
	}
	if fileMode == 0 {
		fileMode = config.DefaultFileMode
	}
	if err := os.MkdirAll(dest, dirMode); err != nil {
		return nil, fmt.Errorf("backup: create %s: %w", dest, err)
	}
	if err := tightenDir(dest, dirMode); err != nil {
		// A network mount may not honour it; the archive itself keeps its mode.
		logger.WarnCF("backup", "could not restrict backup directory", map[string]any{"dir": dest, "error": err.Error()})
	}

	entries, external, err := collect(src, dest)
	if err != nil {
		return nil, err
	}

	stamp := now.Format(stampLayout)
	final := filepath.Join(dest, ArchivePrefix+stamp+ArchiveSuffix)
	tmpDir, err := os.MkdirTemp(dest, ".agency-backup-*")
	if err != nil {
		return nil, fmt.Errorf("backup: temp dir: %w", err)
	}
	defer func() {
		if rmErr := os.RemoveAll(tmpDir); rmErr != nil {
			logger.WarnCF("backup", "could not remove temp dir", map[string]any{"dir": tmpDir, "error": rmErr.Error()})
		}
	}()

	res := &Result{}
	m := Manifest{Version: ManifestVersion, CreatedAt: now, Home: src.Home}
	if external {
		m.AgentsDir = src.AgentsDir
	}

	// Pass 1: snapshot the databases and settle the file list, so the manifest
	// written at the front of the archive is exact.
	type ready struct {
		entry
		path string // what is actually read: the VACUUM copy for databases
	}
	var files []ready
	for i, e := range entries {
		r := ready{entry: e, path: e.src}
		if e.db {
			if qerr := QuickCheck(e.src); qerr != nil {
				res.Skipped = append(res.Skipped, Skipped{Path: e.src, Err: qerr})
				logger.ErrorCF("backup", "database failed quick_check; left out of the backup",
					map[string]any{"path": e.src, "error": qerr.Error()})
				a.Send(alerter.Alert{
					Title:       "Database failed integrity check",
					Description: e.src + " failed PRAGMA quick_check and was left out of the backup; the store may be corrupt",
					Details:     qerr.Error(),
					EventID:     "backup:" + e.name,
				})
				continue
			}
			r.path = filepath.Join(tmpDir, fmt.Sprintf("%d.db", i))
			if verr := vacuumInto(e.src, r.path); verr != nil {
				return nil, fmt.Errorf("backup: %w", verr)
			}
		}
		files = append(files, r)
		m.Files = append(m.Files, e.name)
		if !e.db && isDB(e.name) {
			m.Plain = append(m.Plain, e.name)
		}
	}

	tmpArchive := filepath.Join(tmpDir, "archive.tar.gz")
	if wErr := writeArchive(tmpArchive, fileMode, m, func(tw *tar.Writer) error {
		for _, f := range files {
			if addErr := addFile(tw, f.path, f.src, f.name); addErr != nil {
				return addErr
			}
			res.Files++
		}
		return nil
	}); wErr != nil {
		return nil, wErr
	}
	if mvErr := os.Rename(tmpArchive, final); mvErr != nil {
		return nil, fmt.Errorf("backup: place %s: %w", final, mvErr)
	}
	info, err := os.Stat(final)
	if err != nil {
		return nil, fmt.Errorf("backup: stat %s: %w", final, err)
	}
	res.Archive = final
	res.Bytes = info.Size()
	return res, nil
}

// tightenDir clears the group/other bits of dir that mode does not grant. It
// never adds access: an operator's tighter destination stays as it is.
func tightenDir(dir string, mode fs.FileMode) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	cur := fi.Mode().Perm()
	want := cur &^ (0o077 &^ mode)
	if want == cur {
		return nil
	}
	return os.Chmod(dir, want)
}

// writeArchive creates path (with mode) as a gzip tarball whose first entry is
// the manifest, then hands the writer to body for the files.
func writeArchive(path string, mode fs.FileMode, m Manifest, body func(*tar.Writer) error) (err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode) //nolint:gosec // path is inside the temp dir this package created
	if err != nil {
		return fmt.Errorf("backup: create %s: %w", path, err)
	}
	// Exactly mode, whatever the umask.
	if err = f.Chmod(mode); err != nil {
		utils.CloseQuietly(f)
		return fmt.Errorf("backup: chmod %s: %w", path, err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	defer func() {
		for _, c := range []io.Closer{tw, gz, f} {
			if cerr := c.Close(); cerr != nil && err == nil {
				err = fmt.Errorf("backup: close %s: %w", path, cerr)
			}
		}
	}()

	mj, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("backup: manifest: %w", err)
	}
	if err := tw.WriteHeader(&tar.Header{
		Typeflag: tar.TypeReg, Name: ManifestName, Mode: 0o600,
		Size: int64(len(mj)), ModTime: m.CreatedAt, Format: tar.FormatPAX,
	}); err != nil {
		return fmt.Errorf("backup: manifest header: %w", err)
	}
	if _, err := tw.Write(mj); err != nil {
		return fmt.Errorf("backup: manifest body: %w", err)
	}
	return body(tw)
}

// addFile appends the file at readPath to the archive under name, carrying the
// mode and mtime of orig (the live file, which differs from readPath for a
// database snapshot).
func addFile(tw *tar.Writer, readPath, orig, name string) error {
	oi, err := os.Stat(orig)
	if err != nil {
		return fmt.Errorf("backup: stat %s: %w", orig, err)
	}
	f, err := os.Open(readPath) //nolint:gosec // paths come from the walk of AGENCY_HOME or this package's temp dir
	if err != nil {
		return fmt.Errorf("backup: open %s: %w", readPath, err)
	}
	defer utils.CloseQuietly(f)
	ri, err := f.Stat()
	if err != nil {
		return fmt.Errorf("backup: stat %s: %w", readPath, err)
	}
	hdr := &tar.Header{
		Typeflag: tar.TypeReg,
		Name:     name,
		Mode:     int64(oi.Mode().Perm()),
		Size:     ri.Size(),
		ModTime:  oi.ModTime(),
		Format:   tar.FormatPAX,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return fmt.Errorf("backup: header %s: %w", name, err)
	}
	if _, err := io.CopyN(tw, f, ri.Size()); err != nil {
		return fmt.Errorf("backup: write %s: %w", name, err)
	}
	return nil
}

// collect lists what to archive, in a stable order: config.json, cron/jobs.json,
// credentials.json, tls/, cards/, internal/, then every database found walking Home (and
// AgentsDir when it lies outside Home, reported by the second result). Missing
// optional files are silently absent. dest is excluded from the walk when it is
// under Home, so a backup never archives older backups.
func collect(src Source, dest string) ([]entry, bool, error) {
	var out []entry
	seen := map[string]bool{}
	add := func(e entry) {
		if !seen[e.name] {
			seen[e.name] = true
			out = append(out, e)
		}
	}
	addIfFile := func(path, name string) error {
		info, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return fmt.Errorf("backup: stat %s: %w", path, err)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		add(entry{src: path, name: name, db: isDB(path)})
		return nil
	}

	if err := addIfFile(src.ConfigPath, configFile); err != nil {
		return nil, false, err
	}
	if err := addIfFile(filepath.Join(src.CronDir, cronJobsFile), "cron/"+cronJobsFile); err != nil {
		return nil, false, err
	}
	if err := addIfFile(filepath.Join(src.Home, credentialsFile), credentialsFile); err != nil {
		return nil, false, err
	}
	// Whole directories: every regular file, databases via VACUUM. SQLite
	// sidecars are skipped: the VACUUM copy already holds what the WAL holds,
	// and a byte copy of a live -wal is the torn copy this package exists to
	// avoid. The running process's PID and lock files are skipped too: they
	// describe this host's process, not state to restore.
	for _, d := range []string{tlsDir, cardsDir, internalDir} {
		if err := walk(filepath.Join(src.Home, d), d+"/", dest, func(path, name string) {
			if isDBSidecar(path) || name == internalDir+"/"+pidfile.Name || name == internalDir+"/"+LockFileName ||
				isTempAgentPath(name) {
				return
			}
			add(entry{src: path, name: name, db: isDB(path)})
		}); err != nil {
			return nil, false, err
		}
	}
	// Every agent's forums, Maestro data, classifiers and knowledge bases, before the database walk so a
	// forum file with a database extension (a materialised source) is copied
	// as it is.
	external := src.AgentsDir != "" && !within(src.Home, src.AgentsDir)
	if src.AgentsDir != "" {
		agentsPrefix := externalAgentsPrefix
		if !external {
			rel, err := filepath.Rel(filepath.Clean(src.Home), filepath.Clean(src.AgentsDir))
			if err != nil {
				return nil, false, fmt.Errorf("backup: %w", err)
			}
			agentsPrefix = ""
			if rel != "." {
				agentsPrefix = filepath.ToSlash(rel) + "/"
			}
		}
		if err := collectForums(src.AgentsDir, agentsPrefix, dest, func(path, name string) {
			add(entry{src: path, name: name})
		}); err != nil {
			return nil, false, err
		}
		if err := collectMaestro(src.AgentsDir, agentsPrefix, dest, func(path, name string, db bool) {
			add(entry{src: path, name: name, db: db})
		}); err != nil {
			return nil, false, err
		}
		if err := collectClassifiers(src.AgentsDir, agentsPrefix, dest, func(path, name string, db bool) {
			add(entry{src: path, name: name, db: db})
		}); err != nil {
			return nil, false, err
		}
		if err := collectKnowledge(src.AgentsDir, agentsPrefix, dest, func(path, name string) {
			add(entry{src: path, name: name})
		}); err != nil {
			return nil, false, err
		}
	}
	// Databases anywhere else under Home.
	dbOnly := func(path, name string) {
		if isDB(path) && !isTempAgentPath(name) {
			add(entry{src: path, name: name, db: true})
		}
	}
	if err := walk(src.Home, "", dest, dbOnly); err != nil {
		return nil, false, err
	}
	if external {
		if err := walk(src.AgentsDir, externalAgentsPrefix, dest, dbOnly); err != nil {
			return nil, false, err
		}
	}
	return out, external, nil
}

// collectForums calls fn(path, archiveName) for every file of every agent's
// forums directory (<agentsDir>/<agent>/forums/) with archive name
// prefix+<agent>/forums/<rel>. The forum store's lock files (.locks/) and the
// temporary files a write in progress or a crash leaves (.tmp-*) are skipped;
// its cleanup markers (.cleanup/) are state and are kept. Every file the store
// publishes is written whole (a temporary file renamed or linked into place),
// so a plain copy taken while a forum runs reads each file either before or
// after a write, never torn. The copy is not one instant across files; a
// restored run is recovered from its commit log like one interrupted by a
// restart, which also rebuilds transcript.md, the one file appended in place.
func collectForums(agentsDir, prefix, skip string, fn func(path, name string)) error {
	return collectAgentFolder(agentsDir, prefix, forumfs.BaseDirName, skip,
		func(rel string, d fs.DirEntry) bool {
			if strings.HasPrefix(d.Name(), forumfs.TempPrefix) {
				return true
			}
			return d.IsDir() && rel == forumfs.LocksDir
		}, fn)
}

// Maestro's own scratch files: the flock beside a taskset being written
// (<taskset>.lock) and the temporary file of an atomic write (<file>.tmp,
// renamed into place).
const (
	maestroLockSuffix = ".lock"
	maestroTempSuffix = ".tmp"
)

// collectMaestro calls fn(path, archiveName, db) for every file of every
// agent's Maestro data directory (<agentsDir>/<agent>/maestro/: projects,
// playbooks, lists and the rest) with archive name prefix+<agent>/maestro/<rel>.
// Maestro's lock files (*.lock) and temporary files (*.tmp) are skipped, as are
// SQLite sidecars; a file with a database extension is reported with db set so
// it is copied with VACUUM INTO. Maestro writes its files whole (a temporary
// file renamed into place), so a plain copy reads each one before or after a
// write, never torn.
func collectMaestro(agentsDir, prefix, skip string, fn func(path, name string, db bool)) error {
	return collectAgentFolder(agentsDir, prefix, config.MaestroDirName, skip,
		func(_ string, d fs.DirEntry) bool {
			if d.IsDir() {
				return false
			}
			n := d.Name()
			return strings.HasSuffix(n, maestroLockSuffix) || strings.HasSuffix(n, maestroTempSuffix) || isDBSidecar(n)
		}, func(path, name string) {
			fn(path, name, isDB(path))
		})
}

// collectClassifiers calls fn(path, archiveName, db) for every file of every
// agent's classifiers directory (<agentsDir>/<agent>/classifiers/: the
// definitions and state.db) with archive name
// prefix+<agent>/classifiers/<rel>. The temporary files of a definition write
// in progress (.tmp-*) and SQLite sidecars are skipped; state.db is reported
// with db set so it is copied with VACUUM INTO. Definitions are written whole
// (a temporary file renamed into place), so a plain copy reads each one before
// or after a write, never torn.
func collectClassifiers(agentsDir, prefix, skip string, fn func(path, name string, db bool)) error {
	return collectAgentFolder(agentsDir, prefix, classifierfs.BaseDirName, skip,
		func(_ string, d fs.DirEntry) bool {
			n := d.Name()
			return strings.HasPrefix(n, classifierfs.TempPrefix) || (!d.IsDir() && isDBSidecar(n))
		}, func(path, name string) {
			fn(path, name, isDB(path))
		})
}

// collectKnowledge calls fn(path, archiveName) for every file of every
// agent's own knowledge bases (<agentsDir>/<agent>/okf/), whether or not its
// knowledge switch is on, with archive name prefix+<agent>/okf/<rel>. Every
// file is copied as it is (a file with a database extension too); only the
// temporary file of a write in progress (.<name>.<hex>.tmp, renamed into
// place) is skipped. Shared knowledge bases live outside the workspace and
// are not backed up.
func collectKnowledge(agentsDir, prefix, skip string, fn func(path, name string)) error {
	return collectAgentFolder(agentsDir, prefix, kbhost.OwnDirName, skip,
		func(_ string, d fs.DirEntry) bool {
			n := d.Name()
			return !d.IsDir() && strings.HasPrefix(n, ".") && strings.HasSuffix(n, ".tmp")
		}, fn)
}

// collectAgentFolder calls fn(path, archiveName) for every regular file under
// <agentsDir>/<agent>/<folder>/, for every agent, with archive name
// prefix+<agent>/<folder>/<rel>. excluded is asked about every directory and
// file below the folder (rel is relative to it); an excluded directory is not
// entered. Symbolic links are never followed, at any level: an agent directory
// or folder that is a link is skipped like any link inside. skip (the backup
// destination) is never entered.
func collectAgentFolder(agentsDir, prefix, folder, skip string, excluded func(rel string, d fs.DirEntry) bool, fn func(path, name string)) error {
	agents, err := os.ReadDir(agentsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("backup: read %s: %w", agentsDir, err)
	}
	for _, a := range agents {
		if !a.IsDir() { // ReadDir reports a symlink as a symlink, not a directory
			continue
		}
		base := prefix + a.Name() + "/" + folder + "/"
		// Temporary agents' workspaces live in internal/temp/, never in the
		// agents directory; this only matters when agents.base_dir is set to
		// AGENCY_HOME's internal/ (or internal/temp/) folder, where it keeps them
		// out like the rest of internal/temp/.
		if isTempAgentPath(base) {
			continue
		}
		root := filepath.Join(agentsDir, a.Name(), folder)
		fi, err := os.Lstat(root)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("backup: stat %s: %w", root, err)
		}
		if !fi.IsDir() {
			continue
		}
		if err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if path == root {
				return nil
			}
			rel, rerr := filepath.Rel(root, path)
			if rerr != nil {
				return rerr
			}
			if d.IsDir() {
				if path == filepath.Clean(skip) || excluded(rel, d) {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() || excluded(rel, d) {
				return nil
			}
			fn(path, base+filepath.ToSlash(rel))
			return nil
		}); err != nil {
			return fmt.Errorf("backup: walk %s: %w", root, err)
		}
	}
	return nil
}

// walk calls fn(path, archiveName) for every regular file under root, skipping
// ExcludedDirs, excludedPrefixes (at the top level), symlinks, and skip itself.
// A missing root is not an error.
func walk(root, prefix, skip string, fn func(path, name string)) error {
	root = filepath.Clean(root)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root && os.IsNotExist(err) {
				return filepath.SkipAll
			}
			return err
		}
		if path == root {
			return nil
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return rerr
		}
		if d.IsDir() {
			if path == filepath.Clean(skip) || excludedDir(d.Name(), rel) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		fn(path, prefix+filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return fmt.Errorf("backup: walk %s: %w", root, err)
	}
	return nil
}

// excludedDir reports whether a directory named name (at rel under the walk
// root) is skipped.
func excludedDir(name, rel string) bool {
	for _, x := range ExcludedDirs {
		if name == x {
			return true
		}
	}
	if !strings.ContainsRune(rel, filepath.Separator) { // top level only
		for _, p := range excludedPrefixes {
			if strings.HasPrefix(name, p) {
				return true
			}
		}
	}
	return false
}

// isDB reports whether path has a SQLite database extension.
func isDB(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	for _, x := range dbExtensions {
		if ext == x {
			return true
		}
	}
	return false
}

// isDBSidecar reports whether path is a SQLite -wal, -shm or -journal file.
func isDBSidecar(path string) bool {
	for _, s := range dbSidecars {
		if strings.HasSuffix(path, s) {
			return true
		}
	}
	return false
}

// within reports whether path is dir or lies under it.
func within(dir, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// DestFor resolves the backup directory: an explicit override, else
// backup.dest from the config, else <AGENCY_HOME>/backup.
func DestFor(cfg *config.Config, override string) string {
	if override != "" {
		return override
	}
	return cfg.BackupDir()
}

// RunForConfig backs up the install described by cfg (config.json at
// configPath) into the resolved destination and prunes archives past the
// retention window. Used by the nightly scheduler, the WebUI trigger and
// `agency backup`.
func RunForConfig(cfg *config.Config, configPath string, now time.Time, opts Options) (*Result, error) {
	dest := DestFor(cfg, opts.Dest)
	src := Source{
		Home:       cfg.DataDir(),
		ConfigPath: configPath,
		CronDir:    cfg.CronPath(),
		AgentsDir:  cfg.BaseDir(),
		Modes:      cfg.PermissionModes(config.AreaBackup),
	}
	res, err := Run(src, dest, now, opts.Alerter)
	if err != nil {
		return nil, err
	}
	if _, perr := Prune(dest, cfg.Backup.BackupRetainDays(), now); perr != nil {
		logger.WarnCF("backup", "prune failed", map[string]any{"error": perr.Error()})
	}
	return res, nil
}

// Prune removes archives (agency-backup-<stamp>.tar.gz) and legacy day-folders
// (YYYYMMDD) under dest whose date is older than retainDays. retainDays <= 0
// disables pruning. Anything else in the directory is left alone. Returns the
// number of items removed.
func Prune(dest string, retainDays int, now time.Time) (int, error) {
	if retainDays <= 0 {
		return 0, nil
	}
	entries, err := os.ReadDir(dest)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("backup prune: read %s: %w", dest, err)
	}
	cutoff := now.AddDate(0, 0, -retainDays)
	cutoffDay := time.Date(cutoff.Year(), cutoff.Month(), cutoff.Day(), 0, 0, 0, 0, cutoff.Location())
	removed := 0
	for _, e := range entries {
		var day time.Time
		var perr error
		switch {
		case e.IsDir():
			day, perr = time.ParseInLocation(dateLayout, e.Name(), now.Location())
		case strings.HasPrefix(e.Name(), ArchivePrefix) && strings.HasSuffix(e.Name(), ArchiveSuffix):
			stamp := strings.TrimSuffix(strings.TrimPrefix(e.Name(), ArchivePrefix), ArchiveSuffix)
			day, perr = time.ParseInLocation(stampLayout, stamp, now.Location())
		default:
			continue
		}
		if perr != nil || !day.Before(cutoffDay) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dest, e.Name())); err != nil {
			logger.WarnCF("backup", "failed to prune old backup", map[string]any{
				"name": e.Name(), "error": err.Error(),
			})
			continue
		}
		removed++
	}
	return removed, nil
}
