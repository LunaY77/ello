package mailbox

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// deliverViaScheduler claims idempotent delivery for (toSessionID, msgID) in
// mailbox_deliveries before waking the target session via RunSchedulerPort.
//
// Error-handling invariant:
//   - A unique-key conflict (row already present) cleanly reports
//     "already_delivered" without re-submitting to the scheduler.
//   - Genuine SQLite/DB errors are logged and reported as "delivery_error"
//     rather than falsely masquerading as "already_delivered".
//   - If SubmitMessage fails, the claim row is released so a subsequent retry
//     or inbox sweep can deliver the message.
func (s *Service) deliverViaScheduler(ctx context.Context, row *model.BotMessage) (*string, *string, *string, *model.BotMessage) {
	if s.scheduler == nil || row.ToSessionID == nil || *row.ToSessionID == "" {
		return nil, nil, nil, row
	}
	targetSID := *row.ToSessionID
	claimed, err := s.claimDelivery(ctx, targetSID, row.ID, "claiming:"+row.ID)
	if err != nil {
		s.logger.Error("mailbox: failed to claim delivery in SQLite",
			"message_id", row.ID, "session_id", targetSID, "err", err)
		d := "delivery_error"
		return nil, nil, &d, row
	}
	if !claimed {
		d := "already_delivered"
		return &targetSID, nil, &d, row
	}

	sub, err := s.scheduler.SubmitMessage(ctx, ports.RunSubmissionRequest{
		SessionID:    targetSID,
		InputID:      "bmsg:" + row.ID,
		Text:         formatDeliveryText(row),
		SourceKind:   "mailbox",
		TriggerKind:  "mailbox_wake",
		DeliveryMode: "auto",
		SwarmID:      &row.SwarmID,
		DispatchID:   row.DispatchID,
		Traceparent:  row.Traceparent,
		Tracestate:   row.Tracestate,
	})
	if err != nil {
		if relErr := s.releaseDelivery(ctx, targetSID, row.ID); relErr != nil {
			s.logger.Warn("mailbox: failed to release delivery claim after submit error",
				"message_id", row.ID, "session_id", targetSID, "err", relErr)
		}
		if errors.Is(err, errno.ServerDraining) {
			d := "deferred_draining"
			return nil, nil, &d, row
		}
		s.logger.Warn("mailbox: scheduler submit failed for message",
			"message_id", row.ID, "session_id", targetSID, "err", err)
		d := "failed"
		return nil, nil, &d, row
	}

	opID := resolveDeliveryOpID(row.ID, sub)
	now := s.db.NowISO()
	if uErr := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, err := tx.MailboxDelivery.WithContext(ctx).
			Where(tx.MailboxDelivery.SessionID.Eq(targetSID), tx.MailboxDelivery.MessageID.Eq(row.ID)).
			UpdateSimple(tx.MailboxDelivery.OperationID.Value(opID)); err != nil {
			return nil, err
		}
		if row.Status == string(BotMessageStatusPending) {
			if _, err := tx.BotMessage.WithContext(ctx).
				Where(tx.BotMessage.ID.Eq(row.ID), tx.BotMessage.Status.Eq(string(BotMessageStatusPending))).
				UpdateSimple(
					tx.BotMessage.Status.Value(string(BotMessageStatusDelivered)),
					tx.BotMessage.DeliveredAt.Value(now),
				); err != nil {
				return nil, err
			}
			row.Status = string(BotMessageStatusDelivered)
			row.DeliveredAt = &now
		}
		return nil, nil
	}); uErr != nil {
		s.logger.Warn("mailbox: failed to update delivery receipt after submit",
			"message_id", row.ID, "session_id", targetSID, "err", uErr)
	}
	disp := sub.Disposition
	return &targetSID, sub.RunID, &disp, row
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

// claimDelivery attempts to insert a unique (session_id, message_id) receipt.
// It returns (false, nil) strictly when a receipt already exists or hits a
// unique constraint race; all other SQLite errors are propagated to the caller.
func (s *Service) claimDelivery(ctx context.Context, sessionID, messageID, opID string) (bool, error) {
	now := s.db.NowISO()
	claimed := false
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		_, qErr := tx.MailboxDelivery.WithContext(ctx).
			Where(tx.MailboxDelivery.SessionID.Eq(sessionID), tx.MailboxDelivery.MessageID.Eq(messageID)).
			First()
		if qErr == nil {
			return nil, nil
		}
		if !errors.Is(qErr, gorm.ErrRecordNotFound) {
			return nil, qErr
		}
		if cErr := tx.MailboxDelivery.WithContext(ctx).Create(&model.MailboxDelivery{
			SessionID:   sessionID,
			MessageID:   messageID,
			OperationID: opID,
			DeliveredAt: now,
		}); cErr != nil {
			if isUniqueConstraintError(cErr) {
				return nil, nil
			}
			return nil, cErr
		}
		claimed = true
		return nil, nil
	})
	return claimed, err
}

func isUniqueConstraintError(err error) bool {
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") || strings.Contains(msg, "constraint failed: primary key")
}

func (s *Service) releaseDelivery(ctx context.Context, sessionID, messageID string) error {
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		_, err := tx.MailboxDelivery.WithContext(ctx).
			Where(tx.MailboxDelivery.SessionID.Eq(sessionID), tx.MailboxDelivery.MessageID.Eq(messageID)).
			Delete()
		return nil, err
	})
}
