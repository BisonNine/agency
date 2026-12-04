/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package mcpserver

import (
	"context"

	"go.bison9.com/agent/toolkit"
)

// wireTool is a fixture tool whose behaviour is a function of its call.
type wireTool struct {
	name, desc string
	params     map[string]any
	run        func(ctx context.Context, args map[string]any) *toolkit.Result
}

func (w *wireTool) Name() string               { return w.name }
func (w *wireTool) Description() string        { return w.desc }
func (w *wireTool) Parameters() map[string]any { return w.params }
func (w *wireTool) Execute(ctx context.Context, args map[string]any) *toolkit.Result {
	return w.run(ctx, args)
}

// wireExternal is a wireTool published under another name, as an upstream
// MCP tool is.
type wireExternal struct {
	wireTool
	external string
}

func (w *wireExternal) ExternalName() string { return w.external }

func wireText(s string) func(context.Context, map[string]any) *toolkit.Result {
	return func(context.Context, map[string]any) *toolkit.Result { return toolkit.NewResult(s) }
}
