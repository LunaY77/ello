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
const (
	DefaultIdempotencyTTL    = 24 * time.Hour
	idempotencyPurgeBatchCap = 1000
)

// IdempotencyKeyRepo provides typed lookup, conflict detection, atomic
// reservation, and expiry cleanup for idempotency_keys.
type IdempotencyKeyRepo struct {
	pair *DBPair
}

// NewIdempotencyKeyRepo constructs an IdempotencyKeyRepo backed by pair.
func NewIdempotencyKeyRepo(pair *DBPair) *IdempotencyKeyRepo {
	return &IdempotencyKeyRepo{pair: pair}
}

// Lookup returns a non-expired idempotency_keys row matching idemKey, or found=false
// when absent or expired. If an active entry exists with a different method,
// route, or requestHash, Lookup returns errno.IdempotencyConflict.
func (r *IdempotencyKeyRepo) Lookup(
	ctx context.Context,
	idemKey, method, route, requestHash string,
) (*model.IdempotencyKey, bool, error) {
	nowTime := r.pair.Now()
	ik := r.pair.ReaderQuery.IdempotencyKey
	row, err := ik.WithContext(ctx).Where(ik.IdemKey.Eq(idemKey)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("lookup idempotency_key %q: %w", idemKey, err)
	}
	if isTimestampExpired(row.ExpiresAt, nowTime) {
		return nil, false, nil
	}
	if row.Method != method || row.Route != route || row.RequestHash != requestHash {
		return nil, false, errno.IdempotencyConflict.WithDetails(map[string]string{"idem_key": idemKey})
	}
	return row, true, nil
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
		saved, saveErr := saveIdempotencyTx(ctx, tx, entry, nowTime, nowISO, expiresISO)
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
	nowTime time.Time,
	nowISO, expiresISO string,
) (*model.IdempotencyKey, error) {
	ik := tx.IdempotencyKey
	existing, getErr := ik.WithContext(ctx).Where(ik.IdemKey.Eq(entry.IdemKey)).First()
	if getErr != nil && !errors.Is(getErr, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("load idempotency_key %q: %w", entry.IdemKey, getErr)
	}
	if existing != nil {
		return reuseOrRefreshIdempotency(ctx, tx, existing, entry, nowTime, nowISO, expiresISO)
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
	nowTime time.Time,
	nowISO, expiresISO string,
) (*model.IdempotencyKey, error) {
	if !isTimestampExpired(existing.ExpiresAt, nowTime) {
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
		existing, getErr := ik.WithContext(ctx).Where(ik.IdemKey.Eq(entry.IdemKey)).First()
		if getErr != nil && !errors.Is(getErr, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("load idempotency_key %q for reserve: %w", entry.IdemKey, getErr)
		}
		if existing != nil && isTimestampExpired(existing.ExpiresAt, nowTime) {
			if _, delErr := ik.WithContext(ctx).Where(ik.IdemKey.Eq(entry.IdemKey)).Delete(); delErr != nil {
				return nil, fmt.Errorf("evict expired idempotency_key %q: %w", entry.IdemKey, delErr)
			}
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

// PurgeExpired removes expired idempotency_keys rows in bounded index-backed
// batches using idx_idempotency_keys_expires so maintenance sweeps never scan
// the full table or exceed SQLite's bind-variable limit.
func (r *IdempotencyKeyRepo) PurgeExpired(ctx context.Context) (int64, error) {
	nowISO := r.pair.NowISO()
	var totalDeleted int64
	for {
		var batchDeleted int64
		err := r.pair.WriteTx(ctx, func(tx *query.Query) ([]OutboxEvent, error) {
			res := tx.UnderlyingDB().WithContext(ctx).Exec(
				"DELETE FROM idempotency_keys WHERE idem_key IN (SELECT idem_key FROM idempotency_keys WHERE expires_at <= ? LIMIT ?)",
				nowISO,
				idempotencyPurgeBatchCap,
			)
			if res.Error != nil {
				return nil, fmt.Errorf("purge expired idempotency_keys: %w", res.Error)
			}
			batchDeleted = res.RowsAffected
			return nil, nil
		})
		if err != nil {
			return totalDeleted, err
		}
		totalDeleted += batchDeleted
		if batchDeleted < idempotencyPurgeBatchCap {
			return totalDeleted, nil
		}
	}
}

func isTimestampExpired(raw string, nowTime time.Time) bool {
	expiresAt, err := ParseISO(raw)
	if err != nil {
		return true
	}
	return !expiresAt.After(nowTime)
}
