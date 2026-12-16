package dal

import (
	"context"
	"errors"
	"fmt"
	"strings"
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

// Revoke marks a paired device as revoked idempotently and emits exactly one
// deleted change event on the active -> revoked transition.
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
		res, updErr := d.WithContext(ctx).
			Where(d.ID.Eq(id), d.RevokedAt.IsNull()).
			Update(d.RevokedAt, now)
		if updErr != nil {
			return nil, fmt.Errorf("revoke paired_device %q: %w", id, updErr)
		}
		if res.RowsAffected == 0 {
			reloaded, reloadErr := d.WithContext(ctx).Where(d.ID.Eq(id)).First()
			if reloadErr != nil {
				return nil, fmt.Errorf("reload paired_device %q after concurrent revoke: %w", id, reloadErr)
			}
			revoked = reloaded
			return nil, nil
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

func containsControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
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
