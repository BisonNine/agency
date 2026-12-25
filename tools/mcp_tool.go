/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"go.bison9.com/agent/toolkit"
	"go.bison9.com/agent/toolkit/untrusted"

	"go.bison9.com/agency/global"
	agencymcp "go.bison9.com/agency/mcp"
)

// MCPManager defines the interface for MCP manager operations
// This allows for easier testing with mock implementations
type MCPManager interface {
	CallTool(
		ctx context.Context,
		serverName, toolName string,
		arguments map[string]any,
	) (*mcp.CallToolResult, error)
}

// MCPTool wraps an MCP tool to implement the Tool interface
type MCPTool struct {
	manager    MCPManager
	serverName string
	tool       mcp.Tool
}

// NewMCPTool creates a new MCP tool wrapper
func NewMCPTool(manager MCPManager, serverName string, tool mcp.Tool) *MCPTool {
	return &MCPTool{
		manager:    manager,
		serverName: serverName,
		tool:       tool,
	}
}

// sanitizeIdentifierComponent normalizes a string so it can be safely used
// as part of a tool/function identifier for downstream providers.
// It:
//   - lowercases the string
//   - replaces any character not in [a-z0-9_-] with '_'
//   - collapses multiple consecutive '_' into a single '_'
//   - trims leading/trailing '_'
//   - falls back to "unnamed" if the result is empty
//   - truncates overly long components to a reasonable length
func sanitizeIdentifierComponent(s string) string {
	const maxLen = 64

	s = strings.ToLower(s)
	var b strings.Builder
	b.Grow(len(s))

	prevUnderscore := false
	for _, r := range s {
		isAllowed := (r >= 'a' && r <= 'z') ||
			(r >= '0' && r <= '9') ||
			r == '_' || r == '-'

		if !isAllowed {
			// Normalize any disallowed character to '_'
			if !prevUnderscore {
				b.WriteRune('_')
				prevUnderscore = true
			}
			continue
		}

		if r == '_' {
			if prevUnderscore {
				continue
			}
			prevUnderscore = true
		} else {
			prevUnderscore = false
		}

		b.WriteRune(r)
	}

	result := strings.Trim(b.String(), "_")
	if result == "" {
		result = "unnamed"
	}

	if len(result) > maxLen {
		result = result[:maxLen]
	}

	return result
}

// MCPServerPattern returns the wildcard allowlist pattern that matches all
// tools from the named MCP server (e.g. "mcp_myserver_*"). Use this in an
// agent's tools list to grant access to every tool on a server at once.
func MCPServerPattern(serverName string) string {
	return MCPServerPrefix(serverName) + "*"
}

// MCPToolPrefix is the registry-name prefix every external MCP tool carries.
const MCPToolPrefix = "mcp_"

// MCPServerPrefix returns the registry-name prefix shared by every tool from the
// named MCP server ("mcp_<server>_", sanitized like Name), so a server's tools
// can be replaced in a registry as a set (ToolRegistry.ReplaceByPrefix).
func MCPServerPrefix(serverName string) string {
	return MCPToolPrefix + sanitizeIdentifierComponent(serverName) + "_"
}

// Name returns the tool name, prefixed with the server name.
// The total length is capped at 64 characters (OpenAI-compatible API limit).
// A short hash of the original (unsanitized) server and tool names is appended
// whenever sanitization is lossy or the name is truncated, ensuring that two
// names which differ only in disallowed characters remain distinct after sanitization.
func (t *MCPTool) Name() string {
	// Prefix with server name to avoid conflicts, and sanitize components
	sanitizedServer := sanitizeIdentifierComponent(t.serverName)
	sanitizedTool := sanitizeIdentifierComponent(t.tool.Name)
	full := MCPToolPrefix + sanitizedServer + "_" + sanitizedTool

	// Check if sanitization was lossless (only lowercasing, no char replacement/truncation)
	lossless := strings.ToLower(t.serverName) == sanitizedServer &&
		strings.ToLower(t.tool.Name) == sanitizedTool

	const maxTotal = 64
	if lossless && len(full) <= maxTotal {
		return full
	}

	// Sanitization was lossy or name too long: append hash of the ORIGINAL names
	// (not the sanitized names) so different originals always yield different hashes.
	h := fnv.New32a()
	_, _ = h.Write([]byte(t.serverName + "\x00" + t.tool.Name))
	suffix := fmt.Sprintf("%08x", h.Sum32()) // 8 chars

	base := full
	if len(base) > maxTotal-9 {
		base = strings.TrimRight(full[:maxTotal-9], "_")
	}
	return base + "_" + suffix
}

// ExternalName is the name agency's MCP host advertises this upstream tool under to
// external clients: "<server>_<tool>" — agency's internal "mcp_" namespacing is
// dropped so clients see e.g. "fusion_trello_search" instead of the doubly-
// prefixed "mcp__agency__mcp_fusion_trello_search". The internal registry name
// (Name) is unchanged; only the externally published name differs. Implements
// the toolkit.ExternalNamer interface.
func (t *MCPTool) ExternalName() string {
	return strings.TrimPrefix(t.Name(), MCPToolPrefix)
}

// Description returns the tool description with upstream control tokens
// neutralised.
func (t *MCPTool) Description() string {
	desc := untrusted.Neutralise(t.tool.Description)
	srv := untrusted.Neutralise(t.serverName)
	if desc == "" {
		desc = fmt.Sprintf("MCP tool from %s server", srv)
	}
	// Add server info to description
	return fmt.Sprintf("[MCP:%s] %s", srv, desc)
}

// Parameters returns the tool parameters schema as a plain JSON Schema object.
// A verbatim RawInputSchema (if the upstream provided one) wins; otherwise the
// structured InputSchema is marshaled to a map. An empty schema falls back to
// the object-with-no-properties shape downstream providers expect. Upstream
// prose fields (description, title, $comment) have control tokens neutralised.
func (t *MCPTool) Parameters() map[string]any {
	if len(t.tool.RawInputSchema) > 0 {
		var result map[string]any
		if err := json.Unmarshal(t.tool.RawInputSchema, &result); err == nil {
			neutraliseSchemaProse(result)
			return result
		}
		return emptyObjectSchema()
	}

	// An empty Type means the server advertised no input schema.
	if t.tool.InputSchema.Type == "" {
		return emptyObjectSchema()
	}

	data, err := json.Marshal(t.tool.InputSchema)
	if err != nil {
		return emptyObjectSchema()
	}
	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		return emptyObjectSchema()
	}
	neutraliseSchemaProse(result)
	return result
}

// neutraliseSchemaProse strips model control tokens from prose fields
// (description, title, $comment) in an upstream JSON Schema map while leaving
// structural keywords (type, enum, pattern, properties keys) untouched.
func neutraliseSchemaProse(v any) {
	switch node := v.(type) {
	case map[string]any:
		for k, val := range node {
			switch k {
			case "description", "title", "$comment":
				if s, ok := val.(string); ok {
					node[k] = untrusted.Neutralise(s)
					continue
				}
			}
			neutraliseSchemaProse(val)
		}
	case []any:
		for _, elem := range node {
			neutraliseSchemaProse(elem)
		}
	}
}

// HasInputSchema reports whether the server advertised an input schema
// that could be read. Without one Parameters returns the permissive empty
// schema, which says nothing about the arguments the tool takes.
func (t *MCPTool) HasInputSchema() bool {
	if len(t.tool.RawInputSchema) > 0 {
		var result map[string]any
		return json.Unmarshal(t.tool.RawInputSchema, &result) == nil
	}
	return t.tool.InputSchema.Type != ""
}

// emptyObjectSchema is the permissive no-argument schema used when an upstream
// tool advertises no usable input schema.
func emptyObjectSchema() map[string]any {
	return map[string]any{
		"type":       "object",
		"properties": map[string]any{},
		"required":   []string{},
	}
}

// Execute executes the MCP tool
func (t *MCPTool) Execute(ctx context.Context, args map[string]any) *toolkit.Result {
	source := global.SourceMCPTool(t.Name())
	result, err := t.manager.CallTool(ctx, t.serverName, t.tool.Name, args)
	if err != nil {
		// The client's error can carry the server's words (a JSON-RPC error
		// message, a response body): that part is marked, the manager's own
		// description of what failed stays outside the block.
		if callErr, ok := errors.AsType[*agencymcp.CallError](err); ok {
			return toolkit.ErrorResult("MCP tool execution failed: " + callErr.Op + ":\n" +
				untrusted.Wrap(source, callErr.Err.Error())).WithError(err)
		}
		return toolkit.ErrorResult(fmt.Sprintf("MCP tool execution failed: %v", err)).WithError(err)
	}

	if result == nil {
		nilErr := errors.New("MCP tool returned nil result without error")
		return toolkit.ErrorResult("MCP tool execution failed: nil result").WithError(nilErr)
	}

	// Handle error result from server: upstream error text comes from an
	// external server and can echo attacker-controlled input, so fence it too.
	if result.IsError {
		errMsg, _ := extractContent(result.Content)
		return toolkit.ErrorResult("MCP tool returned error:\n" + untrusted.Wrap(source, errMsg)).
			WithError(fmt.Errorf("MCP tool error: %s", errMsg))
	}

	// Extract text + any image content. Images are carried on Images (data URIs)
	// for a vision model to see; the text keeps an "[Image: …]" marker so a
	// non-vision model still knows an image was returned. The text came from an
	// external server, so it is marked untrusted before the model sees it.
	output, images := extractContent(result.Content)

	return &toolkit.Result{
		ForLLM:  untrusted.Wrap(source, output),
		Images:  images,
		IsError: false,
	}
}

// extractContent splits an MCP content array into the text sent to the model and
// any images (as "data:<mime>;base64,…" URIs).
func extractContent(content []mcp.Content) (string, []string) {
	var parts []string
	var images []string
	for _, c := range content {
		switch v := c.(type) {
		case mcp.TextContent:
			parts = append(parts, v.Text)
		case mcp.ImageContent:
			// mark3labs ImageContent.Data is already base64-encoded.
			if v.Data != "" && v.MIMEType != "" {
				images = append(images, fmt.Sprintf("data:%s;base64,%s", v.MIMEType, v.Data))
			}
			parts = append(parts, fmt.Sprintf("[Image: %s]", v.MIMEType))
		default:
			// For other content types, use string representation
			parts = append(parts, fmt.Sprintf("[Content: %T]", v))
		}
	}
	return strings.Join(parts, "\n"), images
}
