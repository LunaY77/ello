package middleware

import (
	"net"
	"net/netip"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
)

// ExtractRealClientIP extracts the transport peer IP directly from c.RemoteAddr,
// strictly ignoring spoofable proxy headers such as X-Forwarded-For or X-Real-IP.
// For Unix domain sockets, it returns (netip.Addr{}, true, true) so local IPC is
// recognized as loopback-equivalent by RoleAgentRun and Internal Agent Bridge
// guards.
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
