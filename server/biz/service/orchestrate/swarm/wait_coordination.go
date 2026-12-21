package swarm

// In-process waiter registry, coordinator wake hydration, and three-stage
// mailbox receipt persistence for Swarm task notifications.
//
// Invariants:
//   - Inline wake consumption: when a live `ello swarm wait` caller on the
//     task's coordinator session is woken by `wakeTaskWaiters`, the caller
//     receives `inlineMessageID` immediately in-turn and `lifecycle.go` marks
//     that bot_message consumed directly instead of scheduling a redundant
//     cold wake run.
//   - Three-stage receipt state machine: `persistSubmittedBotMessageReceipt`
//     checks `run_queue_items.status` inside the same SQLite BEGIN IMMEDIATE
//     transaction so a `queued` submission never falsely marks `consumed` and
//     never overwrites an already-dispatched `consumed` queue item.

import (
	"context"
	"errors"
	"strings"
	"sync"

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

type swarmTaskWakeEvent struct {
	status          TaskStatus
	receiptID       string
	reviewCommand   string
	inlineMessageID string
}

type swarmTaskWaiter struct {
	ctx             context.Context
	taskID          string
	callerSessionID string
	callerRunID     *string
	until           WaitUntilMode
	ch              chan swarmTaskWakeEvent
}

type swarmTaskWaiterRegistry struct {
	mu       sync.Mutex
	waiters  map[string][]*swarmTaskWaiter
	closed   bool
	closedCh chan struct{}
}

func newSwarmTaskWaiterRegistry() *swarmTaskWaiterRegistry {
	return &swarmTaskWaiterRegistry{
		waiters:  make(map[string][]*swarmTaskWaiter),
		closedCh: make(chan struct{}),
	}
}

func (r *swarmTaskWaiterRegistry) close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	clear(r.waiters)
	close(r.closedCh)
	r.mu.Unlock()
}

func (r *swarmTaskWaiterRegistry) count() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	total := 0
	for _, list := range r.waiters {
		total += len(list)
	}
	return total
}

func (r *swarmTaskWaiterRegistry) register(w *swarmTaskWaiter) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false
	}
	r.waiters[w.taskID] = append(r.waiters[w.taskID], w)
	return true
}

// unregisterAndDrain removes w from the registry and drains any event that
// raced into w.ch while acquiring r.mu, guaranteeing zero lost wakes at
// timeout/cancel boundaries.
func (r *swarmTaskWaiterRegistry) unregisterAndDrain(w *swarmTaskWaiter) (swarmTaskWakeEvent, bool) {
	r.mu.Lock()
	list := r.waiters[w.taskID]
	for i, cand := range list {
		if cand == w {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(r.waiters, w.taskID)
	} else {
		r.waiters[w.taskID] = list
	}
	select {
	case ev := <-w.ch:
		r.mu.Unlock()
		return ev, true
	default:
		r.mu.Unlock()
		return swarmTaskWakeEvent{}, false
	}
}

// wake notifies every registered waiter on taskID whose until condition is
// satisfied (or early-exited by a terminal state) and reports whether a live
// coordinator waiter on coordinatorSessionID consumed the notification inline.
func (r *swarmTaskWaiterRegistry) wake(
	taskID string,
	coordinatorSessionID string,
	ev swarmTaskWakeEvent,
) (coordinatorWokenInline bool, wokenRunID string) {
	if r == nil || strings.TrimSpace(taskID) == "" {
		return false, ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false, ""
	}
	list := r.waiters[taskID]
	if len(list) == 0 {
		return false, ""
	}
	kept := make([]*swarmTaskWaiter, 0, len(list))
	for _, w := range list {
		done, _ := evaluateWaitCondition(ev.status, w.until)
		if !done {
			kept = append(kept, w)
			continue
		}
		if w.ctx != nil && w.ctx.Err() != nil {
			continue
		}
		deliverEv := ev
		if w.callerSessionID != coordinatorSessionID {
			deliverEv.inlineMessageID = ""
		}
		select {
		case w.ch <- deliverEv:
			if w.callerSessionID == coordinatorSessionID && coordinatorSessionID != "" {
				coordinatorWokenInline = true
				if w.callerRunID != nil && strings.TrimSpace(*w.callerRunID) != "" {
					wokenRunID = strings.TrimSpace(*w.callerRunID)
				}
			}
		default:
			// Already woken.
		}
	}
	if len(kept) == 0 {
		delete(r.waiters, taskID)
	} else {
		r.waiters[taskID] = kept
	}
	return coordinatorWokenInline, wokenRunID
}

// Close cancels all active synchronous Swarm task waiters during server shutdown.
func (s *Service) Close() {
	if s != nil && s.taskWaiters != nil {
		s.taskWaiters.close()
	}
}

// PendingTaskWaiterCount returns the number of active synchronous `swarm wait` callers.
func (s *Service) PendingTaskWaiterCount() int {
	if s == nil || s.taskWaiters == nil {
		return 0
	}
	return s.taskWaiters.count()
}

func (s *Service) wakeTaskWaiters(
	task *model.SwarmTask,
	status TaskStatus,
	receiptID string,
	reviewCommand string,
	inlineMessageID string,
) (bool, string) {
	if s == nil || s.taskWaiters == nil || task == nil {
		return false, ""
	}
	return s.taskWaiters.wake(task.ID, strings.TrimSpace(task.CoordinatorSessionID), swarmTaskWakeEvent{
		status:          status,
		receiptID:       receiptID,
		reviewCommand:   reviewCommand,
		inlineMessageID: inlineMessageID,
	})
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
