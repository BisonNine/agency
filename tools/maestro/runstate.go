/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package maestro

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"go.bison9.com/agency/fileutil"
	"go.bison9.com/agency/global"
	"go.bison9.com/agency/internal/perms"
	"go.bison9.com/agency/logger"
)

// A run's record, with its target, is in the agent's workspace, which the
// agent's own tools can write. So nothing in a target is trusted unless it
// carries a tag Agency made: an HMAC, under a key kept in Agency's own state
// (<data dir>/internal), over the base directory, the project, a nonce and
// every field of the target, and the run's id, which Maestro gives before the
// run starts and which is its record's file name. A target copied to another
// record, workspace or project, or changed, does not verify. Agency also notes there which notices it has
// handed on and which were stored (noticeMarker), so after a restart a stored
// one is only confirmed, and one not known to be stored goes to the agent
// again without its chat summary.

// targetKeyFile is the HMAC key of completion targets, in the internal folder.
const targetKeyFile = "maestro-target.key"

// noticeDir holds a marker per completion notice handed on and not yet
// confirmed to Maestro, in the internal folder: whether it was stored.
const noticeDir = "maestro-notices"

// targetKeys caches the key of each data directory once it is read or made;
// "" is a key for this process alone (no data directory: tests, tools built
// outside a gateway). A key is read once, so a later I/O error cannot make a
// good target look forged.
var targetKeys = struct {
	mu sync.Mutex
	m  map[string][]byte
}{m: map[string][]byte{}}

// errKeyMissing: there is no key yet. Signing makes one; checking does not,
// so a key that was deleted, or a data directory moved without it, is never
// silently replaced while records signed with it wait.
var errKeyMissing = errors.New("missing")

// keyError is a key that cannot be read or used: nothing can be checked, and
// nothing is decided.
type keyError struct {
	path string
	err  error
}

func (e *keyError) Error() string {
	if errors.Is(e.err, errKeyMissing) {
		return fmt.Sprintf("the Maestro signing key %s is missing (deleted, or the data directory was moved without it); "+
			"restore it from a backup, or interrupted runs started before stay as they are until a new run makes a new key, "+
			"after which they are not resumed", e.path)
	}
	return fmt.Sprintf("the Maestro signing key %s cannot be used: %v; fix or remove it (a removed key is made again "+
		"by the next run, and runs started before are then not resumed)", e.path, e.err)
}

func (e *keyError) Unwrap() error { return e.err }

// targetKey returns the key of dataDir's targets. create: make it if there is
// none (signing). An error is a *keyError.
func targetKey(dataDir string, create bool) ([]byte, error) {
	targetKeys.mu.Lock()
	defer targetKeys.mu.Unlock()
	if k, ok := targetKeys.m[dataDir]; ok {
		return k, nil
	}
	k, err := loadTargetKey(dataDir, create)
	if err != nil {
		return nil, err
	}
	targetKeys.m[dataDir] = k
	return k, nil
}

// targetKeyLen is the length of a key, in bytes.
const targetKeyLen = 32

func loadTargetKey(dataDir string, create bool) ([]byte, error) {
	if dataDir == "" {
		k := make([]byte, targetKeyLen)
		_, err := rand.Read(k)
		return k, err
	}
	dir := filepath.Join(dataDir, global.InternalDir)
	path := filepath.Join(dir, targetKeyFile)
	k, err := readTargetKey(path)
	if !errors.Is(err, errKeyMissing) || !create {
		return k, err
	}
	if err := writeTargetKey(dir, path); err != nil {
		return nil, &keyError{path: path, err: err}
	}
	// Whichever process linked its key first, this reads the one in place.
	return readTargetKey(path)
}

// readTargetKey reads the key at path.
func readTargetKey(path string) ([]byte, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // Agency's own state under the data dir
	if errors.Is(err, os.ErrNotExist) {
		return nil, &keyError{path: path, err: errKeyMissing}
	}
	if err != nil {
		return nil, &keyError{path: path, err: err}
	}
	k, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(k) != targetKeyLen {
		return nil, &keyError{path: path, err: fmt.Errorf("it is not a key (%d bytes)", len(raw))}
	}
	return k, nil
}

// writeTargetKey puts a new key at path, whole or not at all: it is written to
// a temporary file and linked into place, which fails if another process put
// one there first (that one is kept).
func writeTargetKey(dir, path string) error {
	k := make([]byte, targetKeyLen)
	if _, err := rand.Read(k); err != nil {
		return err
	}
	modes := perms.SecretModes()
	if err := fileutil.MkdirAllExact(dir, modes.Dir); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, targetKeyFile+".tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if rmErr := os.Remove(tmp.Name()); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			logger.WarnCF("maestro", "Could not remove a temporary key file", map[string]any{"path": tmp.Name(), "error": rmErr.Error()})
		}
	}()
	_, err = tmp.WriteString(hex.EncodeToString(k))
	if err == nil {
		err = tmp.Chmod(modes.File)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Link(tmp.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

// runRef names one run: its project as Maestro names its directory, and its
// id, which is also its record's file name. Maestro gives both before the run
// starts (CompletionInfo) and with every recovery (RunInfo) and notice
// (Delivery).
type runRef struct {
	Project string
	RunID   string
}

// targetTag is the tag of t's fields for run on base.
func targetTag(key []byte, base string, run runRef, t target) string {
	var msg []byte
	for _, s := range []string{
		"agency-maestro-target-v2", base, run.Project, run.RunID, t.Kind, t.Nonce, t.Agent,
		strconv.Itoa(t.Depth), t.Billing, t.Origin, t.Channel, t.ChatID, t.Parent,
	} {
		// Length-prefixed, so no two field lists give the same input.
		msg = fmt.Appendf(msg, "%d:%s;", len(s), s)
	}
	m := hmac.New(sha256.New, key)
	m.Write(msg)
	return hex.EncodeToString(m.Sum(nil))
}

// signTarget sets t's nonce and tag for run on base.
func signTarget(dataDir, base string, run runRef, t *target) error {
	key, err := targetKey(dataDir, true)
	if err != nil {
		return err
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	t.Nonce = hex.EncodeToString(nonce)
	t.Tag = targetTag(key, base, run, *t)
	return nil
}

// errTargetForged is a target Agency did not make for this run.
var errTargetForged = errors.New("its completion target was not made by this Agency for this run")

// keyHealthy reports whether dataDir's key can be read (it may be missing
// only when there is no data directory); the error is a *keyError.
func keyHealthy(dataDir string) error {
	_, err := targetKey(dataDir, false)
	return err
}

// verifyTarget reports whether t was signed for run on base: nil,
// errTargetForged, or a *keyError when it cannot tell.
func verifyTarget(dataDir, base string, run runRef, t target) error {
	key, err := targetKey(dataDir, false)
	if err != nil {
		return err
	}
	if t.Nonce == "" || t.Tag == "" || run.RunID == "" {
		return errTargetForged
	}
	want := targetTag(key, base, run, t)
	if !hmac.Equal([]byte(want), []byte(t.Tag)) {
		return errTargetForged
	}
	return nil
}

// noticeMarker is the path of the marker of a notice handed on, "" without a
// data directory.
func noticeMarker(dataDir, key string) string {
	if dataDir == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(dataDir, global.InternalDir, noticeDir, hex.EncodeToString(sum[:]))
}

// Durable states of a notice handed on, kept in its marker.
const (
	markHanded = "handed" // handed to the agent; maybe not stored
	markStored = "stored" // stored in the agent's conversation; not yet confirmed
)

// readMark is the state in a notice's marker, "" for none.
func readMark(path string) string {
	if path == "" {
		return ""
	}
	b, err := os.ReadFile(path) //nolint:gosec // Agency's own state under the data dir
	if err != nil {
		return ""
	}
	return string(b)
}

// writeMark records a notice's state; a failure is logged, and costs at most
// a repeat of the notice after a restart.
func writeMark(path, state string) {
	if path == "" {
		return
	}
	modes := perms.SecretModes()
	err := fileutil.MkdirAllExact(filepath.Dir(path), modes.Dir)
	if err == nil {
		err = fileutil.WriteFileAtomic(path, []byte(state), modes.File)
	}
	if err != nil {
		logger.WarnCF("maestro", "Could not record a Maestro completion notice's state",
			map[string]any{"state": state, "error": err.Error()})
	}
}

// clearMark removes a notice's marker once Maestro was told.
func clearMark(path string) {
	if path == "" {
		return
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		logger.WarnCF("maestro", "Could not remove a Maestro completion notice's marker",
			map[string]any{"error": err.Error()})
	}
}
