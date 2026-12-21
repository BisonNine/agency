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
// every field of the target. A target copied to another workspace or project,
// or changed, does not verify. Agency also notes there which notices it has
// handed on and which were stored (noticeMarker), so after a restart a stored
// one is only confirmed, and one not known to be stored goes to the agent
// again without its chat summary.

// targetKeyFile is the HMAC key of completion targets, in the internal folder.
const targetKeyFile = "maestro-target.key"

// noticeDir holds a marker per completion notice handed on and not yet
// confirmed to Maestro, in the internal folder: whether it was stored.
const noticeDir = "maestro-notices"

// targetKeys caches the key of each data directory; "" is a key for this
// process alone (no data directory: tests, tools built outside a gateway).
var targetKeys = struct {
	mu sync.Mutex
	m  map[string][]byte
}{m: map[string][]byte{}}

// targetKey returns the key of dataDir's targets, creating it on first use.
func targetKey(dataDir string) ([]byte, error) {
	targetKeys.mu.Lock()
	defer targetKeys.mu.Unlock()
	if k, ok := targetKeys.m[dataDir]; ok {
		return k, nil
	}
	k, err := loadTargetKey(dataDir)
	if err != nil {
		return nil, err
	}
	targetKeys.m[dataDir] = k
	return k, nil
}

func loadTargetKey(dataDir string) ([]byte, error) {
	if dataDir == "" {
		k := make([]byte, 32)
		_, err := rand.Read(k)
		return k, err
	}
	dir := filepath.Join(dataDir, global.InternalDir)
	path := filepath.Join(dir, targetKeyFile)
	if raw, err := os.ReadFile(path); err == nil { //nolint:gosec // Agency's own state under the data dir
		k, decErr := hex.DecodeString(string(raw))
		if decErr != nil || len(k) != 32 {
			return nil, fmt.Errorf("%s is not a key", path)
		}
		return k, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	modes := perms.SecretModes()
	if err := fileutil.MkdirAllExact(dir, modes.Dir); err != nil {
		return nil, err
	}
	// O_EXCL: a key another process wrote meanwhile wins.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, modes.File) //nolint:gosec // Agency's own state under the data dir
	if errors.Is(err, os.ErrExist) {
		return loadTargetKey(dataDir)
	}
	if err != nil {
		return nil, err
	}
	if _, err := f.WriteString(hex.EncodeToString(k)); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	return k, nil
}

// targetTag is the tag of t's fields for a run of project on base.
func targetTag(key []byte, base, project string, t target) string {
	var msg []byte
	for _, s := range []string{
		"agency-maestro-target-v1", base, project, t.Nonce, t.Agent,
		strconv.Itoa(t.Depth), t.Billing, t.Origin, t.Channel, t.ChatID, t.Parent,
	} {
		// Length-prefixed, so no two field lists give the same input.
		msg = fmt.Appendf(msg, "%d:%s;", len(s), s)
	}
	m := hmac.New(sha256.New, key)
	m.Write(msg)
	return hex.EncodeToString(m.Sum(nil))
}

// signTarget sets t's nonce and tag for a run of project on base.
func signTarget(dataDir, base, project string, t *target) error {
	key, err := targetKey(dataDir)
	if err != nil {
		return err
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	t.Nonce = hex.EncodeToString(nonce)
	t.Tag = targetTag(key, base, project, *t)
	return nil
}

// errTargetForged is a target Agency did not make for this run's workspace
// and project.
var errTargetForged = errors.New("its completion target was not made by this Agency for this workspace and project")

// verifyTarget reports whether t was signed for a run of project on base.
func verifyTarget(dataDir, base, project string, t target) error {
	if t.Nonce == "" || t.Tag == "" {
		return errTargetForged
	}
	key, err := targetKey(dataDir)
	if err != nil {
		return err
	}
	want := targetTag(key, base, project, t)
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
