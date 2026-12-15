// Package adapters provides thin, domain-clean adapters connecting M1-A1 real
// SQLite WAL repositories and M1-A2 security/redaction components to the narrow
// interfaces defined by M1-A3 control-plane services and middlewares.
package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"

	"github.com/bytedance/sonic"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const globalSettingsKey = "global"

// errSkipOutboxEmit is an internal sentinel returned by CommittedChangeBridge
// when an idempotent DAL operation (such as revoking an already-revoked device)
// did not emit a new change_events row, suppressing duplicate SSE broadcasts.
var errSkipOutboxEmit = errors.New("skip duplicate outbox emit")

type outboxKey struct {
	entity   string
	action   string
	entityID string
}

type stashedOutbox struct {
	skip bool
	rec  authsvc.ChangeEventRecord
}

// AuthStoreAdapter implements auth.DeviceStore, auth.PairingStore,
// auth.SettingsStore, auth.ChangeEventStore, and auth.BootstrapProvider over
// M1-A1's real dual-pool SQLite WAL repositories.
type AuthStoreAdapter struct {
	pair        *dal.DBPair
	devices     *dal.PairedDeviceRepo
	pairings    *dal.PairingSessionRepo
	settings    *dal.AppSettingRepo
	changes     *dal.ChangeEventRepo
	onlineHosts authsvc.OnlineHostProvider

	pendingMu     sync.Mutex
	pendingOutbox map[outboxKey][]stashedOutbox
}

// NewAuthStoreAdapter constructs an AuthStoreAdapter backed by pair.
func NewAuthStoreAdapter(pair *dal.DBPair, onlineHosts authsvc.OnlineHostProvider) *AuthStoreAdapter {
	return &AuthStoreAdapter{
		pair:          pair,
		devices:       pair.Devices(),
		pairings:      pair.PairingSessions(),
		settings:      pair.Settings(),
		changes:       pair.ChangeEvents(),
		onlineHosts:   onlineHosts,
		pendingOutbox: make(map[outboxKey][]stashedOutbox),
	}
}

// Compile-time interface assertions for M1-A3 narrow seams.
var (
	_ authsvc.DeviceStore       = (*AuthStoreAdapter)(nil)
	_ authsvc.PairingStore      = (*AuthStoreAdapter)(nil)
	_ authsvc.SettingsStore     = (*AuthStoreAdapter)(nil)
	_ authsvc.ChangeEventStore  = (*AuthStoreAdapter)(nil)
	_ authsvc.BootstrapProvider = (*AuthStoreAdapter)(nil)
)

// CommittedChangeBridge returns an auth.ChangeEventStore for DeviceAuthService
// and SettingsService that resolves the exact change_events row already
// committed atomically by the DAL repository WriteTx, preventing duplicate
// outbox rows while preserving exact SQLite sequence numbers and post-kick
// broadcast ordering.
func (a *AuthStoreAdapter) CommittedChangeBridge() authsvc.ChangeEventStore {
	return &committedChangeBridge{adapter: a}
}

type committedChangeBridge struct {
	adapter *AuthStoreAdapter
}

// ListChangesAfter delegates incremental change_events polling to the parent adapter.
func (b *committedChangeBridge) ListChangesAfter(
	ctx context.Context,
	after int32,
	limit int32,
) ([]authsvc.ChangeEventRecord, *int32, int32, bool, error) {
	return b.adapter.ListChangesAfter(ctx, after, limit)
}

// AppendChangeEvent returns the already-committed change_events outbox record
// stashed by the preceding DAL repository WriteTx, avoiding duplicate SQLite
// inserts while falling back to a real AppendChangeEvent when none was stashed.
func (b *committedChangeBridge) AppendChangeEvent(
	ctx context.Context,
	entity, action, entityID string,
	revision *int32,
	scope, patch map[string]string,
	createdAt string,
) (authsvc.ChangeEventRecord, error) {
	if stashed, ok := b.adapter.popStashedOutbox(entity, action, entityID); ok {
		if stashed.skip {
			return authsvc.ChangeEventRecord{}, errSkipOutboxEmit
		}
		return stashed.rec, nil
	}
	return b.adapter.AppendChangeEvent(ctx, entity, action, entityID, revision, scope, patch, createdAt)
}

func (a *AuthStoreAdapter) pushStashedOutbox(entity, action, entityID string, item stashedOutbox) {
	key := outboxKey{entity: entity, action: action, entityID: entityID}
	a.pendingMu.Lock()
	a.pendingOutbox[key] = append(a.pendingOutbox[key], item)
	a.pendingMu.Unlock()
}

func (a *AuthStoreAdapter) popStashedOutbox(entity, action, entityID string) (stashedOutbox, bool) {
	key := outboxKey{entity: entity, action: action, entityID: entityID}
	a.pendingMu.Lock()
	defer a.pendingMu.Unlock()
	queue := a.pendingOutbox[key]
	if len(queue) == 0 {
		return stashedOutbox{}, false
	}
	item := queue[0]
	if len(queue) == 1 {
		delete(a.pendingOutbox, key)
	} else {
		a.pendingOutbox[key] = queue[1:]
	}
	return item, true
}

// CreatePairingSession persists a new one-time pairing session via PairingSessionRepo.
func (a *AuthStoreAdapter) CreatePairingSession(ctx context.Context, session *authsvc.PairingSessionRecord) error {
	if session == nil {
		return errno.InvalidRequest.WithMessage("pairing session must not be nil")
	}
	scopesJSON, err := marshalScopesJSON(session.Scopes)
	if err != nil {
		return err
	}
	row := &model.PairingSession{
		ID:                 session.ID,
		CodeHash:           session.CodeHash,
		Role:               session.Role,
		Label:              cloneStrPtr(session.Label),
		ScopesJSON:         scopesJSON,
		TransportHint:      session.TransportHint,
		ExpiresAt:          session.ExpiresAt,
		ConsumedAt:         cloneStrPtr(session.ConsumedAt),
		ConsumedByDeviceID: cloneStrPtr(session.ConsumedByDeviceID),
		CreatedAt:          session.CreatedAt,
	}
	return a.pairings.Create(ctx, row)
}

// GetPairingSessionByCodeHash looks up a pairing session by SHA-256 code_hash.
func (a *AuthStoreAdapter) GetPairingSessionByCodeHash(
	ctx context.Context,
	codeHash string,
) (*authsvc.PairingSessionRecord, bool, error) {
	row, err := a.pairings.GetByCodeHash(ctx, codeHash)
	if err != nil {
		if errors.Is(err, errno.PairingCodeInvalid) || errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return pairingModelToRecord(row), true, nil
}

// RevokePairingSession marks an unconsumed pairing session consumed immediately.
func (a *AuthStoreAdapter) RevokePairingSession(ctx context.Context, pairID, _ string) (bool, error) {
	err := a.pairings.Revoke(ctx, pairID)
	if err != nil {
		if errors.Is(err, errno.ResourceNotFound) || errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// CreateDeviceAndConsumePairing atomically consumes the pairing session and
// inserts the paired device via PairingSessionRepo.ConsumeAndCreateDevice.
func (a *AuthStoreAdapter) CreateDeviceAndConsumePairing(
	ctx context.Context,
	device *authsvc.DeviceRecord,
	pairID string,
	_ string,
) (bool, error) {
	if device == nil {
		return false, errno.InvalidRequest.WithMessage("device must not be nil")
	}
	sess, err := a.pairings.GetByID(ctx, pairID)
	if err != nil {
		if errors.Is(err, errno.ResourceNotFound) || errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	scopesJSON, err := marshalScopesJSON(device.Scopes)
	if err != nil {
		return false, err
	}
	row := &model.PairedDevice{
		ID:          device.ID,
		Name:        device.Name,
		Role:        device.Role,
		ScopesJSON:  scopesJSON,
		TokenHash:   device.TokenHash,
		TokenPrefix: device.TokenPrefix,
		Platform:    device.Platform,
		PublicKey:   cloneStrPtr(device.PublicKey),
		HostID:      cloneStrPtr(device.HostID),
		CreatedAt:   device.CreatedAt,
		LastSeenAt:  cloneStrPtr(device.LastSeenAt),
		RevokedAt:   cloneStrPtr(device.RevokedAt),
		LastIP:      cloneStrPtr(device.LastIP),
	}
	_, _, consumeErr := a.pairings.ConsumeAndCreateDevice(ctx, sess.CodeHash, row)
	if consumeErr != nil {
		if errors.Is(consumeErr, errno.PairingCodeInvalid) {
			return false, nil
		}
		return false, consumeErr
	}
	if rec, ok := a.findLatestChangeEvent(ctx, "device", dal.ChangeActionCreated, device.ID, 0); ok {
		a.pushStashedOutbox("device", dal.ChangeActionCreated, device.ID, stashedOutbox{rec: rec})
	}
	return true, nil
}

// GetDevice returns a paired device by ID via PairedDeviceRepo.
func (a *AuthStoreAdapter) GetDevice(ctx context.Context, deviceID string) (*authsvc.DeviceRecord, bool, error) {
	row, err := a.devices.GetByID(ctx, deviceID)
	if err != nil {
		if errors.Is(err, errno.ResourceNotFound) || errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return deviceModelToRecord(row), true, nil
}

// ListDevices returns paired devices ordered by created_at DESC, id DESC.
func (a *AuthStoreAdapter) ListDevices(ctx context.Context, includeRevoked bool) ([]*authsvc.DeviceRecord, error) {
	rows, err := a.devices.List(ctx, dal.DeviceFilter{IncludeRevoked: includeRevoked})
	if err != nil {
		return nil, err
	}
	out := make([]*authsvc.DeviceRecord, 0, len(rows))
	for _, row := range rows {
		out = append(out, deviceModelToRecord(row))
	}
	return out, nil
}

// UpdateDeviceName renames an existing device via PairedDeviceRepo.Rename.
func (a *AuthStoreAdapter) UpdateDeviceName(
	ctx context.Context,
	deviceID, name string,
) (*authsvc.DeviceRecord, bool, error) {
	beforeSeq, _ := a.changes.LatestSeq(ctx)
	row, err := a.devices.Rename(ctx, deviceID, name)
	if err != nil {
		if errors.Is(err, errno.ResourceNotFound) || errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if rec, ok := a.findLatestChangeEvent(ctx, "device", dal.ChangeActionUpdated, deviceID, beforeSeq); ok {
		a.pushStashedOutbox("device", dal.ChangeActionUpdated, deviceID, stashedOutbox{rec: rec})
	}
	return deviceModelToRecord(row), true, nil
}

// RevokeDevice marks deviceID revoked idempotently via PairedDeviceRepo.Revoke.
func (a *AuthStoreAdapter) RevokeDevice(
	ctx context.Context,
	deviceID, _ string,
) (*authsvc.DeviceRecord, bool, error) {
	beforeSeq, _ := a.changes.LatestSeq(ctx)
	row, err := a.devices.Revoke(ctx, deviceID)
	if err != nil {
		if errors.Is(err, errno.ResourceNotFound) || errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if rec, ok := a.findLatestChangeEvent(ctx, "device", dal.ChangeActionDeleted, deviceID, beforeSeq); ok {
		a.pushStashedOutbox("device", dal.ChangeActionDeleted, deviceID, stashedOutbox{rec: rec})
	} else {
		a.pushStashedOutbox("device", dal.ChangeActionDeleted, deviceID, stashedOutbox{skip: true})
	}
	return deviceModelToRecord(row), true, nil
}

// TouchDeviceLastSeen updates last_seen_at and optional last_ip via PairedDeviceRepo.
func (a *AuthStoreAdapter) TouchDeviceLastSeen(ctx context.Context, deviceID, lastSeenAt, clientIP string) error {
	var ipPtr *string
	if clientIP != "" && clientIP != "unknown" {
		ip := clientIP
		ipPtr = &ip
	}
	return a.devices.TouchLastSeen(ctx, deviceID, lastSeenAt, ipPtr)
}

type persistedSettingsValue struct {
	ContinueThreadsAfterRestart       *bool   `json:"continue_threads_after_restart,omitempty"`
	GhostSuggestionsEnabled           *bool   `json:"ghost_suggestions_enabled,omitempty"`
	SuppressNotificationsWhileFocused *bool   `json:"suppress_notifications_while_focused,omitempty"`
	DefaultDeliveryMode               *string `json:"default_delivery_mode,omitempty"`
	NoiseReductionMode                *string `json:"noise_reduction_mode,omitempty"`
	KeepAwake                         *bool   `json:"keep_awake,omitempty"`
	QuitHold                          *bool   `json:"quit_hold,omitempty"`
	StripAgentCoauthors               *bool   `json:"strip_agent_coauthors,omitempty"`
	FallbackModel                     *string `json:"fallback_model"`
	DefaultPermissionMode             *string `json:"default_permission_mode,omitempty"`
	MaxGlobalRuns                     *int32  `json:"max_global_runs,omitempty"`
	MaxRunsPerBot                     *int32  `json:"max_runs_per_bot,omitempty"`
	MaxBackgroundRuns                 *int32  `json:"max_background_runs,omitempty"`
}

// GetSettings loads the global app_settings snapshot via AppSettingRepo.
// If the global row has not been written yet, it returns the canonical defaults.
func (a *AuthStoreAdapter) GetSettings(ctx context.Context) (*authsvc.AppSettingsSnapshot, error) {
	row, err := a.settings.Get(ctx, globalSettingsKey)
	if err != nil {
		if errors.Is(err, errno.ResourceNotFound) || errors.Is(err, gorm.ErrRecordNotFound) {
			return authsvc.DefaultAppSettingsSnapshot(), nil
		}
		return nil, err
	}
	return decodeSettingsRow(row)
}

// PatchSettings atomically applies patch under expectedRevision optimistic
// locking inside a single BEGIN IMMEDIATE WriteTxWithEvents transaction and
// records a settings change_events Outbox entry.
func (a *AuthStoreAdapter) PatchSettings(
	ctx context.Context,
	expectedRevision int32,
	patch authsvc.SettingsPatch,
	updatedAt string,
) (*authsvc.AppSettingsSnapshot, error) {
	var savedSnap *authsvc.AppSettingsSnapshot
	committed, err := a.pair.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		snap, ev, txErr := applySettingsTx(ctx, tx, expectedRevision, patch, updatedAt)
		if txErr != nil {
			return nil, txErr
		}
		savedSnap = snap
		return []dal.OutboxEvent{ev}, nil
	})
	if err != nil {
		return nil, err
	}
	if len(committed) > 0 {
		a.pushStashedOutbox("settings", dal.ChangeActionUpdated, globalSettingsKey, stashedOutbox{
			rec: changeEventModelToRecord(committed[0]),
		})
	}
	return savedSnap, nil
}

func applySettingsTx(
	ctx context.Context,
	tx *query.Query,
	expectedRevision int32,
	patch authsvc.SettingsPatch,
	updatedAt string,
) (*authsvc.AppSettingsSnapshot, dal.OutboxEvent, error) {
	s := tx.AppSetting
	existing, err := s.WithContext(ctx).Where(s.Key.Eq(globalSettingsKey)).First()
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, dal.OutboxEvent{}, fmt.Errorf("load app_setting %q: %w", globalSettingsKey, err)
	}

	snap := authsvc.DefaultAppSettingsSnapshot()
	if existing != nil {
		if existing.Revision != int64(expectedRevision) {
			return nil, dal.OutboxEvent{}, settingsConflictError(expectedRevision, existing.Revision)
		}
		decoded, decErr := decodeSettingsRow(existing)
		if decErr != nil {
			return nil, dal.OutboxEvent{}, decErr
		}
		snap = decoded
	} else if expectedRevision != 1 {
		return nil, dal.OutboxEvent{}, settingsConflictError(expectedRevision, 1)
	}

	mergeSettingsPatch(snap, patch, updatedAt)
	valueJSON, err := encodeSettingsSnapshot(snap)
	if err != nil {
		return nil, dal.OutboxEvent{}, err
	}

	nextRev := int64(snap.Revision)
	if existing == nil {
		row := &model.AppSetting{
			Key:       globalSettingsKey,
			ValueJSON: valueJSON,
			Revision:  nextRev,
			UpdatedAt: updatedAt,
		}
		if createErr := s.WithContext(ctx).Create(row); createErr != nil {
			return nil, dal.OutboxEvent{}, fmt.Errorf("insert app_setting %q: %w", globalSettingsKey, createErr)
		}
	} else {
		res, updErr := s.WithContext(ctx).
			Where(s.Key.Eq(globalSettingsKey), s.Revision.Eq(existing.Revision)).
			Updates(map[string]any{
				"value_json": valueJSON,
				"revision":   nextRev,
				"updated_at": updatedAt,
			})
		if updErr != nil {
			return nil, dal.OutboxEvent{}, fmt.Errorf("update app_setting %q: %w", globalSettingsKey, updErr)
		}
		if res.RowsAffected == 0 {
			return nil, dal.OutboxEvent{}, settingsConflictError(expectedRevision, existing.Revision)
		}
	}

	return snap, dal.OutboxEvent{
		Entity:   "settings",
		Action:   dal.ChangeActionUpdated,
		EntityID: globalSettingsKey,
		Revision: &nextRev,
		Patch:    map[string]any{"key": globalSettingsKey, "value": json.RawMessage(valueJSON)},
	}, nil
}

func settingsConflictError(expected int32, current int64) error {
	return errno.RevisionConflict.
		WithMessage("app_settings 'global' revision conflict.").
		WithDetails(map[string]string{
			"entity":            "app_settings",
			"entity_id":         globalSettingsKey,
			"expected_revision": strconv.FormatInt(int64(expected), 10),
			"current_revision":  strconv.FormatInt(current, 10),
		})
}

// ListChangesAfter reads incremental change_events after cursor via ChangeEventRepo.
func (a *AuthStoreAdapter) ListChangesAfter(
	ctx context.Context,
	after int32,
	limit int32,
) ([]authsvc.ChangeEventRecord, *int32, int32, bool, error) {
	page, err := a.changes.ListPage(ctx, int64(after), int(limit))
	if err != nil {
		return nil, nil, 0, false, err
	}
	earliest64, err := a.changes.EarliestSeq(ctx)
	if err != nil {
		return nil, nil, 0, false, err
	}
	var earliest *int32
	if earliest64 != nil {
		v := int32(*earliest64)
		earliest = &v
	}
	items := make([]authsvc.ChangeEventRecord, 0, len(page.Items))
	for _, row := range page.Items {
		items = append(items, changeEventModelToRecord(row))
	}
	return items, earliest, int32(page.LatestSeq), page.HasMore, nil
}

// AppendChangeEvent persists a single change_events row via ChangeEventRepo.
func (a *AuthStoreAdapter) AppendChangeEvent(
	ctx context.Context,
	entity, action, entityID string,
	revision *int32,
	scope, patch map[string]string,
	_ string,
) (authsvc.ChangeEventRecord, error) {
	var rev64 *int64
	if revision != nil {
		v := int64(*revision)
		rev64 = &v
	}
	row, err := a.changes.Append(ctx, dal.OutboxEvent{
		Entity:   entity,
		Action:   action,
		EntityID: entityID,
		Scope:    scope,
		Revision: rev64,
		Patch:    patch,
	})
	if err != nil {
		return authsvc.ChangeEventRecord{}, err
	}
	return changeEventModelToRecord(row), nil
}

// ProbeHealth verifies SQLite ReaderDB liveness and aggregates live counters
// for GET /v1/health.
func (a *AuthStoreAdapter) ProbeHealth(ctx context.Context) authsvc.HealthProbe {
	var probeVal int
	if err := a.pair.ReaderDB.WithContext(ctx).Raw("SELECT 1").Scan(&probeVal).Error; err != nil || probeVal != 1 {
		return authsvc.HealthProbe{DBOK: false}
	}

	r := a.pair.ReaderQuery.Run
	activeRuns, _ := r.WithContext(ctx).
		Where(r.Status.In("queued", "running")).
		Count()

	c := a.pair.ReaderQuery.Connector
	connectedConnectors, _ := c.WithContext(ctx).
		Where(c.ConnectionState.Eq("connected")).
		Count()

	desktopOnline := a.onlineHosts != nil && len(a.onlineHosts.ListOnlineHosts()) > 0
	return authsvc.HealthProbe{
		DBOK:                true,
		ActiveRuns:          int32(activeRuns),
		ConnectorsConnected: int32(connectedConnectors),
		DesktopHostOnline:   desktopOnline,
	}
}

// LoadBootstrapEntities queries read-only control-plane summaries from SQLite
// for GET /v1/bootstrap.
func (a *AuthStoreAdapter) LoadBootstrapEntities(ctx context.Context) (authsvc.BootstrapEntities, error) {
	latestSeq, err := a.changes.LatestSeq(ctx)
	if err != nil {
		return authsvc.BootstrapEntities{}, err
	}
	ib := a.pair.ReaderQuery.InboxItem
	inboxPending, err := ib.WithContext(ctx).
		Where(ib.State.Eq("pending")).
		Count()
	if err != nil {
		return authsvc.BootstrapEntities{}, fmt.Errorf("count pending inbox items: %w", err)
	}

	folderRows, err := a.pair.ReaderQuery.BotFolder.WithContext(ctx).
		Order(a.pair.ReaderQuery.BotFolder.Position.Asc()).
		Find()
	if err != nil {
		return authsvc.BootstrapEntities{}, fmt.Errorf("list bootstrap bot_folders: %w", err)
	}
	folders := make([]*authmodel.BotFolderView, 0, len(folderRows))
	for _, f := range folderRows {
		folders = append(folders, &authmodel.BotFolderView{
			Id:        f.ID,
			Name:      f.Name,
			Position:  int32(f.Position),
			Revision:  int32(f.Revision),
			CreatedAt: f.CreatedAt,
			UpdatedAt: f.UpdatedAt,
		})
	}

	return authsvc.BootstrapEntities{
		LatestChangeSeq:   int32(latestSeq),
		Bots:              []*authmodel.BootstrapBotSummary{},
		BotFolders:        folders,
		Projects:          []*authmodel.BootstrapProjectSummary{},
		InboxPendingCount: int32(inboxPending),
		Harnesses:         []*authmodel.BootstrapHarnessSummary{},
	}, nil
}

func (a *AuthStoreAdapter) findLatestChangeEvent(
	ctx context.Context,
	entity, action, entityID string,
	afterSeq int64,
) (authsvc.ChangeEventRecord, bool) {
	ce := a.pair.ReaderQuery.ChangeEvent
	row, err := ce.WithContext(ctx).
		Where(ce.Entity.Eq(entity), ce.Action.Eq(action), ce.EntityID.Eq(entityID), ce.Seq.Gt(afterSeq)).
		Order(ce.Seq.Desc()).
		First()
	if err != nil || row == nil {
		return authsvc.ChangeEventRecord{}, false
	}
	return changeEventModelToRecord(row), true
}

func decodeSettingsRow(row *model.AppSetting) (*authsvc.AppSettingsSnapshot, error) {
	snap := authsvc.DefaultAppSettingsSnapshot()
	var payload persistedSettingsValue
	if err := sonic.UnmarshalString(row.ValueJSON, &payload); err != nil {
		return nil, fmt.Errorf("decode app_settings global value_json: %w", err)
	}
	if payload.ContinueThreadsAfterRestart != nil {
		snap.ContinueThreadsAfterRestart = *payload.ContinueThreadsAfterRestart
	}
	if payload.GhostSuggestionsEnabled != nil {
		snap.GhostSuggestionsEnabled = *payload.GhostSuggestionsEnabled
	}
	if payload.SuppressNotificationsWhileFocused != nil {
		snap.SuppressNotificationsWhileFocused = *payload.SuppressNotificationsWhileFocused
	}
	if payload.DefaultDeliveryMode != nil {
		snap.DefaultDeliveryMode = *payload.DefaultDeliveryMode
	}
	if payload.NoiseReductionMode != nil {
		snap.NoiseReductionMode = *payload.NoiseReductionMode
	}
	if payload.KeepAwake != nil {
		snap.KeepAwake = *payload.KeepAwake
	}
	if payload.QuitHold != nil {
		snap.QuitHold = *payload.QuitHold
	}
	if payload.StripAgentCoauthors != nil {
		snap.StripAgentCoauthors = *payload.StripAgentCoauthors
	}
	snap.FallbackModel = cloneStrPtr(payload.FallbackModel)
	if payload.DefaultPermissionMode != nil {
		snap.DefaultPermissionMode = *payload.DefaultPermissionMode
	}
	if payload.MaxGlobalRuns != nil {
		snap.MaxGlobalRuns = *payload.MaxGlobalRuns
	}
	if payload.MaxRunsPerBot != nil {
		snap.MaxRunsPerBot = *payload.MaxRunsPerBot
	}
	if payload.MaxBackgroundRuns != nil {
		snap.MaxBackgroundRuns = *payload.MaxBackgroundRuns
	}
	snap.Revision = int32(row.Revision)
	updatedAt := row.UpdatedAt
	snap.UpdatedAt = &updatedAt
	return snap, nil
}

func encodeSettingsSnapshot(snap *authsvc.AppSettingsSnapshot) (string, error) {
	payload := map[string]any{
		"continue_threads_after_restart":       snap.ContinueThreadsAfterRestart,
		"ghost_suggestions_enabled":            snap.GhostSuggestionsEnabled,
		"suppress_notifications_while_focused": snap.SuppressNotificationsWhileFocused,
		"default_delivery_mode":                snap.DefaultDeliveryMode,
		"noise_reduction_mode":                 snap.NoiseReductionMode,
		"keep_awake":                           snap.KeepAwake,
		"quit_hold":                            snap.QuitHold,
		"strip_agent_coauthors":                snap.StripAgentCoauthors,
		"fallback_model":                       snap.FallbackModel,
		"default_permission_mode":              snap.DefaultPermissionMode,
		"max_global_runs":                      snap.MaxGlobalRuns,
		"max_runs_per_bot":                     snap.MaxRunsPerBot,
		"max_background_runs":                  snap.MaxBackgroundRuns,
	}
	raw, err := sonic.MarshalString(payload)
	if err != nil {
		return "", fmt.Errorf("marshal app_settings value_json: %w", err)
	}
	return raw, nil
}

func mergeSettingsPatch(s *authsvc.AppSettingsSnapshot, patch authsvc.SettingsPatch, updatedAt string) {
	if patch.ContinueThreadsAfterRestart != nil {
		s.ContinueThreadsAfterRestart = *patch.ContinueThreadsAfterRestart
	}
	if patch.GhostSuggestionsEnabled != nil {
		s.GhostSuggestionsEnabled = *patch.GhostSuggestionsEnabled
	}
	if patch.SuppressNotificationsWhileFocused != nil {
		s.SuppressNotificationsWhileFocused = *patch.SuppressNotificationsWhileFocused
	}
	if patch.DefaultDeliveryMode != nil {
		s.DefaultDeliveryMode = *patch.DefaultDeliveryMode
	}
	if patch.NoiseReductionMode != nil {
		s.NoiseReductionMode = *patch.NoiseReductionMode
	}
	if patch.KeepAwake != nil {
		s.KeepAwake = *patch.KeepAwake
	}
	if patch.QuitHold != nil {
		s.QuitHold = *patch.QuitHold
	}
	if patch.StripAgentCoauthors != nil {
		s.StripAgentCoauthors = *patch.StripAgentCoauthors
	}
	if patch.HasFallbackModel {
		s.FallbackModel = cloneStrPtr(patch.FallbackModel)
	}
	if patch.DefaultPermissionMode != nil {
		s.DefaultPermissionMode = *patch.DefaultPermissionMode
	}
	if patch.MaxGlobalRuns != nil {
		s.MaxGlobalRuns = *patch.MaxGlobalRuns
	}
	if patch.MaxRunsPerBot != nil {
		s.MaxRunsPerBot = *patch.MaxRunsPerBot
	}
	if patch.MaxBackgroundRuns != nil {
		s.MaxBackgroundRuns = *patch.MaxBackgroundRuns
	}
	s.Revision++
	ts := updatedAt
	s.UpdatedAt = &ts
}

func deviceModelToRecord(row *model.PairedDevice) *authsvc.DeviceRecord {
	if row == nil {
		return nil
	}
	return &authsvc.DeviceRecord{
		ID:          row.ID,
		Name:        row.Name,
		Role:        row.Role,
		Scopes:      unmarshalScopesJSON(row.ScopesJSON),
		TokenHash:   row.TokenHash,
		TokenPrefix: row.TokenPrefix,
		Platform:    row.Platform,
		PublicKey:   cloneStrPtr(row.PublicKey),
		HostID:      cloneStrPtr(row.HostID),
		CreatedAt:   row.CreatedAt,
		LastSeenAt:  cloneStrPtr(row.LastSeenAt),
		RevokedAt:   cloneStrPtr(row.RevokedAt),
		LastIP:      cloneStrPtr(row.LastIP),
	}
}

func pairingModelToRecord(row *model.PairingSession) *authsvc.PairingSessionRecord {
	if row == nil {
		return nil
	}
	return &authsvc.PairingSessionRecord{
		ID:                 row.ID,
		CodeHash:           row.CodeHash,
		Role:               row.Role,
		Label:              cloneStrPtr(row.Label),
		Scopes:             unmarshalScopesJSON(row.ScopesJSON),
		TransportHint:      row.TransportHint,
		ExpiresAt:          row.ExpiresAt,
		ConsumedAt:         cloneStrPtr(row.ConsumedAt),
		ConsumedByDeviceID: cloneStrPtr(row.ConsumedByDeviceID),
		CreatedAt:          row.CreatedAt,
	}
}

func changeEventModelToRecord(row *model.ChangeEvent) authsvc.ChangeEventRecord {
	var rev *int32
	if row.Revision != nil {
		v := int32(*row.Revision)
		rev = &v
	}
	var patch map[string]string
	if row.PatchJSON != nil && *row.PatchJSON != "" {
		patch = parseJSONToStringMap(*row.PatchJSON)
	}
	return authsvc.ChangeEventRecord{
		Seq:       int32(row.Seq),
		Entity:    row.Entity,
		Action:    row.Action,
		EntityID:  row.EntityID,
		Scope:     parseJSONToStringMap(row.ScopeJSON),
		Revision:  rev,
		Patch:     patch,
		CreatedAt: row.CreatedAt,
	}
}

func parseJSONToStringMap(raw string) map[string]string {
	out := map[string]string{}
	if raw == "" || raw == "{}" {
		return out
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return out
	}
	for k, v := range decoded {
		switch tv := v.(type) {
		case nil:
			continue
		case string:
			out[k] = tv
		default:
			if b, mErr := json.Marshal(tv); mErr == nil {
				out[k] = string(b)
			}
		}
	}
	return out
}

func marshalScopesJSON(scopes []string) (string, error) {
	if len(scopes) == 0 {
		return "[]", nil
	}
	raw, err := sonic.MarshalString(scopes)
	if err != nil {
		return "", fmt.Errorf("marshal scopes json: %w", err)
	}
	return raw, nil
}

func unmarshalScopesJSON(raw string) []string {
	if raw == "" {
		return []string{}
	}
	var scopes []string
	if err := sonic.UnmarshalString(raw, &scopes); err != nil || scopes == nil {
		return []string{}
	}
	return scopes
}

func cloneStrPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
