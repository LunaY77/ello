package app

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"testing"
	"time"

	hertzapp "github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/config"
	"github.com/cloudwego/hertz/pkg/network"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type fakeVerifierPeerConn struct {
	network.Conn
	remote net.Addr
}

func (f fakeVerifierPeerConn) RemoteAddr() net.Addr { return f.remote }

func TestCompositeTokenVerifierEnforcesLoopbackForAgentRunTokens(t *testing.T) {
	runStore := NewRunTokenStore(nil)
	tok, err := runStore.Issue(workitem.InternalCallerScope{
		RunID:     "run_loop_01",
		SessionID: "sess_loop_01",
		BotID:     "bot_loop_01",
	}, 5*time.Minute)
	if err != nil {
		t.Fatalf("Issue run token: %v", err)
	}
	defer runStore.Revoke(tok)

	verifier := newCompositeTokenVerifier(nil, runStore)
	engine := route.NewEngine(config.NewOptions(nil))
	engine.GET("/v1/whoami",
		middleware.Auth(verifier),
		middleware.RequireRole(middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleAgentRun),
		middleware.RequireScope(middleware.ScopeAuthWhoAmI),
		func(_ context.Context, c *hertzapp.RequestContext) {
			c.String(http.StatusOK, "ok")
		},
	)

	send := func(peer net.Addr, token string) (int, []byte) {
		c := hertzapp.NewContext(0)
		c.Request.SetMethod(http.MethodGet)
		c.Request.SetRequestURI("/v1/whoami")
		c.Request.Header.Set("Authorization", "Bearer "+token)
		c.SetConn(fakeVerifierPeerConn{remote: peer})
		engine.ServeHTTP(context.Background(), c)
		return c.Response.StatusCode(), append([]byte(nil), c.Response.Body()...)
	}

	lanPeer := &net.TCPAddr{IP: net.ParseIP("192.168.1.42"), Port: 41234}
	loopPeer := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 41234}

	// Both valid and unknown ert_ tokens from a non-loopback peer MUST return 403 agent_run_loopback_required.
	for name, token := range map[string]string{"valid_ert": tok, "unknown_ert": "ert_not_issued"} {
		code, body := send(lanPeer, token)
		if code != http.StatusForbidden {
			t.Fatalf("%s from LAN peer status = %d, want 403 (%s)", name, code, string(body))
		}
		var env errno.Envelope
		if err := json.Unmarshal(body, &env); err != nil {
			t.Fatalf("unmarshal %s error envelope: %v (%s)", name, err, string(body))
		}
		if env.Error.Key != errno.Forbidden.Key || env.Error.Details["reason"] != "agent_run_loopback_required" {
			t.Fatalf("%s error envelope = %+v, want FORBIDDEN with reason=agent_run_loopback_required", name, env)
		}
	}

	// Valid ert_ token from loopback succeeds.
	if code, body := send(loopPeer, tok); code != http.StatusOK {
		t.Fatalf("valid ert_ from loopback status = %d, want 200 (%s)", code, string(body))
	}
}
