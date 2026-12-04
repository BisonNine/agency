/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package install

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.bison9.com/agency/app"
	"go.bison9.com/agency/global"
)

const (
	systemUnitPath = "/etc/systemd/system/" + global.SystemdUnitFile
	unitFileName   = global.SystemdUnitFile
)

// buildSystemUnit renders the systemd system unit for running at machine boot.
// It explicitly sets User, Group, WorkingDirectory, TimeoutStopSec=60, PATH, and
// AGENCY_HOME so that Agency executes strictly as the target user, and hardens the
// service with NoNewPrivileges= and PrivateTmp=.
func buildSystemUnit(username, group, execPath, homeDir, binDir, agencyHome string) string {
	return renderSystemUnit(username, group, execPath, homeDir, servicePATH(homeDir, binDir), agencyHome)
}

// renderSystemUnit is buildSystemUnit with the unit's PATH given.
func renderSystemUnit(username, group, execPath, homeDir, pathEnv, agencyHome string) string {
	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=" + app.Name() + " — " + app.TagLine() + "\n")
	b.WriteString("After=network-online.target\n")
	b.WriteString("Wants=network-online.target\n\n")

	b.WriteString("[Service]\n")
	b.WriteString("Type=simple\n")
	b.WriteString("User=" + username + "\n")
	b.WriteString("Group=" + group + "\n")
	if homeDir != "" {
		b.WriteString("WorkingDirectory=" + homeDir + "\n")
	}
	b.WriteString("ExecStart=" + execPath + "\n")
	b.WriteString("Restart=on-failure\n")
	b.WriteString("RestartSec=5\n")
	// mixed: SIGTERM reaches the gateway alone, so it stops its channels, turns
	// and MCP servers in order; whatever is left in the unit is SIGKILLed after.
	b.WriteString("KillMode=mixed\n")
	b.WriteString("TimeoutStopSec=60\n")
	// Hardening: the process (and anything it spawns) can never gain privileges
	// via setuid/setgid/capabilities, and it gets a /tmp of its own. Nothing
	// Agency runs shares a /tmp path with processes outside the unit: media
	// staging, CLI history and child processes (CLI providers, MCP servers)
	// all stay inside it.
	b.WriteString("NoNewPrivileges=yes\n")
	b.WriteString("PrivateTmp=yes\n")
	if homeDir != "" {
		b.WriteString("Environment=HOME=" + homeDir + "\n")
	}
	b.WriteString("Environment=PATH=" + pathEnv + "\n")
	if agencyHome != "" {
		b.WriteString("Environment=" + global.EnvVarHome + "=" + agencyHome + "\n")
	}
	b.WriteString("\n[Install]\n")
	b.WriteString("WantedBy=multi-user.target\n")
	return b.String()
}

// buildUserUnit renders the systemd user unit for running in user space (~/.config/systemd/user/).
// In user units, User= and Group= directives are not permitted by systemd.
func buildUserUnit(execPath, homeDir, binDir, agencyHome string) string {
	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=" + app.Name() + " — " + app.TagLine() + "\n")
	b.WriteString("After=network-online.target\n")
	b.WriteString("Wants=network-online.target\n\n")

	b.WriteString("[Service]\n")
	b.WriteString("Type=simple\n")
	if homeDir != "" {
		b.WriteString("WorkingDirectory=" + homeDir + "\n")
	}
	b.WriteString("ExecStart=" + execPath + "\n")
	b.WriteString("Restart=on-failure\n")
	b.WriteString("RestartSec=5\n")
	// mixed: SIGTERM reaches the gateway alone, so it stops its channels, turns
	// and MCP servers in order; whatever is left in the unit is SIGKILLed after.
	b.WriteString("KillMode=mixed\n")
	b.WriteString("TimeoutStopSec=60\n")
	// Hardening: no privilege gain via setuid/setgid/capabilities. PrivateTmp=
	// is deliberately omitted here: in a per-user service manager it needs
	// unprivileged user namespaces, which many hosts disable, and the unit
	// would then fail to start.
	b.WriteString("NoNewPrivileges=yes\n")
	if homeDir != "" {
		b.WriteString("Environment=HOME=" + homeDir + "\n")
	}
	b.WriteString("Environment=PATH=" + servicePATH(homeDir, binDir) + "\n")
	if agencyHome != "" {
		b.WriteString("Environment=" + global.EnvVarHome + "=" + agencyHome + "\n")
	}
	b.WriteString("\n[Install]\n")
	b.WriteString("WantedBy=default.target\n")
	return b.String()
}

// userUnitPath returns the path to the systemd user unit for the given user.
func userUnitPath(homeDir string) string {
	return filepath.Join(homeDir, ".config", "systemd", "user", unitFileName)
}

// installSystemd writes the systemd unit file and enables/starts the service.
func (h *host) installSystemd(tu *TargetUser, targetBin, binDir, agencyHome string) error {
	if tu.IsRoot {
		// System Mode: writes to /etc/systemd/system/agency.service
		unit := buildSystemUnit(tu.Username, tu.GroupName, targetBin, tu.HomeDir, binDir, agencyHome)
		if h.isServiceAccount(tu) {
			// The installer's own PATH means nothing to the service account.
			unit = renderSystemUnit(tu.Username, tu.GroupName, targetBin, tu.HomeDir, packagePATH(tu.HomeDir, binDir), agencyHome)
		}
		if err := os.WriteFile(h.path(systemUnitPath), []byte(unit), 0o644); err != nil {
			return fmt.Errorf("writing systemd unit %s: %w", systemUnitPath, err)
		}
		fmt.Printf("Registered systemd system service: %s (running as %s:%s)\n", systemUnitPath, tu.Username, tu.GroupName)

		if out, err := h.run("systemctl", "daemon-reload"); err != nil {
			return fmt.Errorf("systemctl daemon-reload: %s (%w)", string(out), err)
		}

		if out, err := h.run("systemctl", "enable", serviceName); err != nil {
			return fmt.Errorf("systemctl enable %s: %s (%w)", serviceName, string(out), err)
		}

		if out, err := h.run("systemctl", "restart", serviceName); err != nil {
			return fmt.Errorf("systemctl restart %s: %s (%w)", serviceName, string(out), err)
		}
	} else {
		// User Mode: writes to ~/.config/systemd/user/agency.service
		unit := buildUserUnit(targetBin, tu.HomeDir, binDir, agencyHome)
		destPath := userUnitPath(tu.HomeDir)
		if err := os.MkdirAll(h.path(filepath.Dir(destPath)), 0o755); err != nil {
			return fmt.Errorf("creating directory %s: %w", filepath.Dir(destPath), err)
		}
		if err := os.WriteFile(h.path(destPath), []byte(unit), 0o644); err != nil {
			return fmt.Errorf("writing user systemd unit %s: %w", destPath, err)
		}
		fmt.Printf("Registered systemd user service: %s\n", destPath)

		if out, err := h.run("systemctl", "--user", "daemon-reload"); err != nil {
			return fmt.Errorf("systemctl --user daemon-reload: %s (%w)", string(out), err)
		}

		if out, err := h.run("systemctl", "--user", "enable", serviceName); err != nil {
			return fmt.Errorf("systemctl --user enable %s: %s (%w)", serviceName, string(out), err)
		}

		if out, err := h.run("systemctl", "--user", "restart", serviceName); err != nil {
			return fmt.Errorf("systemctl --user restart %s: %s (%w)", serviceName, string(out), err)
		}

		// Try enabling lingering so user service continues running without active session
		if _, err := h.run("loginctl", "enable-linger", tu.Username); err == nil {
			fmt.Printf("Enabled systemd user lingering for %s (service will start at boot).\n", tu.Username)
		} else {
			fmt.Printf("Note: To allow user service to start at boot without login, run: loginctl enable-linger %s\n", tu.Username)
		}
	}
	return nil
}

// uninstallSystemd stops, disables, and removes the systemd unit.
func (h *host) uninstallSystemd(tu *TargetUser) error {
	var errs []string

	if tu.IsRoot {
		// Stop and disable system service
		h.runBestEffort("systemctl", "disable", "--now", serviceName)
		if err := os.Remove(h.path(systemUnitPath)); err != nil && !os.IsNotExist(err) {
			errs = append(errs, fmt.Sprintf("removing %s: %v", systemUnitPath, err))
		}
		h.runBestEffort("systemctl", "daemon-reload")
		fmt.Printf("Removed systemd system service: %s\n", systemUnitPath)
	} else {
		// Stop and disable user service
		h.runBestEffort("systemctl", "--user", "disable", "--now", serviceName)
		destPath := userUnitPath(tu.HomeDir)
		if err := os.Remove(h.path(destPath)); err != nil && !os.IsNotExist(err) {
			errs = append(errs, fmt.Sprintf("removing %s: %v", destPath, err))
		}
		h.runBestEffort("systemctl", "--user", "daemon-reload")
		fmt.Printf("Removed systemd user service: %s\n", destPath)
	}

	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}
