/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package commands

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"go.bison9.com/agency/app"
	"go.bison9.com/agency/internal/pidfile"
)

func statusCommand() Definition {
	return Definition{
		Name:        "status",
		Description: "Show runtime status and context size",
		Usage:       "/status",
		Handler: func(_ context.Context, req Request, rt *Runtime) error {
			return req.Reply(buildStatusReply(req, rt))
		},
	}
}

// buildStatusReply renders the /status output in a channel-agnostic shape:
//
//	```
//	Agency Status
//
//	Version: <version>
//	field: value
//	...
//	```
//
// The entire block is wrapped in a fenced code block so that every channel
// renderer (Slack mrkdwn, Telegram markdown, webui ReactMarkdown) preserves
// the per-line breaks. Without the fence, webui's Markdown renderer collapses
// single \n into spaces and the body renders as one long blob.
func buildStatusReply(req Request, rt *Runtime) string {
	var body strings.Builder

	fmt.Fprintf(&body, "Version: %s\n", app.Version())

	if rt != nil && rt.Uptime != nil {
		d := rt.Uptime().Truncate(time.Second)
		fmt.Fprintf(&body, "Uptime: %s\n", d.String())
	}
	// Resident set size. This command runs inside Agency itself, so it reports on
	// itself — no pid file, no staleness, and it works over chat when the host
	// shell is not to hand. Not virtual size, which for a Go process counts
	// over a gigabyte of reserved address space.
	if rss, ok := pidfile.RSSBytes(os.Getpid()); ok {
		fmt.Fprintf(&body, "Memory: %.1f MB\n", float64(rss)/(1024*1024))
	}
	if rt != nil && rt.AgentName != "" {
		fmt.Fprintf(&body, "Agent: %s\n", rt.AgentName)
	}
	if rt != nil && rt.GetModelInfo != nil {
		name, provider, protocol, apiBase := rt.GetModelInfo()
		fmt.Fprintf(&body, "Model: %s\n", name)
		if provider != "" {
			fmt.Fprintf(&body, "Provider: %s\n", provider)
		}
		if protocol != "" {
			fmt.Fprintf(&body, "Protocol: %s\n", protocol)
		}
		if apiBase != "" {
			fmt.Fprintf(&body, "API: %s\n", apiBase)
		}
	}
	if req.Channel != "" {
		fmt.Fprintf(&body, "Channel: %s\n", req.Channel)
	}
	if rt != nil && rt.GetSessionStats != nil {
		msgCount, estTokens, summaryChars := rt.GetSessionStats()
		fmt.Fprintf(&body, "Session messages: %d\n", msgCount)
		if rt.GetArchiveStats != nil {
			archCount, first, last := rt.GetArchiveStats()
			fmt.Fprintf(&body, "Archive messages: %d\n", archCount)
			if !first.IsZero() {
				fmt.Fprintf(&body, "Archive first: %s\n", first.UTC().Format(time.RFC3339))
			}
			if !last.IsZero() {
				fmt.Fprintf(&body, "Archive last: %s\n", last.UTC().Format(time.RFC3339))
			}
		}
		window := 0
		if rt.GetContextWindow != nil {
			window = rt.GetContextWindow()
		}
		if window > 0 {
			fmt.Fprintf(&body, "Context window: %d tokens\n", window)
			fmt.Fprintf(&body, "Context tokens: ~%d (estimated, %d%%)\n", estTokens, estTokens*100/window)
		} else {
			fmt.Fprintf(&body, "Context tokens: ~%d (estimated)\n", estTokens)
		}
		fmt.Fprintf(&body, "Summary chars: %d\n", summaryChars)
	}
	if rt != nil && rt.GetSessionChannels != nil {
		names := rt.GetSessionChannels()
		if len(names) == 0 && req.Channel != "" {
			names = []string{req.Channel}
		}
		if len(names) > 0 {
			fmt.Fprintf(&body, "Agent channels: %d (%s)\n", len(names), strings.Join(names, ", "))
		}
	}

	// Blocked providers (process-wide): only emitted when the runtime exposes
	// a snapshot. Label is explicit so the reader understands the scope —
	// cooldowns are tracked per-process, not per-session.
	if rt != nil && rt.ListCooldowns != nil {
		entries := rt.ListCooldowns()
		body.WriteString("\n")
		if len(entries) == 0 {
			body.WriteString("Blocked providers (process-wide): none\n")
		} else {
			body.WriteString("Blocked providers (process-wide):\n")
			now := time.Now()
			for _, e := range entries {
				fmt.Fprintf(&body, "  %s\n", formatCooldownLine(e, now))
			}
		}
	}

	bodyText := strings.TrimRight(body.String(), "\n")

	var out strings.Builder
	out.WriteString("```\n")
	fmt.Fprintf(&out, "%s Status\n", app.Name())
	out.WriteString("\n")
	out.WriteString(bodyText)
	out.WriteString("\n```")
	return out.String()
}
