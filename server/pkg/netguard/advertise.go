package netguard

import (
	"net"
	"net/netip"
	"sort"
)

// DetectPreferredAdvertiseIP inspects active local network interfaces and
// selects the best non-loopback address to embed in cross-peer pairing URIs
// when no explicit external endpoint is configured.
//
// Priority order:
//  1. Tailscale IPv4 (100.64.0.0/10)
//  2. Tailscale IPv6 (fd7a:115c:a1e0::/48)
//  3. Private LAN IPv4 (RFC 1918)
//  4. Private LAN IPv6 (ULA fc00::/7)
//  5. "127.0.0.1" fallback (offline/test/isolated environments)
func DetectPreferredAdvertiseIP() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "127.0.0.1"
	}
	var candidates []netip.Addr
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, aErr := iface.Addrs()
		if aErr != nil {
			continue
		}
		for _, raw := range addrs {
			ip := extractNetAddrIP(raw)
			if ip == nil {
				continue
			}
			addr, ok := netip.AddrFromSlice(ip)
			if !ok {
				continue
			}
			addr = addr.Unmap()
			if !addr.IsValid() || addr.IsLoopback() || addr.IsMulticast() || addr.IsLinkLocalUnicast() || addr.IsUnspecified() {
				continue
			}
			if IsTailscale(addr) || IsLAN(addr) {
				candidates = append(candidates, addr)
			}
		}
	}
	return selectBestAdvertiseCandidate(candidates)
}

func selectBestAdvertiseCandidate(candidates []netip.Addr) string {
	if len(candidates) == 0 {
		return "127.0.0.1"
	}
	rank := func(a netip.Addr) int {
		switch {
		case IsTailscale(a) && a.Is4():
			return 0
		case IsTailscale(a) && a.Is6():
			return 1
		case IsLAN(a) && a.Is4():
			return 2
		case IsLAN(a) && a.Is6():
			return 3
		default:
			return 4
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		ri, rj := rank(candidates[i]), rank(candidates[j])
		if ri != rj {
			return ri < rj
		}
		return candidates[i].Compare(candidates[j]) < 0
	})
	return candidates[0].String()
}

func extractNetAddrIP(a net.Addr) net.IP {
	switch v := a.(type) {
	case *net.IPNet:
		return v.IP
	case *net.IPAddr:
		return v.IP
	default:
		return nil
	}
}
