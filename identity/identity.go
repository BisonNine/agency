/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Package identity provides unified user identity utilities for Agency.
// It introduces a canonical "platform:id" format and the allow-list
// matching logic, which matches platform ids only.
package identity

import (
	"strings"

	"go.bison9.com/agency/bus"
)

// BuildCanonicalID constructs a canonical "platform:id" identifier.
// Both platform and platformID are lowercased and trimmed.
func BuildCanonicalID(platform, platformID string) string {
	p := strings.ToLower(strings.TrimSpace(platform))
	id := strings.TrimSpace(platformID)
	if p == "" || id == "" {
		return ""
	}
	return p + ":" + id
}

// ParseCanonicalID splits a canonical ID ("platform:id") into its parts.
// Returns ok=false if the input does not contain a colon separator.
func ParseCanonicalID(canonical string) (platform, id string, ok bool) {
	canonical = strings.TrimSpace(canonical)
	idx := strings.Index(canonical, ":")
	if idx <= 0 || idx == len(canonical)-1 {
		return "", "", false
	}
	return canonical[:idx], canonical[idx+1:], true
}

// MatchAllowed checks whether the given sender matches a single allow-list
// entry. An entry names a sender by its platform id, which the platform
// assigns and the sender cannot change; a username or display name never
// matches, because the sender chooses those and another account can take one
// that was given up. The forms:
//
//   - "123456"              → sender.PlatformID
//   - "telegram:123456"     → sender.CanonicalID ("platform:id")
//   - "123456|alice"        → the entry "123456"; "alice" is a label for the
//     operator and matches nothing
//   - "@bob:example.org"    → sender.PlatformID as written (Matrix user ids)
func MatchAllowed(sender bus.SenderInfo, allowed string) bool {
	allowed = strings.TrimSpace(allowed)
	// "id|label": the id alone decides.
	if id, _, ok := strings.Cut(allowed, "|"); ok {
		allowed = strings.TrimSpace(id)
	}
	if allowed == "" || sender.PlatformID == "" && sender.CanonicalID == "" {
		return false
	}

	// An entry equal to the sender's platform id matches as written. This is
	// how a Matrix user id ("@bob:example.org") is listed: it contains a colon
	// but is a whole id, not "platform:id".
	if sender.PlatformID != "" && sender.PlatformID == allowed {
		return true
	}

	// "platform:id"
	if platform, id, ok := ParseCanonicalID(allowed); ok {
		// Only treat as canonical if the platform portion looks like a platform
		// name: not a pure-numeric string (which could be a compound ID) and not
		// "@..." (the start of a user id such as "@bob:example.org").
		if !isNumeric(platform) && !strings.HasPrefix(platform, "@") {
			candidate := BuildCanonicalID(platform, id)
			if candidate != "" && sender.CanonicalID != "" {
				return strings.EqualFold(sender.CanonicalID, candidate)
			}
			// If sender has no canonical ID, try matching platform + platformID
			return strings.EqualFold(platform, sender.Platform) &&
				sender.PlatformID == id
		}
	}

	return false
}

// NameBased reports whether an allow-list entry for platform relies on a
// name: it is written "@name" or "id|name". Such an entry admits nobody by
// its name ("id|name" still matches the id). Matrix user ids are written
// "@user:server" and are ids, not names.
func NameBased(platform, allowed string) bool {
	allowed = strings.TrimSpace(allowed)
	if _, label, ok := strings.Cut(allowed, "|"); ok && label != "" {
		return true
	}
	if !strings.HasPrefix(allowed, "@") {
		return false
	}
	return !strings.EqualFold(platform, "matrix")
}

// isNumeric returns true if s consists entirely of digits.
func isNumeric(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
