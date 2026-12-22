package swarm

// In-process synchronous Swarm task waiter registry and inline coordinator
// wake consumption.
//
// Invariants:
//   - Zero lost wakes at timeout/cancel boundaries: `unregisterAndDrain` holds
//     `r.mu` across removing the waiter and draining `w.ch`.
//   - Inline wake consumption: whether a coordinator is woken live via
//     `wakeTaskWaiters` OR exits directly via fast pre-check / double-check /
//     timeout fallback (`consumeCoordinatorWakeIfApplicable`), the task's
//     coordinator notification `bot_message` for `(to_session_id,
//     active_dispatch_id)` is marked `consumed` and any bound `rq_...`
//     `run_queue_item` with no other unread linked messages is cancelled so no
//     redundant cold wake run is triggered.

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
	"github.com/LunaY77/ello/server/pkg/constants"
)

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

// consumeCoordinatorWakeIfApplicable handles direct-exit `ello swarm wait`
// paths (pre-registration fast check, post-registration double-check, or
// timeout fallback) when the worker finished BEFORE the coordinator entered
// Wait. Scoped strictly to (to_session_id = callerSessionID, dispatch_id =
// row.ActiveDispatchID, status IN ('pending','delivered')), it atomically
// marks the coordinator notification consumed and cancels its bound
// `run_queue_item` (when no other unread messages share that queue item) to
// eliminate redundant cold wakeups.
func (s *Service) consumeCoordinatorWakeIfApplicable(
	ctx context.Context,
	row *model.SwarmTask,
	callerSessionID string,
	callerRunID string,
	alreadyConsumedMsgID string,
) string {
	if strings.TrimSpace(alreadyConsumedMsgID) != "" {
		return strings.TrimSpace(alreadyConsumedMsgID)
	}
	if s == nil || s.db == nil || row == nil || row.ActiveDispatchID == nil {
		return ""
	}
	coordSID := strings.TrimSpace(row.CoordinatorSessionID)
	cleanCaller := strings.TrimSpace(callerSessionID)
	dispID := strings.TrimSpace(*row.ActiveDispatchID)
	if coordSID == "" || cleanCaller == "" || cleanCaller != coordSID || dispID == "" {
		return ""
	}

	compCtx := context.WithoutCancel(ctx)
	bm := s.db.ReaderQuery.BotMessage
	msg, err := bm.WithContext(compCtx).
		Where(
			bm.ToSessionID.Eq(coordSID),
			bm.DispatchID.Eq(dispID),
			bm.Status.In("pending", "delivered"),
		).
		Order(bm.CreatedAt.Desc(), bm.ID.Desc()).
		First()
	if err != nil || msg == nil {
		return ""
	}

	now := s.db.NowISO()
	deliveredAt := now
	if msg.DeliveredAt != nil && strings.TrimSpace(*msg.DeliveredAt) != "" {
		deliveredAt = strings.TrimSpace(*msg.DeliveredAt)
	}
	opID := "swarm_wait:" + msg.ID
	if cleanRun := strings.TrimSpace(callerRunID); cleanRun != "" {
		opID = cleanRun
	}
	var (
		boundQueueItemID string
		consumed         bool
	)
	if wErr := s.db.WriteTx(compCtx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if delRow, dErr := tx.MailboxDelivery.WithContext(compCtx).
			Where(
				tx.MailboxDelivery.SessionID.Eq(coordSID),
				tx.MailboxDelivery.MessageID.Eq(msg.ID),
			).
			First(); dErr == nil && delRow != nil {
			if qid := strings.TrimSpace(delRow.OperationID); strings.HasPrefix(qid, constants.PrefixRunQueue) {
				boundQueueItemID = qid
			}
			_, _ = tx.MailboxDelivery.WithContext(compCtx).
				Where(
					tx.MailboxDelivery.SessionID.Eq(coordSID),
					tx.MailboxDelivery.MessageID.Eq(msg.ID),
				).
				UpdateSimple(
					tx.MailboxDelivery.OperationID.Value(opID),
					tx.MailboxDelivery.DeliveredAt.Value(deliveredAt),
				)
		} else if errors.Is(dErr, gorm.ErrRecordNotFound) {
			_ = tx.MailboxDelivery.WithContext(compCtx).Create(&model.MailboxDelivery{
				SessionID:   coordSID,
				MessageID:   msg.ID,
				OperationID: opID,
				DeliveredAt: deliveredAt,
			})
		}

		res, uErr := tx.BotMessage.WithContext(compCtx).
			Where(
				tx.BotMessage.ID.Eq(msg.ID),
				tx.BotMessage.Status.In("pending", "delivered"),
			).
			UpdateSimple(
				tx.BotMessage.Status.Value("consumed"),
				tx.BotMessage.DeliveredAt.Value(deliveredAt),
				tx.BotMessage.ConsumedAt.Value(now),
			)
		if uErr != nil {
			return nil, uErr
		}
		if res.RowsAffected == 0 {
			return nil, nil
		}
		consumed = true
		return []dal.OutboxEvent{{
			Entity:   "bot_message",
			Action:   dal.ChangeActionStateChanged,
			EntityID: msg.ID,
			Scope:    map[string]string{"swarm_id": row.SwarmID, "bot_id": msg.ToBotID, "session_id": coordSID},
			Patch:    botMessageOutboxPatch{Kind: msg.Kind, Status: "consumed"},
		}}, nil
	}); wErr != nil || !consumed {
		return ""
	}

	if boundQueueItemID != "" {
		if qCanceller, ok := s.scheduler.(ports.QueueCancelPort); ok {
			var remaining int64
			_ = s.db.ReaderDB.WithContext(compCtx).
				Table("mailbox_deliveries AS md").
				Joins("JOIN bot_messages AS bm ON bm.id = md.message_id").
				Where("md.session_id = ? AND md.operation_id = ? AND bm.status NOT IN ('consumed', 'expired')", coordSID, boundQueueItemID).
				Count(&remaining).Error
			if remaining == 0 {
				_ = qCanceller.CancelQueueItem(compCtx, coordSID, boundQueueItemID)
			}
		}
	}
	return msg.ID
}
