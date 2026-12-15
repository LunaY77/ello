package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/internal/envguard"
	"github.com/LunaY77/ello/server/pkg/agent/internal/netpolicy"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/netguard"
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
	discovered, err := listServerTools(ctx, cfg.Name, srv.session)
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
	cmd := exec.Command(cfg.Command, cfg.Args...)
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
	base          http.RoundTripper
	headers       map[string]string
	initialOrigin netpolicy.OriginKey
}

// RoundTrip attaches configured static headers only on requests matching the
// initial configured server origin, preventing credential re-injection onto
// cross-origin HTTP 3xx redirect targets.
func (h *headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	cloned := req.Clone(req.Context())
	if h.initialOrigin.Host != "" && netpolicy.OriginOf(cloned.URL) == h.initialOrigin {
		for k, v := range h.headers {
			cloned.Header.Set(k, v)
		}
	}
	return h.base.RoundTrip(cloned)
}

func buildHTTPClient(cfg ServerConfig) *http.Client {
	baseClient := newBaseHTTPClient(cfg)
	initialURL, _ := url.Parse(cfg.URL)
	initialOrigin := netpolicy.OriginOf(initialURL)
	baseClient.CheckRedirect = buildRedirectPolicy(cfg, initialURL, initialOrigin, baseClient.CheckRedirect)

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
	baseClient.Transport = &headerRoundTripper{
		base:          rt,
		headers:       hdrs,
		initialOrigin: initialOrigin,
	}
	return baseClient
}

var awsIPv6MetadataAddr = netip.MustParseAddr("fd00:ec2::254")

func newBaseHTTPClient(cfg ServerConfig) *http.Client {
	if cfg.HTTPClient != nil {
		cp := *cfg.HTTPClient
		return &cp
	}
	initialURL, _ := url.Parse(cfg.URL)
	allowLoopback := initialURL != nil && isLoopbackHost(initialURL.Hostname())
	dialTimeout := min(cfg.EffectiveTimeout(), 15*time.Second)
	dialer := &net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: 30 * time.Second,
	}
	tr := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         newMCPDialContext(dialer, net.DefaultResolver, allowLoopback),
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        16,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	if cfg.Transport == TransportSSE {
		// SSE streams are long-lived; enforce dial/handshake/header timeouts
		// without setting http.Client.Timeout so active streams are never killed.
		tr.ResponseHeaderTimeout = cfg.EffectiveTimeout()
		return &http.Client{Transport: tr, Timeout: 0}
	}
	return &http.Client{Transport: tr, Timeout: cfg.EffectiveTimeout()}
}

// isForbiddenMCPDialIP reports whether addr (after unmapping ::ffff: IPv4-in-IPv6)
// is a link-local (169.254.0.0/16, fe80::/10), cloud metadata (fd00:ec2::254),
// unspecified, or multicast address that must never be dialed by MCP HTTP clients.
func isForbiddenMCPDialIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	u := addr.Unmap()
	return u.IsLinkLocalUnicast() ||
		u.IsLinkLocalMulticast() ||
		u.IsMulticast() ||
		u.IsInterfaceLocalMulticast() ||
		u.IsUnspecified() ||
		u == awsIPv6MetadataAddr
}

// newMCPDialContext returns a DialContext that validates resolved target IPs at
// dial time against link-local/cloud-metadata addresses (and against loopback
// DNS rebinding when allowLoopback is false), then dials the verified IP
// literal directly to eliminate DNS TOCTOU windows.
func newMCPDialContext(
	dialer *net.Dialer,
	resolver netpolicy.IPResolver,
	allowLoopback bool,
) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if dialer == nil {
		dialer = &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	}
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		ips, port, err := resolveVerifiedMCPIPs(ctx, resolver, addr, allowLoopback)
		if err != nil {
			return nil, err
		}
		var lastErr error
		for _, ip := range ips {
			conn, dErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
			if dErr == nil {
				return conn, nil
			}
			lastErr = dErr
		}
		return nil, lastErr
	}
}

func resolveVerifiedMCPIPs(
	ctx context.Context,
	resolver netpolicy.IPResolver,
	addr string,
	allowLoopback bool,
) ([]netip.Addr, string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, "", fmt.Errorf("%w: invalid dial address %q: %w", netpolicy.ErrSSRFBlocked, addr, err)
	}
	normHost := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if normHost == "metadata.google.internal" {
		return nil, "", fmt.Errorf("%w: metadata hostname %q is forbidden", netpolicy.ErrSSRFBlocked, normHost)
	}
	if ip, ok := netguard.NormalizeIP(normHost); ok {
		if err := verifyMCPDialIP(ip, allowLoopback); err != nil {
			return nil, "", err
		}
		return []netip.Addr{ip}, port, nil
	}
	ips, err := resolver.LookupNetIP(ctx, "ip", normHost)
	if err != nil {
		return nil, "", fmt.Errorf("%w: resolve %q: %w", netpolicy.ErrSSRFBlocked, normHost, err)
	}
	if len(ips) == 0 {
		return nil, "", fmt.Errorf("%w: no IP addresses resolved for %q", netpolicy.ErrSSRFBlocked, normHost)
	}
	for _, ip := range ips {
		if err := verifyMCPDialIP(ip, allowLoopback); err != nil {
			return nil, "", fmt.Errorf("%w (host %q)", err, normHost)
		}
	}
	return ips, port, nil
}

func verifyMCPDialIP(ip netip.Addr, allowLoopback bool) error {
	if isForbiddenMCPDialIP(ip) {
		return fmt.Errorf("%w: link-local/metadata IP %s is forbidden", netpolicy.ErrSSRFBlocked, ip.Unmap())
	}
	if !allowLoopback && netguard.IsLoopback(ip) {
		return fmt.Errorf("%w: loopback IP %s is forbidden for non-loopback MCP endpoint", netpolicy.ErrSSRFBlocked, ip.Unmap())
	}
	return nil
}

func buildRedirectPolicy(
	cfg ServerConfig,
	initialURL *url.URL,
	initialOrigin netpolicy.OriginKey,
	prev func(*http.Request, []*http.Request) error,
) func(*http.Request, []*http.Request) error {
	extraHeaderKeys := make([]string, 0, len(cfg.Headers))
	for k := range cfg.Headers {
		extraHeaderKeys = append(extraHeaderKeys, k)
	}
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return netpolicy.ErrRedirectLimit
		}
		sameOrigin := isSameOriginRedirect(initialOrigin, req.URL, via)
		if !sameOrigin {
			netpolicy.StripSensitiveHeaders(req.Header, extraHeaderKeys...)
		}
		hasCreds := (sameOrigin && len(cfg.Headers) > 0) || hasSensitiveRequestHeader(req.Header)
		if _, err := netguard.ValidateOutboundURL(req.URL.String(), cfg.outboundPolicy(hasCreds)); err != nil {
			return agent.WrapError(agent.ErrKindSecurity, fmt.Sprintf("mcp server %q redirect blocked", cfg.Name), err)
		}
		if !sameOrigin {
			if err := validateCrossOriginRedirectTarget(initialURL, req.URL); err != nil {
				return agent.WrapError(agent.ErrKindSecurity, fmt.Sprintf("mcp server %q redirect blocked", cfg.Name), err)
			}
		}
		if prev != nil {
			return prev(req, via)
		}
		return nil
	}
}

func isSameOriginRedirect(initialOrigin netpolicy.OriginKey, target *url.URL, via []*http.Request) bool {
	if initialOrigin.Host == "" || netpolicy.OriginOf(target) != initialOrigin {
		return false
	}
	if len(via) > 0 {
		return netpolicy.SameOrigin(via[0].URL, target)
	}
	return true
}

func hasSensitiveRequestHeader(h http.Header) bool {
	for _, k := range netpolicy.SensitiveHeaderNames {
		if h.Get(k) != "" {
			return true
		}
	}
	return false
}

// validateCrossOriginRedirectTarget blocks redirects to link-local/cloud
// metadata IPs unconditionally and prevents public MCP endpoints from
// redirecting into loopback/private networks even over HTTPS.
func validateCrossOriginRedirectTarget(initialURL, targetURL *url.URL) error {
	if targetURL == nil {
		return netpolicy.ErrSSRFBlocked
	}
	targetHost := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(targetURL.Hostname())), ".")
	if addr, ok := netguard.NormalizeIP(targetHost); ok {
		if isForbiddenMCPDialIP(addr) {
			return fmt.Errorf("%w: link-local/metadata IP %s is forbidden", netpolicy.ErrSSRFBlocked, addr.Unmap())
		}
	}
	if targetHost == "metadata.google.internal" {
		return fmt.Errorf("%w: metadata hostname %q is forbidden", netpolicy.ErrSSRFBlocked, targetHost)
	}
	if initialURL != nil && !isLoopbackHost(initialURL.Hostname()) {
		if _, err := netpolicy.ValidatePublicHTTPURL(targetURL.String(), false); err != nil {
			return err
		}
	}
	return nil
}

func isLoopbackHost(rawHost string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rawHost)), ".")
	if h == "localhost" {
		return true
	}
	addr, ok := netguard.NormalizeIP(h)
	return ok && netguard.IsLoopback(addr)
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
