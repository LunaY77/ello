package swarm

// Coordinator wake status hydration and three-stage mailbox receipt persistence
// for Swarm task notifications (`pending -> queued -> consumed`).
//
// Invariants:
//   - `hydrateCoordinatorWakes` resolves the latest coordinator wake state for
//     every `(coordinator_session_id, active_dispatch_id)` pair in O(1) SQLite
//     queries without N+1 scans.
//   - `persistSubmittedBotMessageReceipt` checks `run_queue_items.status` inside
//     the same SQLite BEGIN IMMEDIATE transaction so a `queued` submission
//     never prematurely marks `consumed` and never overwrites an already-
//     dispatched `consumed` queue item.

import (
	"context"
	"errors"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
)

// CoordinatorWakeView summarizes the delivery state of the coordinator
// notification for a Swarm task's active dispatch.
type CoordinatorWakeView struct {
	MessageID   *string `json:"message_id,omitempty"`
	State       string  `json:"state"`
	QueuedAt    *string `json:"queued_at"`
	DeliveredAt *string `json:"delivered_at"`
}

// hydrateCoordinatorWakes batch-queries the latest coordinator notification
// `bot_messages` row for every (coordinator_session_id, active_dispatch_id)
// pair in rows using a single O(1) SQLite query.
func (s *Service) hydrateCoordinatorWakes(ctx context.Context, rows []*model.SwarmTask, maps *taskHydrationMaps) error {
	if s == nil || s.db == nil || len(rows) == 0 || maps == nil {
		return nil
	}
	coordSIDSet := make(map[string]struct{}, len(rows))
	dispIDSet := make(map[string]struct{}, len(rows))
	for _, r := range rows {
		if r == nil || strings.TrimSpace(r.CoordinatorSessionID) == "" ||
			r.ActiveDispatchID == nil || strings.TrimSpace(*r.ActiveDispatchID) == "" {
			continue
		}
		coordSIDSet[strings.TrimSpace(r.CoordinatorSessionID)] = struct{}{}
		dispIDSet[strings.TrimSpace(*r.ActiveDispatchID)] = struct{}{}
	}
	if len(coordSIDSet) == 0 || len(dispIDSet) == 0 {
		return nil
	}

	var msgs []*model.BotMessage
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.BotMessage{}).
		Select("id, to_session_id, dispatch_id, status, queued_at, delivered_at, created_at").
		Where("to_session_id IN ? AND dispatch_id IN ?", mapKeys(coordSIDSet), mapKeys(dispIDSet)).
		Order("created_at DESC, id DESC").
		Find(&msgs).Error; err != nil {
		return err
	}
	type wakePairKey struct {
		coordSID string
		dispID   string
	}
	latestByPair := make(map[wakePairKey]*model.BotMessage, len(msgs))
	for _, m := range msgs {
		if m == nil || m.ToSessionID == nil || m.DispatchID == nil {
			continue
		}
		key := wakePairKey{
			coordSID: strings.TrimSpace(*m.ToSessionID),
			dispID:   strings.TrimSpace(*m.DispatchID),
		}
		if _, exists := latestByPair[key]; !exists {
			latestByPair[key] = m
		}
	}
	for _, r := range rows {
		if r == nil || strings.TrimSpace(r.CoordinatorSessionID) == "" ||
			r.ActiveDispatchID == nil || strings.TrimSpace(*r.ActiveDispatchID) == "" {
			continue
		}
		key := wakePairKey{
			coordSID: strings.TrimSpace(r.CoordinatorSessionID),
			dispID:   strings.TrimSpace(*r.ActiveDispatchID),
		}
		msg, ok := latestByPair[key]
		if !ok || msg == nil {
			continue
		}
		state := "pending"
		switch {
		case msg.Status == "consumed" || msg.DeliveredAt != nil:
			state = "delivered"
		case msg.QueuedAt != nil && strings.TrimSpace(*msg.QueuedAt) != "":
			state = "queued"
		}
		msgID := msg.ID
		maps.coordinatorWakes[r.ID] = &CoordinatorWakeView{
			MessageID:   &msgID,
			State:       state,
			QueuedAt:    msg.QueuedAt,
			DeliveredAt: msg.DeliveredAt,
		}
	}
	return nil
}

// persistSubmittedBotMessageReceipt updates bot_messages and mailbox_deliveries
// strictly following the three-stage delivery state machine:
//   - started / steered: marks status='consumed', delivered_at=now, consumed_at=now
//   - queued / interrupting: checks run_queue_items inside the same SQLite
//     IMMEDIATE tx; while still queued/steering, sets ONLY queued_at=now and
//     mailbox_deliveries.operation_id = queue_item_id (NEVER marking consumed).
func (s *Service) persistSubmittedBotMessageReceipt(
	ctx context.Context,
	swarmID, targetBotID, targetSessionID, msgID, msgKind string,
	sub ports.RunSubmissionResult,
) error {
	if s == nil || s.db == nil || strings.TrimSpace(msgID) == "" {
		return nil
	}
	now := s.db.NowISO()
	isQueued := sub.Disposition == "queued" || sub.Disposition == "interrupting"
	opID := msgID
	if isQueued && sub.QueueItemID != nil && strings.TrimSpace(*sub.QueueItemID) != "" {
		opID = strings.TrimSpace(*sub.QueueItemID)
	} else if sub.RunID != nil && strings.TrimSpace(*sub.RunID) != "" {
		opID = strings.TrimSpace(*sub.RunID)
	}
	compCtx := context.WithoutCancel(ctx)
	return s.db.WriteTx(compCtx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		upsertDelivery := func(operationID string) {
			if strings.TrimSpace(targetSessionID) == "" {
				return
			}
			_, qErr := tx.MailboxDelivery.WithContext(compCtx).
				Where(
					tx.MailboxDelivery.SessionID.Eq(targetSessionID),
					tx.MailboxDelivery.MessageID.Eq(msgID),
				).
				First()
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				_ = tx.MailboxDelivery.WithContext(compCtx).Create(&model.MailboxDelivery{
					SessionID:   targetSessionID,
					MessageID:   msgID,
					OperationID: operationID,
					DeliveredAt: now,
				})
				return
			}
			_, _ = tx.MailboxDelivery.WithContext(compCtx).
				Where(
					tx.MailboxDelivery.SessionID.Eq(targetSessionID),
					tx.MailboxDelivery.MessageID.Eq(msgID),
				).
				UpdateSimple(
					tx.MailboxDelivery.OperationID.Value(operationID),
					tx.MailboxDelivery.DeliveredAt.Value(now),
				)
		}

		markConsumed := false
		if isQueued {
			if sub.QueueItemID != nil && strings.TrimSpace(*sub.QueueItemID) != "" {
				qid := strings.TrimSpace(*sub.QueueItemID)
				qRow, qErr := tx.RunQueueItem.WithContext(compCtx).Where(tx.RunQueueItem.ID.Eq(qid)).First()
				switch {
				case qErr == nil && qRow != nil && (qRow.Status == "consumed" || qRow.Status == "injected"):
					markConsumed = true
				case errors.Is(qErr, gorm.ErrRecordNotFound) || (qErr == nil && qRow != nil && qRow.Status == "cancelled"):
					// Queue item was already cancelled; leave message unread without claim.
					return nil, nil
				case qErr != nil:
					return nil, qErr
				default:
					upsertDelivery(qid)
					if _, err := tx.BotMessage.WithContext(compCtx).
						Where(tx.BotMessage.ID.Eq(msgID), tx.BotMessage.Status.Eq("pending")).
						UpdateSimple(tx.BotMessage.QueuedAt.Value(now)); err != nil {
						return nil, err
					}
					ts := now
					return []dal.OutboxEvent{{
						Entity:   "bot_message",
						Action:   dal.ChangeActionUpdated,
						EntityID: msgID,
						Scope:    map[string]string{"swarm_id": swarmID, "bot_id": targetBotID, "session_id": targetSessionID},
						Patch:    botMessageOutboxPatch{Kind: msgKind, Status: "pending", QueuedAt: &ts},
					}}, nil
				}
			} else {
				upsertDelivery(opID)
				if _, err := tx.BotMessage.WithContext(compCtx).
					Where(tx.BotMessage.ID.Eq(msgID), tx.BotMessage.Status.Eq("pending")).
					UpdateSimple(tx.BotMessage.QueuedAt.Value(now)); err != nil {
					return nil, err
				}
				return nil, nil
			}
		} else {
			markConsumed = true
		}

		if !markConsumed {
			return nil, nil
		}
		upsertDelivery(opID)
		if _, err := tx.BotMessage.WithContext(compCtx).
			Where(tx.BotMessage.ID.Eq(msgID), tx.BotMessage.Status.Eq("pending")).
			UpdateSimple(
				tx.BotMessage.Status.Value("consumed"),
				tx.BotMessage.DeliveredAt.Value(now),
				tx.BotMessage.ConsumedAt.Value(now),
			); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "bot_message",
			Action:   dal.ChangeActionStateChanged,
			EntityID: msgID,
			Scope:    map[string]string{"swarm_id": swarmID, "bot_id": targetBotID, "session_id": targetSessionID},
			Patch:    botMessageOutboxPatch{Kind: msgKind, Status: "consumed"},
		}}, nil
	})
}
