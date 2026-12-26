package middleware_test

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/hertz/pkg/network/standard"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func TestBuildRouteMiddlewarePolicies(t *testing.T) {
	verifier := &fakeVerifier{
		bearer: map[string]*middleware.Principal{
			"tok-admin":  middleware.LocalAdminPrincipal(),
			"tok-reader": {Kind: "device", DeviceID: "dev_r", Role: middleware.RoleUIClient, Scopes: []string{middleware.ScopeAPIRead}},
			"tok-node":   {Kind: "device", DeviceID: "dev_n", Role: middleware.RoleExecutionNode, Scopes: []string{middleware.ScopeHostArtifactUpload}},
		},
		ticket: map[string]*middleware.Principal{
			"events:stk-ok": {Kind: "device", DeviceID: "dev_r", Role: middleware.RoleUIClient, Scopes: []string{middleware.ScopeAPIRead}},
		},
	}
	idemStore := middleware.NewMemoryIdempotencyStore()
	cfg := middleware.RouteMiddlewareConfig{
		Verifier:    verifier,
		DrainCheck:  fakeDrainChecker{draining: false},
		Idempotency: idemStore,
	}

	var writeCount atomic.Int32
	h := server.New(server.WithTransport(standard.NewTransporter))
	okHandler := func(_ context.Context, c *app.RequestContext) {
		c.JSON(consts.StatusOK, map[string]bool{"ok": true})
	}
	mount := func(method, path string, policy middleware.RoutePolicy, handler app.HandlerFunc) {
		chain := append(middleware.BuildRouteMiddleware(cfg, policy), handler)
		h.Handle(method, path, chain...)
	}

	mount(consts.MethodPost, "/v1/public-webhook", middleware.RoutePolicy{
		Public:       true,
		DrainGuard:   true,
		MaxBodyBytes: 64,
	}, okHandler)
	mount(consts.MethodPost, "/v1/scoped-write", middleware.RoutePolicy{
		Roles:      []middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient},
		Scope:      middleware.ScopeAPIWrite,
		Idempotent: true,
	}, func(_ context.Context, c *app.RequestContext) {
		n := writeCount.Add(1)
		c.JSON(consts.StatusCreated, map[string]int32{"seq": n})
	})
	mount(consts.MethodPost, "/v1/role-only", middleware.RoutePolicy{
		Roles: []middleware.Role{middleware.RoleLocalAdmin, middleware.RoleExecutionNode},
	}, okHandler)
	mount(consts.MethodGet, "/v1/stream", middleware.RoutePolicy{
		Roles:         []middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient},
		Scope:         middleware.ScopeAPIRead,
		StreamChannel: "events",
	}, okHandler)

	// 1. Public webhook skips auth and enforces per-route MaxBodyBytes.
	if w := ut.PerformRequest(h.Engine, consts.MethodPost, "/v1/public-webhook",
		&ut.Body{Body: strings.NewReader(`{"ok":true}`), Len: 11}); w.Code != http.StatusOK {
		t.Fatalf("small public webhook status = %d, want 200", w.Code)
	}
	oversized := bytes.Repeat([]byte("a"), 128)
	if w := ut.PerformRequest(h.Engine, consts.MethodPost, "/v1/public-webhook",
		&ut.Body{Body: bytes.NewReader(oversized), Len: len(oversized)}); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized public webhook status = %d, want 413", w.Code)
	}

	// 2. Scoped write denies reader without api:write and replays Idempotency-Key for admin.
	if w := ut.PerformRequest(h.Engine, consts.MethodPost, "/v1/scoped-write",
		&ut.Body{Body: strings.NewReader(`{"a":1}`), Len: 7},
		ut.Header{Key: "Authorization", Value: "Bearer tok-reader"}); w.Code != http.StatusForbidden {
		t.Fatalf("reader on scoped write status = %d, want 403", w.Code)
	}
	for i := range 2 {
		w := ut.PerformRequest(h.Engine, consts.MethodPost, "/v1/scoped-write",
			&ut.Body{Body: strings.NewReader(`{"a":1}`), Len: 7},
			ut.Header{Key: "Authorization", Value: "Bearer tok-admin"},
			ut.Header{Key: middleware.IdempotencyKeyHeader, Value: "route-auth-idem-1"})
		if w.Code != http.StatusCreated {
			t.Fatalf("admin write attempt %d status = %d, want 201", i+1, w.Code)
		}
	}
	if writeCount.Load() != 1 {
		t.Fatalf("idempotent handler executed %d times, want 1", writeCount.Load())
	}

	// 3. Role-only route accepts execution_node without requiring api:* scope.
	if w := ut.PerformRequest(h.Engine, consts.MethodPost, "/v1/role-only", nil,
		ut.Header{Key: "Authorization", Value: "Bearer tok-node"}); w.Code != http.StatusOK {
		t.Fatalf("node on role-only route status = %d, want 200", w.Code)
	}
	if w := ut.PerformRequest(h.Engine, consts.MethodPost, "/v1/role-only", nil,
		ut.Header{Key: "Authorization", Value: "Bearer tok-reader"}); w.Code != http.StatusForbidden {
		t.Fatalf("ui_client on node role-only route status = %d, want 403", w.Code)
	}

	// 4. Stream channel accepts ?ticket= without Bearer header.
	if w := ut.PerformRequest(h.Engine, consts.MethodGet, "/v1/stream?ticket=stk-ok", nil); w.Code != http.StatusOK {
		t.Fatalf("stream ticket status = %d, want 200", w.Code)
	}

	// 5. Public drain guard rejects writes with 503 when draining.
	drainingCfg := middleware.RouteMiddlewareConfig{DrainCheck: fakeDrainChecker{draining: true}}
	hd := server.New(server.WithTransport(standard.NewTransporter))
	hd.POST("/v1/exchange", append(middleware.BuildRouteMiddleware(drainingCfg, middleware.RoutePolicy{
		Public:     true,
		DrainGuard: true,
	}), okHandler)...)
	if w := ut.PerformRequest(hd.Engine, consts.MethodPost, "/v1/exchange", nil); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("draining public write status = %d, want 503", w.Code)
	}

	// 6. Nil verifier omits Auth while preserving Idempotency for unit tests.
	if chain := middleware.BuildRouteMiddleware(middleware.RouteMiddlewareConfig{}, middleware.RoutePolicy{
		Roles: []middleware.Role{middleware.RoleLocalAdmin},
		Scope: middleware.ScopeAPIRead,
	}); len(chain) != 0 {
		t.Fatalf("nil verifier read policy produced %d middlewares, want 0", len(chain))
	}
	if chain := middleware.BuildRouteMiddleware(middleware.RouteMiddlewareConfig{Idempotency: idemStore}, middleware.RoutePolicy{
		Roles:      []middleware.Role{middleware.RoleLocalAdmin},
		Scope:      middleware.ScopeAPIWrite,
		Idempotent: true,
	}); len(chain) != 1 {
		t.Fatalf("nil verifier idempotent policy produced %d middlewares, want 1", len(chain))
	}
}

func TestBuildRouteMiddlewareFailsClosedOnEmptyRoles(t *testing.T) {
	verifier := &fakeVerifier{
		bearer: map[string]*middleware.Principal{
			"tok-admin": middleware.LocalAdminPrincipal(),
		},
	}

	cases := []struct {
		name   string
		cfg    middleware.RouteMiddlewareConfig
		policy middleware.RoutePolicy
	}{
		{
			name:   "configured_verifier_empty_policy",
			cfg:    middleware.RouteMiddlewareConfig{Verifier: verifier},
			policy: middleware.RoutePolicy{},
		},
		{
			name:   "configured_verifier_blank_role",
			cfg:    middleware.RouteMiddlewareConfig{Verifier: verifier},
			policy: middleware.RoutePolicy{Roles: []middleware.Role{"   "}},
		},
		{
			name:   "nil_verifier_empty_policy",
			cfg:    middleware.RouteMiddlewareConfig{},
			policy: middleware.RoutePolicy{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			h := server.New(server.WithTransport(standard.NewTransporter))
			chain := append(middleware.BuildRouteMiddleware(tc.cfg, tc.policy), func(_ context.Context, c *app.RequestContext) {
				called = true
				c.JSON(consts.StatusOK, map[string]bool{"ok": true})
			})
			h.GET("/v1/misconfigured", chain...)

			w := ut.PerformRequest(h.Engine, consts.MethodGet, "/v1/misconfigured", nil,
				ut.Header{Key: "Authorization", Value: "Bearer tok-admin"})
			if called {
				t.Fatal("downstream handler executed despite missing route roles")
			}
			if w.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403 (body=%s)", w.Code, w.Body.String())
			}
			env := decodeErrEnvelope(t, w.Body.Bytes())
			if env.Error.Key != errno.Forbidden.Key || env.Error.Details["reason"] != "route_policy_missing_roles" {
				t.Fatalf("unexpected error envelope: %+v", env)
			}
		})
	}
}
