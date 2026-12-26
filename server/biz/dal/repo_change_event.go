package dal

import (
	"context"
	"database/sql"
	"fmt"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
)

const (
	defaultChangeEventsLimit = 200
	maxChangeEventsLimit     = 1000
	changeEventPruneBatch    = 1000
)

// ChangeEventsPage represents a paginated read of change_events for Global SSE
// catch-up and resync detection.
type ChangeEventsPage struct {
	Items          []*model.ChangeEvent
	LatestSeq      int64
	HasMore        bool
	ResyncRequired bool
}

// ChangeEventRepo provides typed read and retention-prune access to change_events.
type ChangeEventRepo struct {
	pair *DBPair
}

// NewChangeEventRepo constructs a ChangeEventRepo backed by pair.
func NewChangeEventRepo(pair *DBPair) *ChangeEventRepo {
	return &ChangeEventRepo{pair: pair}
}

// LatestSeq returns COALESCE(MAX(seq), 0) from change_events via ReaderDB.
func (r *ChangeEventRepo) LatestSeq(ctx context.Context) (int64, error) {
	var seq int64
	if err := r.pair.ReaderDB.WithContext(ctx).
		Raw("SELECT COALESCE(MAX(seq), 0) FROM change_events").
		Scan(&seq).Error; err != nil {
		return 0, fmt.Errorf("query latest change_event seq: %w", err)
	}
	return seq, nil
}

// ListPage returns a consistent snapshot page of change_events after afterSeq,
// including LatestSeq, HasMore, and ResyncRequired when the retained window
// no longer covers afterSeq+1.
func (r *ChangeEventRepo) ListPage(
	ctx context.Context,
	afterSeq int64,
	limit int,
) (*ChangeEventsPage, error) {
	effLimit := clampChangeEventsLimit(limit)
	var page ChangeEventsPage

	err := r.pair.ReaderDB.WithContext(ctx).Transaction(func(txDB *gorm.DB) error {
		var bounds struct {
			MinSeq sql.NullInt64
			MaxSeq int64
		}
		if err := txDB.Raw("SELECT MIN(seq) AS min_seq, COALESCE(MAX(seq), 0) AS max_seq FROM change_events").
			Scan(&bounds).Error; err != nil {
			return fmt.Errorf("query change_events bounds: %w", err)
		}
		q := query.Use(txDB)
		ce := q.ChangeEvent
		rows, err := ce.WithContext(ctx).
			Where(ce.Seq.Gt(afterSeq)).
			Order(ce.Seq.Asc()).
			Limit(effLimit + 1).
			Find()
		if err != nil {
			return fmt.Errorf("list change_events page: %w", err)
		}

		page.LatestSeq = bounds.MaxSeq
		page.ResyncRequired = afterSeq > 0 && bounds.MinSeq.Valid && bounds.MinSeq.Int64 > afterSeq+1
		if len(rows) > effLimit {
			page.HasMore = true
			page.Items = rows[:effLimit]
		} else {
			page.Items = rows
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &page, nil
}

// PruneBefore deletes change_events older than beforeCreatedAt in bounded
// index-backed batches so background retention sweeps never stall concurrent
// SQLite writers.
func (r *ChangeEventRepo) PruneBefore(ctx context.Context, beforeCreatedAt string) (int64, error) {
	cutoff := beforeCreatedAt
	if parsed, err := ParseISO(beforeCreatedAt); err == nil {
		cutoff = FormatISO(parsed)
	}
	var totalDeleted int64
	for {
		var batchDeleted int64
		err := r.pair.WriteTx(ctx, func(tx *query.Query) ([]OutboxEvent, error) {
			res := tx.UnderlyingDB().WithContext(ctx).Exec(
				"DELETE FROM change_events WHERE seq IN (SELECT seq FROM change_events WHERE created_at < ? LIMIT ?)",
				cutoff,
				changeEventPruneBatch,
			)
			if res.Error != nil {
				return nil, fmt.Errorf("prune change_events before %q: %w", cutoff, res.Error)
			}
			batchDeleted = res.RowsAffected
			return nil, nil
		})
		if err != nil {
			return totalDeleted, err
		}
		totalDeleted += batchDeleted
		if batchDeleted < changeEventPruneBatch {
			return totalDeleted, nil
		}
	}
}

func clampChangeEventsLimit(limit int) int {
	if limit <= 0 {
		return defaultChangeEventsLimit
	}
	if limit > maxChangeEventsLimit {
		return maxChangeEventsLimit
	}
	return limit
}
