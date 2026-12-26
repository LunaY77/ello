package logger

import (
	"compress/gzip"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	collectorlogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/proto"
)

type capturedOTLPRequest struct {
	Path        string
	AuthHeader  string
	ExtraHeader string
	Encoding    string
	Payload     *collectorlogspb.ExportLogsServiceRequest
}

func startMockOTLPServer(t *testing.T, useTLS bool) (*httptest.Server, *[]capturedOTLPRequest, *sync.Mutex) {
	t.Helper()
	var (
		mu       sync.Mutex
		captured []capturedOTLPRequest
	)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var bodyReader io.Reader = r.Body
		if strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
			gz, err := gzip.NewReader(r.Body)
			if err != nil {
				http.Error(w, "bad gzip", http.StatusBadRequest)
				return
			}
			defer func() { _ = gz.Close() }()
			bodyReader = gz
		}
		raw, err := io.ReadAll(bodyReader)
		if err != nil {
			http.Error(w, "read error", http.StatusInternalServerError)
			return
		}
		reqPB := &collectorlogspb.ExportLogsServiceRequest{}
		if err := proto.Unmarshal(raw, reqPB); err != nil {
			http.Error(w, "protobuf decode failed: "+err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		captured = append(captured, capturedOTLPRequest{
			Path:        r.URL.Path,
			AuthHeader:  r.Header.Get("Authorization"),
			ExtraHeader: r.Header.Get("X-Ello-Env"),
			Encoding:    r.Header.Get("Content-Encoding"),
			Payload:     reqPB,
		})
		mu.Unlock()

		respBytes, _ := proto.Marshal(&collectorlogspb.ExportLogsServiceResponse{})
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(respBytes)
	})
	if useTLS {
		return httptest.NewTLSServer(handler), &captured, &mu
	}
	return httptest.NewServer(handler), &captured, &mu
}

func TestOTLPBatchPushRedactionTraceBindingAndCleanShutdown(t *testing.T) {
	// Not parallel so goroutine leak measurement is deterministic.
	const (
		otlpBearer = "otlp-bearer-secret-9876543210abcdef"
		leakedERT  = "ert_0123456789abcdef0123456789abcdef"
	)

	srv, captured, mu := startMockOTLPServer(t, false)
	defer srv.Close()

	// Snapshot baseline goroutines after test server startup.
	runtime.GC()
	baselineGoroutines := runtime.NumGoroutine()

	logDir := filepath.Join(t.TempDir(), "otlp-logs")
	callerHeaders := map[string]string{"X-Ello-Env": "test-live"}

	l, err := New(Config{
		Level:  "info",
		LogDir: logDir,
		OTLP: OTLPConfig{
			Endpoint:       srv.URL, // lacks /v1/logs; must normalize to /v1/logs
			BearerToken:    otlpBearer,
			Headers:        callerHeaders,
			ServiceName:    "ello-server-test",
			ServiceVersion: "1.0.0",
			Timeout:        3 * time.Second,
			ExportInterval: 20 * time.Millisecond,
		},
	})
	if err != nil {
		t.Fatalf("New with OTLP: %v", err)
	}

	// Verify callerHeaders was not mutated by Authorization injection.
	if _, mutated := callerHeaders["Authorization"]; mutated {
		t.Fatalf("caller OTLP Headers map was mutated")
	}

	tp := sdktrace.NewTracerProvider()
	defer func() { _ = tp.Shutdown(context.Background()) }()
	spanCtx, span := tp.Tracer("otlp-log-test").Start(context.Background(), "handle.request")
	sc := span.SpanContext()

	ctx := With(spanCtx, "bot_id", "bot_otlp", "Authorization", "Bearer should-never-leave-host")
	l.Debug(ctx, "debug should not reach otlp at info level")
	l.Info(ctx, "otlp info with "+otlpBearer+" and "+leakedERT, "password", "pw-secret")
	l.ErrorErr(ctx, "otlp error", errors.New("failed using "+leakedERT))
	span.End()

	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := l.Shutdown(shutCtx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	mu.Lock()
	reqs := append([]capturedOTLPRequest(nil), (*captured)...)
	mu.Unlock()
	if len(reqs) == 0 {
		t.Fatalf("expected at least 1 OTLP export request")
	}

	var records []*logspb.LogRecord
	var serviceName string
	for _, req := range reqs {
		if req.Path != DefaultOTLPLogsPath {
			t.Fatalf("OTLP path = %q, want %q", req.Path, DefaultOTLPLogsPath)
		}
		if req.AuthHeader != "Bearer "+otlpBearer {
			t.Fatalf("Authorization header = %q, want Bearer <token>", req.AuthHeader)
		}
		if req.ExtraHeader != "test-live" {
			t.Fatalf("X-Ello-Env header = %q, want test-live", req.ExtraHeader)
		}
		for _, rl := range req.Payload.GetResourceLogs() {
			for _, attr := range rl.GetResource().GetAttributes() {
				if attr.GetKey() == "service.name" {
					serviceName = attr.GetValue().GetStringValue()
				}
			}
			for _, sl := range rl.GetScopeLogs() {
				records = append(records, sl.GetLogRecords()...)
			}
		}
	}

	if serviceName != "ello-server-test" {
		t.Fatalf("OTLP resource service.name = %q, want ello-server-test", serviceName)
	}
	if len(records) != 2 {
		t.Fatalf("OTLP received %d log records, want 2 (INFO + ERROR; DEBUG filtered)", len(records))
	}

	for _, rec := range records {
		gotTraceHex := hex.EncodeToString(rec.GetTraceId())
		gotSpanHex := hex.EncodeToString(rec.GetSpanId())
		if gotTraceHex != sc.TraceID().String() {
			t.Fatalf("OTLP LogRecord.TraceId = %q, want %q", gotTraceHex, sc.TraceID().String())
		}
		if gotSpanHex != sc.SpanID().String() {
			t.Fatalf("OTLP LogRecord.SpanId = %q, want %q", gotSpanHex, sc.SpanID().String())
		}
		body := rec.GetBody().GetStringValue()
		if strings.Contains(body, otlpBearer) || strings.Contains(body, leakedERT) {
			t.Fatalf("OTLP LogRecord body leaked secret: %q", body)
		}
		for _, attr := range rec.GetAttributes() {
			valStr := attr.GetValue().GetStringValue()
			if strings.Contains(valStr, otlpBearer) || strings.Contains(valStr, leakedERT) ||
				strings.Contains(valStr, "should-never-leave-host") || strings.Contains(valStr, "pw-secret") {
				t.Fatalf("OTLP LogRecord attr %q leaked secret: %q", attr.GetKey(), valStr)
			}
		}
	}

	// Verify local JSONL files also received both records without leaking the OTLP bearer token.
	serverRecs := readJSONLines(t, filepath.Join(logDir, DefaultServerLogFile))
	if len(serverRecs) != 2 {
		t.Fatalf("local server log count = %d, want 2", len(serverRecs))
	}
	errorRecs := readJSONLines(t, filepath.Join(logDir, DefaultErrorLogFile))
	if len(errorRecs) != 1 {
		t.Fatalf("local error log count = %d, want 1", len(errorRecs))
	}
	if strings.Contains(serverRecs[0]["msg"].(string), otlpBearer) {
		t.Fatalf("OTLP bearer token leaked into local JSONL: %v", serverRecs[0]["msg"])
	}

	// Allow BatchProcessor goroutines to exit cleanly after Shutdown.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= baselineGoroutines+2 {
			break
		}
		runtime.Gosched()
	}
	if after := runtime.NumGoroutine(); after > baselineGoroutines+2 {
		t.Fatalf("goroutine count after Shutdown = %d, baseline = %d (potential leak)", after, baselineGoroutines)
	}
}

func TestOTLPBareHostAndTLSGzipPush(t *testing.T) {
	t.Parallel()

	// Test bare host:port normalization with Insecure=true against local server.
	srv, captured, mu := startMockOTLPServer(t, false)
	defer srv.Close()
	bareHost := strings.TrimPrefix(srv.URL, "http://")

	l1, err := New(Config{
		OTLP: OTLPConfig{
			Endpoint: bareHost,
			Insecure: true,
			UseGzip:  true,
		},
	})
	if err != nil {
		t.Fatalf("New bare host OTLP: %v", err)
	}
	l1.Info(context.Background(), "bare host push")
	if err := l1.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown bare host: %v", err)
	}

	mu.Lock()
	if len(*captured) != 1 || (*captured)[0].Path != DefaultOTLPLogsPath || (*captured)[0].Encoding != "gzip" {
		mu.Unlock()
		t.Fatalf("unexpected bare host OTLP capture: %+v", *captured)
	}
	mu.Unlock()

	// Test HTTPS OTLP push with explicit /custom/v1/logs path and custom TLS client.
	tlsSrv, tlsCaptured, tlsMu := startMockOTLPServer(t, true)
	defer tlsSrv.Close()

	l2, err := New(Config{
		OTLP: OTLPConfig{
			Endpoint:   tlsSrv.URL + "/custom/v1/logs",
			HTTPClient: tlsSrv.Client(),
		},
	})
	if err != nil {
		t.Fatalf("New TLS OTLP: %v", err)
	}
	l2.Info(context.Background(), "tls push")
	if err := l2.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown TLS: %v", err)
	}

	tlsMu.Lock()
	if len(*tlsCaptured) != 1 || (*tlsCaptured)[0].Path != "/custom/v1/logs" {
		tlsMu.Unlock()
		t.Fatalf("unexpected TLS OTLP capture: %+v", *tlsCaptured)
	}
	tlsMu.Unlock()
}

func TestOTLPEndpointSecurityValidation(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		cfg  OTLPConfig
	}{
		{
			name: "cleartext public with bearer token",
			cfg: OTLPConfig{
				Endpoint:    "http://collector.example.com/v1/logs",
				BearerToken: "secret-token",
			},
		},
		{
			name: "embedded userinfo credentials",
			cfg: OTLPConfig{
				Endpoint: "https://user:pass@collector.example.com/v1/logs",
			},
		},
		{
			name: "query parameter smuggling",
			cfg: OTLPConfig{
				Endpoint: "https://collector.example.com/v1/logs?token=abc",
			},
		},
		{
			name: "fragment smuggling",
			cfg: OTLPConfig{
				Endpoint: "https://collector.example.com/v1/logs#frag",
			},
		},
		{
			name: "cloud metadata link-local IP",
			cfg: OTLPConfig{
				Endpoint: "https://169.254.169.254/v1/logs",
			},
		},
		{
			name: "gcp metadata hostname",
			cfg: OTLPConfig{
				Endpoint: "https://metadata.google.internal/v1/logs",
			},
		},
		{
			name: "cleartext private LAN endpoint",
			cfg: OTLPConfig{
				Endpoint: "http://10.0.0.5:4318/v1/logs",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := New(Config{OTLP: tc.cfg}); err == nil {
				t.Fatalf("expected endpoint %q to be rejected", tc.cfg.Endpoint)
			}
		})
	}
}

func TestPrepareOTLPHeadersCaseCollisionAndBareSecretRedaction(t *testing.T) {
	t.Parallel()

	const (
		lowerOldToken = "old-header-token-111111"
		upperOldToken = "older-header-token-222222"
		winnerToken   = "winner-bearer-token-333333"
		bareHeaderTok = "header-only-bare-token-444444"
		basicCreds    = "dXNlcjpzdXBlcnNlY3JldA=="
	)

	// 1. BearerToken must remove all case-variants of Authorization deterministically.
	caller := map[string]string{
		"authorization": "Bearer " + lowerOldToken,
		"AUTHORIZATION": "Bearer " + upperOldToken,
		"X-Env":         "dev",
	}
	headers, secrets := prepareOTLPHeaders(caller, winnerToken)
	authKeys := 0
	for k, v := range headers {
		if strings.EqualFold(k, "Authorization") {
			authKeys++
			if k != "Authorization" || v != "Bearer "+winnerToken {
				t.Fatalf("unexpected Authorization header %q=%q, want Authorization=Bearer %s", k, v, winnerToken)
			}
		}
	}
	if authKeys != 1 {
		t.Fatalf("expected exactly 1 Authorization header, got %d (%v)", authKeys, headers)
	}
	if caller["authorization"] != "Bearer "+lowerOldToken {
		t.Fatalf("caller headers map was mutated")
	}

	// Verify bare tokens stripped from Authorization headers are registered in secrets.
	secretSet := make(map[string]struct{}, len(secrets))
	for _, s := range secrets {
		secretSet[s] = struct{}{}
	}
	for _, want := range []string{lowerOldToken, upperOldToken, winnerToken} {
		if _, ok := secretSet[want]; !ok {
			t.Fatalf("expected secret %q to be registered, got %v", want, secrets)
		}
	}

	// 2. End-to-end: lowercase authorization header bare token and Basic token are redacted even without prefix.
	srv, captured, mu := startMockOTLPServer(t, false)
	defer srv.Close()

	var logBuf strings.Builder
	l, err := New(Config{
		Console:       true,
		ConsoleFormat: ConsoleFormatJSON,
		ConsoleWriter: &logBuf,
		OTLP: OTLPConfig{
			Endpoint: srv.URL,
			Headers: map[string]string{
				"authorization":       "Bearer " + bareHeaderTok,
				"proxy-authorization": "Basic " + basicCreds,
			},
			ExportInterval: 20 * time.Millisecond,
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	l.Info(context.Background(), "bare secret leak test: "+bareHeaderTok+" and "+basicCreds)
	if err := l.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	if strings.Contains(logBuf.String(), bareHeaderTok) || strings.Contains(logBuf.String(), basicCreds) {
		t.Fatalf("bare Authorization header secret leaked in local log: %s", logBuf.String())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(*captured) != 1 {
		t.Fatalf("expected 1 OTLP request, got %d", len(*captured))
	}
	if (*captured)[0].AuthHeader != "Bearer "+bareHeaderTok {
		t.Fatalf("wire Authorization = %q, want Bearer %s", (*captured)[0].AuthHeader, bareHeaderTok)
	}
	for _, rl := range (*captured)[0].Payload.GetResourceLogs() {
		for _, sl := range rl.GetScopeLogs() {
			for _, rec := range sl.GetLogRecords() {
				body := rec.GetBody().GetStringValue()
				if strings.Contains(body, bareHeaderTok) || strings.Contains(body, basicCreds) {
					t.Fatalf("bare Authorization header secret leaked in OTLP body: %q", body)
				}
			}
		}
	}
}
