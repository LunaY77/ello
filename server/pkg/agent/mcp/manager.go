package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/proc"
)

// DiscoveredTool captures a tool advertised by a connected MCP server.
type DiscoveredTool struct {
	ServerName     string
	ToolName       string
	NamespacedName string
	Description    string
	InputSchema    json.RawMessage
	ReadOnly       bool
}

type managedServer struct {
	cfg     ServerConfig
	client  *mcpsdk.Client
	session *mcpsdk.ClientSession
	guard   proc.TreeGuard
	cmd     *exec.Cmd
	stdin   io.Closer
	stdout  io.Closer
}

// Manager orchestrates connections, tool discovery, namespaced routing,
// timeout/cancellation handling, and graceful shutdown across multiple MCP servers.
type Manager struct {
	mu      sync.RWMutex
	servers map[string]*managedServer
	tools   map[string]DiscoveredTool
	closed  bool
	impl    *mcpsdk.Implementation
}

// NewManager creates an empty multi-server MCP Manager.
func NewManager(clientName, clientVersion string) *Manager {
	if clientName == "" {
		clientName = "ello-agent"
	}
	if clientVersion == "" {
		clientVersion = "1.0.0"
	}
	return &Manager{
		servers: make(map[string]*managedServer, 4),
		tools:   make(map[string]DiscoveredTool, 16),
		impl: &mcpsdk.Implementation{
			Name:    clientName,
			Version: clientVersion,
		},
	}
}

// Connect validates cfg, establishes an MCP client session (binding stdio
// subprocesses to proc.TreeGuard), discovers tools, and registers the server.
func (m *Manager) Connect(ctx context.Context, cfg ServerConfig) ([]DiscoveredTool, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	if m.closed {
		m.mu.RUnlock()
		return nil, agent.NewError(agent.ErrKindMCP, "mcp manager is closed")
	}
	if _, exists := m.servers[cfg.Name]; exists {
		m.mu.RUnlock()
		return nil, agent.NewError(agent.ErrKindMCP, fmt.Sprintf("mcp server %q already connected", cfg.Name))
	}
	m.mu.RUnlock()

	srv, err := m.dialServer(ctx, cfg)
	if err != nil {
		return nil, err
	}
	discovered, err := listServerTools(ctx, cfg.Name, srv.session)
	if err != nil {
		_ = closeManagedServer(ctx, srv)
		return nil, agent.WrapError(agent.ErrKindMCP, fmt.Sprintf("discover tools from %q", cfg.Name), err)
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = closeManagedServer(ctx, srv)
		return nil, agent.NewError(agent.ErrKindMCP, "mcp manager closed during connect")
	}
	m.servers[cfg.Name] = srv
	for _, dt := range discovered {
		m.tools[dt.NamespacedName] = dt
	}
	m.mu.Unlock()
	return discovered, nil
}

// ServerNames returns sorted names of currently connected MCP servers.
func (m *Manager) ServerNames() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	names := make([]string, 0, len(m.servers))
	for name := range m.servers {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// Tools returns a sorted snapshot of all discovered namespaced MCP tools.
func (m *Manager) Tools() []DiscoveredTool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]DiscoveredTool, 0, len(m.tools))
	for _, dt := range m.tools {
		out = append(out, dt)
	}
	slices.SortFunc(out, func(a, b DiscoveredTool) int {
		return strings.Compare(a.NamespacedName, b.NamespacedName)
	})
	return out
}

// CallTool routes a namespaced MCP tool call (`mcp__<server>__<tool>`) to its
// owning server with timeout and context cancellation enforcement.
func (m *Manager) CallTool(ctx context.Context, namespacedName string, rawArgs json.RawMessage) (tool.Result, error) {
	serverName, toolName, ok := ParseNamespacedTool(namespacedName)
	if !ok {
		return tool.Result{}, agent.NewError(agent.ErrKindMCP, fmt.Sprintf("invalid namespaced mcp tool %q", namespacedName))
	}
	m.mu.RLock()
	srv, exists := m.servers[serverName]
	m.mu.RUnlock()
	if !exists {
		return tool.Result{}, agent.NewError(agent.ErrKindMCP, fmt.Sprintf("mcp server %q is not connected", serverName))
	}

	var argsMap map[string]any
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &argsMap); err != nil {
			return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid mcp tool arguments JSON", err)
		}
	}
	callCtx, cancel := context.WithTimeout(ctx, srv.cfg.EffectiveTimeout())
	defer cancel()

	res, err := srv.session.CallTool(callCtx, &mcpsdk.CallToolParams{
		Name:      toolName,
		Arguments: argsMap,
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			return tool.Result{}, agent.WrapError(agent.ErrKindToolTimeout, fmt.Sprintf("mcp tool %s timed out", namespacedName), err)
		}
		return tool.Result{}, agent.WrapError(agent.ErrKindMCP, fmt.Sprintf("mcp tool %s failed", namespacedName), err)
	}
	return convertMCPToolResult(namespacedName, res), nil
}

// RegisterInto adapts every discovered MCP tool into tool.Tool and registers it into reg.
func (m *Manager) RegisterInto(reg *tool.Registry) error {
	if reg == nil {
		return fmt.Errorf("registry must not be nil")
	}
	for _, dt := range m.Tools() {
		if err := reg.Replace(&mcpToolAdapter{manager: m, meta: dt}); err != nil {
			return err
		}
	}
	return nil
}

// Disconnect closes a single MCP server session and terminates any stdio TreeGuard.
func (m *Manager) Disconnect(ctx context.Context, serverName string) error {
	m.mu.Lock()
	srv, exists := m.servers[serverName]
	if !exists {
		m.mu.Unlock()
		return nil
	}
	delete(m.servers, serverName)
	for k, dt := range m.tools {
		if dt.ServerName == serverName {
			delete(m.tools, k)
		}
	}
	m.mu.Unlock()
	return closeManagedServer(ctx, srv)
}

// Close gracefully disconnects every managed MCP server and reaps all stdio
// process trees. Calling Close multiple times is idempotent.
func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	toClose := make([]*managedServer, 0, len(m.servers))
	for _, srv := range m.servers {
		toClose = append(toClose, srv)
	}
	clear(m.servers)
	clear(m.tools)
	m.mu.Unlock()

	var errs []error
	for _, srv := range toClose {
		if err := closeManagedServer(ctx, srv); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (m *Manager) dialServer(ctx context.Context, cfg ServerConfig) (*managedServer, error) {
	client := mcpsdk.NewClient(m.impl, nil)
	switch cfg.Transport {
	case TransportStdio:
		return dialStdioServer(ctx, client, cfg)
	case TransportStreamableHTTP:
		httpClient := buildHTTPClient(cfg)
		transport := &mcpsdk.StreamableClientTransport{
			Endpoint:             cfg.URL,
			HTTPClient:           httpClient,
			DisableStandaloneSSE: true,
		}
		return dialTransport(ctx, client, cfg, transport)
	case TransportSSE:
		httpClient := buildHTTPClient(cfg)
		transport := &mcpsdk.SSEClientTransport{
			Endpoint:   cfg.URL,
			HTTPClient: httpClient,
		}
		return dialTransport(ctx, client, cfg, transport)
	case TransportCustom:
		return dialTransport(ctx, client, cfg, cfg.CustomTransport)
	default:
		return nil, agent.NewError(agent.ErrKindMCP, fmt.Sprintf("unsupported transport %q", cfg.Transport))
	}
}

func dialTransport(
	ctx context.Context,
	client *mcpsdk.Client,
	cfg ServerConfig,
	transport mcpsdk.Transport,
) (*managedServer, error) {
	dialCtx, cancel := context.WithTimeout(ctx, cfg.EffectiveTimeout())
	defer cancel()
	session, err := client.Connect(dialCtx, transport, nil)
	if err != nil {
		return nil, agent.WrapError(agent.ErrKindMCP, fmt.Sprintf("connect mcp server %q", cfg.Name), err)
	}
	return &managedServer{
		cfg:     cfg,
		client:  client,
		session: session,
	}, nil
}

func dialStdioServer(ctx context.Context, client *mcpsdk.Client, cfg ServerConfig) (*managedServer, error) {
	guard, err := proc.NewTreeGuard()
	if err != nil {
		return nil, agent.WrapError(agent.ErrKindMCP, "create process tree guard", err)
	}
	cmd := exec.Command(cfg.Command, cfg.Args...)
	if cfg.Dir != "" {
		cmd.Dir = cfg.Dir
	}
	if len(cfg.Env) > 0 {
		cmd.Env = append(os.Environ(), cfg.Env...)
	}
	guard.ConfigureCmd(cmd)

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		_ = guard.Close()
		return nil, agent.WrapError(agent.ErrKindMCP, "open mcp stdio stdin pipe", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		_ = guard.Close()
		return nil, agent.WrapError(agent.ErrKindMCP, "open mcp stdio stdout pipe", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		_ = guard.Close()
		return nil, agent.WrapError(agent.ErrKindMCP, fmt.Sprintf("start mcp stdio server %q", cfg.Name), err)
	}
	if err := guard.Attach(cmd.Process.Pid); err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = guard.Close()
		return nil, agent.WrapError(agent.ErrKindMCP, "attach mcp subprocess to TreeGuard", err)
	}

	transport := &mcpsdk.IOTransport{
		Reader: stdoutPipe,
		Writer: stdinPipe,
	}
	dialCtx, cancel := context.WithTimeout(ctx, cfg.EffectiveTimeout())
	defer cancel()
	session, err := client.Connect(dialCtx, transport, nil)
	if err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		_, _ = guard.Terminate(context.WithoutCancel(ctx), defaultStopGrace)
		_ = cmd.Wait()
		return nil, agent.WrapError(agent.ErrKindMCP, fmt.Sprintf("handshake mcp stdio server %q", cfg.Name), err)
	}
	return &managedServer{
		cfg:     cfg,
		client:  client,
		session: session,
		guard:   guard,
		cmd:     cmd,
		stdin:   stdinPipe,
		stdout:  stdoutPipe,
	}, nil
}

func closeManagedServer(ctx context.Context, srv *managedServer) error {
	if srv == nil {
		return nil
	}
	var errs []error
	if srv.session != nil {
		if err := srv.session.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if srv.stdin != nil {
		_ = srv.stdin.Close()
	}
	if srv.stdout != nil {
		_ = srv.stdout.Close()
	}
	if srv.guard != nil {
		termCtx := context.WithoutCancel(ctx)
		if _, err := srv.guard.Terminate(termCtx, defaultStopGrace); err != nil {
			errs = append(errs, err)
		}
	}
	if srv.cmd != nil {
		_ = srv.cmd.Wait()
	}
	return errors.Join(errs...)
}

func listServerTools(ctx context.Context, serverName string, session *mcpsdk.ClientSession) ([]DiscoveredTool, error) {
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
		readOnly := t.Annotations != nil && t.Annotations.ReadOnlyHint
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

type headerRoundTripper struct {
	base    http.RoundTripper
	headers map[string]string
}

// RoundTrip attaches configured static headers without mutating the caller's request.
func (h *headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	cloned := req.Clone(req.Context())
	for k, v := range h.headers {
		cloned.Header.Set(k, v)
	}
	return h.base.RoundTrip(cloned)
}

func buildHTTPClient(cfg ServerConfig) *http.Client {
	var baseClient *http.Client
	if cfg.HTTPClient != nil {
		cp := *cfg.HTTPClient
		baseClient = &cp
	} else {
		baseClient = &http.Client{Timeout: cfg.EffectiveTimeout()}
	}
	if len(cfg.Headers) == 0 {
		return baseClient
	}
	rt := baseClient.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	hdrs := make(map[string]string, len(cfg.Headers))
	for k, v := range cfg.Headers {
		hdrs[k] = v
	}
	baseClient.Transport = &headerRoundTripper{base: rt, headers: hdrs}
	return baseClient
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
