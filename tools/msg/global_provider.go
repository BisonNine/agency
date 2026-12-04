/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package msg

import (
	"go.bison9.com/agent/toolkit"
	"go.bison9.com/agent/toolspec"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/tools"
	"go.bison9.com/agency/tools/files"
)

// GlobalProvider exposes the msg tools through the transport-neutral global
// layer with BARE names ("send", "send_file"). The aggregator mounts it under
// the "msg" namespace, so the published names are "msg_send" / "msg_send_file".
// It reuses the existing MessageTool / SendFileTool logic and converts the
// result at the boundary, so behaviour is unchanged.
var GlobalProvider globalMsgProvider

type globalMsgProvider struct{}

// Namespace/Description/Available satisfy toolspec.HostMeta.
func (globalMsgProvider) Namespace() string   { return "msg" }
func (globalMsgProvider) Description() string { return "Message sending to users and channels" }

func (globalMsgProvider) Available(cfg any) (bool, string) { return true, "" }

func (globalMsgProvider) RegisterTools(deps toolspec.Deps) []toolspec.ToolDefinition {
	// Recover the real config and Agency host deps. Enumeration (Describe) passes a
	// zero Deps; handlers are never called then, so nil recovery is safe.
	var c *config.Config
	if v, ok := deps.Cfg.(*config.Config); ok {
		c = v
	}
	var cd tools.ToolDeps
	if v, ok := deps.Host.(tools.ToolDeps); ok {
		cd = v
	}

	// Metadata is derived from zero-value instances; neither Description() nor
	// Parameters() dereference any fields, so this is safe.
	sendDesc := (&MessageTool{}).Description()
	sendSchema := (&MessageTool{}).Parameters()
	sendFileDesc := (&SendFileTool{}).Description()
	sendFileSchema := (&SendFileTool{}).Parameters()

	// msg_send: shared pre-built instance passed via deps.Host (may be nil if not
	// yet wired). Its concrete type is *MessageTool, but it is handed to us as a
	// toolkit.Tool, so we delegate through the Tool interface.

	// msg_send_file: construct the real instance only when real config is
	// present. It reads with the file tools' permissions for this workspace
	// (a clone's is its source's), only for an agent granted a file-reading
	// tool, and sends through the agent loop.
	var sendFile *SendFileTool
	if c != nil {
		sendFile = NewSendFileTool(
			files.NewReader(c, cd.Workspace),
			CanReadFiles(cd.AgentCfg),
			c.Agents.Defaults.GetMaxMediaSize(),
			cd.Files,
		)
	}

	return []toolspec.ToolDefinition{
		{
			Name:         "send",
			Description:  sendDesc,
			RawSchema:    sendSchema,
			Category:     "communication",
			DefaultAllow: new(true),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				if cd.MessageTool == nil {
					return &toolspec.Result{IsError: true, ForLLM: "message tool not available"}, nil
				}
				return toolkit.ResultToSpec(cd.MessageTool.Execute(call.Ctx, call.Args)), nil
			},
		},
		{
			Name:         "send_file",
			Description:  sendFileDesc,
			RawSchema:    sendFileSchema,
			Category:     "communication",
			DefaultAllow: new(true),
			Handler: func(call *toolspec.ToolCall) (*toolspec.Result, error) {
				if sendFile == nil {
					return &toolspec.Result{IsError: true, ForLLM: "send_file tool not available"}, nil
				}
				return toolkit.ResultToSpec(sendFile.Execute(call.Ctx, call.Args)), nil
			},
		},
	}
}
