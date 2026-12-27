package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Sentinel errors returned by SSRF URL, dial, and redirect guards.
var (
	// ErrSSRFBlocked indicates an outbound target resolved to a forbidden IP or local hostname.
	ErrSSRFBlocked = errors.New("outbound request blocked by SSRF policy")
	// ErrRedirectLimit indicates too many HTTP redirects were encountered.
	ErrRedirectLimit = errors.New("stopped after too many redirects")
)

const maxPublicRedirects = 5

var (
	awsIPv6MetadataAddr = netip.MustParseAddr("fd00:ec2::254")

	nonPublicPrefixes = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("127.0.0.0/8"),
		netip.MustParsePrefix("169.254.0.0/16"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("224.0.0.0/4"),
		netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("::/128"),
		netip.MustParsePrefix("::1/128"),
		netip.MustParsePrefix("64:ff9b::/96"),
		netip.MustParsePrefix("100::/64"),
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("fc00::/7"),
		netip.MustParsePrefix("fe80::/10"),
		netip.MustParsePrefix("ff00::/8"),
	}
)

// SensitiveHeaderNames lists HTTP headers that must never be forwarded across
// origins on HTTP 3xx redirects.
var SensitiveHeaderNames = []string{
	"Authorization",
	"Proxy-Authorization",
	"Cookie",
	"X-Api-Key",
	"X-Auth-Token",
}

// IPResolver abstracts DNS lookup for testability without external network calls.
type IPResolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// DialPolicy configures which non-public IP tiers NewSafeDialContext permits.
// The zero value allows globally routable public IPs only (blocking loopback,
// RFC1918 LAN, Tailscale CGNAT/ULA, link-local, cloud metadata, and multicast).
type DialPolicy struct {
	// AllowLoopback permits 127.0.0.0/8, ::1, and localhost targets while still
	// rejecting RFC1918, Tailscale CGNAT, link-local, and cloud metadata IPs.
	AllowLoopback bool
	// AllowPrivate permits RFC1918 LAN and Tailscale ranges when explicitly required.
	// Link-local and cloud metadata addresses remain unconditionally blocked.
	AllowPrivate bool
}

// IsCloudMetadataOrLinkLocal reports whether addr (after unmapping ::ffff:)
// is a link-local (169.254.0.0/16, fe80::/10), AWS IPv6 IMDS (fd00:ec2::254),
// unspecified, or multicast address that must never be dialed by outbound clients.
func IsCloudMetadataOrLinkLocal(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	u := addr.Unmap()
	return u.IsLinkLocalUnicast() ||
		u.IsLinkLocalMulticast() ||
		u.IsMulticast() ||
		u.IsInterfaceLocalMulticast() ||
		u.IsUnspecified() ||
		u == awsIPv6MetadataAddr
}

// IsPublicGlobalIP reports whether addr (after unmapping ::ffff: IPv4-in-IPv6)
// is a globally routable unicast public IP address.
func IsPublicGlobalIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	u := addr.Unmap()
	if u.IsLoopback() || u.IsPrivate() || IsCloudMetadataOrLinkLocal(u) {
		return false
	}
	if IsTailscale(u) || IsLAN(u) {
		return false
	}
	for _, p := range nonPublicPrefixes {
		if p.Contains(u) {
			return false
		}
	}
	return true
}

// IsLoopbackHost reports whether rawHost is "localhost" or a loopback IP literal.
func IsLoopbackHost(rawHost string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rawHost)), ".")
	if h == "localhost" {
		return true
	}
	addr, ok := NormalizeIP(h)
	return ok && IsLoopback(addr)
}

// VerifyDialIP verifies addr against policy. Link-local, cloud metadata,
// multicast, and unspecified addresses are always rejected. By default only
// globally routable public IPs pass; RFC1918 and Tailscale CGNAT (100.64.0.0/10)
// are blocked unless policy.AllowPrivate is true.
func VerifyDialIP(addr netip.Addr, policy DialPolicy) error {
	if !addr.IsValid() {
		return fmt.Errorf("%w: invalid IP address", ErrSSRFBlocked)
	}
	u := addr.Unmap()
	if IsCloudMetadataOrLinkLocal(u) {
		return fmt.Errorf("%w: link-local/metadata IP %s is forbidden", ErrSSRFBlocked, u)
	}
	if IsLoopback(u) {
		if policy.AllowLoopback {
			return nil
		}
		return fmt.Errorf("%w: loopback IP %s is forbidden", ErrSSRFBlocked, u)
	}
	if IsPublicGlobalIP(u) {
		return nil
	}
	if policy.AllowPrivate && (IsLAN(u) || IsTailscale(u)) {
		return nil
	}
	return fmt.Errorf("%w: non-public IP %s is forbidden", ErrSSRFBlocked, u)
}

// ValidatePublicHTTPURL validates rawURL for both http and https schemes,
// rejecting smuggling, userinfo, fragments, traversal, localhost/internal
// hostnames, obfuscated numeric IPv4 literals, and any non-public IP literal.
// When requireHTTPS is true, cleartext http:// URLs are also rejected.
func ValidatePublicHTTPURL(rawURL string, requireHTTPS bool) (*url.URL, error) {
	u, err := ValidateOutboundURL(rawURL, OutboundPolicy{
		HasCredentials:     false,
		AllowCleartextMode: BindModePublic,
		AllowQuery:         true,
	})
	if err != nil {
		return nil, err
	}
	scheme := strings.ToLower(u.Scheme)
	if requireHTTPS && scheme != "https" {
		return nil, fmt.Errorf("%w: cleartext scheme %q is forbidden", ErrSSRFBlocked, u.Scheme)
	}
	if err := validateDialHost(u.Hostname(), DialPolicy{}); err != nil {
		return nil, err
	}
	return u, nil
}

func validateDialHost(rawHost string, policy DialPolicy) error {
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rawHost)), ".")
	if host == "" {
		return fmt.Errorf("%w: empty hostname", ErrSSRFBlocked)
	}
	if host == "metadata.google.internal" {
		return fmt.Errorf("%w: metadata hostname %q is forbidden", ErrSSRFBlocked, rawHost)
	}
	if !policy.AllowLoopback && isLoopbackHostname(host) {
		return fmt.Errorf("%w: local/internal hostname %q is forbidden", ErrSSRFBlocked, rawHost)
	}
	if !policy.AllowPrivate && (strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal")) {
		return fmt.Errorf("%w: internal hostname %q is forbidden", ErrSSRFBlocked, rawHost)
	}
	if addr, ok := NormalizeIP(host); ok {
		return VerifyDialIP(addr, policy)
	}
	if isObfuscatedNumericHost(host) {
		return fmt.Errorf("%w: obfuscated numeric host %q is forbidden", ErrSSRFBlocked, rawHost)
	}
	return nil
}

func isLoopbackHostname(host string) bool {
	return host == "localhost" || host == "localhost.localdomain" || strings.HasSuffix(host, ".localhost")
}

// isObfuscatedNumericHost rejects integer/octal/hex IPv4 encodings such as
// "2130706433", "0x7f000001", or "0177.0.0.1" that netip.ParseAddr does not
// parse as standard dotted-decimal IPs.
func isObfuscatedNumericHost(host string) bool {
	parts := strings.Split(host, ".")
	for _, p := range parts {
		if p == "" {
			return true
		}
		if _, err := strconv.ParseUint(p, 0, 64); err != nil {
			return false
		}
	}
	return true
}

// OriginKey canonically identifies a URL's (scheme, host, effectivePort) origin.
type OriginKey struct {
	Scheme string
	Host   string
	Port   string
}

// OriginOf extracts the canonical OriginKey of u.
func OriginOf(u *url.URL) OriginKey {
	if u == nil {
		return OriginKey{}
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	port := u.Port()
	if port == "" {
		switch scheme {
		case "http", "ws":
			port = "80"
		case "https", "wss":
			port = "443"
		}
	}
	return OriginKey{Scheme: scheme, Host: host, Port: port}
}

// SameOrigin reports whether two URLs share the exact same scheme, host, and effective port.
func SameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return OriginOf(a) == OriginOf(b)
}

// StripSensitiveHeaders removes standard credential headers and any extra
// caller-configured header names from h.
func StripSensitiveHeaders(h http.Header, extraKeys ...string) {
	if h == nil {
		return
	}
	for _, k := range SensitiveHeaderNames {
		h.Del(k)
	}
	for _, k := range extraKeys {
		h.Del(k)
	}
}

// NewSafeDialContext returns a DialContext function that resolves DNS inside
// the dial step, verifies every resolved IP against policy (preventing DNS
// rebinding and dual-record private-IP smuggling), and dials the verified IP
// literal directly.
func NewSafeDialContext(
	dialer *net.Dialer,
	resolver IPResolver,
	policy DialPolicy,
) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if dialer == nil {
		dialer = &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	}
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		ips, port, err := ResolveVerifiedIPs(ctx, resolver, addr, policy)
		if err != nil {
			return nil, err
		}
		return dialVerifiedIPs(ctx, dialer, network, port, ips)
	}
}

// NewPublicSSRFDialContext returns a strict public-IP-only DialContext.
func NewPublicSSRFDialContext(
	dialer *net.Dialer,
	resolver IPResolver,
) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return NewSafeDialContext(dialer, resolver, DialPolicy{})
}

// ResolveVerifiedIPs parses addr ("host:port"), validates host against policy,
// resolves DNS if host is not an IP literal, and verifies every returned IP.
func ResolveVerifiedIPs(
	ctx context.Context,
	resolver IPResolver,
	addr string,
	policy DialPolicy,
) ([]netip.Addr, string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, "", fmt.Errorf("%w: invalid dial address %q: %w", ErrSSRFBlocked, addr, err)
	}
	if err := validateDialHost(host, policy); err != nil {
		return nil, "", err
	}
	if ip, ok := NormalizeIP(host); ok {
		return []netip.Addr{ip}, port, nil
	}
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	ips, err := resolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, "", fmt.Errorf("%w: resolve %q: %w", ErrSSRFBlocked, host, err)
	}
	if len(ips) == 0 {
		return nil, "", fmt.Errorf("%w: no IP addresses resolved for %q", ErrSSRFBlocked, host)
	}
	for _, ip := range ips {
		if err := VerifyDialIP(ip, policy); err != nil {
			return nil, "", fmt.Errorf("%w (host %q)", err, host)
		}
	}
	return ips, port, nil
}

func dialVerifiedIPs(
	ctx context.Context,
	dialer *net.Dialer,
	network, port string,
	ips []netip.Addr,
) (net.Conn, error) {
	var lastErr error
	for _, ip := range ips {
		conn, dErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if dErr == nil {
			return conn, nil
		}
		lastErr = dErr
	}
	return nil, lastErr
}

// NewSafeHTTPTransport builds a fresh *http.Transport with environment proxies
// disabled (Proxy: nil) and DialContext hardened by policy.
func NewSafeHTTPTransport(dialTimeout time.Duration, policy DialPolicy) *http.Transport {
	return newSafeHTTPTransportWithResolver(dialTimeout, net.DefaultResolver, policy)
}

func newSafeHTTPTransportWithResolver(dialTimeout time.Duration, resolver IPResolver, policy DialPolicy) *http.Transport {
	if dialTimeout <= 0 {
		dialTimeout = 10 * time.Second
	}
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	dialer := &net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: 30 * time.Second,
	}
	return &http.Transport{
		Proxy:               nil,
		DialContext:         NewSafeDialContext(dialer, resolver, policy),
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        16,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
}

// WrapRoundTripperWithPolicy ensures an externally supplied RoundTripper cannot
// bypass SSRF policy or environment proxy restrictions:
//   - nil or *http.Transport values are rebuilt into a clean *http.Transport
//     copying only safe connection/TLS settings (preserving TLSClientConfig)
//     while forcing Proxy: nil, leaving all unpinned/TLS dial hooks unset, and
//     enforcing DialContext via NewSafeDialContext.
//   - Custom RoundTripper implementations are wrapped with a pre-flight
//     ResolveVerifiedIPs check before delegating RoundTrip.
func WrapRoundTripperWithPolicy(base http.RoundTripper, resolver IPResolver, policy DialPolicy) http.RoundTripper {
	if base == nil {
		return newSafeHTTPTransportWithResolver(10*time.Second, resolver, policy)
	}
	if tr, ok := base.(*http.Transport); ok {
		cloned := tr.Clone()
		// Rebuild from allowlisted non-dial fields so Proxy, Dial, DialTLS,
		// and DialTLSContext are all nil by construction while preserving
		// caller TLSClientConfig and pooling/timeout tuning.
		return &http.Transport{
			Proxy:                  nil,
			DialContext:            NewSafeDialContext(nil, resolver, policy),
			TLSClientConfig:        cloned.TLSClientConfig,
			TLSHandshakeTimeout:    cloned.TLSHandshakeTimeout,
			DisableKeepAlives:      cloned.DisableKeepAlives,
			DisableCompression:     cloned.DisableCompression,
			MaxIdleConns:           cloned.MaxIdleConns,
			MaxIdleConnsPerHost:    cloned.MaxIdleConnsPerHost,
			MaxConnsPerHost:        cloned.MaxConnsPerHost,
			IdleConnTimeout:        cloned.IdleConnTimeout,
			ResponseHeaderTimeout:  cloned.ResponseHeaderTimeout,
			ExpectContinueTimeout:  cloned.ExpectContinueTimeout,
			TLSNextProto:           cloned.TLSNextProto,
			MaxResponseHeaderBytes: cloned.MaxResponseHeaderBytes,
			WriteBufferSize:        cloned.WriteBufferSize,
			ReadBufferSize:         cloned.ReadBufferSize,
			ForceAttemptHTTP2:      cloned.ForceAttemptHTTP2,
		}
	}
	return &policyRoundTripper{
		base:     base,
		resolver: resolver,
		policy:   policy,
	}
}

type policyRoundTripper struct {
	base     http.RoundTripper
	resolver IPResolver
	policy   DialPolicy
}

// RoundTrip enforces SSRF host/IP policy before delegating req to base.
func (p *policyRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, fmt.Errorf("%w: nil request URL", ErrSSRFBlocked)
	}
	host := req.URL.Hostname()
	port := req.URL.Port()
	if port == "" {
		if strings.EqualFold(req.URL.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}
	if _, _, err := ResolveVerifiedIPs(req.Context(), p.resolver, net.JoinHostPort(host, port), p.policy); err != nil {
		return nil, err
	}
	return p.base.RoundTrip(req)
}

// NewPublicSSRFHTTPClient builds an *http.Client hardened against SSRF and DNS
// rebinding: Proxy is nil, every connection resolves DNS inside DialContext and
// verifies every resolved IP against IsPublicGlobalIP, and every redirect hop
// is re-validated while stripping sensitive headers across origins.
func NewPublicSSRFHTTPClient(timeout time.Duration, requireHTTPS bool) *http.Client {
	tr := NewSafeHTTPTransport(10*time.Second, DialPolicy{})
	tr.MaxIdleConns = 32
	tr.IdleConnTimeout = 60 * time.Second
	tr.ResponseHeaderTimeout = timeout
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxPublicRedirects {
				return ErrRedirectLimit
			}
			if _, err := ValidatePublicHTTPURL(req.URL.String(), requireHTTPS); err != nil {
				return err
			}
			if len(via) > 0 && !SameOrigin(via[0].URL, req.URL) {
				StripSensitiveHeaders(req.Header)
			}
			return nil
		},
	}
}

// HTTPClientOptions configures an SSRF- and redirect-hardened *http.Client
// built via NewHTTPClient.
type HTTPClientOptions struct {
	// Base optionally supplies a caller-injected *http.Client (such as a test
	// transport or custom TLS configuration) to clone and harden.
	Base *http.Client
	// Policy controls which non-public IP tiers DialContext permits.
	Policy DialPolicy
	// Resolver overrides DNS resolution when non-nil (defaults to net.DefaultResolver).
	Resolver IPResolver
	// Timeout sets http.Client.Timeout when positive (preserving Base.Timeout
	// when already positive unless OverrideBaseTimeout is true). Leave 0 for
	// long-lived streaming clients.
	Timeout time.Duration
	// OverrideBaseTimeout applies Timeout unconditionally even when Base.Timeout > 0.
	OverrideBaseTimeout bool
	// ResponseHeaderTimeout sets Transport.ResponseHeaderTimeout on the
	// underlying *http.Transport for both Base == nil and Base != nil paths
	// (useful for long-lived SSE streams with Timeout == 0).
	ResponseHeaderTimeout time.Duration
	// CheckRedirect overrides HTTP 3xx handling. When nil, all redirects stop
	// immediately via http.ErrUseLastResponse.
	CheckRedirect func(req *http.Request, via []*http.Request) error
	// PreserveCustomRoundTripper keeps non-*http.Transport custom RoundTrippers
	// on Base unwrapped so offline in-memory unit-test transport stubs do not
	// trigger live DNS lookups, while still hardening nil and *http.Transport
	// transports. Production callers must never inject untrusted custom
	// RoundTrippers when this option is enabled.
	PreserveCustomRoundTripper bool
}

// NewHTTPClient constructs an *http.Client with environment proxies disabled,
// SSRF-hardened DialContext enforcement, and a no-redirect default policy.
func NewHTTPClient(opts HTTPClientOptions) *http.Client {
	checkRedirect := opts.CheckRedirect
	if checkRedirect == nil {
		checkRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	resolver := opts.Resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	dialTimeout := 10 * time.Second
	if opts.Timeout > 0 && opts.Timeout < dialTimeout {
		dialTimeout = opts.Timeout
	}
	if opts.Base == nil {
		tr := newSafeHTTPTransportWithResolver(dialTimeout, resolver, opts.Policy)
		if opts.ResponseHeaderTimeout > 0 {
			tr.ResponseHeaderTimeout = opts.ResponseHeaderTimeout
		}
		return &http.Client{
			Transport:     tr,
			Timeout:       opts.Timeout,
			CheckRedirect: checkRedirect,
		}
	}
	cloned := *opts.Base
	if opts.OverrideBaseTimeout {
		cloned.Timeout = opts.Timeout
	} else if cloned.Timeout <= 0 && opts.Timeout > 0 {
		cloned.Timeout = opts.Timeout
	}
	if opts.PreserveCustomRoundTripper && cloned.Transport != nil {
		if _, isStdTransport := cloned.Transport.(*http.Transport); isStdTransport {
			cloned.Transport = WrapRoundTripperWithPolicy(cloned.Transport, resolver, opts.Policy)
		}
	} else {
		cloned.Transport = WrapRoundTripperWithPolicy(cloned.Transport, resolver, opts.Policy)
	}
	if opts.ResponseHeaderTimeout > 0 {
		if tr, ok := cloned.Transport.(*http.Transport); ok {
			tr.ResponseHeaderTimeout = opts.ResponseHeaderTimeout
		}
	}
	cloned.CheckRedirect = checkRedirect
	return &cloned
}

// NewLoopbackHTTPClient constructs an *http.Client restricted strictly to
// loopback hosts (localhost, 127.0.0.0/8, ::1) with environment proxies and
// HTTP redirects disabled. When resolving hostnames, every returned IP is
// verified to be loopback before any dial attempt is issued.
func NewLoopbackHTTPClient(timeout time.Duration) *http.Client {
	dialTimeout := 5 * time.Second
	if timeout > 0 && timeout < dialTimeout {
		dialTimeout = timeout
	}
	dialer := &net.Dialer{Timeout: dialTimeout, KeepAlive: 10 * time.Second}
	return newLoopbackHTTPClientWith(timeout, net.DefaultResolver, dialer.DialContext)
}

func newLoopbackHTTPClientWith(
	timeout time.Duration,
	resolver IPResolver,
	dialFn func(ctx context.Context, network, addr string) (net.Conn, error),
) *http.Client {
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	if dialFn == nil {
		dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 10 * time.Second}
		dialFn = dialer.DialContext
	}
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, fmt.Errorf("%w: invalid loopback address %q", ErrSSRFBlocked, addr)
				}
				if !IsLoopbackHost(host) {
					return nil, fmt.Errorf("%w: target host %q must be loopback", ErrSSRFBlocked, host)
				}
				if ip, ok := NormalizeIP(host); ok {
					if !IsLoopback(ip) {
						return nil, fmt.Errorf("%w: target IP %s is not loopback", ErrSSRFBlocked, ip)
					}
					return dialFn(ctx, network, net.JoinHostPort(ip.String(), port))
				}
				ips, err := resolver.LookupNetIP(ctx, "ip", host)
				if err != nil || len(ips) == 0 {
					return nil, fmt.Errorf("%w: failed to resolve loopback host %q", ErrSSRFBlocked, host)
				}
				// Verify every resolved address before issuing any dial attempt so
				// dual-record loopback + non-loopback DNS responses fail closed.
				verified := make([]netip.Addr, 0, len(ips))
				for _, ip := range ips {
					u := ip.Unmap()
					if !IsLoopback(u) {
						return nil, fmt.Errorf("%w: host %q resolved to non-loopback IP %s", ErrSSRFBlocked, host, u)
					}
					verified = append(verified, u)
				}
				var lastErr error
				for _, u := range verified {
					conn, dErr := dialFn(ctx, network, net.JoinHostPort(u.String(), port))
					if dErr == nil {
						return conn, nil
					}
					lastErr = dErr
				}
				return nil, lastErr
			},
		},
	}
}
