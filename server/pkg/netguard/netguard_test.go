package netguard

import (
	"net/netip"
	"testing"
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
		{"tailscale cgnat allowed when enabled", "100.88.12.34", true, false, true},
		{"tailscale cgnat blocked when disabled", "100.88.12.34", false, false, false},
		{"private lan allowed when enabled", "192.168.1.50", false, true, true},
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
