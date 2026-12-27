package netguard

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestIsAllowedRemote(t *testing.T) {
	cases := []struct {
		name           string
		ip             string
		allowTailscale bool
		allowLAN       bool
		want           bool
	}{
		{"loopback ipv4 always allowed", "127.0.0.1", false, false, true},
		{"loopback ipv6 always allowed", "::1", false, false, true},
		{"ipv4-mapped loopback always allowed", "::ffff:127.0.0.1", false, false, true},
		{"tailscale cgnat allowed when enabled", "100.88.12.34", true, false, true},
		{"ipv4-mapped tailscale allowed when enabled", "::ffff:100.88.12.34", true, false, true},
		{"tailscale ipv6 ula allowed when enabled", "fd7a:115c:a1e0::1", true, false, true},
		{"tailscale ipv6 ula blocked when only lan enabled", "fd7a:115c:a1e0::1", false, true, false},
		{"tailscale cgnat blocked when disabled", "100.88.12.34", false, false, false},
		{"private lan allowed when enabled", "192.168.1.50", false, true, true},
		{"non-tailscale ipv6 ula allowed when lan enabled", "fd12:3456:789a::1", false, true, true},
		{"public internet always rejected", "8.8.8.8", true, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := IsAllowedRemote(netip.MustParseAddr(tc.ip), tc.allowTailscale, tc.allowLAN)
			if got != tc.want {
				t.Fatalf("IsAllowedRemote(%s) = %v, want %v", tc.ip, got, tc.want)
			}
		})
	}
}

func TestNetworkClassifier(t *testing.T) {
	c := NewNetworkClassifier()
	cases := []struct {
		raw       string
		wantClass NetworkClass
		loopback  bool
		tailscale bool
		lan       bool
	}{
		{"127.0.0.1", ClassLoopback, true, true, true},
		{"[::1]", ClassLoopback, true, true, true},
		{"::ffff:127.0.0.1", ClassLoopback, true, true, true},
		{"100.64.0.1", ClassTailscale, false, true, false},
		{"::ffff:100.100.100.100", ClassTailscale, false, true, false},
		{"fd7a:115c:a1e0::ab12", ClassTailscale, false, true, false},
		{"10.0.0.5", ClassLAN, false, false, true},
		{"172.16.4.2", ClassLAN, false, false, true},
		{"192.168.10.20", ClassLAN, false, false, true},
		{"fe80::1%eth0", ClassLAN, false, false, true},
		{"fd00:1234::1", ClassLAN, false, false, true},
		{"1.1.1.1", ClassPublic, false, false, false},
		{"not-an-ip", ClassInvalid, false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			cls, _ := c.ClassifyString(tc.raw)
			if cls != tc.wantClass {
				t.Fatalf("ClassifyString(%q) = %q, want %q", tc.raw, cls, tc.wantClass)
			}
			if got := c.AllowString(tc.raw, BindModeLoopback); got != tc.loopback {
				t.Fatalf("AllowString(%q, loopback) = %v, want %v", tc.raw, got, tc.loopback)
			}
			if got := c.AllowString(tc.raw, BindModeTailscale); got != tc.tailscale {
				t.Fatalf("AllowString(%q, tailscale) = %v, want %v", tc.raw, got, tc.tailscale)
			}
			if got := c.AllowString(tc.raw, BindModeLAN); got != tc.lan {
				t.Fatalf("AllowString(%q, lan) = %v, want %v", tc.raw, got, tc.lan)
			}
		})
	}

	// RefusePublic always overrides AllowPublic.
	if c.AllowSourceIP("8.8.8.8", SourcePolicy{AllowPublic: true, RefusePublic: true}) {
		t.Fatal("RefusePublic must override AllowPublic")
	}
	if !c.AllowSourceIP("8.8.8.8", SourcePolicy{AllowPublic: true, RefusePublic: false}) {
		t.Fatal("expected AllowPublic without RefusePublic to allow public IP")
	}
	if !c.AllowListenHost("0.0.0.0", ListenPolicy{RefusePublic: true}) {
		t.Fatal("expected unspecified 0.0.0.0 listen host to be permitted")
	}
	if c.AllowListenHost("8.8.8.8", ListenPolicy{AllowPublic: true, RefusePublic: true}) {
		t.Fatal("expected public listen host to be blocked when RefusePublic is true")
	}
}

func TestValidateFileURI(t *testing.T) {
	t.Run("single decode preserves literal percent20 without double decode", func(t *testing.T) {
		got, err := ValidateFileURI("file:///workspace/a%2520b.png")
		if err != nil {
			t.Fatalf("ValidateFileURI unexpected error: %v", err)
		}
		if got != "/workspace/a%20b.png" {
			t.Fatalf("got %q, want %q (must decode exactly once)", got, "/workspace/a%20b.png")
		}
	})

	t.Run("valid windows drive file URI", func(t *testing.T) {
		got, err := ValidateFileURI("file:///C:/Users/demo/report.html")
		if err != nil {
			t.Fatalf("ValidateFileURI unexpected error: %v", err)
		}
		if got != "C:/Users/demo/report.html" {
			t.Fatalf("got %q, want %q", got, "C:/Users/demo/report.html")
		}
	})

	t.Run("allowed roots enforcement", func(t *testing.T) {
		if _, err := ValidateFileURI("file:///workspace/docs/a.html", FileURIOptions{
			AllowedRoots: []string{"/workspace"},
		}); err != nil {
			t.Fatalf("expected allowed path to pass: %v", err)
		}
		if _, err := ValidateFileURI("file:///etc/passwd", FileURIOptions{
			AllowedRoots: []string{"/workspace"},
		}); !errors.Is(err, ErrInvalidFileURI) {
			t.Fatalf("expected ErrInvalidFileURI outside allowed root, got %v", err)
		}
		if got, err := ValidateFileURI("file:///C:/dir/a.txt", FileURIOptions{
			AllowedRoots: []string{`\\?\C:\dir`},
		}); err != nil || got != "C:/dir/a.txt" {
			t.Fatalf("expected Windows extended-prefix AllowedRoots to match, got (%q, %v)", got, err)
		}
		if _, err := ValidateFileURI("file:///C:/dir2/a.txt", FileURIOptions{
			AllowedRoots: []string{`\\?\C:\dir`},
		}); !errors.Is(err, ErrInvalidFileURI) {
			t.Fatalf("expected ErrInvalidFileURI for sibling prefix C:/dir2, got %v", err)
		}
		if got, err := ValidateFileURI("file://filesrv/share/docs/a.txt", FileURIOptions{
			AllowRemoteHost: true,
			AllowedRoots:    []string{`\\?\UNC\filesrv\share`},
		}); err != nil || got != "//filesrv/share/docs/a.txt" {
			t.Fatalf("expected Windows UNC extended-prefix AllowedRoots to match, got (%q, %v)", got, err)
		}
	})

	negativeCases := []struct {
		name string
		raw  string
	}{
		{"wrong scheme", "http://example.com/a.txt"},
		{"embedded userinfo", "file://user:pass@localhost/tmp/a.txt"},
		{"query smuggling", "file:///tmp/a.txt?x=1"},
		{"fragment smuggling", "file:///tmp/a.txt#frag"},
		{"nul byte", "file:///tmp/a%00.txt"},
		{"literal traversal", "file:///tmp/../etc/passwd"},
		{"single-encoded traversal", "file:///tmp/%2e%2e/etc/passwd"},
		{"double-encoded traversal %252e%252e", "file:///tmp/%252e%252e/etc/passwd"},
		{"half-double-encoded traversal .%252e", "file:///tmp/.%252e/secret"},
		{"half-double-encoded traversal %252e.", "file:///tmp/%252e./secret"},
		{"standalone double-encoded dot %252e", "file:///tmp/%252e/secret"},
		{"triple-encoded traversal %25252e%25252e", "file:///tmp/%25252e%25252e/secret"},
		{"double-encoded slash", "file:///tmp/a%252fb"},
		{"double-encoded backslash", "file:///tmp/a%255cb"},
		{"unc four-slash smb bypass", "file:////attacker.com/share/evil.dll"},
		{"unc localhost double-slash smb bypass", "file://localhost//attacker.com/share/evil.dll"},
		{"unc encoded leading slash smb bypass", "file:///%2fattacker.com/share/evil.dll"},
		{"unc encoded backslash smb bypass", "file:///%5cattacker.com/share/evil.dll"},
		{"windows extended prefix", "file:////?/C:/Windows/win.ini"},
		{"windows device prefix", "file:////./PhysicalDrive0"},
		{"windows drive relative", "file:///C:relative.txt"},
		{"windows drive relative host", "file://C:relative.txt"},
		{"ntfs ads stream", "file:///C:/secret.txt:hidden"},
		{"ntfs ads ::$DATA", "file:///C:/secret.txt::$DATA"},
		{"trailing dot segment", "file:///C:/keys/key.pem."},
		{"trailing space segment", "file:///C:/keys/key.pem%20"},
		{"reserved device name CON", "file:///C:/tmp/CON"},
		{"reserved device name nul.txt", "file:///C:/tmp/nul.txt"},
		{"reserved device name COM1.log", "file:///C:/tmp/COM1.log"},
		{"non-local host denied by default", "file://evil-smb.example/share/a.txt"},
		{"encoded backslash smuggling", "file:///tmp/a%5c..%5cb"},
	}
	for _, tc := range negativeCases {
		t.Run("reject "+tc.name, func(t *testing.T) {
			if got, err := ValidateFileURI(tc.raw); !errors.Is(err, ErrInvalidFileURI) {
				t.Fatalf("ValidateFileURI(%q) = (%q, %v), want ErrInvalidFileURI", tc.raw, got, err)
			}
		})
	}
}

func TestValidateOutboundURL(t *testing.T) {
	validCases := []struct {
		name   string
		raw    string
		policy OutboundPolicy
	}{
		{"https remote with creds", "https://api.example.com/v1/health", OutboundPolicy{HasCredentials: true}},
		{"http loopback with creds", "http://127.0.0.1:18421/v1", OutboundPolicy{HasCredentials: true}},
		{"http localhost with creds", "http://localhost:18421/v1", OutboundPolicy{HasCredentials: true}},
		{"http ipv6 loopback with creds", "http://[::1]:18421/v1", OutboundPolicy{HasCredentials: true}},
		{"http ipv4-mapped loopback with creds", "http://[::ffff:127.0.0.1]:18421", OutboundPolicy{HasCredentials: true}},
		{"http tailscale when tailscale mode allowed", "http://100.88.1.2:18421", OutboundPolicy{HasCredentials: true, AllowCleartextMode: BindModeTailscale}},
		{"http lan when lan mode allowed", "http://192.168.1.10:18421", OutboundPolicy{HasCredentials: true, AllowCleartextMode: BindModeLAN}},
		{"wss allowed when ws enabled", "wss://node.example.com/ws", OutboundPolicy{HasCredentials: true, AllowWebSocket: true}},
	}
	for _, tc := range validCases {
		t.Run("allow "+tc.name, func(t *testing.T) {
			if _, err := ValidateOutboundURL(tc.raw, tc.policy); err != nil {
				t.Fatalf("ValidateOutboundURL(%q) unexpected error: %v", tc.raw, err)
			}
		})
	}

	rejectCases := []struct {
		name    string
		raw     string
		policy  OutboundPolicy
		wantErr error
	}{
		{"fragment smuggling", "https://api.example.com/v1#evil", OutboundPolicy{}, ErrInvalidOutboundURL},
		{"query smuggling", "https://api.example.com/v1?x=1", OutboundPolicy{}, ErrInvalidOutboundURL},
		{"empty query smuggling", "https://api.example.com/v1?", OutboundPolicy{}, ErrInvalidOutboundURL},
		{"userinfo smuggling", "https://user:pass@api.example.com/v1", OutboundPolicy{}, ErrInvalidOutboundURL},
		{"path traversal", "https://api.example.com/v1/../admin", OutboundPolicy{}, ErrInvalidOutboundURL},
		{"encoded path traversal", "https://api.example.com/v1/%2e%2e/admin", OutboundPolicy{}, ErrInvalidOutboundURL},
		{"double-encoded traversal", "https://api.example.com/v1/%252e%252e/admin", OutboundPolicy{}, ErrInvalidOutboundURL},
		{"half-double-encoded traversal %252e.", "https://api.example.com/v1/%252e./admin", OutboundPolicy{}, ErrInvalidOutboundURL},
		{"half-double-encoded traversal .%252e", "https://api.example.com/v1/.%252e/admin", OutboundPolicy{}, ErrInvalidOutboundURL},
		{"double-encoded slash", "https://api.example.com/v1/a%252fb", OutboundPolicy{}, ErrInvalidOutboundURL},
		{"double-encoded backslash", "https://api.example.com/v1/a%255cb", OutboundPolicy{}, ErrInvalidOutboundURL},
		{"triple-encoded traversal", "https://api.example.com/v1/%25252e%25252e/admin", OutboundPolicy{}, ErrInvalidOutboundURL},
		{"cleartext http public domain", "http://api.example.com/v1", OutboundPolicy{HasCredentials: true}, ErrCleartextTokenLeak},
		{"cleartext http public IP", "http://8.8.8.8/v1", OutboundPolicy{HasCredentials: true, AllowCleartextMode: BindModeLAN}, ErrCleartextTokenLeak},
		{"cleartext http lan when only loopback allowed", "http://192.168.1.10:18421", OutboundPolicy{HasCredentials: true, AllowCleartextMode: BindModeLoopback}, ErrCleartextTokenLeak},
		{"cleartext http tailscale when only lan allowed", "http://100.64.1.2:18421", OutboundPolicy{HasCredentials: true, AllowCleartextMode: BindModeLAN}, ErrCleartextTokenLeak},
		{"cleartext http public refused with credentials even if public mode", "http://8.8.8.8/v1", OutboundPolicy{HasCredentials: true, AllowCleartextMode: BindModePublic}, ErrCleartextTokenLeak},
		{"ws refused when not enabled", "ws://127.0.0.1:18421/ws", OutboundPolicy{}, ErrInvalidOutboundURL},
	}
	for _, tc := range rejectCases {
		t.Run("reject "+tc.name, func(t *testing.T) {
			if _, err := ValidateOutboundURL(tc.raw, tc.policy); !errors.Is(err, tc.wantErr) {
				t.Fatalf("ValidateOutboundURL(%q) error = %v, want %v", tc.raw, err, tc.wantErr)
			}
		})
	}
}

func TestParseElloURI(t *testing.T) {
	u, err := ParseElloURI("ello://projects/p1/files/src/main.go#L10-L25")
	if err != nil {
		t.Fatalf("ParseElloURI project file: %v", err)
	}
	if u.Kind != ElloURIProjectFile || u.ProjectID != "p1" || u.Path != "src/main.go" || u.StartLine != 10 || u.EndLine != 25 {
		t.Fatalf("unexpected parsed ElloURI: %+v", u)
	}
	if _, err := ParseElloURI("ello://projects/p1/files/..%2fsecret"); !errors.Is(err, ErrInvalidElloURI) {
		t.Fatalf("expected ErrInvalidElloURI on traversal, got %v", err)
	}
	if _, err := ParseElloURI("ello://session/s1"); !errors.Is(err, ErrInvalidElloURI) {
		t.Fatalf("expected ErrInvalidElloURI on singular collection, got %v", err)
	}
	if _, err := ParseElloURI("ello://attacker:pw@sessions/s1"); !errors.Is(err, ErrInvalidElloURI) {
		t.Fatalf("expected ErrInvalidElloURI on embedded userinfo, got %v", err)
	}
	if _, err := ParseElloURI("ello://attacker@bots/b1/memory/topic"); !errors.Is(err, ErrInvalidElloURI) {
		t.Fatalf("expected ErrInvalidElloURI on userinfo without password, got %v", err)
	}
	if _, err := ParseElloURI("ello://bots/b1/memory/topic#"); !errors.Is(err, ErrInvalidElloURI) {
		t.Fatalf("expected ErrInvalidElloURI on bare trailing '#', got %v", err)
	}
	if _, err := ParseElloURI("ello://sessions/s1#"); !errors.Is(err, ErrInvalidElloURI) {
		t.Fatalf("expected ErrInvalidElloURI on bare trailing '#' in sessions URI, got %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestTailscaleClientWhoIs(t *testing.T) {
	const secretToken = "localapi-super-secret-token"
	var seenHeader, seenQuery, seenAuth string

	client := NewTailscaleClient(TailscaleConfig{
		BaseURL:   "http://127.0.0.1:41112",
		AuthToken: secretToken,
		Timeout:   time.Second,
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			seenHeader = req.Header.Get("Sec-Tailscale")
			seenQuery = req.URL.Query().Get("addr")
			seenAuth = req.Header.Get("Authorization")
			body := `{"Node":{"ID":42,"StableID":"n123","Name":"devbox.tail.ts.net.","ComputedName":"devbox","Addresses":["100.64.1.9/32"],"Tags":["tag:dev"]},"UserProfile":{"LoginName":"alice@example.com","DisplayName":"Alice"}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     make(http.Header),
			}, nil
		}),
	})

	res, err := client.WhoIs(context.Background(), "[::ffff:100.64.1.9]:54321")
	if err != nil {
		t.Fatalf("WhoIs unexpected error: %v", err)
	}
	if seenHeader != "localapi" {
		t.Fatalf("Sec-Tailscale header = %q, want localapi", seenHeader)
	}
	if seenQuery != "100.64.1.9:54321" {
		t.Fatalf("normalized addr query = %q, want 100.64.1.9:54321", seenQuery)
	}
	if !strings.HasPrefix(seenAuth, "Basic ") {
		t.Fatalf("expected Basic auth header when AuthToken is set, got %q", seenAuth)
	}
	if res.NodeID != 42 || res.LoginName != "alice@example.com" || res.ComputedName != "devbox" {
		t.Fatalf("unexpected WhoIsResult: %+v", res)
	}

	// Verify 404 maps to ErrWhoIsNotFound and error messages never leak AuthToken.
	notFoundClient := NewTailscaleClient(TailscaleConfig{
		BaseURL:   "http://127.0.0.1:41112",
		AuthToken: secretToken,
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Body:       io.NopCloser(strings.NewReader("not found " + secretToken)),
				Header:     make(http.Header),
			}, nil
		}),
	})
	if _, err := notFoundClient.WhoIs(context.Background(), "100.64.1.99"); !errors.Is(err, ErrWhoIsNotFound) {
		t.Fatalf("expected ErrWhoIsNotFound on 404, got %v", err)
	} else if strings.Contains(err.Error(), secretToken) {
		t.Fatalf("error message leaked AuthToken: %q", err.Error())
	}

	// Verify server error sanitizes response body and never leaks secrets.
	failClient := NewTailscaleClient(TailscaleConfig{
		BaseURL:   "http://127.0.0.1:41112",
		AuthToken: secretToken,
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusInternalServerError,
				Body:       io.NopCloser(strings.NewReader("internal token=" + secretToken)),
				Header:     make(http.Header),
			}, nil
		}),
	})
	if _, err := failClient.WhoIs(context.Background(), "100.64.1.99"); !errors.Is(err, ErrTailscaleUnavailable) {
		t.Fatalf("expected ErrTailscaleUnavailable on 500, got %v", err)
	} else if strings.Contains(err.Error(), secretToken) {
		t.Fatalf("error message leaked secret body: %q", err.Error())
	}

	if _, err := client.WhoIs(context.Background(), "not-an-ip"); !errors.Is(err, ErrInvalidPeerAddr) {
		t.Fatalf("expected ErrInvalidPeerAddr, got %v", err)
	}
}

func TestSanitizeURLForLog(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "strips userinfo password",
			raw:  "https://user:sk-test-never-leak-999@example.invalid/v1",
			want: "https://example.invalid/v1",
		},
		{
			name: "strips user-only token query and fragment",
			raw:  "https://tok-secret@example.invalid:8443/v1/models?api_key=qs-secret#frag-secret",
			want: "https://example.invalid:8443/v1/models",
		},
		{
			name: "preserves clean loopback url",
			raw:  "HTTP://127.0.0.1:3425/v1",
			want: "http://127.0.0.1:3425/v1",
		},
		{
			name: "replaces malformed url with placeholder",
			raw:  "https://user:sk-bad\x00@example.invalid/v1",
			want: "<invalid-url>",
		},
		{
			name: "replaces schemeless input with placeholder",
			raw:  "user:secret@example.invalid/v1",
			want: "<invalid-url>",
		},
		{
			name: "blank returns empty",
			raw:  "   ",
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SanitizeURLForLog(tc.raw); got != tc.want {
				t.Fatalf("SanitizeURLForLog(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestWrapRoundTripperWithPolicyBlocksInjectedDialTLSContext(t *testing.T) {
	t.Parallel()
	var customTLSCalled atomic.Bool
	base := &http.Transport{
		TLSClientConfig: &tls.Config{ServerName: "preserved.example.com", MinVersion: tls.VersionTLS12},
		DialTLSContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			customTLSCalled.Store(true)
			return nil, errors.New("custom DialTLSContext must never be invoked")
		},
	}

	wrapped := WrapRoundTripperWithPolicy(base, nil, DialPolicy{})
	tr, ok := wrapped.(*http.Transport)
	if !ok {
		t.Fatalf("expected hardened *http.Transport, got %T", wrapped)
	}
	if tr.DialTLSContext != nil || tr.Proxy != nil {
		t.Fatal("expected DialTLSContext and Proxy to be nil on wrapped transport")
	}
	if tr.TLSClientConfig == nil || tr.TLSClientConfig.ServerName != "preserved.example.com" {
		t.Fatalf("expected TLSClientConfig to be preserved, got %+v", tr.TLSClientConfig)
	}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://10.0.0.1/secret", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := (&http.Client{Transport: wrapped}).Do(req)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected ErrSSRFBlocked for https://10.0.0.1/secret, got %v", err)
	}
	if customTLSCalled.Load() {
		t.Fatal("injected DialTLSContext was unexpectedly called")
	}
}

func TestNewHTTPClientAndLoopbackClient(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// 1. NewLoopbackHTTPClient reaches 127.0.0.1, blocks 3xx redirects, and blocks non-loopback targets.
	loopClient := NewLoopbackHTTPClient(2 * time.Second)
	reqOK, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/ok", nil)
	respOK, err := loopClient.Do(reqOK)
	if err != nil {
		t.Fatalf("NewLoopbackHTTPClient loopback GET failed: %v", err)
	}
	_ = respOK.Body.Close()
	if respOK.StatusCode != http.StatusOK {
		t.Fatalf("loopback status = %d, want 200", respOK.StatusCode)
	}

	reqRedir, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/redirect", nil)
	respRedir, err := loopClient.Do(reqRedir)
	if err != nil {
		t.Fatalf("NewLoopbackHTTPClient redirect response error: %v", err)
	}
	_ = respRedir.Body.Close()
	if respRedir.StatusCode != http.StatusFound {
		t.Fatalf("expected redirect to stop with 302, got %d", respRedir.StatusCode)
	}

	reqLAN, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://10.0.0.1:80/probe", nil)
	respLAN, err := loopClient.Do(reqLAN)
	if respLAN != nil && respLAN.Body != nil {
		_ = respLAN.Body.Close()
	}
	if !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected ErrSSRFBlocked for non-loopback target on NewLoopbackHTTPClient, got %v", err)
	}

	// 2. NewHTTPClient with default policy blocks loopback and redirects by default.
	pubClient := NewHTTPClient(HTTPClientOptions{Timeout: 2 * time.Second})
	reqBlocked, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/ok", nil)
	respBlocked, err := pubClient.Do(reqBlocked)
	if respBlocked != nil && respBlocked.Body != nil {
		_ = respBlocked.Body.Close()
	}
	if !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected default NewHTTPClient to block loopback, got %v", err)
	}
}

type stubIPResolver struct {
	calls atomic.Int32
	fn    func(ctx context.Context, network, host string) ([]netip.Addr, error)
}

func (s *stubIPResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	s.calls.Add(1)
	return s.fn(ctx, network, host)
}

func TestNewHTTPClientResolverAndResponseHeaderTimeoutAllPaths(t *testing.T) {
	t.Parallel()

	// 1. Base == nil must invoke custom opts.Resolver rather than net.DefaultResolver.
	blockedResolver := &stubIPResolver{
		fn: func(_ context.Context, _, _ string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("10.0.0.42")}, nil
		},
	}
	clientNilBase := NewHTTPClient(HTTPClientOptions{
		Resolver:              blockedResolver,
		Timeout:               2 * time.Second,
		ResponseHeaderTimeout: 321 * time.Millisecond,
	})
	trNil, ok := clientNilBase.Transport.(*http.Transport)
	if !ok || trNil.ResponseHeaderTimeout != 321*time.Millisecond {
		t.Fatalf("Base==nil ResponseHeaderTimeout = %v, want 321ms", trNil.ResponseHeaderTimeout)
	}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://custom.resolver.example/ping", nil)
	resp, err := clientNilBase.Do(req)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected ErrSSRFBlocked from custom Resolver, got %v", err)
	}
	if blockedResolver.calls.Load() == 0 {
		t.Fatal("expected custom opts.Resolver to be called when Base == nil")
	}

	// 2. Base != nil (both nil Transport and *http.Transport) must honor
	//    opts.ResponseHeaderTimeout and custom opts.Resolver without mutating caller Transport.
	origTr := &http.Transport{ResponseHeaderTimeout: 5 * time.Second}
	for _, tc := range []struct {
		name string
		base *http.Client
	}{
		{"base_with_nil_transport", &http.Client{}},
		{"base_with_std_transport", &http.Client{Transport: origTr}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := &stubIPResolver{
				fn: func(_ context.Context, _, _ string) ([]netip.Addr, error) {
					return []netip.Addr{netip.MustParseAddr("10.0.0.99")}, nil
				},
			}
			c := NewHTTPClient(HTTPClientOptions{
				Base:                  tc.base,
				Resolver:              res,
				ResponseHeaderTimeout: 456 * time.Millisecond,
			})
			tr, ok := c.Transport.(*http.Transport)
			if !ok {
				t.Fatalf("expected *http.Transport, got %T", c.Transport)
			}
			if tr.ResponseHeaderTimeout != 456*time.Millisecond {
				t.Fatalf("Base!=nil ResponseHeaderTimeout = %v, want 456ms", tr.ResponseHeaderTimeout)
			}
			if origTr.ResponseHeaderTimeout != 5*time.Second {
				t.Fatalf("caller original Transport was mutated: %v", origTr.ResponseHeaderTimeout)
			}
			r, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://base.resolver.example/ping", nil)
			outResp, rErr := c.Do(r)
			if outResp != nil && outResp.Body != nil {
				_ = outResp.Body.Close()
			}
			if !errors.Is(rErr, ErrSSRFBlocked) || res.calls.Load() == 0 {
				t.Fatalf("expected custom Resolver SSRF block on %s, got err=%v calls=%d", tc.name, rErr, res.calls.Load())
			}
		})
	}
}

func TestLoopbackHTTPClientRejectsMixedNonLoopbackBeforeDial(t *testing.T) {
	t.Parallel()

	for _, badIP := range []string{"10.0.0.1", "93.184.216.34"} {
		t.Run("mixed_with_"+badIP, func(t *testing.T) {
			t.Parallel()
			var dialCount atomic.Int32
			resolver := &stubIPResolver{
				fn: func(_ context.Context, _, _ string) ([]netip.Addr, error) {
					return []netip.Addr{
						netip.MustParseAddr("127.0.0.1"),
						netip.MustParseAddr(badIP),
					}, nil
				},
			}
			client := newLoopbackHTTPClientWith(2*time.Second, resolver, func(_ context.Context, _, _ string) (net.Conn, error) {
				dialCount.Add(1)
				return nil, errors.New("dial must never be attempted when any resolved IP is non-loopback")
			})

			req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://localhost:8080/health", nil)
			resp, err := client.Do(req)
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			if !errors.Is(err, ErrSSRFBlocked) {
				t.Fatalf("expected ErrSSRFBlocked for [127.0.0.1, %s], got %v", badIP, err)
			}
			if dialCount.Load() != 0 {
				t.Fatalf("expected zero dial attempts on mixed DNS response, got dialCount=%d", dialCount.Load())
			}
		})
	}
}
