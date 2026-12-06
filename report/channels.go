/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package report

import (
	"context"
	"slices"
	"strings"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/identity"
)

// channelInfo is one enabled inbound channel as the report describes it.
type channelInfo struct {
	Name     string // routing name bindings refer to (telegram-<id>, discord, ...)
	Identity string // non-secret identity: bot id, homeserver, address, webhook path
	Senders  string // who may talk to it
	Trigger  string // when it answers in groups
	AnyOpen  bool   // accepts any sender
	// Named are the allow_from entries written as a username ("@name") or
	// carrying one ("id|name"): a name admits nobody.
	Named []string
}

func groupTrigger(g config.GroupTriggerConfig) string {
	if !g.MentionOnly && len(g.Prefixes) == 0 {
		return "any message"
	}
	parts := []string{}
	if g.MentionOnly {
		parts = append(parts, "mention only")
	}
	if len(g.Prefixes) > 0 {
		parts = append(parts, "prefixes "+strings.Join(g.Prefixes, " "))
	}
	return strings.Join(parts, ", ")
}

// senders renders an allow_from list the way channels enforce it: empty
// refuses everyone, * admits anyone. The device listener treats empty as *.
func senders(allow []string, emptyIsAny bool) (string, bool) {
	if len(allow) == 0 {
		if emptyIsAny {
			return "any paired device (allow_from empty)", true
		}
		return "none: allow_from is empty, every sender is refused", false
	}
	if slices.Contains(allow, "*") {
		return "any sender (allow_from contains *)", true
	}
	return strings.Join(allow, ", "), false
}

// enabledChannels lists every channel the runtime would start.
func enabledChannels(cfg *config.Config) []channelInfo {
	var out []channelInfo
	add := func(name, id string, allow []string, emptyIsAny bool, trigger string) {
		s, open := senders(allow, emptyIsAny)
		var named []string
		for _, entry := range allow {
			// A Matrix user id is written "@user:server": only the channel
			// named "matrix" has those.
			if identity.NameBased(name, entry) {
				named = append(named, strings.TrimSpace(entry))
			}
		}
		out = append(out, channelInfo{Name: name, Identity: id, Senders: s, Trigger: trigger, AnyOpen: open, Named: named})
	}
	ch := cfg.Channels
	for _, b := range ch.Telegram {
		if !b.Enabled {
			continue
		}
		id := "bot id " + orValue(b.ID, "default")
		if b.BaseURL != "" {
			id += ", api " + b.BaseURL
		}
		add(b.ChannelName(), id, b.AllowFrom, false, groupTrigger(b.GroupTrigger))
	}
	for _, s := range ch.SecMsg {
		if !s.Enabled {
			continue
		}
		if len(s.Accounts) == 0 {
			add(orValue(s.Name, "secmsg"), "daemon "+s.Address+" (accounts discovered at start)", s.AllowFrom, false, groupTrigger(s.GroupTrigger))
			continue
		}
		for _, a := range s.Accounts {
			eff := s.WithDefaults(a)
			add(a.ChannelName(s), "daemon "+s.Address+", account "+orValue(a.Account, "(sole account)"), eff.AllowFrom, false, groupTrigger(eff.GroupTrigger))
		}
	}
	if ch.Discord.Enabled {
		add("discord", "bot (identified by its token)", ch.Discord.AllowFrom, false, groupTrigger(ch.Discord.GroupTrigger))
	}
	if ch.Slack.Enabled {
		add("slack", "app (socket mode)", ch.Slack.AllowFrom, false, groupTrigger(ch.Slack.GroupTrigger))
	}
	if ch.Matrix.Enabled {
		id := ch.Matrix.Homeserver + " as " + orValue(ch.Matrix.UserID, unknown)
		if ch.Matrix.JoinOnInvite {
			id += ", joins rooms on invite from allowed senders"
		}
		add("matrix", id, ch.Matrix.AllowFrom, false, groupTrigger(ch.Matrix.GroupTrigger))
	}
	if ch.WebUI.Enabled {
		add("webui", "browser sessions on the WebUI listener", ch.WebUI.AllowFrom, false, "n/a")
	}
	if ch.Device.Enabled {
		add("device", "paired hardware devices on the device listener", ch.Device.AllowFrom, true, "n/a")
	}
	return out
}

// bindingsFor lists the agents bound to a channel, with what each binding
// matches on, and the agent that takes anything left over.
func bindingsFor(cfg *config.Config, channel string) string {
	var parts []string
	for _, b := range cfg.Bindings {
		if !strings.EqualFold(b.Match.Channel, channel) {
			continue
		}
		var on []string
		if b.Match.AccountID != "" {
			on = append(on, "account "+b.Match.AccountID)
		}
		if b.Match.Peer != nil && b.Match.Peer.ID != "" {
			on = append(on, b.Match.Peer.Kind+" "+b.Match.Peer.ID)
		} else if b.Match.Peer != nil && b.Match.Peer.Kind != "" {
			on = append(on, "every "+b.Match.Peer.Kind+" message")
		}
		if b.Match.GuildID != "" {
			on = append(on, "guild "+b.Match.GuildID)
		}
		if b.Match.TeamID != "" {
			on = append(on, "team "+b.Match.TeamID)
		}
		s := b.AgentID
		if len(on) > 0 {
			s += " (" + strings.Join(on, ", ") + ")"
		} else {
			s += " (whole channel)"
		}
		if b.Default {
			s += " [default delivery]"
		}
		parts = append(parts, s)
	}
	parts = append(parts, "otherwise "+defaultAgentID(cfg))
	return strings.Join(parts, "; ")
}

func collectChannels(_ context.Context, cfg *config.Config, _ Environment) Section {
	t := Table{Caption: "Enabled channels", Columns: []string{"Channel", "Identity", "Allowed senders", "Group trigger", "Agents"}}
	for _, c := range enabledChannels(cfg) {
		t.Rows = append(t.Rows, row(c.Name, c.Identity, c.Senders, c.Trigger, bindingsFor(cfg, c.Name)))
	}
	if len(t.Rows) == 0 {
		t.Rows = append(t.Rows, row("(no channel enabled)", "", "", "", ""))
	}
	return Section{
		Title: "Channels",
		Notes: []string{
			"allow_from decides who may talk to an agent through a channel: an empty list refuses every sender, " +
				"an entry of * accepts any sender. Bindings route a channel, or part of one, to an agent; " +
				"anything no binding claims goes to the default agent.",
		},
		Tables: []Table{t},
	}
}
