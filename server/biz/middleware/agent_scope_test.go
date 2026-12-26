package middleware

import (
	"context"
	"net"
	"net/http"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/config"
	"github.com/cloudwego/hertz/pkg/network"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/LunaY77/ello/server/pkg/errno"
)

type stubAgentVerifier struct {
	principal *Principal
}

func (s stubAgentVerifier) VerifyBearerToken(_ context.Context, rawToken, _ string) (*Principal, error) {
	if rawToken == "ert_valid_token" {
		return s.principal, nil
	}
	return nil, errno.AuthUnauthenticated
}

func (s stubAgentVerifier) VerifyStreamTicket(_ context.Context, _, _ string) (*Principal, error) {
	return nil, errno.AuthUnauthenticated
}

type fakePeerConn struct {
	network.Conn
	remote net.Addr
}

func (f fakePeerConn) RemoteAddr() net.Addr { return f.remote }

func TestRoleAgentRunLoopbackAndHeaderForgeryGuards(t *testing.T) {
	projID := "proj_01"
	swarmID := "swm_01"
	dispID := "dsp_01"
	agentPrincipal := &Principal{
		Kind:   "agent_run",
		Role:   RoleAgentRun,
		Scopes: DefaultAgentRunScopes(),
		AgentScope: &AgentScope{
			RunID:      "run_01",
			SessionID:  "sess_01",
			BotID:      "bot_01",
			ProjectID:  &projID,
			SwarmID:    &swarmID,
			DispatchID: &dispID,
		},
	}

	opt := config.NewOptions(nil)
	engine := route.NewEngine(opt)
	engine.GET(
		"/v1/items",
		Auth(stubAgentVerifier{principal: agentPrincipal}),
		RequireRole(RoleLocalAdmin, RoleUIClient, RoleAgentRun),
		RequireScope(ScopeItemsRead),
		func(ctx context.Context, c *app.RequestContext) {
			scope, ok := AgentScopeFromRequest(ctx, c)
			if !ok || scope == nil || scope.BotID != "bot_01" {
				c.String(http.StatusInternalServerError, "missing scope")
				return
			}
			c.String(http.StatusOK, "ok:"+scope.BotID)
		},
	)
	engine.GET(
		"/v1/devices",
		Auth(stubAgentVerifier{principal: agentPrincipal}),
		RequireRole(RoleLocalAdmin, RoleUIClient),
		RequireScope(ScopeAPIRead),
		func(_ context.Context, c *app.RequestContext) {
			c.String(http.StatusOK, "devices")
		},
	)

	serveWithPeer := func(path string, peer net.Addr, headers map[string]string) (int, string) {
		c := app.NewContext(0)
		c.Request.SetMethod(http.MethodGet)
		c.Request.SetRequestURI(path)
		c.SetConn(fakePeerConn{remote: peer})
		for k, v := range headers {
			c.Request.Header.Set(k, v)
		}
		engine.ServeHTTP(context.Background(), c)
		return c.Response.StatusCode(), string(c.Response.Body())
	}

	loopPeer := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 54321}
	v6LoopPeer := &net.TCPAddr{IP: net.ParseIP("::1"), Port: 54321}
	unixPeer := &net.UnixAddr{Name: "/tmp/ello.sock", Net: "unix"}
	lanPeer := &net.TCPAddr{IP: net.ParseIP("192.168.1.50"), Port: 54321}

	// 1. Loopback IPv4, IPv6, and UDS peers with valid ert_ + matching headers -> 200.
	matchingHeaders := map[string]string{
		"Authorization":      "Bearer ert_valid_token",
		"X-Ello-Bot-Id":      "bot_01",
		"X-Ello-Session-Id":  "sess_01",
		"X-Ello-Run-Id":      "run_01",
		"X-Ello-Project-Id":  "proj_01",
		"X-Ello-Swarm-Id":    "swm_01",
		"X-Ello-Dispatch-Id": "dsp_01",
	}
	for name, peer := range map[string]net.Addr{"ipv4": loopPeer, "ipv6": v6LoopPeer, "unix": unixPeer} {
		if code, body := serveWithPeer("/v1/items", peer, matchingHeaders); code != http.StatusOK {
			t.Fatalf("ert_ over %s peer = %d (%s), want 200", name, code, body)
		}
	}

	// 2. Non-loopback peer IP + ert_ token (even with spoofed X-Forwarded-For) -> 403 FORBIDDEN.
	if code, body := serveWithPeer("/v1/items", lanPeer, map[string]string{
		"Authorization":   "Bearer ert_valid_token",
		"X-Forwarded-For": "127.0.0.1",
	}); code != http.StatusForbidden {
		t.Fatalf("non-loopback ert_ request = %d (%s), want 403", code, body)
	}

	// 3. Forged header on any of the 6 scope headers -> 403 SWARM_SCOPE_FORBIDDEN.
	forgedHeaders := []struct {
		key   string
		value string
	}{
		{"X-Ello-Bot-Id", "bot_other"},
		{"X-Ello-Session-Id", "sess_other"},
		{"X-Ello-Run-Id", "run_other"},
		{"X-Ello-Project-Id", "proj_other"},
		{"X-Ello-Swarm-Id", "swm_other"},
		{"X-Ello-Dispatch-Id", "dsp_other"},
	}
	for _, tc := range forgedHeaders {
		code, body := serveWithPeer("/v1/items", loopPeer, map[string]string{
			"Authorization": "Bearer ert_valid_token",
			tc.key:          tc.value,
		})
		if code != http.StatusForbidden {
			t.Fatalf("forged %s=%s status = %d, want 403 (%s)", tc.key, tc.value, code, body)
		}
	}

	// 4. RoleAgentRun denied admin route (/v1/devices) -> 403.
	if code, body := serveWithPeer("/v1/devices", loopPeer, map[string]string{
		"Authorization": "Bearer ert_valid_token",
	}); code != http.StatusForbidden {
		t.Fatalf("agent_run GET /v1/devices = %d, want 403 (%s)", code, body)
	}
}

func TestRoleScopeMatrixImpliedAndRestrictedScopes(t *testing.T) {
	ui := &Principal{Kind: "device", DeviceID: "dev_ui", Role: RoleUIClient, Scopes: []string{ScopeAPIRead, ScopeAPIWrite}}
	agent := &Principal{Kind: "agent_run", Role: RoleAgentRun, Scopes: DefaultAgentRunScopes()}
	node := &Principal{Kind: "device", DeviceID: "dev_node", Role: RoleExecutionNode, Scopes: []string{ScopeHostBridge, ScopeHostArtifactUpload}}

	for _, sc := range DefaultAgentRunScopes() {
		if !ui.HasScope(sc) {
			t.Errorf("ui_client with api:read+api:write should satisfy %q", sc)
		}
		if !agent.HasScope(sc) {
			t.Errorf("agent_run should satisfy %q", sc)
		}
	}
	for _, forbidden := range []string{ScopeAPIRead, ScopeAPIWrite, ScopeHostBridge, ScopeHostArtifactUpload, ScopeAll} {
		if agent.HasScope(forbidden) {
			t.Errorf("agent_run must NOT satisfy %q", forbidden)
		}
	}
	if ui.HasScope(ScopeHostArtifactUpload) || ui.HasScope(ScopeHostBridge) {
		t.Error("ui_client must NOT inherit execution node host:* scopes")
	}
	if !node.HasScope(ScopeHostArtifactUpload) || node.HasScope(ScopeAPIRead) || node.HasScope(ScopeItemsRead) {
		t.Error("execution_node must only satisfy host:* scopes")
	}
}
