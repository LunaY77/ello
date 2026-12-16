package mcp

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/internal/netpolicy"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

type headerRoundTripper struct {
	base          http.RoundTripper
	headers       map[string]string
	initialOrigin netpolicy.OriginKey
}

// RoundTrip attaches configured static headers only on requests matching the
// initial configured server origin, preventing credential re-injection onto
// cross-origin HTTP 3xx redirect targets.
func (h *headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	cloned := req.Clone(req.Context())
	if h.initialOrigin.Host != "" && netpolicy.OriginOf(cloned.URL) == h.initialOrigin {
		for k, v := range h.headers {
			cloned.Header.Set(k, v)
		}
	}
	return h.base.RoundTrip(cloned)
}

func buildHTTPClient(cfg ServerConfig) *http.Client {
	baseClient := newBaseHTTPClient(cfg)
	initialURL, _ := url.Parse(cfg.URL)
	initialOrigin := netpolicy.OriginOf(initialURL)
	baseClient.CheckRedirect = buildRedirectPolicy(cfg, initialURL, initialOrigin, baseClient.CheckRedirect)

	if len(cfg.Headers) == 0 {
		return baseClient
	}
	rt := baseClient.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	hdrs := make(map[string]string, len(cfg.Headers))
	for k, v := range cfg.Headers {
		hdrs[k] = v
	}
	baseClient.Transport = &headerRoundTripper{
		base:          rt,
		headers:       hdrs,
		initialOrigin: initialOrigin,
	}
	return baseClient
}

var awsIPv6MetadataAddr = netip.MustParseAddr("fd00:ec2::254")

func newBaseHTTPClient(cfg ServerConfig) *http.Client {
	if cfg.HTTPClient != nil {
		cp := *cfg.HTTPClient
		return &cp
	}
	initialURL, _ := url.Parse(cfg.URL)
	allowLoopback := initialURL != nil && isLoopbackHost(initialURL.Hostname())
	dialTimeout := min(cfg.EffectiveTimeout(), 15*time.Second)
	dialer := &net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: 30 * time.Second,
	}
	tr := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         newMCPDialContext(dialer, net.DefaultResolver, allowLoopback),
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        16,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	if cfg.Transport == TransportSSE {
		// SSE streams are long-lived; enforce dial/handshake/header timeouts
		// without setting http.Client.Timeout so active streams are never killed.
		tr.ResponseHeaderTimeout = cfg.EffectiveTimeout()
		return &http.Client{Transport: tr, Timeout: 0}
	}
	return &http.Client{Transport: tr, Timeout: cfg.EffectiveTimeout()}
}

// isForbiddenMCPDialIP reports whether addr (after unmapping ::ffff: IPv4-in-IPv6)
// is a link-local (169.254.0.0/16, fe80::/10), cloud metadata (fd00:ec2::254),
// unspecified, or multicast address that must never be dialed by MCP HTTP clients.
func isForbiddenMCPDialIP(addr netip.Addr) bool {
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

// newMCPDialContext returns a DialContext that validates resolved target IPs at
// dial time against link-local/cloud-metadata addresses (and against loopback
// DNS rebinding when allowLoopback is false), then dials the verified IP
// literal directly to eliminate DNS TOCTOU windows.
func newMCPDialContext(
	dialer *net.Dialer,
	resolver netpolicy.IPResolver,
	allowLoopback bool,
) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if dialer == nil {
		dialer = &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	}
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		ips, port, err := resolveVerifiedMCPIPs(ctx, resolver, addr, allowLoopback)
		if err != nil {
			return nil, err
		}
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
}

func resolveVerifiedMCPIPs(
	ctx context.Context,
	resolver netpolicy.IPResolver,
	addr string,
	allowLoopback bool,
) ([]netip.Addr, string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, "", fmt.Errorf("%w: invalid dial address %q: %w", netpolicy.ErrSSRFBlocked, addr, err)
	}
	normHost := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if normHost == "metadata.google.internal" {
		return nil, "", fmt.Errorf("%w: metadata hostname %q is forbidden", netpolicy.ErrSSRFBlocked, normHost)
	}
	if ip, ok := netguard.NormalizeIP(normHost); ok {
		if err := verifyMCPDialIP(ip, allowLoopback); err != nil {
			return nil, "", err
		}
		return []netip.Addr{ip}, port, nil
	}
	ips, err := resolver.LookupNetIP(ctx, "ip", normHost)
	if err != nil {
		return nil, "", fmt.Errorf("%w: resolve %q: %w", netpolicy.ErrSSRFBlocked, normHost, err)
	}
	if len(ips) == 0 {
		return nil, "", fmt.Errorf("%w: no IP addresses resolved for %q", netpolicy.ErrSSRFBlocked, normHost)
	}
	for _, ip := range ips {
		if err := verifyMCPDialIP(ip, allowLoopback); err != nil {
			return nil, "", fmt.Errorf("%w (host %q)", err, normHost)
		}
	}
	return ips, port, nil
}

func verifyMCPDialIP(ip netip.Addr, allowLoopback bool) error {
	if isForbiddenMCPDialIP(ip) {
		return fmt.Errorf("%w: link-local/metadata IP %s is forbidden", netpolicy.ErrSSRFBlocked, ip.Unmap())
	}
	if !allowLoopback && netguard.IsLoopback(ip) {
		return fmt.Errorf("%w: loopback IP %s is forbidden for non-loopback MCP endpoint", netpolicy.ErrSSRFBlocked, ip.Unmap())
	}
	return nil
}

func buildRedirectPolicy(
	cfg ServerConfig,
	initialURL *url.URL,
	initialOrigin netpolicy.OriginKey,
	prev func(*http.Request, []*http.Request) error,
) func(*http.Request, []*http.Request) error {
	extraHeaderKeys := make([]string, 0, len(cfg.Headers))
	for k := range cfg.Headers {
		extraHeaderKeys = append(extraHeaderKeys, k)
	}
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return netpolicy.ErrRedirectLimit
		}
		sameOrigin := isSameOriginRedirect(initialOrigin, req.URL, via)
		if !sameOrigin {
			netpolicy.StripSensitiveHeaders(req.Header, extraHeaderKeys...)
		}
		hasCreds := (sameOrigin && len(cfg.Headers) > 0) || hasSensitiveRequestHeader(req.Header)
		if _, err := netguard.ValidateOutboundURL(req.URL.String(), cfg.outboundPolicy(hasCreds)); err != nil {
			return agent.WrapError(agent.ErrKindSecurity, fmt.Sprintf("mcp server %q redirect blocked", cfg.Name), err)
		}
		if !sameOrigin {
			if err := validateCrossOriginRedirectTarget(initialURL, req.URL); err != nil {
				return agent.WrapError(agent.ErrKindSecurity, fmt.Sprintf("mcp server %q redirect blocked", cfg.Name), err)
			}
		}
		if prev != nil {
			return prev(req, via)
		}
		return nil
	}
}

func isSameOriginRedirect(initialOrigin netpolicy.OriginKey, target *url.URL, via []*http.Request) bool {
	if initialOrigin.Host == "" || netpolicy.OriginOf(target) != initialOrigin {
		return false
	}
	if len(via) > 0 {
		return netpolicy.SameOrigin(via[0].URL, target)
	}
	return true
}

func hasSensitiveRequestHeader(h http.Header) bool {
	for _, k := range netpolicy.SensitiveHeaderNames {
		if h.Get(k) != "" {
			return true
		}
	}
	return false
}

// validateCrossOriginRedirectTarget blocks redirects to link-local/cloud
// metadata IPs unconditionally and prevents public MCP endpoints from
// redirecting into loopback/private networks even over HTTPS.
func validateCrossOriginRedirectTarget(initialURL, targetURL *url.URL) error {
	if targetURL == nil {
		return netpolicy.ErrSSRFBlocked
	}
	targetHost := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(targetURL.Hostname())), ".")
	if addr, ok := netguard.NormalizeIP(targetHost); ok {
		if isForbiddenMCPDialIP(addr) {
			return fmt.Errorf("%w: link-local/metadata IP %s is forbidden", netpolicy.ErrSSRFBlocked, addr.Unmap())
		}
	}
	if targetHost == "metadata.google.internal" {
		return fmt.Errorf("%w: metadata hostname %q is forbidden", netpolicy.ErrSSRFBlocked, targetHost)
	}
	if initialURL != nil && !isLoopbackHost(initialURL.Hostname()) {
		if _, err := netpolicy.ValidatePublicHTTPURL(targetURL.String(), false); err != nil {
			return err
		}
	}
	return nil
}

func isLoopbackHost(rawHost string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rawHost)), ".")
	if h == "localhost" {
		return true
	}
	addr, ok := netguard.NormalizeIP(h)
	return ok && netguard.IsLoopback(addr)
}
