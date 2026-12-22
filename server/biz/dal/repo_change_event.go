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
)

// ChangeEventsPage represents a paginated read of change_events for Global SSE
// catch-up and resync detection.
type ChangeEventsPage struct {
	Items          []*model.ChangeEvent
	LatestSeq      int64
	HasMore        bool
	ResyncRequired bool
}

// ChangeEventRepo provides typed read/write/prune access to change_events.
type ChangeEventRepo struct {
	pair *DBPair
}

// NewChangeEventRepo constructs a ChangeEventRepo backed by pair.
func NewChangeEventRepo(pair *DBPair) *ChangeEventRepo {
	return &ChangeEventRepo{pair: pair}
}

// ListChangeEventsAfter reads change_events with seq > afterSeq ordered
// ascending using the read-only ReaderDB pool.
func (p *DBPair) ListChangeEventsAfter(
	ctx context.Context,
	afterSeq int64,
	limit int,
) ([]*model.ChangeEvent, error) {
	return NewChangeEventRepo(p).ListAfter(ctx, afterSeq, limit)
}

// LatestChangeEventSeq returns the highest committed seq in change_events, or
// 0 when the table is empty, using the read-only ReaderDB pool.
func (p *DBPair) LatestChangeEventSeq(ctx context.Context) (int64, error) {
	return NewChangeEventRepo(p).LatestSeq(ctx)
}

// Append writes a single OutboxEvent in its own WriteTx and returns the stored row.
func (r *ChangeEventRepo) Append(ctx context.Context, ev OutboxEvent) (*model.ChangeEvent, error) {
	rows, err := r.pair.WriteTxWithEvents(ctx, func(_ *query.Query) ([]OutboxEvent, error) {
		return []OutboxEvent{ev}, nil
	})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("change_event append returned no rows")
	}
	return rows[0], nil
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

// EarliestSeq returns MIN(seq) from change_events via ReaderDB, and false when empty.
func (r *ChangeEventRepo) EarliestSeq(ctx context.Context) (int64, bool, error) {
	var minSeq sql.NullInt64
	if err := r.pair.ReaderDB.WithContext(ctx).
		Raw("SELECT MIN(seq) FROM change_events").
		Scan(&minSeq).Error; err != nil {
		return 0, false, fmt.Errorf("query earliest change_event seq: %w", err)
	}
	if !minSeq.Valid {
		return 0, false, nil
	}
	return minSeq.Int64, true, nil
}

// ListAfter returns change_events with seq > afterSeq ordered ascending.
func (r *ChangeEventRepo) ListAfter(
	ctx context.Context,
	afterSeq int64,
	limit int,
) ([]*model.ChangeEvent, error) {
	effLimit := clampChangeEventsLimit(limit)
	ce := r.pair.ReaderQuery.ChangeEvent
	rows, err := ce.WithContext(ctx).
		Where(ce.Seq.Gt(afterSeq)).
		Order(ce.Seq.Asc()).
		Limit(effLimit).
		Find()
	if err != nil {
		return nil, fmt.Errorf("list change_events after %d: %w", afterSeq, err)
	}
	return rows, nil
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

// PruneBefore deletes change_events older than beforeCreatedAt and returns the
// number of deleted rows.
func (r *ChangeEventRepo) PruneBefore(ctx context.Context, beforeCreatedAt string) (int64, error) {
	var deleted int64
	err := r.pair.WriteTx(ctx, func(tx *query.Query) ([]OutboxEvent, error) {
		res, delErr := tx.ChangeEvent.WithContext(ctx).
			Where(tx.ChangeEvent.CreatedAt.Lt(beforeCreatedAt)).
			Delete()
		if delErr != nil {
			return nil, fmt.Errorf("prune change_events before %q: %w", beforeCreatedAt, delErr)
		}
		deleted = res.RowsAffected
		return nil, nil
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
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
