/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package config

import (
	"encoding/json"
	"math/rand"
	"os"
	"slices"
	"strings"
	"testing"
)

// agentIDCase is one row of testdata/agent_id_cases.json, the table the WebUI
// (agent-id-field.test.tsx) checks its copy of the rule against. Valid is the
// runtime rule (ValidAgentID); Problem is nil only for an id that can be
// configured (agentIDError).
type agentIDCase struct {
	Input      string  `json:"input"`
	Normalized string  `json:"normalized"`
	Valid      bool    `json:"valid"`
	Problem    *string `json:"problem"`
	// Taken lists the ids other agents already have; the suggested id in
	// Problem must be none of them.
	Taken []string `json:"taken,omitempty"`
}

func loadAgentIDCases(t *testing.T) []agentIDCase {
	t.Helper()
	b, err := os.ReadFile("testdata/agent_id_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []agentIDCase
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no cases")
	}
	return cases
}

// The shared table: ValidAgentID, NormalizeAgentID and the refusal sentence
// give what the WebUI's copy must also give.
func TestAgentIDSharedCases(t *testing.T) {
	for _, tc := range loadAgentIDCases(t) {
		if got := ValidAgentID(tc.Input); got != tc.Valid {
			t.Errorf("ValidAgentID(%q) = %v, want %v", tc.Input, got, tc.Valid)
		}
		if got := NormalizeAgentID(tc.Input); got != tc.Normalized {
			t.Errorf("NormalizeAgentID(%q) = %q, want %q", tc.Input, got, tc.Normalized)
		}
		taken := func(id string) bool {
			return slices.ContainsFunc(tc.Taken, func(o string) bool { return SameAgentID(o, id) })
		}
		err := agentIDError(tc.Input, "", taken)
		switch {
		case tc.Problem == nil && err != nil:
			t.Errorf("agentIDError(%q) = %v, want nil", tc.Input, err)
		case tc.Problem != nil && (err == nil || err.Error() != *tc.Problem):
			t.Errorf("agentIDError(%q) = %v, want %q", tc.Input, err, *tc.Problem)
		}
	}
}

// checkAgentIDRule fails t unless NormalizeAgentID(x) is a valid id in lower
// case and stable, and a valid x normalizes to its lower-case form.
func checkAgentIDRule(t *testing.T, x string) {
	t.Helper()
	n := NormalizeAgentID(x)
	if !ValidAgentID(n) {
		t.Errorf("NormalizeAgentID(%q) = %q, not a valid id", x, n)
	}
	if again := NormalizeAgentID(n); again != n {
		t.Errorf("NormalizeAgentID(%q) = %q, not idempotent (%q)", x, n, again)
	}
	if n != strings.ToLower(n) {
		t.Errorf("NormalizeAgentID(%q) = %q, not lower case", x, n)
	}
	if ValidAgentID(x) && n != strings.ToLower(x) {
		t.Errorf("valid id %q normalized to %q", x, n)
	}
	if validConfiguredAgentID(x) != (agentIDError(x, "", nil) == nil) {
		t.Errorf("validConfiguredAgentID(%q) = %v disagrees with agentIDError", x, validConfiguredAgentID(x))
	}
	if s := repairAgentID(x, maxConfiguredAgentIDLength); s != "" {
		if free := freeAgentID(s, reservedAgentIDIs); !validConfiguredAgentID(free) {
			t.Errorf("suggestion %q for %q cannot be configured", free, x)
		}
	}
}

// The rule and the normalizer agree on random inputs drawn from characters
// that matter at the edges (separators, upper case, non-ASCII) and at lengths
// around the 32- and 64-character caps.
func TestAgentIDNormalizeProperties(t *testing.T) {
	for _, tc := range loadAgentIDCases(t) {
		checkAgentIDRule(t, tc.Input)
	}
	alphabet := []rune("abzAZ09-_ .!/\tÉéİK")
	rng := rand.New(rand.NewSource(1))
	for range 20000 {
		n := rng.Intn(80)
		var b strings.Builder
		for range n {
			b.WriteRune(alphabet[rng.Intn(len(alphabet))])
		}
		checkAgentIDRule(t, b.String())
	}
}

func FuzzAgentIDRule(f *testing.F) {
	for _, s := range []string{"", "alice", "_alice", "Alice.Smith", strings.Repeat("a", 63) + "-b", "İ"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		checkAgentIDRule(t, s)
	})
}

// A temporary agent's id is a UUID (36 characters): the runtime rule takes it
// as it is, in either case, while a configured agent may not have it.
func TestAgentIDRule_TemporaryAgentUUID(t *testing.T) {
	const id = "0b6f2c1e-4a5d-4e8f-9a1b-2c3d4e5f6a7b"
	if !ValidAgentID(id) {
		t.Fatalf("ValidAgentID(%q) = false", id)
	}
	if got := NormalizeAgentID(id); got != id {
		t.Errorf("NormalizeAgentID(%q) = %q", id, got)
	}
	if !SameAgentID(id, strings.ToUpper(id)) {
		t.Errorf("SameAgentID(%q, upper case) = false", id)
	}
	want := `Agent id "` + id + `" is longer than 32 characters; use "0b6f2c1e-4a5d-4e8f-9a1b-2c3d4e5f".`
	if err := agentIDError(id, "", nil); err == nil || err.Error() != want {
		t.Errorf("agentIDError(%q) = %v, want %q", id, err, want)
	}
}

// The refusal of an invalid agents.list id suggests an id no other agent has;
// a reference (bindings) is suggested as is, since it should name an agent.
func TestAgentIDErrors_SuggestionIsFree(t *testing.T) {
	c := &Config{}
	c.Agents.List = []AgentConfig{{ID: "Alice-Smith"}, {ID: "alice smith"}}
	c.Bindings = []AgentBinding{{AgentID: "alice smith"}}
	errs := c.AgentIDErrors()
	got := make([]string, 0, len(errs))
	for _, err := range errs {
		got = append(got, err.Error())
	}
	want := []string{
		`Agent id "alice smith" may use only letters, digits, - and _; use "alice-smith-2".`,
		`Agent id "alice smith" in bindings may use only letters, digits, - and _; use "alice-smith".`,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("AgentIDErrors =\n%q\nwant\n%q", got, want)
	}
}
