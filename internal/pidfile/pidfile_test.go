/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency - gateway PID file
// License: MIT

package pidfile

import (
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

func TestWriteReadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if err := Write(dir); err != nil {
		t.Fatalf("Write: %v", err)
	}
	b, err := os.ReadFile(Path(dir))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := string(b); got != strconv.Itoa(os.Getpid())+"\n" {
		t.Errorf("file contains %q, want this process's pid", got)
	}

	// The pid is this test process, which runs its own executable, so it
	// reads as running.
	pid, running := Read(dir)
	if pid != os.Getpid() {
		t.Errorf("Read pid = %d, want %d", pid, os.Getpid())
	}
	if !running {
		t.Error("Read: this process, running its own executable, is not running")
	}
}

// A pid file left behind by a kill -9 must not read as a running gateway.
// Without this, `agency status` would report the memory of whatever unrelated
// process later inherited the number.
func TestReadRejectsADeadProcess(t *testing.T) {
	dir := t.TempDir()
	mkInternal(t, dir)
	// A pid that cannot be live: the kernel's maximum plus one.
	if err := os.WriteFile(Path(dir), []byte("4194305\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, running := Read(dir); running {
		t.Error("a dead pid reported as running")
	}
}

func TestReadHandlesMissingAndJunk(t *testing.T) {
	dir := t.TempDir()
	mkInternal(t, dir)
	if pid, running := Read(dir); pid != 0 || running {
		t.Errorf("missing file: pid=%d running=%v, want 0/false", pid, running)
	}
	for _, junk := range []string{"", "  ", "not-a-number", "-1", "0"} {
		if err := os.WriteFile(Path(dir), []byte(junk), 0o644); err != nil {
			t.Fatalf("write %q: %v", junk, err)
		}
		if pid, running := Read(dir); pid != 0 || running {
			t.Errorf("junk %q: pid=%d running=%v, want 0/false", junk, pid, running)
		}
	}
	if pid, running := Read(""); pid != 0 || running {
		t.Errorf("empty dataDir: pid=%d running=%v, want 0/false", pid, running)
	}
}

func TestRemove(t *testing.T) {
	dir := t.TempDir()
	if err := Write(dir); err != nil {
		t.Fatalf("Write: %v", err)
	}
	Remove(dir)
	if _, err := os.Stat(Path(dir)); !os.IsNotExist(err) {
		t.Errorf("file still present after Remove: %v", err)
	}
	Remove(dir) // already gone: not an error
	Remove("")  // no data dir: not a panic
}

func TestWriteCreatesTheDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "does", "not", "exist")
	if err := Write(dir); err != nil {
		t.Fatalf("Write into a missing directory: %v", err)
	}
	if _, err := os.Stat(Path(dir)); err != nil {
		t.Errorf("pid file not created: %v", err)
	}
}

// RSS is read from VmRSS (from ps where there is no /proc), which is the same
// figure ps reports — not VmSize,
// which for a Go process counts over a gigabyte of reserved address space.
func TestRSSBytesIsResidentNotVirtual(t *testing.T) {
	rss, ok := RSSBytes(os.Getpid())
	if !ok {
		t.Fatal("no resident set size for this process")
	}
	if rss <= 0 {
		t.Fatalf("RSS = %d, want a positive size", rss)
	}
	// A Go test binary is megabytes resident, never gigabytes. A gigabyte-scale
	// answer would mean VmSize had been read by mistake.
	if rss > 2<<30 {
		t.Errorf("RSS = %d bytes (>2 GB) — that looks like VmSize, not VmRSS", rss)
	}
	if _, ok := RSSBytes(4194305); ok {
		t.Error("RSSBytes reported a size for a pid that cannot exist")
	}
}

// mkInternal creates the data directory's internal/, where the PID file lives.
func mkInternal(t *testing.T, dataDir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(Path(dataDir)), 0o700); err != nil {
		t.Fatal(err)
	}
}

// RequestReload asks only a running process that has said it takes the
// request: SIGHUP ends one that does not handle it.
func TestRequestReload(t *testing.T) {
	if running, signalled := RequestReload(t.TempDir()); running || signalled {
		t.Errorf("no PID file: running=%v signalled=%v", running, signalled)
	}
	if running, signalled := RequestReload(""); running || signalled {
		t.Errorf("no data directory: running=%v signalled=%v", running, signalled)
	}

	// Running, written by Write alone: not asked.
	dir := t.TempDir()
	if err := Write(dir); err != nil {
		t.Fatal(err)
	}
	if running, signalled := RequestReload(dir); !running || signalled {
		t.Errorf("unmarked: running=%v signalled=%v, want true/false", running, signalled)
	}

	// Marked: this process gets SIGHUP.
	got := make(chan os.Signal, 1)
	signal.Notify(got, syscall.SIGHUP)
	t.Cleanup(func() { signal.Stop(got) })
	if err := MarkReloadable(dir); err != nil {
		t.Fatal(err)
	}
	if pid, running := Read(dir); pid != os.Getpid() || !running {
		t.Errorf("Read of a marked file: pid=%d running=%v", pid, running)
	}
	if running, signalled := RequestReload(dir); !running || !signalled {
		t.Fatalf("marked: running=%v signalled=%v, want true/true", running, signalled)
	}
	select {
	case <-got:
	case <-time.After(10 * time.Second):
		t.Fatal("SIGHUP did not arrive")
	}

	if err := MarkReloadable(""); err == nil {
		t.Error("MarkReloadable without a data directory succeeded")
	}
}
