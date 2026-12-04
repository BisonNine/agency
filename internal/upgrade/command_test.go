/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package upgrade

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestCompareSemVer(t *testing.T) {
	cases := []struct {
		v1, v2 string
		want   int
	}{
		{"0.5.3", "0.5.3", 0},
		{"v0.5.3", "0.5.3", 0},
		{"0.5.3", "v0.5.4", -1},
		{"0.5.4", "0.5.3", 1},
		{"0.5.10", "0.5.9", 1},
		{"0.4.99", "0.5.0", -1},
		{"1.0.0", "0.9.9", 1},
		{"0.5.3+27691883", "0.5.3", 0},
		{"0.5.3+27691883", "0.5.4", -1},
	}

	for _, tc := range cases {
		got := compareSemVer(tc.v1, tc.v2)
		if got != tc.want {
			t.Errorf("compareSemVer(%q, %q) = %d, want %d", tc.v1, tc.v2, got, tc.want)
		}
	}
}

func TestComputeSHA256(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "data.bin")
	data := []byte("hello world agency upgrade")
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}

	h := sha256.Sum256(data)
	want := hex.EncodeToString(h[:])

	got, err := computeSHA256(file)
	if err != nil {
		t.Fatalf("computeSHA256 error = %v", err)
	}
	if got != want {
		t.Errorf("computeSHA256 = %q, want %q", got, want)
	}
}

func TestExtractBinariesFromTarGz(t *testing.T) {
	dir := t.TempDir()
	archivePath := filepath.Join(dir, "test.tar.gz")

	// Create test tar.gz with `agency` and `agency-auth`
	f, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)

	agencyContent := []byte("#!/bin/sh\necho agency\n")
	hdr := &tar.Header{
		Name:     "agency",
		Mode:     0o755,
		Size:     int64(len(agencyContent)),
		Typeflag: tar.TypeReg,
	}
	if hdrErr := tw.WriteHeader(hdr); hdrErr != nil {
		t.Fatal(hdrErr)
	}
	if _, wErr := tw.Write(agencyContent); wErr != nil {
		t.Fatal(wErr)
	}

	authContent := []byte("#!/bin/sh\necho auth\n")
	hdrAuth := &tar.Header{
		Name:     "agency-auth",
		Mode:     0o755,
		Size:     int64(len(authContent)),
		Typeflag: tar.TypeReg,
	}
	if hdrErr := tw.WriteHeader(hdrAuth); hdrErr != nil {
		t.Fatal(hdrErr)
	}
	if _, wErr := tw.Write(authContent); wErr != nil {
		t.Fatal(wErr)
	}

	if closeErr := tw.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if closeErr := gz.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if closeErr := f.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}

	destAgency := filepath.Join(dir, "extracted-agency")
	destAuth := filepath.Join(dir, "extracted-auth")

	hasAuth, err := extractBinariesFromTarGz(archivePath, destAgency, destAuth)
	if err != nil {
		t.Fatalf("extractBinariesFromTarGz error = %v", err)
	}
	if !hasAuth {
		t.Error("expected hasAuth to be true")
	}

	extractedAgencyData, err := os.ReadFile(destAgency)
	if err != nil || string(extractedAgencyData) != string(agencyContent) {
		t.Errorf("extracted agency mismatch: got %q, want %q", string(extractedAgencyData), string(agencyContent))
	}

	extractedAuthData, err := os.ReadFile(destAuth)
	if err != nil || string(extractedAuthData) != string(authContent) {
		t.Errorf("extracted auth mismatch: got %q, want %q", string(extractedAuthData), string(authContent))
	}
}
