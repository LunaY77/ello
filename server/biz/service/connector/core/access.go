package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type accessOutboxPatch struct {
	PeerID string `json:"peer_id,omitempty"`
	BotID  string `json:"bot_id,omitempty"`
}

var personalSubscriptionHarnesses = map[string]struct{}{
	"agy":         {},
	"antigravity": {},
	"claude":      {},
	"codex":       {},
}

// --- Peer Whitelist & Bot ACL ---

// ListWhitelist lists all whitelisted external peers for connectorID.
func (m *Manager) ListWhitelist(ctx context.Context, connectorID string) ([]WhitelistMemberView, error) {
	if _, err := m.requireConnector(ctx, connectorID); err != nil {
		return nil, err
	}
	w := m.db.ReaderQuery.ConnectorWhitelist
	rows, err := w.WithContext(ctx).
		Where(w.ConnectorID.Eq(connectorID)).
		Order(w.CreatedAt.Asc(), w.PeerID.Asc()).
		Find()
	if err != nil {
		return nil, fmt.Errorf("list whitelist for %q: %w", connectorID, err)
	}
	out := make([]WhitelistMemberView, len(rows))
	for i, r := range rows {
		out[i] = whitelistRowToView(r)
	}
	return out, nil
}

// UpsertWhitelistMember adds or updates a peer in connectorID's whitelist after
// enforcing personal-subscription compliance across all bound bots.
func (m *Manager) UpsertWhitelistMember(
	ctx context.Context,
	connectorID string,
	in WhitelistMemberInput,
) (*WhitelistMemberView, error) {
	if err := m.assertAccepting(); err != nil {
		return nil, err
	}
	peerID := strings.TrimSpace(in.PeerID)
	if peerID == "" {
		return nil, errno.ValidationError.WithMessage("peer_id must not be blank.")
	}
	peerKind := in.PeerKind
	if peerKind == "" {
		peerKind = PeerKindDM
	}
	if peerKind != PeerKindDM && peerKind != PeerKindGroup {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported peer_kind %q.", peerKind))
	}

	row, err := m.requireConnector(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	existing, err := m.db.ReaderQuery.ConnectorWhitelist.WithContext(ctx).
		Where(m.db.ReaderQuery.ConnectorWhitelist.ConnectorID.Eq(connectorID)).Find()
	if err != nil {
		return nil, fmt.Errorf("load whitelist for %q: %w", connectorID, err)
	}
	boundBots, err := m.listBoundBots(ctx, row)
	if err != nil {
		return nil, err
	}
	if err := EnforceWhitelistAdditionCompliance(
		ctx, peerID, peerKind, existing, json.RawMessage(row.ConfigJSON), boundBots, m.authResolver,
	); err != nil {
		return nil, err
	}

	now := m.db.NowISO()
	saved, err := m.upsertWhitelistTx(ctx, connectorID, peerID, peerKind, in.DisplayName, in.Note, now)
	if err != nil {
		return nil, err
	}
	view := whitelistRowToView(saved)
	return &view, nil
}

func (m *Manager) upsertWhitelistTx(
	ctx context.Context,
	connectorID, peerID string,
	peerKind PeerKind,
	displayName, note, now string,
) (*model.ConnectorWhitelist, error) {
	cleanName := strings.TrimSpace(displayName)
	cleanNote := strings.TrimSpace(note)
	var saved *model.ConnectorWhitelist
	err := m.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		w := tx.ConnectorWhitelist
		cur, getErr := w.WithContext(ctx).Where(w.ConnectorID.Eq(connectorID), w.PeerID.Eq(peerID)).First()
		if getErr != nil && !errors.Is(getErr, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("lookup whitelist member: %w", getErr)
		}
		if cur != nil {
			if _, updErr := w.WithContext(ctx).
				Where(w.ConnectorID.Eq(connectorID), w.PeerID.Eq(peerID)).
				UpdateSimple(w.PeerKind.Value(string(peerKind)), w.DisplayName.Value(cleanName), w.Note.Value(cleanNote)); updErr != nil {
				return nil, fmt.Errorf("update whitelist member: %w", updErr)
			}
			cur.PeerKind = string(peerKind)
			cur.DisplayName = cleanName
			cur.Note = cleanNote
			saved = cur
		} else {
			created := &model.ConnectorWhitelist{
				ConnectorID: connectorID,
				PeerID:      peerID,
				PeerKind:    string(peerKind),
				DisplayName: cleanName,
				Note:        cleanNote,
				CreatedAt:   now,
			}
			if createErr := w.WithContext(ctx).Create(created); createErr != nil {
				return nil, fmt.Errorf("create whitelist member: %w", createErr)
			}
			saved = created
		}
		return []dal.OutboxEvent{{
			Entity:   "connector",
			Action:   dal.ChangeActionUpdated,
			EntityID: connectorID,
			Patch:    accessOutboxPatch{PeerID: peerID},
		}}, nil
	})
	return saved, err
}

// RemoveWhitelistMember deletes peerID from connectorID's whitelist.
func (m *Manager) RemoveWhitelistMember(ctx context.Context, connectorID, peerID string) error {
	cleanPeer := strings.TrimSpace(peerID)
	return m.deleteConnectorAccess(ctx, connectorID, "connector_whitelist", cleanPeer, accessOutboxPatch{PeerID: cleanPeer},
		func(tx *query.Query) (int64, error) {
			w := tx.ConnectorWhitelist
			res, err := w.WithContext(ctx).Where(w.ConnectorID.Eq(connectorID), w.PeerID.Eq(cleanPeer)).Delete()
			return res.RowsAffected, err
		},
	)
}

// IsPeerAllowed reports whether peerID is whitelisted on connectorID.
func (m *Manager) IsPeerAllowed(ctx context.Context, connectorID, peerID string) (bool, error) {
	w := m.db.ReaderQuery.ConnectorWhitelist
	count, err := w.WithContext(ctx).
		Where(w.ConnectorID.Eq(connectorID), w.PeerID.Eq(strings.TrimSpace(peerID))).
		Count()
	if err != nil {
		return false, fmt.Errorf("check whitelist peer %q: %w", peerID, err)
	}
	return count > 0, nil
}

// ListBotACL returns all Bot ACL entries granted on connectorID.
func (m *Manager) ListBotACL(ctx context.Context, connectorID string) ([]BotACLEntryView, error) {
	if _, err := m.requireConnector(ctx, connectorID); err != nil {
		return nil, err
	}
	a := m.db.ReaderQuery.ConnectorBotACL
	rows, err := a.WithContext(ctx).
		Where(a.ConnectorID.Eq(connectorID)).
		Order(a.BotID.Asc()).
		Find()
	if err != nil {
		return nil, fmt.Errorf("list bot acl for %q: %w", connectorID, err)
	}
	out := make([]BotACLEntryView, len(rows))
	for i, r := range rows {
		out[i] = BotACLEntryView{ConnectorID: r.ConnectorID, BotID: r.BotID}
	}
	return out, nil
}

// GrantBotACL idempotently authorizes connectorID to route messages to botID.
func (m *Manager) GrantBotACL(ctx context.Context, connectorID, botID string) (*BotACLEntryView, error) {
	if err := m.assertAccepting(); err != nil {
		return nil, err
	}
	cleanBot := strings.TrimSpace(botID)
	if cleanBot == "" {
		return nil, errno.ValidationError.WithMessage("bot_id must not be blank.")
	}
	connRow, err := m.requireConnector(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	bot, err := m.requireBot(ctx, cleanBot)
	if err != nil {
		return nil, err
	}
	whitelist, err := m.db.ReaderQuery.ConnectorWhitelist.WithContext(ctx).
		Where(m.db.ReaderQuery.ConnectorWhitelist.ConnectorID.Eq(connectorID)).Find()
	if err != nil {
		return nil, fmt.Errorf("load whitelist for acl grant: %w", err)
	}
	if err := EnforceBotBindingCompliance(ctx, bot, json.RawMessage(connRow.ConfigJSON), whitelist, m.authResolver); err != nil {
		return nil, err
	}

	if err := m.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		entry := &model.ConnectorBotACL{ConnectorID: connectorID, BotID: cleanBot}
		if createErr := tx.UnderlyingDB().WithContext(ctx).
			Clauses(clause.OnConflict{DoNothing: true}).
			Create(entry).Error; createErr != nil {
			return nil, fmt.Errorf("grant bot acl: %w", createErr)
		}
		return []dal.OutboxEvent{{
			Entity:   "connector",
			Action:   dal.ChangeActionUpdated,
			EntityID: connectorID,
			Patch:    accessOutboxPatch{BotID: cleanBot},
		}}, nil
	}); err != nil {
		return nil, err
	}
	return &BotACLEntryView{ConnectorID: connectorID, BotID: cleanBot}, nil
}

// RevokeBotACL removes botID from connectorID's Bot ACL and atomically clears
// default_bot_id if botID was currently configured as the connector's default bot.
func (m *Manager) RevokeBotACL(ctx context.Context, connectorID, botID string) error {
	if err := m.assertAccepting(); err != nil {
		return err
	}
	if _, err := m.requireConnector(ctx, connectorID); err != nil {
		return err
	}
	cleanBot := strings.TrimSpace(botID)
	now := m.db.NowISO()
	return m.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		a := tx.ConnectorBotACL
		res, err := a.WithContext(ctx).Where(a.ConnectorID.Eq(connectorID), a.BotID.Eq(cleanBot)).Delete()
		if err != nil {
			return nil, fmt.Errorf("delete connector_bot_acl %q: %w", cleanBot, err)
		}
		if res.RowsAffected == 0 {
			return nil, errno.ResourceNotFound.
				WithMessage(fmt.Sprintf("connector_bot_acl entry %q not found on connector %q.", cleanBot, connectorID)).
				WithDetails(map[string]string{"entity": "connector_bot_acl", "entity_id": cleanBot})
		}
		c := tx.Connector
		if conn, cErr := c.WithContext(ctx).Where(c.ID.Eq(connectorID)).First(); cErr == nil && conn != nil {
			if conn.DefaultBotID != nil && strings.TrimSpace(*conn.DefaultBotID) == cleanBot {
				if _, uErr := c.WithContext(ctx).Where(c.ID.Eq(connectorID)).UpdateSimple(
					c.DefaultBotID.Null(),
					c.Revision.Value(conn.Revision+1),
					c.UpdatedAt.Value(now),
				); uErr != nil {
					return nil, fmt.Errorf("clear default_bot_id on acl revoke: %w", uErr)
				}
			}
		}
		return []dal.OutboxEvent{{
			Entity:   "connector",
			Action:   dal.ChangeActionUpdated,
			EntityID: connectorID,
			Patch:    accessOutboxPatch{BotID: cleanBot},
		}}, nil
	})
}

func (m *Manager) deleteConnectorAccess(
	ctx context.Context,
	connectorID, entity, entityID string,
	patch accessOutboxPatch,
	deleteFn func(tx *query.Query) (int64, error),
) error {
	if err := m.assertAccepting(); err != nil {
		return err
	}
	if _, err := m.requireConnector(ctx, connectorID); err != nil {
		return err
	}
	return m.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		affected, delErr := deleteFn(tx)
		if delErr != nil {
			return nil, fmt.Errorf("delete %s %q: %w", entity, entityID, delErr)
		}
		if affected == 0 {
			return nil, errno.ResourceNotFound.
				WithMessage(fmt.Sprintf("%s entry %q not found on connector %q.", entity, entityID, connectorID)).
				WithDetails(map[string]string{"entity": entity, "entity_id": entityID})
		}
		return []dal.OutboxEvent{{
			Entity:   "connector",
			Action:   dal.ChangeActionUpdated,
			EntityID: connectorID,
			Patch:    patch,
		}}, nil
	})
}

// IsBotAllowed reports whether botID has an explicit connector_bot_acl grant on connectorID.
func (m *Manager) IsBotAllowed(ctx context.Context, connectorID, botID string) (bool, error) {
	cleanBot := strings.TrimSpace(botID)
	if cleanBot == "" {
		return false, nil
	}
	a := m.db.ReaderQuery.ConnectorBotACL
	count, err := a.WithContext(ctx).
		Where(a.ConnectorID.Eq(connectorID), a.BotID.Eq(cleanBot)).
		Count()
	if err != nil {
		return false, fmt.Errorf("check bot acl %q: %w", cleanBot, err)
	}
	return count > 0, nil
}

func (m *Manager) listBoundBots(ctx context.Context, conn *model.Connector) ([]*model.Bot, error) {
	aclRows, err := m.db.ReaderQuery.ConnectorBotACL.WithContext(ctx).
		Where(m.db.ReaderQuery.ConnectorBotACL.ConnectorID.Eq(conn.ID)).Find()
	if err != nil {
		return nil, fmt.Errorf("load bot acl rows: %w", err)
	}
	seen := make(map[string]struct{}, len(aclRows)+1)
	ids := make([]string, 0, len(aclRows)+1)
	if conn.DefaultBotID != nil && *conn.DefaultBotID != "" {
		seen[*conn.DefaultBotID] = struct{}{}
		ids = append(ids, *conn.DefaultBotID)
	}
	for _, r := range aclRows {
		if _, ok := seen[r.BotID]; !ok {
			seen[r.BotID] = struct{}{}
			ids = append(ids, r.BotID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	b := m.db.ReaderQuery.Bot
	return b.WithContext(ctx).Where(b.ID.In(ids...)).Find()
}

func (m *Manager) validateUpdatedBoundBots(
	ctx context.Context,
	existing *model.Connector,
	in UpdateInput,
	mergedCfg map[string]json.RawMessage,
) error {
	cfgJSON, err := marshalConfigMap(mergedCfg)
	if err != nil {
		return err
	}
	whitelist, err := m.db.ReaderQuery.ConnectorWhitelist.WithContext(ctx).
		Where(m.db.ReaderQuery.ConnectorWhitelist.ConnectorID.Eq(existing.ID)).Find()
	if err != nil {
		return fmt.Errorf("load whitelist for update validation: %w", err)
	}
	boundBots, err := m.listBoundBots(ctx, existing)
	if err != nil {
		return err
	}
	if in.HasDefaultBotID && in.DefaultBotID != nil && strings.TrimSpace(*in.DefaultBotID) != "" {
		newBot, bErr := m.requireBot(ctx, strings.TrimSpace(*in.DefaultBotID))
		if bErr != nil {
			return bErr
		}
		boundBots = append(boundBots, newBot)
	}
	for _, bot := range boundBots {
		if err := EnforceBotBindingCompliance(ctx, bot, json.RawMessage(cfgJSON), whitelist, m.authResolver); err != nil {
			return err
		}
	}
	return nil
}

func whitelistRowToView(row *model.ConnectorWhitelist) WhitelistMemberView {
	pk := PeerKindDM
	if row.PeerKind == string(PeerKindGroup) {
		pk = PeerKindGroup
	}
	return WhitelistMemberView{
		ConnectorID: row.ConnectorID,
		PeerID:      row.PeerID,
		PeerKind:    pk,
		DisplayName: row.DisplayName,
		Note:        row.Note,
		CreatedAt:   row.CreatedAt,
	}
}

// --- Personal-subscription compliance & permission boundary checks ---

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
