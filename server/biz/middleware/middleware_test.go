package middleware_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/hertz/pkg/network"
	"github.com/cloudwego/hertz/pkg/network/standard"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/tracer"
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

func decodeProblemDetail(t *testing.T, body []byte) errno.ProblemDetail {
	t.Helper()
	var pd errno.ProblemDetail
	if err := json.Unmarshal(body, &pd); err != nil {
		t.Fatalf("unmarshal problem detail %q: %v", string(body), err)
	}
	return pd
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

	// 3. Recovery catches panic -> 500 common.internal_error without leaking panic string.
	w4 := ut.PerformRequest(h.Engine, consts.MethodGet, "/panic", nil)
	if w4.Code != http.StatusInternalServerError {
		t.Fatalf("GET /panic status = %d, want 500", w4.Code)
	}
	if ct := w4.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
		t.Fatalf("panic Content-Type = %q, want application/problem+json", ct)
	}
	if strings.Contains(w4.Body.String(), "super-secret") {
		t.Fatalf("panic payload leaked into response body: %s", w4.Body.String())
	}
	pd := decodeProblemDetail(t, w4.Body.Bytes())
	if pd.Code != errno.InternalError.Code || pd.Status != http.StatusInternalServerError || pd.Origin != errno.OriginSystem {
		t.Fatalf("panic problem detail = %+v, want 500 common.internal_error", pd)
	}
	if capturedPanic != "super-secret-api-token-leaked-in-panic" {
		t.Fatalf("expected onPanic hook to capture panic, got %v", capturedPanic)
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestTraceIDHeaderAndWriteErrorObservability(t *testing.T) {
	memExp := tracetest.NewInMemoryExporter()
	prevTP := otel.GetTracerProvider()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(memExp))
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		_ = tp.Shutdown(context.Background())
		otel.SetTracerProvider(prevTP)
	})

	var logBuf syncBuffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prevLogger) })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 127.0.0.1:0: %v", err)
	}
	addr := ln.Addr().String()
	tracerOpt, traceMw := middleware.NewOTelTracing()
	h := server.New(
		tracerOpt,
		server.WithListener(ln),
		server.WithTransport(standard.NewTransporter),
		server.WithExitWaitTime(500*time.Millisecond),
	)
	h.Use(
		middleware.RequestID(),
		traceMw,
		middleware.TraceID(),
		middleware.Recovery(),
	)
	h.GET("/ok", func(_ context.Context, c *app.RequestContext) {
		c.JSON(consts.StatusOK, map[string]string{"hello": "world"})
	})
	h.GET("/err422", func(ctx context.Context, c *app.RequestContext) {
		middleware.WriteError(ctx, c, errno.ValidationError.
			WithMessage("name is required").
			WithFields(errno.FieldError{Path: "/name", Reason: "required", Message: "name is required"}).
			WithDiagnosis(errno.CategoryValidation, errno.StageHTTPBind, "missing_name"))
	})
	h.GET("/err429", func(ctx context.Context, c *app.RequestContext) {
		middleware.WriteError(ctx, c, errno.UpstreamRateLimited.
			WithMessage("upstream throttled").
			WithRetryAfterDuration(17*time.Second).
			WithDiagnosis(errno.CategoryUpstream, errno.StageConnectorIO, "github_rate_limited"))
	})
	h.GET("/err503", func(ctx context.Context, c *app.RequestContext) {
		middleware.WriteError(ctx, c, errno.ServiceUnavailable.
			WithMessage("backing off").
			WithRetryAfter(9).
			WithDiagnosis(errno.CategoryRuntime, errno.StageService, "draining"))
	})
	h.GET("/err500", func(ctx context.Context, c *app.RequestContext) {
		middleware.WriteError(ctx, c, errno.InternalError.
			WithCause(errors.New("sqlite locked: SELECT * FROM secrets")).
			WithDiagnosis(errno.CategoryStorage, errno.StageDALTx, "sqlite_busy"))
	})
	h.GET("/panic-traced", func(_ context.Context, _ *app.RequestContext) {
		panic("boom-internal-token")
	})

	go func() { _ = h.Run() }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, dialErr := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			break
		}
		runtime.Gosched()
	}
	t.Cleanup(func() {
		shCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = h.Shutdown(shCtx)
	})

	doGet := func(path string) (int, http.Header, []byte) {
		t.Helper()
		req, reqErr := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+addr+path, nil)
		if reqErr != nil {
			t.Fatalf("NewRequest %s: %v", path, reqErr)
		}
		resp, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			t.Fatalf("GET %s: %v", path, doErr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, resp.Header, raw
	}

	// 1. 2xx response gets X-Trace-ID header without polluting 2xx JSON body.
	stOK, hdrOK, bodyOK := doGet("/ok")
	if stOK != http.StatusOK {
		t.Fatalf("GET /ok status = %d, want 200", stOK)
	}
	okTrace := hdrOK.Get("X-Trace-ID")
	if !tracer.IsValidTraceID(okTrace) {
		t.Fatalf("GET /ok missing valid X-Trace-ID, got %q", okTrace)
	}
	if strings.Contains(string(bodyOK), "trace_id") || strings.TrimSpace(string(bodyOK)) != `{"hello":"world"}` {
		t.Fatalf("2xx body polluted: %s", string(bodyOK))
	}

	// 2. 422 response carries flat ProblemDetail + trace_id + fields and does NOT mark span ERROR.
	st422, hdr422, body422 := doGet("/err422")
	if st422 != http.StatusUnprocessableEntity {
		t.Fatalf("GET /err422 status = %d, want 422", st422)
	}
	pd422 := decodeProblemDetail(t, body422)
	if pd422.Code != errno.ValidationError.Code || pd422.TraceID == "" || pd422.TraceID != hdr422.Get("X-Trace-ID") {
		t.Fatalf("unexpected 422 problem detail: %+v (header=%q)", pd422, hdr422.Get("X-Trace-ID"))
	}
	if len(pd422.Fields) != 1 || pd422.Fields[0].Path != "/name" || pd422.Retryable {
		t.Fatalf("unexpected 422 fields/retryable: %+v", pd422)
	}

	// 3. 429 and explicit 503 emit standard Retry-After header matching retry_after_seconds.
	st429, hdr429, body429 := doGet("/err429")
	if st429 != http.StatusTooManyRequests || hdr429.Get("Retry-After") != "17" {
		t.Fatalf("GET /err429 status=%d Retry-After=%q, want 429 and 17", st429, hdr429.Get("Retry-After"))
	}
	pd429 := decodeProblemDetail(t, body429)
	if pd429.RetryAfterSeconds == nil || *pd429.RetryAfterSeconds != 17 || !pd429.Retryable {
		t.Fatalf("unexpected 429 ProblemDetail: %+v", pd429)
	}
	st503, hdr503, body503 := doGet("/err503")
	if st503 != http.StatusServiceUnavailable || hdr503.Get("Retry-After") != "9" {
		t.Fatalf("GET /err503 status=%d Retry-After=%q, want 503 and 9", st503, hdr503.Get("Retry-After"))
	}
	pd503 := decodeProblemDetail(t, body503)
	if pd503.RetryAfterSeconds == nil || *pd503.RetryAfterSeconds != 9 {
		t.Fatalf("unexpected 503 ProblemDetail: %+v", pd503)
	}

	// 4. 500 leaks zero SQL/cause/stacktrace in JSON, but logs structured diagnostics + marks span ERROR.
	st500, hdr500, body500 := doGet("/err500")
	if st500 != http.StatusInternalServerError {
		t.Fatalf("GET /err500 status = %d, want 500", st500)
	}
	raw500 := string(body500)
	for _, forbidden := range []string{"sqlite", "SELECT", "stacktrace", "sqlite_busy", "dal_tx"} {
		if strings.Contains(raw500, forbidden) {
			t.Fatalf("500 response leaked internal text %q: %s", forbidden, raw500)
		}
	}
	pd500 := decodeProblemDetail(t, body500)
	if !tracer.IsValidTraceID(pd500.TraceID) || pd500.TraceID != hdr500.Get("X-Trace-ID") {
		t.Fatalf("500 trace_id mismatch: body=%q header=%q", pd500.TraceID, hdr500.Get("X-Trace-ID"))
	}
	logText := logBuf.String()
	for _, wantLog := range []string{pd500.TraceID, `"code":"common.internal_error"`, `"stage":"dal_tx"`, `"reason":"sqlite_busy"`, `"stacktrace"`} {
		if !strings.Contains(logText, wantLog) {
			t.Fatalf("server slog missing %q in:\n%s", wantLog, logText)
		}
	}

	// 5. Panic recovery inside otelMw records on the live OTel span and includes trace_id.
	stPanic, _, bodyPanic := doGet("/panic-traced")
	if stPanic != http.StatusInternalServerError {
		t.Fatalf("GET /panic-traced status = %d, want 500", stPanic)
	}
	pdPanic := decodeProblemDetail(t, bodyPanic)
	if !tracer.IsValidTraceID(pdPanic.TraceID) || strings.Contains(string(bodyPanic), "boom-internal-token") {
		t.Fatalf("unexpected panic response: %+v body=%s", pdPanic, string(bodyPanic))
	}

	// Verify OTel spans: wait briefly for Hertz ServerTracer.Finish to end the
	// last HTTP response span after the client receives the response bytes.
	spansByTrace := make(map[string]tracetest.SpanStub)
	waitDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitDeadline) {
		for _, sp := range memExp.GetSpans() {
			spansByTrace[sp.SpanContext.TraceID().String()] = sp
		}
		if _, has422 := spansByTrace[pd422.TraceID]; has422 {
			if _, has500 := spansByTrace[pd500.TraceID]; has500 {
				if _, hasPanic := spansByTrace[pdPanic.TraceID]; hasPanic {
					break
				}
			}
		}
		runtime.Gosched()
	}
	sp422, ok := spansByTrace[pd422.TraceID]
	if !ok {
		t.Fatalf("missing OTel span for 422 trace %s", pd422.TraceID)
	}
	if sp422.Status.Code == codes.Error {
		t.Fatalf("4xx span must not be marked codes.Error: %+v", sp422.Status)
	}
	sp500, ok := spansByTrace[pd500.TraceID]
	if !ok || sp500.Status.Code != codes.Error {
		t.Fatalf("expected 500 span marked codes.Error, got ok=%v status=%+v", ok, sp500.Status)
	}
	spPanic, ok := spansByTrace[pdPanic.TraceID]
	if !ok || spPanic.Status.Code != codes.Error {
		t.Fatalf("expected panic span marked codes.Error, got ok=%v status=%+v", ok, spPanic.Status)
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
	if pd := decodeProblemDetail(t, wDenied.Body.Bytes()); pd.Code != errno.PayloadTooLarge.Code {
		t.Fatalf("expected common.payload_too_large, got %+v", pd)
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
	if pd := decodeProblemDetail(t, w3.Body.Bytes()); pd.Code != errno.IdempotencyConflict.Code {
		t.Fatalf("expected common.idempotency_conflict, got %+v", pd)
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
	if pd := decodeProblemDetail(t, wDelB.Body.Bytes()); pd.Code != errno.IdempotencyConflict.Code {
		t.Fatalf("expected common.idempotency_conflict on cross-entity delete, got %+v", pd)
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
			"tok-agent":  {Kind: "agent_run", Role: middleware.RoleAgentRun, AgentScope: &middleware.AgentScope{RunID: "run_1", SessionID: "sess_1", BotID: "bot_1"}},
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

	// Missing auth -> 401 auth.unauthenticated.
	wMissing := ut.PerformRequest(h.Engine, consts.MethodGet, "/v1/control", nil)
	if wMissing.Code != http.StatusUnauthorized {
		t.Fatalf("missing auth status = %d, want 401", wMissing.Code)
	}
	if pd := decodeProblemDetail(t, wMissing.Body.Bytes()); pd.Code != errno.AuthUnauthenticated.Code {
		t.Fatalf("expected auth.unauthenticated, got %+v", pd)
	}

	// Invalid bearer -> 401 auth.unauthenticated.
	wBad := ut.PerformRequest(h.Engine, consts.MethodGet, "/v1/control", nil, ut.Header{Key: "Authorization", Value: "Bearer bad"})
	if wBad.Code != http.StatusUnauthorized {
		t.Fatalf("invalid bearer status = %d, want 401", wBad.Code)
	}
	if pd := decodeProblemDetail(t, wBad.Body.Bytes()); pd.Code != errno.AuthUnauthenticated.Code {
		t.Fatalf("expected auth.unauthenticated, got %+v", pd)
	}

	// agent_run token over loopback on host-only endpoint -> 403 auth.host_token_required.
	rcAgent := app.NewContext(0)
	rcAgent.Request.SetMethod(consts.MethodGet)
	rcAgent.Request.SetRequestURI("/v1/admin-only")
	rcAgent.Request.Header.Set("Authorization", "Bearer tok-agent")
	rcAgent.SetConn(fakeNetConn{remote: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 51234}})
	h.ServeHTTP(context.Background(), rcAgent)
	if rcAgent.Response.StatusCode() != http.StatusForbidden {
		t.Fatalf("agent_run on /v1/admin-only status = %d, want 403", rcAgent.Response.StatusCode())
	}
	if pd := decodeProblemDetail(t, rcAgent.Response.Body()); pd.Code != errno.AuthHostTokenRequired.Code {
		t.Fatalf("expected auth.host_token_required, got %+v", pd)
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

	// Draining rejects write with 503 common.service_unavailable.
	wDrain := ut.PerformRequest(h.Engine, consts.MethodPost, "/v1/draining-write", nil, ut.Header{Key: "Authorization", Value: "Bearer tok-admin"})
	if wDrain.Code != http.StatusServiceUnavailable {
		t.Fatalf("draining write status = %d, want 503", wDrain.Code)
	}
	if pd := decodeProblemDetail(t, wDrain.Body.Bytes()); pd.Code != errno.ServiceUnavailable.Code {
		t.Fatalf("expected common.service_unavailable, got %+v", pd)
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

	// Missing principal -> 401 auth.unauthenticated.
	wUnauth := ut.PerformRequest(h.Engine, consts.MethodGet, "/v1/unauth-scope", nil)
	if wUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("RequireScope without Auth status = %d, want 401", wUnauth.Code)
	}
	if pd := decodeProblemDetail(t, wUnauth.Body.Bytes()); pd.Code != errno.AuthUnauthenticated.Code {
		t.Fatalf("expected auth.unauthenticated, got %+v", pd)
	}

	// Missing api:write -> 403 auth.forbidden with required_scope detail.
	wDenied := ut.PerformRequest(h.Engine, consts.MethodPost, "/v1/scoped-write", nil, ut.Header{Key: "Authorization", Value: "Bearer tok-read-only"})
	if wDenied.Code != http.StatusForbidden {
		t.Fatalf("read-only token on scoped write status = %d, want 403", wDenied.Code)
	}
	pd := decodeProblemDetail(t, wDenied.Body.Bytes())
	if pd.Code != errno.AuthForbidden.Code || pd.Details["required_scope"] != "api:write" {
		t.Fatalf("expected auth.forbidden with required_scope=api:write, got %+v", pd)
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

func TestWriteErrorSanitizeInstancePathUTF8RuneSafe(t *testing.T) {
	h := server.New(server.WithHostPorts("127.0.0.1:0"), server.WithTransport(standard.NewTransporter))
	h.GET("/v1/*rest", func(ctx context.Context, c *app.RequestContext) {
		middleware.WriteError(ctx, c, errno.NotFound.WithMessage("missing"))
	})

	// Construct a path >256 bytes using 3-byte UTF-8 runes so byte offset 256
	// falls inside a multi-byte rune.
	longUTF8Path := "/v1/a" + strings.Repeat("中", 100)
	w := ut.PerformRequest(h.Engine, consts.MethodGet, longUTF8Path, nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (body=%s)", w.Code, w.Body.String())
	}
	pd := decodeProblemDetail(t, w.Body.Bytes())
	if !utf8.ValidString(pd.Instance) {
		t.Fatalf("ProblemDetail.Instance split a multi-byte UTF-8 rune: %q", pd.Instance)
	}
	if len(pd.Instance) == 0 || len(pd.Instance) > 256 {
		t.Fatalf("ProblemDetail.Instance byte len = %d, want in (0, 256]", len(pd.Instance))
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

type failingSaveIdempotencyStore struct {
	middleware.IdempotencyStore
	saveCalls atomic.Int32
}

func (s *failingSaveIdempotencyStore) Save(_ context.Context, _ middleware.IdempotencyRecord) error {
	s.saveCalls.Add(1)
	return errors.New("simulated sqlite disk full")
}

func TestIdempotencySaveErrorDoesNotDropResponse(t *testing.T) {
	store := &failingSaveIdempotencyStore{IdempotencyStore: middleware.NewMemoryIdempotencyStore()}
	h := server.New(server.WithTransport(standard.NewTransporter))
	h.Use(middleware.Idempotency(store))
	h.POST("/v1/save-err", func(_ context.Context, c *app.RequestContext) {
		c.JSON(consts.StatusCreated, map[string]string{"status": "created"})
	})

	body := `{"name":"x"}`
	w := ut.PerformRequest(h.Engine, consts.MethodPost, "/v1/save-err",
		&ut.Body{Body: strings.NewReader(body), Len: len(body)},
		ut.Header{Key: middleware.IdempotencyKeyHeader, Value: "idem-save-err-1"},
	)
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 even when store.Save fails", w.Code)
	}
	if store.saveCalls.Load() != 1 {
		t.Fatalf("expected 1 store.Save call, got %d", store.saveCalls.Load())
	}
}
