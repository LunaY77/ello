package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// StartEnabled attempts to connect every persisted connector with enabled=1
// during daemon startup, logging and persisting individual adapter failures
// without aborting startup for healthy connectors.
func (m *Manager) StartEnabled(ctx context.Context) int {
	if m == nil || m.db == nil || m.IsDraining() {
		return 0
	}
	c := m.db.ReaderQuery.Connector
	rows, err := c.WithContext(ctx).
		Where(c.Enabled.Eq(1)).
		Order(c.CreatedAt.Asc(), c.ID.Asc()).
		Find()
	if err != nil {
		slog.Warn("connector startup scan failed", "err", err)
		return 0
	}
	started := 0
	for _, row := range rows {
		if ctx.Err() != nil || m.IsDraining() {
			break
		}
		unlock := m.lockConnector(row.ID)
		live, lErr := m.requireConnector(ctx, row.ID)
		if lErr != nil || live.Enabled == 0 || m.isRunning(row.ID) {
			unlock()
			continue
		}
		startErr := m.startAdapterUnlocked(ctx, live)
		unlock()
		if startErr != nil {
			slog.Warn("enabled connector failed to auto-start on boot",
				"connector_id", row.ID,
				"kind", row.Kind,
				"err", startErr,
			)
			continue
		}
		started++
	}
	return started
}

// Start hot-starts a connector adapter, updates persisted connection state,
// and returns the refreshed view. Starting an already active connector returns
// errno.ResourceBusy; starting a disabled connector returns errno.ValidationError.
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
		return nil, errno.ValidationError.
			WithMessage(fmt.Sprintf("Connector %q is disabled; enable it before starting.", connectorID)).
			WithDetails(map[string]string{"connector_id": connectorID})
	}
	if m.isRunning(connectorID) || (!isGitHubCLIConnector(row) && row.ConnectionState == string(StateConnected)) || row.ConnectionState == string(StateConnecting) {
		return nil, errno.ResourceBusy.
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
// errno.ResourceBusy.
func (m *Manager) Stop(ctx context.Context, connectorID string) (*View, error) {
	unlock := m.lockConnector(connectorID)
	defer unlock()

	row, err := m.requireConnector(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	if !m.isRunning(connectorID) && row.ConnectionState == string(StateDisconnected) {
		return nil, errno.ResourceBusy.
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
		return nil, errno.ValidationError.
			WithMessage(fmt.Sprintf("Connector %q is disabled; enable it before reconnecting.", connectorID)).
			WithDetails(map[string]string{"connector_id": connectorID})
	}
	if stopErr := m.stopAdapterUnlocked(ctx, connectorID, false); stopErr != nil {
		slog.Warn("connector reconnect stop phase returned error", "connector_id", connectorID, "err", stopErr)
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

// Probe executes a non-destructive connectivity and credential check against
// the connector's adapter, scrubbing all error and detail text through
// SecretRedactor plus the connector's resolved secrets as a fail-safe fallback.
// For GitHub connectors running in gh_cli mode, a passing probe synchronizes
// persisted connection_state to "connected" and updates last_connected_at when
// the database row is not yet connected.
func (m *Manager) Probe(ctx context.Context, connectorID string) (AdapterProbeResult, error) {
	row, err := m.requireConnector(ctx, connectorID)
	if err != nil {
		return AdapterProbeResult{}, err
	}
	extraSecrets := m.collectConnectorSecrets(ctx, row)
	var res AdapterProbeResult
	if running := m.GetAdapter(connectorID); running != nil {
		res = m.scrubProbeResult(running.Probe(ctx), extraSecrets...)
	} else {
		adapter, aErr := m.adapters.Create(toRuntimeConfig(row), m.secrets)
		if aErr != nil {
			return AdapterProbeResult{}, aErr
		}
		defer func() { _ = adapter.Disconnect(context.WithoutCancel(ctx)) }()
		res = m.scrubProbeResult(adapter.Probe(ctx), extraSecrets...)
	}
	if res.OK && isGitHubCLIConnector(row) && row.ConnectionState != string(StateConnected) {
		if syncErr := m.SyncGitHubCLIConnected(ctx, &row.ID); syncErr != nil {
			slog.WarnContext(ctx, "connector probe failed to sync gh_cli connected state",
				"connector_id", row.ID, "err", syncErr)
		}
	}
	return res, nil
}

// SyncGitHubCLIConnected synchronizes a GitHub gh_cli connector's persisted
// connection_state to "connected" (and refreshes last_connected_at) whenever a
// live probe, status check, or GitHub API call succeeds while SQLite still
// reports a non-connected state.
func (m *Manager) SyncGitHubCLIConnected(ctx context.Context, connectorID *string) error {
	if m == nil || m.db == nil || m.IsDraining() {
		return nil
	}
	return SyncGitHubCLIConnected(ctx, m.db, connectorID)
}

// SyncGitHubCLIConnected updates the targeted (or primary) kind="github"
// gh_cli connector row to connection_state="connected" and last_connected_at=now
// when it exists and is not already marked connected.
func SyncGitHubCLIConnected(ctx context.Context, db *dal.DBPair, connectorID *string) error {
	if db == nil {
		return nil
	}
	var (
		row   *model.Connector
		found bool
		err   error
	)
	if connectorID != nil && strings.TrimSpace(*connectorID) != "" {
		cid := strings.TrimSpace(*connectorID)
		c := db.ReaderQuery.Connector
		loaded, qErr := c.WithContext(ctx).Where(c.ID.Eq(cid)).First()
		if qErr != nil {
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return nil
			}
			return fmt.Errorf("load github connector %q for state sync: %w", cid, qErr)
		}
		row, found = loaded, true
	} else {
		row, found, err = findPrimaryGitHubConnector(ctx, db)
		if err != nil {
			return err
		}
	}
	if !found || !isGitHubCLIConnector(row) || row.ConnectionState == string(StateConnected) {
		return nil
	}

	now := db.NowISO()
	return db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		c := tx.Connector
		existing, loadErr := c.WithContext(ctx).Where(c.ID.Eq(row.ID)).First()
		if loadErr != nil {
			if errors.Is(loadErr, gorm.ErrRecordNotFound) {
				return nil, nil
			}
			return nil, fmt.Errorf("reload github connector %q for state sync: %w", row.ID, loadErr)
		}
		if !isGitHubCLIConnector(existing) || existing.ConnectionState == string(StateConnected) {
			return nil, nil
		}
		nextRev := existing.Revision + 1
		if _, updErr := c.WithContext(ctx).Where(c.ID.Eq(existing.ID)).UpdateSimple(
			c.ConnectionState.Value(string(StateConnected)),
			NullableStringAssign(c.LastError, nil),
			c.LastConnectedAt.Value(now),
			c.Revision.Value(nextRev),
			c.UpdatedAt.Value(now),
		); updErr != nil {
			return nil, fmt.Errorf("sync github gh_cli connector %q state: %w", existing.ID, updErr)
		}
		st := StateConnected
		rev := nextRev
		return []dal.OutboxEvent{{
			Entity:   "connector",
			Action:   dal.ChangeActionStateChanged,
			EntityID: existing.ID,
			Revision: &rev,
			Patch:    connectorOutboxPatch{ConnectionState: &st, LastError: nil},
		}}, nil
	})
}

func isGitHubCLIConnector(row *model.Connector) bool {
	if row == nil || !strings.EqualFold(strings.TrimSpace(row.Kind), githubBuiltinConnectorKey) {
		return false
	}
	raw := strings.TrimSpace(row.ConfigJSON)
	if raw == "" || raw == "{}" || raw == "null" {
		return true
	}
	var cfg struct {
		AuthMode string `json:"auth_mode"`
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return false
	}
	mode := strings.ToLower(strings.TrimSpace(cfg.AuthMode))
	return mode == "" || mode == "gh_cli"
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

// startAdapterUnlocked transitions a single connector through connecting ->
// connected (or error on failure). Caller MUST hold lockConnector(row.ID).
//
// Invariants:
//   - m.running[row.ID] is inserted before adapter.Connect so inbound callbacks
//     or concurrent health probes see the active adapter immediately, and removed
//     atomically if Connect returns any error.
//   - Every non-nil Connect failure (whether *errno.Error or raw network/SDK/timeout
//     error) is scrubbed with extraSecrets, persisted as StateError (logging any
//     DB write failure), and returned to the caller—never silently swallowed as nil.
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
		if discErr := adapter.Disconnect(context.WithoutCancel(ctx)); discErr != nil {
			slog.Warn("connector disconnect cleanup failed after connect error",
				"connector_id", row.ID,
				"err", discErr,
			)
		}
		safeErr := ScrubWithExtra(m.redactor, connectErr.Error(), extraSecrets...)
		if persistErr := m.persistConnectionState(context.WithoutCancel(ctx), row.ID, StateError, &safeErr); persistErr != nil {
			slog.Error("connector failed to persist error state after connect failure",
				"connector_id", row.ID,
				"err", persistErr,
			)
		}
		if appErr, ok := errno.AsError(connectErr); ok {
			return appErr.WithMessage(ScrubWithExtra(m.redactor, appErr.Detail(), extraSecrets...))
		}
		return errno.ServiceUnavailable.
			WithMessage(fmt.Sprintf("Failed to connect connector %q: %s", row.ID, safeErr)).
			WithDetails(map[string]string{"connector_id": row.ID, "state": string(StateError), "reason": "connector_connect_failed"}).
			WithDiagnosis(errno.CategoryUpstream, errno.StageConnectorIO, "connector_connect_failed")
	}

	health := adapter.Health(ctx)
	var safeErr *string
	if health.LastError != nil && *health.LastError != "" {
		s := ScrubWithExtra(m.redactor, *health.LastError, extraSecrets...)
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
			NullableStringAssign(c.LastError, lastError),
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
		if stopErr := m.stopAdapterUnlocked(ctx, after.ID, false); stopErr != nil {
			slog.Warn("connector reload stop phase returned error", "connector_id", after.ID, "err", stopErr)
		}
		return m.startAdapterUnlocked(ctx, after)
	}
	return nil
}

func (m *Manager) scrubProbeResult(res AdapterProbeResult, extraSecrets ...string) AdapterProbeResult {
	if res.Capabilities == nil {
		res.Capabilities = []string{}
	}
	if res.Detail != nil && *res.Detail != "" {
		s := ScrubWithExtra(m.redactor, *res.Detail, extraSecrets...)
		res.Detail = &s
	}
	if res.Error != nil && *res.Error != "" {
		s := ScrubWithExtra(m.redactor, *res.Error, extraSecrets...)
		res.Error = &s
	}
	return res
}

func (m *Manager) collectConnectorSecrets(ctx context.Context, row *model.Connector) []string {
	if m.secrets == nil || row == nil {
		return nil
	}
	refs := make([]string, 0, 4)
	if row.SecretRef != nil && strings.TrimSpace(*row.SecretRef) != "" {
		refs = append(refs, strings.TrimSpace(*row.SecretRef))
	}
	if strings.TrimSpace(row.ConfigJSON) != "" {
		var cfg struct {
			EncryptKeyRef        string `json:"encrypt_key_ref"`
			WebhookSecretRef     string `json:"webhook_secret_ref"`
			VerificationTokenRef string `json:"verification_token_ref"`
		}
		if err := json.Unmarshal([]byte(row.ConfigJSON), &cfg); err == nil {
			for _, candidate := range []string{cfg.EncryptKeyRef, cfg.WebhookSecretRef, cfg.VerificationTokenRef} {
				if ref := strings.TrimSpace(candidate); ref != "" {
					refs = append(refs, ref)
				}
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
