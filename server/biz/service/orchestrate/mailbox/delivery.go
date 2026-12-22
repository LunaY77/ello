package mailbox

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const deliveryPersistTimeout = 5 * time.Second

type deliveryBatchResult struct {
	wokeSID   *string
	wokeRID   *string
	disp      *string
	delivered map[string]*model.BotMessage
	attempted map[string]struct{}
	failed    bool
}

type deliveryBatchCycle struct {
	done    chan struct{}
	aborted bool
	res     deliveryBatchResult
}

// deliverViaScheduler coalesces concurrent wakeable mailbox arrivals targeting
// the same to_session_id within the service's short batching window and claims
// all pending unclaimed messages atomically in mailbox_deliveries before waking
// the target session once via RunSchedulerPort.
//
// Concurrency & idempotency invariants:
//   - At most one leader goroutine waits and claims a batch per to_session_id
//     at a time; concurrent followers wait on the leader's cycle channel and
//     receive the shared scheduler result when their message is included.
//   - If a leader delivers a full batch (DefaultMaxDeliveryBatchSize) that does
//     not yet include its own triggerRow.ID, it continues draining subsequent
//     batches until triggerRow.ID itself is delivered, fails, or is already
//     claimed, never returning another batch's woke_run_id as a false success.
//   - If a leader's own ctx cancels before or during SubmitMessage, all claimed
//     rows are released under context.WithoutCancel (5s bounded timeout) and
//     the cycle is marked aborted so healthy concurrent followers seamlessly
//     elect a new leader without leaked claims.
//   - If SubmitMessage fails for a non-cancel reason (e.g., ServerDraining or
//     scheduler error), claimed rows are released under context.WithoutCancel
//     and every follower whose message was in the failed batch's attempted set
//     shares that failure outcome immediately, preventing N-way retry storms.
//   - Post-submit delivery receipt updates run under context.WithoutCancel (5s)
//     so transient caller disconnects cannot leave delivered rows pending.
func (s *Service) deliverViaScheduler(ctx context.Context, row *model.BotMessage) (*string, *string, *string, *model.BotMessage) {
	if s.scheduler == nil || row.ToSessionID == nil || *row.ToSessionID == "" {
		return nil, nil, nil, row
	}
	targetSID := *row.ToSessionID

	for {
		s.batchMu.Lock()
		existing, hasLeader := s.batchCycles[targetSID]
		if !hasLeader {
			cycle := &deliveryBatchCycle{done: make(chan struct{})}
			s.batchCycles[targetSID] = cycle
			s.batchMu.Unlock()

			res, outRow, aborted, doneForTrigger := s.runDeliveryBatchLeader(ctx, targetSID, row, cycle)
			if aborted || doneForTrigger {
				return res.wokeSID, res.wokeRID, res.disp, outRow
			}
			// Batch succeeded for older rows (e.g., >20 backlog) without yet
			// covering row.ID; continue draining until row.ID is handled.
			continue
		}
		s.batchMu.Unlock()

		select {
		case <-existing.done:
			if existing.aborted {
				continue
			}
			if updated, ok := existing.res.delivered[row.ID]; ok {
				return existing.res.wokeSID, existing.res.wokeRID, existing.res.disp, updated
			}
			if existing.res.failed {
				if _, wasAttempted := existing.res.attempted[row.ID]; wasAttempted {
					return existing.res.wokeSID, existing.res.wokeRID, existing.res.disp, row
				}
			}
			// Message was not in the finished batch (e.g., arrived after claim or
			// exceeded the batch ceiling); check if already claimed or start next batch.
			claimed, err := s.isDeliveryAlreadyClaimed(ctx, targetSID, row.ID)
			if err == nil && claimed {
				d := "already_delivered"
				return &targetSID, nil, &d, row
			}
			continue
		case <-ctx.Done():
			return nil, nil, nil, row
		case <-s.waitMu.closedCh:
			return nil, nil, nil, row
		}
	}
}

func (s *Service) runDeliveryBatchLeader(
	ctx context.Context,
	targetSID string,
	triggerRow *model.BotMessage,
	cycle *deliveryBatchCycle,
) (deliveryBatchResult, *model.BotMessage, bool, bool) {
	if s.coalesceWindow > 0 {
		timer := time.NewTimer(s.coalesceWindow)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			s.detachBatchCycle(targetSID, cycle)
			cycle.aborted = true
			close(cycle.done)
			return deliveryBatchResult{}, triggerRow, true, true
		case <-s.waitMu.closedCh:
			timer.Stop()
			s.detachBatchCycle(targetSID, cycle)
			cycle.aborted = true
			close(cycle.done)
			return deliveryBatchResult{}, triggerRow, true, true
		}
		timer.Stop()
	}

	// Detach BEFORE claiming in SQLite so any message persisted concurrently
	// after our claim starts a fresh cycle instead of joining a completed one.
	s.detachBatchCycle(targetSID, cycle)

	res, outRow, leaderCancelled, doneForTrigger := s.executeDeliveryBatch(ctx, targetSID, triggerRow)
	if leaderCancelled {
		cycle.aborted = true
		close(cycle.done)
		return deliveryBatchResult{}, triggerRow, true, true
	}
	cycle.res = res
	close(cycle.done)
	return res, outRow, false, doneForTrigger
}

func (s *Service) detachBatchCycle(targetSID string, cycle *deliveryBatchCycle) {
	s.batchMu.Lock()
	if s.batchCycles[targetSID] == cycle {
		delete(s.batchCycles, targetSID)
	}
	s.batchMu.Unlock()
}

func (s *Service) executeDeliveryBatch(
	ctx context.Context,
	targetSID string,
	triggerRow *model.BotMessage,
) (res deliveryBatchResult, outRow *model.BotMessage, leaderCancelled bool, doneForTrigger bool) {
	batch, alreadyHandled, err := s.claimDeliveryBatch(ctx, targetSID, triggerRow, DefaultMaxDeliveryBatchSize)
	if err != nil {
		if isLeaderContextCanceled(ctx, err) {
			return deliveryBatchResult{}, triggerRow, true, true
		}
		s.logger.Error("mailbox: failed to claim delivery batch in SQLite",
			"message_id", triggerRow.ID, "session_id", targetSID, "err", err)
		d := "delivery_error"
		return deliveryBatchResult{
			disp:      &d,
			attempted: map[string]struct{}{triggerRow.ID: {}},
			failed:    true,
		}, triggerRow, false, true
	}
	if alreadyHandled || len(batch) == 0 {
		d := "already_delivered"
		return deliveryBatchResult{wokeSID: &targetSID, disp: &d}, triggerRow, false, true
	}

	msgIDs := make([]string, len(batch))
	attempted := make(map[string]struct{}, len(batch))
	for i, m := range batch {
		msgIDs[i] = m.ID
		attempted[m.ID] = struct{}{}
	}
	first := batch[0]
	inputID := "bmsg:" + first.ID
	if len(batch) > 1 {
		inputID = "bmsg_batch:" + first.ID
	}

	triggerKind := "mailbox_wake"
	for _, m := range batch {
		if BotMessageKind(m.Kind) == BotMessageKindReply {
			triggerKind = "swarm_critical_wake"
			break
		}
	}
	var submitDispatchID *string
	if BotMessageKind(first.Kind) == BotMessageKindTask {
		submitDispatchID = first.DispatchID
	}

	sub, err := s.scheduler.SubmitMessage(ctx, ports.RunSubmissionRequest{
		SessionID:    targetSID,
		InputID:      inputID,
		Text:         formatBatchDeliveryText(batch),
		SourceKind:   "mailbox",
		TriggerKind:  triggerKind,
		DeliveryMode: "auto",
		SwarmID:      &first.SwarmID,
		DispatchID:   submitDispatchID,
		Traceparent:  first.Traceparent,
		Tracestate:   first.Tracestate,
	})
	if err != nil {
		if relErr := s.releaseDeliveryBatch(ctx, targetSID, msgIDs); relErr != nil {
			s.logger.Warn("mailbox: failed to release delivery batch claims after submit error",
				"message_ids", msgIDs, "session_id", targetSID, "err", relErr)
		}
		if !errors.Is(err, errno.ServerDraining) && isLeaderContextCanceled(ctx, err) {
			return deliveryBatchResult{}, triggerRow, true, true
		}
		if errors.Is(err, errno.ServerDraining) {
			d := "deferred_draining"
			return deliveryBatchResult{disp: &d, attempted: attempted, failed: true}, triggerRow, false, true
		}
		s.logger.Warn("mailbox: scheduler submit failed for message batch",
			"message_ids", msgIDs, "session_id", targetSID, "err", err)
		d := "failed"
		return deliveryBatchResult{disp: &d, attempted: attempted, failed: true}, triggerRow, false, true
	}

	opID := resolveDeliveryOpID(first.ID, sub)
	now := s.db.NowISO()
	isQueued := sub.Disposition == "queued" || sub.Disposition == "interrupting"
	var (
		finalConsumed bool
		finalQueued   bool
	)
	persistCtx, cancelPersist := context.WithTimeout(context.WithoutCancel(ctx), deliveryPersistTimeout)
	uErr := s.db.WriteTx(persistCtx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if isQueued && sub.QueueItemID != nil && strings.TrimSpace(*sub.QueueItemID) != "" {
			qid := strings.TrimSpace(*sub.QueueItemID)
			qRow, qErr := tx.RunQueueItem.WithContext(persistCtx).Where(tx.RunQueueItem.ID.Eq(qid)).First()
			switch {
			case qErr == nil && qRow != nil && (qRow.Status == "consumed" || qRow.Status == "injected"):
				// Scheduler already consumed/injected the queued item before this tx ran.
				finalConsumed = true
			case errors.Is(qErr, gorm.ErrRecordNotFound) || (qErr == nil && qRow != nil && qRow.Status == "cancelled"):
				// Queue item was already cancelled; drop claim and keep messages unread.
				if _, dErr := tx.MailboxDelivery.WithContext(persistCtx).
					Where(tx.MailboxDelivery.SessionID.Eq(targetSID), tx.MailboxDelivery.MessageID.In(msgIDs...)).
					Delete(); dErr != nil {
					return nil, dErr
				}
				return nil, nil
			case qErr != nil:
				return nil, qErr
			default:
				// Still queued in run_queue_items: NEVER mark consumed prematurely!
				// Record queued_at + mailbox_deliveries.operation_id = queue_item_id.
				if _, err := tx.MailboxDelivery.WithContext(persistCtx).
					Where(tx.MailboxDelivery.SessionID.Eq(targetSID), tx.MailboxDelivery.MessageID.In(msgIDs...)).
					UpdateSimple(tx.MailboxDelivery.OperationID.Value(qid)); err != nil {
					return nil, err
				}
				if _, err := tx.BotMessage.WithContext(persistCtx).
					Where(tx.BotMessage.ID.In(msgIDs...), tx.BotMessage.Status.Eq(string(BotMessageStatusPending))).
					UpdateSimple(tx.BotMessage.QueuedAt.Value(now)); err != nil {
					return nil, err
				}
				finalQueued = true
				events := make([]dal.OutboxEvent, 0, len(batch))
				for _, m := range batch {
					if m.Status != string(BotMessageStatusPending) {
						continue
					}
					ts := now
					events = append(events, dal.OutboxEvent{
						Entity:   "bot_message",
						Action:   dal.ChangeActionUpdated,
						EntityID: m.ID,
						Scope:    map[string]string{"swarm_id": m.SwarmID, "bot_id": m.ToBotID, "session_id": targetSID},
						Patch:    botMessageOutboxPatch{Status: string(BotMessageStatusPending), QueuedAt: &ts},
					})
				}
				return events, nil
			}
		} else if !isQueued {
			finalConsumed = true
		} else {
			// Stub scheduler returned Disposition=="queued" without a queue_item_id:
			// still honor the three-stage invariant by marking queued_at without consumed.
			if _, err := tx.MailboxDelivery.WithContext(persistCtx).
				Where(tx.MailboxDelivery.SessionID.Eq(targetSID), tx.MailboxDelivery.MessageID.In(msgIDs...)).
				UpdateSimple(tx.MailboxDelivery.OperationID.Value(opID)); err != nil {
				return nil, err
			}
			if _, err := tx.BotMessage.WithContext(persistCtx).
				Where(tx.BotMessage.ID.In(msgIDs...), tx.BotMessage.Status.Eq(string(BotMessageStatusPending))).
				UpdateSimple(tx.BotMessage.QueuedAt.Value(now)); err != nil {
				return nil, err
			}
			finalQueued = true
			return nil, nil
		}

		// Message entered model context immediately ("started" / "steered") or was
		// already consumed from the queue before our write transaction ran.
		if _, err := tx.MailboxDelivery.WithContext(persistCtx).
			Where(tx.MailboxDelivery.SessionID.Eq(targetSID), tx.MailboxDelivery.MessageID.In(msgIDs...)).
			UpdateSimple(tx.MailboxDelivery.OperationID.Value(opID)); err != nil {
			return nil, err
		}
		if _, err := tx.BotMessage.WithContext(persistCtx).
			Where(tx.BotMessage.ID.In(msgIDs...), tx.BotMessage.Status.Eq(string(BotMessageStatusPending))).
			UpdateSimple(
				tx.BotMessage.Status.Value(string(BotMessageStatusConsumed)),
				tx.BotMessage.DeliveredAt.Value(now),
				tx.BotMessage.ConsumedAt.Value(now),
			); err != nil {
			return nil, err
		}
		events := make([]dal.OutboxEvent, 0, len(batch))
		for _, m := range batch {
			if m.Status != string(BotMessageStatusPending) {
				continue
			}
			events = append(events, dal.OutboxEvent{
				Entity:   "bot_message",
				Action:   dal.ChangeActionStateChanged,
				EntityID: m.ID,
				Scope:    map[string]string{"swarm_id": m.SwarmID, "bot_id": m.ToBotID, "session_id": targetSID},
				Patch:    botMessageOutboxPatch{Status: string(BotMessageStatusConsumed)},
			})
		}
		return events, nil
	})
	cancelPersist()
	if uErr != nil {
		s.logger.Warn("mailbox: failed to update delivery receipt after submit",
			"message_ids", msgIDs, "session_id", targetSID, "err", uErr)
	} else {
		for _, m := range batch {
			if m.Status != string(BotMessageStatusPending) {
				continue
			}
			ts := now
			if finalQueued {
				m.QueuedAt = &ts
			} else if finalConsumed {
				m.Status = string(BotMessageStatusConsumed)
				m.DeliveredAt = &ts
				m.ConsumedAt = &ts
			}
		}
	}

	deliveredMap := make(map[string]*model.BotMessage, len(batch))
	for _, m := range batch {
		deliveredMap[m.ID] = m
	}
	outRow = triggerRow
	updated, triggerIncluded := deliveredMap[triggerRow.ID]
	if triggerIncluded {
		outRow = updated
	}
	disp := sub.Disposition
	return deliveryBatchResult{
		wokeSID:   &targetSID,
		wokeRID:   sub.RunID,
		disp:      &disp,
		delivered: deliveredMap,
		attempted: attempted,
	}, outRow, false, triggerIncluded
}

func isLeaderContextCanceled(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func resolveDeliveryOpID(msgID string, sub ports.RunSubmissionResult) string {
	if sub.Disposition == "queued" && sub.QueueItemID != nil {
		return *sub.QueueItemID
	}
	if sub.RunID != nil {
		return *sub.RunID
	}
	if sub.QueueItemID != nil {
		return *sub.QueueItemID
	}
	return msgID
}

// formatDeliveryText renders the `[mail:<kind>]` wakeup prompt submitted to
// the target session scheduler. When the message records a non-empty sender
// session, `from_session_id=<id>` is appended after `swarm_id=<id>` so clients
// can navigate directly back to the originating conversation while preserving
// compatibility with parsers that delimit `from=` before `msg_id=`.
func formatDeliveryText(row *model.BotMessage) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[mail:%s] from=%s msg_id=%s swarm_id=%s", row.Kind, row.FromBotID, row.ID, row.SwarmID)
	if row.FromSessionID != nil {
		if fromSID := strings.TrimSpace(*row.FromSessionID); fromSID != "" {
			b.WriteString(" from_session_id=")
			b.WriteString(fromSID)
		}
	}
	b.WriteByte('\n')
	b.WriteString(row.PayloadJSON)
	return b.String()
}

// formatBatchDeliveryText renders a single-message wake identically to
// formatDeliveryText (preserving full frontend compatibility) and wraps
// multiple coalesced messages under a `[mail:batch count=N]` header with
// structured per-message blocks.
func formatBatchDeliveryText(batch []*model.BotMessage) string {
	if len(batch) == 0 {
		return ""
	}
	if len(batch) == 1 {
		return formatDeliveryText(batch[0])
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[mail:batch count=%d]\n", len(batch))
	for i, row := range batch {
		if i > 0 {
			b.WriteString("\n---\n")
		}
		b.WriteString(formatDeliveryText(row))
	}
	return b.String()
}

func (s *Service) isDeliveryAlreadyClaimed(ctx context.Context, sessionID, messageID string) (bool, error) {
	_, err := s.db.ReaderQuery.MailboxDelivery.WithContext(ctx).
		Where(
			s.db.ReaderQuery.MailboxDelivery.SessionID.Eq(sessionID),
			s.db.ReaderQuery.MailboxDelivery.MessageID.Eq(messageID),
		).
		First()
	if err == nil {
		return true, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return false, err
}

// claimDeliveryBatch atomically selects up to maxBatch pending, wakeable
// (non-status), unclaimed bot_messages addressed to sessionID using a single
// SQLite NOT EXISTS query (immune to starvation by stale pending+claimed rows)
// and inserts their mailbox_deliveries receipt rows in one IMMEDIATE write tx.
func (s *Service) claimDeliveryBatch(
	ctx context.Context,
	sessionID string,
	triggerRow *model.BotMessage,
	maxBatch int,
) ([]*model.BotMessage, bool, error) {
	if maxBatch <= 0 {
		maxBatch = DefaultMaxDeliveryBatchSize
	}
	now := s.db.NowISO()
	var (
		claimed        []*model.BotMessage
		alreadyHandled bool
	)
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		// 1. Check whether triggerRow was already claimed by a prior batch.
		_, qErr := tx.MailboxDelivery.WithContext(ctx).
			Where(tx.MailboxDelivery.SessionID.Eq(sessionID), tx.MailboxDelivery.MessageID.Eq(triggerRow.ID)).
			First()
		if qErr == nil {
			alreadyHandled = true
			return nil, nil
		}
		if !errors.Is(qErr, gorm.ErrRecordNotFound) {
			return nil, qErr
		}

		// 2. Skip waking if triggerRow was already consumed/delivered/expired.
		liveTrigger, tErr := tx.BotMessage.WithContext(ctx).
			Select(tx.BotMessage.Status).
			Where(tx.BotMessage.ID.Eq(triggerRow.ID)).
			First()
		if tErr == nil && liveTrigger.Status != string(BotMessageStatusPending) {
			alreadyHandled = true
			return nil, nil
		}
		if tErr != nil && !errors.Is(tErr, gorm.ErrRecordNotFound) {
			return nil, tErr
		}

		// 3. Collect up to maxBatch unclaimed pending wakeable messages directly
		// in SQLite via NOT EXISTS so stale claimed rows can never starve fresh ones.
		var batch []*model.BotMessage
		if pErr := tx.UnderlyingDB().WithContext(ctx).
			Model(&model.BotMessage{}).
			Where("to_session_id = ? AND status = ? AND kind <> ?", sessionID, string(BotMessageStatusPending), string(BotMessageKindStatus)).
			Where("NOT EXISTS (SELECT 1 FROM mailbox_deliveries md WHERE md.session_id = bot_messages.to_session_id AND md.message_id = bot_messages.id)").
			Order("created_at ASC, id ASC").
			Limit(maxBatch).
			Find(&batch).Error; pErr != nil {
			return nil, pErr
		}
		if len(batch) == 0 {
			alreadyHandled = true
			return nil, nil
		}

		opID := "claiming:" + batch[0].ID
		receipts := make([]*model.MailboxDelivery, len(batch))
		for i, m := range batch {
			receipts[i] = &model.MailboxDelivery{
				SessionID:   sessionID,
				MessageID:   m.ID,
				OperationID: opID,
				DeliveredAt: now,
			}
		}
		if cErr := tx.MailboxDelivery.WithContext(ctx).Create(receipts...); cErr != nil {
			if isUniqueConstraintError(cErr) {
				alreadyHandled = true
				return nil, nil
			}
			return nil, cErr
		}
		claimed = batch
		return nil, nil
	})
	return claimed, alreadyHandled, err
}

func isUniqueConstraintError(err error) bool {
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") || strings.Contains(msg, "constraint failed: primary key")
}

// releaseDeliveryBatch deletes provisional mailbox_deliveries claims under a
// detached short-timeout context so caller cancellation cannot leak claim rows.
func (s *Service) releaseDeliveryBatch(ctx context.Context, sessionID string, messageIDs []string) error {
	if len(messageIDs) == 0 {
		return nil
	}
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), deliveryPersistTimeout)
	defer cancel()
	return s.db.WriteTx(releaseCtx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		_, err := tx.MailboxDelivery.WithContext(releaseCtx).
			Where(
				tx.MailboxDelivery.SessionID.Eq(sessionID),
				tx.MailboxDelivery.MessageID.In(messageIDs...),
			).
			Delete()
		return nil, err
	})
}
