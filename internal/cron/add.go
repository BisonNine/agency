/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package cron

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"go.bison9.com/agency/cron"
	"go.bison9.com/agency/global"
)

func newAddCommand(storePath func() string) *cobra.Command {
	var (
		name     string
		message  string
		every    int64
		cronExp  string
		peerKind string
		channel  string
		to       string
	)

	cmd := &cobra.Command{
		Use:   "add",
		Short: "Add a new scheduled job",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if every <= 0 && cronExp == "" {
				return errors.New("either --every or --cron must be specified")
			}

			var schedule cron.CronSchedule
			if every > 0 {
				everyMS := every * 1000
				schedule = cron.CronSchedule{Kind: "every", EveryMS: &everyMS}
			} else {
				schedule = cron.CronSchedule{Kind: "cron", Expr: cronExp}
			}

			cs := cron.NewCronService(storePath(), nil)
			// A scheduled job always delivers its message inbound to channel/to,
			// where the bound agent handles it (single behavior; "mode" retired).
			// The operator's job is billed to the default code, named.
			job, err := cs.AddJob(name, schedule, message, "agent", channel, to, peerKind, global.DefaultBilling, "")
			if err != nil {
				return fmt.Errorf("error adding job: %w", err)
			}

			fmt.Printf("✓ Added job '%s' (%s)\n", job.Name, job.ID)

			return nil
		},
	}

	cmd.Flags().StringVarP(&name, "name", "n", "", "Job name")
	cmd.Flags().StringVarP(&message, "message", "m", "", "Message for agent")
	cmd.Flags().Int64VarP(&every, "every", "e", 0, "Run every N seconds")
	cmd.Flags().StringVarP(&cronExp, "cron", "c", "", "Cron expression (e.g. '0 9 * * *')")
	cmd.Flags().StringVar(&peerKind, "peer-kind", "channel", "Peer kind: channel (default) or direct (for DM targets)")
	cmd.Flags().StringVar(&to, "to", "", "Recipient chat/channel ID")
	cmd.Flags().StringVar(&channel, "channel", "", "Channel platform (e.g. slack, telegram)")

	// MarkFlagRequired only fails when the flag does not exist, which is a
	// programming error in the lines above, so it is fatal at construction.
	for _, name := range []string{"name", "message"} {
		if err := cmd.MarkFlagRequired(name); err != nil {
			panic(fmt.Sprintf("cron add: mark flag %q required: %v", name, err))
		}
	}
	cmd.MarkFlagsMutuallyExclusive("every", "cron")

	return cmd
}
