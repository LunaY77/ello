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
	"github.com/LunaY77/ello/server/pkg/constants"
)

// Create validates and persists a new connector, encrypts write-only secrets,
// enforces personal-subscription compliance, grants default Bot ACL, and
// optionally hot-starts the adapter.
func (m *Manager) Create(ctx context.Context, in CreateInput) (*View, error) {
	if err := m.assertAccepting(); err != nil {
		return nil, err
	}
	if err := validateCreateInput(in); err != nil {
		return nil, err
	}
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	if _, err := m.adapters.Get(kind); err != nil {
		return nil, err
	}
	cfgMap, err := parseConfigMap(in.Config)
	if err != nil {
		return nil, err
	}
	if err := AssertConfigHasNoPlaintextSecrets(in.Config); err != nil {
		return nil, err
	}
	if in.DefaultBotID != nil {
		bot, bErr := m.requireBot(ctx, strings.TrimSpace(*in.DefaultBotID))
		if bErr != nil {
			return nil, bErr
		}
		if err := EnforceBotBindingCompliance(ctx, bot, in.Config, nil, m.authResolver); err != nil {
			return nil, err
		}
	}

	cid, err := constants.NewPrefixedID(constants.PrefixConnector)
	if err != nil {
		return nil, err
	}
	secretRef, encRef, cfgJSON, err := m.prepareCreateSecretsAndConfig(ctx, cid, in, cfgMap)
	if err != nil {
		return nil, err
	}

	now := m.db.NowISO()
	row := buildNewConnectorRow(cid, kind, in, secretRef, cfgJSON, now)
	if err := m.persistNewConnector(ctx, row); err != nil {
		cleanupSecretsOnCreateFailure(ctx, m.secrets, secretRef, encRef)
		return nil, err
	}
	if in.Enabled && in.AutoStart {
		return m.Start(ctx, cid)
	}
	return m.buildView(ctx, row)
}

func (m *Manager) prepareCreateSecretsAndConfig(
	ctx context.Context,
	cid string,
	in CreateInput,
	cfgMap map[string]json.RawMessage,
) (secretRef, encRef *string, cfgJSON string, err error) {
	rawSec, err := storeInitialSecret(ctx, m.secrets, cid, "app_secret", in.AppSecret, in.SecretRef)
	if err != nil {
		return nil, nil, "", err
	}
	if rawSec != "" {
		secretRef = &rawSec
	}
	rawEnc, err := storeInitialSecret(ctx, m.secrets, cid, "encrypt_key", in.EncryptKey, in.EncryptKeyRef)
	if err != nil {
		cleanupSecretsOnCreateFailure(ctx, m.secrets, secretRef)
		return nil, nil, "", err
	}
	if rawEnc != "" {
		encRef = &rawEnc
		encJSON, _ := json.Marshal(rawEnc)
		cfgMap[EncryptKeyRefField] = encJSON
	}
	cfgJSON, err = marshalConfigMap(cfgMap)
	if err != nil {
		cleanupSecretsOnCreateFailure(ctx, m.secrets, secretRef, encRef)
		return nil, nil, "", err
	}
	return secretRef, encRef, cfgJSON, nil
}

func buildNewConnectorRow(cid, kind string, in CreateInput, secretRef *string, cfgJSON, now string) *model.Connector {
	return &model.Connector{
		ID:              cid,
		Kind:            kind,
		Name:            strings.TrimSpace(in.Name),
		Mark:            strings.TrimSpace(in.Mark),
		Enabled:         boolToInt64(in.Enabled),
		TransportMode:   transportModePtrToString(in.TransportMode),
		Endpoint:        cleanOptionalStr(in.Endpoint),
		AppID:           cleanOptionalStr(in.AppID),
		SecretRef:       secretRef,
		ConfigJSON:      cfgJSON,
		DefaultBotID:    cleanOptionalStr(in.DefaultBotID),
		ConnectionState: string(StateDisconnected),
		Revision:        1,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
}

func (m *Manager) persistNewConnector(ctx context.Context, row *model.Connector) error {
	return m.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if createErr := tx.Connector.WithContext(ctx).Create(row); createErr != nil {
			return nil, fmt.Errorf("create connector %q: %w", row.ID, createErr)
		}
		if row.DefaultBotID != nil {
			aclRow := &model.ConnectorBotACL{ConnectorID: row.ID, BotID: *row.DefaultBotID}
			if aclErr := tx.UnderlyingDB().WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(aclRow).Error; aclErr != nil {
				return nil, fmt.Errorf("grant default bot acl %q: %w", row.ID, aclErr)
			}
		}
		rev := row.Revision
		return []dal.OutboxEvent{{
			Entity:   "connector",
			Action:   dal.ChangeActionCreated,
			EntityID: row.ID,
			Revision: &rev,
			Patch:    connectorOutboxPatch{Kind: row.Kind, Name: row.Name},
		}}, nil
	})
}

// Update applies an optimistic-locked PATCH update using UpdateSimple and col.Null()
// for nullable fields explicitly cleared to SQL NULL.
func (m *Manager) Update(ctx context.Context, connectorID string, in UpdateInput) (*View, error) {
	if err := m.assertAccepting(); err != nil {
		return nil, err
	}
	if err := validateUpdateInput(in); err != nil {
		return nil, err
	}
	unlock := m.lockConnector(connectorID)
	defer unlock()

	existing, err := m.requireConnector(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	if existing.Revision != in.ExpectedRevision {
		return nil, revisionConflictErr(connectorID, in.ExpectedRevision, existing.Revision)
	}
	mergedCfg, err := mergeUpdatedConfig(existing.ConfigJSON, in.HasConfig, in.Config)
	if err != nil {
		return nil, err
	}
	if err := m.validateUpdatedBoundBots(ctx, existing, in, mergedCfg); err != nil {
		return nil, err
	}
	secretRef, oldSecret, err := resolveUpdatedSecret(ctx, m.secrets, connectorID, "app_secret", existing.SecretRef, in.AppSecret, in.SecretRef, in.ClearSecret)
	if err != nil {
		return nil, err
	}
	encRef, oldEnc, err := resolveUpdatedSecret(ctx, m.secrets, connectorID, "encrypt_key", extractEncryptKeyRef(existing.ConfigJSON), in.EncryptKey, in.EncryptKeyRef, in.ClearEncryptKey)
	if err != nil {
		return nil, err
	}
	cfgJSON, err := applyEncryptKeyRef(mergedCfg, encRef)
	if err != nil {
		return nil, err
	}

	updated, err := m.persistUpdate(ctx, existing, in, secretRef, cfgJSON)
	if err != nil {
		return nil, err
	}
	if oldSecret != nil {
		_, _ = m.secrets.Delete(ctx, oldSecret)
	}
	if oldEnc != nil {
		_, _ = m.secrets.Delete(ctx, oldEnc)
	}
	if err := m.applyRuntimeReloadUnlocked(ctx, existing, updated); err != nil {
		return nil, err
	}
	refreshed, err := m.requireConnector(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	return m.buildView(ctx, refreshed)
}

// Delete hot-stops the connector if running, deletes the connector record and
// cleans up encrypted vault secrets.
func (m *Manager) Delete(ctx context.Context, connectorID string) error {
	if err := m.assertAccepting(); err != nil {
		return err
	}
	unlock := m.lockConnector(connectorID)
	defer unlock()

	row, err := m.requireConnector(ctx, connectorID)
	if err != nil {
		return err
	}
	_ = m.stopAdapterUnlocked(ctx, connectorID, false)
	encRef := extractEncryptKeyRef(row.ConfigJSON)

	if err := m.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		c := tx.Connector
		res, delErr := c.WithContext(ctx).Where(c.ID.Eq(connectorID)).Delete()
		if delErr != nil {
			return nil, fmt.Errorf("delete connector %q: %w", connectorID, delErr)
		}
		if res.RowsAffected == 0 {
			return nil, connectorNotFoundErr(connectorID)
		}
		return []dal.OutboxEvent{{
			Entity:   "connector",
			Action:   dal.ChangeActionDeleted,
			EntityID: connectorID,
		}}, nil
	}); err != nil {
		return err
	}
	if row.SecretRef != nil {
		_, _ = m.secrets.Delete(ctx, row.SecretRef)
	}
	if encRef != nil {
		_, _ = m.secrets.Delete(ctx, encRef)
	}
	return nil
}

func (m *Manager) persistUpdate(
	ctx context.Context,
	existing *model.Connector,
	in UpdateInput,
	secretRef *string,
	cfgJSON string,
) (*model.Connector, error) {
	now := m.db.NowISO()
	nextRev := existing.Revision + 1
	var updated *model.Connector

	err := m.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		c := tx.Connector
		assigns := buildConnectorUpdateAssigns(tx, in, secretRef, cfgJSON, nextRev, now)
		res, updErr := c.WithContext(ctx).
			Where(c.ID.Eq(existing.ID), c.Revision.Eq(in.ExpectedRevision)).
			UpdateSimple(assigns...)
		if updErr != nil {
			return nil, fmt.Errorf("update connector %q: %w", existing.ID, updErr)
		}
		if res.RowsAffected == 0 {
			cur, getErr := c.WithContext(ctx).Where(c.ID.Eq(existing.ID)).First()
			if errors.Is(getErr, gorm.ErrRecordNotFound) {
				return nil, connectorNotFoundErr(existing.ID)
			}
			if getErr != nil {
				return nil, getErr
			}
			return nil, revisionConflictErr(existing.ID, in.ExpectedRevision, cur.Revision)
		}
		if in.HasDefaultBotID && in.DefaultBotID != nil && strings.TrimSpace(*in.DefaultBotID) != "" {
			aclRow := &model.ConnectorBotACL{ConnectorID: existing.ID, BotID: strings.TrimSpace(*in.DefaultBotID)}
			if aclErr := tx.UnderlyingDB().WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(aclRow).Error; aclErr != nil {
				return nil, fmt.Errorf("grant updated default bot acl: %w", aclErr)
			}
		}
		row, getErr := c.WithContext(ctx).Where(c.ID.Eq(existing.ID)).First()
		if getErr != nil {
			return nil, getErr
		}
		updated = row
		rev := row.Revision
		en := row.Enabled != 0
		return []dal.OutboxEvent{{
			Entity:   "connector",
			Action:   dal.ChangeActionUpdated,
			EntityID: row.ID,
			Revision: &rev,
			Patch:    connectorOutboxPatch{Name: row.Name, Enabled: &en},
		}}, nil
	})
	return updated, err
}
