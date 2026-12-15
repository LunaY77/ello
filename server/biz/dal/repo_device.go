package dal

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// DeviceFilter controls filtering when listing paired_devices.
type DeviceFilter struct {
	Role           string
	HostID         string
	IncludeRevoked bool
}

// PairedDeviceRepo provides typed persistence operations for paired_devices.
type PairedDeviceRepo struct {
	pair *DBPair
}

// NewPairedDeviceRepo constructs a PairedDeviceRepo backed by pair.
func NewPairedDeviceRepo(pair *DBPair) *PairedDeviceRepo {
	return &PairedDeviceRepo{pair: pair}
}

// Create inserts a new paired_devices row and atomically records a device
// creation event in change_events.
func (r *PairedDeviceRepo) Create(ctx context.Context, device *model.PairedDevice) error {
	if device == nil {
		return errno.InvalidRequest.WithMessage("paired device must not be nil")
	}
	if device.CreatedAt == "" {
		device.CreatedAt = r.pair.NowISO()
	}
	if device.ScopesJSON == "" {
		device.ScopesJSON = "[]"
	}
	return r.pair.WriteTx(ctx, func(tx *query.Query) ([]OutboxEvent, error) {
		if err := tx.PairedDevice.WithContext(ctx).Create(device); err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				return nil, errno.Conflict.WithMessage("paired device already exists").WithCause(err)
			}
			return nil, fmt.Errorf("create paired_device: %w", err)
		}
		return []OutboxEvent{deviceCreatedOutbox(device)}, nil
	})
}

// GetByID fetches a single paired_devices row by ID via ReaderDB.
func (r *PairedDeviceRepo) GetByID(ctx context.Context, id string) (*model.PairedDevice, error) {
	d := r.pair.ReaderQuery.PairedDevice
	row, err := d.WithContext(ctx).Where(d.ID.Eq(id)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("device %q not found", id)).WithCause(err)
		}
		return nil, fmt.Errorf("get paired_device %q: %w", id, err)
	}
	return row, nil
}

// List returns paired_devices matching filter ordered by created_at DESC, id DESC.
func (r *PairedDeviceRepo) List(ctx context.Context, filter DeviceFilter) ([]*model.PairedDevice, error) {
	d := r.pair.ReaderQuery.PairedDevice
	q := d.WithContext(ctx)
	if filter.Role != "" {
		q = q.Where(d.Role.Eq(filter.Role))
	}
	if filter.HostID != "" {
		q = q.Where(d.HostID.Eq(filter.HostID))
	}
	if !filter.IncludeRevoked {
		q = q.Where(d.RevokedAt.IsNull())
	}
	rows, err := q.Order(d.CreatedAt.Desc(), d.ID.Desc()).Find()
	if err != nil {
		return nil, fmt.Errorf("list paired_devices: %w", err)
	}
	return rows, nil
}

// Rename trims whitespace, rejects blank or control-character device names,
// updates the paired device's display name, and emits a device updated event.
func (r *PairedDeviceRepo) Rename(ctx context.Context, id, name string) (*model.PairedDevice, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return nil, errno.ValidationError.WithMessage("device name must not be empty")
	}
	if containsControlChar(trimmed) {
		return nil, errno.ValidationError.WithMessage("device name must not contain control characters")
	}
	var updated *model.PairedDevice
	err := r.pair.WriteTx(ctx, func(tx *query.Query) ([]OutboxEvent, error) {
		d := tx.PairedDevice
		res, updateErr := d.WithContext(ctx).Where(d.ID.Eq(id)).Update(d.Name, trimmed)
		if updateErr != nil {
			return nil, fmt.Errorf("rename paired_device %q: %w", id, updateErr)
		}
		if res.RowsAffected == 0 {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("device %q not found", id))
		}
		row, getErr := d.WithContext(ctx).Where(d.ID.Eq(id)).First()
		if getErr != nil {
			return nil, fmt.Errorf("reload paired_device %q: %w", id, getErr)
		}
		updated = row
		return []OutboxEvent{{
			Entity:   "device",
			Action:   ChangeActionUpdated,
			EntityID: id,
			Patch: map[string]any{
				"device_id": id,
				"name":      trimmed,
				"role":      row.Role,
			},
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// TouchLastSeen updates last_seen_at (and last_ip when non-nil) for an active device.
func (r *PairedDeviceRepo) TouchLastSeen(ctx context.Context, id, seenAt string, lastIP *string) error {
	if seenAt == "" {
		seenAt = r.pair.NowISO()
	}
	return r.pair.WriteTx(ctx, func(tx *query.Query) ([]OutboxEvent, error) {
		d := tx.PairedDevice
		updates := map[string]any{"last_seen_at": seenAt}
		if lastIP != nil {
			updates["last_ip"] = *lastIP
		}
		if _, err := d.WithContext(ctx).
			Where(d.ID.Eq(id), d.RevokedAt.IsNull()).
			Updates(updates); err != nil {
			return nil, fmt.Errorf("touch paired_device %q: %w", id, err)
		}
		return nil, nil
	})
}

// Revoke marks a paired device as revoked (idempotently) and emits a deleted
// change event (mapped to Global SSE device.revoked) carrying device_id, name,
// role, and revoked_at when transitioning from active to revoked.
func (r *PairedDeviceRepo) Revoke(ctx context.Context, id string) (*model.PairedDevice, error) {
	now := r.pair.NowISO()
	var revoked *model.PairedDevice
	err := r.pair.WriteTx(ctx, func(tx *query.Query) ([]OutboxEvent, error) {
		d := tx.PairedDevice
		row, getErr := d.WithContext(ctx).Where(d.ID.Eq(id)).First()
		if getErr != nil {
			if errors.Is(getErr, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("device %q not found", id)).WithCause(getErr)
			}
			return nil, fmt.Errorf("get paired_device %q for revoke: %w", id, getErr)
		}
		if row.RevokedAt != nil {
			revoked = row
			return nil, nil
		}
		if _, updErr := d.WithContext(ctx).
			Where(d.ID.Eq(id), d.RevokedAt.IsNull()).
			Update(d.RevokedAt, now); updErr != nil {
			return nil, fmt.Errorf("revoke paired_device %q: %w", id, updErr)
		}
		row.RevokedAt = &now
		revoked = row
		return []OutboxEvent{{
			Entity:   "device",
			Action:   ChangeActionDeleted,
			EntityID: id,
			Patch: map[string]any{
				"device_id":  id,
				"name":       row.Name,
				"role":       row.Role,
				"revoked_at": now,
			},
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	return revoked, nil
}

// PairingSessionRepo provides typed persistence and atomic single-use
// consumption operations for pairing_sessions.
type PairingSessionRepo struct {
	pair *DBPair
}

// NewPairingSessionRepo constructs a PairingSessionRepo backed by pair.
func NewPairingSessionRepo(pair *DBPair) *PairingSessionRepo {
	return &PairingSessionRepo{pair: pair}
}

// Create inserts a new pairing_sessions row inside WriteTx, normalizing
// expires_at to canonical UTC millisecond ISO-8601 format.
func (r *PairingSessionRepo) Create(ctx context.Context, session *model.PairingSession) error {
	if session == nil {
		return errno.InvalidRequest.WithMessage("pairing session must not be nil")
	}
	if session.ExpiresAt != "" {
		expiresAt, parseErr := ParseISO(session.ExpiresAt)
		if parseErr != nil {
			return errno.ValidationError.WithMessage("invalid pairing session expires_at timestamp").WithCause(parseErr)
		}
		session.ExpiresAt = FormatISO(expiresAt)
	}
	if session.CreatedAt == "" {
		session.CreatedAt = r.pair.NowISO()
	}
	if session.ScopesJSON == "" {
		session.ScopesJSON = "[]"
	}
	if session.TransportHint == "" {
		session.TransportHint = "direct"
	}
	return r.pair.WriteTx(ctx, func(tx *query.Query) ([]OutboxEvent, error) {
		if err := tx.PairingSession.WithContext(ctx).Create(session); err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				return nil, errno.Conflict.WithMessage("pairing code hash already exists").WithCause(err)
			}
			return nil, fmt.Errorf("create pairing_session: %w", err)
		}
		return nil, nil
	})
}

// GetByID fetches a pairing_sessions row by ID via ReaderDB.
func (r *PairingSessionRepo) GetByID(ctx context.Context, id string) (*model.PairingSession, error) {
	ps := r.pair.ReaderQuery.PairingSession
	row, err := ps.WithContext(ctx).Where(ps.ID.Eq(id)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("pairing session %q not found", id)).WithCause(err)
		}
		return nil, fmt.Errorf("get pairing_session %q: %w", id, err)
	}
	return row, nil
}

// GetByCodeHash fetches a pairing_sessions row by its SHA-256 code_hash via ReaderDB.
func (r *PairingSessionRepo) GetByCodeHash(ctx context.Context, codeHash string) (*model.PairingSession, error) {
	ps := r.pair.ReaderQuery.PairingSession
	row, err := ps.WithContext(ctx).Where(ps.CodeHash.Eq(codeHash)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.PairingCodeInvalid.WithCause(err)
		}
		return nil, fmt.Errorf("get pairing_session by code_hash: %w", err)
	}
	return row, nil
}

// Revoke marks an unconsumed pairing session as consumed (voided) immediately.
func (r *PairingSessionRepo) Revoke(ctx context.Context, id string) error {
	now := r.pair.NowISO()
	return r.pair.WriteTx(ctx, func(tx *query.Query) ([]OutboxEvent, error) {
		ps := tx.PairingSession
		row, err := ps.WithContext(ctx).Where(ps.ID.Eq(id)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("pairing session %q not found", id)).WithCause(err)
			}
			return nil, fmt.Errorf("get pairing_session %q for revoke: %w", id, err)
		}
		if row.ConsumedAt != nil {
			return nil, nil
		}
		if _, err := ps.WithContext(ctx).
			Where(ps.ID.Eq(id), ps.ConsumedAt.IsNull()).
			Update(ps.ConsumedAt, now); err != nil {
			return nil, fmt.Errorf("revoke pairing_session %q: %w", id, err)
		}
		return nil, nil
	})
}

// ConsumeAndCreateDevice atomically verifies that codeHash refers to an
// unconsumed, non-expired pairing session inside a BEGIN IMMEDIATE transaction,
// inserts device, marks the pairing session consumed, and writes a device
// creation event to change_events.
func (r *PairingSessionRepo) ConsumeAndCreateDevice(
	ctx context.Context,
	codeHash string,
	device *model.PairedDevice,
) (*model.PairingSession, *model.PairedDevice, error) {
	if device == nil {
		return nil, nil, errno.InvalidRequest.WithMessage("paired device must not be nil")
	}
	nowTime := r.pair.Now()
	nowISO := FormatISO(nowTime)
	var consumedSession *model.PairingSession

	err := r.pair.WriteTx(ctx, func(tx *query.Query) ([]OutboxEvent, error) {
		sessRow, consumeErr := consumePairingTx(ctx, tx, codeHash, nowTime, nowISO, device)
		if consumeErr != nil {
			return nil, consumeErr
		}
		consumedSession = sessRow
		return []OutboxEvent{deviceCreatedOutbox(device)}, nil
	})
	if err != nil {
		return nil, nil, err
	}
	return consumedSession, device, nil
}

func consumePairingTx(
	ctx context.Context,
	tx *query.Query,
	codeHash string,
	nowTime time.Time,
	nowISO string,
	device *model.PairedDevice,
) (*model.PairingSession, error) {
	ps := tx.PairingSession
	sessRow, getErr := ps.WithContext(ctx).Where(ps.CodeHash.Eq(codeHash)).First()
	if getErr != nil {
		if errors.Is(getErr, gorm.ErrRecordNotFound) {
			return nil, errno.PairingCodeInvalid.WithCause(getErr)
		}
		return nil, fmt.Errorf("lookup pairing_session: %w", getErr)
	}
	if sessRow.ConsumedAt != nil {
		return nil, errno.PairingCodeInvalid
	}
	expiresAt, parseErr := ParseISO(sessRow.ExpiresAt)
	if parseErr != nil || !expiresAt.After(nowTime) {
		return nil, errno.PairingCodeInvalid
	}

	applyPairedDeviceDefaults(device, sessRow, nowISO)
	if err := tx.PairedDevice.WithContext(ctx).Create(device); err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return nil, errno.Conflict.WithMessage("paired device already exists").WithCause(err)
		}
		return nil, fmt.Errorf("insert paired_device during pairing: %w", err)
	}

	// Conditional single-use guard inside BEGIN IMMEDIATE ensures a pairing
	// code can never be exchanged twice.
	res, updErr := ps.WithContext(ctx).
		Where(ps.ID.Eq(sessRow.ID), ps.ConsumedAt.IsNull()).
		Updates(map[string]any{
			"consumed_at":           nowISO,
			"consumed_by_device_id": device.ID,
		})
	if updErr != nil {
		return nil, fmt.Errorf("consume pairing_session %q: %w", sessRow.ID, updErr)
	}
	if res.RowsAffected != 1 {
		return nil, errno.PairingCodeInvalid
	}

	sessRow.ConsumedAt = &nowISO
	deviceID := device.ID
	sessRow.ConsumedByDeviceID = &deviceID
	return sessRow, nil
}

func containsControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func applyPairedDeviceDefaults(device *model.PairedDevice, sessRow *model.PairingSession, now string) {
	if device.Role == "" {
		device.Role = sessRow.Role
	}
	if device.ScopesJSON == "" {
		device.ScopesJSON = sessRow.ScopesJSON
	}
	if device.CreatedAt == "" {
		device.CreatedAt = now
	}
	if device.LastSeenAt == nil {
		lastSeen := now
		device.LastSeenAt = &lastSeen
	}
}

func deviceCreatedOutbox(device *model.PairedDevice) OutboxEvent {
	return OutboxEvent{
		Entity:   "device",
		Action:   ChangeActionCreated,
		EntityID: device.ID,
		Patch: map[string]any{
			"device_id": device.ID,
			"name":      device.Name,
			"role":      device.Role,
			"platform":  device.Platform,
			"host_id":   device.HostID,
		},
	}
}
