package dal

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/bytedance/sonic"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Canonical change_events action values enforced by ck_change_events_action.
const (
	ChangeActionCreated      = "created"
	ChangeActionUpdated      = "updated"
	ChangeActionDeleted      = "deleted"
	ChangeActionStateChanged = "state_changed"
)

// OutboxEvent describes a change_events row committed atomically inside WriteTx.
type OutboxEvent struct {
	Entity   string
	Action   string
	EntityID string
	Scope    any
	Revision *int64
	Patch    any
}

// SetOnCommittedChange registers a post-commit observer invoked synchronously
// in strict SQLite change_events.seq order whenever WriteTx or WriteTxWithEvents
// commits one or more change_events rows.
//
// Non-reentrancy invariant: the observer executes while DBPair's internal
// write-publish lock is held (immediately after SQLite commits) to guarantee
// monotonic seq ordering across concurrent writers. Callbacks must not call
// back into DBPair write methods or SetOnCommittedChange.
func (p *DBPair) SetOnCommittedChange(fn func(*model.ChangeEvent)) {
	p.writePublishMu.Lock()
	p.onCommittedChange = fn
	p.writePublishMu.Unlock()
}

// WriteTx executes fn inside a context-bound BEGIN IMMEDIATE transaction on
// WriterDB, appends any returned OutboxEvents atomically in the same
// transaction, emits a structured slow-transaction warning when elapsed time
// exceeds SlowTxWarn (default 100ms), and invokes OnSlowTx if configured.
//
// Concurrency invariant: WriteTx is strictly NON-REENTRANT because WriterDB is
// pinned to MaxOpenConns=1. Callbacks must perform all SQL writes through the
// provided tx *query.Query and must never invoke WriteTx, WriteTxWithEvents, or
// repository methods that open a nested WriteTx (doing so blocks until ctx
// expires).
func (p *DBPair) WriteTx(ctx context.Context, fn func(tx *query.Query) ([]OutboxEvent, error)) error {
	_, err := p.WriteTxWithEvents(ctx, fn)
	return err
}

// WriteTxWithEvents behaves identically to WriteTx and also returns the
// committed change_events rows populated with their monotonic SQLite seq IDs.
//
// Like WriteTx, WriteTxWithEvents is strictly NON-REENTRANT; callbacks must use
// the passed tx *query.Query rather than opening a nested write transaction.
func (p *DBPair) WriteTxWithEvents(
	ctx context.Context,
	fn func(tx *query.Query) ([]OutboxEvent, error),
) ([]*model.ChangeEvent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.writePublishMu.Lock()
	defer p.writePublishMu.Unlock()

	start := time.Now()
	var committed []*model.ChangeEvent

	err := p.WriterDB.WithContext(ctx).Transaction(func(txDB *gorm.DB) error {
		tx := query.Use(txDB)
		events, fnErr := fn(tx)
		if fnErr != nil {
			return fnErr
		}
		if len(events) == 0 {
			return nil
		}
		now := p.NowISO()
		inserted := make([]*model.ChangeEvent, 0, len(events))
		for _, ev := range events {
			row, appendErr := appendChangeEventAt(ctx, tx, ev, now)
			if appendErr != nil {
				return appendErr
			}
			inserted = append(inserted, row)
		}
		committed = inserted
		return nil
	})

	elapsed := time.Since(start)
	if elapsed > p.slowTxWarn {
		p.warnSlowTx(ctx, elapsed)
	}
	if err != nil {
		return nil, err
	}
	if p.onCommittedChange != nil && len(committed) > 0 {
		for _, row := range committed {
			p.onCommittedChange(row)
		}
	}
	return committed, nil
}

// AppendChangeEvent inserts a single change_events Outbox row inside an active
// transaction tx and returns the persisted row with its assigned monotonic seq.
func (p *DBPair) AppendChangeEvent(ctx context.Context, tx *query.Query, ev OutboxEvent) (*model.ChangeEvent, error) {
	return appendChangeEventAt(ctx, tx, ev, p.NowISO())
}

// AppendChangeEvent inserts a single change_events Outbox row inside an active
// transaction tx using the current UTC time.
func AppendChangeEvent(ctx context.Context, tx *query.Query, ev OutboxEvent) (*model.ChangeEvent, error) {
	return appendChangeEventAt(ctx, tx, ev, FormatISO(time.Now().UTC()))
}

func appendChangeEventAt(
	ctx context.Context,
	tx *query.Query,
	ev OutboxEvent,
	createdAt string,
) (*model.ChangeEvent, error) {
	if err := validateOutboxEvent(ev); err != nil {
		return nil, err
	}
	scopeJSON := "{}"
	if ev.Scope != nil {
		raw, err := marshalJSONString(ev.Scope)
		if err != nil {
			return nil, fmt.Errorf("marshal outbox scope: %w", err)
		}
		scopeJSON = raw
	}
	var patchJSON *string
	if ev.Patch != nil {
		raw, err := marshalJSONString(ev.Patch)
		if err != nil {
			return nil, fmt.Errorf("marshal outbox patch: %w", err)
		}
		patchJSON = &raw
	}
	row := &model.ChangeEvent{
		Entity:    ev.Entity,
		Action:    ev.Action,
		EntityID:  ev.EntityID,
		ScopeJSON: scopeJSON,
		Revision:  ev.Revision,
		PatchJSON: patchJSON,
		CreatedAt: createdAt,
	}
	if err := tx.ChangeEvent.WithContext(ctx).Create(row); err != nil {
		return nil, fmt.Errorf("insert change_event: %w", err)
	}
	return row, nil
}

func validateOutboxEvent(ev OutboxEvent) error {
	if ev.Entity == "" {
		return errno.InvalidRequest.WithMessage("outbox event entity must not be empty")
	}
	if ev.EntityID == "" {
		return errno.InvalidRequest.WithMessage("outbox event entity_id must not be empty")
	}
	switch ev.Action {
	case ChangeActionCreated, ChangeActionUpdated, ChangeActionDeleted, ChangeActionStateChanged:
		return nil
	default:
		return errno.InvalidRequest.WithMessage(fmt.Sprintf("unsupported change_events action %q", ev.Action))
	}
}

func (p *DBPair) warnSlowTx(ctx context.Context, elapsed time.Duration) {
	if p.logger != nil {
		durationMS := math.Round(float64(elapsed.Microseconds())/100.0) / 10.0
		thresholdMS := math.Round(float64(p.slowTxWarn.Microseconds())/100.0) / 10.0
		p.logger.WarnContext(
			ctx,
			"SQLite write transaction exceeded slow-tx threshold",
			"event_name", "db_slow_transaction",
			"duration_ms", durationMS,
			"threshold_ms", thresholdMS,
		)
	}
	if p.onSlowTx != nil {
		p.onSlowTx(elapsed)
	}
}

func marshalJSONString(v any) (string, error) {
	switch raw := v.(type) {
	case string:
		if !json.Valid([]byte(raw)) {
			return "", errno.ValidationError.WithMessage("outbox payload string must be valid JSON")
		}
		return raw, nil
	case json.RawMessage:
		if !json.Valid(raw) {
			return "", errno.ValidationError.WithMessage("outbox payload raw message must be valid JSON")
		}
		return string(raw), nil
	default:
		return sonic.MarshalString(v)
	}
}
