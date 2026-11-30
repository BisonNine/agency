/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package cron

import (
	"fmt"
	"time"

	"go.bison9.com/agency/cron"
)

const maxMessageDisplay = 80

func cronListCmd(storePath string) {
	cs := cron.NewCronService(storePath, nil)
	jobs := cs.ListJobs(true) // Show all jobs, including disabled

	if len(jobs) == 0 {
		fmt.Println("No scheduled jobs.")
		return
	}

	fmt.Println("Scheduled Jobs:")
	fmt.Println()
	for _, job := range jobs {
		var schedule string
		if job.Schedule.Kind == "every" && job.Schedule.EveryMS != nil {
			schedule = fmt.Sprintf("every %ds", *job.Schedule.EveryMS/1000)
		} else if job.Schedule.Kind == "cron" {
			schedule = job.Schedule.Expr
		} else if job.Schedule.Kind == cron.KindListen {
			schedule = "listen (continuous)"
		} else {
			schedule = "one-time"
		}

		nextRun := "scheduled"
		if job.State.NextRunAtMS != nil {
			nextTime := time.UnixMilli(*job.State.NextRunAtMS)
			nextRun = nextTime.Format("2006-01-02 15:04")
		}

		status := "enabled"
		if !job.Enabled {
			status = "disabled"
		}

		agent := job.AgentID
		if agent == "" {
			agent = "(operator/legacy)"
		}
		fmt.Printf("  %s (%s)\n", job.Name, job.ID)
		fmt.Printf("    Agent:    %s\n", agent)
		fmt.Printf("    Schedule: %s\n", schedule)
		fmt.Printf("    Status:   %s\n", status)
		fmt.Printf("    Next run: %s\n", nextRun)
		fmt.Printf("    Channel:  %s\n", job.Payload.Channel)
		fmt.Printf("    To:       %s\n", job.Payload.To)
		if job.Payload.PeerKind == "direct" {
			fmt.Printf("    PeerKind: direct\n")
		}
		if job.Payload.Command != "" {
			fmt.Printf("    Command:  %s\n", job.Payload.Command)
		} else {
			msg := job.Payload.Message
			if len(msg) > maxMessageDisplay {
				msg = msg[:maxMessageDisplay] + "..."
			}
			fmt.Printf("    Message:  %s\n", msg)
		}
		fmt.Printf("\n")
	}
}

func cronRemoveCmd(storePath, jobID string) {
	cs := cron.NewCronService(storePath, nil)
	removed, err := cs.RemoveJob(jobID)
	if err != nil {
		fmt.Printf("✗ Failed to remove job %s: %v\n", jobID, err)
	} else if removed {
		fmt.Printf("✓ Removed job %s\n", jobID)
	} else {
		fmt.Printf("✗ Job %s not found\n", jobID)
	}
}

func cronSetJobEnabled(storePath, jobID string, enabled bool) {
	cs := cron.NewCronService(storePath, nil)
	job, err := cs.EnableJob(jobID, enabled)
	if err != nil {
		fmt.Printf("✗ Failed to update job %s: %v\n", jobID, err)
	} else if job != nil {
		state := "enabled"
		if !enabled {
			state = "disabled"
		}
		fmt.Printf("✓ Job '%s' %s\n", job.Name, state)
	} else {
		fmt.Printf("✗ Job %s not found\n", jobID)
	}
}
