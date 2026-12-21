/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Package report builds the configuration report describing what an Agency
// instance is able to do — its listeners, credentials, agents and their folder
// access, external services and scheduled activity — from the loaded config
// and a few facts about the running process, and renders it as PDF or plain
// text. It is an inventory rather than a severity rating, and it never
// contains a secret value: keys, tokens, passwords and header or env values
// are reported only as set/not set, by name, or by count.
package report

import (
	"time"

	mcpfusion "go.bison9.com/mcpfusion/fusion"

	"go.bison9.com/agency/internal/fusiontemplates"
	"go.bison9.com/agency/internal/mcpreg"
)

// Environment carries facts about the running process that the config cannot
// supply. The caller fills it; this package never reads the environment.
type Environment struct {
	ConfigPath string
	DataDir    string
	Executable string
	Hostname   string
	User       string // e.g. "admin"
	Group      string // e.g. "admin"
	OS, Arch   string
	GoVersion  string
	Version    string // app.Version(), e.g. "0.6.0+99d4f1b8"
	Commit     string
	BuildTime  string
	Now        time.Time
	// ForwardedPeer and ForwardedSeen are the loopback peer and time of the
	// last request the WebUI listener received with forwarding headers from a
	// peer gateway.trusted_proxies does not list; ForwardedPeer is "" when
	// there was none.
	ForwardedPeer string
	ForwardedSeen time.Time
	// EncryptedMatrixRooms names the Matrix rooms seen since Agency started to
	// be end-to-end encrypted, which it can't read; empty when there were none.
	EncryptedMatrixRooms []string
	// CLIRegistrations is whether the tool server is registered in each CLI
	// an enabled model runs on (internal/mcpreg); a CLI missing here is
	// reported as not checked.
	CLIRegistrations []mcpreg.Status
	// HomeDir is the running process's home directory ($HOME), the one the
	// CLIs it starts see; "" when unknown.
	HomeDir string
	// FusionUpdate is what this start did to the configs in the Fusion
	// folder named like a shipped template (layout.FusionUpdate).
	FusionUpdate fusiontemplates.ConfigUpdate
	// FusionWarnings are the warnings MCPFusion gave while loading the
	// configs in the Fusion folder at start (fusion.ConfigWarnings): rules
	// it ignores, each naming its file, tool and parameter.
	FusionWarnings []mcpfusion.ConfigWarning
}

// Report is the collected report: identity, then one Section per area.
type Report struct {
	Product     string // "Agency"
	TagLine     string
	Version     string
	GeneratedAt time.Time
	Sections    []Section
}

// Section is one area of the report: a title, short notes, tables, and at
// most one level of subsections (for example one per agent).
type Section struct {
	Title       string
	Notes       []string // short paragraphs shown under the title
	Tables      []Table
	Subsections []Section // one level is enough (e.g. one per agent)
}

// Table is a captioned grid. Highlight lists row indexes to emphasise (shaded
// in the PDF, marked in the text rendering).
type Table struct {
	Caption   string
	Columns   []string
	Rows      [][]string
	Highlight []int // row indexes to emphasise (shaded in the PDF)
}
