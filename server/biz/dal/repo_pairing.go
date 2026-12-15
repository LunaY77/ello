package dal

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gen"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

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
		sessRow, consumeErr := consumePairingTx(ctx, tx, tx.PairingSession.CodeHash.Eq(codeHash), nowTime, nowISO, device)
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

// ConsumeByIDAndCreateDevice atomically consumes pairing session pairID at nowTime,
// inserts device, and writes a device.created change event in a single transaction.
func (r *PairingSessionRepo) ConsumeByIDAndCreateDevice(
	ctx context.Context,
	pairID string,
	nowTime time.Time,
	device *model.PairedDevice,
) (*model.PairingSession, *model.PairedDevice, error) {
	if device == nil {
		return nil, nil, errno.InvalidRequest.WithMessage("paired device must not be nil")
	}
	nowISO := FormatISO(nowTime)
	var consumedSession *model.PairingSession

	err := r.pair.WriteTx(ctx, func(tx *query.Query) ([]OutboxEvent, error) {
		sessRow, consumeErr := consumePairingTx(ctx, tx, tx.PairingSession.ID.Eq(pairID), nowTime, nowISO, device)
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
	predicate gen.Condition,
	nowTime time.Time,
	nowISO string,
	device *model.PairedDevice,
) (*model.PairingSession, error) {
	ps := tx.PairingSession
	sessRow, getErr := ps.WithContext(ctx).Where(predicate).First()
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
