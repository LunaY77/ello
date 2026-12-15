// Package netpolicy enforces public-IP SSRF validation, DNS-rebinding-safe
// DialContext verification, and cross-origin redirect credential stripping for
// outbound HTTP/SSE requests made by server/pkg/agent packages.
package netpolicy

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

	"github.com/LunaY77/ello/server/pkg/netguard"
)

// Sentinel errors returned by netpolicy URL and redirect guards.
var (
	// ErrSSRFBlocked indicates an outbound target resolved to a non-public IP or local hostname.
	ErrSSRFBlocked = errors.New("outbound request blocked by SSRF policy")
	// ErrRedirectLimit indicates too many HTTP redirects were encountered.
	ErrRedirectLimit = errors.New("stopped after too many redirects")
)

const maxPublicRedirects = 5

var nonPublicPrefixes = []netip.Prefix{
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

// SensitiveHeaderNames lists HTTP headers that must never be forwarded across
// origins on HTTP 3xx redirects.
var SensitiveHeaderNames = []string{
	"Authorization",
	"Proxy-Authorization",
	"Cookie",
	"X-Api-Key",
	"X-Auth-Token",
}

// IsPublicGlobalIP reports whether addr (after unmapping ::ffff: IPv4-in-IPv6)
// is a globally routable unicast public IP address.
func IsPublicGlobalIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	u := addr.Unmap()
	if u.IsLoopback() || u.IsPrivate() || u.IsLinkLocalUnicast() ||
		u.IsLinkLocalMulticast() || u.IsMulticast() || u.IsUnspecified() ||
		u.IsInterfaceLocalMulticast() {
		return false
	}
	if netguard.IsTailscale(u) || netguard.IsLAN(u) {
		return false
	}
	for _, p := range nonPublicPrefixes {
		if p.Contains(u) {
			return false
		}
	}
	return true
}

// ValidatePublicHTTPURL validates rawURL for both http and https schemes,
// rejecting smuggling, userinfo, fragments, traversal, localhost/internal
// hostnames, obfuscated numeric IPv4 literals, and any non-public IP literal.
// When requireHTTPS is true, cleartext http:// URLs are also rejected.
func ValidatePublicHTTPURL(rawURL string, requireHTTPS bool) (*url.URL, error) {
	u, err := netguard.ValidateOutboundURL(rawURL, netguard.OutboundPolicy{
		HasCredentials:     false,
		AllowCleartextMode: netguard.BindModePublic,
		AllowQuery:         true,
	})
	if err != nil {
		return nil, err
	}
	scheme := strings.ToLower(u.Scheme)
	if requireHTTPS && scheme != "https" {
		return nil, fmt.Errorf("%w: cleartext scheme %q is forbidden", ErrSSRFBlocked, u.Scheme)
	}
	if err := validatePublicHost(u.Hostname()); err != nil {
		return nil, err
	}
	return u, nil
}

func validatePublicHost(rawHost string) error {
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rawHost)), ".")
	if host == "" {
		return fmt.Errorf("%w: empty hostname", ErrSSRFBlocked)
	}
	if isForbiddenLocalHostname(host) {
		return fmt.Errorf("%w: local/internal hostname %q is forbidden", ErrSSRFBlocked, rawHost)
	}
	if addr, ok := netguard.NormalizeIP(host); ok {
		if !IsPublicGlobalIP(addr) {
			return fmt.Errorf("%w: non-public IP %s is forbidden", ErrSSRFBlocked, addr)
		}
		return nil
	}
	if isObfuscatedNumericHost(host) {
		return fmt.Errorf("%w: obfuscated numeric host %q is forbidden", ErrSSRFBlocked, rawHost)
	}
	return nil
}

func isForbiddenLocalHostname(host string) bool {
	if host == "localhost" || host == "localhost.localdomain" || host == "metadata.google.internal" {
		return true
	}
	return strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal")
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

// NewPublicSSRFHTTPClient builds an *http.Client hardened against SSRF and DNS
// rebinding: every connection resolves DNS inside DialContext, verifies every
// resolved IP against IsPublicGlobalIP, and re-validates every HTTP redirect
// hop while stripping sensitive headers on cross-origin redirects.
func NewPublicSSRFHTTPClient(timeout time.Duration, requireHTTPS bool) *http.Client {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           NewPublicSSRFDialContext(dialer, net.DefaultResolver),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: timeout,
	}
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

// IPResolver abstracts DNS lookup for testability without external network calls.
type IPResolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// NewPublicSSRFDialContext returns a DialContext function that verifies every
// resolved IP address against IsPublicGlobalIP before dialing, defeating DNS
// rebinding and dual-record private-IP smuggling.
func NewPublicSSRFDialContext(
	dialer *net.Dialer,
	resolver IPResolver,
) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if dialer == nil {
		dialer = &net.Dialer{Timeout: 10 * time.Second}
	}
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		ips, port, err := resolveVerifiedPublicIPs(ctx, resolver, addr)
		if err != nil {
			return nil, err
		}
		return dialVerifiedIPs(ctx, dialer, network, port, ips)
	}
}

func resolveVerifiedPublicIPs(ctx context.Context, resolver IPResolver, addr string) ([]netip.Addr, string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, "", fmt.Errorf("%w: invalid dial address %q: %w", ErrSSRFBlocked, addr, err)
	}
	if err := validatePublicHost(host); err != nil {
		return nil, "", err
	}
	if ip, ok := netguard.NormalizeIP(host); ok {
		return []netip.Addr{ip}, port, nil
	}
	ips, err := resolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, "", fmt.Errorf("%w: resolve %q: %w", ErrSSRFBlocked, host, err)
	}
	if len(ips) == 0 {
		return nil, "", fmt.Errorf("%w: no IP addresses resolved for %q", ErrSSRFBlocked, host)
	}
	for _, ip := range ips {
		if !IsPublicGlobalIP(ip) {
			return nil, "", fmt.Errorf("%w: host %q resolved to non-public IP %s", ErrSSRFBlocked, host, ip)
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
