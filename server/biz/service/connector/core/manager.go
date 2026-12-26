package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"gorm.io/gen/field"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

const (
	defaultListLimit = 50
	maxListLimit     = 200
)

type connectorOutboxPatch struct {
	Kind            string           `json:"kind,omitempty"`
	Name            string           `json:"name,omitempty"`
	Enabled         *bool            `json:"enabled,omitempty"`
	ConnectionState *ConnectionState `json:"connection_state,omitempty"`
	LastError       *string          `json:"last_error,omitempty"`
}

// ManagerOption customizes Manager construction.
type ManagerOption func(*Manager)

// WithSecrets injects a custom SecretStore (defaults to an AES-256-GCM vault over db).
func WithSecrets(store SecretStore) ManagerOption {
	return func(m *Manager) {
		if store != nil {
			m.secrets = store
		}
	}
}

// WithMasterKey derives the AES-256-GCM encryption key for the default SQLite-backed vault.
func WithMasterKey(key []byte) ManagerOption {
	return func(m *Manager) {
		if len(key) > 0 {
			m.masterKey = append([]byte(nil), key...)
		}
	}
}

// WithInboundSink binds the unidirectional inbound message sink.
func WithInboundSink(sink InboundSink) ManagerOption {
	return func(m *Manager) {
		m.inboundMu.Lock()
		m.inboundSink = sink
		m.inboundMu.Unlock()
	}
}

// WithRedactor attaches a SecretRedactor for scrubbing errors, views, and outbound messages.
func WithRedactor(redactor SecretRedactor) ManagerOption {
	return func(m *Manager) {
		if redactor != nil {
			m.redactor = redactor
		}
	}
}

// WithSecretRegistrar registers stored and resolved connector secrets with the redactor.
func WithSecretRegistrar(reg SecretRegistrar) ManagerOption {
	return func(m *Manager) {
		m.registrar = reg
	}
}

// WithDrainChecker binds a server drain status checker.
func WithDrainChecker(checker DrainChecker) ManagerOption {
	return func(m *Manager) {
		m.drainChecker = checker
	}
}

// WithAuthModeResolver injects the harness authentication mode resolver for compliance checks.
func WithAuthModeResolver(resolver AuthModeResolver) ManagerOption {
	return func(m *Manager) {
		m.authResolver = resolver
	}
}

// Manager coordinates connector CRUD, AES-256-GCM secret storage, peer whitelists,
// Bot ACL governance, and live adapter supervision over *dal.DBPair.
//
// Concurrency invariants:
//   - Per-connector lifecycle mutations (Start, Stop, Reconnect, Update, Delete)
//     serialize on lockConnector(connectorID).
//   - Lock order is always per-connector lock -> runMu (never inverted), and
//     runMu is never held across adapter.Connect, adapter.Disconnect, or DB I/O.
type Manager struct {
	db           *dal.DBPair
	adapters     *AdapterRegistry
	secrets      SecretStore
	masterKey    []byte
	redactor     SecretRedactor
	registrar    SecretRegistrar
	drainChecker DrainChecker
	authResolver AuthModeResolver

	inboundMu   sync.RWMutex
	inboundSink InboundSink

	locksMu sync.Mutex
	locks   map[string]*sync.Mutex

	runMu   sync.RWMutex
	running map[string]Adapter

	draining atomic.Bool
	closed   atomic.Bool
}

// NewManager constructs a Manager directly backed by db and adapters.
func NewManager(db *dal.DBPair, adapters *AdapterRegistry, opts ...ManagerOption) (*Manager, error) {
	if db == nil {
		return nil, errno.InternalError.WithMessage("Connector manager requires a non-nil DBPair.")
	}
	if adapters == nil {
		adapters = NewAdapterRegistry()
	}
	m := &Manager{
		db:       db,
		adapters: adapters,
		locks:    make(map[string]*sync.Mutex),
		running:  make(map[string]Adapter),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	if m.redactor == nil {
		reg := eventbus.NewInMemorySecretRegistry(256, eventbus.DefaultMinSecretLength)
		m.redactor = eventbus.NewSecretRedactor(eventbus.WithRegistry(reg))
		if m.registrar == nil {
			m.registrar = &secretRegistryRegistrar{reg: reg}
		}
	} else if m.registrar == nil {
		m.registrar = extractSecretRegistrar(m.redactor)
	}
	if m.secrets == nil {
		vault, err := NewAESGCMVault(db, m.masterKey)
		if err != nil {
			return nil, err
		}
		store, err := NewPluggableSecretStore(vault, WithStoreSecretRegistrar(m.registrar))
		if err != nil {
			return nil, err
		}
		m.secrets = store
	}
	return m, nil
}

type registerFuncRegistrar struct {
	fn func(string)
}

// RegisterSecret forwards plaintext secrets to the wrapped registration callback.
func (r registerFuncRegistrar) RegisterSecret(secret string) {
	if r.fn != nil && secret != "" {
		r.fn(secret)
	}
}

func extractSecretRegistrar(redactor SecretRedactor) SecretRegistrar {
	if sr, ok := redactor.(SecretRegistrar); ok {
		return sr
	}
	if reg, ok := redactor.(interface{ Register(string) }); ok {
		return registerFuncRegistrar{fn: reg.Register}
	}
	return nil
}

type secretRegistryRegistrar struct {
	reg *eventbus.InMemorySecretRegistry
}

// RegisterSecret records plaintext secret in the in-memory redaction registry.
func (r *secretRegistryRegistrar) RegisterSecret(secret string) {
	if r != nil && r.reg != nil && secret != "" {
		r.reg.Register(secret)
	}
}

// DB exposes the underlying dual-pool database pair.
func (m *Manager) DB() *dal.DBPair { return m.db }

// Adapters exposes the pluggable adapter registry.
func (m *Manager) Adapters() *AdapterRegistry { return m.adapters }

// Secrets exposes the connector secret store.
func (m *Manager) Secrets() SecretStore { return m.secrets }

// Redactor exposes the active SecretRedactor.
func (m *Manager) Redactor() SecretRedactor { return m.redactor }

// IsDraining reports whether the connector subsystem or server is draining writes.
func (m *Manager) IsDraining() bool {
	if m.draining.Load() {
		return true
	}
	return m.drainChecker != nil && m.drainChecker.IsDraining()
}

func (m *Manager) assertAccepting() error {
	if m.IsDraining() {
		return errno.ServiceUnavailable
	}
	return nil
}

func (m *Manager) lockConnector(connectorID string) func() {
	m.locksMu.Lock()
	mu, ok := m.locks[connectorID]
	if !ok {
		mu = &sync.Mutex{}
		m.locks[connectorID] = mu
	}
	m.locksMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

// Get returns the sanitized control-plane view for connectorID.
func (m *Manager) Get(ctx context.Context, connectorID string) (*View, error) {
	row, err := m.requireConnector(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	return m.buildView(ctx, row)
}

// List returns a cursor-paginated slice of sanitized connector views.
func (m *Manager) List(ctx context.Context, filter ListFilter) (*ListResult, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = defaultListLimit
	}
	if limit > maxListLimit {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("limit must be between 1 and %d.", maxListLimit))
	}
	q := m.db.ReaderQuery.Connector.WithContext(ctx)
	if filter.Kind != nil && strings.TrimSpace(*filter.Kind) != "" {
		q = q.Where(m.db.ReaderQuery.Connector.Kind.Eq(strings.ToLower(strings.TrimSpace(*filter.Kind))))
	}
	if filter.EnabledOnly {
		q = q.Where(m.db.ReaderQuery.Connector.Enabled.Eq(1))
	}
	rows, err := q.Order(m.db.ReaderQuery.Connector.CreatedAt.Desc(), m.db.ReaderQuery.Connector.ID.Asc()).Find()
	if err != nil {
		return nil, fmt.Errorf("list connectors: %w", err)
	}
	startIdx := 0
	if cursor := strings.TrimSpace(filter.Cursor); cursor != "" {
		for idx, r := range rows {
			if r.ID == cursor {
				startIdx = idx + 1
				break
			}
		}
	}
	if startIdx > len(rows) {
		startIdx = len(rows)
	}
	endIdx := min(len(rows), startIdx+limit+1)
	sliced := rows[startIdx:endIdx]
	hasMore := len(sliced) > limit
	if hasMore {
		sliced = sliced[:limit]
	}
	items := make([]View, 0, len(sliced))
	for _, r := range sliced {
		v, vErr := m.buildView(ctx, r)
		if vErr != nil {
			return nil, vErr
		}
		items = append(items, *v)
	}
	var nextCursor *string
	if hasMore && len(items) > 0 {
		last := items[len(items)-1].ID
		nextCursor = &last
	}
	return &ListResult{Items: items, NextCursor: nextCursor, HasMore: hasMore}, nil
}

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
	if kind == "github" {
		if existing, gErr := m.db.ReaderQuery.Connector.WithContext(ctx).
			Select(m.db.ReaderQuery.Connector.ID).
			Where(m.db.ReaderQuery.Connector.Kind.Eq("github")).
			First(); gErr == nil && existing != nil {
			return nil, errno.Conflict.
				WithMessage("A GitHub connector already exists.").
				WithDetails(map[string]string{"kind": kind, "connector_id": existing.ID})
		} else if gErr != nil && !errors.Is(gErr, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("check existing github connector: %w", gErr)
		}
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
	encRef, oldEnc, err := resolveUpdatedSecret(ctx, m.secrets, connectorID, "encrypt_key", ExtractEncryptKeyRef(existing.ConfigJSON), in.EncryptKey, in.EncryptKeyRef, in.ClearEncryptKey)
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
		if _, delErr := m.secrets.Delete(ctx, oldSecret); delErr != nil {
			slog.Warn("connector update failed to purge superseded secret", "connector_id", connectorID, "err", delErr)
		}
	}
	if oldEnc != nil {
		if _, delErr := m.secrets.Delete(ctx, oldEnc); delErr != nil {
			slog.Warn("connector update failed to purge superseded encrypt_key", "connector_id", connectorID, "err", delErr)
		}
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
	if stopErr := m.stopAdapterUnlocked(ctx, connectorID, false); stopErr != nil {
		slog.Warn("connector delete encountered adapter disconnect error", "connector_id", connectorID, "err", stopErr)
	}
	encRef := ExtractEncryptKeyRef(row.ConfigJSON)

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
		if _, delErr := m.secrets.Delete(ctx, row.SecretRef); delErr != nil {
			slog.Warn("connector delete failed to remove secret_ref", "connector_id", connectorID, "err", delErr)
		}
	}
	if encRef != nil {
		if _, delErr := m.secrets.Delete(ctx, encRef); delErr != nil {
			slog.Warn("connector delete failed to remove encrypt_key_ref", "connector_id", connectorID, "err", delErr)
		}
	}
	return nil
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
		Enabled:         BoolToInt64(in.Enabled),
		TransportMode:   transportModePtrToString(in.TransportMode),
		Endpoint:        CleanOptionalStr(in.Endpoint),
		AppID:           CleanOptionalStr(in.AppID),
		SecretRef:       secretRef,
		ConfigJSON:      cfgJSON,
		DefaultBotID:    CleanOptionalStr(in.DefaultBotID),
		ConnectionState: string(StateDisconnected),
		Revision:        1,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
}

func (m *Manager) persistNewConnector(ctx context.Context, row *model.Connector) error {
	return m.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if row.Kind == "github" {
			existing, fErr := tx.Connector.WithContext(ctx).
				Select(tx.Connector.ID).
				Where(tx.Connector.Kind.Eq("github")).
				First()
			if fErr == nil && existing != nil {
				return nil, errno.Conflict.
					WithMessage("A GitHub connector already exists.").
					WithDetails(map[string]string{"kind": row.Kind, "connector_id": existing.ID})
			}
			if fErr != nil && !errors.Is(fErr, gorm.ErrRecordNotFound) {
				return nil, fmt.Errorf("check existing github connector: %w", fErr)
			}
		}
		if createErr := tx.Connector.WithContext(ctx).Create(row); createErr != nil {
			if isConnectorSingletonConflict(createErr) {
				return nil, errno.Conflict.
					WithMessage("A GitHub connector already exists.").
					WithDetails(map[string]string{"kind": row.Kind})
			}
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

func isConnectorSingletonConflict(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "uq_connectors_singleton_github") ||
		strings.Contains(lower, "connectors.kind")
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

func (m *Manager) requireConnector(ctx context.Context, connectorID string) (*model.Connector, error) {
	c := m.db.ReaderQuery.Connector
	row, err := c.WithContext(ctx).Where(c.ID.Eq(connectorID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, connectorNotFoundErr(connectorID)
		}
		return nil, fmt.Errorf("get connector %q: %w", connectorID, err)
	}
	return row, nil
}

func (m *Manager) requireBot(ctx context.Context, botID string) (*model.Bot, error) {
	b := m.db.ReaderQuery.Bot
	row, err := b.WithContext(ctx).Where(b.ID.Eq(botID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.
				WithMessage(fmt.Sprintf("Bot %q was not found.", botID)).
				WithDetails(map[string]string{"entity": "bot", "entity_id": botID})
		}
		return nil, fmt.Errorf("get bot %q: %w", botID, err)
	}
	return row, nil
}

func (m *Manager) buildView(ctx context.Context, row *model.Connector) (*View, error) {
	whitelist, err := m.db.ReaderQuery.ConnectorWhitelist.WithContext(ctx).
		Where(m.db.ReaderQuery.ConnectorWhitelist.ConnectorID.Eq(row.ID)).Find()
	if err != nil {
		return nil, fmt.Errorf("list whitelist for %q: %w", row.ID, err)
	}
	aclRows, err := m.db.ReaderQuery.ConnectorBotACL.WithContext(ctx).
		Where(m.db.ReaderQuery.ConnectorBotACL.ConnectorID.Eq(row.ID)).Find()
	if err != nil {
		return nil, fmt.Errorf("list bot acl for %q: %w", row.ID, err)
	}
	allowedBots := make([]string, 0, len(aclRows))
	for _, a := range aclRows {
		allowedBots = append(allowedBots, a.BotID)
	}
	slices.Sort(allowedBots)

	encRef := ExtractEncryptKeyRef(row.ConfigJSON)
	pubCfg := publicConfigJSON(row.ConfigJSON)
	var tm *TransportMode
	if row.TransportMode != nil && *row.TransportMode != "" {
		v := TransportMode(*row.TransportMode)
		tm = &v
	}
	var safeErr *string
	if row.LastError != nil && *row.LastError != "" {
		scrubbed := m.redactText(*row.LastError)
		safeErr = &scrubbed
	}
	return &View{
		ID:               row.ID,
		Kind:             row.Kind,
		Name:             row.Name,
		Mark:             row.Mark,
		Enabled:          row.Enabled != 0,
		TransportMode:    tm,
		Endpoint:         row.Endpoint,
		AppID:            row.AppID,
		HasSecret:        m.secrets.HasSecret(row.SecretRef),
		SecretSource:     m.secrets.SourceOf(row.SecretRef),
		HasEncryptKey:    m.secrets.HasSecret(encRef),
		EncryptKeySource: m.secrets.SourceOf(encRef),
		Config:           pubCfg,
		DefaultBotID:     row.DefaultBotID,
		ConnectionState:  ConnectionState(row.ConnectionState),
		LastError:        safeErr,
		LastConnectedAt:  row.LastConnectedAt,
		WhitelistCount:   len(whitelist),
		AllowedBotIDs:    allowedBots,
		Revision:         row.Revision,
		CreatedAt:        row.CreatedAt,
		UpdatedAt:        row.UpdatedAt,
	}, nil
}

func (m *Manager) redactText(text string, extra ...string) string {
	if m.redactor == nil || text == "" {
		return text
	}
	return m.redactor.RedactText(text, extra...)
}

func transportModePtrToString(tm *TransportMode) *string {
	if tm == nil || strings.TrimSpace(string(*tm)) == "" {
		return nil
	}
	v := strings.TrimSpace(string(*tm))
	return &v
}

func connectorNotFoundErr(cid string) error {
	return errno.NotFound.
		WithMessage(fmt.Sprintf("Connector %q was not found.", cid)).
		WithDetails(map[string]string{"entity": "connector", "entity_id": cid})
}

func revisionConflictErr(cid string, expected, current int64) error {
	return errno.RevisionConflict.WithDetails(map[string]string{
		"entity":            "connector",
		"entity_id":         cid,
		"expected_revision": fmt.Sprintf("%d", expected),
		"current_revision":  fmt.Sprintf("%d", current),
	})
}

// --- Configuration validation and secret-ref resolution helpers ---

func toRuntimeConfig(row *model.Connector) RuntimeConfig {
	var tm *TransportMode
	if row.TransportMode != nil && *row.TransportMode != "" {
		v := TransportMode(*row.TransportMode)
		tm = &v
	}
	return RuntimeConfig{
		ConnectorID:   row.ID,
		Kind:          row.Kind,
		Name:          row.Name,
		Enabled:       row.Enabled != 0,
		TransportMode: tm,
		Endpoint:      row.Endpoint,
		AppID:         row.AppID,
		SecretRef:     row.SecretRef,
		ConfigJSON:    json.RawMessage(row.ConfigJSON),
		DefaultBotID:  row.DefaultBotID,
	}
}

func requiresReload(before, after *model.Connector) bool {
	return !equalStrPtr(before.AppID, after.AppID) ||
		!equalStrPtr(before.SecretRef, after.SecretRef) ||
		!equalStrPtr(before.Endpoint, after.Endpoint) ||
		!equalStrPtr(before.TransportMode, after.TransportMode) ||
		!equalStrPtr(before.DefaultBotID, after.DefaultBotID) ||
		before.ConfigJSON != after.ConfigJSON
}

func equalStrPtr(a, b *string) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func validateCreateInput(in CreateInput) error {
	if strings.TrimSpace(in.Kind) == "" {
		return errno.ValidationError.WithMessage("Connector kind is required.")
	}
	if strings.TrimSpace(in.Name) == "" {
		return errno.ValidationError.WithMessage("Connector name must not be blank.")
	}
	if in.TransportMode != nil && !IsValidTransportMode(*in.TransportMode) {
		return errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported transport_mode %q.", *in.TransportMode))
	}
	if in.AppSecret != nil && in.SecretRef != nil {
		return errno.ValidationError.WithMessage("Provide either 'app_secret' or 'secret_ref', not both.")
	}
	if in.EncryptKey != nil && in.EncryptKeyRef != nil {
		return errno.ValidationError.WithMessage("Provide either 'encrypt_key' or 'encrypt_key_ref', not both.")
	}
	return nil
}

func validateUpdateInput(in UpdateInput) error {
	if in.ExpectedRevision < 1 {
		return errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	if in.HasName && (in.Name == nil || strings.TrimSpace(*in.Name) == "") {
		return errno.ValidationError.WithMessage("Connector name must not be blank.")
	}
	if in.HasTransportMode && in.TransportMode != nil && !IsValidTransportMode(*in.TransportMode) {
		return errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported transport_mode %q.", *in.TransportMode))
	}
	if countTrue(in.AppSecret != nil, in.SecretRef != nil, in.ClearSecret) > 1 {
		return errno.ValidationError.WithMessage("Specify at most one of 'app_secret', 'secret_ref', or 'clear_secret'.")
	}
	if countTrue(in.EncryptKey != nil, in.EncryptKeyRef != nil, in.ClearEncryptKey) > 1 {
		return errno.ValidationError.WithMessage("Specify at most one of 'encrypt_key', 'encrypt_key_ref', or 'clear_encrypt_key'.")
	}
	return nil
}

func countTrue(flags ...bool) int {
	n := 0
	for _, f := range flags {
		if f {
			n++
		}
	}
	return n
}

func parseConfigMap(raw json.RawMessage) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return make(map[string]json.RawMessage), nil
	}
	if trimmed[0] != '{' || !json.Valid(trimmed) {
		return nil, errno.ValidationError.WithMessage("Connector config must be a valid JSON object.")
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return nil, errno.ValidationError.WithMessage("Connector config must be a valid JSON object.")
	}
	if out == nil {
		out = make(map[string]json.RawMessage)
	}
	return out, nil
}

func marshalConfigMap(m map[string]json.RawMessage) (string, error) {
	if len(m) == 0 {
		return "{}", nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return "", errno.ValidationError.WithMessage("Failed to serialize connector config.").WithCause(err)
	}
	return string(b), nil
}

func publicConfigJSON(configJSON string) json.RawMessage {
	m, err := parseConfigMap(json.RawMessage(configJSON))
	if err != nil {
		return json.RawMessage("{}")
	}
	delete(m, EncryptKeyRefField)
	if len(m) == 0 {
		return json.RawMessage("{}")
	}
	b, err := json.Marshal(m)
	if err != nil {
		return json.RawMessage("{}")
	}
	return json.RawMessage(b)
}

func mergeUpdatedConfig(existingJSON string, hasConfig bool, incoming json.RawMessage) (map[string]json.RawMessage, error) {
	oldMap, err := parseConfigMap(json.RawMessage(existingJSON))
	if err != nil {
		oldMap = make(map[string]json.RawMessage)
	}
	if !hasConfig {
		return oldMap, nil
	}
	if err := AssertConfigHasNoPlaintextSecrets(incoming); err != nil {
		return nil, err
	}
	merged, err := parseConfigMap(incoming)
	if err != nil {
		return nil, err
	}
	if encRaw, ok := oldMap[EncryptKeyRefField]; ok {
		merged[EncryptKeyRefField] = encRaw
	}
	return merged, nil
}

func applyEncryptKeyRef(cfg map[string]json.RawMessage, encRef *string) (string, error) {
	if encRef == nil || *encRef == "" {
		delete(cfg, EncryptKeyRefField)
	} else {
		raw, err := json.Marshal(*encRef)
		if err != nil {
			return "", err
		}
		cfg[EncryptKeyRefField] = raw
	}
	return marshalConfigMap(cfg)
}

func storeInitialSecret(ctx context.Context, store SecretStore, cid, slot string, plaintext, explicitRef *string) (string, error) {
	if plaintext != nil {
		return store.Put(ctx, cid+":"+slot, *plaintext)
	}
	if explicitRef != nil {
		return ValidateSecretRef(*explicitRef)
	}
	return "", nil
}

func resolveUpdatedSecret(
	ctx context.Context,
	store SecretStore,
	cid, slot string,
	currentRef, plaintext, explicitRef *string,
	clear bool,
) (newRef, oldToDelete *string, err error) {
	if clear {
		if store.SourceOf(currentRef) == SecretSourceVault {
			return nil, currentRef, nil
		}
		return nil, nil, nil
	}
	if plaintext != nil {
		ref, putErr := store.Put(ctx, cid+":"+slot, *plaintext)
		if putErr != nil {
			return nil, nil, putErr
		}
		if currentRef != nil && *currentRef != ref && store.SourceOf(currentRef) == SecretSourceVault {
			return &ref, currentRef, nil
		}
		return &ref, nil, nil
	}
	if explicitRef != nil {
		validated, valErr := ValidateSecretRef(*explicitRef)
		if valErr != nil {
			return nil, nil, valErr
		}
		if currentRef != nil && *currentRef != validated && store.SourceOf(currentRef) == SecretSourceVault {
			return &validated, currentRef, nil
		}
		return &validated, nil, nil
	}
	return currentRef, nil, nil
}

func cleanupSecretsOnCreateFailure(ctx context.Context, store SecretStore, refs ...*string) {
	for _, ref := range refs {
		if ref != nil {
			if _, err := store.Delete(ctx, ref); err != nil {
				slog.Warn("connector create rollback failed to delete secret", "err", err)
			}
		}
	}
}

func buildConnectorUpdateAssigns(
	tx *query.Query,
	in UpdateInput,
	secretRef *string,
	cfgJSON string,
	nextRev int64,
	now string,
) []field.AssignExpr {
	tbl := tx.Connector
	assigns := []field.AssignExpr{
		NullableStringAssign(tbl.SecretRef, secretRef),
		tbl.ConfigJSON.Value(cfgJSON),
		tbl.Revision.Value(nextRev),
		tbl.UpdatedAt.Value(now),
	}
	if in.HasName && in.Name != nil {
		assigns = append(assigns, tbl.Name.Value(strings.TrimSpace(*in.Name)))
	}
	if in.HasMark && in.Mark != nil {
		assigns = append(assigns, tbl.Mark.Value(strings.TrimSpace(*in.Mark)))
	}
	if in.HasEnabled && in.Enabled != nil {
		assigns = append(assigns, tbl.Enabled.Value(BoolToInt64(*in.Enabled)))
	}
	if in.HasTransportMode {
		assigns = append(assigns, NullableStringAssign(tbl.TransportMode, transportModePtrToString(in.TransportMode)))
	}
	if in.HasEndpoint {
		assigns = append(assigns, NullableStringAssign(tbl.Endpoint, CleanOptionalStr(in.Endpoint)))
	}
	if in.HasAppID {
		assigns = append(assigns, NullableStringAssign(tbl.AppID, CleanOptionalStr(in.AppID)))
	}
	if in.HasDefaultBotID {
		assigns = append(assigns, NullableStringAssign(tbl.DefaultBotID, CleanOptionalStr(in.DefaultBotID)))
	}
	return assigns
}
