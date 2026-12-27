package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"

	"github.com/bytedance/gopkg/util/gopool"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/envguard"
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
	mu         sync.RWMutex
	servers    map[string]*managedServer
	connecting map[string]struct{}
	tools      map[string]DiscoveredTool
	closed     bool
	impl       *mcpsdk.Implementation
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
		servers:    make(map[string]*managedServer, 4),
		connecting: make(map[string]struct{}, 4),
		tools:      make(map[string]DiscoveredTool, 16),
		impl: &mcpsdk.Implementation{
			Name:    clientName,
			Version: clientVersion,
		},
	}
}

// Connect validates cfg, establishes an MCP client session (binding stdio
// subprocesses to proc.TreeGuard), discovers tools, and registers the server.
// Concurrent Connect calls for the same server name are rejected atomically to
// prevent duplicate subprocesses or TreeGuard leaks.
func (m *Manager) Connect(ctx context.Context, cfg ServerConfig) ([]DiscoveredTool, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, agent.NewError(agent.ErrKindMCP, "mcp manager is closed")
	}
	if _, exists := m.servers[cfg.Name]; exists {
		m.mu.Unlock()
		return nil, agent.NewError(agent.ErrKindMCP, fmt.Sprintf("mcp server %q already connected", cfg.Name))
	}
	if _, busy := m.connecting[cfg.Name]; busy {
		m.mu.Unlock()
		return nil, agent.NewError(agent.ErrKindMCP, fmt.Sprintf("mcp server %q is already connecting", cfg.Name))
	}
	m.connecting[cfg.Name] = struct{}{}
	m.mu.Unlock()

	committed := false
	defer func() {
		if !committed {
			m.mu.Lock()
			delete(m.connecting, cfg.Name)
			m.mu.Unlock()
		}
	}()

	srv, err := m.dialServer(ctx, cfg)
	if err != nil {
		return nil, err
	}
	discovered, err := listServerTools(ctx, cfg.Name, cfg.TrustReadOnlyAnnotations, srv.session)
	if err != nil {
		_ = closeManagedServer(ctx, srv)
		return nil, agent.WrapError(agent.ErrKindMCP, fmt.Sprintf("discover tools from %q", cfg.Name), err)
	}

	m.mu.Lock()
	delete(m.connecting, cfg.Name)
	committed = true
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
	// Detach from dial ctx so proc.TreeGuard.Terminate owns subprocess teardown.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), cfg.Command, cfg.Args...)
	if cfg.Dir != "" {
		cmd.Dir = cfg.Dir
	}
	// Always pass a sanitized non-nil environment so host secrets are stripped
	// even when cfg.Env is empty, while retaining explicit cfg.Env overrides.
	cmd.Env = envguard.SanitizeEnv(os.Environ(), cfg.Env)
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

	// Reap srv.cmd concurrently while terminating its process tree so a child
	// that exited cleanly on pipe EOF does not linger as a zombie during PGID
	// signaling (which returns EPERM on macOS).
	var waitDone chan struct{}
	if srv.cmd != nil {
		waitDone = make(chan struct{})
		gopool.CtxGo(context.WithoutCancel(ctx), func() {
			defer close(waitDone)
			_ = srv.cmd.Wait()
		})
	}

	if srv.guard != nil {
		termCtx := context.WithoutCancel(ctx)
		if _, err := srv.guard.Terminate(termCtx, defaultStopGrace); err != nil {
			errs = append(errs, err)
		}
	}
	if waitDone != nil {
		<-waitDone
	}
	return errors.Join(errs...)
}
