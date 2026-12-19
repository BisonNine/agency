/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package files

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.bison9.com/agent/toolkit"
	"go.bison9.com/agent/toolspec"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/tools"
)

// GlobalProvider exposes the filesystem tools through the transport-neutral
// global layer with BARE names ("read", "write", "list", "edit", "append",
// "copy"). The aggregator mounts it under the "file" namespace, so the published
// names are "file_read_bytes" / "file_write" / etc. It reuses the existing tool logic
// (mirroring filesProvider.Build's construction exactly) and converts the result
// at the boundary, so behaviour is unchanged.
var GlobalProvider globalFilesProvider

type globalFilesProvider struct{}

// Namespace/Description/Available satisfy toolspec.HostMeta.
func (globalFilesProvider) Namespace() string   { return "file" }
func (globalFilesProvider) Description() string { return "File read/write/list/edit operations" }

func (globalFilesProvider) Available(cfg any) (bool, string) { return true, "" }

func (globalFilesProvider) RegisterTools(deps toolspec.Deps) []toolspec.ToolDefinition {
	// Construct the real tool instances only when real config is present.
	// Enumeration (Describe) passes a zero Deps; handlers are never called then,
	// so leaving the instances nil is safe.
	var (
		c  *config.Config
		cd tools.ToolDeps
	)
	if v, ok := deps.Cfg.(*config.Config); ok {
		c = v
	}
	if v, ok := deps.Host.(tools.ToolDeps); ok {
		cd = v
	}

	var (
		readBytes   *ReadFileTool
		readLines   *ReadFileTool
		viewImage   *ViewImageTool
		write       *WriteFileTool
		list        *ListDirTool
		edit        *EditFileTool
		apnd        *AppendFileTool
		cp          *CopyFileTool
		del         *DeleteFileTool
		mv          *MoveFileTool
		mkdir       *MkdirTool
		rmdir       *RmdirTool
		count       *CountFileTool
		searchLines *SearchFilesTool
		searchBytes *SearchFilesTool
		glob        *GlobTool
		rangeTools  map[string]*rangeEditTool
	)

	if c != nil {
		// Mirror filesProvider.Build's construction logic exactly so behaviour
		// is preserved. The bridge + agent allowlist handle gating, so we
		// construct ALL six tools here (no isToolAllowed gate).
		workspace := cd.Workspace
		restrict := c.Agents.Defaults.RestrictToWorkspace
		// Shared with tools/files.Reader (cogmem attachments) so tools and
		// non-tool readers enforce one identical read policy.
		readRestrict, allowReadPaths := ReadPolicy(c)
		allowWritePaths := compilePatterns(c.Tools.AllowWritePaths)

		maxReadFileSize := c.Tools.ReadFile.MaxReadFileSize

		// Writes are confined to <workspace>/<writeSubdir> (default "files") when
		// restriction is on; reads remain workspace-wide. Ensure the subdir exists
		// so the agent has somewhere to write.
		writeSubdir := c.Agents.Defaults.WorkspaceWriteSubdir
		if restrict && writeSubdir != "" && workspace != "" {
			if err := modePolicy().MkdirAll(filepath.Join(workspace, writeSubdir)); err != nil {
				logger.WarnCF("tools", "failed to create workspace write subdir", map[string]any{
					"path":  filepath.Join(workspace, writeSubdir),
					"error": err.Error(),
				})
			}
		}

		// Confine agent reads to the configured workspace subdirs (default
		// files/ + skills/). Process-wide policy consulted by buildFs; empty
		// restores legacy workspace-wide reads. When a scope is active, always
		// include tasks/ — spawn callbacks point the agent at
		// tasks/<uuid>-results.json, so it must be readable regardless of the
		// configured read subdirs (read-only; writes stay confined to the write
		// subdir, so the agent cannot tamper with task state).
		if readRestrict {
			SetReadScopeSubdirs(effectiveReadSubdirs(c.Agents.Defaults.WorkspaceReadSubdirs))
		}

		// The agent's allowed folders, plus <workspace>/maestro when the suite
		// is on. Must be registered before constructing the tools, which
		// capture their fileSystem at build time.
		SetAllowedFoldersForWorkspace(workspace, agentFolders(cd.AgentCfg, workspace, c.MaestroOn(cd.AgentCfg)))

		readBytes = NewReadFileTool(workspace, readRestrict, maxReadFileSize, allowReadPaths)
		readLines = NewReadLinesTool(workspace, readRestrict, maxReadFileSize, allowReadPaths)
		viewImage = NewViewImageTool(workspace, readRestrict, allowReadPaths)
		count = NewCountFileTool(workspace, readRestrict, allowReadPaths)
		searchLines = NewSearchLinesTool(workspace, readRestrict, allowReadPaths)
		searchBytes = NewSearchBytesTool(workspace, readRestrict, allowReadPaths)
		glob = NewGlobTool(workspace, readRestrict, allowReadPaths)
		write = NewWriteFileToolScoped(workspace, restrict, writeSubdir, allowWritePaths)
		list = NewListDirTool(workspace, readRestrict, allowReadPaths)
		edit = NewEditFileToolScoped(workspace, restrict, writeSubdir, allowWritePaths)
		apnd = NewAppendFileToolScoped(workspace, restrict, writeSubdir, allowWritePaths)
		cp = NewCopyFileToolScoped(workspace, restrict, writeSubdir, allowWritePaths)
		del = NewDeleteFileToolScoped(workspace, restrict, writeSubdir, allowWritePaths)
		mv = NewMoveFileToolScoped(workspace, restrict, writeSubdir, allowWritePaths)
		mkdir = NewMkdirToolScoped(workspace, restrict, writeSubdir, allowWritePaths)
		rmdir = NewRmdirToolScoped(workspace, restrict, writeSubdir, allowWritePaths)
		rangeTools = map[string]*rangeEditTool{}
		for _, op := range []string{"edit", "insert", "delete"} {
			for _, unit := range []string{"lines", "bytes"} {
				rangeTools[op+"_"+unit] = newRangeEditTool(op, unit, workspace, restrict, writeSubdir, allowWritePaths)
			}
		}
	}

	// rangeDef builds a ToolDefinition for one range-edit tool. The handler closes
	// over rangeTools[key]; schema/description use a config-free probe instance.
	rangeDef := func(op, unit string) toolspec.ToolDefinition {
		key := op + "_" + unit
		probe := &rangeEditTool{op: op, unit: unit}
		return toolspec.ToolDefinition{
			Name:        key, // namespace "file" → file_<op>_<unit>
			Description: probe.Description(),
			RawSchema:   probe.Parameters(),
			Category:    "filesystem",
			// Byte-addressed edit tools are edge-case; most assistants work in text
			// (line-addressed). Default them off, enableable per agent.
			DefaultAllow: new(unit != "bytes"),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				rt := rangeTools[key]
				if rt == nil {
					return toolkit.ResultToSpec(toolkit.ErrorResult("file edit is not available")), nil
				}
				return toolkit.ResultToSpec(rt.Execute(call.Ctx, call.Args)), nil
			},
		}
	}

	defs := []toolspec.ToolDefinition{
		{
			Name:        "read_bytes",
			Description: (&ReadFileTool{lineMode: false}).Description(),
			RawSchema:   readBytesSchema,
			Category:    "filesystem",
			// Edge-case; file_read_lines is the default. Enableable per agent.
			DefaultAllow: new(false),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				return toolkit.ResultToSpec(readBytes.Execute(call.Ctx, call.Args)), nil
			},
		},
		{
			Name:         "read_lines",
			Description:  (&ReadFileTool{lineMode: true}).Description(),
			RawSchema:    readLinesSchema,
			Category:     "filesystem",
			DefaultAllow: new(true),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				return toolkit.ResultToSpec(readLines.Execute(call.Ctx, call.Args)), nil
			},
		},
		{
			Name:         "count",
			Description:  (&CountFileTool{}).Description(),
			RawSchema:    (&CountFileTool{}).Parameters(),
			Category:     "filesystem",
			DefaultAllow: new(true),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				return toolkit.ResultToSpec(count.Execute(call.Ctx, call.Args)), nil
			},
		},
		{
			Name:         "view_image",
			Description:  (&ViewImageTool{}).Description(),
			RawSchema:    (&ViewImageTool{}).Parameters(),
			Category:     "filesystem",
			DefaultAllow: new(true),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				return toolkit.ResultToSpec(viewImage.Execute(call.Ctx, call.Args)), nil
			},
		},
		{
			Name:         "write",
			Description:  (&WriteFileTool{}).Description(),
			RawSchema:    (&WriteFileTool{}).Parameters(),
			Category:     "filesystem",
			DefaultAllow: new(true),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				return toolkit.ResultToSpec(write.Execute(call.Ctx, call.Args)), nil
			},
		},
		{
			Name:         "list",
			Description:  (&ListDirTool{}).Description(),
			RawSchema:    (&ListDirTool{}).Parameters(),
			Category:     "filesystem",
			DefaultAllow: new(true),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				return toolkit.ResultToSpec(list.Execute(call.Ctx, call.Args)), nil
			},
		},
		{
			Name:         "search_lines",
			Description:  (&SearchFilesTool{byteMode: false}).Description(),
			RawSchema:    (&SearchFilesTool{byteMode: false}).Parameters(),
			Category:     "filesystem",
			DefaultAllow: new(true),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				if searchLines == nil {
					return toolkit.ResultToSpec(toolkit.ErrorResult("file search is not available")), nil
				}
				return toolkit.ResultToSpec(searchLines.Execute(call.Ctx, call.Args)), nil
			},
		},
		{
			Name:        "glob",
			Description: (&GlobTool{}).Description(),
			RawSchema:   (&GlobTool{}).Parameters(),
			Category:    "filesystem",
			// Part of the coding tools; not in the default set.
			DefaultAllow: new(false),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				if glob == nil {
					return toolkit.ResultToSpec(toolkit.ErrorResult("file glob is not available")), nil
				}
				return toolkit.ResultToSpec(glob.Execute(call.Ctx, call.Args)), nil
			},
		},
		{
			Name:        "search_bytes",
			Description: (&SearchFilesTool{byteMode: true}).Description(),
			RawSchema:   (&SearchFilesTool{byteMode: true}).Parameters(),
			Category:    "filesystem",
			// Edge-case; file_search_lines is the default. Enableable per agent.
			DefaultAllow: new(false),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				if searchBytes == nil {
					return toolkit.ResultToSpec(toolkit.ErrorResult("file search is not available")), nil
				}
				return toolkit.ResultToSpec(searchBytes.Execute(call.Ctx, call.Args)), nil
			},
		},
		{
			Name:         "edit",
			Description:  (&EditFileTool{}).Description(),
			RawSchema:    (&EditFileTool{}).Parameters(),
			Category:     "filesystem",
			DefaultAllow: new(true),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				return toolkit.ResultToSpec(edit.Execute(call.Ctx, call.Args)), nil
			},
		},
		{
			Name:         "append",
			Description:  (&AppendFileTool{}).Description(),
			RawSchema:    (&AppendFileTool{}).Parameters(),
			Category:     "filesystem",
			DefaultAllow: new(true),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				return toolkit.ResultToSpec(apnd.Execute(call.Ctx, call.Args)), nil
			},
		},
		{
			Name:         "copy",
			Description:  (&CopyFileTool{}).Description(),
			RawSchema:    (&CopyFileTool{}).Parameters(),
			Category:     "filesystem",
			DefaultAllow: new(true),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				return toolkit.ResultToSpec(cp.Execute(call.Ctx, call.Args)), nil
			},
		},
		rangeDef("edit", "lines"),
		rangeDef("edit", "bytes"),
		rangeDef("insert", "lines"),
		rangeDef("insert", "bytes"),
		rangeDef("delete", "lines"),
		rangeDef("delete", "bytes"),
		{
			Name:         "delete",
			Description:  (&DeleteFileTool{}).Description(),
			RawSchema:    (&DeleteFileTool{}).Parameters(),
			Category:     "filesystem",
			DefaultAllow: new(true),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				return toolkit.ResultToSpec(del.Execute(call.Ctx, call.Args)), nil
			},
		},
		{
			Name:         "move",
			Description:  (&MoveFileTool{}).Description(),
			RawSchema:    (&MoveFileTool{}).Parameters(),
			Category:     "filesystem",
			DefaultAllow: new(true),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				return toolkit.ResultToSpec(mv.Execute(call.Ctx, call.Args)), nil
			},
		},
		{
			Name:         "mkdir",
			Description:  (&MkdirTool{}).Description(),
			RawSchema:    (&MkdirTool{}).Parameters(),
			Category:     "filesystem",
			DefaultAllow: new(true),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				return toolkit.ResultToSpec(mkdir.Execute(call.Ctx, call.Args)), nil
			},
		},
		{
			Name:         "rmdir",
			Description:  (&RmdirTool{}).Description(),
			RawSchema:    (&RmdirTool{}).Parameters(),
			Category:     "filesystem",
			DefaultAllow: new(true),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				return toolkit.ResultToSpec(rmdir.Execute(call.Ctx, call.Args)), nil
			},
		},
	}
	// Every tool that changes something runs alone in the batch of calls a
	// model makes in one response: see changesFiles.
	for i := range defs {
		defs[i].Exclusive = changesFiles[defs[i].Name]
	}
	return defs
}

// changesFiles are the file tools (bare names) that change a file or a
// folder. Each is exclusive (toolspec.ToolDefinition.Exclusive): the agent
// loop starts it after the earlier calls of the batch have ended and starts
// no later call until it has ended. Changes therefore apply in the order the
// model gave them, and a read or a search in the same batch sees the files
// before or after a change, never part-way. The per-file lock (lockFiles)
// still covers the calls of other turns.
var changesFiles = map[string]bool{
	"write": true, "edit": true, "append": true,
	"edit_lines": true, "edit_bytes": true,
	"insert_lines": true, "insert_bytes": true,
	"delete_lines": true, "delete_bytes": true,
	"copy": true, "delete": true, "move": true,
	"mkdir": true, "rmdir": true,
}

// readBytesSchema is the static JSON Schema for file_read_bytes. A properly
// constructed ReadFileTool embeds its maxSize as the "length" default; this
// literal uses MaxReadFileSize to match that for enumeration (zero Deps).
var readBytesSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"path": map[string]any{
			"type":        "string",
			"description": "Path to the file to read.",
		},
		"offset": map[string]any{
			"type":        "integer",
			"description": "Byte offset to start reading from.",
			"default":     0,
		},
		"length": map[string]any{
			"type":        "integer",
			"description": "Maximum number of bytes to read.",
			"default":     int64(MaxReadFileSize),
		},
	},
	"required": []string{"path"},
}

// readLinesSchema is the static JSON Schema for file_read_lines.
var readLinesSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"path": map[string]any{
			"type":        "string",
			"description": "Path to the file to read.",
		},
		"start_line": map[string]any{
			"type":        "integer",
			"description": "1-based line to start from (default 1).",
			"default":     1,
		},
		"line_count": map[string]any{
			"type":        "integer",
			"description": "Number of lines to read from start_line (default 250). Still capped to the byte limit.",
			"default":     defaultReadLineCount,
		},
	},
	"required": []string{"path"},
}

// agentFolders returns the folders an agent's file tools may use besides its
// workspace scope: each allowed folder that is an existing directory (others
// are skipped with a WARN naming the agent and the path, so one broken entry
// cannot take the agent down) and, with maestro (the module and the agent's
// own switch both on, Config.MaestroOn), <workspace>/maestro, created if
// needed.
func agentFolders(agentCfg *config.AgentConfig, workspace string, maestro bool) []string {
	if agentCfg == nil {
		return nil
	}
	var out []string
	for _, f := range agentCfg.AllowedFolders {
		if !filepath.IsAbs(strings.TrimSpace(f.Path)) {
			logger.WarnCF("tools", "skipping allowed folder: not an absolute path",
				map[string]any{"agent": agentCfg.ID, "path": f.Path})
		}
	}
	for _, p := range agentCfg.AllowedFolderPaths() {
		info, err := os.Stat(p)
		if err != nil || !info.IsDir() {
			logger.WarnCF("tools", "skipping allowed folder: not an existing directory",
				map[string]any{"agent": agentCfg.ID, "path": p})
			continue
		}
		out = append(out, p)
	}
	if maestro && strings.TrimSpace(workspace) != "" {
		base := config.MaestroDataDir(workspace)
		if err := modePolicy().MkdirAll(base); err != nil {
			logger.WarnCF("tools", "failed to create maestro data dir", map[string]any{
				"path":  base,
				"error": err.Error(),
			})
		} else {
			out = append(out, base)
		}
	}
	return out
}

// effectiveReadSubdirs returns the read scope for the configured subdirs: the
// configured list plus config.AlwaysReadableWorkspaceDirs (read-only: writes
// stay confined to the write subdir). An empty list stays empty (reads
// are workspace-wide, so nothing needs adding).
func effectiveReadSubdirs(configured []string) []string {
	if len(configured) == 0 {
		return configured
	}
	subdirs := configured
	for _, name := range config.AlwaysReadableWorkspaceDirs {
		subdirs = appendIfMissing(subdirs, name)
	}
	return subdirs
}

// appendIfMissing returns subdirs with name appended if not already present.
func appendIfMissing(subdirs []string, name string) []string {
	if slices.Contains(subdirs, name) {
		return subdirs
	}
	return append(append([]string(nil), subdirs...), name)
}
