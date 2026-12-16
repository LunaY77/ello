package orchestrate

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func (s *MailboxService) deliverViaScheduler(ctx context.Context, row *model.BotMessage) (*string, *string, *string, *model.BotMessage) {
	if s.scheduler == nil || row.ToSessionID == nil || *row.ToSessionID == "" {
		return nil, nil, nil, row
	}
	targetSID := *row.ToSessionID
	claimed, err := s.claimDelivery(ctx, targetSID, row.ID, "claiming:"+row.ID)
	if err != nil || !claimed {
		d := "already_delivered"
		return &targetSID, nil, &d, row
	}
	sub, err := s.scheduler.SubmitMessage(ctx, RunSubmissionRequest{
		SessionID:    targetSID,
		InputID:      "bmsg:" + row.ID,
		Text:         fmt.Sprintf("[mail:%s] from=%s msg_id=%s swarm_id=%s\n%s", row.Kind, row.FromBotID, row.ID, row.SwarmID, row.PayloadJSON),
		SourceKind:   "mailbox",
		TriggerKind:  "mailbox_wake",
		DeliveryMode: "auto",
		SwarmID:      &row.SwarmID,
		DispatchID:   row.DispatchID,
		Traceparent:  row.Traceparent,
		Tracestate:   row.Tracestate,
	})
	if err != nil {
		_ = s.releaseDelivery(ctx, targetSID, row.ID)
		if errors.Is(err, errno.ServerDraining) {
			d := "deferred_draining"
			return nil, nil, &d, row
		}
		d := "failed"
		return nil, nil, &d, row
	}
	opID := resolveDeliveryOpID(row.ID, sub)
	now := s.db.NowISO()
	_ = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		_, _ = tx.MailboxDelivery.WithContext(ctx).
			Where(tx.MailboxDelivery.SessionID.Eq(targetSID), tx.MailboxDelivery.MessageID.Eq(row.ID)).
			UpdateSimple(tx.MailboxDelivery.OperationID.Value(opID))
		if row.Status == string(BotMessageStatusPending) {
			_, _ = tx.BotMessage.WithContext(ctx).
				Where(tx.BotMessage.ID.Eq(row.ID), tx.BotMessage.Status.Eq(string(BotMessageStatusPending))).
				UpdateSimple(
					tx.BotMessage.Status.Value(string(BotMessageStatusDelivered)),
					tx.BotMessage.DeliveredAt.Value(now),
				)
			row.Status = string(BotMessageStatusDelivered)
			row.DeliveredAt = &now
		}
		return nil, nil
	})
	disp := sub.Disposition
	return &targetSID, sub.RunID, &disp, row
}

func resolveDeliveryOpID(msgID string, sub RunSubmissionResult) string {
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

func (s *MailboxService) claimDelivery(ctx context.Context, sessionID, messageID, opID string) (bool, error) {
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
		if err := tx.MailboxDelivery.WithContext(ctx).Create(&model.MailboxDelivery{
			SessionID:   sessionID,
			MessageID:   messageID,
			OperationID: opID,
			DeliveredAt: now,
		}); err != nil {
			return nil, nil
		}
		claimed = true
		return nil, nil
	})
	return claimed, err
}

func (s *MailboxService) releaseDelivery(ctx context.Context, sessionID, messageID string) error {
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		_, err := tx.MailboxDelivery.WithContext(ctx).
			Where(tx.MailboxDelivery.SessionID.Eq(sessionID), tx.MailboxDelivery.MessageID.Eq(messageID)).
			Delete()
		return nil, err
	})
}
