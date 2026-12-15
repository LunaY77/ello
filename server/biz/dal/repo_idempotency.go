package dal

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// DefaultIdempotencyTTL is the default retention window (24h) for stored
// Idempotency-Key responses.
const DefaultIdempotencyTTL = 24 * time.Hour

// IdempotencyKeyRepo provides typed lookup, conflict detection, atomic
// reservation, and expiry cleanup for idempotency_keys.
type IdempotencyKeyRepo struct {
	pair *DBPair
}

// NewIdempotencyKeyRepo constructs an IdempotencyKeyRepo backed by pair.
func NewIdempotencyKeyRepo(pair *DBPair) *IdempotencyKeyRepo {
	return &IdempotencyKeyRepo{pair: pair}
}

// Lookup returns a non-expired idempotency_keys row matching idemKey, or nil
// when absent or expired. If an active entry exists with a different method,
// route, or requestHash, Lookup returns errno.IdempotencyConflict.
func (r *IdempotencyKeyRepo) Lookup(
	ctx context.Context,
	idemKey, method, route, requestHash string,
) (*model.IdempotencyKey, error) {
	now := r.pair.NowISO()
	ik := r.pair.ReaderQuery.IdempotencyKey
	row, err := ik.WithContext(ctx).Where(ik.IdemKey.Eq(idemKey)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("lookup idempotency_key %q: %w", idemKey, err)
	}
	if row.ExpiresAt <= now {
		return nil, nil
	}
	if row.Method != method || row.Route != route || row.RequestHash != requestHash {
		return nil, errno.IdempotencyConflict.WithDetails(map[string]string{"idem_key": idemKey})
	}
	return row, nil
}

// Save stores a response snapshot under entry.IdemKey inside WriteTx. If an
// active entry exists with identical request parameters it is returned as-is;
// conflicting parameters return errno.IdempotencyConflict; expired entries are
// overwritten in place.
func (r *IdempotencyKeyRepo) Save(
	ctx context.Context,
	entry *model.IdempotencyKey,
	ttl time.Duration,
) (*model.IdempotencyKey, error) {
	if entry == nil || entry.IdemKey == "" {
		return nil, errno.InvalidRequest.WithMessage("idempotency key entry must not be empty")
	}
	if ttl <= 0 {
		ttl = DefaultIdempotencyTTL
	}
	nowTime := r.pair.Now()
	nowISO := FormatISO(nowTime)
	expiresISO := FormatISO(nowTime.Add(ttl))

	var result *model.IdempotencyKey
	err := r.pair.WriteTx(ctx, func(tx *query.Query) ([]OutboxEvent, error) {
		saved, saveErr := saveIdempotencyTx(ctx, tx, entry, nowISO, expiresISO)
		if saveErr != nil {
			return nil, saveErr
		}
		result = saved
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func saveIdempotencyTx(
	ctx context.Context,
	tx *query.Query,
	entry *model.IdempotencyKey,
	nowISO, expiresISO string,
) (*model.IdempotencyKey, error) {
	ik := tx.IdempotencyKey
	existing, getErr := ik.WithContext(ctx).Where(ik.IdemKey.Eq(entry.IdemKey)).First()
	if getErr != nil && !errors.Is(getErr, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("load idempotency_key %q: %w", entry.IdemKey, getErr)
	}
	if existing != nil {
		return reuseOrRefreshIdempotency(ctx, tx, existing, entry, nowISO, expiresISO)
	}

	created := *entry
	created.CreatedAt = nowISO
	created.ExpiresAt = expiresISO
	if createErr := ik.WithContext(ctx).Create(&created); createErr != nil {
		if errors.Is(createErr, gorm.ErrDuplicatedKey) {
			return nil, errno.IdempotencyConflict.WithCause(createErr)
		}
		return nil, fmt.Errorf("insert idempotency_key %q: %w", entry.IdemKey, createErr)
	}
	return &created, nil
}

func reuseOrRefreshIdempotency(
	ctx context.Context,
	tx *query.Query,
	existing, entry *model.IdempotencyKey,
	nowISO, expiresISO string,
) (*model.IdempotencyKey, error) {
	if existing.ExpiresAt > nowISO {
		if existing.Method != entry.Method || existing.Route != entry.Route || existing.RequestHash != entry.RequestHash {
			return nil, errno.IdempotencyConflict.WithDetails(map[string]string{"idem_key": entry.IdemKey})
		}
		return existing, nil
	}
	ik := tx.IdempotencyKey
	if _, updErr := ik.WithContext(ctx).Where(ik.IdemKey.Eq(entry.IdemKey)).Updates(map[string]any{
		"method":        entry.Method,
		"route":         entry.Route,
		"request_hash":  entry.RequestHash,
		"status_code":   entry.StatusCode,
		"response_json": entry.ResponseJSON,
		"created_at":    nowISO,
		"expires_at":    expiresISO,
	}); updErr != nil {
		return nil, fmt.Errorf("refresh expired idempotency_key %q: %w", entry.IdemKey, updErr)
	}
	refreshed := *entry
	refreshed.CreatedAt = nowISO
	refreshed.ExpiresAt = expiresISO
	return &refreshed, nil
}

// TryReserve atomically claims entry.IdemKey after removing any expired entry
// with the same key. Returns true when this caller won the reservation and
// false if an active entry already exists.
func (r *IdempotencyKeyRepo) TryReserve(
	ctx context.Context,
	entry *model.IdempotencyKey,
	ttl time.Duration,
) (bool, error) {
	if entry == nil || entry.IdemKey == "" {
		return false, errno.InvalidRequest.WithMessage("idempotency key entry must not be empty")
	}
	if ttl <= 0 {
		ttl = DefaultIdempotencyTTL
	}
	nowTime := r.pair.Now()
	nowISO := FormatISO(nowTime)
	expiresISO := FormatISO(nowTime.Add(ttl))

	reserved := false
	err := r.pair.WriteTx(ctx, func(tx *query.Query) ([]OutboxEvent, error) {
		ik := tx.IdempotencyKey
		if _, delErr := ik.WithContext(ctx).
			Where(ik.IdemKey.Eq(entry.IdemKey), ik.ExpiresAt.Lte(nowISO)).
			Delete(); delErr != nil {
			return nil, fmt.Errorf("evict expired idempotency_key %q: %w", entry.IdemKey, delErr)
		}
		row := *entry
		row.CreatedAt = nowISO
		row.ExpiresAt = expiresISO
		if row.ResponseJSON == "" {
			row.ResponseJSON = "{}"
		}
		res := tx.UnderlyingDB().WithContext(ctx).
			Clauses(clause.OnConflict{DoNothing: true}).
			Create(&row)
		if res.Error != nil {
			return nil, fmt.Errorf("reserve idempotency_key %q: %w", entry.IdemKey, res.Error)
		}
		reserved = res.RowsAffected == 1
		return nil, nil
	})
	if err != nil {
		return false, err
	}
	return reserved, nil
}

// PurgeExpired removes all idempotency_keys rows whose expires_at <= now.
func (r *IdempotencyKeyRepo) PurgeExpired(ctx context.Context) (int64, error) {
	now := r.pair.NowISO()
	var deleted int64
	err := r.pair.WriteTx(ctx, func(tx *query.Query) ([]OutboxEvent, error) {
		res, delErr := tx.IdempotencyKey.WithContext(ctx).
			Where(tx.IdempotencyKey.ExpiresAt.Lte(now)).
			Delete()
		if delErr != nil {
			return nil, fmt.Errorf("purge expired idempotency_keys: %w", delErr)
		}
		deleted = res.RowsAffected
		return nil, nil
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}
