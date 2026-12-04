/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package skills

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"go.bison9.com/agency/internal"
	"go.bison9.com/agency/skills"
)

type deps struct {
	installer    *skills.SkillInstaller
	skillsLoader *skills.SkillsLoader
}

func NewSkillsCommand() *cobra.Command {
	var d deps

	cmd := &cobra.Command{
		Use:   "skills",
		Short: "Manage skills",
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := internal.LoadConfig()
			if err != nil {
				return fmt.Errorf("error loading config: %w", err)
			}

			installer, err := skills.NewSkillInstaller(
				cfg.DataDir(),
				cfg.Tools.Skills.Github.Token,
				cfg.Tools.Skills.Github.Proxy,
			)
			if err != nil {
				return fmt.Errorf("error creating skills installer: %w", err)
			}
			d.installer = installer

			d.skillsLoader = skills.NewSkillsLoader("", cfg.SkillsPath())

			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}

	installerFn := func() (*skills.SkillInstaller, error) {
		if d.installer == nil {
			return nil, errors.New("skills installer is not initialized")
		}
		return d.installer, nil
	}

	loaderFn := func() (*skills.SkillsLoader, error) {
		if d.skillsLoader == nil {
			return nil, errors.New("skills loader is not initialized")
		}
		return d.skillsLoader, nil
	}

	cmd.AddCommand(
		newListCommand(loaderFn),
		newInstallCommand(installerFn),
		newRemoveCommand(installerFn),
		newSearchCommand(),
		newShowCommand(loaderFn),
	)

	return cmd
}
