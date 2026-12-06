/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package report

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.bison9.com/agent/modelspec"

	"go.bison9.com/agency/app"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/internal/perms"
	"go.bison9.com/agency/msgtoken"
)

// TestAssessment_BypassCLIRestrictions: one unmarked awareness row per CLI
// provider with bypass_restrictions on, none for the others.
func TestAssessment_BypassCLIRestrictions(t *testing.T) {
	cfg, env := fixtureConfig(t)
	s := collectAssessment(t.Context(), cfg, env)
	r := assessmentRow(t, s, "Allow CLI to bypass restrictions (Claude CLI)")
	if r[0] != "" {
		t.Errorf("mark = %q, want blank: awareness, not an action", r[0])
	}
	contains(t, r[2], "Allow CLI to bypass restrictions is on for Claude CLI", "row status")
	contains(t, r[2], "outside "+app.ShortName()+"'s workspace and shell controls", "row status")
	// A CLI with bypass off gets its own awareness row: its tool calls depend
	// on the CLI's permission settings.
	off := assessmentRow(t, s, "CLI bypass not allowed (Codex CLI)")
	if off[0] != "" {
		t.Errorf("mark = %q, want blank: awareness, not an action", off[0])
	}
	contains(t, off[2], "depends on the CLI's own permission settings", "row status")

	cfg.Providers[1].BypassRestrictions = false
	s = collectAssessment(t.Context(), cfg, env)
	for _, row := range s.Tables[0].Rows {
		if row[1] == "Allow CLI to bypass restrictions (Claude CLI)" {
			t.Errorf("on-row present with every bypass off: %v", row)
		}
	}
	assessmentRow(t, s, "CLI bypass not allowed (Claude CLI)")
}

// TestAssessment_FusionNoService: an agent with Fusion on and nothing in
// mcp_tools has no Fusion tools; that is marked for action. Listing a service
// clears it, as does Fusion off.
func TestAssessment_FusionNoService(t *testing.T) {
	cfg, env := fixtureConfig(t)
	cfg.Agents.List[1].Fusion = true // bob: no mcp_tools
	s := collectAssessment(t.Context(), cfg, env)
	r := assessmentRow(t, s, "Fusion on with no service (bob)")
	if r[0] == "" {
		t.Error("expected an action mark")
	}
	contains(t, r[2], "no Fusion tools", "row status")
	for _, row := range s.Tables[0].Rows {
		if strings.HasPrefix(row[1], "Fusion on with no service (alice)") {
			t.Errorf("alice lists services (%v) and Fusion is off; row = %v", cfg.Agents.List[0].MCPTools, row)
		}
	}

	cfg.Agents.List[1].MCPTools = []string{"wxca"}
	s = collectAssessment(t.Context(), cfg, env)
	for _, row := range s.Tables[0].Rows {
		if strings.HasPrefix(row[1], "Fusion on with no service") {
			t.Errorf("row present with a service listed: %v", row)
		}
	}
}

// assessmentRow finds the row for an item; the first column is the action mark.
func assessmentRow(t *testing.T, s Section, item string) []string {
	t.Helper()
	for _, r := range s.Tables[0].Rows {
		if r[1] == item {
			return r
		}
	}
	t.Fatalf("assessment row %q not found", item)
	return nil
}

// TestAssessment_ListenerRows: one row per listener, in order, in plain
// words. The fixture is the default install: HTTP on localhost, HTTPS on the
// network with a self-signed certificate, the device listener on the
// network. Only the unencrypted device listener earns a mark.
func TestAssessment_ListenerRows(t *testing.T) {
	cfg, env := fixtureConfig(t)
	s := collectAssessment(t.Context(), cfg, env)
	want := [][]string{
		{"", "WebUI/API HTTP", "Enabled for localhost."},
		{"", "WebUI/API HTTPS", "Enabled for network access, self-signed certificate; allowed networks: 192.168.1.0/24."},
		{"*", "Device HTTP", "Enabled for network access (unencrypted); allowed from any address."},
		{"", "Device HTTPS", "Disabled."},
		{"", "MCP host (local tools)", "Enabled for localhost."},
	}
	rows := s.Tables[0].Rows
	if len(rows) < len(want) {
		t.Fatalf("only %d rows", len(rows))
	}
	for i, w := range want {
		if strings.Join(rows[i], " | ") != strings.Join(w, " | ") {
			t.Errorf("row %d = %q\nwant   %q", i, rows[i], w)
		}
	}
	// No listener row names the process "gateway", mentions a proxy, the
	// tls command or a wildcard address: those are for the Network section.
	for _, r := range rows[:len(want)] {
		for _, banned := range []string{"gateway ", "proxy", "agency tls", "0.0.0.0", "18443"} {
			if strings.Contains(r[2], banned) {
				t.Errorf("row %q mentions %q: %q", r[1], banned, r[2])
			}
		}
	}

	// Plain HTTP on the network is marked, HTTPS still on is not.
	cfg.Gateway.Host = "0.0.0.0"
	s = collectAssessment(t.Context(), cfg, env)
	r := assessmentRow(t, s, "WebUI/API HTTP")
	if r[0] != "*" || r[2] != "Enabled for network access (unencrypted); allowed networks: 192.168.1.0/24." {
		t.Errorf("network HTTP row = %q", r)
	}
	if r = assessmentRow(t, s, "WebUI/API HTTPS"); r[0] != "" {
		t.Errorf("HTTPS row marked while on: %q", r)
	}

	// HTTPS off while HTTP is on the network: both marked.
	cfg.Gateway.TLS.Mode = config.TLSModeOff
	s = collectAssessment(t.Context(), cfg, env)
	if r = assessmentRow(t, s, "WebUI/API HTTPS"); r[0] != "*" || !strings.HasPrefix(r[2], "Disabled") {
		t.Errorf("HTTPS off with network HTTP = %q, want marked Disabled", r)
	}

	// HTTPS off, HTTP on localhost: nothing reachable, nothing marked.
	cfg.Gateway.Host = "127.0.0.1"
	s = collectAssessment(t.Context(), cfg, env)
	if r = assessmentRow(t, s, "WebUI/API HTTPS"); r[0] != "" || r[2] != "Disabled." {
		t.Errorf("HTTPS off, HTTP local = %q", r)
	}

	// HTTPS on localhost only; any-address allowlists; device on loopback;
	// MCP host off.
	cfg.Gateway.TLS.Mode = config.TLSModeLocalhost
	cfg.Gateway.AllowedCIDRs = []string{"*"}
	cfg.Channels.Device.Host = "127.0.0.1"
	cfg.MCPHost.Enabled, cfg.MCPHost.AutoEnable = false, false
	s = collectAssessment(t.Context(), cfg, env)
	for item, status := range map[string]string{
		"WebUI/API HTTPS":        "Enabled for localhost, self-signed certificate.",
		"Device HTTP":            "Enabled for localhost.",
		"MCP host (local tools)": "Disabled.",
	} {
		if r = assessmentRow(t, s, item); r[0] != "" || r[2] != status {
			t.Errorf("%s = %q, want %q", item, r, status)
		}
	}
	cfg.Gateway.TLS.Mode = config.TLSModeAll
	s = collectAssessment(t.Context(), cfg, env)
	if r = assessmentRow(t, s, "WebUI/API HTTPS"); !strings.HasSuffix(r[2], "; allowed from any address.") {
		t.Errorf("any-address HTTPS = %q", r)
	}
	cfg.Channels.Device.Enabled = false
	s = collectAssessment(t.Context(), cfg, env)
	if r = assessmentRow(t, s, "Device HTTP"); r[2] != "Disabled." {
		t.Errorf("device off = %q", r)
	}
}

// TestAssessment_Marks: each remaining row marks exactly the condition it
// describes.
func TestAssessment_Marks(t *testing.T) {
	cfg, env := fixtureConfig(t)
	cfg.Logging.DumpRefusals = false
	s := collectAssessment(t.Context(), cfg, env)
	if r := assessmentRow(t, s, "File confinement"); r[0] != "" || !strings.Contains(r[2], "confined") {
		t.Errorf("confined file row = %v", r)
	}
	if r := assessmentRow(t, s, "Shell access"); r[0] != "" {
		t.Errorf("shell row with deny patterns on should not be marked: %v", r)
	}
	if r := assessmentRow(t, s, "Channels accepting any sender"); r[0] != "*" || !strings.Contains(r[2], "telegram-bob") {
		t.Errorf("any-sender row = %v", r)
	}
	if r := assessmentRow(t, s, "Message content in logs"); r[0] != "" {
		t.Errorf("logging row = %v", r)
	}
	if r := assessmentRow(t, s, "MCP servers running local programs"); r[0] != "" || !strings.Contains(r[2], "local (npx)") {
		t.Errorf("mcp stdio row = %v", r)
	}

	cfg.Agents.Defaults.RestrictToWorkspace = false
	cfg.Tools.Exec.EnableDenyPatterns = false
	cfg.Logging.LogMessageContent = true
	s = collectAssessment(t.Context(), cfg, env)
	if r := assessmentRow(t, s, "File confinement"); r[0] != "*" || !strings.Contains(r[2], "anything user admin can access") {
		t.Errorf("unconfined file row = %v", r)
	}
	if r := assessmentRow(t, s, "Shell access"); r[0] != "*" || !strings.Contains(r[2], "deny patterns off") {
		t.Errorf("shell row = %v", r)
	}

	if r := assessmentRow(t, s, "Message content in logs"); r[0] != "*" || !strings.Contains(r[2], "log_message_content") {
		t.Errorf("logging row = %v", r)
	}
}

// TestAssessment_DataDirPermissions: a AGENCY_HOME at its configured modes is
// unmarked and the row lists every area's modes; a path more open than its
// mode marks the row, counts, and names the first one with its mode and the
// configured one; a path tighter than its mode is not reported.
func TestAssessment_DataDirPermissions(t *testing.T) {
	cfg, env := fixtureConfig(t)
	// t.TempDir and the fixture's files follow the umask; the gateway would
	// have set every folder 0700 and every file 0600.
	if err := filepath.WalkDir(env.DataDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&fs.ModeSymlink != 0 {
			return err
		}
		if d.IsDir() {
			return os.Chmod(p, 0o700)
		}
		return os.Chmod(p, 0o600)
	}); err != nil {
		t.Fatal(err)
	}
	all := "root 0700/0600; secrets 0700/0600; bin 0700/0700; default 0700/0600; logs 0700/0600; " +
		"agents 0700/0600; media 0700/0600; common 0700/0600; backup 0700/0600"
	s := collectAssessment(t.Context(), cfg, env)
	if r := assessmentRow(t, s, "Data directory permissions"); r[0] != "" || r[2] != "Matches the configured modes ("+all+")." {
		t.Errorf("matching permissions row = %v", r)
	}

	loosePath := filepath.Join(env.DataDir, "internal", "tokens.json")
	if err := os.MkdirAll(filepath.Dir(loosePath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(loosePath, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(loosePath, 0o644); err != nil {
		t.Fatal(err)
	}
	s = collectAssessment(t.Context(), cfg, env)
	r := assessmentRow(t, s, "Data directory permissions")
	if r[0] != "*" {
		t.Errorf("loose permissions mark = %q, want *", r[0])
	}
	contains(t, r[2], "1 path under AGENCY_HOME is more open than the configured modes (first: "+loosePath+" 0644, configured 0600)", "loose status")

	// A loose data directory counts too, and comes first.
	if err := os.Chmod(env.DataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	s = collectAssessment(t.Context(), cfg, env)
	r = assessmentRow(t, s, "Data directory permissions")
	contains(t, r[2], "2 paths under AGENCY_HOME are more open than the configured modes (first: "+env.DataDir+" 0755, configured 0700)", "loose dir status")

	// Tighter than configured is not reported.
	if err := os.Chmod(env.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(loosePath, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Security.Permissions.Root.DirMode = "0750"
	s = collectAssessment(t.Context(), cfg, env)
	if r = assessmentRow(t, s, "Data directory permissions"); r[0] != "" {
		t.Errorf("tighter data dir marked: %v", r)
	}
}

// TestAssessment_OtherAccess: no row while every mode keeps other users out;
// a marked row naming each key and mode once one lets them in. Group access
// alone is not marked.
func TestAssessment_OtherAccess(t *testing.T) {
	cfg, env := fixtureConfig(t)
	cfg.Security.Permissions.Logs = config.AreaPermissions{DirMode: "0750", FileMode: "0640"}
	s := collectAssessment(t.Context(), cfg, env)
	for _, row := range s.Tables[0].Rows {
		if row[1] == "Access for other users" {
			t.Fatalf("other-access row with group-only modes: %v", row)
		}
	}
	cfg.Security.Permissions.Logs = config.AreaPermissions{DirMode: "0755", FileMode: "0644"}
	s = collectAssessment(t.Context(), cfg, env)
	r := assessmentRow(t, s, "Access for other users")
	if r[0] != "*" {
		t.Errorf("other-access mark = %q, want *", r[0])
	}
	want := "Other users of this machine get access: security.permissions.logs.dir_mode is 0755, security.permissions.logs.file_mode is 0644."
	if r[2] != want {
		t.Errorf("other-access status = %q, want %q", r[2], want)
	}
}

// TestPermsStatus_TruncatedAndError: a truncated walk keeps its findings and
// says it stopped; any other error is reported as such.
func TestPermsStatus_TruncatedAndError(t *testing.T) {
	got := permsStatus(nil, perms.ErrTruncated, "root 0700/0600")
	contains(t, got, "Matches the configured modes (root 0700/0600).", "truncated, no findings")
	contains(t, got, "The check was truncated at the entry cap", "truncated note")

	got = permsStatus([]perms.Finding{{Path: "/x/tokens.json", Mode: 0o644, Want: 0o600}}, perms.ErrTruncated, "")
	contains(t, got, "1 path under AGENCY_HOME is more open than the configured modes (first: /x/tokens.json 0644, configured 0600)", "truncated with findings")
	contains(t, got, "truncated at the entry cap", "truncated note with findings")

	got = permsStatus(nil, errors.New("boom"), "")
	if got != "Permission check failed: boom." {
		t.Errorf("error status = %q", got)
	}
}

// TestAssessment_DeviceAutoApprove: present only while the device channel is
// enabled; marked only when pairing skips approval.
func TestAssessment_DeviceAutoApprove(t *testing.T) {
	cfg, env := fixtureConfig(t)
	s := collectAssessment(t.Context(), cfg, env)
	if r := assessmentRow(t, s, "Device auto-approve"); r[0] != "" || r[2] != "Devices need approval." {
		t.Errorf("approval-required row = %v", r)
	}

	cfg.Channels.Device.AutoApprove = true
	s = collectAssessment(t.Context(), cfg, env)
	r := assessmentRow(t, s, "Device auto-approve")
	if r[0] != "*" {
		t.Errorf("auto-approve mark = %q, want *", r[0])
	}
	if r[2] != "New devices are paired without approval; any client with the shared token joins." {
		t.Errorf("auto-approve status = %q", r[2])
	}

	cfg.Channels.Device.Enabled = false
	s = collectAssessment(t.Context(), cfg, env)
	for _, row := range s.Tables[0].Rows {
		if row[1] == "Device auto-approve" {
			t.Errorf("row present with the device channel disabled: %v", row)
		}
	}
}

// TestAssessment_FileConfinementVsShell: one unmarked row per confined agent
// that can call shell_exec; none for an agent that denies it, none when
// restrict_to_workspace is off (the File confinement row covers that).
func TestAssessment_FileConfinementVsShell(t *testing.T) {
	cfg, env := fixtureConfig(t)
	cfg.Agents.List[0].Tools = []string{"*", "shell_exec"}
	s := collectAssessment(t.Context(), cfg, env)
	for _, id := range []string{"alice", "bob"} {
		r := assessmentRow(t, s, "File confinement vs shell ("+id+")")
		if r[0] != "" {
			t.Errorf("%s mark = %q, want blank: awareness, not an action", id, r[0])
		}
		if r[2] != "File tools are confined to the workspace and allowed folders for "+id+", but shell_exec is available and is not confined." {
			t.Errorf("%s status = %q", id, r[2])
		}
	}

	cfg.Agents.List[1].DenyTools = []string{"shell_exec"}
	s = collectAssessment(t.Context(), cfg, env)
	assessmentRow(t, s, "File confinement vs shell (alice)")
	for _, row := range s.Tables[0].Rows {
		if row[1] == "File confinement vs shell (bob)" {
			t.Errorf("row present for an agent whose deny_tools removes shell_exec: %v", row)
		}
	}

	cfg.Agents.Defaults.RestrictToWorkspace = false
	s = collectAssessment(t.Context(), cfg, env)
	for _, row := range s.Tables[0].Rows {
		if strings.HasPrefix(row[1], "File confinement vs shell") {
			t.Errorf("row present with restrict_to_workspace off: %v", row)
		}
	}
}

// TestAssessment_Certificate: the HTTPS row names the certificate — a
// self-signed one never earns a mark or a warning; a user-supplied one is
// dated, and earns a marked expiry row only within 14 days of expiry;
// nothing when HTTPS is off.
func TestAssessment_Certificate(t *testing.T) {
	cfg, env := fixtureConfig(t)
	s := collectAssessment(t.Context(), cfg, env)
	r := assessmentRow(t, s, "WebUI/API HTTPS")
	if r[0] != "" || !strings.Contains(r[2], ", self-signed certificate;") {
		t.Errorf("self-signed HTTPS row = %q", r)
	}
	for _, row := range s.Tables[0].Rows {
		if row[1] == "TLS certificate expiry" {
			t.Errorf("expiry row for a self-signed certificate: %v", row)
		}
	}

	// User-supplied, far from expiry: dated in the HTTPS row, no expiry row.
	userCert := filepath.Join(env.DataDir, "user.crt")
	writeTestCert(t, userCert, env.Now.Add(100*24*time.Hour))
	cfg.Gateway.TLS = config.TLSConfig{CertFile: userCert, KeyFile: filepath.Join(env.DataDir, "user.key")}
	s = collectAssessment(t.Context(), cfg, env)
	if r = assessmentRow(t, s, "WebUI/API HTTPS"); r[2] != "Enabled for network access, user-provided certificate (expires 2026-12-30); allowed networks: 192.168.1.0/24." {
		t.Errorf("user certificate HTTPS row = %q", r[2])
	}
	for _, row := range s.Tables[0].Rows {
		if row[1] == "TLS certificate expiry" {
			t.Errorf("expiry row for a valid user certificate: %v", row)
		}
	}

	// Within 14 days: marked, dated, counted.
	writeTestCert(t, userCert, env.Now.Add(10*24*time.Hour))
	s = collectAssessment(t.Context(), cfg, env)
	r = assessmentRow(t, s, "TLS certificate expiry")
	if r[0] != "*" {
		t.Errorf("expiry mark = %q, want *", r[0])
	}
	if r[2] != "TLS certificate expires on 2026-10-01 (10 days)." {
		t.Errorf("expiry status = %q", r[2])
	}

	// Already expired: still marked, says so, and the HTTPS row too.
	writeTestCert(t, userCert, env.Now.Add(-2*24*time.Hour))
	s = collectAssessment(t.Context(), cfg, env)
	r = assessmentRow(t, s, "TLS certificate expiry")
	if r[0] != "*" || r[2] != "TLS certificate expired on 2026-09-19 (2 days ago)." {
		t.Errorf("expired row = %v", r)
	}
	contains(t, assessmentRow(t, s, "WebUI/API HTTPS")[2], "user-provided certificate (expired 2026-09-19)", "expired HTTPS row")

	// HTTPS off: no certificate rows.
	cfg.Gateway.TLS.Mode = config.TLSModeOff
	s = collectAssessment(t.Context(), cfg, env)
	for _, row := range s.Tables[0].Rows {
		if row[1] == "TLS certificate expiry" {
			t.Errorf("certificate row with HTTPS off: %v", row)
		}
	}
}

// TestAssessment_AuditLog: missing on a running gateway is marked; present is
// named with its retention.
func TestAssessment_AuditLog(t *testing.T) {
	cfg, env := fixtureConfig(t)
	auditPath := filepath.Join(env.DataDir, "internal", "audit.db")
	s := collectAssessment(t.Context(), cfg, env)
	r := assessmentRow(t, s, "Audit log")
	if r[0] != "*" {
		t.Errorf("missing audit mark = %q, want *", r[0])
	}
	if r[2] != "Audit log not initialised: "+auditPath+" is missing; "+app.ShortName()+" creates it at start." {
		t.Errorf("missing audit status = %q", r[2])
	}

	if err := os.MkdirAll(filepath.Dir(auditPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auditPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s = collectAssessment(t.Context(), cfg, env)
	r = assessmentRow(t, s, "Audit log")
	if r[0] != "" || r[2] != "Audit log at "+auditPath+" (90-day retention)." {
		t.Errorf("present audit row = %v", r)
	}
}

// TestAssessment_ShellDelegation: the Shell access row names the agents whose
// subagents.allow_agents reaches an agent with shell_exec, and points to the
// CLI bypass setting, which gives a CLI model its own shell, only when a CLI
// provider has it on.
func TestAssessment_ShellDelegation(t *testing.T) {
	cfg, env := fixtureConfig(t)
	cfg.Agents.List[0].Tools = []string{"file_read"} // Alice has no shell_exec
	r := assessmentRow(t, collectAssessment(t.Context(), cfg, env), "Shell access")
	if !strings.Contains(r[2], "Shell commands allowed: Bob;") || strings.Contains(r[2], "allow_agents") {
		t.Errorf("no delegation: shell row = %v", r)
	}
	if !strings.Contains(r[2], "Allow CLI to bypass restrictions") {
		t.Errorf("bypass on: shell row does not name the CLI bypass setting: %v", r)
	}

	for _, allow := range [][]string{{"bob"}, {"*"}} {
		cfg.Agents.List[0].Subagents = &config.SubagentsConfig{AllowAgents: allow}
		r = assessmentRow(t, collectAssessment(t.Context(), cfg, env), "Shell access")
		if !strings.Contains(r[2], "also via allow_agents: Alice;") {
			t.Errorf("allow_agents %v: shell row = %v", allow, r)
		}
	}

	for i := range cfg.Providers {
		cfg.Providers[i].BypassRestrictions = false
	}
	r = assessmentRow(t, collectAssessment(t.Context(), cfg, env), "Shell access")
	if strings.Contains(r[2], "bypass") {
		t.Errorf("bypass off: shell row mentions the CLI bypass setting: %v", r)
	}
}

// TestAssessment_ShellExplicitOnly: the Shell access row lists only the agents
// whose tools name shell_exec (its shell_exec box); a "*" list does not
// count, and deny_tools removes an agent.
func TestAssessment_ShellExplicitOnly(t *testing.T) {
	cfg, env := fixtureConfig(t)
	// alice has no tools key (the "*" default), bob names shell_exec.
	r := assessmentRow(t, collectAssessment(t.Context(), cfg, env), "Shell access")
	if !strings.Contains(r[2], "Shell commands allowed: Bob;") {
		t.Errorf("default: shell row = %v", r)
	}

	cfg.Agents.List[0].Tools = []string{"*"}
	r = assessmentRow(t, collectAssessment(t.Context(), cfg, env), "Shell access")
	if !strings.Contains(r[2], "Shell commands allowed: Bob;") {
		t.Errorf(`alice with "*": shell row = %v`, r)
	}

	cfg.Agents.List[0].Tools = []string{"*", "shell_exec"}
	r = assessmentRow(t, collectAssessment(t.Context(), cfg, env), "Shell access")
	if !strings.Contains(r[2], "Shell commands allowed: Alice, Bob;") {
		t.Errorf("alice names shell_exec: shell row = %v", r)
	}

	cfg.Agents.List[0].DenyTools = []string{"shell_exec"}
	cfg.Agents.List[1].DenyTools = []string{"shell_exec"}
	r = assessmentRow(t, collectAssessment(t.Context(), cfg, env), "Shell access")
	// One sentence: the CLI note follows after a semicolon.
	if r[2] != "No enabled agent is allowed shell commands; CLI models with Allow CLI to bypass restrictions have their own shell." {
		t.Errorf("both denied: shell row = %v", r)
	}
}

// TestAssessment_IgnoredAllowedFolder: an allowed folder the file tools skip
// gets an action row naming the agent and the folder; a usable one gets none.
func TestAssessment_IgnoredAllowedFolder(t *testing.T) {
	cfg, env := fixtureConfig(t)
	cfg.Agents.List[0].AllowedFolders = []config.AllowedFolderConfig{{Path: t.TempDir()}}
	for _, row := range collectAssessment(t.Context(), cfg, env).Tables[0].Rows {
		if strings.HasPrefix(row[1], "Allowed folder (") {
			t.Errorf("row present for a usable folder: %v", row)
		}
	}
	missing := filepath.Join(t.TempDir(), "missing")
	cfg.Agents.List[0].AllowedFolders = append(cfg.Agents.List[0].AllowedFolders, config.AllowedFolderConfig{Path: missing})
	r := assessmentRow(t, collectAssessment(t.Context(), cfg, env), "Allowed folder (Alice)")
	if r[0] == "" || r[2] != `Ignored: folder "`+missing+`" not found.` {
		t.Errorf("row = %v", r)
	}
	cfg.Agents.List[0].AllowedFolders = []config.AllowedFolderConfig{{Path: "notes"}}
	r = assessmentRow(t, collectAssessment(t.Context(), cfg, env), "Allowed folder (Alice)")
	if r[0] == "" || r[2] != `Ignored: "notes" is not an absolute path.` {
		t.Errorf("row = %v", r)
	}
}

// TestAssessment_MissingSharedKnowledge: a shared knowledge base whose folder
// is missing gets an action row naming the agent, the folder and the name,
// only while the agent's knowledge bases are on; an existing folder gets none.
func TestAssessment_MissingSharedKnowledge(t *testing.T) {
	cfg, env := fixtureConfig(t)
	missing := filepath.Join(t.TempDir(), "missing")
	cfg.Agents.List[0].Knowledge = &config.KnowledgeConfig{Shared: []config.SharedKnowledgeConfig{
		{Name: "here", Path: t.TempDir()}, {Name: "gone", Path: missing},
	}}
	hasRow := func() bool {
		for _, row := range collectAssessment(t.Context(), cfg, env).Tables[0].Rows {
			if strings.HasPrefix(row[1], "Shared knowledge base (") {
				return true
			}
		}
		return false
	}
	if hasRow() {
		t.Fatal("row present while knowledge bases are off")
	}
	cfg.Agents.List[0].Knowledge.Enabled = true
	r := assessmentRow(t, collectAssessment(t.Context(), cfg, env), "Shared knowledge base (Alice)")
	if r[0] == "" || r[2] != `Not used: folder "`+missing+`" for "gone" not found.` {
		t.Errorf("row = %v", r)
	}
	cfg.Agents.List[0].Knowledge.Shared = cfg.Agents.List[0].Knowledge.Shared[:1]
	if hasRow() {
		t.Error("row present for an existing folder")
	}
}

// TestAssessment_PersonChatNotSetUp: a human agent whose chat is on a channel
// the configuration does not start is marked for action; a chat on a running
// channel, or on a secmsg daemon that discovers its accounts, is not listed.
func TestAssessment_PersonChatNotSetUp(t *testing.T) {
	cfg, env := fixtureConfig(t)
	cfg.Providers = append(cfg.Providers, modelspec.Provider{Name: "People", Protocol: config.HumanProtocol})
	cfg.Models = append(cfg.Models, modelspec.Model{ModelName: "Bob person", Model: "bob", Provider: "People", Enabled: true})
	cfg.Agents.List[1].Models = []string{"Bob person"}
	const item = "Person's chat (Bob)" // by display name
	hasRow := func() bool {
		for _, row := range collectAssessment(t.Context(), cfg, env).Tables[0].Rows {
			if row[1] == item {
				return true
			}
		}
		return false
	}

	if hasRow() {
		t.Fatal("a chat on a running channel must not be listed")
	}

	// The manager looks channels up by exact name: a binding that differs
	// only in case names no channel.
	cfg.Bindings[0].Match.Channel = "Telegram-Bob"
	r := assessmentRow(t, collectAssessment(t.Context(), cfg, env), item)
	contains(t, r[2], "Channel Telegram-Bob is not set up", "row status")
	cfg.Bindings[0].Match.Channel = "telegram-bob"

	cfg.Channels.Telegram[0].Enabled = false
	r = assessmentRow(t, collectAssessment(t.Context(), cfg, env), item)
	if r[0] == "" {
		t.Error("expected an action mark")
	}
	contains(t, r[2], "Channel telegram-bob is not set up", "row status")

	cfg.Channels.SecMsg = []config.SecMsgConfig{{Enabled: true, Address: "127.0.0.1:1"}}
	cfg.Bindings[0].Match.Channel = "secmsg-bob"
	if hasRow() {
		t.Fatal("a chat on a secmsg daemon that discovers its accounts must not be listed")
	}
	cfg.Bindings[0].Match.Channel = "SecMsg-bob"
	if !hasRow() {
		t.Fatal("a secmsg name that differs in case names no channel")
	}

	cfg.Agents.List[1].Models = nil
	cfg.Bindings[0].Match.Channel = "nowhere"
	if hasRow() {
		t.Fatal("an agent that is not a person must not be listed")
	}
}

// TestAssessment_AgentWithNoTools: an enabled agent with an empty or missing
// tools list gets a row naming it, without an action mark; an agent that lists
// tools, a disabled agent and a human agent get none.
func TestAssessment_AgentWithNoTools(t *testing.T) {
	cfg, env := fixtureConfig(t)
	hasRow := func(item string) bool {
		for _, row := range collectAssessment(t.Context(), cfg, env).Tables[0].Rows {
			if row[1] == item {
				return true
			}
		}
		return false
	}

	// alice has no tools key; bob lists his.
	r := assessmentRow(t, collectAssessment(t.Context(), cfg, env), "No tools (Alice)")
	if r[0] != "" || r[2] != "Alice has no tools." {
		t.Errorf("row = %v", r)
	}
	if hasRow("No tools (Bob)") {
		t.Error("bob lists tools but has a no-tools row")
	}

	cfg.Agents.List[0].Tools = []string{}
	if !hasRow("No tools (Alice)") {
		t.Error("an empty tools list has no row")
	}
	cfg.Agents.List[0].Tools = []string{"file_read_lines"}
	if hasRow("No tools (Alice)") {
		t.Error("an agent listing a tool has a no-tools row")
	}

	off := false
	cfg.Agents.List[1].Tools = nil
	cfg.Agents.List[1].Enabled = &off
	if hasRow("No tools (Bob)") {
		t.Error("a disabled agent is listed")
	}

	cfg.Agents.List[1].Enabled = nil
	cfg.Providers = append(cfg.Providers, modelspec.Provider{Name: "People", Protocol: config.HumanProtocol})
	cfg.Models = append(cfg.Models, modelspec.Model{ModelName: "Bob person", Model: "bob", Provider: "People", Enabled: true})
	cfg.Agents.List[1].Models = []string{"Bob person"}
	if hasRow("No tools (Bob)") {
		t.Error("a human agent is listed")
	}
}

// TestAssessment_UntrustedProxy: a marked row, linked to the trusted-proxies
// field, only when the listener saw a forwarded request from an untrusted
// loopback peer; an external URL alone (a LAN address, say) is not enough, and
// the row goes once loopback is trusted.
func TestAssessment_UntrustedProxy(t *testing.T) {
	cfg, env := fixtureConfig(t)
	cfg.Gateway.ExternalURL = ""
	cfg.Channels.Device.ExternalURL = ""
	cfg.Gateway.TrustedProxies = nil
	noRow := func(why string) {
		t.Helper()
		for _, row := range collectAssessment(t.Context(), cfg, env).Tables[0].Rows {
			if row[1] == itemUntrustedProxy {
				t.Errorf("%s: row present: %v", why, row)
			}
		}
	}
	noRow("nothing seen")
	cfg.Gateway.ExternalURL = "https://192.168.1.5:18443"
	noRow("external URL set, nothing seen")

	env.ForwardedPeer = "127.0.0.1"
	env.ForwardedSeen = time.Date(2026, 10, 10, 14, 3, 0, 0, time.UTC)
	r := assessmentRow(t, collectAssessment(t.Context(), cfg, env), itemUntrustedProxy)
	if r[0] != "*" || r[2] != "Requests arrive through a proxy that is not trusted (last seen 2026-10-10 14:03); network access control and lockout don't apply." {
		t.Errorf("runtime row = %v", r)
	}
	var link string
	for _, a := range Assess(t.Context(), cfg, env).Assessment {
		if a.Item == itemUntrustedProxy {
			link = a.Link
		}
	}
	if link != "/network#trusted-proxies" {
		t.Errorf("link = %q", link)
	}

	cfg.Gateway.TrustedProxies = []string{"127.0.0.1"}
	noRow("loopback trusted")
}

// TestAssessment_BehindProxy: behind a proxy, TLS ends at the proxy, so plain
// HTTP on the WebUI/API and device listeners is not marked and a neutral row
// names the proxy; without one, network HTTP is marked as before.
func TestAssessment_BehindProxy(t *testing.T) {
	cfg, env := fixtureConfig(t)
	cfg.Gateway.Host = "0.0.0.0"
	cfg.Gateway.TLS.Mode = config.TLSModeOff
	cfg.Gateway.TrustedProxies = nil
	cfg.Gateway.ExternalURL = ""
	cfg.Channels.Device.ExternalURL = ""
	cfg.Channels.Device.Host = "0.0.0.0"
	cfg.Channels.Device.Enabled = true
	cfg.Channels.Device.TLS = false

	marked := []string{"WebUI/API HTTP", "WebUI/API HTTPS", "Device HTTP"}
	s := collectAssessment(t.Context(), cfg, env)
	for _, item := range marked {
		if r := assessmentRow(t, s, item); r[0] != "*" {
			t.Errorf("no proxy: %s = %q, want marked", item, r)
		}
	}
	for _, row := range s.Tables[0].Rows {
		if row[1] == itemProxy {
			t.Errorf("proxy row without a proxy: %v", row)
		}
	}

	cfg.Gateway.TrustedProxies = []string{"10.0.0.5"}
	s = collectAssessment(t.Context(), cfg, env)
	for _, item := range marked {
		if r := assessmentRow(t, s, item); r[0] != "" {
			t.Errorf("trusted remote proxy: %s = %q, want unmarked", item, r)
		}
	}
	if r := assessmentRow(t, s, itemProxy); r[0] != "" || r[2] != "Behind a proxy: 10.0.0.5." {
		t.Errorf("proxy row = %q", r)
	}

	// An https external URL Agency does not serve itself is a proxy too.
	cfg.Gateway.TrustedProxies = nil
	cfg.Gateway.ExternalURL = "https://agency.example.com"
	s = collectAssessment(t.Context(), cfg, env)
	if r := assessmentRow(t, s, "WebUI/API HTTP"); r[0] != "" {
		t.Errorf("https external URL: HTTP row = %q, want unmarked", r)
	}
	if r := assessmentRow(t, s, itemProxy); r[2] != "Behind a proxy: https://agency.example.com." {
		t.Errorf("proxy row = %q", r)
	}
}

// TestAssessment_EncryptedMatrixRooms: a marked row naming the encrypted rooms
// the Matrix channel has seen, linked to the manual; none without such rooms
// or with the channel off.
func TestAssessment_EncryptedMatrixRooms(t *testing.T) {
	cfg, env := fixtureConfig(t)
	cfg.Channels.Matrix.Enabled = true
	noRow := func(why string) {
		t.Helper()
		for _, row := range collectAssessment(t.Context(), cfg, env).Tables[0].Rows {
			if row[1] == itemEncryptedMatrix {
				t.Errorf("%s: row present: %v", why, row)
			}
		}
	}
	noRow("nothing seen")

	env.EncryptedMatrixRooms = []string{`"Alice's room" (!alice:example.org)`, "!bob:example.org"}
	r := assessmentRow(t, collectAssessment(t.Context(), cfg, env), itemEncryptedMatrix)
	if r[0] != "*" || r[2] != app.ShortName()+` can't read these encrypted rooms: "Alice's room" (!alice:example.org), !bob:example.org.` {
		t.Errorf("row = %v", r)
	}
	var link string
	for _, a := range Assess(t.Context(), cfg, env).Assessment {
		if a.Item == itemEncryptedMatrix {
			link = a.Link
		}
	}
	if link != "/manual/channels/matrix.html#encryption" {
		t.Errorf("link = %q", link)
	}

	cfg.Channels.Matrix.Enabled = false
	noRow("channel off")
}

// TestAssessment_UntrustedInputWithSensitiveTools: an agent that receives
// untrusted external input (message tokens, open channels, web tools, MCP,
// Fusion, classifiers, watched folders) while holding high-impact capabilities
// (shell_exec, CLI bypass, unconfined writes, msg_send, skill_install,
// cron_schedule, or delegation to a shell agent) earns a marked row on both
// Check Up (linked to /agents) and the full report, and highlights the agent's
// subsection row; isolating untrusted ingestion on a restricted agent clears
// the mark without preventing either configuration.
func TestAssessment_UntrustedInputWithSensitiveTools(t *testing.T) {
	cfg, env := fixtureConfig(t)

	// Issue a named integration token for Bob as well (its secret must never
	// appear in the assessment or report).
	store, err := msgtoken.NewNamedStore(msgtoken.NamedTokenPath(env.DataDir))
	if err != nil {
		t.Fatal(err)
	}
	issued, err := store.Create("bob", "pagerduty")
	if err != nil {
		t.Fatal(err)
	}

	assessed := Assess(t.Context(), cfg, env)
	var bobRow, aliceRow *AssessmentRow
	for i := range assessed.Assessment {
		switch assessed.Assessment[i].Item {
		case "Untrusted input with sensitive tools (Bob)":
			bobRow = &assessed.Assessment[i]
		case "Untrusted input with sensitive tools (Alice)":
			aliceRow = &assessed.Assessment[i]
		}
	}
	if bobRow == nil || !bobRow.Action || bobRow.Link != "/agents" {
		t.Fatalf("Bob row = %+v, want marked with /agents link", bobRow)
	}
	for _, want := range []string{"integration tokens (1)", "open channel telegram-bob", "watched allowed folder", "shell_exec", "CLI bypass (Claude CLI)"} {
		contains(t, bobRow.Status, want, "Bob untrusted exposure status")
	}
	if strings.Contains(bobRow.Status, issued.Token) {
		t.Fatal("integration token value leaked into Check Up status")
	}
	if aliceRow == nil || !aliceRow.Action || aliceRow.Link != "/agents" {
		t.Fatalf("Alice row = %+v, want marked (MCP + default Claude CLI bypass)", aliceRow)
	}
	contains(t, aliceRow.Status, "MCP (fusion)", "Alice untrusted input")
	contains(t, aliceRow.Status, "CLI bypass (Claude CLI)", "Alice capability")

	// Per-agent subsection in the full report also carries and highlights the row.
	agentsSec := collectAgents(t.Context(), cfg, env)
	bobSettings := findTable(t, agentSub(t, agentsSec, "bob"), "Settings")
	idx, expRow := findRow(t, bobSettings, "Untrusted input exposure")
	if !isHighlighted(bobSettings, idx) || !strings.Contains(expRow[1], "shell_exec") {
		t.Errorf("Bob settings exposure row = %v (highlighted=%v)", expRow, isHighlighted(bobSettings, idx))
	}

	// Isolating Alice to an API model ("GPT", no CLI bypass) and read-only tools
	// clears her Check Up mark even while she keeps MCP, Fusion and web_fetch.
	cfg.Agents.List[0].Models = []string{"GPT"}
	cfg.Agents.List[0].Fusion = true
	cfg.Agents.List[0].Tools = []string{"web_fetch", "file_read_lines"}
	cfg.Channels.Telegram[0].AllowFrom = []string{"1001"} // no longer open to *
	for _, row := range collectAssessment(t.Context(), cfg, env).Tables[0].Rows {
		if row[1] == "Untrusted input with sensitive tools (Alice)" {
			t.Errorf("isolated Alice should not be marked: %v", row)
		}
	}
	aliceSettings := findTable(t, agentSub(t, collectAgents(t.Context(), cfg, env), "alice"), "Settings")
	aIdx, aExp := findRow(t, aliceSettings, "Untrusted input exposure")
	if isHighlighted(aliceSettings, aIdx) || !strings.Contains(aExp[1], "no high-impact tools") {
		t.Errorf("isolated Alice settings row = %v (highlighted=%v)", aExp, isHighlighted(aliceSettings, aIdx))
	}

	// Giving Alice agent_spawn with Bob (who has shell_exec) in allow_agents
	// re-marks Alice via shell delegation.
	cfg.Agents.List[0].Tools = []string{"web_fetch", "agent_spawn"}
	cfg.Agents.List[0].Subagents = &config.SubagentsConfig{AllowAgents: []string{"bob"}}
	r := assessmentRow(t, collectAssessment(t.Context(), cfg, env), "Untrusted input with sensitive tools (Alice)")
	if r[0] != "*" || !strings.Contains(r[2], "delegation to shell agent") {
		t.Errorf("shell-delegating Alice row = %v", r)
	}

	// Verify remaining input sources (rotating message tokens, web_search,
	// classifiers) and capabilities (unconfined file writes, msg_send,
	// msg_send_file, skill_install, cron_schedule), plus disabled/person handling.
	cfg.Agents.Defaults.RestrictToWorkspace = false
	cfg.Agents.List[0].Message = &config.MessageConfig{WindowMinutes: 15}
	cfg.Agents.List[0].Classifiers = &config.AgentClassifiersConfig{Enabled: true}
	cfg.Agents.List[0].Subagents = nil
	cfg.Agents.List[0].Tools = []string{"web_search", "file_write", "msg_send", "msg_send_file", "skill_install", "cron_schedule"}
	r = assessmentRow(t, collectAssessment(t.Context(), cfg, env), "Untrusted input with sensitive tools (Alice)")
	for _, want := range []string{
		"rotating message tokens", "web_search", "classifiers",
		"unconfined file writes", "msg_send", "msg_send_file", "skill_install", "cron_schedule",
	} {
		contains(t, r[2], want, "Alice expanded untrusted exposure")
	}

	// Disabled agent gets no Check Up row and is not highlighted in the report.
	off := false
	cfg.Agents.List[0].Enabled = &off
	for _, row := range collectAssessment(t.Context(), cfg, env).Tables[0].Rows {
		if row[1] == "Untrusted input with sensitive tools (Alice)" {
			t.Errorf("disabled Alice should not appear on Check Up: %v", row)
		}
	}
	aliceDisabledSettings := findTable(t, agentSub(t, collectAgents(t.Context(), cfg, env), "alice"), "Settings")
	dIdx, _ := findRow(t, aliceDisabledSettings, "Untrusted input exposure")
	if isHighlighted(aliceDisabledSettings, dIdx) {
		t.Error("disabled Alice exposure row should not be highlighted")
	}

	// Human agent reports n/a (person) and never gets an untrusted-exposure Check Up row.
	cfg.Providers = append(cfg.Providers, modelspec.Provider{Name: "People", Protocol: config.HumanProtocol})
	cfg.Models = append(cfg.Models, modelspec.Model{ModelName: "Bob person", Model: "bob", Provider: "People", Enabled: true})
	cfg.Agents.List[1].Models = []string{"Bob person"}
	for _, row := range collectAssessment(t.Context(), cfg, env).Tables[0].Rows {
		if row[1] == "Untrusted input with sensitive tools (Bob)" {
			t.Errorf("human agent Bob should not appear on Check Up: %v", row)
		}
	}
	bobPersonSettings := findTable(t, agentSub(t, collectAgents(t.Context(), cfg, env), "bob"), "Settings")
	bIdx, bExp := findRow(t, bobPersonSettings, "Untrusted input exposure")
	if isHighlighted(bobPersonSettings, bIdx) || bExp[1] != "n/a (person)" {
		t.Errorf("human agent Bob settings row = %v (highlighted=%v)", bExp, isHighlighted(bobPersonSettings, bIdx))
	}
}

// An allow_from entry written as a username is flagged, by channel; ids,
// "platform:id" entries and Matrix user ids are not.
func TestAssessment_AllowedSendersListedByName(t *testing.T) {
	cfg, env := fixtureConfig(t)
	const item = "Allowed senders listed by name"
	for i := range cfg.Channels.Telegram {
		cfg.Channels.Telegram[i].AllowFrom = config.FlexibleStringSlice{"123456", "telegram:7"}
	}
	cfg.Channels.Discord.Enabled = false
	cfg.Channels.Matrix.Enabled = true
	cfg.Channels.Matrix.AllowFrom = config.FlexibleStringSlice{"@bob:example.org"}
	s := collectAssessment(t.Context(), cfg, env)
	if r := assessmentRow(t, s, item); r[0] != "" || !strings.HasPrefix(r[2], "None") {
		t.Errorf("row with ids only = %v", r)
	}

	cfg.Channels.Discord.Enabled = true
	cfg.Channels.Discord.AllowFrom = config.FlexibleStringSlice{"@alice", "42|bob", "99"}
	s = collectAssessment(t.Context(), cfg, env)
	r := assessmentRow(t, s, item)
	if r[0] != "*" || !strings.Contains(r[2], "discord: @alice, 42|bob.") || strings.Contains(r[2], "99") ||
		strings.Contains(r[2], "example.org") {
		t.Errorf("row with names = %v", r)
	}
}
