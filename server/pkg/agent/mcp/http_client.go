package mcp

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

type headerRoundTripper struct {
	base          http.RoundTripper
	headers       map[string]string
	initialOrigin netguard.OriginKey
}

// RoundTrip attaches configured static headers only on requests matching the
// initial configured server origin, preventing credential re-injection onto
// cross-origin HTTP 3xx redirect targets.
func (h *headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	cloned := req.Clone(req.Context())
	if h.initialOrigin.Host != "" && netguard.OriginOf(cloned.URL) == h.initialOrigin {
		for k, v := range h.headers {
			cloned.Header.Set(k, v)
		}
	}
	return h.base.RoundTrip(cloned)
}

func buildHTTPClient(cfg ServerConfig) *http.Client {
	initialURL, _ := url.Parse(cfg.URL)
	initialOrigin := netguard.OriginOf(initialURL)
	var callerPrev func(*http.Request, []*http.Request) error
	if cfg.HTTPClient != nil {
		callerPrev = cfg.HTTPClient.CheckRedirect
	}
	redirectPolicy := buildRedirectPolicy(cfg, initialURL, initialOrigin, callerPrev)
	baseClient := newBaseHTTPClient(cfg, initialURL, redirectPolicy)

	if len(cfg.Headers) == 0 {
		return baseClient
	}
	rt := baseClient.Transport
	if rt == nil {
		rt = netguard.NewSafeHTTPTransport(min(cfg.EffectiveTimeout(), 15*time.Second), mcpDialPolicy(initialURL))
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

func mcpDialPolicy(initialURL *url.URL) netguard.DialPolicy {
	return netguard.DialPolicy{
		AllowLoopback: initialURL != nil && netguard.IsLoopbackHost(initialURL.Hostname()),
		AllowPrivate:  false,
	}
}

func newBaseHTTPClient(
	cfg ServerConfig,
	initialURL *url.URL,
	checkRedirect func(*http.Request, []*http.Request) error,
) *http.Client {
	policy := mcpDialPolicy(initialURL)

	if cfg.HTTPClient != nil {
		// External HTTPClients must never bypass Proxy: nil or SSRF dial policy.
		return netguard.NewHTTPClient(netguard.HTTPClientOptions{
			Base:          cfg.HTTPClient,
			Policy:        policy,
			CheckRedirect: checkRedirect,
		})
	}
	if cfg.Transport == TransportSSE {
		// SSE streams are long-lived; enforce dial/handshake/header timeouts
		// without setting http.Client.Timeout so active streams are never killed.
		return netguard.NewHTTPClient(netguard.HTTPClientOptions{
			Policy:                policy,
			ResponseHeaderTimeout: cfg.EffectiveTimeout(),
			CheckRedirect:         checkRedirect,
		})
	}
	return netguard.NewHTTPClient(netguard.HTTPClientOptions{
		Policy:        policy,
		Timeout:       cfg.EffectiveTimeout(),
		CheckRedirect: checkRedirect,
	})
}

// newMCPDialContext builds a unified netguard SSRF-hardened DialContext that
// blocks RFC1918 LAN, Tailscale CGNAT (100.64.0.0/10), link-local, and cloud
// metadata addresses, permitting loopback only when allowLoopback is true.
func newMCPDialContext(
	dialer *net.Dialer,
	resolver netguard.IPResolver,
	allowLoopback bool,
) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return netguard.NewSafeDialContext(dialer, resolver, netguard.DialPolicy{
		AllowLoopback: allowLoopback,
		AllowPrivate:  false,
	})
}

func buildRedirectPolicy(
	cfg ServerConfig,
	initialURL *url.URL,
	initialOrigin netguard.OriginKey,
	prev func(*http.Request, []*http.Request) error,
) func(*http.Request, []*http.Request) error {
	extraHeaderKeys := make([]string, 0, len(cfg.Headers))
	for k := range cfg.Headers {
		extraHeaderKeys = append(extraHeaderKeys, k)
	}
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return netguard.ErrRedirectLimit
		}
		sameOrigin := isSameOriginRedirect(initialOrigin, req.URL, via)
		if !sameOrigin {
			netguard.StripSensitiveHeaders(req.Header, extraHeaderKeys...)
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

func isSameOriginRedirect(initialOrigin netguard.OriginKey, target *url.URL, via []*http.Request) bool {
	if initialOrigin.Host == "" || netguard.OriginOf(target) != initialOrigin {
		return false
	}
	if len(via) > 0 {
		return netguard.SameOrigin(via[0].URL, target)
	}
	return true
}

func hasSensitiveRequestHeader(h http.Header) bool {
	for _, k := range netguard.SensitiveHeaderNames {
		if h.Get(k) != "" {
			return true
		}
	}
	return false
}

// validateCrossOriginRedirectTarget blocks redirects to link-local, cloud
// metadata, RFC1918 LAN, or Tailscale CGNAT IPs and prevents public MCP
// endpoints from redirecting into loopback networks even over HTTPS.
func validateCrossOriginRedirectTarget(initialURL, targetURL *url.URL) error {
	if targetURL == nil {
		return netguard.ErrSSRFBlocked
	}
	policy := mcpDialPolicy(initialURL)
	targetHost := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(targetURL.Hostname())), ".")
	if targetHost == "metadata.google.internal" {
		return fmt.Errorf("%w: metadata hostname %q is forbidden", netguard.ErrSSRFBlocked, targetHost)
	}
	if addr, ok := netguard.NormalizeIP(targetHost); ok {
		if err := netguard.VerifyDialIP(addr, policy); err != nil {
			return err
		}
	}
	if !policy.AllowLoopback {
		if _, err := netguard.ValidatePublicHTTPURL(targetURL.String(), false); err != nil {
			return err
		}
	}
	return nil
}
