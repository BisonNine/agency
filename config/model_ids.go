/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package config

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"go.bison9.com/agency/fileutil"
)

// Every entry in models has an id (modelspec.Model.ID): six lowercase hex
// characters, random, unique within the config. It is a short handle an
// agent can give agent_spawn instead of a long model name. Agency assigns
// it: at load (Store.SaveModelIDs) and on every save (Store.Update) an
// entry without one gets one. Once assigned it never changes, a rename
// included. An id that is malformed or repeats an earlier entry's (a
// hand-edited file) makes the entry ignored (invalidEntries) rather than
// being replaced.

// modelIDLen is the length of a model id, in hex characters.
const modelIDLen = 6

// ValidModelID reports whether id is a model id as Agency assigns them:
// exactly six lowercase hex characters.
func ValidModelID(id string) bool {
	if len(id) != modelIDLen {
		return false
	}
	for _, r := range id {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// NormalizeModelID is s as a model id to look up: trimmed and lowercased.
func NormalizeModelID(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// ModelID returns the id of the model named name (the entry in use,
// ModelInUse), "" when there is none or it has no id.
func (c *Config) ModelID(name string) string {
	if i := c.ModelInUse(name); i >= 0 {
		return c.Models[i].ID
	}
	return ""
}

// ModelNameByID returns the model_name of the entry whose id is id (matched
// case-insensitively, surrounding space ignored), and false when no entry
// has it or id is not a model id.
func (c *Config) ModelNameByID(id string) (string, bool) {
	id = NormalizeModelID(id)
	if !ValidModelID(id) {
		return "", false
	}
	for i := range c.Models {
		if c.Models[i].ID == id {
			return c.Models[i].ModelName, true
		}
	}
	return "", false
}

// ModelIDToKeep is the id entry i keeps when it is saved: its own, or ""
// (a new one is assigned on save) when it has none or one that makes it
// ignored (modelIDProblem).
func (c *Config) ModelIDToKeep(i int) string {
	if problem, _ := c.modelIDProblem(i); problem != "" {
		return ""
	}
	return c.Models[i].ID
}

// modelIDProblem says why entry i's id makes it ignored: malformed, or the
// id of an earlier entry, whose index is returned (-1 otherwise). "" with
// -1 when the id is fine or absent.
func (c *Config) modelIDProblem(i int) (string, int) {
	id := c.Models[i].ID
	if id == "" {
		return "", -1
	}
	if !ValidModelID(id) {
		return fmt.Sprintf("model %q: id %q is not 6 lowercase hexadecimal characters; remove the entry's \"id\" in config.json and a new one is assigned",
			c.Models[i].ModelName, id), -1
	}
	for j := range c.Models[:i] {
		if c.Models[j].ID == id {
			return fmt.Sprintf("model %q: id %q is also the id of models[%d] (%q); remove this entry's \"id\" in config.json and a new one is assigned",
				c.Models[i].ModelName, id, j, c.Models[j].ModelName), j
		}
	}
	return "", -1
}

// assignModelIDs gives every entry without an id one, and returns the
// indexes it assigned. On a save (prev, the config before it; nil at load),
// an id the save repeats that prev did not repeat (a client copied an entry
// with its id) stays with the entry that had it, matched by name, else the
// first, and the copies get new ones; an entry of prev with the same
// model_name lends its id when no entry has it yet, so a client that writes
// the models back without their ids does not change them. A new id is
// random and differs from every id in c and prev.
func (c *Config) assignModelIDs(prev *Config) []int {
	if prev != nil {
		c.dropCopiedModelIDs(prev)
	}
	taken := map[string]bool{}
	for _, cfg := range []*Config{c, prev} {
		if cfg == nil {
			continue
		}
		for i := range cfg.Models {
			if id := cfg.Models[i].ID; id != "" {
				taken[NormalizeModelID(id)] = true
			}
		}
	}
	used := map[string]bool{}
	for i := range c.Models {
		used[c.Models[i].ID] = true
	}
	var assigned []int
	for i := range c.Models {
		m := &c.Models[i]
		if m.ID != "" {
			continue
		}
		if prev != nil {
			if j := prev.ModelInUse(m.ModelName); j >= 0 {
				if id := prev.Models[j].ID; ValidModelID(id) && !used[id] {
					m.ID, used[id] = id, true
					assigned = append(assigned, i)
					continue
				}
			}
		}
		m.ID = newModelID(taken)
		taken[m.ID], used[m.ID] = true, true
		assigned = append(assigned, i)
	}
	return assigned
}

// dropCopiedModelIDs clears the id of each entry that repeats a valid id
// prev did not repeat, but the entry that had it in prev (by name; else the
// first one).
func (c *Config) dropCopiedModelIDs(prev *Config) {
	inPrev := map[string][]int{}
	for j := range prev.Models {
		inPrev[prev.Models[j].ID] = append(inPrev[prev.Models[j].ID], j)
	}
	groups := map[string][]int{}
	var order []string
	for i := range c.Models {
		id := c.Models[i].ID
		if !ValidModelID(id) {
			continue
		}
		if _, seen := groups[id]; !seen {
			order = append(order, id)
		}
		groups[id] = append(groups[id], i)
	}
	for _, id := range order {
		idxs := groups[id]
		if len(idxs) < 2 || len(inPrev[id]) > 1 {
			continue
		}
		keeper := idxs[0]
		if js := inPrev[id]; len(js) == 1 {
			for _, i := range idxs {
				if SameModelName(c.Models[i].ModelName, prev.Models[js[0]].ModelName) {
					keeper = i
					break
				}
			}
		}
		for _, i := range idxs {
			if i != keeper {
				c.Models[i].ID = ""
			}
		}
	}
}

// newModelID returns a random model id not in taken.
func newModelID(taken map[string]bool) string {
	var b [modelIDLen / 2]byte
	for {
		_, _ = rand.Read(b[:]) // never fails (crypto/rand)
		if id := hex.EncodeToString(b[:]); !taken[id] {
			return id
		}
	}
}

// SaveModelIDs gives every model entry without an id one and writes the
// ids to the config file, leaving every other key as the file holds it. It
// returns the model_names of the entries given one. The ids are kept in the
// current config even when the write fails (a read-only file): the error is
// returned for the caller to log, and the next save writes them.
func (s *Store) SaveModelIDs() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := s.cur.Clone()
	if err != nil {
		return nil, fmt.Errorf("copy config: %w", err)
	}
	assigned := next.assignModelIDs(nil)
	if len(assigned) == 0 {
		return nil, nil
	}
	s.cur = next
	names := make([]string, len(assigned))
	for k, i := range assigned {
		names[k] = next.Models[i].ModelName
	}
	return names, writeModelIDs(s.path, next, assigned)
}

// writeModelIDs writes the ids of cfg's model entries at indexes into the
// config file at path. Each entry of the file's models list gets its "id"
// first; the rest of the document is copied through. A file without its
// own models list (the built-in ones are used) gets cfg's, as a save would
// write it.
func writeModelIDs(path string, cfg *Config, indexes []int) error {
	data, err := os.ReadFile(path) //nolint:gosec // the store's own config path
	if err != nil {
		return err
	}
	top, err := decodeRawObject(data)
	if err != nil {
		return fmt.Errorf("config %s: %w", path, err)
	}
	models, err := modelsWithIDs(rawMemberValue(top, "models"), cfg, indexes)
	if err != nil {
		return fmt.Errorf("config %s: models: %w", path, err)
	}
	compact, err := encodeRawObject(setRawMember(top, "models", models))
	if err != nil {
		return err
	}
	var out bytes.Buffer
	if err = json.Indent(&out, compact, "", "  "); err != nil {
		return err
	}
	return fileutil.WriteFileAtomic(path, out.Bytes(), cfg.PermissionModes(AreaRoot).File)
}

// modelsWithIDs returns the file's models list (raw, nil when absent) with
// the ids of cfg's entries at indexes put first in each entry, or cfg's
// models list as a save writes it when the file has none of its own.
func modelsWithIDs(raw json.RawMessage, cfg *Config, indexes []int) (json.RawMessage, error) {
	var entries []json.RawMessage
	if raw != nil && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		if err := json.Unmarshal(raw, &entries); err != nil {
			return nil, err
		}
	}
	if len(entries) != len(cfg.Models) {
		stored, err := MarshalWithSecretRefs(cfg.withStoredPaths())
		if err != nil {
			return nil, err
		}
		all, err := decodeRawObject(stored)
		if err != nil {
			return nil, err
		}
		return rawMemberValue(all, "models"), nil
	}
	for _, i := range indexes {
		members, err := decodeRawObject(entries[i])
		if err != nil {
			return nil, fmt.Errorf("[%d]: %w", i, err)
		}
		id, err := json.Marshal(cfg.Models[i].ID)
		if err != nil {
			return nil, err
		}
		members = slices.DeleteFunc(members, func(m rawMember) bool { return m.key == "id" })
		members = slices.Insert(members, 0, rawMember{key: "id", value: id})
		if entries[i], err = encodeRawObject(members); err != nil {
			return nil, err
		}
	}
	return json.Marshal(entries)
}
