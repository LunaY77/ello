package connector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Start hot-starts a connector adapter, updates persisted connection state,
// and returns the refreshed view. Starting an already active connector returns
// errno.ConnectorStateError; starting a disabled connector returns errno.ConnectorInvalidConfig.
func (m *Manager) Start(ctx context.Context, connectorID string) (*View, error) {
	if err := m.assertAccepting(); err != nil {
		return nil, err
	}
	unlock := m.lockConnector(connectorID)
	defer unlock()

	row, err := m.requireConnector(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	if row.Enabled == 0 {
		return nil, errno.ConnectorInvalidConfig.
			WithMessage(fmt.Sprintf("Connector %q is disabled; enable it before starting.", connectorID)).
			WithDetails(map[string]string{"connector_id": connectorID})
	}
	if m.isRunning(connectorID) || row.ConnectionState == string(StateConnected) || row.ConnectionState == string(StateConnecting) {
		return nil, errno.ConnectorStateError.
			WithMessage(fmt.Sprintf("Connector %q is already %s.", connectorID, row.ConnectionState)).
			WithDetails(map[string]string{"connector_id": connectorID, "state": row.ConnectionState})
	}
	if err := m.startAdapterUnlocked(ctx, row); err != nil {
		return nil, err
	}
	refreshed, err := m.requireConnector(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	return m.buildView(ctx, refreshed)
}

// Stop hot-stops a running connector adapter and persists disconnected state.
// Stopping a connector that is already disconnected and not running returns
// errno.ConnectorStateError.
func (m *Manager) Stop(ctx context.Context, connectorID string) (*View, error) {
	unlock := m.lockConnector(connectorID)
	defer unlock()

	row, err := m.requireConnector(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	if !m.isRunning(connectorID) && row.ConnectionState == string(StateDisconnected) {
		return nil, errno.ConnectorStateError.
			WithMessage(fmt.Sprintf("Connector %q is already disconnected.", connectorID)).
			WithDetails(map[string]string{"connector_id": connectorID, "state": row.ConnectionState})
	}
	if err := m.stopAdapterUnlocked(ctx, connectorID, true); err != nil {
		return nil, err
	}
	refreshed, err := m.requireConnector(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	return m.buildView(ctx, refreshed)
}

// Reconnect atomically disconnects (if active) and restarts an enabled connector.
func (m *Manager) Reconnect(ctx context.Context, connectorID string) (*View, error) {
	if err := m.assertAccepting(); err != nil {
		return nil, err
	}
	unlock := m.lockConnector(connectorID)
	defer unlock()

	row, err := m.requireConnector(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	if row.Enabled == 0 {
		return nil, errno.ConnectorInvalidConfig.
			WithMessage(fmt.Sprintf("Connector %q is disabled; enable it before reconnecting.", connectorID)).
			WithDetails(map[string]string{"connector_id": connectorID})
	}
	_ = m.stopAdapterUnlocked(ctx, connectorID, false)
	if err := m.startAdapterUnlocked(ctx, row); err != nil {
		return nil, err
	}
	refreshed, err := m.requireConnector(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	return m.buildView(ctx, refreshed)
}

// Probe executes a non-destructive connectivity and credential check against
// the connector's adapter, scrubbing all error and detail text through
// SecretRedactor plus the connector's resolved secrets as a fail-safe fallback.
func (m *Manager) Probe(ctx context.Context, connectorID string) (AdapterProbeResult, error) {
	row, err := m.requireConnector(ctx, connectorID)
	if err != nil {
		return AdapterProbeResult{}, err
	}
	extraSecrets := m.collectConnectorSecrets(ctx, row)
	if running := m.GetAdapter(connectorID); running != nil {
		return m.scrubProbeResult(running.Probe(ctx), extraSecrets...), nil
	}
	adapter, err := m.adapters.Create(toRuntimeConfig(row), m.secrets)
	if err != nil {
		return AdapterProbeResult{}, err
	}
	defer func() { _ = adapter.Disconnect(context.WithoutCancel(ctx)) }()
	return m.scrubProbeResult(adapter.Probe(ctx), extraSecrets...), nil
}

// Health returns the live adapter health snapshot or persisted disconnected state.
func (m *Manager) Health(ctx context.Context, connectorID string) (AdapterHealth, error) {
	row, err := m.requireConnector(ctx, connectorID)
	if err != nil {
		return AdapterHealth{}, err
	}
	if running := m.GetAdapter(connectorID); running != nil {
		return running.Health(ctx), nil
	}
	detail := "stopped"
	var lastErr *string
	if row.LastError != nil && *row.LastError != "" {
		s := m.redactText(*row.LastError)
		lastErr = &s
	}
	return AdapterHealth{
		State:     ConnectionState(row.ConnectionState),
		Ready:     false,
		Detail:    &detail,
		LastError: lastErr,
		CheckedAt: m.db.NowISO(),
	}, nil
}

// BeginDraining marks the manager as draining so new writes and inbound messages stop.
func (m *Manager) BeginDraining() {
	m.draining.Store(true)
}

// Close idempotently stops all running adapters and releases their resources.
func (m *Manager) Close(ctx context.Context) error {
	if !m.closed.CompareAndSwap(false, true) {
		return nil
	}
	m.draining.Store(true)
	m.runMu.Lock()
	ids := make([]string, 0, len(m.running))
	for id := range m.running {
		ids = append(ids, id)
	}
	m.runMu.Unlock()

	var firstErr error
	for _, id := range ids {
		unlock := m.lockConnector(id)
		err := m.stopAdapterUnlocked(ctx, id, false)
		unlock()
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ActiveCount returns the number of currently running adapters.
func (m *Manager) ActiveCount() int {
	m.runMu.RLock()
	defer m.runMu.RUnlock()
	return len(m.running)
}

// GetAdapter returns the active adapter instance for connectorID, or nil if stopped.
func (m *Manager) GetAdapter(connectorID string) Adapter {
	m.runMu.RLock()
	defer m.runMu.RUnlock()
	return m.running[connectorID]
}

// GetAdapterConfig returns the sanitized RuntimeConfig snapshot for connectorID.
func (m *Manager) GetAdapterConfig(ctx context.Context, connectorID string) (RuntimeConfig, error) {
	row, err := m.requireConnector(ctx, connectorID)
	if err != nil {
		return RuntimeConfig{}, err
	}
	return toRuntimeConfig(row), nil
}

// SetInboundSink replaces the inbound message dispatch sink.
func (m *Manager) SetInboundSink(sink InboundSink) {
	m.inboundMu.Lock()
	m.inboundSink = sink
	m.inboundMu.Unlock()
}

func (m *Manager) isRunning(connectorID string) bool {
	m.runMu.RLock()
	_, ok := m.running[connectorID]
	m.runMu.RUnlock()
	return ok
}

func (m *Manager) startAdapterUnlocked(ctx context.Context, row *model.Connector) error {
	cfg := toRuntimeConfig(row)
	adapter, err := m.adapters.Create(cfg, m.secrets)
	if err != nil {
		return err
	}
	if err := m.persistConnectionState(ctx, row.ID, StateConnecting, nil); err != nil {
		return err
	}

	rt := RuntimeContext{
		ConnectorID: row.ID,
		Config:      cfg,
		Secrets:     m.secrets,
		Redactor:    m.redactor,
		OnInbound: func(inCtx context.Context, msg InboundMessage) error {
			return m.dispatchInbound(inCtx, msg)
		},
		OnStateChange: func(stCtx context.Context, state ConnectionState, lastError *string) error {
			var safeErr *string
			if lastError != nil && *lastError != "" {
				s := m.redactText(*lastError)
				safeErr = &s
			}
			return m.persistConnectionState(stCtx, row.ID, state, safeErr)
		},
		IsPeerAllowed: func(pCtx context.Context, peerID string) (bool, error) {
			return m.IsPeerAllowed(pCtx, row.ID, peerID)
		},
		IsBotAllowed: func(bCtx context.Context, botID string) (bool, error) {
			return m.IsBotAllowed(bCtx, row.ID, botID)
		},
	}

	m.runMu.Lock()
	m.running[row.ID] = adapter
	m.runMu.Unlock()

	extraSecrets := m.collectConnectorSecrets(ctx, row)
	if connectErr := adapter.Connect(ctx, rt); connectErr != nil {
		m.runMu.Lock()
		delete(m.running, row.ID)
		m.runMu.Unlock()
		_ = adapter.Disconnect(context.WithoutCancel(ctx))
		safeErr := scrubWithExtra(m.redactor, connectErr.Error(), extraSecrets...)
		_ = m.persistConnectionState(context.WithoutCancel(ctx), row.ID, StateError, &safeErr)
		var appErr errno.ErrNo
		if errors.As(connectErr, &appErr) {
			return appErr.WithMessage(scrubWithExtra(m.redactor, appErr.Message, extraSecrets...))
		}
		return nil
	}

	health := adapter.Health(ctx)
	var safeErr *string
	if health.LastError != nil && *health.LastError != "" {
		s := scrubWithExtra(m.redactor, *health.LastError, extraSecrets...)
		safeErr = &s
	}
	return m.persistConnectionState(ctx, row.ID, health.State, safeErr)
}

func (m *Manager) stopAdapterUnlocked(ctx context.Context, connectorID string, persistState bool) error {
	m.runMu.Lock()
	adapter, ok := m.running[connectorID]
	delete(m.running, connectorID)
	m.runMu.Unlock()

	var discErr error
	if ok && adapter != nil {
		discErr = adapter.Disconnect(ctx)
	}
	if persistState {
		if err := m.persistConnectionState(ctx, connectorID, StateDisconnected, nil); err != nil && discErr == nil {
			discErr = err
		}
	}
	return discErr
}

func (m *Manager) dispatchInbound(ctx context.Context, msg InboundMessage) error {
	if m.IsDraining() {
		return nil
	}
	if err := AssertNoPermissionEscalation(msg.ConnectorID, msg.PeerID, msg.Metadata); err != nil {
		return err
	}
	allowed, err := m.IsPeerAllowed(ctx, msg.ConnectorID, msg.PeerID)
	if err != nil {
		return err
	}
	if !allowed {
		return nil
	}
	m.inboundMu.RLock()
	sink := m.inboundSink
	m.inboundMu.RUnlock()
	if sink == nil {
		return nil
	}
	_, err = sink.HandleInbound(ctx, msg)
	return err
}

func (m *Manager) persistConnectionState(ctx context.Context, connectorID string, state ConnectionState, lastError *string) error {
	now := m.db.NowISO()
	return m.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		c := tx.Connector
		existing, err := c.WithContext(ctx).Where(c.ID.Eq(connectorID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, nil
			}
			return nil, fmt.Errorf("load connector %q for state update: %w", connectorID, err)
		}
		nextRev := existing.Revision + 1
		assigns := []field.AssignExpr{
			c.ConnectionState.Value(string(state)),
			nullableStringAssign(c.LastError, lastError),
			c.Revision.Value(nextRev),
			c.UpdatedAt.Value(now),
		}
		if state == StateConnected {
			assigns = append(assigns, c.LastConnectedAt.Value(now))
		}
		if _, err := c.WithContext(ctx).Where(c.ID.Eq(connectorID)).UpdateSimple(assigns...); err != nil {
			return nil, fmt.Errorf("update connector %q state: %w", connectorID, err)
		}
		st := state
		rev := nextRev
		return []dal.OutboxEvent{{
			Entity:   "connector",
			Action:   dal.ChangeActionStateChanged,
			EntityID: connectorID,
			Revision: &rev,
			Patch:    connectorOutboxPatch{ConnectionState: &st, LastError: lastError},
		}}, nil
	})
}

func (m *Manager) applyRuntimeReloadUnlocked(ctx context.Context, before, after *model.Connector) error {
	if !m.isRunning(after.ID) {
		return nil
	}
	if after.Enabled == 0 {
		return m.stopAdapterUnlocked(ctx, after.ID, true)
	}
	if requiresReload(before, after) {
		_ = m.stopAdapterUnlocked(ctx, after.ID, false)
		return m.startAdapterUnlocked(ctx, after)
	}
	return nil
}

func (m *Manager) scrubProbeResult(res AdapterProbeResult, extraSecrets ...string) AdapterProbeResult {
	if res.Capabilities == nil {
		res.Capabilities = []string{}
	}
	if res.Detail != nil && *res.Detail != "" {
		s := scrubWithExtra(m.redactor, *res.Detail, extraSecrets...)
		res.Detail = &s
	}
	if res.Error != nil && *res.Error != "" {
		s := scrubWithExtra(m.redactor, *res.Error, extraSecrets...)
		res.Error = &s
	}
	return res
}

func (m *Manager) collectConnectorSecrets(ctx context.Context, row *model.Connector) []string {
	if m.secrets == nil || row == nil {
		return nil
	}
	refs := make([]string, 0, 3)
	if row.SecretRef != nil && strings.TrimSpace(*row.SecretRef) != "" {
		refs = append(refs, strings.TrimSpace(*row.SecretRef))
	}
	if strings.TrimSpace(row.ConfigJSON) != "" {
		var cfg struct {
			EncryptKeyRef    string `json:"encrypt_key_ref"`
			WebhookSecretRef string `json:"webhook_secret_ref"`
		}
		if err := json.Unmarshal([]byte(row.ConfigJSON), &cfg); err == nil {
			if ref := strings.TrimSpace(cfg.EncryptKeyRef); ref != "" {
				refs = append(refs, ref)
			}
			if ref := strings.TrimSpace(cfg.WebhookSecretRef); ref != "" {
				refs = append(refs, ref)
			}
		}
	}
	secrets := make([]string, 0, len(refs))
	for _, ref := range refs {
		r := ref
		if val, ok, err := m.secrets.Resolve(ctx, &r); err == nil && ok && val != "" {
			secrets = append(secrets, val)
		}
	}
	return secrets
}
