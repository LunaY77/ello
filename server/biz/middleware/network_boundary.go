package middleware

import (
	"context"
	"net"
	"net/netip"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/pkg/errno"
)

var (
	tailscaleIPv4Prefix = netip.MustParsePrefix("100.64.0.0/10")
	tailscaleIPv6Prefix = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
)

// PeerClassifier decides whether a real transport peer IP address is permitted
// under the active network boundary policy (Loopback / LAN / Tailscale / WhoIs).
// Implementations in server/pkg/netguard can satisfy this narrow interface
// without creating a direct dependency from biz/middleware.
//
// Security invariant: callers must always pass the unmapped transport peer
// address from ExtractRealClientIP (never X-Forwarded-For or X-Real-IP).
type PeerClassifier interface {
	IsAllowedPeer(ctx context.Context, peerAddr netip.Addr) (allowed bool, reason string)
}

// DefaultPeerClassifier implements the default Loopback/LAN/Tailscale boundary
// policy. RefusePublic always takes highest precedence over AllowPublic.
type DefaultPeerClassifier struct {
	AllowPublic  bool
	RefusePublic bool
}

// IsAllowedPeer checks whether peerAddr falls inside loopback, RFC1918 LAN,
// link-local, ULA, or Tailscale CGNAT/ULA ranges.
func (c DefaultPeerClassifier) IsAllowedPeer(_ context.Context, peerAddr netip.Addr) (bool, string) {
	if !peerAddr.IsValid() {
		return false, "invalid_peer_ip"
	}
	u := peerAddr.Unmap()
	if isPrivateLANOrTailscale(u) {
		return true, ""
	}
	if c.AllowPublic && !c.RefusePublic {
		return true, ""
	}
	return false, "network_boundary_denied"
}

func isPrivateLANOrTailscale(addr netip.Addr) bool {
	if addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsPrivate() {
		return true
	}
	if addr.Is4() {
		return tailscaleIPv4Prefix.Contains(addr)
	}
	return tailscaleIPv6Prefix.Contains(addr)
}

// ExtractRealClientIP extracts the transport peer IP directly from c.RemoteAddr,
// strictly ignoring spoofable proxy headers such as X-Forwarded-For or X-Real-IP.
// For Unix domain sockets, it returns (netip.Addr{}, true, true) so local IPC is
// recognized as loopback-equivalent.
func ExtractRealClientIP(c *app.RequestContext) (addr netip.Addr, isUnix bool, ok bool) {
	if c == nil {
		return netip.Addr{}, false, false
	}
	return extractRealPeerAddr(c.RemoteAddr())
}

func extractRealPeerAddr(remote net.Addr) (addr netip.Addr, isUnix bool, ok bool) {
	if remote == nil {
		return netip.Addr{}, false, false
	}
	if unixAddr, unixOK := remote.(*net.UnixAddr); unixOK {
		if unixAddr == nil {
			return netip.Addr{}, false, false
		}
		return netip.Addr{}, true, true
	}
	netName := strings.ToLower(strings.TrimSpace(remote.Network()))
	if netName == "unix" || netName == "unixpacket" {
		return netip.Addr{}, true, true
	}
	if tcpAddr, tcpOK := remote.(*net.TCPAddr); tcpOK {
		if tcpAddr == nil {
			return netip.Addr{}, false, false
		}
		if parsed, valid := netip.AddrFromSlice(tcpAddr.IP); valid {
			return parsed.Unmap(), false, true
		}
		return netip.Addr{}, false, false
	}
	return parsePeerAddrString(remote.String())
}

func parsePeerAddrString(raw string) (netip.Addr, bool, bool) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return netip.Addr{}, false, false
	}
	if host, _, err := net.SplitHostPort(cleaned); err == nil {
		cleaned = host
	}
	cleaned = strings.TrimPrefix(cleaned, "[")
	cleaned = strings.TrimSuffix(cleaned, "]")
	if idx := strings.IndexByte(cleaned, '%'); idx >= 0 {
		cleaned = cleaned[:idx]
	}
	parsed, err := netip.ParseAddr(cleaned)
	if err != nil {
		return netip.Addr{}, false, false
	}
	return parsed.Unmap(), false, true
}

// NetworkBoundary rejects requests originating outside the permitted network
// boundary as classified by classifier. When classifier is nil, it defaults to
// DefaultPeerClassifier{AllowPublic: false, RefusePublic: true}.
func NetworkBoundary(classifier PeerClassifier) app.HandlerFunc {
	if classifier == nil {
		classifier = DefaultPeerClassifier{AllowPublic: false, RefusePublic: true}
	}
	return func(ctx context.Context, c *app.RequestContext) {
		addr, isUnix, ok := ExtractRealClientIP(c)
		if isUnix {
			c.Next(ctx)
			return
		}
		if !ok {
			WriteError(c, errno.Forbidden.
				WithMessage("Source IP is outside the permitted loopback, LAN, or Tailscale network boundary.").
				WithDetails(map[string]string{"reason": "network_boundary_denied"}))
			return
		}
		allowed, reason := classifier.IsAllowedPeer(ctx, addr)
		if !allowed {
			if reason == "" {
				reason = "network_boundary_denied"
			}
			WriteError(c, errno.Forbidden.
				WithMessage("Source IP is outside the permitted loopback, LAN, or Tailscale network boundary.").
				WithDetails(map[string]string{"reason": reason}))
			return
		}
		c.Next(ctx)
	}
}
