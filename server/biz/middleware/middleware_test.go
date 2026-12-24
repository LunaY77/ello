package middleware_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/hertz/pkg/network"
	"github.com/cloudwego/hertz/pkg/network/standard"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type fakePeerClassifier struct {
	allow  bool
	reason string
	seen   []netip.Addr
}

func (f *fakePeerClassifier) IsAllowedPeer(_ context.Context, addr netip.Addr) (bool, string) {
	f.seen = append(f.seen, addr)
	return f.allow, f.reason
}

type fakeVerifier struct {
	bearer map[string]*middleware.Principal
	ticket map[string]*middleware.Principal
	err    error
}

func (f *fakeVerifier) VerifyBearerToken(_ context.Context, rawToken, _ string) (*middleware.Principal, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.bearer[rawToken], nil
}

func (f *fakeVerifier) VerifyStreamTicket(_ context.Context, ticket, channel string) (*middleware.Principal, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.ticket[channel+":"+ticket], nil
}

type fakeDrainChecker struct {
	draining bool
}

func (f fakeDrainChecker) IsDraining() bool { return f.draining }

func decodeErrEnvelope(t *testing.T, body []byte) errno.Envelope {
	t.Helper()
	var env errno.Envelope
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("unmarshal error envelope %q: %v", string(body), err)
	}
	return env
}

func TestRequestIDRecoveryAndOTelTracing(t *testing.T) {
	tracerOpt, traceMw := middleware.NewOTelTracing()
	var capturedPanic any
	h := server.New(tracerOpt, server.WithTransport(standard.NewTransporter))
	h.Use(
		middleware.RecoveryWithHook(func(_ context.Context, _ *app.RequestContext, r any, _ []byte) {
			capturedPanic = r
		}),
		middleware.RequestID(),
		traceMw,
	)
	h.GET("/ok", func(_ context.Context, c *app.RequestContext) {
		c.JSON(consts.StatusOK, map[string]string{"req_id": middleware.RequestIDFromRequest(c)})
	})
	h.GET("/panic", func(_ context.Context, _ *app.RequestContext) {
		panic("super-secret-api-token-leaked-in-panic")
	})

	// 1. Auto-generated request ID.
	w1 := ut.PerformRequest(h.Engine, consts.MethodGet, "/ok", nil)
	if w1.Code != http.StatusOK {
		t.Fatalf("GET /ok status = %d, want 200", w1.Code)
	}
	if got := w1.Header().Get("X-Request-ID"); !strings.HasPrefix(got, "req_") {
		t.Fatalf("expected auto-generated req_ X-Request-ID, got %q", got)
	}

	// 2. Preserves valid caller request ID, rejects CR/LF injection.
	w2 := ut.PerformRequest(h.Engine, consts.MethodGet, "/ok", nil, ut.Header{Key: "X-Request-ID", Value: "caller-123"})
	if got := w2.Header().Get("X-Request-ID"); got != "caller-123" {
		t.Fatalf("expected preserved X-Request-ID caller-123, got %q", got)
	}
	w3 := ut.PerformRequest(h.Engine, consts.MethodGet, "/ok", nil, ut.Header{Key: "X-Request-ID", Value: "bad\r\nX-Injected: 1"})
	if got := w3.Header().Get("X-Request-ID"); !strings.HasPrefix(got, "req_") {
		t.Fatalf("expected control-char X-Request-ID to be replaced, got %q", got)
	}

	// 3. Recovery catches panic -> 500 INTERNAL_ERROR without leaking panic string.
	w4 := ut.PerformRequest(h.Engine, consts.MethodGet, "/panic", nil)
	if w4.Code != http.StatusInternalServerError {
		t.Fatalf("GET /panic status = %d, want 500", w4.Code)
	}
	if strings.Contains(w4.Body.String(), "super-secret") {
		t.Fatalf("panic payload leaked into response body: %s", w4.Body.String())
	}
	env := decodeErrEnvelope(t, w4.Body.Bytes())
	if env.Error.Key != errno.InternalError.Key {
		t.Fatalf("panic error code = %q, want INTERNAL_ERROR", env.Error.Key)
	}
	if capturedPanic != "super-secret-api-token-leaked-in-panic" {
		t.Fatalf("expected onPanic hook to capture panic, got %v", capturedPanic)
	}
}

func TestNetworkBoundaryStrictPeerClassification(t *testing.T) {
	defaultClassifier := middleware.DefaultPeerClassifier{AllowPublic: false, RefusePublic: true}

	allowedIPs := []string{
		"127.0.0.1",
		"::1",
		"10.0.0.5",
		"172.16.4.8",
		"192.168.1.99",
		"169.254.10.20",
		"100.64.0.1",
		"100.127.255.254",
		"::ffff:100.84.12.9",
		"fd7a:115c:a1e0::1",
		"fe80::1",
	}
	for _, raw := range allowedIPs {
		addr := netip.MustParseAddr(raw)
		if ok, _ := defaultClassifier.IsAllowedPeer(context.Background(), addr); !ok {
			t.Fatalf("expected %s to be allowed by DefaultPeerClassifier", raw)
		}
	}

	deniedIPs := []string{"8.8.8.8", "1.1.1.1", "100.128.0.1", "2001:4860:4860::8888", "::ffff:8.8.8.8"}
	for _, raw := range deniedIPs {
		addr := netip.MustParseAddr(raw)
		if ok, _ := defaultClassifier.IsAllowedPeer(context.Background(), addr); ok {
			t.Fatalf("expected public IP %s to be denied by DefaultPeerClassifier", raw)
		}
	}

	// RefusePublic overrides AllowPublic.
	refuseWins := middleware.DefaultPeerClassifier{AllowPublic: true, RefusePublic: true}
	if ok, _ := refuseWins.IsAllowedPeer(context.Background(), netip.MustParseAddr("8.8.8.8")); ok {
		t.Fatal("RefusePublic=true must override AllowPublic=true")
	}

	// End-to-end middleware test: spoofed X-Forwarded-For cannot bypass real TCP peer IP.
	classifier := &fakePeerClassifier{allow: false, reason: "tailscale_whois_denied"}
	rc := app.NewContext(0)
	rc.Request.SetMethod(consts.MethodGet)
	rc.Request.SetRequestURI("/v1/health")
	rc.Request.Header.Set("X-Forwarded-For", "127.0.0.1")
	rc.SetClientIPFunc(func(*app.RequestContext) string { return "127.0.0.1" })
	// Inject a real public peer via mock RemoteAddr on RequestContext? Hertz's
	// RequestContext exposes RemoteAddr() backed by conn; verify via fake conn.
	rc.SetConn(fakeNetConn{remote: &net.TCPAddr{IP: net.ParseIP("8.8.8.8"), Port: 54321}})

	handler := middleware.NetworkBoundary(classifier)
	handler(context.Background(), rc)
	if rc.Response.StatusCode() != http.StatusForbidden {
		t.Fatalf("NetworkBoundary status = %d, want 403", rc.Response.StatusCode())
	}
	if len(classifier.seen) != 1 || classifier.seen[0].String() != "8.8.8.8" {
		t.Fatalf("expected classifier to inspect real peer 8.8.8.8, got %v", classifier.seen)
	}
	env := decodeErrEnvelope(t, rc.Response.Body())
	if env.Error.Key != errno.Forbidden.Key || env.Error.Details["reason"] != "tailscale_whois_denied" {
		t.Fatalf("unexpected NetworkBoundary error envelope: %+v", env)
	}

	// Unix socket peer is treated as local IPC and always allowed.
	unixRC := app.NewContext(0)
	unixRC.SetConn(fakeNetConn{remote: &net.UnixAddr{Name: "/tmp/ello.sock", Net: "unix"}})
	called := false
	unixRC.SetHandlers([]app.HandlerFunc{
		middleware.NetworkBoundary(classifier),
		func(_ context.Context, c *app.RequestContext) {
			called = true
			c.SetStatusCode(http.StatusOK)
		},
	})
	unixRC.Next(context.Background())
	if !called || unixRC.Response.StatusCode() != http.StatusOK {
		t.Fatalf("expected Unix socket peer to pass NetworkBoundary, called=%v status=%d", called, unixRC.Response.StatusCode())
	}

	// Custom net.Addr with unix network name is allowed as local IPC.
	unixCustomRC := app.NewContext(0)
	unixCustomRC.SetConn(fakeNetConn{remote: fakeAddr{netName: "unix", value: ""}})
	unixCustomCalled := false
	unixCustomRC.SetHandlers([]app.HandlerFunc{
		middleware.NetworkBoundary(classifier),
		func(_ context.Context, c *app.RequestContext) {
			unixCustomCalled = true
			c.SetStatusCode(http.StatusOK)
		},
	})
	unixCustomRC.Next(context.Background())
	if !unixCustomCalled || unixCustomRC.Response.StatusCode() != http.StatusOK {
		t.Fatalf("expected custom unix net.Addr to pass NetworkBoundary, called=%v status=%d", unixCustomCalled, unixCustomRC.Response.StatusCode())
	}

	// Fail-closed regression: remote == nil, typed-nil *net.UnixAddr, and non-Unix
	// empty/"@" addresses must NEVER panic or fail open (must return 403 FORBIDDEN).
	var nilUnix *net.UnixAddr
	failClosedAddrs := []struct {
		name   string
		remote net.Addr
	}{
		{name: "nil remote", remote: nil},
		{name: "typed nil UnixAddr", remote: nilUnix},
		{name: "tcp empty addr", remote: fakeAddr{netName: "tcp", value: ""}},
		{name: "tcp at-sign addr", remote: fakeAddr{netName: "tcp", value: "@"}},
		{name: "empty network and addr", remote: fakeAddr{netName: "", value: ""}},
		{name: "unparseable addr", remote: fakeAddr{netName: "tcp", value: "not-an-ip"}},
	}
	for _, tc := range failClosedAddrs {
		t.Run(tc.name, func(t *testing.T) {
			badRC := app.NewContext(0)
			badRC.SetConn(fakeNetConn{remote: tc.remote})
			badCalled := false
			badRC.SetHandlers([]app.HandlerFunc{
				middleware.NetworkBoundary(defaultClassifier),
				func(_ context.Context, c *app.RequestContext) {
					badCalled = true
					c.SetStatusCode(http.StatusOK)
				},
			})
			badRC.Next(context.Background())
			if badCalled || badRC.Response.StatusCode() != http.StatusForbidden {
				t.Fatalf("%s bypassed NetworkBoundary: called=%v status=%d, want 403", tc.name, badCalled, badRC.Response.StatusCode())
			}
			env := decodeErrEnvelope(t, badRC.Response.Body())
			if env.Error.Key != errno.Forbidden.Key {
				t.Fatalf("%s error code = %q, want FORBIDDEN", tc.name, env.Error.Key)
			}
		})
	}
}

func TestBodyLimitDefault25MBAndRoute50MBOverride(t *testing.T) {
	// Use small scaled ceilings in unit test AND verify exact 25MB/50MB constants.
	if middleware.DefaultMaxBodyBytes != 25*1024*1024 {
		t.Fatalf("DefaultMaxBodyBytes = %d, want 25MiB", middleware.DefaultMaxBodyBytes)
	}
	if middleware.ArtifactUploadMaxBodyBytes != 50*1024*1024 {
		t.Fatalf("ArtifactUploadMaxBodyBytes = %d, want 50MiB", middleware.ArtifactUploadMaxBodyBytes)
	}

	h := server.New(server.WithTransport(standard.NewTransporter))
	h.Use(middleware.BodyLimit(middleware.BodyLimitConfig{
		DefaultMaxBytes: 1024, // 1KB default for fast test
		RouteOverrides: []middleware.RouteBodyLimit{
			{
				Method:     consts.MethodPost,
				PathPrefix: "/v1/artifacts/upload",
				MaxBytes:   4096, // 4KB override representing 50MB route
			},
		},
	}))
	h.POST("/v1/normal", func(_ context.Context, c *app.RequestContext) {
		c.JSON(consts.StatusOK, map[string]int{"size": len(c.Request.Body())})
	})
	h.POST("/v1/artifacts/upload", func(_ context.Context, c *app.RequestContext) {
		c.JSON(consts.StatusOK, map[string]int{"size": len(c.Request.Body())})
	})

	// 2KB payload rejected on default route with 413 PAYLOAD_TOO_LARGE.
	payload2KB := bytes.Repeat([]byte("x"), 2048)
	wDenied := ut.PerformRequest(h.Engine, consts.MethodPost, "/v1/normal", &ut.Body{Body: bytes.NewReader(payload2KB), Len: len(payload2KB)})
	if wDenied.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("POST /v1/normal 2KB status = %d, want 413", wDenied.Code)
	}
	if env := decodeErrEnvelope(t, wDenied.Body.Bytes()); env.Error.Key != errno.PayloadTooLarge.Key {
		t.Fatalf("expected PAYLOAD_TOO_LARGE, got %+v", env)
	}

	// Same 2KB payload accepted on route-level overridden upload path.
	wAllowed := ut.PerformRequest(h.Engine, consts.MethodPost, "/v1/artifacts/upload", &ut.Body{Body: bytes.NewReader(payload2KB), Len: len(payload2KB)})
	if wAllowed.Code != http.StatusOK {
		t.Fatalf("POST /v1/artifacts/upload 2KB status = %d, want 200", wAllowed.Code)
	}

	// 5KB payload rejected even on overridden upload path.
	payload5KB := bytes.Repeat([]byte("y"), 5120)
	wTooBig := ut.PerformRequest(h.Engine, consts.MethodPost, "/v1/artifacts/upload", &ut.Body{Body: bytes.NewReader(payload5KB), Len: len(payload5KB)})
	if wTooBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("POST /v1/artifacts/upload 5KB status = %d, want 413", wTooBig.Code)
	}

	// Production 25MB/50MB Content-Length header enforcement without allocating 50MB buffers.
	prodMW := middleware.BodyLimit(middleware.BodyLimitConfig{
		DefaultMaxBytes: middleware.DefaultMaxBodyBytes,
		RouteOverrides: []middleware.RouteBodyLimit{
			{Method: consts.MethodPost, Path: "/v1/artifacts/upload", MaxBytes: middleware.ArtifactUploadMaxBodyBytes},
		},
	})
	rc26MB := app.NewContext(0)
	rc26MB.Request.SetMethod(consts.MethodPost)
	rc26MB.Request.SetRequestURI("/v1/pairing/codes")
	rc26MB.Request.Header.Set("Content-Length", "27262976") // 26 MiB
	prodMW(context.Background(), rc26MB)
	if rc26MB.Response.StatusCode() != http.StatusRequestEntityTooLarge {
		t.Fatalf("26MiB on default route status = %d, want 413", rc26MB.Response.StatusCode())
	}

	rc40MB := app.NewContext(0)
	rc40MB.Request.SetMethod(consts.MethodPost)
	rc40MB.Request.SetRequestURI("/v1/artifacts/upload")
	rc40MB.Request.Header.Set("Content-Length", "41943040") // 40 MiB
	passed := false
	rc40MB.SetHandlers([]app.HandlerFunc{
		prodMW,
		func(_ context.Context, c *app.RequestContext) {
			passed = true
			c.SetStatusCode(http.StatusOK)
		},
	})
	rc40MB.Next(context.Background())
	if !passed {
		t.Fatalf("40MiB on 50MiB-overridden route was unexpectedly blocked (status=%d)", rc40MB.Response.StatusCode())
	}

	rc51MB := app.NewContext(0)
	rc51MB.Request.SetMethod(consts.MethodPost)
	rc51MB.Request.SetRequestURI("/v1/artifacts/upload")
	rc51MB.Request.Header.Set("Content-Length", "53477376") // 51 MiB
	prodMW(context.Background(), rc51MB)
	if rc51MB.Response.StatusCode() != http.StatusRequestEntityTooLarge {
		t.Fatalf("51MiB on 50MiB-overridden route status = %d, want 413", rc51MB.Response.StatusCode())
	}

	// Streaming (chunked / no Content-Length) overflow returns 413 and sets Connection: close.
	streamMW := middleware.BodyLimit(middleware.BodyLimitConfig{DefaultMaxBytes: 64})
	rcStream := app.NewContext(0)
	rcStream.Request.SetMethod(consts.MethodPost)
	rcStream.Request.SetRequestURI("/v1/normal")
	rcStream.Request.SetBodyStream(bytes.NewReader(bytes.Repeat([]byte("z"), 256)), -1)
	streamMW(context.Background(), rcStream)
	if rcStream.Response.StatusCode() != http.StatusRequestEntityTooLarge {
		t.Fatalf("streaming overflow status = %d, want 413", rcStream.Response.StatusCode())
	}
	if !rcStream.Response.ConnectionClose() {
		t.Fatal("expected streaming 413 response to set Connection: close")
	}
}

func TestIdempotencyCanonicalReplayAndConflict(t *testing.T) {
	store := middleware.NewMemoryIdempotencyStore()
	var executions atomic.Int32

	h := server.New(server.WithTransport(standard.NewTransporter))
	h.Use(middleware.Idempotency(store))
	h.POST("/v1/items", func(_ context.Context, c *app.RequestContext) {
		n := executions.Add(1)
		c.JSON(consts.StatusCreated, map[string]int32{"seq": n})
	})
	h.POST("/v1/other", func(_ context.Context, c *app.RequestContext) {
		c.JSON(consts.StatusCreated, map[string]string{"ok": "other"})
	})

	body1 := `{"b": 2, "a": 1}`
	body2CanonicalSame := `{"a":1,"b":2}`
	body3Different := `{"a":1,"b":999}`

	// 1. Initial call executes handler.
	w1 := ut.PerformRequest(h.Engine, consts.MethodPost, "/v1/items",
		&ut.Body{Body: strings.NewReader(body1), Len: len(body1)},
		ut.Header{Key: middleware.IdempotencyKeyHeader, Value: "idem-001"},
	)
	if w1.Code != http.StatusCreated || executions.Load() != 1 {
		t.Fatalf("first call status=%d execs=%d, want 201 and 1", w1.Code, executions.Load())
	}

	// 2. Reordered JSON with same Idempotency-Key replays cached response without re-running handler.
	w2 := ut.PerformRequest(h.Engine, consts.MethodPost, "/v1/items",
		&ut.Body{Body: strings.NewReader(body2CanonicalSame), Len: len(body2CanonicalSame)},
		ut.Header{Key: middleware.IdempotencyKeyHeader, Value: "idem-001"},
	)
	if w2.Code != http.StatusCreated || executions.Load() != 1 {
		t.Fatalf("replay status=%d execs=%d, want 201 and 1", w2.Code, executions.Load())
	}
	if w2.Header().Get(middleware.IdempotencyReplayHeader) != "true" {
		t.Fatalf("expected X-Idempotent-Replay: true, got %q", w2.Header().Get(middleware.IdempotencyReplayHeader))
	}
	if w2.Body.String() != w1.Body.String() {
		t.Fatalf("replayed body %q != original %q", w2.Body.String(), w1.Body.String())
	}

	// 3. Reusing key with different payload returns 409 IDEMPOTENCY_CONFLICT.
	w3 := ut.PerformRequest(h.Engine, consts.MethodPost, "/v1/items",
		&ut.Body{Body: strings.NewReader(body3Different), Len: len(body3Different)},
		ut.Header{Key: middleware.IdempotencyKeyHeader, Value: "idem-001"},
	)
	if w3.Code != http.StatusConflict {
		t.Fatalf("different body conflict status=%d, want 409", w3.Code)
	}
	if env := decodeErrEnvelope(t, w3.Body.Bytes()); env.Error.Key != errno.IdempotencyConflict.Key {
		t.Fatalf("expected IDEMPOTENCY_CONFLICT, got %+v", env)
	}

	// 4. Reusing key on a different route returns 409 IDEMPOTENCY_CONFLICT.
	w4 := ut.PerformRequest(h.Engine, consts.MethodPost, "/v1/other",
		&ut.Body{Body: strings.NewReader(body1), Len: len(body1)},
		ut.Header{Key: middleware.IdempotencyKeyHeader, Value: "idem-001"},
	)
	if w4.Code != http.StatusConflict {
		t.Fatalf("different route conflict status=%d, want 409", w4.Code)
	}

	// 5. Parameterized route entities (/v1/devices/:device_id) MUST bind to concrete
	// request path so DELETE /v1/devices/dev_AAA and DELETE /v1/devices/dev_BBB
	// reusing the same key return 409 IDEMPOTENCY_CONFLICT (never silent replay).
	var deleted []string
	h.DELETE("/v1/devices/:device_id", func(_ context.Context, c *app.RequestContext) {
		deleted = append(deleted, c.Param("device_id"))
		c.Status(http.StatusNoContent)
	})
	wDelA := ut.PerformRequest(h.Engine, consts.MethodDelete, "/v1/devices/dev_AAA", nil,
		ut.Header{Key: middleware.IdempotencyKeyHeader, Value: "idem-del-device"},
	)
	if wDelA.Code != http.StatusNoContent || len(deleted) != 1 || deleted[0] != "dev_AAA" {
		t.Fatalf("DELETE dev_AAA status=%d deleted=%v, want 204 [dev_AAA]", wDelA.Code, deleted)
	}
	wDelB := ut.PerformRequest(h.Engine, consts.MethodDelete, "/v1/devices/dev_BBB", nil,
		ut.Header{Key: middleware.IdempotencyKeyHeader, Value: "idem-del-device"},
	)
	if wDelB.Code != http.StatusConflict {
		t.Fatalf("DELETE dev_BBB with dev_AAA key status=%d replay=%q, want 409 IDEMPOTENCY_CONFLICT", wDelB.Code, wDelB.Header().Get(middleware.IdempotencyReplayHeader))
	}
	if env := decodeErrEnvelope(t, wDelB.Body.Bytes()); env.Error.Key != errno.IdempotencyConflict.Key {
		t.Fatalf("expected IDEMPOTENCY_CONFLICT on cross-entity delete, got %+v", env)
	}
	// Repeating DELETE /v1/devices/dev_AAA with the same key still replays 204 cleanly.
	wDelAReplay := ut.PerformRequest(h.Engine, consts.MethodDelete, "/v1/devices/dev_AAA", nil,
		ut.Header{Key: middleware.IdempotencyKeyHeader, Value: "idem-del-device"},
	)
	if wDelAReplay.Code != http.StatusNoContent || wDelAReplay.Header().Get(middleware.IdempotencyReplayHeader) != "true" || len(deleted) != 1 {
		t.Fatalf("replay DELETE dev_AAA status=%d replay=%q deleted=%v, want 204 replay=true len=1", wDelAReplay.Code, wDelAReplay.Header().Get(middleware.IdempotencyReplayHeader), deleted)
	}

	// 6. CanonicalBodySHA256 must NOT hash valid JSON with trailing garbage or extra
	// tokens identically to valid JSON.
	validHash := middleware.CanonicalBodySHA256([]byte(`{"a":1}`))
	validWhitespaceHash := middleware.CanonicalBodySHA256([]byte("  { \"a\" : 1 } \n"))
	trailingGarbageHash := middleware.CanonicalBodySHA256([]byte(`{"a":1} trailing-garbage`))
	trailingSecondJSONHash := middleware.CanonicalBodySHA256([]byte(`{"a":1}{"b":2}`))
	if validHash != validWhitespaceHash {
		t.Fatalf("canonical JSON hashes differed: %s vs %s", validHash, validWhitespaceHash)
	}
	if validHash == trailingGarbageHash {
		t.Fatalf("trailing garbage produced identical hash to valid JSON: %s", validHash)
	}
	if validHash == trailingSecondJSONHash {
		t.Fatalf("trailing second JSON value produced identical hash to valid JSON: %s", validHash)
	}
}

func TestAuthAndRoleHardIsolation(t *testing.T) {
	verifier := &fakeVerifier{
		bearer: map[string]*middleware.Principal{
			"tok-admin":  middleware.LocalAdminPrincipal(),
			"tok-mobile": {Kind: "device", DeviceID: "dev_mobile", Role: middleware.RoleUIClient, Scopes: []string{"api:read", "api:write"}},
			"tok-node":   {Kind: "device", DeviceID: "dev_node", Role: middleware.RoleExecutionNode, Scopes: []string{"host:bridge"}},
		},
		ticket: map[string]*middleware.Principal{
			"events:stk-mobile": {Kind: "device", DeviceID: "dev_mobile", Role: middleware.RoleUIClient},
		},
	}

	h := server.New(server.WithTransport(standard.NewTransporter))
	h.GET("/v1/admin-only",
		middleware.Auth(verifier),
		middleware.RequireRole(middleware.RoleLocalAdmin),
		func(ctx context.Context, c *app.RequestContext) {
			p, _ := middleware.PrincipalFromContext(ctx)
			c.JSON(consts.StatusOK, map[string]string{"role": string(p.Role)})
		},
	)
	h.GET("/v1/control",
		middleware.Auth(verifier),
		middleware.RequireRole(middleware.RoleLocalAdmin, middleware.RoleRemoteMobile),
		func(ctx context.Context, c *app.RequestContext) {
			p, _ := middleware.PrincipalFromContext(ctx)
			c.JSON(consts.StatusOK, map[string]string{"role": string(p.Role)})
		},
	)
	h.GET("/v1/node-only",
		middleware.Auth(verifier),
		middleware.RequireRole(middleware.RoleLocalAdmin, middleware.RoleRemoteNode),
		func(ctx context.Context, c *app.RequestContext) {
			p, _ := middleware.PrincipalFromContext(ctx)
			c.JSON(consts.StatusOK, map[string]string{"role": string(p.Role)})
		},
	)
	h.GET("/v1/events/stream",
		middleware.Auth(verifier, middleware.WithStreamChannel("events")),
		middleware.RequireRole(middleware.RoleLocalAdmin, middleware.RoleUIClient),
		func(ctx context.Context, c *app.RequestContext) {
			p, _ := middleware.PrincipalFromContext(ctx)
			c.JSON(consts.StatusOK, map[string]string{"device_id": p.DeviceID})
		},
	)
	h.POST("/v1/draining-write",
		middleware.Auth(verifier, middleware.WithDrainChecker(fakeDrainChecker{draining: true})),
		func(_ context.Context, c *app.RequestContext) {
			c.JSON(consts.StatusOK, map[string]bool{"ok": true})
		},
	)

	// Missing auth -> 401 MISSING_AUTH.
	wMissing := ut.PerformRequest(h.Engine, consts.MethodGet, "/v1/control", nil)
	if wMissing.Code != http.StatusUnauthorized {
		t.Fatalf("missing auth status = %d, want 401", wMissing.Code)
	}
	if env := decodeErrEnvelope(t, wMissing.Body.Bytes()); env.Error.Key != errno.MissingAuth.Key {
		t.Fatalf("expected MISSING_AUTH, got %+v", env)
	}

	// Invalid bearer -> 401 UNAUTHORIZED.
	wBad := ut.PerformRequest(h.Engine, consts.MethodGet, "/v1/control", nil, ut.Header{Key: "Authorization", Value: "Bearer bad"})
	if wBad.Code != http.StatusUnauthorized {
		t.Fatalf("invalid bearer status = %d, want 401", wBad.Code)
	}
	if env := decodeErrEnvelope(t, wBad.Body.Bytes()); env.Error.Key != errno.Unauthorized.Key {
		t.Fatalf("expected UNAUTHORIZED, got %+v", env)
	}

	// ui_client / remote_mobile allowed on /v1/control, denied on /v1/node-only and /v1/admin-only.
	if w := ut.PerformRequest(h.Engine, consts.MethodGet, "/v1/control", nil, ut.Header{Key: "Authorization", Value: "Bearer tok-mobile"}); w.Code != http.StatusOK {
		t.Fatalf("mobile on /v1/control status = %d, want 200", w.Code)
	}
	if w := ut.PerformRequest(h.Engine, consts.MethodGet, "/v1/node-only", nil, ut.Header{Key: "Authorization", Value: "Bearer tok-mobile"}); w.Code != http.StatusForbidden {
		t.Fatalf("mobile on /v1/node-only status = %d, want 403", w.Code)
	}
	if w := ut.PerformRequest(h.Engine, consts.MethodGet, "/v1/admin-only", nil, ut.Header{Key: "Authorization", Value: "Bearer tok-mobile"}); w.Code != http.StatusForbidden {
		t.Fatalf("mobile on /v1/admin-only status = %d, want 403", w.Code)
	}

	// execution_node / remote_node denied on /v1/control, allowed on /v1/node-only.
	if w := ut.PerformRequest(h.Engine, consts.MethodGet, "/v1/control", nil, ut.Header{Key: "Authorization", Value: "Bearer tok-node"}); w.Code != http.StatusForbidden {
		t.Fatalf("node on /v1/control status = %d, want 403", w.Code)
	}
	if w := ut.PerformRequest(h.Engine, consts.MethodGet, "/v1/node-only", nil, ut.Header{Key: "Authorization", Value: "Bearer tok-node"}); w.Code != http.StatusOK {
		t.Fatalf("node on /v1/node-only status = %d, want 200", w.Code)
	}

	// Stream ticket works on /v1/events/stream.
	if w := ut.PerformRequest(h.Engine, consts.MethodGet, "/v1/events/stream?ticket=stk-mobile", nil); w.Code != http.StatusOK {
		t.Fatalf("stream ticket on /v1/events/stream status = %d, want 200", w.Code)
	}

	// Draining rejects write with 503 SERVER_DRAINING.
	wDrain := ut.PerformRequest(h.Engine, consts.MethodPost, "/v1/draining-write", nil, ut.Header{Key: "Authorization", Value: "Bearer tok-admin"})
	if wDrain.Code != http.StatusServiceUnavailable {
		t.Fatalf("draining write status = %d, want 503", wDrain.Code)
	}
	if env := decodeErrEnvelope(t, wDrain.Body.Bytes()); env.Error.Key != errno.ServerDraining.Key {
		t.Fatalf("expected SERVER_DRAINING, got %+v", env)
	}
}

func TestPrincipalHasScopeAndRequireScopeMiddleware(t *testing.T) {
	admin := middleware.LocalAdminPrincipal()
	if !admin.HasScope("api:write") || !admin.HasAllScopes("api:read", "host:bridge") {
		t.Fatal("local_admin wildcard '*' must satisfy all scopes")
	}

	readOnly := &middleware.Principal{
		Kind:   "device",
		Role:   middleware.RoleUIClient,
		Scopes: []string{"api:read", "host:*"},
	}
	if !readOnly.HasScope("api:read") || readOnly.HasScope("api:write") {
		t.Fatalf("unexpected exact scope evaluation for %+v", readOnly.Scopes)
	}
	if !readOnly.HasScope("host:bridge") || !readOnly.HasScope("host:artifact_upload") || readOnly.HasScope("hosting:read") {
		t.Fatalf("unexpected namespace wildcard evaluation for %+v", readOnly.Scopes)
	}
	var nilPrincipal *middleware.Principal
	if nilPrincipal.HasScope("api:read") || nilPrincipal.HasAllScopes("api:read") {
		t.Fatal("nil principal must never satisfy scopes")
	}

	verifier := &fakeVerifier{
		bearer: map[string]*middleware.Principal{
			"tok-admin":     admin,
			"tok-read-only": readOnly,
			"tok-writer":    {Kind: "device", DeviceID: "dev_w", Role: middleware.RoleUIClient, Scopes: []string{"api:read", "api:write"}},
		},
	}

	h := server.New(server.WithTransport(standard.NewTransporter))
	h.POST("/v1/scoped-write",
		middleware.Auth(verifier),
		middleware.RequireScope("api:read", "api:write"),
		func(_ context.Context, c *app.RequestContext) {
			c.JSON(consts.StatusOK, map[string]bool{"ok": true})
		},
	)
	h.OPTIONS("/v1/scoped-write",
		middleware.RequireScope("api:read", "api:write"),
		func(_ context.Context, c *app.RequestContext) {
			c.Status(consts.StatusNoContent)
		},
	)
	h.GET("/v1/unauth-scope",
		middleware.RequireScope("api:read"),
		func(_ context.Context, c *app.RequestContext) {
			c.JSON(consts.StatusOK, map[string]bool{"ok": true})
		},
	)

	// Missing principal -> 401 MISSING_AUTH.
	wUnauth := ut.PerformRequest(h.Engine, consts.MethodGet, "/v1/unauth-scope", nil)
	if wUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("RequireScope without Auth status = %d, want 401", wUnauth.Code)
	}
	if env := decodeErrEnvelope(t, wUnauth.Body.Bytes()); env.Error.Key != errno.MissingAuth.Key {
		t.Fatalf("expected MISSING_AUTH, got %+v", env)
	}

	// Missing api:write -> 403 FORBIDDEN with required_scope detail.
	wDenied := ut.PerformRequest(h.Engine, consts.MethodPost, "/v1/scoped-write", nil, ut.Header{Key: "Authorization", Value: "Bearer tok-read-only"})
	if wDenied.Code != http.StatusForbidden {
		t.Fatalf("read-only token on scoped write status = %d, want 403", wDenied.Code)
	}
	env := decodeErrEnvelope(t, wDenied.Body.Bytes())
	if env.Error.Key != errno.Forbidden.Key || env.Error.Details["required_scope"] != "api:write" {
		t.Fatalf("expected FORBIDDEN with required_scope=api:write, got %+v", env)
	}

	// Exact scopes and wildcard admin both pass.
	if w := ut.PerformRequest(h.Engine, consts.MethodPost, "/v1/scoped-write", nil, ut.Header{Key: "Authorization", Value: "Bearer tok-writer"}); w.Code != http.StatusOK {
		t.Fatalf("writer token on scoped write status = %d, want 200", w.Code)
	}
	if w := ut.PerformRequest(h.Engine, consts.MethodPost, "/v1/scoped-write", nil, ut.Header{Key: "Authorization", Value: "Bearer tok-admin"}); w.Code != http.StatusOK {
		t.Fatalf("admin token on scoped write status = %d, want 200", w.Code)
	}
	if w := ut.PerformRequest(h.Engine, consts.MethodOptions, "/v1/scoped-write", nil); w.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS status = %d, want 204", w.Code)
	}
}

func TestPrincipalIsAgentRunCaseInsensitive(t *testing.T) {
	cases := []struct {
		name      string
		principal *middleware.Principal
		want      bool
	}{
		{name: "nil principal", principal: nil, want: false},
		{name: "canonical lowercase role", principal: &middleware.Principal{Role: middleware.RoleAgentRun}, want: true},
		{name: "uppercase role", principal: &middleware.Principal{Role: middleware.Role("AGENT_RUN")}, want: true},
		{name: "mixed case with whitespace", principal: &middleware.Principal{Role: middleware.Role("  Agent_Run  ")}, want: true},
		{name: "kind agent_run fallback", principal: &middleware.Principal{Kind: "AGENT_RUN", Role: middleware.RoleLocalAdmin}, want: true},
		{name: "local admin is not agent run", principal: middleware.LocalAdminPrincipal(), want: false},
		{name: "ui client is not agent run", principal: &middleware.Principal{Role: middleware.RoleUIClient}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.principal.IsAgentRun(); got != tc.want {
				t.Fatalf("IsAgentRun() = %v, want %v (principal=%+v)", got, tc.want, tc.principal)
			}
		})
	}
}

type fakeNetConn struct {
	network.Conn
	remote net.Addr
}

func (f fakeNetConn) RemoteAddr() net.Addr { return f.remote }

type fakeAddr struct {
	netName string
	value   string
}

func (a fakeAddr) Network() string { return a.netName }
func (a fakeAddr) String() string  { return a.value }
