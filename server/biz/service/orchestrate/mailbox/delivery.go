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
	"github.com/LunaY77/ello/server/biz/service/orchestrate/routing"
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

// deliverViaScheduler delivers the first arrival on an idle target session
// immediately (zero upfront coalesce delay) while keeping a per-session
// delivery cycle active for the duration of the in-flight submission. Any
// concurrent messages arriving while that submission is in flight wait for the
// cycle to finish and are then claimed together in a single coalesced batch.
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
	}
	res, outRow, leaderCancelled, doneForTrigger := s.executeDeliveryBatch(ctx, targetSID, triggerRow)
	s.detachBatchCycle(targetSID, cycle)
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
	// Preserve any non-empty DispatchID present in the coalesced batch
	// (preferring task messages) so batching never drops dispatch attribution.
	var submitDispatchID *string
	for _, m := range batch {
		if m.DispatchID == nil || strings.TrimSpace(*m.DispatchID) == "" {
			continue
		}
		if BotMessageKind(m.Kind) == BotMessageKindTask {
			submitDispatchID = m.DispatchID
			break
		}
		if submitDispatchID == nil {
			submitDispatchID = m.DispatchID
		}
	}

	sub, err := s.scheduler.SubmitMessage(ctx, ports.RunSubmissionRequest{
		SessionID:    targetSID,
		InputID:      inputID,
		Text:         formatBatchDeliveryText(batch),
		SourceKind:   "mailbox",
		TriggerKind:  triggerKind,
		DeliveryMode: "auto",
		DispatchID:   submitDispatchID,
		Traceparent:  first.Traceparent,
		Tracestate:   first.Tracestate,
	})
	if err != nil {
		if relErr := s.releaseDeliveryBatch(ctx, targetSID, msgIDs); relErr != nil {
			s.logger.Warn("mailbox: failed to release delivery batch claims after submit error",
				"message_ids", msgIDs, "session_id", targetSID, "err", relErr)
		}
		if !errors.Is(err, errno.ServiceUnavailable) && isLeaderContextCanceled(ctx, err) {
			return deliveryBatchResult{}, triggerRow, true, true
		}
		if errors.Is(err, errno.ServiceUnavailable) {
			d := "deferred_draining"
			return deliveryBatchResult{disp: &d, attempted: attempted, failed: true}, triggerRow, false, true
		}
		s.logger.Warn("mailbox: scheduler submit failed for message batch",
			"message_ids", msgIDs, "session_id", targetSID, "err", err)
		d := "failed"
		return deliveryBatchResult{disp: &d, attempted: attempted, failed: true}, triggerRow, false, true
	}

	if _, uErr := routing.PersistSubmittedBotMessageReceipt(ctx, s.db, targetSID, batch, sub); uErr != nil {
		s.logger.Warn("mailbox: failed to update delivery receipt after submit",
			"message_ids", msgIDs, "session_id", targetSID, "err", uErr)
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

// formatDeliveryText renders the `[mail:<kind>]` wakeup prompt submitted to
// the target session scheduler.
func formatDeliveryText(row *model.BotMessage) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[mail:%s] from=%s msg_id=%s", row.Kind, row.FromBotID, row.ID)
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
// formatDeliveryText and wraps multiple coalesced messages under a
// `[mail:batch count=N]` header with structured per-message blocks.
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
