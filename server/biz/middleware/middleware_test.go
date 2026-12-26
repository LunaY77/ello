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

func TestExtractRealClientIPStrictTransportPeer(t *testing.T) {
	// 1. Real TCP peer IP is extracted directly from c.RemoteAddr(), ignoring
	//    spoofed X-Forwarded-For / X-Real-IP headers and SetClientIPFunc.
	rc := app.NewContext(0)
	rc.Request.SetMethod(consts.MethodGet)
	rc.Request.SetRequestURI("/v1/health")
	rc.Request.Header.Set("X-Forwarded-For", "127.0.0.1")
	rc.Request.Header.Set("X-Real-IP", "127.0.0.1")
	rc.SetClientIPFunc(func(*app.RequestContext) string { return "127.0.0.1" })
	rc.SetConn(fakeNetConn{remote: &net.TCPAddr{IP: net.ParseIP("8.8.8.8"), Port: 54321}})

	addr, isUnix, ok := middleware.ExtractRealClientIP(rc)
	if !ok || isUnix || addr != netip.MustParseAddr("8.8.8.8") {
		t.Fatalf("ExtractRealClientIP(public TCP) = (%v, %v, %v), want (8.8.8.8, false, true)", addr, isUnix, ok)
	}

	// 2. IPv4-mapped IPv6 addresses are unmapped to canonical IPv4, and zone IDs stripped.
	for _, tc := range []struct {
		name   string
		remote net.Addr
		want   netip.Addr
	}{
		{name: "ipv4_loopback", remote: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 41000}, want: netip.MustParseAddr("127.0.0.1")},
		{name: "ipv6_loopback", remote: &net.TCPAddr{IP: net.ParseIP("::1"), Port: 41000}, want: netip.MustParseAddr("::1")},
		{name: "ipv4_mapped_ipv6", remote: &net.TCPAddr{IP: net.ParseIP("::ffff:100.84.12.9"), Port: 41000}, want: netip.MustParseAddr("100.84.12.9")},
		{name: "string_addr_with_zone", remote: fakeAddr{netName: "tcp", value: "[fe80::1%en0]:41000"}, want: netip.MustParseAddr("fe80::1")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := app.NewContext(0)
			c.SetConn(fakeNetConn{remote: tc.remote})
			got, unix, valid := middleware.ExtractRealClientIP(c)
			if !valid || unix || got != tc.want {
				t.Fatalf("ExtractRealClientIP(%s) = (%v, %v, %v), want (%v, false, true)", tc.name, got, unix, valid, tc.want)
			}
		})
	}

	// 3. Unix domain sockets (both *net.UnixAddr and custom unix net.Addr) report isUnix=true.
	for _, tc := range []struct {
		name   string
		remote net.Addr
	}{
		{name: "unix_addr", remote: &net.UnixAddr{Name: "/tmp/ello.sock", Net: "unix"}},
		{name: "custom_unix_addr", remote: fakeAddr{netName: "unix", value: ""}},
		{name: "custom_unixpacket_addr", remote: fakeAddr{netName: "unixpacket", value: ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := app.NewContext(0)
			c.SetConn(fakeNetConn{remote: tc.remote})
			_, unix, valid := middleware.ExtractRealClientIP(c)
			if !valid || !unix {
				t.Fatalf("ExtractRealClientIP(%s) = (_, %v, %v), want (_, true, true)", tc.name, unix, valid)
			}
		})
	}

	// 4. Fail-closed regression: nil context, nil remote (Hertz zeroTCPAddr 0.0.0.0:0),
	//    typed-nil *net.UnixAddr / *net.TCPAddr, and empty/invalid addresses must
	//    never panic or pass IsLoopbackOrUnixPeer.
	if _, unix, valid := middleware.ExtractRealClientIP(nil); valid || unix {
		t.Fatalf("ExtractRealClientIP(nil) = (_, %v, %v), want (_, false, false)", unix, valid)
	}
	nilRemoteRC := app.NewContext(0)
	nilRemoteRC.SetConn(fakeNetConn{remote: nil})
	if addr, unix, _ := middleware.ExtractRealClientIP(nilRemoteRC); unix || addr.IsLoopback() || middleware.IsLoopbackOrUnixPeer(nilRemoteRC) {
		t.Fatalf("nil remote unexpectedly treated as loopback/unix: addr=%v unix=%v", addr, unix)
	}

	var nilUnix *net.UnixAddr
	var nilTCP *net.TCPAddr
	invalidAddrs := []struct {
		name   string
		remote net.Addr
	}{
		{name: "typed nil UnixAddr", remote: nilUnix},
		{name: "typed nil TCPAddr", remote: nilTCP},
		{name: "tcp empty addr", remote: fakeAddr{netName: "tcp", value: ""}},
		{name: "tcp at-sign addr", remote: fakeAddr{netName: "tcp", value: "@"}},
		{name: "empty network and addr", remote: fakeAddr{netName: "", value: ""}},
		{name: "unparseable addr", remote: fakeAddr{netName: "tcp", value: "not-an-ip"}},
	}
	for _, tc := range invalidAddrs {
		t.Run(tc.name, func(t *testing.T) {
			c := app.NewContext(0)
			c.SetConn(fakeNetConn{remote: tc.remote})
			_, unix, valid := middleware.ExtractRealClientIP(c)
			if valid || unix || middleware.IsLoopbackOrUnixPeer(c) {
				t.Fatalf("ExtractRealClientIP(%s) = (_, %v, %v), want (_, false, false)", tc.name, unix, valid)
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
