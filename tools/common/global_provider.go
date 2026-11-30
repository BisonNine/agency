/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Package common exposes a shared "common" directory that agents can read from
// and write to. The directory is global (one per deployment, resolved by
// Config.ResolveCommonDir); the tools copy files between it and the calling
// agent's workspace. Per-agent access is gated by AgentConfig.SharesCommon.
package common

import (
	"go.bison9.com/agent/toolspec"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/tools"
	"go.bison9.com/agency/tools/files"
)

// GlobalProvider exposes the shared-directory tools through the transport-neutral
// global layer with BARE names ("list", "get", "put", "delete"). The aggregator
// mounts it under the "common" namespace, so the published names are
// "common_list" / "common_get" / "common_put" / "common_delete".
var GlobalProvider globalCommonProvider

type globalCommonProvider struct{}

// Namespace/Description/Available satisfy toolspec.HostMeta.
func (globalCommonProvider) Namespace() string { return "common" }

func (globalCommonProvider) Description() string {
	return "Shared common-directory read/write operations"
}

func (globalCommonProvider) Available(cfg any) (bool, string) { return true, "" }

func (globalCommonProvider) RegisterTools(deps toolspec.Deps) []toolspec.ToolDefinition {
	var (
		cd tools.ToolDeps
		c  *config.Config
	)
	if v, ok := deps.Host.(tools.ToolDeps); ok {
		cd = v
	}
	if v, ok := deps.Cfg.(*config.Config); ok {
		c = v
	}

	// Per-agent gate: an agent that does not share the common directory gets no
	// common tools at all. cd.AgentCfg is nil for the default agent (shares).
	if cd.AgentCfg != nil && !cd.AgentCfg.SharesCommon() {
		return nil
	}

	var (
		commonDir, workspace string
		reader               *files.Reader
		writer               = files.NewWriter(nil, "")
	)
	workspaceModes := config.Modes{Dir: config.DefaultDirMode, File: config.DefaultFileMode}
	commonModes := workspaceModes
	if c != nil {
		commonDir = c.ResolveCommonDir()
		workspace = cd.Workspace
		workspaceModes = c.AgentModes(workspace)
		commonModes = c.PermissionModes(config.AreaCommon)
		reader = files.NewReader(c, workspace)
		writer = files.NewWriter(c, workspace)
	}

	return []toolspec.ToolDefinition{
		{
			Name:         "list",
			Description:  "List files in the shared common directory (optionally under a subdir).",
			RawSchema:    listSchema,
			Category:     "common",
			DefaultAllow: new(true),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				return listCommon(commonDir, call.Args), nil
			},
		},
		{
			Name:         "get",
			Description:  "Copy a file from the shared common directory into this agent's write folder (files/ by default).",
			RawSchema:    getSchema,
			Category:     "common",
			DefaultAllow: new(true),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				return getCommon(commonDir, workspace, workspaceModes.File, writer, call.Args), nil
			},
		},
		{
			Name:         "put",
			Description:  "Copy a file from this agent's workspace into the shared common directory.",
			RawSchema:    putSchema,
			Category:     "common",
			DefaultAllow: new(true),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				return putCommon(commonDir, workspace, commonModes, reader, call.Args), nil
			},
		},
		// Not in the default set: deleting from the folder every agent shares
		// is granted per agent.
		{
			Name:         "delete",
			Description:  "Delete a file from the shared common directory.",
			RawSchema:    deleteSchema,
			Category:     "common",
			DefaultAllow: new(false),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				return deleteCommon(commonDir, call.Args), nil
			},
		},
	}
}

var listSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"subdir": map[string]any{
			"type":        "string",
			"description": "Optional subdirectory under the common directory to list.",
		},
	},
}

var getSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"name": map[string]any{
			"type":        "string",
			"description": "File name (or relative path) within the common directory to copy.",
		},
		"as": map[string]any{
			"type":        "string",
			"description": "Optional destination name (relative path) in the agent's write folder (files/ by default). Defaults to the source basename.",
		},
	},
	"required": []string{"name"},
}

var putSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"path": map[string]any{
			"type":        "string",
			"description": "Relative path of a file the agent may read with the file tools, to copy into the common directory.",
		},
		"as": map[string]any{
			"type":        "string",
			"description": "Optional destination name (relative path) within the common directory. Defaults to the source basename.",
		},
	},
	"required": []string{"path"},
}

var deleteSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"name": map[string]any{
			"type":        "string",
			"description": "File name (or relative path) within the common directory to delete.",
		},
	},
	"required": []string{"name"},
}
