package connector

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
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
		return errno.ServerDraining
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
			return nil, errno.ResourceNotFound.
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

	encRef := extractEncryptKeyRef(row.ConfigJSON)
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

func nullableStringAssign(col field.String, val *string) field.AssignExpr {
	if val == nil {
		return col.Null()
	}
	return col.Value(*val)
}

func boolToInt64(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func cleanOptionalStr(s *string) *string {
	if s == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func transportModePtrToString(tm *TransportMode) *string {
	if tm == nil || strings.TrimSpace(string(*tm)) == "" {
		return nil
	}
	v := strings.TrimSpace(string(*tm))
	return &v
}

func connectorNotFoundErr(cid string) error {
	return errno.ResourceNotFound.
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
