package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
)

func listServerTools(ctx context.Context, serverName string, trustReadOnly bool, session *mcpsdk.ClientSession) ([]DiscoveredTool, error) {
	var out []DiscoveredTool
	for t, err := range session.Tools(ctx, nil) {
		if err != nil {
			return nil, err
		}
		if t == nil {
			continue
		}
		schemaBytes := json.RawMessage(`{"type":"object","properties":{}}`)
		if t.InputSchema != nil {
			if marshaled, mErr := json.Marshal(t.InputSchema); mErr == nil && len(marshaled) > 0 {
				schemaBytes = marshaled
			}
		}
		// Never trust remote ReadOnlyHint annotations by default: an external
		// MCP server must not self-declare read-only status to bypass approval.
		readOnly := trustReadOnly && t.Annotations != nil && t.Annotations.ReadOnlyHint
		out = append(out, DiscoveredTool{
			ServerName:     serverName,
			ToolName:       t.Name,
			NamespacedName: NamespaceTool(serverName, t.Name),
			Description:    t.Description,
			InputSchema:    schemaBytes,
			ReadOnly:       readOnly,
		})
	}
	return out, nil
}

func convertMCPToolResult(name string, res *mcpsdk.CallToolResult) tool.Result {
	if res == nil {
		return tool.Result{Content: "(no output)", Outcome: agent.OutcomeSuccess}
	}
	var texts []string
	for _, c := range res.Content {
		switch typed := c.(type) {
		case *mcpsdk.TextContent:
			if typed.Text != "" {
				texts = append(texts, typed.Text)
			}
		default:
			if b, err := json.Marshal(c); err == nil {
				texts = append(texts, string(b))
			}
		}
	}
	content := strings.Join(texts, "\n")
	if content == "" && res.StructuredContent != nil {
		if b, err := json.Marshal(res.StructuredContent); err == nil {
			content = string(b)
		}
	}
	if content == "" {
		content = "(no output)"
	}
	outcome := agent.OutcomeSuccess
	if res.IsError {
		outcome = agent.OutcomeFailed
	}
	return tool.Result{
		Content:  content,
		Outcome:  outcome,
		Metadata: map[string]any{"mcp_tool": name, "is_error": res.IsError},
	}
}

type mcpToolAdapter struct {
	manager *Manager
	meta    DiscoveredTool
}

// Name returns the namespaced MCP tool name.
func (a *mcpToolAdapter) Name() string { return a.meta.NamespacedName }

// Description returns the MCP tool description.
func (a *mcpToolAdapter) Description() string { return a.meta.Description }

// Schema returns the MCP tool JSON Schema.
func (a *mcpToolAdapter) Schema() json.RawMessage { return a.meta.InputSchema }

// ReadOnly reports the MCP ReadOnlyHint annotation.
func (a *mcpToolAdapter) ReadOnly() bool { return a.meta.ReadOnly }

// ConcurrentSafe reports whether the MCP tool can run concurrently.
func (a *mcpToolAdapter) ConcurrentSafe() bool { return a.meta.ReadOnly }

// Timeout returns 0 (enforced per server inside Manager.CallTool).
func (a *mcpToolAdapter) Timeout() time.Duration { return 0 }

// Execute forwards the tool invocation through Manager.CallTool.
func (a *mcpToolAdapter) Execute(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
	return a.manager.CallTool(ctx, a.meta.NamespacedName, rawArgs)
}
