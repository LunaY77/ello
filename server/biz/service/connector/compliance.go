package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
)

var personalSubscriptionHarnesses = map[string]struct{}{
	"agy":    {},
	"claude": {},
	"codex":  {},
}

// StaticAuthModeResolver resolves harness authentication modes from an explicit map.
type StaticAuthModeResolver struct {
	modes map[string]AuthMode
}

// NewStaticAuthModeResolver constructs a StaticAuthModeResolver with optional overrides.
func NewStaticAuthModeResolver(modes map[string]AuthMode) *StaticAuthModeResolver {
	copied := make(map[string]AuthMode, len(modes))
	for k, v := range modes {
		copied[strings.ToLower(strings.TrimSpace(k))] = v
	}
	return &StaticAuthModeResolver{modes: copied}
}

// ResolveAuthMode returns the configured AuthMode, defaulting native to api_key
// and personal CLI harnesses to personal_subscription.
func (r *StaticAuthModeResolver) ResolveAuthMode(_ context.Context, harnessID string) (AuthMode, error) {
	norm := strings.ToLower(strings.TrimSpace(harnessID))
	if r != nil {
		if m, ok := r.modes[norm]; ok {
			return m, nil
		}
	}
	if norm == "native" {
		return AuthModeAPIKey, nil
	}
	if _, ok := personalSubscriptionHarnesses[norm]; ok {
		return AuthModePersonalSubscription, nil
	}
	return AuthModeUnknown, nil
}

// ResolveEffectiveAuthMode resolves the effective AuthMode (fail-closed for CLI harnesses).
func ResolveEffectiveAuthMode(ctx context.Context, harnessID string, resolver AuthModeResolver) (AuthMode, error) {
	norm := strings.ToLower(strings.TrimSpace(harnessID))
	if norm == "native" {
		return AuthModeAPIKey, nil
	}
	if resolver != nil {
		return resolver.ResolveAuthMode(ctx, norm)
	}
	if _, ok := personalSubscriptionHarnesses[norm]; ok {
		return AuthModePersonalSubscription, nil
	}
	return AuthModeUnknown, nil
}

// IsPersonalSubscriptionCLI reports whether harnessID under authMode is bound by
// single-owner personal subscription rules.
func IsPersonalSubscriptionCLI(harnessID string, authMode AuthMode) bool {
	norm := strings.ToLower(strings.TrimSpace(harnessID))
	if _, ok := personalSubscriptionHarnesses[norm]; !ok {
		return false
	}
	return authMode != AuthModeAPIKey && authMode != AuthModeEnterpriseADC
}

// ExtractOwnerPeerID extracts the single owner peer identifier from config_json
// or a single DM whitelist entry.
func ExtractOwnerPeerID(configJSON json.RawMessage, whitelist []*model.ConnectorWhitelist) string {
	trimmed := bytes.TrimSpace(configJSON)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var parsed struct {
			OwnerPeerID string `json:"owner_peer_id"`
		}
		if err := json.Unmarshal(trimmed, &parsed); err == nil && strings.TrimSpace(parsed.OwnerPeerID) != "" {
			return strings.TrimSpace(parsed.OwnerPeerID)
		}
	}
	if len(whitelist) == 1 && whitelist[0].PeerKind == string(PeerKindDM) {
		return whitelist[0].PeerID
	}
	return ""
}

// EnforceBotBindingCompliance verifies that binding bot to a connector satisfies
// personal-subscription CLI owner_only and single-DM constraints.
func EnforceBotBindingCompliance(
	ctx context.Context,
	bot *model.Bot,
	configJSON json.RawMessage,
	whitelist []*model.ConnectorWhitelist,
	resolver AuthModeResolver,
) error {
	mode, err := ResolveEffectiveAuthMode(ctx, bot.DefaultHarnessID, resolver)
	if err != nil {
		return err
	}
	if !IsPersonalSubscriptionCLI(bot.DefaultHarnessID, mode) {
		return nil
	}
	if bot.WhoCanAsk != "owner_only" {
		return tosViolationError(bot, "who_can_ask_must_be_owner_only", "")
	}
	for _, member := range whitelist {
		if member.PeerKind != string(PeerKindDM) {
			return tosViolationError(bot, "group_or_public_peer_forbidden", member.PeerKind)
		}
	}
	ownerPeer := ExtractOwnerPeerID(configJSON, whitelist)
	for _, member := range whitelist {
		if ownerPeer == "" || member.PeerID != ownerPeer {
			return tosViolationError(bot, "multi_user_sharing_forbidden", member.PeerKind)
		}
	}
	if len(whitelist) > 1 {
		return tosViolationError(bot, "multi_user_sharing_forbidden", "")
	}
	return nil
}

// EnforceWhitelistAdditionCompliance checks all bound personal-subscription bots
// before adding or updating a whitelist member.
func EnforceWhitelistAdditionCompliance(
	ctx context.Context,
	peerID string,
	peerKind PeerKind,
	existing []*model.ConnectorWhitelist,
	configJSON json.RawMessage,
	boundBots []*model.Bot,
	resolver AuthModeResolver,
) error {
	for _, bot := range boundBots {
		mode, err := ResolveEffectiveAuthMode(ctx, bot.DefaultHarnessID, resolver)
		if err != nil {
			return err
		}
		if !IsPersonalSubscriptionCLI(bot.DefaultHarnessID, mode) {
			continue
		}
		if peerKind != PeerKindDM {
			return tosViolationError(bot, "group_or_public_peer_forbidden", string(peerKind))
		}
		ownerPeer := ExtractOwnerPeerID(configJSON, existing)
		for _, row := range existing {
			if row.PeerID != peerID {
				return tosViolationError(bot, "multi_user_sharing_forbidden", string(peerKind))
			}
		}
		if ownerPeer != "" && peerID != ownerPeer {
			return tosViolationError(bot, "multi_user_sharing_forbidden", string(peerKind))
		}
	}
	return nil
}

// EnforceInboundRoutingCompliance verifies personal-subscription CLI constraints
// before dispatching an inbound external message to bot.
func EnforceInboundRoutingCompliance(
	ctx context.Context,
	bot *model.Bot,
	peerID string,
	peerKind PeerKind,
	configJSON json.RawMessage,
	whitelist []*model.ConnectorWhitelist,
	resolver AuthModeResolver,
) error {
	mode, err := ResolveEffectiveAuthMode(ctx, bot.DefaultHarnessID, resolver)
	if err != nil {
		return err
	}
	if !IsPersonalSubscriptionCLI(bot.DefaultHarnessID, mode) {
		return nil
	}
	if bot.WhoCanAsk != "owner_only" {
		return tosViolationError(bot, "who_can_ask_must_be_owner_only", string(peerKind))
	}
	if peerKind != PeerKindDM {
		return tosViolationError(bot, "group_or_public_peer_forbidden", string(peerKind))
	}
	ownerPeer := ExtractOwnerPeerID(configJSON, whitelist)
	if ownerPeer == "" || peerID != ownerPeer {
		return tosViolationError(bot, "non_owner_peer_forbidden", string(peerKind))
	}
	return nil
}

// AssertNoPermissionEscalation blocks external inbound metadata from requesting
// full_access permission mode escalation.
func AssertNoPermissionEscalation(connectorID, peerID string, metadata map[string]string) error {
	for _, key := range []string{"permission_mode_override", "permission_mode"} {
		if strings.EqualFold(strings.TrimSpace(metadata[key]), "full_access") {
			return errno.HardBlockedL3.
				WithMessage("External connector payloads are forbidden from escalating permission mode to full_access.").
				WithDetails(map[string]string{
					"connector_id":   connectorID,
					"peer_id":        peerID,
					"requested_mode": metadata[key],
				})
		}
	}
	return nil
}

func tosViolationError(bot *model.Bot, reason, peerKind string) error {
	details := map[string]string{
		"bot_id":      bot.ID,
		"harness_id":  bot.DefaultHarnessID,
		"who_can_ask": bot.WhoCanAsk,
		"reason":      reason,
	}
	if peerKind != "" {
		details["peer_kind"] = peerKind
	}
	return errno.TosViolation.
		WithMessage(fmt.Sprintf("Bot %q (%s) violates personal-subscription compliance policy: %s.", bot.ID, bot.DefaultHarnessID, reason)).
		WithDetails(details)
}
