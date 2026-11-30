/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package api

import (
	"os"
	"path/filepath"
	"testing"

	"go.bison9.com/agent/modelspec"

	"go.bison9.com/agency/config"
)

// The green dot used to mean "a command string is set", which was wrong twice
// over: it lit up for a path that no longer existed, and stayed dark for the
// blank command the seeded config ships with — the case that actually works.
func TestProviderReady_ResolvesTheBinaryRatherThanTrustingTheString(t *testing.T) {
	dir := t.TempDir()
	binPath := filepath.Join(dir, "agy")
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)

	tests := []struct {
		name     string
		provider modelspec.Provider
		want     bool
	}{
		{
			name:     "blank command finds the protocol default on PATH",
			provider: modelspec.Provider{Protocol: "antigravity-cli"},
			want:     true,
		},
		{
			name:     "a path that does not exist is not ready",
			provider: modelspec.Provider{Protocol: "antigravity-cli", Command: filepath.Join(dir, "gone")},
			want:     false,
		},
		{
			name:     "an explicit path that exists is ready",
			provider: modelspec.Provider{Protocol: "antigravity-cli", Command: binPath},
			want:     true,
		},
		{
			name:     "the deprecated gemini-cli alias resolves to agy",
			provider: modelspec.Provider{Protocol: "gemini-cli"},
			want:     true,
		},
		{
			name:     "a CLI whose binary is absent is not ready",
			provider: modelspec.Provider{Protocol: "codex-cli"},
			want:     false,
		},
		{
			name:     "an HTTP provider is ready when it has a key",
			provider: modelspec.Provider{Protocol: "openai-chat", APIKey: "sk-x"},
			want:     true,
		},
		{
			name:     "an HTTP provider without a key is not",
			provider: modelspec.Provider{Protocol: "openai-chat"},
			want:     false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := providerReady(&tc.provider); got != tc.want {
				t.Errorf("providerReady = %v, want %v", got, tc.want)
			}
		})
	}
}

// A blank command still has to tell the operator which binary will run, or the
// card shows a green dot next to nothing.
func TestResolvedCLICommand_NamesTheBinaryABlankCommandWillRun(t *testing.T) {
	dir := t.TempDir()
	binPath := filepath.Join(dir, "claude")
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)

	if got := resolvedCLICommand(&modelspec.Provider{Protocol: "claude-cli"}); got != binPath {
		t.Errorf("resolved command = %q, want %q", got, binPath)
	}
	// HTTP providers have no binary, and an unresolvable CLI must not invent one.
	if got := resolvedCLICommand(&modelspec.Provider{Protocol: "openai-chat", APIKey: "k"}); got != "" {
		t.Errorf("HTTP provider resolved to %q, want empty", got)
	}
	if got := resolvedCLICommand(&modelspec.Provider{Protocol: "cursor-cli"}); got != "" {
		t.Errorf("missing binary resolved to %q, want empty", got)
	}
}

// Every CLI protocol the config accepts must resolve to a default binary,
// otherwise adding that provider and leaving the path blank silently reports it
// as unusable.
func TestDefaultCLIBinary_CoversEveryAcceptedCLIProtocol(t *testing.T) {
	for _, protocol := range []string{"claude-cli", "codex-cli", "antigravity-cli", "cursor-cli", "opencode-cli", "gemini-cli"} {
		if !modelspec.IsCLIProtocol(protocol) {
			t.Fatalf("%s is no longer an accepted CLI protocol; update this test", protocol)
		}
		if defaultCLIBinary(protocol) == "" {
			t.Errorf("%s has no default binary", protocol)
		}
	}
}

// A human provider reaches a person: it is ready with no key, and its models
// count as configured.
func TestProviderReady_Human(t *testing.T) {
	p := &modelspec.Provider{Name: "People", Protocol: config.HumanProtocol}
	if !providerReady(p) {
		t.Error("a human provider is not ready")
	}
	if !hasModelConfiguration(p, modelspec.Model{ModelName: "Bob (human)", Model: "bob"}) {
		t.Error("a human model is not configured")
	}
	if got := testProviderConnectivity(providerTestRequest{Protocol: config.HumanProtocol}); !got.OK {
		t.Errorf("connectivity test = %+v, want OK", got)
	}
}
