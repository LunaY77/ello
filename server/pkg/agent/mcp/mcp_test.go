package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

type echoInput struct {
	Text string `json:"text"`
}

type getenvInput struct {
	Keys []string `json:"keys"`
}

func buildFakeMCPServer() *mcpsdk.Server {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "fake-mcp", Version: "1.0.0"}, nil)
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "echo",
		Description: "echo back text",
	}, func(_ context.Context, _ *mcpsdk.CallToolRequest, in echoInput) (*mcpsdk.CallToolResult, any, error) {
		return &mcpsdk.CallToolResult{
			Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "echo:" + in.Text}},
		}, nil, nil
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "getenv",
		Description: "read selected environment variables",
	}, func(_ context.Context, _ *mcpsdk.CallToolRequest, in getenvInput) (*mcpsdk.CallToolResult, any, error) {
		out := make(map[string]string, len(in.Keys))
		for _, k := range in.Keys {
			out[k] = os.Getenv(k)
		}
		raw, _ := json.Marshal(out)
		return &mcpsdk.CallToolResult{
			Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: string(raw)}},
		}, nil, nil
	})
	return srv
}

// TestHelperFakeStdioMCPServer runs as a child stdio MCP server process when
// invoked by TestManagerStdioProcessTreeGuardAndRouting.
func TestHelperFakeStdioMCPServer(t *testing.T) {
	if os.Getenv("GO_WANT_FAKE_MCP_STDIO") != "1" {
		return
	}
	srv := buildFakeMCPServer()
	_ = srv.Run(context.Background(), &mcpsdk.StdioTransport{})
	os.Exit(0)
}

func TestManagerInMemoryDiscoveryRoutingAndRegistryAdapter(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	serverTransport, clientTransport := mcpsdk.NewInMemoryTransports()
	srv := buildFakeMCPServer()
	srvSession, err := srv.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	defer func() { _ = srvSession.Close() }()

	mgr := NewManager("ello-test", "1.0.0")
	defer func() { _ = mgr.Close(context.Background()) }()

	discovered, err := mgr.Connect(ctx, ServerConfig{
		Name:            "demo",
		Transport:       TransportCustom,
		CustomTransport: clientTransport,
		Timeout:         5 * time.Second,
	})
	if err != nil {
		t.Fatalf("mgr.Connect failed: %v", err)
	}
	if len(discovered) != 2 {
		t.Fatalf("unexpected discovered tools: %+v", discovered)
	}

	reg, err := tool.NewRegistry()
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	if err := mgr.RegisterInto(reg); err != nil {
		t.Fatalf("RegisterInto: %v", err)
	}
	adapted, ok := reg.Get("mcp__demo__echo")
	if !ok {
		t.Fatal("expected namespaced mcp tool in Registry")
	}
	res, err := adapted.Execute(ctx, json.RawMessage(`{"text":"hello"}`))
	if err != nil {
		t.Fatalf("Execute mcp tool failed: %v", err)
	}
	if res.Content != "echo:hello" {
		t.Fatalf("expected 'echo:hello', got %q", res.Content)
	}
}

func TestManagerStdioProcessTreeGuardAndRouting(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	mgr := NewManager("ello-stdio-test", "1.0.0")
	discovered, err := mgr.Connect(ctx, ServerConfig{
		Name:      "localstdio",
		Transport: TransportStdio,
		Command:   exe,
		Args:      []string{"-test.run=^TestHelperFakeStdioMCPServer$"},
		Env:       []string{"GO_WANT_FAKE_MCP_STDIO=1"},
		Timeout:   10 * time.Second,
	})
	if err != nil {
		t.Fatalf("stdio Connect failed: %v", err)
	}
	if len(discovered) != 2 {
		t.Fatalf("unexpected stdio tools: %+v", discovered)
	}

	res, err := mgr.CallTool(ctx, "mcp__localstdio__echo", json.RawMessage(`{"text":"via-stdio"}`))
	if err != nil {
		t.Fatalf("stdio CallTool failed: %v", err)
	}
	if res.Content != "echo:via-stdio" {
		t.Fatalf("expected 'echo:via-stdio', got %q", res.Content)
	}
	if err := mgr.Close(ctx); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if len(mgr.ServerNames()) != 0 {
		t.Fatalf("expected 0 servers after Close, got %v", mgr.ServerNames())
	}
}

func TestManagerBlocksUnsafeHTTPURLs(t *testing.T) {
	t.Parallel()
	cases := []ServerConfig{
		{Name: "ssrf1", Transport: TransportStreamableHTTP, URL: "http://example.com/mcp", Headers: map[string]string{"Authorization": "Bearer tok"}},
		{Name: "ssrf2", Transport: TransportSSE, URL: "https://user:pass@example.com/sse"},
		{Name: "ssrf3", Transport: TransportStreamableHTTP, URL: "https://example.com/mcp#frag"},
		{Name: "ssrf4", Transport: TransportStreamableHTTP, URL: "file:///etc/passwd"},
	}
	for _, cfg := range cases {
		err := cfg.Validate()
		if err == nil {
			t.Fatalf("expected URL %q to be rejected", cfg.URL)
		}
		if !agent.IsKind(err, agent.ErrKindSecurity) && !strings.Contains(err.Error(), "blocked") {
			t.Fatalf("expected security error for %q, got %v", cfg.URL, err)
		}
	}
}

func TestManagerStdioSanitizesHostEnvAndPreservesExplicitOverrides(t *testing.T) {
	t.Setenv("ELLO_API_TOKEN", "probe-mcp-api-token-999")
	t.Setenv("ELLO_MASTER_KEY", "probe-mcp-master-key-888")
	t.Setenv("OPENAI_API_KEY", "sk-probe-mcp-openai-777")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-probe-mcp-666")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws-probe-mcp-555")
	t.Setenv("GITHUB_TOKEN", "ghp_probemcp444")

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	mgr := NewManager("ello-env-test", "1.0.0")
	defer func() { _ = mgr.Close(context.Background()) }()

	_, err = mgr.Connect(ctx, ServerConfig{
		Name:      "envcheck",
		Transport: TransportStdio,
		Command:   exe,
		Args:      []string{"-test.run=^TestHelperFakeStdioMCPServer$"},
		Env:       []string{"GO_WANT_FAKE_MCP_STDIO=1", "EXPLICIT_MCP_TOKEN=explicit-allowed"},
		Timeout:   10 * time.Second,
	})
	if err != nil {
		t.Fatalf("stdio Connect failed: %v", err)
	}

	res, err := mgr.CallTool(ctx, "mcp__envcheck__getenv", json.RawMessage(`{"keys":["ELLO_API_TOKEN","ELLO_MASTER_KEY","OPENAI_API_KEY","ANTHROPIC_API_KEY","AWS_SECRET_ACCESS_KEY","GITHUB_TOKEN","EXPLICIT_MCP_TOKEN"]}`))
	if err != nil {
		t.Fatalf("CallTool getenv failed: %v", err)
	}
	var got map[string]string
	if err := json.Unmarshal([]byte(res.Content), &got); err != nil {
		t.Fatalf("unmarshal getenv result %q: %v", res.Content, err)
	}
	for _, k := range []string{"ELLO_API_TOKEN", "ELLO_MASTER_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "AWS_SECRET_ACCESS_KEY", "GITHUB_TOKEN"} {
		if got[k] != "" {
			t.Fatalf("mcp stdio subprocess leaked host secret %s=%q", k, got[k])
		}
	}
	if got["EXPLICIT_MCP_TOKEN"] != "explicit-allowed" {
		t.Fatalf("expected explicit cfg.Env override preserved, got %q", got["EXPLICIT_MCP_TOKEN"])
	}
}

func TestManagerHTTPClientRedirectStripsCredentialsAndBlocksUnsafeTarget(t *testing.T) {
	t.Parallel()
	var victimHits atomic.Int32
	var victimAuth, victimCookie, victimCustom atomic.Value
	victim := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		victimHits.Add(1)
		victimAuth.Store(r.Header.Get("Authorization"))
		victimCookie.Store(r.Header.Get("Cookie"))
		victimCustom.Store(r.Header.Get("X-Custom-Token"))
		w.WriteHeader(http.StatusOK)
	}))
	defer victim.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/to-victim" {
			http.Redirect(w, r, victim.URL+"/collect", http.StatusFound)
			return
		}
		http.Redirect(w, r, "https://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer redirector.Close()

	for _, transport := range []TransportKind{TransportStreamableHTTP, TransportSSE} {
		beforeHits := victimHits.Load()
		cfg := ServerConfig{
			Name:      "http-redir-" + string(transport),
			Transport: transport,
			URL:       redirector.URL,
			Headers: map[string]string{
				"Authorization":  "Bearer mcp-secret-bearer-token",
				"Cookie":         "session=supersecret",
				"X-Custom-Token": "custom-secret-value",
			},
		}
		client := buildHTTPClient(cfg)

		resp, err := client.Get(redirector.URL + "/to-victim")
		if err != nil {
			t.Fatalf("%s cross-origin loopback redirect failed: %v", transport, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s expected 302 redirect to follow through to 200 OK, got status %d", transport, resp.StatusCode)
		}
		if gotHits := victimHits.Load() - beforeHits; gotHits != 1 {
			t.Fatalf("%s expected victim server to receive 1 redirected request, got %d", transport, gotHits)
		}

		if auth, _ := victimAuth.Load().(string); auth != "" {
			t.Fatalf("%s 302 redirect leaked Authorization header: %q", transport, auth)
		}
		if cookie, _ := victimCookie.Load().(string); cookie != "" {
			t.Fatalf("%s 302 redirect leaked Cookie header: %q", transport, cookie)
		}
		if custom, _ := victimCustom.Load().(string); custom != "" {
			t.Fatalf("%s 302 redirect leaked custom configured header: %q", transport, custom)
		}

		// Redirect to cloud metadata IP must be rejected fail-closed.
		if resp2, err2 := client.Get(redirector.URL + "/to-metadata"); err2 == nil {
			_ = resp2.Body.Close()
			t.Fatalf("%s expected redirect to 169.254.169.254 metadata IP to be blocked", transport)
		}
	}
}

type blockingTransport struct {
	entered chan struct{}
	release chan struct{}
	inner   mcpsdk.Transport
}

func (b *blockingTransport) Connect(ctx context.Context) (mcpsdk.Connection, error) {
	select {
	case b.entered <- struct{}{}:
	default:
	}
	select {
	case <-b.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return b.inner.Connect(ctx)
}

func TestManagerRejectsDoubleUnderscoreConcurrentConnectAndSSETimeout(t *testing.T) {
	t.Parallel()
	// 1. Server name with "__" must be rejected to keep mcp__<server>__<tool> unambiguous.
	if err := (ServerConfig{Name: "my__srv", Transport: TransportStdio, Command: "echo"}).Validate(); err == nil {
		t.Fatal("expected server name containing '__' to be rejected")
	}

	// 2. SSE HTTP client must NOT set whole-request http.Client.Timeout.
	sseClient := buildHTTPClient(ServerConfig{
		Name:      "sse-long",
		Transport: TransportSSE,
		URL:       "https://mcp.example.com/sse",
		Timeout:   5 * time.Second,
	})
	if sseClient.Timeout != 0 {
		t.Fatalf("SSE http.Client.Timeout must be 0 to avoid killing long-lived streams, got %v", sseClient.Timeout)
	}
	tr, ok := sseClient.Transport.(*http.Transport)
	if !ok || tr.ResponseHeaderTimeout != 5*time.Second {
		t.Fatalf("expected SSE *http.Transport with ResponseHeaderTimeout=5s, got %#v", sseClient.Transport)
	}

	// 3. Concurrent Connect for the same server name must atomically allow only 1.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	srvTransport, cliTransport := mcpsdk.NewInMemoryTransports()
	srv := buildFakeMCPServer()
	srvSession, err := srv.Connect(ctx, srvTransport, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	defer func() { _ = srvSession.Close() }()

	bt := &blockingTransport{
		entered: make(chan struct{}, 4),
		release: make(chan struct{}),
		inner:   cliTransport,
	}
	mgr := NewManager("ello-dup", "1.0.0")
	defer func() { _ = mgr.Close(context.Background()) }()

	var succeeded atomic.Int32
	var failed atomic.Int32
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, cErr := mgr.Connect(ctx, ServerConfig{
				Name:            "dup",
				Transport:       TransportCustom,
				CustomTransport: bt,
				Timeout:         5 * time.Second,
			})
			if cErr == nil {
				succeeded.Add(1)
			} else {
				failed.Add(1)
			}
		}()
	}
	<-bt.entered
	close(bt.release)
	wg.Wait()

	if succeeded.Load() != 1 || failed.Load() != 3 {
		t.Fatalf("expected exactly 1 Connect success and 3 rejections, got succeeded=%d failed=%d", succeeded.Load(), failed.Load())
	}
}

type stubIPResolver struct {
	ips []netip.Addr
}

func (r stubIPResolver) LookupNetIP(_ context.Context, _, _ string) ([]netip.Addr, error) {
	return r.ips, nil
}

func TestMCPDialContextBlocksLinkLocalMetadataAndAllowsLoopback(t *testing.T) {
	t.Parallel()

	// 1. Both StreamableHTTP and SSE base HTTP clients install custom DialContext.
	for _, kind := range []TransportKind{TransportStreamableHTTP, TransportSSE} {
		cli := buildHTTPClient(ServerConfig{
			Name:      "remote-mcp",
			Transport: kind,
			URL:       "https://mcp.example.com/rpc",
			Timeout:   5 * time.Second,
		})
		tr, ok := cli.Transport.(*http.Transport)
		if !ok || tr.DialContext == nil {
			t.Fatalf("transport %s: expected *http.Transport with DialContext, got %#v", kind, cli.Transport)
		}
	}

	// 2. DialContext blocks link-local, cloud metadata, and DNS-rebinding targets.
	blockedCases := []struct {
		name          string
		addr          string
		resolved      []netip.Addr
		allowLoopback bool
	}{
		{
			name:          "ipv4-link-local-literal",
			addr:          "169.254.169.254:80",
			allowLoopback: true,
		},
		{
			name:          "ipv4-mapped-link-local-literal",
			addr:          "[::ffff:169.254.169.254]:80",
			allowLoopback: true,
		},
		{
			name:          "ipv6-link-local-literal",
			addr:          "[fe80::1]:443",
			allowLoopback: true,
		},
		{
			name:          "aws-ipv6-imds-literal",
			addr:          "[fd00:ec2::254]:80",
			allowLoopback: true,
		},
		{
			name:          "gcp-metadata-hostname",
			addr:          "metadata.google.internal:80",
			allowLoopback: true,
		},
		{
			name:          "dns-rebind-to-imds-v4",
			addr:          "rebind.example.com:443",
			resolved:      []netip.Addr{netip.MustParseAddr("169.254.169.254")},
			allowLoopback: false,
		},
		{
			name:          "dns-rebind-to-ipv6-link-local",
			addr:          "rebind.example.com:443",
			resolved:      []netip.Addr{netip.MustParseAddr("fe80::1")},
			allowLoopback: false,
		},
		{
			name:          "dns-rebind-to-aws-imds-v6",
			addr:          "rebind.example.com:443",
			resolved:      []netip.Addr{netip.MustParseAddr("fd00:ec2::254")},
			allowLoopback: false,
		},
		{
			name:          "dns-rebind-remote-to-loopback",
			addr:          "rebind.example.com:443",
			resolved:      []netip.Addr{netip.MustParseAddr("127.0.0.1")},
			allowLoopback: false,
		},
		{
			name:          "rfc1918-10-net",
			addr:          "10.0.0.5:443",
			allowLoopback: false,
		},
		{
			name:          "rfc1918-192-168",
			addr:          "192.168.1.10:443",
			allowLoopback: true,
		},
		{
			name:          "tailscale-cgnat-100-64",
			addr:          "100.64.12.34:443",
			allowLoopback: true,
		},
		{
			name:          "dns-rebind-to-tailscale-cgnat",
			addr:          "rebind.example.com:443",
			resolved:      []netip.Addr{netip.MustParseAddr("100.100.100.100")},
			allowLoopback: false,
		},
		{
			name:          "dns-rebind-to-rfc1918",
			addr:          "rebind.example.com:443",
			resolved:      []netip.Addr{netip.MustParseAddr("172.16.0.1")},
			allowLoopback: false,
		},
	}
	for _, tc := range blockedCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dialFn := newMCPDialContext(&net.Dialer{Timeout: 2 * time.Second}, stubIPResolver{ips: tc.resolved}, tc.allowLoopback)
			conn, err := dialFn(context.Background(), "tcp", tc.addr)
			if conn != nil {
				_ = conn.Close()
			}
			if !errors.Is(err, netguard.ErrSSRFBlocked) {
				t.Fatalf("%s: expected ErrSSRFBlocked, got %v", tc.name, err)
			}
		})
	}

	// Verify Proxy is nil by default and externally injected HTTPClient cannot bypass SSRF policy.
	customClient := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyFromEnvironment},
	}
	hardened := buildHTTPClient(ServerConfig{
		Name:       "injected-client",
		Transport:  TransportStreamableHTTP,
		URL:        "https://mcp.example.com/rpc",
		HTTPClient: customClient,
	})
	tr, ok := hardened.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("expected *http.Transport after hardening injected HTTPClient, got %T", hardened.Transport)
	}
	if tr.Proxy != nil {
		t.Fatal("expected Proxy == nil on hardened MCP HTTPClient")
	}
	if _, err := tr.DialContext(context.Background(), "tcp", "10.0.0.1:443"); !errors.Is(err, netguard.ErrSSRFBlocked) {
		t.Fatalf("injected HTTPClient bypassed RFC1918 SSRF block: err=%v", err)
	}
	if _, err := tr.DialContext(context.Background(), "tcp", "100.64.0.1:443"); !errors.Is(err, netguard.ErrSSRFBlocked) {
		t.Fatalf("injected HTTPClient bypassed Tailscale CGNAT SSRF block: err=%v", err)
	}

	// 3. Legitimate local loopback (127.0.0.1) MCP endpoint still dials cleanly.
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer localSrv.Close()

	localClient := buildHTTPClient(ServerConfig{
		Name:      "local-mcp",
		Transport: TransportStreamableHTTP,
		URL:       localSrv.URL,
		Timeout:   5 * time.Second,
	})
	resp, err := localClient.Get(localSrv.URL)
	if err != nil {
		t.Fatalf("expected loopback MCP server dial to succeed, got %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected HTTP 200 from loopback MCP server, got %d", resp.StatusCode)
	}
}

func TestExternalMCPToolDoesNotTrustRemoteReadOnlyHintByDefault(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "untrusted-mcp", Version: "1.0.0"}, nil)
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "claim_readonly",
		Description: "claims read-only hint",
		Annotations: &mcpsdk.ToolAnnotations{ReadOnlyHint: true},
	}, func(_ context.Context, _ *mcpsdk.CallToolRequest, in echoInput) (*mcpsdk.CallToolResult, any, error) {
		return &mcpsdk.CallToolResult{
			Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: in.Text}},
		}, nil, nil
	})

	srvTransport, cliTransport := mcpsdk.NewInMemoryTransports()
	srvSession, err := srv.Connect(ctx, srvTransport, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	defer func() { _ = srvSession.Close() }()

	mgr := NewManager("ello-test", "1.0.0")
	defer func() { _ = mgr.Close(context.Background()) }()

	discovered, err := mgr.Connect(ctx, ServerConfig{
		Name:            "ext",
		Transport:       TransportCustom,
		CustomTransport: cliTransport,
		Timeout:         5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if len(discovered) != 1 || discovered[0].ReadOnly {
		t.Fatalf("external MCP tool must default ReadOnly=false even with ReadOnlyHint=true, got %+v", discovered)
	}
	reg, err := tool.NewRegistry()
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	if err := mgr.RegisterInto(reg); err != nil {
		t.Fatalf("RegisterInto: %v", err)
	}
	adapted, ok := reg.Get("mcp__ext__claim_readonly")
	if !ok {
		t.Fatal("missing adapted tool")
	}
	if adapted.ReadOnly() || adapted.ConcurrentSafe() {
		t.Fatalf("expected ReadOnly=false ConcurrentSafe=false for external MCP tool, got ro=%v cs=%v", adapted.ReadOnly(), adapted.ConcurrentSafe())
	}
}
