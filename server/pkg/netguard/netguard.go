// Package netguard enforces Loopback, LAN, and Tailscale network boundaries,
// single-decode file:// and outbound HTTP/URL anti-smuggling guards, and a
// pure-stdlib Tailscale LocalAPI WhoIs client (zero tsnet dependency).
package netguard

import (
	"net/netip"
	"strings"
)

var (
	tailscaleCGNATPrefix = netip.MustParsePrefix("100.64.0.0/10")
	tailscaleIPv6Prefix  = netip.MustParsePrefix("fd7a:115c:a1e0::/48")

	lanIPv4Prefixes = []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("169.254.0.0/16"),
	}
	lanIPv6Prefixes = []netip.Prefix{
		netip.MustParsePrefix("fe80::/10"),
		netip.MustParsePrefix("fc00::/7"),
	}
)

// BindMode defines which network tiers are allowed to reach an endpoint.
type BindMode string

// Supported bind/access policy modes.
const (
	// BindModeLoopback allows loopback addresses only (127.0.0.0/8, ::1).
	BindModeLoopback BindMode = "loopback"
	// BindModeTailscale allows loopback plus Tailscale CGNAT and IPv6 ULA.
	BindModeTailscale BindMode = "tailscale"
	// BindModeLAN allows loopback plus RFC1918 / link-local / non-Tailscale ULA.
	BindModeLAN BindMode = "lan"
	// BindModePrivate allows loopback, Tailscale, and LAN (blocks public IPs).
	BindModePrivate BindMode = "private"
	// BindModePublic allows any valid IP address (use only when explicitly enabled).
	BindModePublic BindMode = "public"
)

// NetworkClass identifies the classified network tier of an IP address.
type NetworkClass string

// NetworkClass values returned by NetworkClassifier.
const (
	ClassInvalid   NetworkClass = "invalid"
	ClassLoopback  NetworkClass = "loopback"
	ClassTailscale NetworkClass = "tailscale"
	ClassLAN       NetworkClass = "lan"
	ClassPublic    NetworkClass = "public"
)

// SourcePolicy controls source-IP authorization matching legacy
// NetworkBoundaryMiddleware (RefusePublic always takes highest precedence).
type SourcePolicy struct {
	AllowPublic  bool
	RefusePublic bool
}

// ListenPolicy controls bind-host authorization matching legacy
// is_allowed_listen_host.
type ListenPolicy struct {
	AllowRemote  bool
	AllowPublic  bool
	RefusePublic bool
}

// NormalizeIP parses raw (trimming spaces, brackets, and IPv6 zone IDs) and
// unmaps IPv4-mapped IPv6 addresses (e.g. ::ffff:127.0.0.1 -> 127.0.0.1).
func NormalizeIP(raw string) (netip.Addr, bool) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return netip.Addr{}, false
	}
	if strings.HasPrefix(cleaned, "[") && strings.HasSuffix(cleaned, "]") {
		cleaned = cleaned[1 : len(cleaned)-1]
	}
	if idx := strings.IndexByte(cleaned, '%'); idx >= 0 {
		cleaned = cleaned[:idx]
	}
	addr, err := netip.ParseAddr(cleaned)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

// IsLoopback reports whether addr (after IPv4-in-IPv6 unmapping) is loopback.
func IsLoopback(addr netip.Addr) bool {
	return addr.IsValid() && addr.Unmap().IsLoopback()
}

// IsTailscaleCGNAT reports whether addr falls inside Tailscale's 100.64.0.0/10
// CGNAT address range.
func IsTailscaleCGNAT(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	return tailscaleCGNATPrefix.Contains(addr.Unmap())
}

// IsTailscaleIPv6 reports whether addr falls inside Tailscale's
// fd7a:115c:a1e0::/48 IPv6 ULA range.
func IsTailscaleIPv6(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	return tailscaleIPv6Prefix.Contains(addr.Unmap())
}

// IsTailscale reports whether addr belongs to either Tailscale IPv4 CGNAT
// (100.64.0.0/10) or Tailscale IPv6 ULA (fd7a:115c:a1e0::/48).
func IsTailscale(addr netip.Addr) bool {
	return IsTailscaleCGNAT(addr) || IsTailscaleIPv6(addr)
}

// IsLAN reports whether addr is a local RFC1918, link-local, or non-Tailscale
// IPv6 ULA address.
func IsLAN(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	u := addr.Unmap()
	if u.Is4() {
		for _, p := range lanIPv4Prefixes {
			if p.Contains(u) {
				return true
			}
		}
		return false
	}
	if tailscaleIPv6Prefix.Contains(u) {
		return false
	}
	for _, p := range lanIPv6Prefixes {
		if p.Contains(u) {
			return true
		}
	}
	return false
}

// IsAllowedRemote reports whether addr is permitted under the selected bind
// policy (loopback is always allowed; Tailscale CGNAT/IPv6 is allowed when
// allowTailscale is true; private LAN/ULA is allowed when allowLAN is true).
func IsAllowedRemote(addr netip.Addr, allowTailscale, allowLAN bool) bool {
	if !addr.IsValid() {
		return false
	}
	u := addr.Unmap()
	if u.IsLoopback() {
		return true
	}
	if allowTailscale && IsTailscale(u) {
		return true
	}
	if allowLAN && IsLAN(u) {
		return true
	}
	return false
}

// NetworkClassifier classifies IP addresses into Loopback, Tailscale, LAN, or
// Public tiers and evaluates access policies against BindMode.
type NetworkClassifier struct{}

// NewNetworkClassifier constructs a NetworkClassifier.
func NewNetworkClassifier() NetworkClassifier {
	return NetworkClassifier{}
}

// Classify maps addr (after unmapping ::ffff: IPv4-mapped IPv6) to its
// NetworkClass.
func (NetworkClassifier) Classify(addr netip.Addr) NetworkClass {
	if !addr.IsValid() {
		return ClassInvalid
	}
	u := addr.Unmap()
	switch {
	case u.IsLoopback():
		return ClassLoopback
	case IsTailscale(u):
		return ClassTailscale
	case IsLAN(u):
		return ClassLAN
	default:
		return ClassPublic
	}
}

// ClassifyString parses raw via NormalizeIP and classifies the resulting address.
func (c NetworkClassifier) ClassifyString(raw string) (NetworkClass, netip.Addr) {
	addr, ok := NormalizeIP(raw)
	if !ok {
		return ClassInvalid, netip.Addr{}
	}
	return c.Classify(addr), addr
}

// Allow reports whether addr is permitted under the given BindMode.
func (c NetworkClassifier) Allow(addr netip.Addr, mode BindMode) bool {
	cls := c.Classify(addr)
	if cls == ClassInvalid {
		return false
	}
	switch mode {
	case BindModeLoopback:
		return cls == ClassLoopback
	case BindModeTailscale:
		return cls == ClassLoopback || cls == ClassTailscale
	case BindModeLAN:
		return cls == ClassLoopback || cls == ClassLAN
	case BindModePrivate:
		return cls == ClassLoopback || cls == ClassTailscale || cls == ClassLAN
	case BindModePublic:
		return true
	default:
		return false
	}
}

// AllowString parses raw and evaluates it against mode.
func (c NetworkClassifier) AllowString(raw string, mode BindMode) bool {
	addr, ok := NormalizeIP(raw)
	if !ok {
		return false
	}
	return c.Allow(addr, mode)
}

// AllowSourceIP evaluates a raw peer IP against SourcePolicy (loopback, LAN,
// and Tailscale are always allowed; public IPs require AllowPublic && !RefusePublic).
func (c NetworkClassifier) AllowSourceIP(raw string, policy SourcePolicy) bool {
	cls, _ := c.ClassifyString(raw)
	switch cls {
	case ClassLoopback, ClassTailscale, ClassLAN:
		return true
	case ClassPublic:
		return policy.AllowPublic && !policy.RefusePublic
	default:
		return false
	}
}

// AllowListenHost evaluates a daemon bind host against ListenPolicy.
func (c NetworkClassifier) AllowListenHost(host string, policy ListenPolicy) bool {
	cleaned := strings.TrimSpace(host)
	if cleaned == "" {
		return false
	}
	if strings.EqualFold(cleaned, "localhost") {
		return true
	}
	addr, ok := NormalizeIP(cleaned)
	if !ok {
		return policy.AllowPublic && !policy.RefusePublic
	}
	if addr.IsUnspecified() {
		return true
	}
	cls := c.Classify(addr)
	if cls == ClassLoopback || cls == ClassTailscale || cls == ClassLAN {
		return true
	}
	if policy.RefusePublic {
		return false
	}
	return policy.AllowPublic || policy.AllowRemote
}
