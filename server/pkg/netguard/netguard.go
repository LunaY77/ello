// Package netguard enforces Loopback, LAN, and Tailscale CGNAT network
// boundaries without pulling heavy networking libraries into the daemon.
package netguard

import (
	"net/netip"
)

var tailscalePrefix = netip.MustParsePrefix("100.64.0.0/10")

// IsLoopback reports whether addr is a loopback address.
func IsLoopback(addr netip.Addr) bool {
	return addr.IsValid() && addr.Unmap().IsLoopback()
}

// IsTailscaleCGNAT reports whether addr falls inside Tailscale's 100.64.0.0/10
// CGNAT address range.
func IsTailscaleCGNAT(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	return tailscalePrefix.Contains(addr.Unmap())
}

// IsAllowedRemote reports whether addr is permitted under the selected bind
// policy (loopback is always allowed; Tailscale CGNAT is allowed when
// allowTailscale is true; RFC1918 private LAN is allowed when allowLAN is true).
func IsAllowedRemote(addr netip.Addr, allowTailscale, allowLAN bool) bool {
	if !addr.IsValid() {
		return false
	}
	u := addr.Unmap()
	if u.IsLoopback() {
		return true
	}
	if allowTailscale && IsTailscaleCGNAT(u) {
		return true
	}
	if allowLAN && u.IsPrivate() {
		return true
	}
	return false
}
