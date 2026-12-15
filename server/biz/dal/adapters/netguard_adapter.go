package adapters

import (
	"context"
	"errors"
	"net/netip"

	"github.com/LunaY77/ello/server/biz/mw"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

// PeerClassifierConfig configures NetGuardPeerClassifier over M1-A2's
// netguard.NetworkClassifier and optional Tailscale LocalAPI WhoIs client.
type PeerClassifierConfig struct {
	Policy                netguard.SourcePolicy
	BindMode              netguard.BindMode
	TailscaleClient       *netguard.TailscaleClient
	RequireTailscaleWhoIs bool
}

// NetGuardPeerClassifier adapts M1-A2's netguard.NetworkClassifier and
// TailscaleClient to mw.PeerClassifier.
type NetGuardPeerClassifier struct {
	classifier            netguard.NetworkClassifier
	policy                netguard.SourcePolicy
	bindMode              netguard.BindMode
	tailscaleClient       *netguard.TailscaleClient
	requireTailscaleWhoIs bool
}

// NewNetGuardPeerClassifier constructs a NetGuardPeerClassifier.
func NewNetGuardPeerClassifier(cfg PeerClassifierConfig) *NetGuardPeerClassifier {
	return &NetGuardPeerClassifier{
		classifier:            netguard.NewNetworkClassifier(),
		policy:                cfg.Policy,
		bindMode:              cfg.BindMode,
		tailscaleClient:       cfg.TailscaleClient,
		requireTailscaleWhoIs: cfg.RequireTailscaleWhoIs,
	}
}

var _ mw.PeerClassifier = (*NetGuardPeerClassifier)(nil)

// IsAllowedPeer classifies peerAddr through netguard.NetworkClassifier and,
// when configured, verifies Tailscale CGNAT/ULA peers via LocalAPI WhoIs.
func (c *NetGuardPeerClassifier) IsAllowedPeer(ctx context.Context, peerAddr netip.Addr) (bool, string) {
	if !peerAddr.IsValid() {
		return false, "invalid_peer_ip"
	}
	unmapped := peerAddr.Unmap()
	cls := c.classifier.Classify(unmapped)
	if cls == netguard.ClassInvalid {
		return false, "invalid_peer_ip"
	}
	if c.bindMode != "" && !c.classifier.Allow(unmapped, c.bindMode) {
		return false, "network_boundary_denied"
	}
	if cls == netguard.ClassPublic {
		if !c.classifier.AllowSourceIP(unmapped.String(), c.policy) {
			return false, "network_boundary_denied"
		}
		return true, ""
	}
	if cls == netguard.ClassTailscale && c.requireTailscaleWhoIs && c.tailscaleClient != nil {
		if _, err := c.tailscaleClient.WhoIs(ctx, unmapped.String()); err != nil {
			if errors.Is(err, netguard.ErrWhoIsNotFound) {
				return false, "tailscale_whois_denied"
			}
			return false, "tailscale_whois_unavailable"
		}
	}
	return true, ""
}
