package mcp

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
)

type echoInput struct {
	Text string `json:"text"`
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
	if len(discovered) != 1 || discovered[0].NamespacedName != "mcp__demo__echo" {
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
	if len(discovered) != 1 || discovered[0].NamespacedName != "mcp__localstdio__echo" {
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
