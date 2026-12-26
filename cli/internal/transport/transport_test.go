package transport

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNewClientHostSafetyGuard(t *testing.T) {
	cases := []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{
			name:    "loopback ipv4 with token allowed",
			cfg:     Config{BaseURL: "http://127.0.0.1:18421", Token: "secret-tok"},
			wantErr: false,
		},
		{
			name:    "localhost with token allowed",
			cfg:     Config{BaseURL: "http://localhost:18421", Token: "secret-tok"},
			wantErr: false,
		},
		{
			name:    "https remote with token allowed",
			cfg:     Config{BaseURL: "https://ello.example.com", Token: "secret-tok"},
			wantErr: false,
		},
		{
			name:    "cleartext http remote with token rejected",
			cfg:     Config{BaseURL: "http://ello.example.com", Token: "secret-tok"},
			wantErr: true,
		},
		{
			name:    "embedded userinfo rejected",
			cfg:     Config{BaseURL: "http://user:pass@127.0.0.1:18421", Token: "secret-tok"},
			wantErr: true,
		},
		{
			name:    "query string smuggling rejected",
			cfg:     Config{BaseURL: "http://127.0.0.1:18421?x=1"},
			wantErr: true,
		},
		{
			name:    "bare trailing question mark rejected",
			cfg:     Config{BaseURL: "http://127.0.0.1:18421?"},
			wantErr: true,
		},
		{
			name:    "fragment smuggling rejected",
			cfg:     Config{BaseURL: "http://127.0.0.1:18421#frag"},
			wantErr: true,
		},
		{
			name:    "bare trailing hash fragment rejected",
			cfg:     Config{BaseURL: "http://127.0.0.1:18421#"},
			wantErr: true,
		},
		{
			name:    "path traversal rejected",
			cfg:     Config{BaseURL: "http://127.0.0.1:18421/api/../admin"},
			wantErr: true,
		},
		{
			name:    "unix socket traversal rejected",
			cfg:     Config{BaseURL: "unix:///tmp/../evil.sock"},
			wantErr: true,
		},
		{
			name:    "unix socket NUL byte rejected",
			cfg:     Config{BaseURL: "unix:///tmp/ello\x00.sock"},
			wantErr: true,
		},
		{
			name:    "control character in header rejected",
			cfg:     Config{BaseURL: "http://127.0.0.1:18421", Headers: map[string]string{"X-Test": "bad\r\nval"}},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewClient(tc.cfg)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error for %+v, got nil", tc.cfg)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error for %+v: %v", tc.cfg, err)
			}
		})
	}
}

func TestClientLoopbackRetryAfterAndWithHeader(t *testing.T) {
	var gotIdem string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotIdem = r.Header.Get("Idempotency-Key")
		if r.URL.Path == "/v1/rate-limited" {
			w.Header().Set("Retry-After", "42")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":"RATE_LIMITED","message":"slow down","retryable":true}}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"UNAUTHORIZED","message":"bad token","retryable":false}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	okClient, err := NewClient(Config{BaseURL: srv.URL, Token: "test-token"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	var res map[string]bool
	if err := okClient.WithHeader("Idempotency-Key", "idem-123").DoJSON(context.Background(), http.MethodGet, "/v1/ping", nil, nil, &res); err != nil {
		t.Fatalf("DoJSON failed: %v", err)
	}
	if !res["ok"] || gotIdem != "idem-123" {
		t.Fatalf("unexpected response=%+v idem=%q", res, gotIdem)
	}

	err = okClient.DoJSON(context.Background(), http.MethodGet, "/v1/rate-limited", nil, nil, &res)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusTooManyRequests || apiErr.RetryAfterSeconds == nil || *apiErr.RetryAfterSeconds != 42 {
		t.Fatalf("expected 429 APIError with RetryAfterSeconds=42, got %#v (err=%v)", apiErr, err)
	}

	badClient, err := NewClient(Config{BaseURL: srv.URL, Token: "wrong"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	err = badClient.DoJSON(context.Background(), http.MethodGet, "/v1/ping", nil, nil, &res)
	apiErr = nil
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized || apiErr.Code != "UNAUTHORIZED" {
		t.Fatalf("unexpected APIError: %+v", apiErr)
	}
}

func TestDoJSONRejectsMaliciousRequestPathsAndQueryControls(t *testing.T) {
	hitServer := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hitServer = true
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client, err := NewClient(Config{BaseURL: srv.URL, Token: "test-token"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	cases := []struct {
		name    string
		reqPath string
	}{
		{name: "missing leading slash", reqPath: "v1/bots"},
		{name: "query smuggling", reqPath: "/v1/bots?admin=1"},
		{name: "bare question mark", reqPath: "/v1/bots?"},
		{name: "fragment smuggling", reqPath: "/v1/bots#frag"},
		{name: "bare hash", reqPath: "/v1/bots#"},
		{name: "backslash injection", reqPath: `/v1/bots\..\admin`},
		{name: "control character CRLF", reqPath: "/v1/bots\r\nX-Injected: 1"},
		{name: "NUL byte", reqPath: "/v1/bots\x00"},
		{name: "dot segment", reqPath: "/v1/bots/."},
		{name: "dotdot traversal segment", reqPath: "/v1/bots/.."},
		{name: "nested dotdot traversal", reqPath: "/v1/bots/../admin"},
		{name: "percent-encoded dotdot", reqPath: "/v1/bots/%2e%2e/admin"},
		{name: "double-encoded dotdot", reqPath: "/v1/bots/%252e%252e/admin"},
		{name: "percent-encoded slash", reqPath: "/v1/bots/a%2fb"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := client.DoJSON(context.Background(), http.MethodGet, tc.reqPath, nil, nil, nil)
			var valErr *InputValidationError
			if !errors.As(err, &valErr) {
				t.Fatalf("expected *InputValidationError for %q, got %T: %v", tc.reqPath, err, err)
			}
		})
	}

	// Control characters in query values must also be rejected locally.
	q := url.Values{"q": []string{"hello\x07world"}}
	err = client.DoJSON(context.Background(), http.MethodGet, "/v1/items", q, nil, nil)
	var valErr *InputValidationError
	if !errors.As(err, &valErr) {
		t.Fatalf("expected *InputValidationError for control char in query, got %T: %v", err, err)
	}
	if hitServer {
		t.Fatal("malicious request reached HTTP server")
	}
}

func shortTempSocketPath(t *testing.T, name string) string {
	t.Helper()
	for _, base := range []string{os.TempDir(), `C:\Windows\Temp`, "/tmp"} {
		dir, err := os.MkdirTemp(base, "eu-")
		if err != nil {
			continue
		}
		candidate := filepath.Join(dir, name)
		if len(candidate) <= 96 {
			t.Cleanup(func() {
				_ = os.RemoveAll(dir)
			})
			return candidate
		}
		_ = os.RemoveAll(dir)
	}
	return filepath.Join(t.TempDir(), name)
}

func TestClientUnixDomainSocket(t *testing.T) {
	sockPath := shortTempSocketPath(t, "e.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix %q failed: %v", sockPath, err)
	}
	defer func() {
		_ = ln.Close()
	}()

	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"transport":"unix","path":"` + r.URL.Path + `"}`))
		}),
	}
	go func() {
		_ = srv.Serve(ln)
	}()
	defer func() {
		_ = srv.Close()
	}()

	client, err := NewClient(Config{
		BaseURL: "unix://" + filepath.ToSlash(sockPath),
		Token:   "uds-token",
	})
	if err != nil {
		t.Fatalf("NewClient unix: %v", err)
	}
	var out map[string]string
	if err := client.DoJSON(context.Background(), http.MethodGet, "/v1/whoami", nil, nil, &out); err != nil {
		t.Fatalf("UDS DoJSON failed: %v", err)
	}
	if out["transport"] != "unix" || out["path"] != "/v1/whoami" {
		t.Fatalf("unexpected UDS response: %+v", out)
	}
}

func TestNewClientRequireLocalAndHeadersAndBridgeErrors(t *testing.T) {
	if _, err := NewClient(Config{BaseURL: "https://ello.example.com", Token: "tok", RequireLocal: true}); err == nil {
		t.Fatal("expected RequireLocal to reject remote HTTPS endpoint")
	}
	if _, err := NewClient(Config{BaseURL: "http://10.0.0.5:18421", Token: "tok", RequireLocal: true}); err == nil {
		t.Fatal("expected RequireLocal to reject non-loopback LAN endpoint")
	}
	if !IsLocalEndpoint("http://127.0.0.1:18421") || !IsLocalEndpoint("http://[::1]:18421") || !IsLocalEndpoint("unix:///tmp/a.sock") {
		t.Fatal("expected loopback and unix URLs to be recognized as local endpoints")
	}
	if IsLocalEndpoint("https://ello.example.com") {
		t.Fatal("expected remote HTTPS URL not to be local")
	}

	var gotRunID, gotBotID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRunID = r.Header.Get("X-Ello-Run-Id")
		gotBotID = r.Header.Get("X-Ello-Bot-Id")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":"STALE_DISPATCH","message":"dispatch superseded","details":{"attempt":2}}`))
	}))
	defer srv.Close()

	c, err := NewClient(Config{
		BaseURL:      srv.URL,
		Token:        "run-tok",
		RequireLocal: true,
		Headers: map[string]string{
			"X-Ello-Run-Id": "run_1",
			"X-Ello-Bot-Id": "bot_1",
		},
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	err = c.DoJSON(context.Background(), http.MethodPost, "/v1/delegate/done", nil, map[string]string{"task_id": "t1"}, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "STALE_DISPATCH" || apiErr.StatusCode != http.StatusConflict || apiErr.Endpoint != srv.URL {
		t.Fatalf("expected STALE_DISPATCH APIError with Endpoint=%q, got %v", srv.URL, err)
	}
	if gotRunID != "run_1" || gotBotID != "bot_1" {
		t.Fatalf("missing scope headers: run=%q bot=%q", gotRunID, gotBotID)
	}
}

func TestRequestErrorClassificationAndEndpoint(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	closedAddr := "http://" + ln.Addr().String()
	_ = ln.Close()

	c, err := NewClient(Config{BaseURL: closedAddr, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	err = c.DoJSON(context.Background(), http.MethodGet, "/healthz", nil, nil, nil)
	var trErr *RequestError
	if !errors.As(err, &trErr) || trErr.Kind != "connection_refused" || trErr.Endpoint != closedAddr {
		t.Fatalf("expected connection_refused RequestError for %s, got %#v (err=%v)", closedAddr, trErr, err)
	}

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer slow.Close()

	slowClient, err := NewClient(Config{BaseURL: slow.URL, Timeout: 30 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewClient slow: %v", err)
	}
	err = slowClient.DoJSON(context.Background(), http.MethodGet, "/healthz", nil, nil, nil)
	trErr = nil
	if !errors.As(err, &trErr) || trErr.Kind != "timeout" || trErr.Endpoint != slow.URL {
		t.Fatalf("expected timeout RequestError for %s, got %#v (err=%v)", slow.URL, trErr, err)
	}
}
