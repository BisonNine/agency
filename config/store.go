/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

// Store is the one in-memory configuration of a running process, backed by
// config.json. Readers take a snapshot with Current; writers change it through
// Update, which serialises every read-modify-write-save so two WebUI requests
// cannot lose each other's change, validates what would be written with the
// same checks LoadConfig applies, and swaps the snapshot only after the file
// is on disk. Reload re-reads the file when something else wrote it.
type Store struct {
	path string

	mu  sync.RWMutex
	cur *Config
}

// ValidationError is returned by Update when the mutated config would be
// refused by LoadConfig, or would add a reference to a model that does not
// exist, joining every refusal. An Update callback may return one for
// refusals of its own; Update adds its own to them. Callers use errors.As to
// report it as a client error rather than a failure to save.
type ValidationError struct {
	Err error
}

func (e *ValidationError) Error() string { return e.Err.Error() }
func (e *ValidationError) Unwrap() error { return e.Err }

// Messages returns one sentence per refusal: each error joined into Err
// (errors.Join) on its own, or Err's text when it is a single error.
func (e *ValidationError) Messages() []string {
	return errorMessages(e.Err)
}

func errorMessages(err error) []string {
	if err == nil {
		return nil
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		var msgs []string
		for _, inner := range joined.Unwrap() {
			msgs = append(msgs, errorMessages(inner)...)
		}
		return msgs
	}
	return []string{err.Error()}
}

// ErrUnchanged may be returned by an Update callback that found nothing to
// change. Update then returns nil without writing: a save that changes
// nothing would still touch the file's mtime and make the gateway's config
// watcher reload for no reason.
var ErrUnchanged = errors.New("config unchanged")

// NewStore loads path and returns a Store holding the result. A missing file
// loads as the defaults, as with LoadConfig.
func NewStore(path string) (*Store, error) {
	cfg, err := LoadConfig(path)
	if err != nil {
		return nil, err
	}
	return &Store{path: path, cur: cfg}, nil
}

// Path returns the config file the store reads and writes.
func (s *Store) Path() string { return s.path }

// Current returns the live configuration. The returned value is shared with
// every other caller and with the store: treat it as read-only, and go through
// Update to change it. Use Clone for a private copy.
func (s *Store) Current() *Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cur
}

// Update applies fn to a private copy of the current config, validates the
// result, writes it to disk through SaveConfig and makes it current. Nothing
// changes if fn returns an error (ErrUnchanged included, which Update reports
// as success), validation fails or the write fails. A refusal is a
// *ValidationError naming every problem: those fn returned as one and the
// store's own. Updates are serialised: a concurrent Update sees this one's
// result.
//
// A secret reference that fn leaves in a field as a literal ("env:NAME", as
// submitted through the WebUI) is resolved before the config becomes current,
// and remembered so the save writes the reference.
//
// Every save path goes through here, so this is where a new reference to a
// model that does not exist is refused; see newDanglingModelReferences.
func (s *Store) Update(fn func(cfg *Config) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	next, err := s.cur.Clone()
	if err != nil {
		return fmt.Errorf("copy config: %w", err)
	}
	// A *ValidationError from fn is a refusal like the store's own: the
	// store's checks still run, so the caller learns every problem at once.
	var refusals []error
	if err = fn(next); err != nil {
		if errors.Is(err, ErrUnchanged) {
			return nil
		}
		verr, ok := errors.AsType[*ValidationError](err)
		if !ok {
			return err
		}
		refusals = append(refusals, verr.Err)
	}
	// fn may have replaced the whole struct (PUT /api/config does); the
	// runtime-only fields belong to this process, not to the request.
	next.dataDir = s.cur.dataDir
	// A path the update typed relative names a place in the data directory.
	next.resolvePaths()
	if next.secretRefs == nil {
		next.secretRefs = s.cur.secretRefs
	}
	// security.permissions is always written in full: a save that dropped a
	// key (a raw edit, a PUT without the block) puts its default back.
	completePermissions(&next.Security.Permissions)
	// A config submitted with the retired mounts list (PUT /api/config) is
	// migrated as a load would migrate it.
	next.migrateLegacyMounts()
	// A model entry without an id gets one (model_ids.go): a new entry, or
	// one a client wrote back without it, which keeps the id it had.
	next.assignModelIDs(s.cur)
	// An agent whose classifiers switch is on with no model gets its first
	// model (classifiers.go), before the model checks below see it.
	refusals = append(refusals, completeClassifierModels(s.cur, next)...)

	// A reference to a model that does not exist is refused only when this
	// update introduces it: one already in the file (left by an older release)
	// must not block an unrelated save, including the one that fixes it.
	refusals = append(refusals, newDanglingModelReferences(s.cur, next)...)
	// The human-agent rules (human.go) are enforced the same way: only a
	// problem this update introduces is refused.
	refusals = append(refusals, newHumanProblems(s.cur, next)...)
	// So is an allowed folder whose path is not absolute (allowed_folders.go).
	refusals = append(refusals, newAllowedFolderProblems(s.cur, next)...)
	// And an allowed-folder note that is too long (allowed_folders.go).
	refusals = append(refusals, newLongFolderNotes(s.cur, next)...)
	// And a character card on a human agent (character_card.go).
	refusals = append(refusals, newCardsOnHumanAgents(s.cur, next)...)
	// And a classifier model the agent cannot use (classifiers.go).
	refusals = append(refusals, newClassifierModelProblems(s.cur, next)...)
	// And a Text to speech entry with no voice on a provider that needs one
	// (task_models.go).
	refusals = append(refusals, newTTSVoiceProblems(s.cur, next)...)

	resolved, err := resolveConfigSecrets(next)
	if err != nil {
		refusals = append(refusals, err)
	} else {
		refusals = append(refusals, resolved.loadProblems()...)
	}
	if len(refusals) > 0 {
		return &ValidationError{Err: errors.Join(refusals...)}
	}
	if err := SaveConfig(s.path, resolved); err != nil {
		return err
	}
	// A mode this save brings below its owner floor is used with the floor
	// added; say so once, as a load would.
	warnPermissionFloor(resolved.Security.Permissions, &s.cur.Security.Permissions)
	s.cur = resolved
	return nil
}

// SavePermissionDefaults writes the security.permissions block when the file
// differs from the current config's (Config.PermissionsAdded): keys the load
// filled with their defaults, or keys the config does not have, which the
// written block leaves out. Only that block is written: every other key of
// the file, unknown ones included, stays exactly as the file holds it, and
// nothing taken from the environment or resolved from a secret reference is
// written. It returns the keys added and dropped; nothing is written when
// there are none.
func (s *Store) SavePermissionDefaults() (added, dropped []string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	added, dropped = s.cur.PermissionsAdded()
	if len(added) == 0 && len(dropped) == 0 {
		return nil, nil, nil
	}
	if err = writePermissionsBlock(s.path, s.cur.Security.Permissions); err != nil {
		return nil, nil, err
	}
	next, err := s.cur.Clone() // a copy without the pending keys
	if err != nil {
		return nil, nil, fmt.Errorf("copy config: %w", err)
	}
	s.cur = next
	return added, dropped, nil
}

// Reload re-reads the file and makes it current, returning the new config.
// On a load error the current config is kept and the error returned.
func (s *Store) Reload() (*Config, error) {
	cfg, err := LoadConfig(s.path)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.cur = cfg
	s.mu.Unlock()
	return cfg, nil
}

// Clone returns a deep copy of c, including its runtime-only fields, so the
// copy can be mutated without touching the shared configuration.
func (c *Config) Clone() (*Config, error) {
	if c == nil {
		return nil, errors.New("nil config")
	}
	data, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	out := &Config{}
	if err := json.Unmarshal(data, out); err != nil {
		return nil, err
	}
	out.dataDir = c.dataDir
	out.secretRefs = append([]secretRef(nil), c.secretRefs...)
	return out, nil
}
