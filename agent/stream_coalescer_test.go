/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package agent

import (
	"strings"
	"sync"
	"testing"
)

func TestCoalescerFlushOnSentenceBoundary(t *testing.T) {
	var mu sync.Mutex
	var batches []string
	c := newStreamCoalescer(func(b string) {
		mu.Lock()
		batches = append(batches, b)
		mu.Unlock()
	})

	// Tokens accumulate until a sentence-terminating rune flushes them.
	for _, tok := range []string{"Hel", "lo ", "wor", "ld."} {
		c.Add(tok)
	}
	if len(batches) != 1 || batches[0] != "Hello world." {
		t.Fatalf("expected one batch [Hello world.], got %v", batches)
	}

	// Trailing text with no boundary stays buffered until Flush.
	c.Add("more")
	if len(batches) != 1 {
		t.Fatalf("boundary-less text should not flush yet, got %v", batches)
	}
	c.Flush()
	if len(batches) != 2 || batches[1] != "more" {
		t.Fatalf("Flush should emit remainder [more], got %v", batches)
	}

	// A second Flush with an empty buffer is a no-op.
	c.Flush()
	if len(batches) != 2 {
		t.Fatalf("empty Flush should be a no-op, got %v", batches)
	}
}

func TestCoalescerFlushOnNewline(t *testing.T) {
	var batches []string
	c := newStreamCoalescer(func(b string) { batches = append(batches, b) })
	c.Add("line one\n")
	if len(batches) != 1 || batches[0] != "line one\n" {
		t.Fatalf("newline should trigger a flush, got %v", batches)
	}
}

// TestCoalescerListMarkerNotSplit guards the fix for the R1 pausing between a
// list number and its text: a "." after a digit is a list marker/decimal, not a
// sentence end, so "1." must stay with the item text and flush as one chunk on
// the newline — not as a lone "1." followed by the text.
func TestCoalescerListMarkerNotSplit(t *testing.T) {
	var batches []string
	c := newStreamCoalescer(func(b string) { batches = append(batches, b) })
	// Tokens as a provider would stream them.
	for _, tok := range []string{"1", ".", " Statue", " of", " Liberty", "\n"} {
		c.Add(tok)
	}
	if len(batches) != 1 || batches[0] != "1. Statue of Liberty\n" {
		t.Fatalf("list item should flush as one chunk [1. Statue of Liberty\\n], got %v", batches)
	}
	// A decimal likewise must not split.
	batches = nil
	for _, tok := range []string{"pi is 3", ".", "14 roughly\n"} {
		c.Add(tok)
	}
	if len(batches) != 1 || batches[0] != "pi is 3.14 roughly\n" {
		t.Fatalf("decimal should not split, got %v", batches)
	}
}

// TestCoalescerNoWhitespaceOnlyChunk verifies a lone newline/whitespace never
// flushes as its own (empty-looking) chunk — it stays buffered to prepend the
// next real text.
func TestCoalescerNoWhitespaceOnlyChunk(t *testing.T) {
	var batches []string
	c := newStreamCoalescer(func(b string) { batches = append(batches, b) })
	c.Add("\n")  // whitespace-only: must not flush
	c.Add("   ") // still whitespace-only
	if len(batches) != 0 {
		t.Fatalf("whitespace-only buffer must not flush, got %v", batches)
	}
	c.Add("Hi.") // now there is content
	if len(batches) != 1 || batches[0] != "\n   Hi." {
		t.Fatalf("buffered whitespace should prepend the content, got %v", batches)
	}
}

func TestCoalescerFlushOnLength(t *testing.T) {
	var batches []string
	c := newStreamCoalescer(func(b string) { batches = append(batches, b) })

	// Feed boundary-less tokens past the length threshold.
	tok := "abcde " // 6 runes, no boundary
	total := 0
	for total < streamFlushThreshold+12 {
		c.Add(tok)
		total += len(tok)
	}
	if len(batches) == 0 {
		t.Fatalf("expected a length-triggered flush past %d chars", streamFlushThreshold)
	}
	// Each emitted batch (except a possible remainder after Flush) must be at least
	// the threshold length since only length triggered the flush.
	if got := len(batches[0]); got < streamFlushThreshold {
		t.Fatalf("first batch should be >= %d chars, got %d", streamFlushThreshold, got)
	}
	c.Flush()

	// No content is lost: rejoined batches equal the total fed.
	var joined strings.Builder
	for _, b := range batches {
		joined.WriteString(b)
	}
	if joined.Len() != total {
		t.Fatalf("expected %d total chars across batches, got %d", total, joined.Len())
	}
}

func TestCoalescerEmptyDeltaIgnored(t *testing.T) {
	var calls int
	c := newStreamCoalescer(func(string) { calls++ })
	c.Add("")
	c.Flush()
	if calls != 0 {
		t.Fatalf("empty delta then empty flush should never call sink, got %d calls", calls)
	}
}

// TestCoalescerConcurrentAddFlush exercises thread-safety: many goroutines Add
// while another Flushes. Run with -race. No content may be dropped or duplicated.
func TestCoalescerConcurrentAddFlush(t *testing.T) {
	const goroutines = 8
	const perGoroutine = 500

	var mu sync.Mutex
	var totalRunes int
	c := newStreamCoalescer(func(b string) {
		mu.Lock()
		totalRunes += len(b)
		mu.Unlock()
	})

	var wg sync.WaitGroup
	// Writers: each Adds a fixed-length token repeatedly.
	tok := "xy" // 2 runes, no boundary → exercises length/Flush paths
	for range goroutines {
		wg.Go(func() {
			for range perGoroutine {
				c.Add(tok)
			}
		})
	}
	// Concurrent flusher racing the writers.
	wg.Go(func() {
		for range perGoroutine {
			c.Flush()
		}
	})
	wg.Wait()
	c.Flush() // drain any remainder after all writers finished

	want := goroutines * perGoroutine * len(tok)
	mu.Lock()
	got := totalRunes
	mu.Unlock()
	if got != want {
		t.Fatalf("concurrent Add/Flush lost or duplicated content: want %d runes, got %d", want, got)
	}
}
