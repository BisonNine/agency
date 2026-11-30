/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package admincmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"strconv"

	"github.com/spf13/cobra"

	"go.bison9.com/agency/app"
	"go.bison9.com/agency/internal/admin"
	"go.bison9.com/agency/internal/install"
)

// NewAdminCommand returns `agency admin [username]`: create or replace the one
// operator account the WebUI and API accept.
func NewAdminCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "admin [username]",
		Short: "Create or replace the WebUI admin account",
		Long: "Create the operator account for the WebUI and its API, or replace it. There is one\n" +
			"account; running the command again overwrites it. The password is asked for twice\n" +
			"without echo and must be at least " + strconv.Itoa(admin.MinPasswordLength) + " characters. The result is written to\n" +
			"<AGENCY_HOME>/credentials.json (mode 0600); a running " + app.ShortName() + " picks it up within a\n" +
			"minute and signs everyone out. When stdin is not a terminal (a piped installer) the\n" +
			"prompts use /dev/tty; the password is never read from a pipe.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			username := ""
			if len(args) == 1 {
				username = args[0]
			}
			return run(cmd.OutOrStdout(), username)
		},
	}
}

// openTerminal and geteuid are replaced in tests.
var (
	openTerminal = admin.OpenTerminal
	geteuid      = os.Geteuid
)

func run(out io.Writer, username string) (err error) {
	t, err := openTerminal(out)
	if err != nil {
		if errors.Is(err, admin.ErrNoTerminal) {
			return fmt.Errorf("%s admin needs an interactive terminal to read the password (%w)", app.BinaryName(), err)
		}
		return err
	}
	defer func() {
		if cerr := t.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("close terminal: %w", cerr)
		}
	}()

	username, password, err := admin.PromptAccount(t, username)
	if err != nil {
		return err
	}

	home, inst := ResolveHome()
	path := admin.Path(home)
	mode, err := SecretsFileMode(home)
	if err != nil {
		return err
	}
	if err = admin.Write(path, username, password, mode); err != nil {
		return err
	}
	if err = chownToService(path, inst); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "Admin account %q written to %s\n", username, path)
	return err
}

// chownToService hands the file to the service account when root wrote it, so
// a gateway running as that account can read a 0600 file. Any other caller
// already owns the file.
func chownToService(path string, inst *install.ExistingInstall) error {
	if geteuid() != 0 || inst == nil {
		return nil
	}
	name := inst.User
	if name == "" || name == "root" {
		return nil
	}
	u, err := user.Lookup(name)
	if err != nil {
		return fmt.Errorf("look up service user %q: %w", name, err)
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return fmt.Errorf("service user %q: uid %q: %w", name, u.Uid, err)
	}
	gid, err := strconv.Atoi(u.Gid)
	if err != nil {
		return fmt.Errorf("service user %q: gid %q: %w", name, u.Gid, err)
	}
	if err := os.Chown(path, uid, gid); err != nil {
		return fmt.Errorf("chown %s to %s: %w", path, name, err)
	}
	return nil
}
