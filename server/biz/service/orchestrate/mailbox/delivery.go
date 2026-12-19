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

type deliveryBatchResult struct {
	wokeSID   *string
	wokeRID   *string
	disp      *string
	delivered map[string]*model.BotMessage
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
//   - If a leader cancels before claiming or if a burst exceeds the per-batch
//     ceiling (DefaultMaxDeliveryBatchSize), remaining followers seamlessly
//     start a new cycle so zero messages are dropped.
//   - A unique-key conflict or already-claimed delivery cleanly reports
//     "already_delivered" without re-submitting to the scheduler.
//   - Genuine SQLite/DB errors are logged and reported as "delivery_error"
//     rather than masquerading as "already_delivered".
//   - If SubmitMessage fails, every claim row in the batch is atomically
//     released so a subsequent retry or inbox sweep can deliver the messages.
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
			return s.runDeliveryBatchLeader(ctx, targetSID, row, cycle)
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
) (*string, *string, *string, *model.BotMessage) {
	if s.coalesceWindow > 0 {
		timer := time.NewTimer(s.coalesceWindow)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			s.detachBatchCycle(targetSID, cycle)
			cycle.aborted = true
			close(cycle.done)
			return nil, nil, nil, triggerRow
		case <-s.waitMu.closedCh:
			timer.Stop()
			s.detachBatchCycle(targetSID, cycle)
			cycle.aborted = true
			close(cycle.done)
			return nil, nil, nil, triggerRow
		}
		timer.Stop()
	}

	// Detach BEFORE claiming in SQLite so any message persisted concurrently
	// after our claim starts a fresh cycle instead of joining a completed one.
	s.detachBatchCycle(targetSID, cycle)

	res, outRow := s.executeDeliveryBatch(ctx, targetSID, triggerRow)
	cycle.res = res
	close(cycle.done)
	return res.wokeSID, res.wokeRID, res.disp, outRow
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
) (deliveryBatchResult, *model.BotMessage) {
	batch, alreadyHandled, err := s.claimDeliveryBatch(ctx, targetSID, triggerRow, DefaultMaxDeliveryBatchSize)
	if err != nil {
		s.logger.Error("mailbox: failed to claim delivery batch in SQLite",
			"message_id", triggerRow.ID, "session_id", targetSID, "err", err)
		d := "delivery_error"
		return deliveryBatchResult{disp: &d}, triggerRow
	}
	if alreadyHandled || len(batch) == 0 {
		d := "already_delivered"
		return deliveryBatchResult{wokeSID: &targetSID, disp: &d}, triggerRow
	}

	msgIDs := make([]string, len(batch))
	for i, m := range batch {
		msgIDs[i] = m.ID
	}
	first := batch[0]
	inputID := "bmsg:" + first.ID
	if len(batch) > 1 {
		inputID = "bmsg_batch:" + first.ID
	}

	sub, err := s.scheduler.SubmitMessage(ctx, ports.RunSubmissionRequest{
		SessionID:    targetSID,
		InputID:      inputID,
		Text:         formatBatchDeliveryText(batch),
		SourceKind:   "mailbox",
		TriggerKind:  "mailbox_wake",
		DeliveryMode: "auto",
		SwarmID:      &first.SwarmID,
		DispatchID:   first.DispatchID,
		Traceparent:  first.Traceparent,
		Tracestate:   first.Tracestate,
	})
	if err != nil {
		if relErr := s.releaseDeliveryBatch(ctx, targetSID, msgIDs); relErr != nil {
			s.logger.Warn("mailbox: failed to release delivery batch claims after submit error",
				"message_ids", msgIDs, "session_id", targetSID, "err", relErr)
		}
		if errors.Is(err, errno.ServerDraining) {
			d := "deferred_draining"
			return deliveryBatchResult{disp: &d}, triggerRow
		}
		s.logger.Warn("mailbox: scheduler submit failed for message batch",
			"message_ids", msgIDs, "session_id", targetSID, "err", err)
		d := "failed"
		return deliveryBatchResult{disp: &d}, triggerRow
	}

	opID := resolveDeliveryOpID(first.ID, sub)
	now := s.db.NowISO()
	if uErr := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, err := tx.MailboxDelivery.WithContext(ctx).
			Where(tx.MailboxDelivery.SessionID.Eq(targetSID), tx.MailboxDelivery.MessageID.In(msgIDs...)).
			UpdateSimple(tx.MailboxDelivery.OperationID.Value(opID)); err != nil {
			return nil, err
		}
		if _, err := tx.BotMessage.WithContext(ctx).
			Where(tx.BotMessage.ID.In(msgIDs...), tx.BotMessage.Status.Eq(string(BotMessageStatusPending))).
			UpdateSimple(
				tx.BotMessage.Status.Value(string(BotMessageStatusDelivered)),
				tx.BotMessage.DeliveredAt.Value(now),
			); err != nil {
			return nil, err
		}
		return nil, nil
	}); uErr != nil {
		s.logger.Warn("mailbox: failed to update delivery receipt after submit",
			"message_ids", msgIDs, "session_id", targetSID, "err", uErr)
	} else {
		for _, m := range batch {
			if m.Status == string(BotMessageStatusPending) {
				m.Status = string(BotMessageStatusDelivered)
				ts := now
				m.DeliveredAt = &ts
			}
		}
	}

	deliveredMap := make(map[string]*model.BotMessage, len(batch))
	for _, m := range batch {
		deliveredMap[m.ID] = m
	}
	outRow := triggerRow
	if updated, ok := deliveredMap[triggerRow.ID]; ok {
		outRow = updated
	}
	disp := sub.Disposition
	return deliveryBatchResult{
		wokeSID:   &targetSID,
		wokeRID:   sub.RunID,
		disp:      &disp,
		delivered: deliveredMap,
	}, outRow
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
// (non-status), unclaimed bot_messages addressed to sessionID and inserts their
// mailbox_deliveries receipt rows in one SQLite IMMEDIATE write transaction.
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

		// 2. Collect pending wakeable (non-status) messages for this target session.
		pendingRows, pErr := tx.BotMessage.WithContext(ctx).
			Where(
				tx.BotMessage.ToSessionID.Eq(sessionID),
				tx.BotMessage.Status.Eq(string(BotMessageStatusPending)),
				tx.BotMessage.Kind.Neq(string(BotMessageKindStatus)),
			).
			Order(tx.BotMessage.CreatedAt.Asc(), tx.BotMessage.ID.Asc()).
			Limit(maxBatch * 2).
			Find()
		if pErr != nil {
			return nil, pErr
		}
		if len(pendingRows) == 0 {
			alreadyHandled = true
			return nil, nil
		}

		candIDs := make([]string, len(pendingRows))
		for i, r := range pendingRows {
			candIDs[i] = r.ID
		}
		existingDeliveries, dErr := tx.MailboxDelivery.WithContext(ctx).
			Select(tx.MailboxDelivery.MessageID).
			Where(
				tx.MailboxDelivery.SessionID.Eq(sessionID),
				tx.MailboxDelivery.MessageID.In(candIDs...),
			).
			Find()
		if dErr != nil {
			return nil, dErr
		}
		claimedSet := make(map[string]struct{}, len(existingDeliveries))
		for _, ed := range existingDeliveries {
			claimedSet[ed.MessageID] = struct{}{}
		}

		batch := make([]*model.BotMessage, 0, min(maxBatch, len(pendingRows)))
		for _, r := range pendingRows {
			if _, seen := claimedSet[r.ID]; seen {
				continue
			}
			batch = append(batch, r)
			if len(batch) >= maxBatch {
				break
			}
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

func (s *Service) releaseDeliveryBatch(ctx context.Context, sessionID string, messageIDs []string) error {
	if len(messageIDs) == 0 {
		return nil
	}
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		_, err := tx.MailboxDelivery.WithContext(ctx).
			Where(
				tx.MailboxDelivery.SessionID.Eq(sessionID),
				tx.MailboxDelivery.MessageID.In(messageIDs...),
			).
			Delete()
		return nil, err
	})
}
