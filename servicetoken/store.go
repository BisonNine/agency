/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

// Package servicetoken owns the on-disk state for long-lived, per-agent MCP
// service tokens (see docs/service-tokens.md). It is intentionally free of any
// MCP-server dependency so both the gateway (which loads tokens at boot) and the
// `agency token` CLI (which mints/revokes them) can use it.
//
// The file holds SHA-256 hashes of the tokens, never the tokens themselves: a
// service token is shown once by `agency token issue` and from then on only ever
// presented by a client, so the gateway needs nothing but the hash to verify
// it. A file written by a release that stored plaintext is rewritten in its
// hashed form the first time it is loaded.
package servicetoken

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"go.bison9.com/agency/fileutil"
	"go.bison9.com/agency/global"
	"go.bison9.com/agency/internal/perms"
	"go.bison9.com/agency/internal/tokenhash"
)

// prefix is the magic literal at the start of every session/service token. It
// matches the MCP server's SST session-token format so the same record works on
// both endpoints and is covered by token redaction.
const prefix = "SST"

// fileName is the state file under the data dir's internal/ directory.
const fileName = "service-tokens.json"

// Path returns the absolute path to the service-token state file for the given
// data directory (e.g. $AGENCY_HOME or ~/.agency).
func Path(dataDir string) string {
	return filepath.Join(dataDir, global.InternalDir, fileName)
}

// Generate returns a fresh service token: "SST" + 64 lowercase hex characters
// (32 random bytes).
func Generate() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("servicetoken: crypto/rand read: %w", err)
	}
	return prefix + hex.EncodeToString(raw), nil
}

// Hash returns the form a token is stored in. Callers that mint a token store
// Hash(token) and show the plaintext once; the gateway verifies a presented
// token by hashing it the same way.
func Hash(token string) string { return tokenhash.Hash(token) }

// Load reads the agentID→hashed-token map from path. A missing file is not an
// error — it returns an empty map so callers can treat "no service tokens"
// uniformly. A file that still holds plaintext tokens (written before tokens
// were hashed at rest) is migrated in place: every plaintext value is replaced
// by its hash and the file is rewritten (0600) before the map is returned. The
// migration is idempotent and a no-op on an already-hashed file.
func Load(path string) (map[string]string, error) {
	data, err := os.ReadFile(path) //nolint:gosec // token store under the configured data dir
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]string{}, nil
		}
		return nil, fmt.Errorf("servicetoken: read %s: %w", path, err)
	}
	var out map[string]string
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("servicetoken: parse %s: %w", path, err)
	}
	if out == nil {
		out = map[string]string{}
	}
	migrated := false
	for id, v := range out {
		if !tokenhash.IsHashed(v) {
			out[id] = tokenhash.Hash(v)
			migrated = true
		}
	}
	if migrated {
		if err := Save(path, out); err != nil {
			return nil, fmt.Errorf("servicetoken: rewrite %s with hashed tokens: %w", path, err)
		}
	}
	return out, nil
}

// Save atomically writes the agentID→hashed-token map to path (the secrets file mode, perms.SecretModes), creating
// the parent internal/ directory if needed.
func Save(path string, tokens map[string]string) error {
	if err := os.MkdirAll(filepath.Dir(path), perms.SecretModes().Dir); err != nil {
		return fmt.Errorf("servicetoken: mkdir %s: %w", filepath.Dir(path), err)
	}
	data, err := json.MarshalIndent(tokens, "", "  ")
	if err != nil {
		return fmt.Errorf("servicetoken: marshal: %w", err)
	}
	if err := fileutil.WriteFileAtomic(path, data, perms.SecretModes().File); err != nil {
		return fmt.Errorf("servicetoken: write %s: %w", path, err)
	}
	return nil
}

// Agents returns the sorted list of agent IDs that have a service token. Tokens
// themselves are never returned by this helper (the CLI `list` must not print
// secrets).
func Agents(tokens map[string]string) []string {
	ids := make([]string, 0, len(tokens))
	for id := range tokens {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
