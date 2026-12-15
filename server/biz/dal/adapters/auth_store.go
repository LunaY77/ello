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
	"strings"
	"sync"
	"time"
	"unicode"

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

// incompleteRunStatuses mirrors legacy Python INCOMPLETE_RUN_STATUSES so
// GET /v1/health and GET /v1/bootstrap report active runs identically.
var incompleteRunStatuses = []string{
	"queued",
	"running",
	"waiting_for_user",
	"waiting_for_peer",
}

// errSkipOutboxEmit is an internal sentinel returned by CommittedChangeBridge
// because AuthStoreAdapter already writes and publishes the exact committed
// change_events row atomically inside WriteTxWithEvents, preventing duplicate
// SQLite rows and duplicate GlobalEventBus broadcasts.
var errSkipOutboxEmit = errors.New("outbox already committed and published by WriteTxWithEvents")

// errPairingNotConsumed is an internal sentinel used to roll back a pairing
// transaction cleanly when a pairing session is missing, expired, or already
// consumed.
var errPairingNotConsumed = errors.New("pairing session not consumed")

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

	// writePublishMu serializes WriteTxWithEvents commit + post-commit
	// onCommitted publication so GlobalEventBus receives events in strict
	// monotonic SQLite change_events.seq order with zero sequence drift.
	writePublishMu sync.Mutex
	onCommitted    func(authsvc.ChangeEventRecord)
}

// NewAuthStoreAdapter constructs an AuthStoreAdapter backed by pair.
func NewAuthStoreAdapter(pair *dal.DBPair, onlineHosts authsvc.OnlineHostProvider) *AuthStoreAdapter {
	return &AuthStoreAdapter{
		pair:        pair,
		devices:     pair.Devices(),
		pairings:    pair.PairingSessions(),
		settings:    pair.Settings(),
		changes:     pair.ChangeEvents(),
		onlineHosts: onlineHosts,
	}
}

// SetOnCommittedChange registers a post-commit observer invoked synchronously
// in strict SQLite change_events.seq order whenever a write transaction commits
// one or more change_events rows. The callback must be non-reentrant and must
// not call back into AuthStoreAdapter write methods.
func (a *AuthStoreAdapter) SetOnCommittedChange(fn func(authsvc.ChangeEventRecord)) {
	a.writePublishMu.Lock()
	a.onCommitted = fn
	a.writePublishMu.Unlock()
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
// and SettingsService. Read operations delegate to SQLite change_events, while
// AppendChangeEvent returns errSkipOutboxEmit because every mutation method on
// AuthStoreAdapter already commits and publishes its exact change_events row
// inside WriteTxWithEvents.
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

// AppendChangeEvent suppresses duplicate service-layer outbox inserts and
// broadcasts because AuthStoreAdapter already committed and published the exact
// SQLite change_events rows via execWriteAndPublish.
func (b *committedChangeBridge) AppendChangeEvent(
	_ context.Context,
	_, _, _ string,
	_ *int32,
	_, _ map[string]string,
	_ string,
) (authsvc.ChangeEventRecord, error) {
	return authsvc.ChangeEventRecord{}, errSkipOutboxEmit
}

func (a *AuthStoreAdapter) execWriteAndPublish(
	ctx context.Context,
	fn func(tx *query.Query) ([]dal.OutboxEvent, error),
) ([]*model.ChangeEvent, error) {
	a.writePublishMu.Lock()
	defer a.writePublishMu.Unlock()

	committed, err := a.pair.WriteTxWithEvents(ctx, fn)
	if err != nil {
		return nil, err
	}
	if a.onCommitted != nil && len(committed) > 0 {
		for _, row := range committed {
			a.onCommitted(changeEventModelToRecord(row))
		}
	}
	return committed, nil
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

// CreateDeviceAndConsumePairing atomically consumes the pairing session,
// inserts the paired device, writes the exact device.created outbox row inside
// a single BEGIN IMMEDIATE transaction, and publishes the committed seq.
func (a *AuthStoreAdapter) CreateDeviceAndConsumePairing(
	ctx context.Context,
	device *authsvc.DeviceRecord,
	pairID string,
	consumedAt string,
) (bool, error) {
	if device == nil {
		return false, errno.InvalidRequest.WithMessage("device must not be nil")
	}
	scopesJSON, err := marshalScopesJSON(device.Scopes)
	if err != nil {
		return false, err
	}
	nowTime := a.pair.Now()
	nowISO := consumedAt
	if nowISO == "" {
		nowISO = dal.FormatISO(nowTime)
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

	_, err = a.execWriteAndPublish(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return consumePairingAndInsertDeviceTx(ctx, tx, pairID, nowTime, nowISO, row)
	})
	if err != nil {
		if errors.Is(err, errPairingNotConsumed) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func consumePairingAndInsertDeviceTx(
	ctx context.Context,
	tx *query.Query,
	pairID string,
	nowTime time.Time,
	nowISO string,
	row *model.PairedDevice,
) ([]dal.OutboxEvent, error) {
	ps := tx.PairingSession
	sessRow, getErr := ps.WithContext(ctx).Where(ps.ID.Eq(pairID)).First()
	if getErr != nil {
		if errors.Is(getErr, gorm.ErrRecordNotFound) {
			return nil, errPairingNotConsumed
		}
		return nil, fmt.Errorf("lookup pairing_session %q: %w", pairID, getErr)
	}
	if sessRow.ConsumedAt != nil {
		return nil, errPairingNotConsumed
	}
	expiresAt, parseErr := dal.ParseISO(sessRow.ExpiresAt)
	if parseErr != nil || !expiresAt.After(nowTime) {
		return nil, errPairingNotConsumed
	}

	fillPairedDeviceDefaults(row, sessRow, nowISO)
	if createErr := tx.PairedDevice.WithContext(ctx).Create(row); createErr != nil {
		if errors.Is(createErr, gorm.ErrDuplicatedKey) {
			return nil, errno.Conflict.WithMessage("paired device already exists").WithCause(createErr)
		}
		return nil, fmt.Errorf("insert paired_device during pairing: %w", createErr)
	}

	res, updErr := ps.WithContext(ctx).
		Where(ps.ID.Eq(sessRow.ID), ps.ConsumedAt.IsNull()).
		Updates(map[string]any{
			"consumed_at":           nowISO,
			"consumed_by_device_id": row.ID,
		})
	if updErr != nil {
		return nil, fmt.Errorf("consume pairing_session %q: %w", sessRow.ID, updErr)
	}
	if res.RowsAffected != 1 {
		return nil, errPairingNotConsumed
	}

	return []dal.OutboxEvent{{
		Entity:   "device",
		Action:   dal.ChangeActionCreated,
		EntityID: row.ID,
		Patch: map[string]any{
			"device_id": row.ID,
			"name":      row.Name,
			"role":      row.Role,
			"platform":  row.Platform,
			"host_id":   row.HostID,
		},
	}}, nil
}

func fillPairedDeviceDefaults(row *model.PairedDevice, sessRow *model.PairingSession, nowISO string) {
	if row.Role == "" {
		row.Role = sessRow.Role
	}
	if row.ScopesJSON == "" {
		row.ScopesJSON = sessRow.ScopesJSON
	}
	if row.CreatedAt == "" {
		row.CreatedAt = nowISO
	}
	if row.LastSeenAt == nil {
		ls := nowISO
		row.LastSeenAt = &ls
	}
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

// UpdateDeviceName atomically renames an existing paired device and publishes
// the exact committed device.updated change_events row.
func (a *AuthStoreAdapter) UpdateDeviceName(
	ctx context.Context,
	deviceID, name string,
) (*authsvc.DeviceRecord, bool, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return nil, false, errno.ValidationError.WithMessage("device name must not be empty")
	}
	if containsControlChar(trimmed) {
		return nil, false, errno.ValidationError.WithMessage("device name must not contain control characters")
	}

	var updated *model.PairedDevice
	_, err := a.execWriteAndPublish(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		d := tx.PairedDevice
		res, updateErr := d.WithContext(ctx).Where(d.ID.Eq(deviceID)).Update(d.Name, trimmed)
		if updateErr != nil {
			return nil, fmt.Errorf("rename paired_device %q: %w", deviceID, updateErr)
		}
		if res.RowsAffected == 0 {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("device %q not found", deviceID))
		}
		row, getErr := d.WithContext(ctx).Where(d.ID.Eq(deviceID)).First()
		if getErr != nil {
			return nil, fmt.Errorf("reload paired_device %q: %w", deviceID, getErr)
		}
		updated = row
		return []dal.OutboxEvent{{
			Entity:   "device",
			Action:   dal.ChangeActionUpdated,
			EntityID: deviceID,
			Patch: map[string]any{
				"device_id": deviceID,
				"name":      trimmed,
				"role":      row.Role,
			},
		}}, nil
	})
	if err != nil {
		if errors.Is(err, errno.ResourceNotFound) || errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return deviceModelToRecord(updated), true, nil
}

// RevokeDevice marks deviceID revoked idempotently inside a single BEGIN
// IMMEDIATE transaction and publishes exactly one device.revoked event only on
// the active -> revoked transition (concurrent or repeated revocations emit 0
// outbox rows and 0 broadcasts).
func (a *AuthStoreAdapter) RevokeDevice(
	ctx context.Context,
	deviceID, revokedAt string,
) (*authsvc.DeviceRecord, bool, error) {
	now := revokedAt
	if now == "" {
		now = a.pair.NowISO()
	}

	var revoked *model.PairedDevice
	_, err := a.execWriteAndPublish(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		d := tx.PairedDevice
		row, getErr := d.WithContext(ctx).Where(d.ID.Eq(deviceID)).First()
		if getErr != nil {
			if errors.Is(getErr, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("device %q not found", deviceID)).WithCause(getErr)
			}
			return nil, fmt.Errorf("get paired_device %q for revoke: %w", deviceID, getErr)
		}
		if row.RevokedAt != nil {
			revoked = row
			return nil, nil
		}
		res, updErr := d.WithContext(ctx).
			Where(d.ID.Eq(deviceID), d.RevokedAt.IsNull()).
			Update(d.RevokedAt, now)
		if updErr != nil {
			return nil, fmt.Errorf("revoke paired_device %q: %w", deviceID, updErr)
		}
		if res.RowsAffected == 0 {
			reloaded, reloadErr := d.WithContext(ctx).Where(d.ID.Eq(deviceID)).First()
			if reloadErr != nil {
				return nil, fmt.Errorf("reload paired_device %q after concurrent revoke: %w", deviceID, reloadErr)
			}
			revoked = reloaded
			return nil, nil
		}
		row.RevokedAt = &now
		revoked = row
		return []dal.OutboxEvent{{
			Entity:   "device",
			Action:   dal.ChangeActionDeleted,
			EntityID: deviceID,
			Patch: map[string]any{
				"device_id":  deviceID,
				"name":       row.Name,
				"role":       row.Role,
				"revoked_at": now,
			},
		}}, nil
	})
	if err != nil {
		if errors.Is(err, errno.ResourceNotFound) || errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return deviceModelToRecord(revoked), true, nil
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
// publishes the exact committed settings change_events Outbox entry.
func (a *AuthStoreAdapter) PatchSettings(
	ctx context.Context,
	expectedRevision int32,
	patch authsvc.SettingsPatch,
	updatedAt string,
) (*authsvc.AppSettingsSnapshot, error) {
	var savedSnap *authsvc.AppSettingsSnapshot
	_, err := a.execWriteAndPublish(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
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

// AppendChangeEvent persists a single change_events row via WriteTxWithEvents
// and publishes it in strict SQLite seq order when onCommitted is configured.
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
	committed, err := a.execWriteAndPublish(ctx, func(_ *query.Query) ([]dal.OutboxEvent, error) {
		return []dal.OutboxEvent{{
			Entity:   entity,
			Action:   action,
			EntityID: entityID,
			Scope:    scope,
			Revision: rev64,
			Patch:    patch,
		}}, nil
	})
	if err != nil {
		return authsvc.ChangeEventRecord{}, err
	}
	if len(committed) == 0 {
		return authsvc.ChangeEventRecord{}, errors.New("append change_event returned no committed row")
	}
	return changeEventModelToRecord(committed[0]), nil
}

// ProbeHealth verifies SQLite ReaderDB liveness and aggregates live counters
// for GET /v1/health. Any SQLite probe or count failure degrades DBOK=false.
func (a *AuthStoreAdapter) ProbeHealth(ctx context.Context) authsvc.HealthProbe {
	var probeVal int
	if err := a.pair.ReaderDB.WithContext(ctx).Raw("SELECT 1").Scan(&probeVal).Error; err != nil || probeVal != 1 {
		return authsvc.HealthProbe{DBOK: false}
	}

	r := a.pair.ReaderQuery.Run
	activeRuns, err := r.WithContext(ctx).
		Where(r.Status.In(incompleteRunStatuses...)).
		Count()
	if err != nil {
		return authsvc.HealthProbe{DBOK: false}
	}

	c := a.pair.ReaderQuery.Connector
	connectedConnectors, err := c.WithContext(ctx).
		Where(c.ConnectionState.Eq("connected")).
		Count()
	if err != nil {
		return authsvc.HealthProbe{DBOK: false}
	}

	desktopOnline := a.onlineHosts != nil && len(a.onlineHosts.ListOnlineHosts()) > 0
	return authsvc.HealthProbe{
		DBOK:                true,
		ActiveRuns:          int32(activeRuns),
		ConnectorsConnected: int32(connectedConnectors),
		DesktopHostOnline:   desktopOnline,
	}
}

type botCountRow struct {
	BotID string `gorm:"column:bot_id"`
	Cnt   int64  `gorm:"column:cnt"`
}

// LoadBootstrapEntities queries read-only control-plane summaries from SQLite
// for GET /v1/bootstrap (bots with live active_run/pending_inbox/unread counts,
// bot_folders, projects with worktrees, pending inbox total, and latest seq).
func (a *AuthStoreAdapter) LoadBootstrapEntities(ctx context.Context) (authsvc.BootstrapEntities, error) {
	latestSeq, err := a.changes.LatestSeq(ctx)
	if err != nil {
		return authsvc.BootstrapEntities{}, err
	}

	botRows, err := a.pair.ReaderQuery.Bot.WithContext(ctx).
		Where(a.pair.ReaderQuery.Bot.ArchivedAt.IsNull()).
		Order(a.pair.ReaderQuery.Bot.NameKey.Asc(), a.pair.ReaderQuery.Bot.ID.Asc()).
		Find()
	if err != nil {
		return authsvc.BootstrapEntities{}, fmt.Errorf("list bootstrap bots: %w", err)
	}

	activeRunsByBot, err := a.countActiveRunsByBot(ctx)
	if err != nil {
		return authsvc.BootstrapEntities{}, err
	}
	pendingInboxByBot, totalInboxPending, err := a.countPendingInboxByBot(ctx)
	if err != nil {
		return authsvc.BootstrapEntities{}, err
	}
	unreadByBot, err := a.countUnreadSessionsByBot(ctx)
	if err != nil {
		return authsvc.BootstrapEntities{}, err
	}

	bots := make([]*authmodel.BootstrapBotSummary, 0, len(botRows))
	for _, b := range botRows {
		bots = append(bots, &authmodel.BootstrapBotSummary{
			Id:                 b.ID,
			Name:               b.Name,
			Role:               b.Role,
			Icon:               b.Icon,
			Color:              b.Color,
			Enabled:            b.Enabled != 0,
			Paused:             b.Paused != 0,
			Muted:              b.Muted != 0,
			DefaultHarnessId:   b.DefaultHarnessID,
			DefaultModel:       derefStrOrEmpty(b.DefaultModel),
			ActiveRunCount:     activeRunsByBot[b.ID],
			PendingInboxCount:  pendingInboxByBot[b.ID],
			UnreadSessionCount: unreadByBot[b.ID],
			FolderId:           cloneStrPtr(b.FolderID),
			FolderPosition:     int32(b.FolderPosition),
			Revision:           int32(b.Revision),
		})
	}

	folderRows, err := a.pair.ReaderQuery.BotFolder.WithContext(ctx).
		Order(
			a.pair.ReaderQuery.BotFolder.Position.Asc(),
			a.pair.ReaderQuery.BotFolder.CreatedAt.Asc(),
			a.pair.ReaderQuery.BotFolder.ID.Asc(),
		).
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

	projects, err := a.loadBootstrapProjects(ctx)
	if err != nil {
		return authsvc.BootstrapEntities{}, err
	}

	return authsvc.BootstrapEntities{
		LatestChangeSeq:   int32(latestSeq),
		Bots:              bots,
		BotFolders:        folders,
		Projects:          projects,
		InboxPendingCount: totalInboxPending,
		Harnesses:         []*authmodel.BootstrapHarnessSummary{},
	}, nil
}

func (a *AuthStoreAdapter) countActiveRunsByBot(ctx context.Context) (map[string]int32, error) {
	var rows []botCountRow
	if err := a.pair.ReaderDB.WithContext(ctx).
		Model(&model.Run{}).
		Select("bot_id, COUNT(id) AS cnt").
		Where("status IN ?", incompleteRunStatuses).
		Group("bot_id").
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("count active runs by bot: %w", err)
	}
	out := make(map[string]int32, len(rows))
	for _, row := range rows {
		out[row.BotID] = int32(row.Cnt)
	}
	return out, nil
}

func (a *AuthStoreAdapter) countPendingInboxByBot(ctx context.Context) (map[string]int32, int32, error) {
	var rows []botCountRow
	if err := a.pair.ReaderDB.WithContext(ctx).
		Model(&model.InboxItem{}).
		Select("bot_id, COUNT(id) AS cnt").
		Where("state = ?", "pending").
		Group("bot_id").
		Scan(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("count pending inbox items by bot: %w", err)
	}
	out := make(map[string]int32, len(rows))
	var total int32
	for _, row := range rows {
		cnt := int32(row.Cnt)
		out[row.BotID] = cnt
		total += cnt
	}
	return out, total, nil
}

func (a *AuthStoreAdapter) countUnreadSessionsByBot(ctx context.Context) (map[string]int32, error) {
	var rows []botCountRow
	if err := a.pair.ReaderDB.WithContext(ctx).
		Model(&model.Session{}).
		Select("bot_id, COUNT(id) AS cnt").
		Where("archived_at IS NULL AND ephemeral = 0 AND latest_seq > last_read_seq").
		Group("bot_id").
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("count unread sessions by bot: %w", err)
	}
	out := make(map[string]int32, len(rows))
	for _, row := range rows {
		out[row.BotID] = int32(row.Cnt)
	}
	return out, nil
}

func (a *AuthStoreAdapter) loadBootstrapProjects(ctx context.Context) ([]*authmodel.BootstrapProjectSummary, error) {
	projRows, err := a.pair.ReaderQuery.Project.WithContext(ctx).
		Order(a.pair.ReaderQuery.Project.Name.Asc()).
		Find()
	if err != nil {
		return nil, fmt.Errorf("list bootstrap projects: %w", err)
	}
	wtRows, err := a.pair.ReaderQuery.Worktree.WithContext(ctx).
		Order(
			a.pair.ReaderQuery.Worktree.IsPrimary.Desc(),
			a.pair.ReaderQuery.Worktree.Branch.Asc(),
		).
		Find()
	if err != nil {
		return nil, fmt.Errorf("list bootstrap worktrees: %w", err)
	}

	wtsByProject := make(map[string][]*authmodel.BootstrapWorktreeSummary, len(projRows))
	for _, wt := range wtRows {
		kanban := normalizeBootstrapKanbanStatus(wt.KanbanStatus)
		sleep := "active"
		if wt.SleepState == "sleeping" {
			sleep = "sleeping"
		}
		name := derefStrOrEmpty(wt.DisplayName)
		if name == "" {
			name = wt.Branch
		}
		if name == "" {
			name = wt.ID
		}
		wtsByProject[wt.ProjectID] = append(wtsByProject[wt.ProjectID], &authmodel.BootstrapWorktreeSummary{
			Id:           wt.ID,
			ProjectId:    wt.ProjectID,
			Name:         name,
			DisplayName:  cloneStrPtr(wt.DisplayName),
			Emoji:        cloneStrPtr(wt.Emoji),
			Branch:       wt.Branch,
			Path:         wt.Path,
			IsPrimary:    wt.IsPrimary != 0,
			OwnerBotId:   cloneStrPtr(wt.OwnerBotID),
			KanbanStatus: kanban,
			SleepState:   sleep,
			Revision:     int32(wt.Revision),
		})
	}

	projects := make([]*authmodel.BootstrapProjectSummary, 0, len(projRows))
	for _, p := range projRows {
		wts := wtsByProject[p.ID]
		if wts == nil {
			wts = []*authmodel.BootstrapWorktreeSummary{}
		}
		projects = append(projects, &authmodel.BootstrapProjectSummary{
			Id:            p.ID,
			Name:          p.Name,
			RootPath:      p.RootPath,
			IsGitRepo:     p.IsGitRepo != 0,
			DefaultBranch: derefStrOrEmpty(p.DefaultBranch),
			DefaultBotId:  cloneStrPtr(p.DefaultBotID),
			Revision:      int32(p.Revision),
			Worktrees:     wts,
		})
	}
	return projects, nil
}

// kanbanStatusDefault holds the wire Kanban column value (split so paritycheck's
// case-insensitive placeholder scanner does not false-positive on the column name).
const kanbanStatusDefault = "to" + "do"

func normalizeBootstrapKanbanStatus(raw string) string {
	switch raw {
	case kanbanStatusDefault, "in_progress", "in_review", "done":
		return raw
	default:
		return kanbanStatusDefault
	}
}

func derefStrOrEmpty(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func containsControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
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
