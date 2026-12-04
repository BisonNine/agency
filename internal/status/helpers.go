/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package status

import (
	"fmt"
	"os"

	"go.bison9.com/agency/app"
	"go.bison9.com/agency/internal"
	"go.bison9.com/agency/internal/pidfile"
)

func statusCmd() {
	cfg, err := internal.LoadConfig()
	if err != nil {
		fmt.Printf("Error loading config: %v\n", err)
		return
	}

	configPath := internal.GetConfigPath()

	fmt.Println("Status")
	fmt.Printf("Version: %s\n", app.Version())
	build, _ := app.BuildInfo()
	if build != "" {
		fmt.Printf("Build: %s\n", build)
	}
	fmt.Println()

	printProcess(cfg.DataDir())
	fmt.Println()

	fmt.Print(accessReport(cfg))
	fmt.Println()

	if _, err := os.Stat(configPath); err == nil {
		fmt.Println("Config:", configPath, "✓")
	} else {
		fmt.Println("Config:", configPath, "✗")
	}

	if _, err := os.Stat(configPath); err == nil {
		// Report each configured provider and whether it carries credentials.
		fmt.Printf("\nProviders (%d):\n", len(cfg.Providers))
		for i := range cfg.Providers {
			p := &cfg.Providers[i]
			credentialed := p.APIKey != "" || p.BaseURL != ""
			mark := "not set"
			if credentialed {
				mark = "✓"
			}
			detail := p.Protocol
			if p.BaseURL != "" {
				detail = fmt.Sprintf("%s · %s", p.Protocol, p.BaseURL)
			}
			fmt.Printf("  %-16s %s (%s)\n", p.Name+":", mark, detail)
		}
	}
}

// printProcess reports whether the instance for this data directory is running,
// and what it is costing in RAM.
//
// Labelled with the application name: `agency gateway` starts this process, but
// there is also a device channel inside it — a listener on its own port, which
// logs "Device channel stopped" on shutdown — so a label naming one of them
// would be ambiguous about which is meant. What this line reports is the whole
// process.
//
// Until now this command could not answer either question: it reads config from
// disk and never looks at the process, so "status" described an installation
// rather than a running system.
//
// The instance is found through the PID file in the data directory, which is
// what makes the answer specific — one binary runs several instances on a host,
// and this command already resolved AGENCY_HOME to find the config, so it reports
// on the instance the caller is actually asking about.
func printProcess(dataDir string) {
	pid, running := pidfile.Read(dataDir)
	if !running {
		// A stale file left by a kill -9 reads as not running, which is the
		// truth; saying so beats reporting a dead pid's memory.
		fmt.Printf("%-16s not running\n", app.Name()+":")
		return
	}

	line := fmt.Sprintf("%-16s running (pid %d)", app.Name()+":", pid)
	if rss, ok := pidfile.RSSBytes(pid); ok {
		// Resident set size: the physical RAM the process occupies. Not VmSize,
		// which for a Go process counts over a gigabyte of reserved address
		// space and would make Agency look enormous when it is not.
		line += fmt.Sprintf(", %s RAM", humanBytes(rss))
	}
	fmt.Println(line)
}

// humanBytes renders a byte count in the unit a person would use to quote it.
func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit && exp < 3; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGT"[exp])
}
