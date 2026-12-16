package connector

import (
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

// RevokeBotACL removes botID from connectorID's Bot ACL.
func (m *Manager) RevokeBotACL(ctx context.Context, connectorID, botID string) error {
	cleanBot := strings.TrimSpace(botID)
	return m.deleteConnectorAccess(ctx, connectorID, "connector_bot_acl", cleanBot, accessOutboxPatch{BotID: cleanBot},
		func(tx *query.Query) (int64, error) {
			a := tx.ConnectorBotACL
			res, err := a.WithContext(ctx).Where(a.ConnectorID.Eq(connectorID), a.BotID.Eq(cleanBot)).Delete()
			return res.RowsAffected, err
		},
	)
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

// IsBotAllowed reports whether botID is authorized on connectorID (either via
// explicit connector_bot_acl entry or as the connector's default_bot_id).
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
