/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency - Session store CLI

package sessions

import (
	"errors"
	"fmt"
	"strings"

	"go.bison9.com/agent/ctxengine/memory"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/internal/todolist"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/routing"
)

// CogmemNote is reported with every erasure: cognitive memories are left in
// place because cogmem records no per-sender (or per-session) provenance on a
// memory, so there is nothing to attribute to the erased sender.
const CogmemNote = "cognitive memories untouched: cogmem records no per-sender provenance"

// EraseRequest identifies a sender by the channel it used and the chat (or
// sender) id that channel reports, the peer id that ends its session keys.
type EraseRequest struct {
	Channel string
	ChatID  string
	// All also deletes the main session the sender's channel routes to, which
	// holds every sender's messages: the archive has no per-sender column, so a
	// sender cannot be cut out of it.
	All bool
}

// EraseReport is exactly what Erase did and did not remove.
type EraseReport struct {
	Erased  []string `json:"erased"`            // session keys whose archive was deleted
	Skipped []string `json:"skipped,omitempty"` // "<key>: <reason>" for matches left in place
	// Shared is the main session the sender's messages live in, when it
	// exists and All was not set. Empty otherwise.
	Shared string `json:"shared_session,omitempty"`
	Cogmem string `json:"cogmem"`
}

// Erase deletes, across every agent, each session archive whose key belongs
// to the sender in req: the per-sender direct, group, channel and device
// sessions earlier releases kept beside the main session. The shared main
// session the sender routes to is deleted only with req.All. release, when non-nil,
// is called with each key before its files go so a running gateway can close
// its handles; an error from it leaves that session in place and reports it.
func Erase(cfg *config.Config, req EraseRequest, release func(key string) error) (EraseReport, error) {
	rep := EraseReport{Erased: []string{}, Cogmem: CogmemNote}
	channel := strings.ToLower(strings.TrimSpace(req.Channel))
	chatID := strings.ToLower(strings.TrimSpace(req.ChatID))
	if channel == "" || chatID == "" {
		return rep, errors.New("channel and chat id are required")
	}
	peers := map[string]bool{chatID: true}

	var errs []error
	erase := func(dir, key string) {
		if release != nil {
			if err := release(key); err != nil {
				rep.Skipped = append(rep.Skipped, key+": "+err.Error())
				return
			}
		}
		if err := memory.DeleteSession(dir, key); err != nil {
			errs = append(errs, err)
			return
		}
		// The conversation's task list goes with it.
		if err := todolist.Remove(dir, key); err != nil {
			errs = append(errs, err)
			return
		}
		rep.Erased = append(rep.Erased, key)
	}

	route := routing.NewRouteResolver(cfg).ResolveRoute(routing.RouteInput{
		Channel: channel,
		Peer:    &routing.RoutePeer{Kind: "direct", ID: chatID},
	})
	for _, dir := range cfg.AgentSessionDirs() {
		// keys are the readable sessions even when err names archives that
		// could not be read: erase those and report the rest.
		keys, err := memory.ListSessions(dir, logger.SDK())
		if err != nil {
			errs = append(errs, err)
		}
		for _, key := range keys {
			switch {
			case matchesSender(key, channel, peers):
				erase(dir, key)
			case key == route.SessionKey:
				if req.All {
					erase(dir, key)
				} else {
					rep.Shared = key
				}
			}
		}
	}
	return rep, errors.Join(errs...)
}

// matchesSender reports whether key is one of the sender's own sessions. Every
// agent now has one conversation; these are the per-sender key shapes earlier
// releases wrote, after the "agent:<id>:" prefix, still erasable on disk:
//
//	<channel>:direct:<peer>
//	<channel>:<account>:direct:<peer>
//	direct:<peer>                       (no channel)
//	<channel>:group|channel:<peer>
//	device:<device-id>
//
// A peer may itself contain ':' (the WebUI's "webui:<uuid>"), so the peer is
// matched as a suffix rather than as the last ':'-separated segment.
func matchesSender(key, channel string, peers map[string]bool) bool {
	parsed := routing.ParseAgentSessionKey(key)
	if parsed == nil {
		return false
	}
	for peer := range peers {
		head, ok := strings.CutSuffix(parsed.Rest, ":"+peer)
		if !ok {
			continue
		}
		if head == "direct" {
			return true
		}
		if head == "device" && channel == "device" {
			return true
		}
		segs := strings.Split(head, ":")
		if len(segs) < 2 || segs[0] != channel {
			continue
		}
		switch segs[len(segs)-1] {
		case "direct", "group", "channel":
			return true
		}
	}
	return false
}

// FormatReport renders rep the way the CLI prints it: one line per session,
// then the shared-session and cogmem notes and a total. eraseErr is what Erase
// returned with rep: when it is non-nil an archive may exist that could not be
// read, so "No sessions found" is not claimed.
func FormatReport(rep EraseReport, req EraseRequest, eraseErr error) string {
	var b strings.Builder
	for _, key := range rep.Erased {
		fmt.Fprintf(&b, "erased %s\n", key)
	}
	for _, s := range rep.Skipped {
		fmt.Fprintf(&b, "skipped %s\n", s)
	}
	if rep.Shared != "" {
		fmt.Fprintf(&b, "kept %s: shared with every other sender and cannot be split; "+
			"re-run with --all to delete the whole session\n", rep.Shared)
	}
	fmt.Fprintf(&b, "%s\n", rep.Cogmem)
	if eraseErr == nil && len(rep.Erased) == 0 && rep.Shared == "" && len(rep.Skipped) == 0 {
		fmt.Fprintf(&b, "No sessions found for %s/%s.\n", req.Channel, req.ChatID)
	} else {
		fmt.Fprintf(&b, "Erased %d session(s).\n", len(rep.Erased))
	}
	return b.String()
}
