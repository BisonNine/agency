/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package report

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.bison9.com/agent/modelspec"

	"go.bison9.com/agency/app"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/internal/audit"
	"go.bison9.com/agency/internal/perms"
	"go.bison9.com/agency/internal/tlscert"
)

// certExpiryWarn is how close to expiry a user-supplied certificate earns an
// action mark; the same horizon as the first tlscert expiry alert.
const certExpiryWarn = 14 * 24 * time.Hour

// actionMark is the first column of the assessment table: "*" where action
// is recommended, blank otherwise, so a reader scans a column rather than
// words.
const actionMark = "*"

// Item names of the per-listener assessment rows, in table order.
const (
	itemWebHTTP     = "WebUI/API HTTP"
	itemWebHTTPS    = "WebUI/API HTTPS"
	itemDeviceHTTP  = "Device HTTP"
	itemDeviceHTTPS = "Device HTTPS"
	itemMCPHost     = "MCP host (local tools)"
)

// itemOtherAccess is the marked row listing every security.permissions mode
// that gives other users of the machine access.
const itemOtherAccess = "Access for other users"

// itemProxy is the neutral row naming the proxies the install is behind.
const itemProxy = "Proxy"

// itemUntrustedProxy is the row for a proxy gateway.trusted_proxies does not
// list; the WebUI links it to the field that fixes it (assessmentLinks).
const itemUntrustedProxy = "Reverse proxy"

// itemEncryptedMatrix is the row naming the Matrix rooms seen to be end-to-end
// encrypted, which Agency can't read; the WebUI links it to the manual's
// encryption section (assessmentLinks).
const itemEncryptedMatrix = "Encrypted Matrix rooms"

// Status phrases of the per-listener rows, written for a reader who does not
// know what a bind address is.
const (
	enabledLocal   = "Enabled for localhost"
	enabledNetwork = "Enabled for network access"
	disabledStatus = "Disabled."
)

// assessRow is one assessment table row before rendering.
type assessRow struct {
	action       bool
	item, status string
}

// listenerRows is one row per listener, in a fixed order: the WebUI/API over
// HTTP and HTTPS, the device listener over HTTP and HTTPS, and the MCP host.
// Only unencrypted network access
// is marked: WebUI/API or Device HTTP open to the network, and
// WebUI/API HTTPS off while its HTTP is, unless the install is behind a
// proxy (Config.BehindProxy), where TLS ends at the proxy and the proxy row
// says so. A self-signed certificate is stated,
// never marked: on a LAN there is usually no alternative. Raw bind addresses
// are left to the Network section.
func listenerRows(cfg *config.Config, now time.Time) []assessRow {
	gw := cfg.Gateway
	webAllow := webAllowPhrase(gw.EffectiveAllowedCIDRs())
	plainIsFinding := len(cfg.BehindProxy()) == 0
	var rows []assessRow

	if gw.HTTPOnNetwork() {
		rows = append(rows, assessRow{
			plainIsFinding, itemWebHTTP,
			enabledNetwork + " (unencrypted)" + webAllow + ".",
		})
	} else {
		rows = append(rows, assessRow{false, itemWebHTTP, enabledLocal + "."})
	}

	switch gw.TLS.EffectiveMode() {
	case config.TLSModeAll:
		rows = append(rows, assessRow{false, itemWebHTTPS, enabledNetwork + certificatePhrase(cfg, now) + webAllow + "."})
	case config.TLSModeLocalhost:
		rows = append(rows, assessRow{false, itemWebHTTPS, enabledLocal + certificatePhrase(cfg, now) + "."})
	default:
		if gw.HTTPOnNetwork() {
			rows = append(rows, assessRow{plainIsFinding, itemWebHTTPS, "Disabled, while HTTP is enabled for network access."})
		} else {
			rows = append(rows, assessRow{false, itemWebHTTPS, disabledStatus})
		}
	}

	// The device listener speaks either plain WebSocket or, with
	// channels.device.tls, TLS on the same port; the other row is Disabled.
	dev := cfg.Channels.Device
	devLocal := isLoopback(orValue(dev.Host, "127.0.0.1"))
	devAllow := deviceAllowPhrase(dev.AllowedCIDRs)
	switch {
	case !dev.Enabled || dev.TLS:
		rows = append(rows, assessRow{false, itemDeviceHTTP, disabledStatus})
	case devLocal:
		rows = append(rows, assessRow{false, itemDeviceHTTP, enabledLocal + "."})
	default:
		rows = append(rows, assessRow{plainIsFinding, itemDeviceHTTP, enabledNetwork + " (unencrypted)" + devAllow + "."})
	}
	switch {
	case !dev.Enabled || !dev.TLS:
		rows = append(rows, assessRow{false, itemDeviceHTTPS, disabledStatus})
	case devLocal:
		rows = append(rows, assessRow{false, itemDeviceHTTPS, enabledLocal + certificatePhrase(cfg, now) + "."})
	default:
		rows = append(rows, assessRow{false, itemDeviceHTTPS, enabledNetwork + certificatePhrase(cfg, now) + devAllow + "."})
	}

	if cfg.MCPHostEffectivelyEnabled() {
		// config.ValidateMCPHostListen refuses anything but loopback.
		rows = append(rows, assessRow{false, itemMCPHost, enabledLocal + "."})
	} else {
		rows = append(rows, assessRow{false, itemMCPHost, disabledStatus})
	}
	return rows
}

// webAllowPhrase is the WebUI/API client allowlist as a trailing clause.
// Empty means no network is allowed, only this machine.
func webAllowPhrase(cidrs []string) string {
	switch {
	case len(cidrs) == 0:
		return "; no networks allowed yet (this machine only)"
	case slices.Contains(cidrs, config.AllowAnyAddress):
		return "; allowed from any address"
	default:
		return "; allowed networks: " + strings.Join(cidrs, ", ")
	}
}

// deviceAllowPhrase is the device listener allowlist as a trailing clause, in
// the shape of webAllowPhrase; empty means any address.
func deviceAllowPhrase(cidrs []string) string {
	if len(cidrs) == 0 || slices.Contains(cidrs, config.AllowAnyAddress) {
		return "; allowed from any address"
	}
	return "; allowed networks: " + strings.Join(cidrs, ", ")
}

// certificatePhrase names the HTTPS certificate as a clause: self-signed, or
// user-provided with its expiry date.
func certificatePhrase(cfg *config.Config, now time.Time) string {
	opts := tlscert.OptionsFromConfig(cfg)
	if opts.Source() == tlscert.SourceSelfSigned {
		return ", self-signed certificate"
	}
	info, err := tlscert.InspectFile(opts)
	if err != nil {
		return ", user-provided certificate (unreadable)"
	}
	if now.IsZero() {
		now = time.Now()
	}
	date := info.NotAfter.Format("2006-01-02")
	if now.After(info.NotAfter) {
		return ", user-provided certificate (expired " + date + ")"
	}
	return ", user-provided certificate (expires " + date + ")"
}

func mark(action bool) string {
	if action {
		return actionMark
	}
	return ""
}

// collectAssessment is the table a reviewer reads first: the items that most
// often need attention, each with the fact and, where action is recommended,
// a mark. It opens with one row per listener (see listenerRows).
func collectAssessment(ctx context.Context, cfg *config.Config, env Environment) Section {
	t := Table{Columns: []string{"Action", "Item", "Status"}}
	add := func(action bool, item, status string) {
		t.Rows = append(t.Rows, row(mark(action), item, status))
	}

	for _, r := range listenerRows(cfg, env.Now) {
		add(r.action, r.item, r.status)
	}
	if cfg.Gateway.HTTPSEnabled() {
		if action, item, status := certificateExpiryRow(cfg, env.Now); item != "" {
			add(action, item, status)
		}
	}
	if proxies := cfg.BehindProxy(); len(proxies) > 0 {
		add(false, itemProxy, "Behind a proxy: "+strings.Join(proxies, ", ")+".")
	}
	if cfg.ProxyNotTrusted(env.ForwardedPeer) {
		add(true, itemUntrustedProxy, untrustedProxyStatus(env))
	}
	if cfg.Channels.Matrix.Enabled && len(env.EncryptedMatrixRooms) > 0 {
		add(true, itemEncryptedMatrix, app.ShortName()+" can't read these encrypted rooms: "+strings.Join(env.EncryptedMatrixRooms, ", ")+".")
	}
	dd := dataDir(cfg, env)

	findings, permErr := perms.Check(dd, env.ConfigPath, perms.PolicyFor(cfg))
	add(len(findings) > 0, "Data directory permissions", permsStatus(findings, permErr, cfg.Security.Permissions.Summary()))
	if other := cfg.Security.Permissions.OtherAccess(); len(other) > 0 {
		add(true, itemOtherAccess, "Other users of this machine get access: "+strings.Join(other, ", ")+".")
	}
	if r, ok := homeDirRow(env.HomeDir, dd); ok {
		add(r.action, r.item, r.status)
	}

	wu := cfg.Channels.WebUI
	add(wu.Enabled && wu.Token == "", "WebUI chat token",
		ifStr(!wu.Enabled, "WebUI channel disabled.",
			"Token "+setOrNot(wu.Token)+" (non-browser clients only; the browser uses its login session)."))

	if dev := cfg.Channels.Device; dev.Enabled {
		add(dev.AutoApprove, "Device auto-approve",
			ifStr(dev.AutoApprove, "New devices are paired without approval; any client with the shared token joins.", "Devices need approval."))
		r := replyAudioRow(cfg)
		add(r.action, r.item, r.status)
	}

	d := cfg.Agents.Defaults
	agents := enabledAgents(cfg)
	ids := strings.Join(agentIDs(agents), ", ")
	user := orValue(env.User, unknown)
	switch {
	case !d.RestrictToWorkspace:
		add(true, "File confinement", "restrict_to_workspace is off: "+ids+" can read and write anything user "+user+" can access.")
	case d.AllowReadOutsideWorkspace:
		add(true, "File confinement", "allow_read_outside_workspace is on: "+ids+" can read anything user "+user+" can read; writes stay in the workspace and allowed folders.")
	default:
		add(false, "File confinement", "Agents are confined to their workspace, allowed folders and the allow-listed patterns ("+ids+").")
	}

	var shell []string
	for _, a := range agents {
		if agentHasTool(a, config.ShellExecTool) {
			shell = append(shell, a.ID)
		}
	}
	ex := cfg.Tools.Exec
	shellText, _ := shellAccess(cfg)
	if len(shell) > 0 {
		if via := shellDelegators(agents, shell); len(via) > 0 {
			shellText += "; also via allow_agents: " + strings.Join(agentNames(cfg, via), ", ")
		}
		shellText += "; deny patterns " + onOff(ex.EnableDenyPatterns)
	}
	if anyCLIBypass(cfg) {
		shellText += "; CLI models with Allow CLI to bypass restrictions have their own shell"
	}
	add(len(shell) > 0 && !ex.EnableDenyPatterns, "Shell access", shellText+".")

	// An allowed folder the file tools skip.
	for _, f := range cfg.IgnoredAllowedFolders() {
		status := "Ignored: " + strconv.Quote(f.Path) + " is not an absolute path."
		switch f.Reason {
		case config.FolderNotFound:
			status = "Ignored: folder " + strconv.Quote(f.Path) + " not found."
		case config.FolderLineBreak:
			status = "Ignored: " + strconv.Quote(f.Path) + " contains a line break."
		}
		add(true, "Allowed folder ("+agentNames(cfg, []string{f.Agent})[0]+")", status)
	}

	// A shared knowledge base whose folder is missing: the agent does not
	// have it. Only where the agent's knowledge bases are on.
	for _, m := range cfg.MissingSharedKnowledgeFolders() {
		if !cfg.AgentByID(m.Agent).KnowledgeEnabled() {
			continue
		}
		add(true, "Shared knowledge base ("+agentNames(cfg, []string{m.Agent})[0]+")",
			"Not used: folder "+strconv.Quote(m.Path)+" for "+strconv.Quote(m.Name)+" not found.")
	}

	// Model entries in the file the running instance drops: they look
	// configured on the Models page but nothing can use them.
	if r, ok := ignoredModelsRow(cfg); ok {
		add(r.action, r.item, r.status)
	}

	// A built-in use with no task model: voice is not transcribed, images are
	// not described for text-only models.
	for _, r := range taskModelAssessment(cfg) {
		add(r.action, r.item, r.status)
	}

	// A classifier model the agent cannot use, or a definition file that is
	// not run: its classifiers do nothing until the operator fixes it.
	for _, r := range classifierAssessment(ctx, cfg) {
		add(r.action, r.item, r.status)
	}

	// Awareness only: the file tools honour restrict_to_workspace, the shell
	// does not, so a confined agent with shell_exec is confined in name only.
	if d.RestrictToWorkspace {
		for _, id := range shell {
			add(false, "File confinement vs shell ("+id+")",
				"File tools are confined to the workspace and allowed folders for "+id+", but shell_exec is available and is not confined.")
		}
	}

	// Awareness only, not an action mark: the operator turned it on, and the
	// row says what that means. One per CLI provider so each is named.
	for i := range cfg.Providers {
		p := &cfg.Providers[i]
		if !modelspec.IsCLIProtocol(p.Protocol) {
			continue
		}
		if p.BypassRestrictions {
			add(false, "Allow CLI to bypass restrictions ("+p.Name+")",
				"Allow CLI to bypass restrictions is on for "+p.Name+": it can run commands and modify files anywhere the service user can, "+
					"outside "+app.ShortName()+"'s workspace and shell controls.")
			continue
		}
		add(false, "CLI bypass not allowed ("+p.Name+")",
			"Allow CLI to bypass restrictions is off for "+p.Name+": whether its tool calls run depends on the CLI's own permission settings.")
	}

	// Whether each CLI in use has the tool server registered: without it the
	// CLI runs with none of the host's tools.
	for _, r := range cliRegistrationRows(cfg, env) {
		add(r.action, r.item, r.status)
	}

	// Fusion on with nothing granted is the state an upgrade from the
	// all-or-nothing switch leaves behind: the agent has no Fusion tools.
	for _, a := range enabledAgents(cfg) {
		if a.Fusion && len(a.MCPTools) == 0 {
			add(true, "Fusion on with no service ("+a.ID+")",
				"Fusion is on for "+a.ID+" but no service is listed, so it has no Fusion tools. Tick its services under Fusion services on the Agents page.")
		}
	}

	// An agent with no model to run on, and memory models that are skipped:
	// nothing stands in for them.
	for _, r := range agentModelAssessment(cfg) {
		add(r.action, r.item, r.status)
	}

	// An agent has only the tools its list names, so one with an empty or
	// missing list has none. Shown so an agent left without tools (an upgrade
	// from the implicit default set) is visible. A human agent never runs
	// tools, so it is not listed.
	for _, a := range enabledAgents(cfg) {
		if len(a.Tools) == 0 && !cfg.IsHumanAgent(a.ID) {
			add(false, "No tools ("+a.DisplayName()+")", a.DisplayName()+" has no tools.")
		}
	}

	// A person's chat on a channel that is not set up: requests to them
	// cannot be delivered. Only the configuration is checked here; whether
	// the chat itself exists is known only when a request is sent.
	for _, a := range enabledAgents(cfg) {
		if !cfg.IsHumanAgent(a.ID) {
			continue
		}
		if channel, _, _, ok := cfg.CronTarget(a.ID); ok && !channelSetUp(cfg, channel) {
			add(true, "Person's chat ("+a.DisplayName()+")",
				"Channel "+channel+" is not set up, so requests can't reach "+a.DisplayName()+".")
		}
	}

	// The WebUI's one sender is the logged-in operator and every device is
	// authenticated and paired, so allow_from says nothing about exposure
	// there; only channels where anyone can message the bot count.
	var open []string
	for _, c := range enabledChannels(cfg) {
		if c.AnyOpen && c.Name != "webui" && c.Name != "device" {
			open = append(open, c.Name)
		}
	}
	add(len(open) > 0, "Channels accepting any sender",
		ifStr(len(open) == 0, "None: every messaging channel restricts senders.", strings.Join(open, ", ")+" (allow_from contains *)."))

	// An allow_from entry that names a username admits nobody: senders are
	// matched by the id their platform gave them, which they cannot change.
	var named []string
	for _, c := range enabledChannels(cfg) {
		if len(c.Named) > 0 {
			named = append(named, c.Name+": "+strings.Join(c.Named, ", "))
		}
	}
	add(len(named) > 0, "Allowed senders listed by name",
		ifStr(len(named) == 0, "None: every allow_from entry is a sender id.",
			strings.Join(named, "; ")+". A username admits nobody (\"id|name\" still admits the id); list the sender's id."))

	// Recommend (unmarked, never block) a review of any agent that can run
	// commands and appears to accept input from sources other than the user,
	// on both Check Up and the PDF report.
	for _, r := range shellOutsideInputRows(cfg, dd) {
		add(r.action, r.item, r.status)
	}

	lg := cfg.Logging
	var flags []string
	if lg.LogMessageContent {
		flags = append(flags, "log_message_content")
	}
	if lg.DumpAll {
		flags = append(flags, "dump_all")
	}
	if lg.DumpRefusals {
		flags = append(flags, "dump_refusals")
	}
	add(len(flags) > 0, "Message content in logs",
		ifStr(len(flags) == 0, "Off: logs carry metadata only.", "On: "+strings.Join(flags, ", ")+" write message content to disk."))

	// The audit store is opened when the gateway boots, and the report is
	// served by a running gateway, so a missing file means it is not recording.
	auditPath := audit.Path(dd)
	_, auditErr := os.Stat(auditPath)
	add(auditErr != nil, "Audit log",
		ifStr(auditErr == nil, "Audit log at "+auditPath+" ("+itoa(audit.RetentionDays)+"-day retention).",
			"Audit log not initialised: "+auditPath+" is missing; "+app.ShortName()+" creates it at start."))

	var stdio []string
	for _, name := range sortedKeys(cfg.Tools.MCP.Servers) {
		if s := cfg.Tools.MCP.Servers[name]; s.Enabled && s.URL == "" && s.Command != "" {
			stdio = append(stdio, name+" ("+s.Command+")")
		}
	}
	add(false, "MCP servers running local programs", joinOr(stdio, "None."))

	for _, r := range moduleRows(cfg) {
		add(r.action, r.item, r.status)
	}

	add(false, "Sub-agent spawning",
		"Max depth "+itoa(d.GetMaxSubagentDepth())+".")

	return Section{
		Title:  "Security assessment",
		Notes:  []string{"A " + actionMark + " in the first column means action is recommended. Details for every item are in the sections below."},
		Tables: []Table{t},
	}
}

// untrustedProxyStatus is the status of the untrusted-proxy row, with when
// the forwarded request was last seen.
func untrustedProxyStatus(env Environment) string {
	seen := ""
	if !env.ForwardedSeen.IsZero() {
		seen = " (last seen " + env.ForwardedSeen.Format("2006-01-02 15:04") + ")"
	}
	return "Requests arrive through a proxy that is not trusted" + seen + "; network access control and lockout don't apply."
}

// channelSetUp reports whether name is a channel the configuration starts.
// Names are compared exactly, as the channel manager looks them up. A secmsg
// daemon with no accounts listed discovers them at start, so any
// name under its prefix may be one of them.
func channelSetUp(cfg *config.Config, name string) bool {
	for _, c := range enabledChannels(cfg) {
		if c.Name == name {
			return true
		}
	}
	for _, s := range cfg.Channels.SecMsg {
		if !s.Enabled || len(s.Accounts) > 0 {
			continue
		}
		base := orValue(s.Name, "secmsg")
		if name == base || strings.HasPrefix(name, base+"-") {
			return true
		}
	}
	return false
}

// permsStatus describes what perms.Check found under AGENCY_HOME against the
// configured modes (summary, from PermissionsConfig.Summary). A truncated
// walk still reports the findings it collected, and says it stopped early.
func permsStatus(findings []perms.Finding, err error, summary string) string {
	if err != nil && !errors.Is(err, perms.ErrTruncated) {
		return "Permission check failed: " + err.Error() + "."
	}
	var s string
	if len(findings) == 0 {
		s = "Matches the configured modes (" + summary + ")."
	} else {
		f := findings[0]
		noun := "paths under AGENCY_HOME are"
		if len(findings) == 1 {
			noun = "path under AGENCY_HOME is"
		}
		s = fmt.Sprintf("%d %s more open than the configured modes (first: %s %04o, configured %04o); "+app.ShortName()+" sets them at start.",
			len(findings), noun, f.Path, f.Mode, f.Want)
	}
	if errors.Is(err, perms.ErrTruncated) {
		s += " The check was truncated at the entry cap, so files beyond it were not examined."
	}
	return s
}

// certificateExpiryRow is the marked row for a user-supplied certificate
// within 14 days of expiry, or past it. Item is "" otherwise (a self-signed
// certificate renews itself).
func certificateExpiryRow(cfg *config.Config, now time.Time) (action bool, item, status string) {
	opts := tlscert.OptionsFromConfig(cfg)
	if opts.Source() == tlscert.SourceSelfSigned {
		return false, "", ""
	}
	info, err := tlscert.InspectFile(opts)
	if err != nil {
		return false, "", ""
	}
	if now.IsZero() {
		now = time.Now()
	}
	left := info.NotAfter.Sub(now)
	if left > certExpiryWarn {
		return false, "", ""
	}
	date := info.NotAfter.Format("2006-01-02")
	daysLeft := int(left.Hours() / 24)
	if left < 0 {
		return true, "TLS certificate expiry", fmt.Sprintf("TLS certificate expired on %s (%d days ago).", date, -daysLeft)
	}
	return true, "TLS certificate expiry", fmt.Sprintf("TLS certificate expires on %s (%d days).", date, daysLeft)
}

// anyCLIBypass reports whether a CLI provider has Allow CLI to bypass
// restrictions on, the condition under which a CLI model has its own shell.
func anyCLIBypass(cfg *config.Config) bool {
	for i := range cfg.Providers {
		if p := &cfg.Providers[i]; modelspec.IsCLIProtocol(p.Protocol) && p.BypassRestrictions {
			return true
		}
	}
	return false
}

// shellDelegators are the enabled agents without shell_exec whose
// subagents.allow_agents covers an agent that has it: a sub-agent they start
// on that agent runs as it, shell included.
func shellDelegators(agents []*config.AgentConfig, shell []string) []string {
	var out []string
	for _, a := range agents {
		if slices.Contains(shell, a.ID) {
			continue
		}
		if slices.ContainsFunc(shell, a.Subagents.Allows) {
			out = append(out, a.ID)
		}
	}
	return out
}

func ifStr(cond bool, yes, no string) string {
	if cond {
		return yes
	}
	return no
}
