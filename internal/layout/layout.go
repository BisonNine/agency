/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Package layout prepares the data directory (AGENCY_HOME) at start by creating
// the directories agency owns.
//
// The layout, by purpose:
//
//	internal/  agency's own state nobody edits (token stores, the device database, audit.db, agency.pid, agency.lock)
//	cli/       working directory for CLI providers whose model sets no workspace
//	skills/    shared skills every agent can use
//	common/    shared directory for the common_* tools (unless agents.common_dir is set)
//	bin/       the operator's scripts and binaries (files there keep their execute bits)
//	fusion-templates/  the Fusion service definitions shipped with this version (never loaded)
package layout

import (
	"os"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/internal/fusiontemplates"
	"go.bison9.com/agency/logger"
)

// chmod is os.Chmod; a variable so tests can make it fail.
var chmod = os.Chmod

// Prepare creates internal/, bin/, cli/, skills/, cards/ and the common
// directory under the data directory when they are missing, each with exactly
// its area's folder mode (security.permissions): internal/ the secrets', bin/
// the bin area's, the common directory the common area's, the others the
// default area's. It runs at every start, before anything opens the files
// they hold. An existing directory is left to perms.Enforce. It then
// refreshes fusion-templates/ to the templates this binary ships
// (refreshFusionTemplates). Problems are logged; none stops the start.
func Prepare(cfg *config.Config) {
	if cfg.DataDir() == "" {
		return
	}
	dirMode := cfg.PermissionModes(config.AreaDefault).Dir
	for dir, mode := range map[string]os.FileMode{
		cfg.InternalPath():     cfg.PermissionModes(config.AreaSecrets).Dir,
		cfg.BinPath():          cfg.PermissionModes(config.AreaBin).Dir,
		cfg.CLIPath():          dirMode,
		cfg.SkillsPath():       dirMode,
		cfg.CardsPath():        dirMode,
		cfg.ResolveCommonDir(): cfg.PermissionModes(config.AreaCommon).Dir,
	} {
		if _, err := os.Stat(dir); err == nil {
			continue
		}
		if err := os.MkdirAll(dir, mode); err != nil {
			logger.WarnCF("layout", "Cannot create a data directory", map[string]any{"path": dir, "error": err.Error()})
			continue
		}
		// MkdirAll's mode is narrowed by the umask; the folder takes exactly
		// its configured one.
		if err := chmod(dir, mode); err != nil {
			logger.WarnCF("layout", "Cannot set a data directory's mode", map[string]any{"path": dir, "error": err.Error()})
		}
	}
	refreshFusionTemplates(cfg)
}

// refreshFusionTemplates makes fusion-templates/ hold exactly the templates
// this binary ships, with the default area's modes. Because it runs at every
// start, every route that installs or replaces the binary (the Debian
// package, `agency install`, `agency upgrade`, a copied binary) refreshes the
// folder when the new version first starts. A start that finds the folder
// current writes nothing.
func refreshFusionTemplates(cfg *config.Config) {
	m := cfg.PermissionModes(config.AreaDefault)
	ch, err := fusiontemplates.Refresh(cfg.FusionTemplatesPath(), m.Dir, m.File)
	if err != nil {
		logger.WarnCF("layout", "Cannot refresh the Fusion templates", map[string]any{"path": cfg.FusionTemplatesPath(), "error": err.Error()})
	}
	if !ch.Empty() {
		logger.InfoCF("layout", "Fusion templates refreshed", map[string]any{
			"path": cfg.FusionTemplatesPath(), "written": ch.Written, "removed": ch.Removed,
		})
	}
}
