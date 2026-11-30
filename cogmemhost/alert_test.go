/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package cogmemhost

import (
	"os"
	"testing"

	"github.com/tenebris-tech/alerter"
	"go.bison9.com/agent/cogmem/store"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/internal/testalerts"
)

// TestMigrate_AlertsOnFailure: a memory store that cannot be opened (its
// database path is a directory) raises one high alert keyed by the agent.
func TestMigrate_AlertsOnFailure(t *testing.T) {
	rec := testalerts.Install(t)
	ws := t.TempDir()
	if err := os.MkdirAll(store.DBPath(Dir(ws)), 0o755); err != nil {
		t.Fatal(err)
	}
	Migrate("alice", ws, config.Modes{Dir: 0o700, File: 0o600})
	got := rec.Alerts()
	if len(got) != 1 || got[0].Priority != alerter.Normal || got[0].EventID != "cogmem:alice" ||
		got[0].Title != "Cognitive memory migration failed" {
		t.Fatalf("got %+v", got)
	}
}
