package dal

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
)

// OutboxEvent describes a change_events row committed atomically inside WriteTx.
type OutboxEvent struct {
	Entity   string
	Action   string
	EntityID string
	Payload  any
}

// WriteTx executes fn inside a BEGIN IMMEDIATE transaction on WriterDB,
// appends any returned OutboxEvents atomically in the same transaction, and
// invokes OnSlowTx if elapsed time exceeds SlowTxWarn (default 100ms).
func (p *DBPair) WriteTx(ctx context.Context, fn func(tx *query.Query) ([]OutboxEvent, error)) error {
	start := time.Now()
	err := p.WriterQuery.Transaction(func(tx *query.Query) error {
		events, err := fn(tx)
		if err != nil {
			return err
		}
		if len(events) == 0 {
			return nil
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		rows := make([]*model.ChangeEvent, 0, len(events))
		for _, ev := range events {
			payloadJSON := "{}"
			if ev.Payload != nil {
				raw, marshalErr := json.Marshal(ev.Payload)
				if marshalErr != nil {
					return fmt.Errorf("marshal outbox payload: %w", marshalErr)
				}
				payloadJSON = string(raw)
			}
			rows = append(rows, &model.ChangeEvent{
				Entity:      ev.Entity,
				Action:      ev.Action,
				EntityID:    ev.EntityID,
				PayloadJSON: payloadJSON,
				CreatedAt:   now,
			})
		}
		return tx.ChangeEvent.WithContext(ctx).CreateInBatches(rows, len(rows))
	})
	elapsed := time.Since(start)
	if elapsed > p.slowTxWarn && p.onSlowTx != nil {
		p.onSlowTx(elapsed)
	}
	return err
}
