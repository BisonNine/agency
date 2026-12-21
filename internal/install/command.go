/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Package install provides the `agency install` / `agency uninstall` subcommands,
// which deploy the running binary and register a system boot or user session service
// on Linux (systemd) and macOS (launchd).
package install

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"go.bison9.com/agency/app"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/fileutil"
	"go.bison9.com/agency/global"
	"go.bison9.com/agency/internal"
	"go.bison9.com/agency/internal/admin"
	"go.bison9.com/agency/internal/network"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/utils"
)

const (
	serviceName   = global.ServiceName
	openClawAlias = "openclaw"
)

// TargetBinaryPath is where `install` puts the binary in binDir. `upgrade`
// replaces the file found there, by the same name (global.InstalledBinaryName).
func TargetBinaryPath(binDir string) string {
	return filepath.Join(binDir, global.InstalledBinaryName)
}

// TargetUser holds the account details under which Agency will execute.
type TargetUser struct {
	Username  string
	UID       string
	GID       string
	GroupName string
	HomeDir   string
	IsRoot    bool
}

// NewInstallCommand returns the `agency install` subcommand.
func NewInstallCommand() *cobra.Command {
	var (
		host         string
		port         int
		allowedCIDRs string
		targetUser   string
		customBinDir string
		yes          bool
		pkg          bool
		pkgAccount   bool
		pkgUpgrade   bool
	)
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Install the binary and register a background service that starts " + app.ShortName() + " at boot or login",
		Long: "Copies the running binary, ensures it is on your PATH, and sets up a background\n" +
			"service to run " + app.ShortName() + " automatically:\n\n" +
			"  - Run as regular user: Installs in User Mode (user space, no sudo required).\n" +
			"    • Linux: registers a systemd user service (~/.config/systemd/user/agency.service)\n" +
			"    • macOS: registers a launchd LaunchAgent (~/Library/LaunchAgents/" + global.LaunchdLabel + ".plist)\n" +
			"    • Binary copied to ~/bin (if exists) or ~/.local/bin\n\n" +
			"  - Run with sudo: Installs in System Mode (system boot service).\n" +
			"    • Linux: runs as the system account " + global.ServiceAccount + ", created if missing, with its data in\n" +
			"      " + global.SystemDataDir + "; registers a systemd system service (/etc/systemd/system/agency.service)\n" +
			"    • macOS: runs as the invoking user ($SUDO_USER), never as root; registers a launchd\n" +
			"      LaunchDaemon (/Library/LaunchDaemons/" + global.LaunchdLabel + ".plist)\n" +
			"    • Binary copied to /usr/local/bin\n" +
			"    • An existing install keeps its account and data directory\n\n" +
			"The WebUI requires an admin login. If <AGENCY_HOME>/credentials.json does not exist, the\n" +
			"installer creates the account before starting the service: from AGENCY_ADMIN_USER and\n" +
			"AGENCY_ADMIN_PASSWORD when both are exported, else by prompting on the terminal (/dev/tty\n" +
			"when stdin is a pipe). With neither it stops without starting the service. --yes does\n" +
			"not skip this. An existing account is never changed; use `" + app.BinaryName() + " admin` to replace it.\n\n" +
			"On a headless host, pass --host 0.0.0.0 so the WebUI listens on the network, AND\n" +
			"--allowed-cidrs to define allowed network clients (e.g. --allowed-cidrs 192.168.1.0/24).",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(_ *cobra.Command, _ []string) error {
			if pkg {
				return realHost().installPackage(pkgAccount, pkgUpgrade)
			}
			return runInstall(host, port, allowedCIDRs, targetUser, customBinDir, yes)
		},
	}
	cmd.Flags().StringVar(&host, "host", "", "Plain-HTTP bind address for the WebUI/API (default 127.0.0.1; 0.0.0.0 serves unencrypted HTTP on every interface). HTTPS is placed by gateway.tls.mode. Empty keeps the current/seeded value.")
	cmd.Flags().IntVar(&port, "port", 0, "Plain-HTTP port for the WebUI/API. 0 keeps the current/seeded value.")
	cmd.Flags().StringVar(&allowedCIDRs, "allowed-cidrs", "",
		"Comma-separated CIDR allowlist for the WebUI/API; loopback is always allowed. "+
			"Empty means loopback only. Give explicit CIDRs (192.168.1.0/24), or a shorthand: "+
			"'private' for the RFC1918 ranges, 'any' for any address. "+
			"Required when --host is not loopback.")
	cmd.Flags().StringVar(&targetUser, "user", "", "macOS: target user account for service execution when running with sudo (defaults to $SUDO_USER). Not used on Linux.")
	cmd.Flags().StringVar(&customBinDir, "bin-dir", "", "Custom directory to install the binary to (defaults to ~/bin or ~/.local/bin in user mode, /usr/local/bin in system mode).")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip interactive confirmation prompt.")
	addPackageFlag(cmd, &pkg, "Set up the service for the Debian package (run by its postinst).")
	cmd.Flags().BoolVar(&pkgAccount, "account-created", false, "With --package: the postinst created the service account in this run.")
	if err := cmd.Flags().MarkHidden("account-created"); err != nil {
		panic(err) // the flag was added on the line above
	}
	cmd.Flags().BoolVar(&pkgUpgrade, "upgrade", false, "With --package: the package is being upgraded, not newly installed.")
	if err := cmd.Flags().MarkHidden("upgrade"); err != nil {
		panic(err) // the flag was added on the line above
	}
	return cmd
}

// addPackageFlag adds the hidden --package flag the Debian package's
// maintainer scripts pass; operators never type it.
func addPackageFlag(cmd *cobra.Command, pkg *bool, usage string) {
	cmd.Flags().BoolVar(pkg, "package", false, usage)
	if err := cmd.Flags().MarkHidden("package"); err != nil {
		panic(err) // the flag was added on the line above
	}
}

// NewUninstallCommand returns the `agency uninstall` subcommand.
func NewUninstallCommand() *cobra.Command {
	var (
		targetUser string
		yes        bool
		pkg        bool
	)
	cmd := &cobra.Command{
		Use:          "uninstall",
		Short:        "Stop, disable, and remove the background service installed by `" + app.BinaryName() + " install`",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(_ *cobra.Command, _ []string) error {
			if pkg {
				return realHost().uninstallPackage()
			}
			return runUninstall(targetUser, yes)
		},
	}
	cmd.Flags().StringVar(&targetUser, "user", "", "Target user account when running with sudo (defaults to $SUDO_USER).")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip interactive confirmation prompt.")
	addPackageFlag(cmd, &pkg, "Remove the Debian package's service (run by its prerm).")
	return cmd
}

// geteuid is os.Geteuid; replaced in tests.
var geteuid = os.Geteuid

// hostOS is runtime.GOOS; replaced in tests.
var hostOS = runtime.GOOS

// resolveTargetUser identifies the user account that will own and execute Agency.
// When running with sudo/root, it reads $SUDO_USER or explicitUser to guarantee
// that the service never runs as root.
func resolveTargetUser(explicitUser string) (*TargetUser, error) {
	isRoot := geteuid() == 0

	var u *user.User
	var err error

	if isRoot {
		username := explicitUser
		if username == "" {
			username = os.Getenv("SUDO_USER")
		}
		if (username == "" || username == "root") && explicitUser == "" && hostOS == "linux" {
			// A system install on Linux runs as the service account, so
			// root needs no invoking user.
			return &TargetUser{Username: "root", UID: "0", GID: "0", GroupName: "root", IsRoot: true}, nil
		}
		if username == "" || username == "root" {
			return nil, fmt.Errorf(
				"%s must run as a regular user, not root.\n"+
					"When running with sudo, invoke from your normal user account (e.g. `sudo %s install`)\n"+
					"or pass --user <username> to specify the target user explicitly",
				app.ShortName(), app.BinaryName())
		}
		u, err = user.Lookup(username)
		if err != nil {
			return nil, fmt.Errorf("lookup user %q: %w", username, err)
		}
	} else {
		if explicitUser != "" {
			cur, errCur := user.Current()
			if errCur == nil && cur.Username != explicitUser {
				return nil, fmt.Errorf("cannot install for user %q without root privileges", explicitUser)
			}
		}
		u, err = user.Current()
		if err != nil {
			return nil, fmt.Errorf("cannot determine current user: %w", err)
		}
	}

	groupName := u.Gid
	if g, gerr := user.LookupGroupId(u.Gid); gerr == nil {
		groupName = g.Name
	}

	return &TargetUser{
		Username:  u.Username,
		UID:       u.Uid,
		GID:       u.Gid,
		GroupName: groupName,
		HomeDir:   u.HomeDir,
		IsRoot:    isRoot,
	}, nil
}

// isServiceAccount reports whether tu is the account of a system install on
// Linux, global.ServiceAccount, set up as the Debian package sets it up.
func (h *host) isServiceAccount(tu *TargetUser) bool {
	return h.goos == "linux" && tu.IsRoot && tu.Username == global.ServiceAccount
}

// createServiceAccount creates the system account global.ServiceAccount, and
// its group unless one exists, with ServiceAccountHome as its home (created)
// and a locked password, and returns it.
func (h *host) createServiceAccount() (*TargetUser, error) {
	args := []string{"--system", "--home-dir", global.ServiceAccountHome, "--create-home", "--shell", "/bin/bash"}
	if h.commandOK("getent", "group", global.ServiceAccount) {
		args = append(args, "--gid", global.ServiceAccount)
	} else {
		args = append(args, "--user-group")
	}
	args = append(args, global.ServiceAccount)
	if out, err := h.run("useradd", args...); err != nil {
		return nil, fmt.Errorf("creating the %s account: useradd: %s (%w)", global.ServiceAccount, strings.TrimSpace(string(out)), err)
	}
	tu, err := h.targetUser(global.ServiceAccount)
	if err != nil {
		return nil, fmt.Errorf("the %s account was created but cannot be read: %w", global.ServiceAccount, err)
	}
	return tu, nil
}

// checkExistingMode refuses to install alongside a service of the other kind.
// The mode is otherwise decided by whether the installer runs as root, and an
// existing service must win over that: re-running `agency install` as the
// service account against a system service would have written a second,
// user-level unit for the same data directory and ports.
//
// self is the path of the binary that is running. The command it tells the
// operator to run names that binary, not the bare name: with sudo the bare
// name is found on root's PATH, which is the binary already installed, so a
// new build would never be the one that installs.
func checkExistingMode(existing *ExistingInstall, isRoot bool, self string) error {
	if existing == nil || existing.ServicePath == "" {
		return nil
	}
	switch existing.ServiceType {
	case "systemd-system", "launchd-daemon":
		if !isRoot {
			if self == "" {
				self = app.BinaryName()
			}
			return fmt.Errorf("%s is installed as a system service (%s); run `sudo %s install`",
				app.ShortName(), existing.ServicePath, shellArg(self))
		}
	case "systemd-user", "launchd-agent":
		if isRoot {
			who := existing.User
			if who == "" {
				who = "the user it belongs to"
			}
			return fmt.Errorf("%s is installed as a user service (%s); run `%s install` as %s, without sudo",
				app.ShortName(), existing.ServicePath, app.BinaryName(), who)
		}
	}
	return nil
}

// resolveBinDir selects the destination directory for the installed binary.
// An /opt/agency install keeps it in the data directory's bin area,
// /opt/agency/bin, also when an older install put it in /opt/agency itself.
func (h *host) resolveBinDir(tu *TargetUser, customDir string, existing *ExistingInstall) (string, error) {
	if customDir != "" {
		if err := os.MkdirAll(h.path(customDir), 0o755); err != nil {
			return "", fmt.Errorf("creating bin dir %s: %w", customDir, err)
		}
		return customDir, nil
	}

	// If an existing installation binary was detected, preserve that exact
	// directory, except the data directory itself of an /opt/agency install.
	// The service account cannot run a binary that was only found where the
	// installer was started (a download folder in someone's home), so for it
	// only a registered service's binary or one in /opt/agency counts.
	found := existing != nil && existing.BinaryPath != "" &&
		(!h.isServiceAccount(tu) || existing.ServicePath != "" || inOptAgency(existing.BinaryPath))
	if found {
		existingDir := filepath.Dir(existing.BinaryPath)
		if existingDir == optAgencyHome {
			return h.ensureOptAgencyBinDir()
		}
		if h.dirExists(existingDir) {
			return existingDir, nil
		}
	}

	// An existing /opt/agency install gets its binary in /opt/agency/bin,
	// except the service account's: its data directory is closed to other
	// accounts, so the binary goes where everyone can run it.
	if existing != nil && existing.AgencyHome == optAgencyHome && !h.isServiceAccount(tu) {
		return h.ensureOptAgencyBinDir()
	}

	if tu.IsRoot {
		// System Mode: standard system binary path
		binDir := "/usr/local/bin"
		if err := os.MkdirAll(h.path(binDir), 0o755); err != nil {
			return "", fmt.Errorf("creating %s: %w", binDir, err)
		}
		return binDir, nil
	}

	// User Mode: ~/bin if it exists, else ~/.local/bin
	binDir := filepath.Join(tu.HomeDir, "bin")
	if !h.dirExists(binDir) {
		binDir = filepath.Join(tu.HomeDir, ".local", "bin")
		if err := os.MkdirAll(h.path(binDir), 0o755); err != nil {
			return "", fmt.Errorf("creating %s: %w", binDir, err)
		}
	}
	return binDir, nil
}

// isPackageManagedBinDir reports whether binDir is owned by the OS package
// manager on Linux (/usr/bin, /bin), where binaries and symlinks belong to
// root:root under dpkg and must not be copied over or chowned to the service
// user.
func isPackageManagedBinDir(goos, binDir string) bool {
	return goos == "linux" && (binDir == "/usr/bin" || binDir == "/bin")
}

// ensureOptAgencyBinDir creates /opt/agency/bin, if missing, with the bin area's
// default folder mode (the service sets the configured one at start).
func (h *host) ensureOptAgencyBinDir() (string, error) {
	if err := fileutil.MkdirAllExact(h.path(optAgencyBinDir), config.DefaultDirMode); err != nil {
		return "", fmt.Errorf("creating %s: %w", optAgencyBinDir, err)
	}
	return optAgencyBinDir, nil
}

// confirmPrompt asks the user for confirmation on stdin.
func confirmPrompt(prompt string, autoYes bool) (bool, error) {
	if autoYes {
		return true, nil
	}
	fmt.Printf("%s [y/N]: ", prompt)
	reader := bufio.NewReader(os.Stdin)
	response, err := reader.ReadString('\n')
	if err != nil {
		return false, nil //nolint:nilerr // an unreadable answer means "no"
	}
	response = strings.TrimSpace(strings.ToLower(response))
	return response == "y" || response == "yes", nil
}

func runInstall(host string, port int, allowedCIDRs, targetUser, customBinDir string, autoYes bool) error {
	return realHost().install(host, port, allowedCIDRs, targetUser, customBinDir, autoYes)
}

// install is `agency install` on h.
func (h *host) install(host string, port int, allowedCIDRs, targetUser, customBinDir string, autoYes bool) error {
	if h.goos != "linux" && h.goos != "darwin" {
		return fmt.Errorf("`%s install` is only supported on Linux and macOS; this is %s", app.BinaryName(), h.goos)
	}

	if h.goos == "linux" && targetUser != "" {
		if invoker, ierr := h.targetUser(""); ierr == nil && invoker.IsRoot {
			return fmt.Errorf("--user is not used on Linux: a system install runs as the %s account", global.ServiceAccount)
		}
	}
	tu, err := h.targetUser(targetUser)
	if err != nil {
		return err
	}

	// Detect any pre-existing installation or service
	existing := h.detect(tu.HomeDir)
	if existing != nil && existing.Package {
		return packageManagedErr(existing)
	}
	if err = checkExistingMode(existing, tu.IsRoot, h.selfPath()); err != nil {
		return err
	}
	kept := false
	if existing != nil && existing.User != "" && existing.User != "root" && targetUser == "" && tu.IsRoot {
		// Preserve user from existing service
		if preservedUser, pErr := h.targetUser(existing.User); pErr == nil {
			tu = preservedUser
			kept = true
		}
	}
	// A new system install on Linux runs as the service account, like the
	// Debian package's; the account is created after the confirmation.
	createAccount := false
	if h.goos == "linux" && tu.IsRoot && !kept {
		if acct, aErr := h.targetUser(global.ServiceAccount); aErr == nil {
			tu = acct
		} else {
			createAccount = true
			tu = &TargetUser{
				Username: global.ServiceAccount, GroupName: global.ServiceAccount,
				HomeDir: global.ServiceAccountHome, IsRoot: true,
			}
		}
	}
	svcAccount := h.isServiceAccount(tu)

	exePath := h.selfPath()
	if exePath == "" {
		_, err = h.executable()
		return fmt.Errorf("cannot locate running binary: %w", err)
	}

	// A binary the package manager installed stays where it is, so no other
	// bin directory is chosen or created for it.
	var binDir string
	if customBinDir == "" && (existing == nil || (existing.BinaryPath == "" && existing.AgencyHome == "")) && isPackageManagedBinDir(h.goos, filepath.Dir(exePath)) {
		binDir = filepath.Dir(exePath)
	} else if binDir, err = h.resolveBinDir(tu, customBinDir, existing); err != nil {
		return err
	}
	if binDir == optAgencyBinDir {
		fixOwnership(binDir, tu)
	}
	pkgManagedBin := isPackageManagedBinDir(h.goos, binDir)
	targetBin := TargetBinaryPath(binDir)

	// Determine service file path for summary
	var modeName, serviceFilePath string
	if tu.IsRoot {
		modeName = "System Mode (starts at system boot)"
		if h.goos == "linux" {
			serviceFilePath = systemUnitPath
		} else {
			serviceFilePath = systemLaunchdPath
		}
	} else {
		modeName = "User Mode (user space, no sudo required)"
		if h.goos == "linux" {
			serviceFilePath = userUnitPath(tu.HomeDir)
		} else {
			serviceFilePath = userLaunchdPath(tu.HomeDir)
		}
	}

	agencyHome := h.resolveAgencyHome(tu, binDir, existing)
	homeExisted := dirExists(agencyHome)
	// The service account must own its data directory: a folder left by
	// someone else (root, a removed account) is not taken over silently.
	if svcAccount && homeExisted && (createAccount || !ownedByUID(agencyHome, tu.UID)) {
		fix := "Move it away or remove it"
		if !createAccount {
			fix = fmt.Sprintf("Move it away, or give it to that account (sudo chown -R %s: %s)", tu.Username, shellQuote(agencyHome))
		}
		return fmt.Errorf("%s exists and does not belong to the %s account, which the service runs as.\n%s, then run the installer again",
			agencyHome, tu.Username, fix)
	}

	// Explicitly set AGENCY_HOME in process environment so any config access or helper uses agencyHome
	if envErr := os.Setenv(global.EnvVarHome, agencyHome); envErr != nil {
		return fmt.Errorf("setting %s: %w", global.EnvVarHome, envErr)
	}

	// 1. Present installation summary and prompt for confirmation
	fmt.Printf("\n%s Installation Summary:\n", app.Name())
	if existing != nil {
		if existing.ServicePath != "" {
			fmt.Printf("  Existing Service: %s (%s)\n", existing.ServicePath, existing.ServiceType)
		}
		if existing.BinaryPath != "" {
			fmt.Printf("  Existing Binary:  %s\n", existing.BinaryPath)
		}
	}
	fmt.Printf("  Platform:        %s (%s)\n", h.goos, serviceManagerName(h.goos))
	fmt.Printf("  Mode:            %s\n", modeName)
	if createAccount {
		fmt.Printf("  Run As User:     %s (system account, will be created)\n", tu.Username)
	} else {
		fmt.Printf("  Run As User:     %s (UID: %s, GID: %s)\n", tu.Username, tu.UID, tu.GID)
	}
	fmt.Printf("  Home Directory:  %s\n", tu.HomeDir)
	fmt.Printf("  Data Directory:  %s\n", agencyHome)
	fmt.Printf("  Target Binary:   %s\n", targetBin)
	fmt.Printf("  Alias Symlink:   %s -> %s\n", filepath.Join(binDir, openClawAlias), global.InstalledBinaryName)
	fmt.Printf("  Service File:    %s\n", serviceFilePath)
	fmt.Println()

	confirmed, err := confirmPrompt("Do you want to proceed with installation?", autoYes)
	if err != nil || !confirmed {
		fmt.Println("Installation cancelled.")
		return nil //nolint:nilerr // a declined or unreadable prompt cancels, which is not an error
	}

	if createAccount {
		if tu, err = h.createServiceAccount(); err != nil {
			return err
		}
		fmt.Printf("\nCreated system account: %s\n", tu.Username)
	}

	// 2. Copy binary into target location (atomic write prevents "text file busy")
	alreadyInPlace := sameFile(exePath, targetBin)
	if !alreadyInPlace {
		if err := copyBinary(exePath, targetBin); err != nil {
			return fmt.Errorf("copying binary to %s: %w", targetBin, err)
		}
	}
	// The service account's binary stays root's: the account runs agents,
	// and root runs this binary (`sudo agency admin`).
	ownBin := !pkgManagedBin && (!svcAccount || binDir == optAgencyBinDir)
	if ownBin {
		fixOwnership(targetBin, tu)
	}
	if alreadyInPlace {
		// The installer that is running is the installed binary: nothing was
		// copied, so this run cannot have changed the version.
		fmt.Printf("\nBinary not changed: this installer is %s itself, version %s.\n"+
			"  To install another build, run that build's installer (sudo /path/to/%s install).\n",
			targetBin, app.Version(), app.BinaryName())
	} else {
		fmt.Printf("\nInstalled binary: %s\n", targetBin)
	}

	// 2b. Symlink openclaw -> agency (for Rabbit R1 ACP connection)
	if err := linkOpenClawAlias(binDir, global.InstalledBinaryName); err != nil {
		fmt.Printf("Warning: could not create the openclaw alias (%v).\n"+
			"  The Rabbit R1 spawns `openclaw acp`; without this link it cannot connect.\n", err)
	} else {
		if ownBin {
			fixOwnership(filepath.Join(binDir, openClawAlias), tu)
		}
		fmt.Printf("Installed alias:  %s -> %s (for the Rabbit R1's `openclaw acp`)\n",
			filepath.Join(binDir, openClawAlias), global.InstalledBinaryName)
	}

	// 3. Ensure binDir is on PATH and AGENCY_HOME is exported in shell rc
	// The service account has no login shell to set up.
	if !svcAccount {
		if note := ensureUserEnv(tu, binDir, agencyHome); note != "" {
			fmt.Println(note)
		}
	}

	// 3b. Apply bind settings if provided
	if host != "" || port != 0 {
		if err := applyServerSettings(host, port, agencyHome); err != nil {
			return fmt.Errorf("applying server settings: %w", err)
		}
		fixOwnership(filepath.Join(agencyHome, "config.json"), tu)
	}

	// 3c. Apply IP allowlist if provided
	if allowedCIDRs == "" && isNetworkBind(host) {
		if existingNet, err := network.CurrentAllowlist(); err == nil && len(existingNet) == 0 {
			return fmt.Errorf(
				"--host %s makes %s listen on the network, but the allowlist is empty, "+
					"so every off-box connection would still be refused.\n"+
					"Pass --allowed-cidrs as well:\n"+
					"  --allowed-cidrs 192.168.1.0/24   your LAN subnet (recommended)\n"+
					"  --allowed-cidrs private          all RFC1918 private ranges\n"+
					"  --allowed-cidrs any              any address (the admin login is still required)\n"+
					"Loopback is always allowed, so --host 127.0.0.1 needs none of this",
				host, app.ShortName())
		}
	}
	if allowedCIDRs != "" {
		if err := applyAllowlist(allowedCIDRs); err != nil {
			return fmt.Errorf("applying allowlist: %w", err)
		}
		fixOwnership(filepath.Join(agencyHome, "config.json"), tu)
	}

	// 4. Make sure the admin account exists, then register and start the
	// background service. Without the account the service is not started.
	adminUser, provErr := provisionAndRegister(tu, targetBin, binDir, agencyHome, homeExisted)
	if provErr != nil {
		return provErr
	}
	fixOwnership(filepath.Join(agencyHome, "logs"), tu)

	fmt.Println("\nInstalled and running.")
	printInstalledURLs(agencyHome)
	fmt.Printf("Admin account: %s (%s)\n", adminUser, admin.Path(agencyHome))
	fmt.Println()
	fmt.Println("Hints:")
	switch h.goos {
	case "linux":
		if tu.IsRoot {
			fmt.Printf("  Check status: systemctl status %s\n", serviceName)
		} else {
			fmt.Printf("  Check status: systemctl --user status %s\n", serviceName)
		}
	case "darwin":
		if tu.IsRoot {
			fmt.Printf("  Check status: sudo launchctl list | grep %s\n", launchdLabel)
		} else {
			fmt.Printf("  Check status: launchctl list | grep %s\n", launchdLabel)
		}
	default:
		fmt.Printf("  Check status: %s status\n", targetBin)
	}
	fmt.Printf("  View logs:    tail -f %s\n", filepath.Join(agencyHome, "logs", global.LogFileName))
	if tu.IsRoot {
		fmt.Printf("  Uninstall:    sudo %s uninstall\n", targetBin)
	} else {
		fmt.Printf("  Uninstall:    %s uninstall\n", targetBin)
	}
	return nil
}

// registerService writes the service definition and enables and starts it.
// It is replaced in tests.
var registerService = func(tu *TargetUser, targetBin, binDir, agencyHome string) error {
	return realHost().register(tu, targetBin, binDir, agencyHome)
}

// register is registerService on h.
func (h *host) register(tu *TargetUser, targetBin, binDir, agencyHome string) error {
	switch h.goos {
	case "linux":
		if err := h.installSystemd(tu, targetBin, binDir, agencyHome); err != nil {
			return fmt.Errorf("installing systemd service: %w", err)
		}
	case "darwin":
		if err := h.installLaunchd(tu, targetBin, binDir, agencyHome); err != nil {
			return fmt.Errorf("installing launchd service: %w", err)
		}
	}
	return nil
}

// adminTerminal opens the terminal the account prompt uses; nil means the
// real one (stdin, else /dev/tty). It is replaced in tests.
var adminTerminal func(io.Writer) (*admin.Terminal, error)

// provisionAndRegister ensures agencyHome holds an admin account and only then
// registers and starts the service, so an install never leaves a WebUI that
// nobody can sign in to. It returns the account's username. homeExisted says
// whether agencyHome was there before the install began; a directory the
// installer created as root is handed to the service account.
func provisionAndRegister(tu *TargetUser, targetBin, binDir, agencyHome string, homeExisted bool) (string, error) {
	if err := os.MkdirAll(agencyHome, 0o700); err != nil {
		return "", fmt.Errorf("creating %s: %w", agencyHome, err)
	}
	if !homeExisted {
		fixOwnership(agencyHome, tu)
	}
	// The credentials file takes security.permissions.secrets.file_mode from
	// an existing config; only that block is read.
	perms, err := config.ReadPermissions(filepath.Join(agencyHome, "config.json"))
	if err != nil {
		return "", fmt.Errorf("reading security.permissions: %w", err)
	}
	opts := admin.EnsureOptions{Home: agencyHome, OpenTerminal: adminTerminal, FileMode: perms.Modes(config.AreaSecrets).File}
	if tu.IsRoot {
		opts.Chown = func(path string) error { return chownToTarget(path, tu) }
	}
	username, created, err := admin.EnsureAccount(opts)
	if err != nil {
		return "", fmt.Errorf("%w\nThe %s service was not registered or started. Rerunning the installer is safe", err, serviceName)
	}
	if created {
		fmt.Printf("Created admin account %q (%s)\n", username, admin.Path(agencyHome))
	} else {
		fmt.Printf("Admin account %q already exists (%s); left unchanged\n", username, admin.Path(agencyHome))
	}
	if err := registerService(tu, targetBin, binDir, agencyHome); err != nil {
		return "", err
	}
	return username, nil
}

// chownToTarget hands path to the service account; unlike fixOwnership a
// failure is an error, because the service cannot read a 0600 file it does
// not own.
func chownToTarget(path string, tu *TargetUser) error {
	uid, err := strconv.Atoi(tu.UID)
	if err != nil {
		return fmt.Errorf("service user %s: uid %q: %w", tu.Username, tu.UID, err)
	}
	gid, err := strconv.Atoi(tu.GID)
	if err != nil {
		return fmt.Errorf("service user %s: gid %q: %w", tu.Username, tu.GID, err)
	}
	if err := os.Chown(path, uid, gid); err != nil {
		return fmt.Errorf("chown %s to %s: %w", path, tu.Username, err)
	}
	return nil
}

func runUninstall(targetUser string, autoYes bool) error {
	return realHost().uninstall(targetUser, autoYes)
}

// uninstall is `agency uninstall` on h.
func (h *host) uninstall(targetUser string, autoYes bool) error {
	if h.goos != "linux" && h.goos != "darwin" {
		return fmt.Errorf("`%s uninstall` is only supported on Linux and macOS; this is %s", app.BinaryName(), h.goos)
	}

	tu, err := h.targetUser(targetUser)
	if err != nil {
		return err
	}

	existing := h.detect(tu.HomeDir)
	if existing != nil && existing.Package {
		return packageManagedErr(existing)
	}
	if existing != nil && existing.User != "" && targetUser == "" && tu.IsRoot {
		if preservedUser, pErr := h.targetUser(existing.User); pErr == nil {
			tu = preservedUser
		}
	}

	dataDirectory := uninstallDataDir(tu, existing, h.path(global.SystemDataDir))

	var serviceDesc string
	if h.goos == "linux" {
		if tu.IsRoot {
			serviceDesc = fmt.Sprintf("systemd system service (%s)", systemUnitPath)
		} else {
			serviceDesc = fmt.Sprintf("systemd user service (%s)", userUnitPath(tu.HomeDir))
		}
	} else {
		plist := launchdDomainFor(tu).path
		if tu.IsRoot {
			serviceDesc = fmt.Sprintf("launchd daemon (%s)", plist)
		} else {
			serviceDesc = fmt.Sprintf("launchd agent (%s)", plist)
		}
	}

	fmt.Printf("\n%s Uninstallation Summary:\n", app.Name())
	fmt.Printf("  Platform:     %s (%s)\n", h.goos, serviceManagerName(h.goos))
	fmt.Printf("  Target:       %s\n", serviceDesc)
	fmt.Printf("  Action:       Stop service, disable autostart, and remove service file.\n")
	fmt.Printf("  Note:         Installed binary and data in %s will NOT be deleted.\n\n", dataDirectory)

	confirmed, err := confirmPrompt("Do you want to proceed with removal?", autoYes)
	if err != nil || !confirmed {
		fmt.Println("Uninstallation cancelled.")
		return nil //nolint:nilerr // a declined or unreadable prompt cancels, which is not an error
	}

	switch h.goos {
	case "linux":
		if err := h.uninstallSystemd(tu); err != nil {
			return fmt.Errorf("uninstalling systemd service: %w", err)
		}
	case "darwin":
		if err := h.uninstallLaunchd(tu); err != nil {
			return fmt.Errorf("uninstalling launchd service: %w", err)
		}
	}

	fmt.Printf("\nService removed successfully.\nInstalled binaries and data directory (%s) were left in place.\n", dataDirectory)
	return nil
}

func serviceManagerName(goos string) string {
	if goos == "linux" {
		return "systemd"
	}
	return "launchd"
}

// resolveAgencyHome determines the directory for AGENCY_HOME.
// It prioritizes explicit environment variables, detected existing installations,
// /opt/agency if installed there or existing, or the user's ~/.agency directory.
func (h *host) resolveAgencyHome(tu *TargetUser, binDir string, existing *ExistingInstall) string {
	if envHome := os.Getenv(global.EnvVarHome); envHome != "" {
		return envHome
	}
	if existing != nil && existing.AgencyHome != "" {
		return existing.AgencyHome
	}
	if binDir == optAgencyBinDir || (existing != nil && inOptAgency(existing.BinaryPath)) {
		return global.SystemDataDir
	}
	if h.dirExists(optAgencyHome) || h.isServiceAccount(tu) {
		return optAgencyHome
	}
	return filepath.Join(tu.HomeDir, global.DefaultDataDir)
}

// buildUnit is preserved for backwards compatibility with tests and callers.
func buildUnit(username, group, execPath, binDir string) string {
	homeDir := filepath.Join("/home", username)
	agencyHome := filepath.Join(homeDir, global.DefaultDataDir)
	if envHome := os.Getenv(global.EnvVarHome); envHome != "" {
		agencyHome = envHome
	}
	return buildSystemUnit(username, group, execPath, homeDir, binDir, agencyHome)
}

// applyServerSettings writes the requested bind host/port into the config (a
// blank/zero value leaves the existing one untouched), creating the config from
// defaults if it doesn't exist yet. It warns when binding a non-loopback address
// because the WebUI has no authentication.
func applyServerSettings(host string, port int, optionalAgencyHome ...string) error {
	path := internal.GetConfigPath()
	if len(optionalAgencyHome) > 0 && optionalAgencyHome[0] != "" {
		path = filepath.Join(optionalAgencyHome[0], "config.json")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	cfg, err := config.LoadConfig(path)
	if err != nil {
		return err
	}
	if host != "" {
		cfg.Gateway.Host = host
	}
	if port != 0 {
		cfg.Gateway.Port = port
	}
	if err := config.SaveConfig(path, cfg); err != nil {
		return err
	}
	fmt.Printf("Plain-HTTP bind set to %s:%d (%s)\n", cfg.Gateway.Host, cfg.Gateway.Port, path)
	return nil
}

// printListenerSummary says where the WebUI is served after install: plain
// HTTP on this machine (and on the network when gateway.host is not
// loopback), and HTTPS where gateway.tls.mode puts it.
func printListenerSummary(w io.Writer, gw config.GatewayConfig) {
	var b strings.Builder
	line := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	line("")
	line("WebUI on this machine:  %s", gw.LocalHTTPURL())
	for _, u := range gw.NetworkHTTPURLs() {
		line("WebUI on the network:   %s  (HTTP, unencrypted, not recommended)", u)
	}
	switch gw.TLS.EffectiveMode() {
	case config.TLSModeOff:
		line("HTTPS:                  off")
	case config.TLSModeLocalhost:
		line("HTTPS on this machine:  https://127.0.0.1:%d/", gw.EffectiveTLSPort())
	default:
		for _, u := range gw.HTTPSURLs() {
			line("HTTPS on the network:   %s", u)
		}
	}
	if gw.HTTPOnNetwork() || gw.HTTPSOnNetwork() {
		allowed := "localhost only"
		if cidrs := gw.EffectiveAllowedCIDRs(); len(cidrs) > 0 {
			allowed = strings.Join(cidrs, ", ")
		}
		line("Allowed networks:       %s", allowed)
	}
	if gw.HTTPSEnabled() {
		cert := "self-signed (the browser warns once)"
		if strings.TrimSpace(gw.TLS.CertFile) != "" {
			cert = strings.TrimSpace(gw.TLS.CertFile)
		}
		line("Certificate:            %s", cert)
	}
	line("")
	line("Network and certificate settings can be changed in the WebUI or config.json.")
	if _, err := io.WriteString(w, b.String()); err != nil {
		return // stdout gone; nothing useful left to do
	}
}

// printInstalledURLs prints the listener summary for the installed config,
// or for the defaults when it cannot be read.
func printInstalledURLs(agencyHome string) {
	printListenerSummary(os.Stdout, installedGateway(agencyHome))
}

// installedGateway is the gateway section of the installed config, or the
// defaults when it cannot be read.
func installedGateway(agencyHome string) config.GatewayConfig {
	gw := config.DefaultConfig().Gateway
	cfgPath := internal.GetConfigPath()
	if agencyHome != "" {
		cfgPath = filepath.Join(agencyHome, "config.json")
	}
	if cfg, err := config.LoadConfig(cfgPath); err == nil {
		gw = cfg.Gateway
	}
	return gw
}

// linkOpenClawAlias points <binDir>/openclaw at the installed binary. The link is
// relative so it survives the directory being moved, and is replaced if present.
// When the desired relative link is already in place (for example in a
// read-only /usr/bin managed by dpkg), it is left untouched so a non-root user
// install succeeds without rewriting /usr/bin.
func linkOpenClawAlias(binDir, target string) error {
	link := filepath.Join(binDir, openClawAlias)
	if cur, err := os.Readlink(link); err == nil && cur == target {
		return nil
	}
	if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Symlink(target, link)
}

// isNetworkBind reports whether host makes the gateway listen beyond loopback.
func isNetworkBind(host string) bool {
	switch strings.TrimSpace(host) {
	case "", "127.0.0.1", "localhost", "::1", "[::1]":
		return false
	default:
		return true
	}
}

// applyAllowlist writes a custom IP allowlist (comma-separated CIDRs) into
// gateway.allowed_cidrs in config.json. Each CIDR is validated before saving.
func applyAllowlist(csv string) error {
	cidrs := network.ParseAllowlist(csv)
	path, err := network.ApplyAllowlist(cidrs)
	if err != nil {
		return err
	}
	fmt.Printf("Network allowlist set to %s (loopback always allowed) (%s)\n", network.Describe(cidrs), path)
	return nil
}

// servicePATH builds the PATH baked into the systemd unit or launchd plist.
// It prioritizes the target user's local bin directories (~/.local/bin, ~/bin)
// so dev tools (claude code, agy, codex, cursor, etc.) are reachable, the binary
// directory itself (e.g. /opt/agency), any home-relative tool paths (e.g. cargo, nvm),
// and standard clean system directories (/usr/local/bin, /usr/bin, /bin).
// Unneeded sbin and vendor-specific paths (e.g. thinlinc, snap) are excluded.
func servicePATH(homeDir, binDir string) string {
	parts := []string{}
	seen := make(map[string]bool)

	add := func(p string) {
		if p != "" && !seen[p] {
			parts = append(parts, p)
			seen[p] = true
		}
	}

	// 1. Target user's local binary directories if they exist (dev tools: claude, agy, etc.)
	if homeDir != "" {
		localBin := filepath.Join(homeDir, ".local", "bin")
		if dirExists(localBin) {
			add(localBin)
		}
		userBin := filepath.Join(homeDir, "bin")
		if dirExists(userBin) {
			add(userBin)
		}
	}

	// 2. Target binary directory (e.g. /opt/agency)
	if binDir != "" {
		add(binDir)
	}

	// 3. User-specific tool directories from current PATH (e.g. ~/.nvm, ~/.cargo/bin)
	for _, p := range filepath.SplitList(os.Getenv("PATH")) {
		if homeDir != "" && strings.HasPrefix(p, homeDir) {
			add(p)
		} else if homeDir == "" && !isSystemOrSnapPath(p) {
			add(p)
		}
	}

	// 4. Standard clean system binary directories
	for _, p := range []string{"/usr/local/bin", "/usr/bin", "/bin"} {
		add(p)
	}

	return strings.Join(parts, ":")
}

func isSystemOrSnapPath(p string) bool {
	switch p {
	case "/usr/local/sbin", "/usr/sbin", "/sbin", "/snap/bin":
		return true
	default:
		return strings.HasPrefix(p, "/opt/thinl")
	}
}

// ensureUserEnv ensures binDir is on PATH and AGENCY_HOME is exported in the target user's shell rc.
func ensureUserEnv(tu *TargetUser, binDir, agencyHome string) string {
	rc := userShellRC(tu.HomeDir)
	if rc == "" {
		return ""
	}

	data, err := os.ReadFile(rc) //nolint:gosec // target user's shell rc chosen by the installer (userShellRC)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Sprintf("Could not read %s (%v). Set environment manually.", rc, err)
	}
	content := string(data)

	// Check if binDir needs to be added to PATH
	needPath := true
	if binDir == "/usr/local/bin" || binDir == "/usr/bin" || binDir == "/bin" {
		needPath = false
	} else {
		if slices.Contains(filepath.SplitList(os.Getenv("PATH")), binDir) {
			needPath = false
		}
		if strings.Contains(content, binDir) {
			needPath = false
		}
	}

	// Check if AGENCY_HOME needs to be exported
	needAgencyHome := false
	defaultHome := filepath.Join(tu.HomeDir, global.DefaultDataDir)
	if agencyHome != defaultHome {
		if !strings.Contains(content, global.EnvVarHome) {
			needAgencyHome = true
		}
	}

	if !needPath && !needAgencyHome {
		return ""
	}

	marker := global.InstallRCMarker
	var lines []string
	var notes []string

	lines = append(lines, "\n"+marker)
	if needPath {
		lines = append(lines, fmt.Sprintf("export PATH=%q", binDir+":$PATH"))
		notes = append(notes, fmt.Sprintf("Added %s to PATH in %s", binDir, rc))
	}
	if needAgencyHome {
		lines = append(lines, fmt.Sprintf("export %s=%q", global.EnvVarHome, agencyHome))
		notes = append(notes, fmt.Sprintf("Exported %s=%s in %s", global.EnvVarHome, agencyHome, rc))
	}

	f, err := os.OpenFile(rc, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644) //nolint:gosec // user's shell rc file; conventional mode kept
	if err != nil {
		return fmt.Sprintf("Could not update %s (%v). Set environment manually.", rc, err)
	}
	if _, err := f.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		utils.CloseQuietly(f)
		return fmt.Sprintf("Could not update %s (%v). Set environment manually.", rc, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Sprintf("Could not update %s (%v). Set environment manually.", rc, err)
	}
	fixOwnership(rc, tu)

	return strings.Join(notes, "\n") + " — run `source " + rc + "` or open a new terminal."
}

func userShellRC(homeDir string) string {
	if homeDir == "" {
		var err error
		if homeDir, err = os.UserHomeDir(); err != nil {
			return ""
		}
	}
	switch filepath.Base(os.Getenv("SHELL")) {
	case "zsh":
		return filepath.Join(homeDir, ".zshrc")
	case "bash":
		return filepath.Join(homeDir, ".bashrc")
	default:
		return filepath.Join(homeDir, ".profile")
	}
}

func fixOwnership(path string, tu *TargetUser) {
	if tu == nil || !tu.IsRoot || path == "" {
		return
	}
	uid, err1 := strconv.Atoi(tu.UID)
	gid, err2 := strconv.Atoi(tu.GID)
	if err1 == nil && err2 == nil {
		if err := os.Chown(path, uid, gid); err != nil {
			fmt.Printf("Warning: could not change ownership of %s (%v).\n", path, err)
		}
	}
}

// runBestEffort runs a command whose failure is expected and harmless, such
// as unloading a service unit that may not be loaded, and records the failure
// at debug level so it can be seen when diagnosing an install.
func (h *host) runBestEffort(name string, args ...string) {
	if _, err := h.run(name, args...); err != nil {
		logger.DebugCF("install", "best-effort command failed", map[string]any{
			"command": name + " " + strings.Join(args, " "),
			"error":   err.Error(),
		})
	}
}

// selfPath is the running binary's path with links resolved, or "" when it
// can't be found.
func (h *host) selfPath() string {
	exe, err := h.executable()
	if err != nil {
		return ""
	}
	if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
		exe = resolved
	}
	return exe
}

// sameFile reports whether a and b are the same file on disk.
func sameFile(a, b string) bool {
	if a == b {
		return true
	}
	ai, aerr := os.Stat(a) // #nosec G703 -- install paths chosen by the operator on the CLI
	bi, berr := os.Stat(b) // #nosec G703 -- install paths chosen by the operator on the CLI
	return aerr == nil && berr == nil && os.SameFile(ai, bi)
}

// shellArg is s as it can be typed in a shell: as it is when it holds only
// plain path characters, else single-quoted.
func shellArg(s string) string {
	for _, r := range s {
		plain := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+", r)
		if !plain {
			return shellQuote(s)
		}
	}
	return s
}

func copyBinary(src, dst string) error {
	if src == dst {
		return nil
	}
	data, err := os.ReadFile(src) //nolint:gosec // installer copies the running binary to the CLI-chosen destination
	if err != nil {
		return err
	}
	return fileutil.WriteFileAtomic(dst, data, 0o755)
}

// uninstallDataDir is the data directory the uninstaller names in its
// messages: the detected install's, else the system-wide directory when it
// exists and the uninstall runs as root or for the account that owns it,
// else the target user's own.
func uninstallDataDir(tu *TargetUser, existing *ExistingInstall, systemDir string) string {
	if existing != nil && existing.AgencyHome != "" {
		return existing.AgencyHome
	}
	if dirExists(systemDir) && (tu.IsRoot || ownedByUID(systemDir, tu.UID)) {
		return systemDir
	}
	return dataDir(tu.HomeDir)
}

// ownedByUID reports whether path is owned by the account with the given
// numeric user ID.
func ownedByUID(path, uid string) bool {
	fi, err := os.Stat(path) // #nosec G703 -- install path chosen by the operator on the CLI
	if err != nil {
		return false
	}
	stat, ok := fi.Sys().(*syscall.Stat_t)
	return ok && strconv.FormatUint(uint64(stat.Uid), 10) == uid
}

func dirExists(path string) bool {
	info, err := os.Stat(path) // #nosec G703 -- install path chosen by the operator on the CLI
	return err == nil && info.IsDir()
}

func dataDir(home string) string {
	if h := os.Getenv(global.EnvVarHome); h != "" {
		return h
	}
	return filepath.Join(home, global.DefaultDataDir)
}

// shellQuote single-quotes s for safe inclusion in shell commands.
func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}
