/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package report

import (
	"context"
	"fmt"
	"path/filepath"

	mcpfusion "go.bison9.com/mcpfusion/fusion"

	"go.bison9.com/agency/app"
	"go.bison9.com/agency/classifier/classifierfs"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/internal/fusiontemplates"
)

func days(n int, zero string) string {
	if n <= 0 {
		return zero
	}
	return itoa(n) + " days"
}

func collectData(_ context.Context, cfg *config.Config, env Environment) Section {
	dd := dataDir(cfg, env)
	lg := cfg.Logging
	d := cfg.Agents.Defaults
	mem := d.Memory.Retention
	mc := cfg.Tools.MediaCleanup
	bh, bm := cfg.Backup.BackupAt()

	t := Table{Caption: "Storage", Columns: []string{"Data", "Location", "Settings"}}
	t.Rows = append(t.Rows,
		row("Config file", orValue(env.ConfigPath, unknown), "holds API keys and tokens in plain text"),
		row("Data directory", dd, ""),
		row("Logs", filepath.Join(dd, "logs"),
			"file "+onOff(lg.File)+", console "+onOff(lg.Console)+", level "+orValue(lg.Level, unknown)+
				", json "+onOff(lg.JSON)+", retention "+days(lg.RetentionDays, "forever")),
	)
	content := "off"
	if lg.LogMessageContent {
		content = "ON: inbound message text and API request/response bodies are written to the log"
		t.Highlight = append(t.Highlight, len(t.Rows))
	}
	t.Rows = append(t.Rows, row("Message content logging", filepath.Join(dd, "logs"), content))
	dumps := "refusals " + onOff(lg.DumpRefusals) + ", every response " + onOff(lg.DumpAll) +
		", failed compressions " + onOff(lg.DumpFailedCompressions)
	if lg.DumpAll {
		dumps = "EVERY LLM request and response is written to disk; " + dumps
		t.Highlight = append(t.Highlight, len(t.Rows))
	}
	t.Rows = append(t.Rows,
		row("LLM dumps (full prompts and replies)", filepath.Join(dd, "logs", "dumps"), dumps),
		row("Agent workspaces", cfg.BaseDir(), "one directory per agent: files/, skills/, tasks/, tmp/, sessions/, cogmem/"),
		row("Session archives", "<workspace>/sessions",
			"archive after "+days(d.ArchiveDays, "never by age")+" or "+itoa(d.ArchiveMessageCount)+" messages; "+
				"summaries kept "+days(d.SummaryRetentionDays, "forever")+", max "+itoa(d.SummaryMaxCount)+
				"; archived content capped at "+itoa(d.ArchiveContentMaxBytes)+" bytes (0 = unlimited)"),
		row("Cognitive memory", "<workspace>/cogmem",
			"event memories kept "+days(mem.EffectiveEventDays(), "forever")+", retired memories kept "+
				days(mem.EffectiveRetiredDays(), "forever")+"; export "+onOff(d.Memory.Export.Enabled)),
		row("Shared common directory", cfg.ResolveCommonDir(), "readable and writable by every agent that shares it"),
		row("Skills", cfg.SkillsPath(), ""),
		row("Character cards", cfg.CardsPath(), cardCount(cfg)),
		row("Classifiers", "<workspace>/"+classifierfs.BaseDirName, "definitions and run state per agent; processed items remembered "+
			days(cfg.Classifiers.Effective().ProcessedDays, "")),
		row("Shell job logs", "<workspace>/"+config.ShellJobsDir, "output of each shell job; kept "+
			days(cfg.Tools.Exec.Effective().JobLogDays, "")+" after the job ends; not in backups"),
		row("Cron store", filepath.Join(cfg.CronPath(), "jobs.json"), ""),
		row("Internal state", cfg.InternalPath(), app.ShortName()+"'s own state: service tokens, integration tokens, device pairing database, audit log"),
		row("Fusion", cfg.FusionPath(), "REST-API tool definitions; OAuth tokens in "+cfg.FusionTokensPath()),
		row("Fusion templates", cfg.FusionTemplatesPath(), "service definitions shipped with this version, refreshed at every start; "+
			"not loaded until copied or linked into "+cfg.FusionPath()),
		row("Fusion template updates", cfg.FusionPath(), fusionUpdateText(env.FusionUpdate)),
	)
	if len(env.FusionWarnings) > 0 {
		t.Highlight = append(t.Highlight, len(t.Rows))
	}
	t.Rows = append(t.Rows,
		row("Fusion config warnings", cfg.FusionPath(), fusionWarningsText(env.FusionWarnings)),
		row("Media store", "in-process registry of tool-produced files",
			"cleanup "+onOff(mc.Enabled)+", max age "+itoa(mc.MaxAge)+" min, every "+itoa(mc.Interval)+" min"),
		row("Backups", filepath.Join(dd, "backup"),
			onOff(cfg.Backup.IsEnabled())+fmt.Sprintf(", daily at %02d:%02d, retain %d days", bh, bm, cfg.Backup.BackupRetainDays())),
		row("External-message prefix (security.message_prefix)", "", prefixState(cfg.Security.MessagePrefix)),
	)

	return Section{
		Title: "Data",
		Notes: []string{
			"Where " + app.ShortName() + " keeps what it produces, and the retention that applies. Highlighted rows write " +
				"conversation content to disk beyond the session archive, or list Fusion config warnings to correct.",
		},
		Tables: []Table{t},
	}
}

// fusionUpdateText lists what this start did to the configs in the Fusion
// folder named like a shipped template, one per line.
func fusionUpdateText(u fusiontemplates.ConfigUpdate) string {
	lines := make([]string, 0, len(u.Replaced)+len(u.Updated)+len(u.Failed)+len(u.Links))
	for _, name := range u.Replaced {
		lines = append(lines, bullet+"replaced "+name+" by the shipped template; previous version in "+name+fusiontemplates.BackupSuffix)
	}
	for _, name := range u.Updated {
		lines = append(lines, bullet+"updated "+name+" to the shipped template; it held an earlier template, so "+
			name+fusiontemplates.BackupSuffix+" was left as it is")
	}
	for _, f := range u.Failed {
		lines = append(lines, bullet+"could not update "+f.Name+", left as it is: "+f.Err.Error())
	}
	for _, name := range u.Links {
		lines = append(lines, bullet+name+" is a link to a file that is not the shipped template; left as it is")
	}
	return joinLines(lines, "nothing replaced at this start") +
		"\nA file here named like a shipped template is replaced at start whenever the template differs. " +
		"A file you changed is kept as <name>" + fusiontemplates.BackupSuffix + " first (replacing an earlier one); " +
		"a file that still holds the template " + app.ShortName() + " left there is replaced without touching <name>" +
		fusiontemplates.BackupSuffix
}

// fusionWarningsText lists the warnings MCPFusion gave while loading the
// configs in the Fusion folder, one per line, each naming the file (by its
// name in the folder), the service or command group, the tool and the
// parameter.
func fusionWarningsText(warnings []mcpfusion.ConfigWarning) string {
	lines := make([]string, 0, len(warnings))
	for _, w := range warnings {
		w.File = filepath.Base(w.File)
		lines = append(lines, bullet+w.String())
	}
	return joinLines(lines, "none") +
		"\nA warning names a rule in a Fusion file that is ignored or does not fit its parameter; the file still loads. " +
		"Correct the file and restart " + app.ShortName() + "."
}

func prefixState(p string) string {
	if p == "" {
		return "none"
	}
	return "custom prefix (" + itoa(len(p)) + " characters)"
}
