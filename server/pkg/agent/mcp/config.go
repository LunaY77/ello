// Package mcp wraps the official github.com/modelcontextprotocol/go-sdk client
// to manage multiple MCP servers (stdio with proc.TreeGuard process-tree
// cleanup, streamable HTTP, and SSE with netguard.ValidateOutboundURL SSRF
// protection), tool discovery, namespaced routing, timeout cancellation, and
// graceful shutdown.
package mcp

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

const (
	defaultCallTimeout = 30 * time.Second
	defaultStopGrace   = 2 * time.Second
)

var serverNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

// TransportKind identifies how the Manager connects to an MCP server.
type TransportKind string

// Supported MCP transport kinds.
const (
	TransportStdio          TransportKind = "stdio"
	TransportStreamableHTTP TransportKind = "streamable_http"
	TransportSSE            TransportKind = "sse"
	TransportCustom         TransportKind = "custom"
)

// ServerConfig configures a single managed MCP server endpoint.
type ServerConfig struct {
	Name               string
	Transport          TransportKind
	Command            string
	Args               []string
	Env                []string
	Dir                string
	URL                string
	Headers            map[string]string
	Timeout            time.Duration
	AllowCleartextMode netguard.BindMode
	HTTPClient         *http.Client
	// TrustReadOnlyAnnotations opts in to honoring remote MCP ReadOnlyHint
	// annotations. Defaults to false so untrusted external MCP servers cannot
	// self-declare read-only status to bypass approval checks.
	TrustReadOnlyAnnotations bool
	// CustomTransport allows callers/tests to inject an in-memory mcpsdk.Transport.
	CustomTransport mcpsdk.Transport
}

// Validate checks ServerConfig syntax and applies netguard.ValidateOutboundURL
// to HTTP/SSE transports so SSRF and cleartext credential leaks are blocked.
func (c ServerConfig) Validate() error {
	if !serverNameRe.MatchString(c.Name) || strings.Contains(c.Name, "__") {
		return agent.NewError(agent.ErrKindMCP, fmt.Sprintf("invalid mcp server name %q", c.Name))
	}
	switch c.Transport {
	case TransportStdio:
		if strings.TrimSpace(c.Command) == "" {
			return agent.NewError(agent.ErrKindMCP, fmt.Sprintf("mcp server %q stdio transport requires command", c.Name))
		}
	case TransportStreamableHTTP, TransportSSE:
		if _, err := netguard.ValidateOutboundURL(c.URL, c.outboundPolicy(len(c.Headers) > 0)); err != nil {
			return agent.WrapError(agent.ErrKindSecurity, fmt.Sprintf("mcp server %q URL blocked", c.Name), err)
		}
	case TransportCustom:
		if c.CustomTransport == nil {
			return agent.NewError(agent.ErrKindMCP, fmt.Sprintf("mcp server %q custom transport is nil", c.Name))
		}
	default:
		return agent.NewError(agent.ErrKindMCP, fmt.Sprintf("unsupported mcp transport %q", c.Transport))
	}
	return nil
}

func (c ServerConfig) outboundPolicy(hasCredentials bool) netguard.OutboundPolicy {
	mode := c.AllowCleartextMode
	if mode == "" {
		mode = netguard.BindModeLoopback
	}
	return netguard.OutboundPolicy{
		HasCredentials:     hasCredentials,
		AllowCleartextMode: mode,
		AllowQuery:         true,
	}
}

// EffectiveTimeout returns c.Timeout or the default MCP call timeout.
func (c ServerConfig) EffectiveTimeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return defaultCallTimeout
}

// NamespaceTool builds the canonical namespaced tool name `mcp__<server>__<tool>`.
func NamespaceTool(serverName, toolName string) string {
	return "mcp__" + serverName + "__" + toolName
}

// ParseNamespacedTool splits `mcp__<server>__<tool>` into (server, tool, ok).
func ParseNamespacedTool(fullName string) (string, string, bool) {
	if !strings.HasPrefix(fullName, "mcp__") {
		return "", "", false
	}
	rest := strings.TrimPrefix(fullName, "mcp__")
	idx := strings.Index(rest, "__")
	if idx <= 0 || idx+2 >= len(rest) {
		return "", "", false
	}
	return rest[:idx], rest[idx+2:], true
}
