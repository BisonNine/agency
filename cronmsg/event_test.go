/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package cronmsg

import (
	"strings"
	"testing"
	"time"
)

// A monitor event must not look like a cron fire.
func TestBuildEvent_IsNotACronWrapper(t *testing.T) {
	at := time.Date(2026, 9, 13, 17, 30, 0, 0, time.UTC)
	got := BuildEvent(at, "A document event arrived.", "documents_event_wait", `{"event":{"id":"e1"}}`)
	for _, want := range []string{
		"continuous monitor at 2026-09-13 17:30:00 UTC:",
		"A document event arrived.",
		"documents_event_wait returned the following:\n{\"event\":{\"id\":\"e1\"}}",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "cron job that fired") {
		t.Fatalf("event envelope reads as a cron fire:\n%s", got)
	}
}

// Two identical events a second apart must not be byte-identical, or the
// store's consecutive-duplicate filter would drop the second.
func TestBuildEvent_RepeatsDifferBySecond(t *testing.T) {
	at := time.Date(2026, 9, 13, 17, 30, 0, 0, time.UTC)
	a := BuildEvent(at, "m", "t", "same")
	b := BuildEvent(at.Add(2*time.Second), "m", "t", "same")
	if a == b {
		t.Fatal("two events two seconds apart rendered identically")
	}
}

func TestBuildEvent_NoticeHasNoResultSection(t *testing.T) {
	got := BuildEvent(time.Now(), "Listener has failed 5 times in a row.", "documents_event_wait", "")
	if strings.Contains(got, "returned the following") {
		t.Fatalf("notice carries a result section:\n%s", got)
	}
}
