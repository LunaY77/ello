package app

import (
	"context"
	"errors"
	"net/netip"

	"github.com/LunaY77/ello/server/biz/middleware"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

// PeerClassifierConfig configures NetGuardPeerClassifier over
// netguard.NetworkClassifier and an optional Tailscale LocalAPI WhoIs client.
type PeerClassifierConfig struct {
	Policy                netguard.SourcePolicy
	BindMode              netguard.BindMode
	TailscaleClient       *netguard.TailscaleClient
	RequireTailscaleWhoIs bool
}

// NetGuardPeerClassifier adapts netguard.NetworkClassifier and TailscaleClient
// to middleware.PeerClassifier.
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

var _ middleware.PeerClassifier = (*NetGuardPeerClassifier)(nil)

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

// SecretRedactorAdapter connects InMemorySecretRegistry and SecretRedactor to
// auth.SecretRegistrar and runtime SSE/log scrubbing.
type SecretRedactorAdapter struct {
	registry *eventbus.InMemorySecretRegistry
	redactor *eventbus.SecretRedactor
}

// NewSecretRedactorAdapter constructs a SecretRedactorAdapter with optional
// initial secrets pre-registered for dynamic scrubbing.
func NewSecretRedactorAdapter(initialSecrets ...string) *SecretRedactorAdapter {
	reg := eventbus.NewInMemorySecretRegistry(
		eventbus.DefaultMaxSecrets,
		eventbus.DefaultMinSecretLength,
		initialSecrets...,
	)
	return &SecretRedactorAdapter{
		registry: reg,
		redactor: eventbus.NewSecretRedactor(eventbus.WithRegistry(reg)),
	}
}

var _ authsvc.SecretRegistrar = (*SecretRedactorAdapter)(nil)

// RegisterSecret adds secret to the bounded LRU dynamic secret registry.
func (r *SecretRedactorAdapter) RegisterSecret(secret string) {
	if r == nil || r.registry == nil {
		return
	}
	r.registry.Register(secret)
}

// RedactText scrubs all static patterns and registered dynamic secrets from text.
func (r *SecretRedactorAdapter) RedactText(text string) string {
	if r == nil || r.redactor == nil {
		return text
	}
	return r.redactor.RedactText(text)
}

// RedactMap recursively scrubs sensitive keys, static patterns, and registered
// dynamic secrets from payload without mutating the input map.
func (r *SecretRedactorAdapter) RedactMap(payload map[string]any) map[string]any {
	if r == nil || r.redactor == nil || payload == nil {
		return payload
	}
	cleaned, ok := r.redactor.RedactValue(payload, nil, nil).(map[string]any)
	if !ok {
		return payload
	}
	return cleaned
}

// Redactor exposes the underlying SecretRedactor.
func (r *SecretRedactorAdapter) Redactor() *eventbus.SecretRedactor {
	if r == nil {
		return nil
	}
	return r.redactor
}
