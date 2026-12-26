package routing

import (
	"context"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
)

const receiptPersistTimeout = 5 * time.Second

// DeliveryReceiptOutcome describes the persisted three-stage state transition
// committed by PersistSubmittedBotMessageReceipt.
type DeliveryReceiptOutcome struct {
	Queued   bool
	Consumed bool
	Now      string
}

type botMessageReceiptPatch struct {
	Status   string  `json:"status"`
	QueuedAt *string `json:"queued_at,omitempty"`
}

// ResolveDeliveryOperationID selects the canonical mailbox_deliveries
// operation_id for a scheduler submission: queue_item_id when queued, else
// run_id, falling back to messageID.
func ResolveDeliveryOperationID(messageID string, sub ports.RunSubmissionResult) string {
	if (sub.Disposition == "queued" || sub.Disposition == "interrupting") && sub.QueueItemID != nil && strings.TrimSpace(*sub.QueueItemID) != "" {
		return strings.TrimSpace(*sub.QueueItemID)
	}
	if sub.RunID != nil && strings.TrimSpace(*sub.RunID) != "" {
		return strings.TrimSpace(*sub.RunID)
	}
	if sub.QueueItemID != nil && strings.TrimSpace(*sub.QueueItemID) != "" {
		return strings.TrimSpace(*sub.QueueItemID)
	}
	return messageID
}

// BotMessageOutboxScope constructs the Outbox scope map for a bot_messages row,
// omitting swarm_id when the message is pure point-to-point mail.
func BotMessageOutboxScope(msg *model.BotMessage, fallbackSessionID string) map[string]string {
	scope := map[string]string{"bot_id": msg.ToBotID}
	if msg.SwarmID != nil && strings.TrimSpace(*msg.SwarmID) != "" {
		scope["swarm_id"] = strings.TrimSpace(*msg.SwarmID)
	}
	if msg.ToSessionID != nil && strings.TrimSpace(*msg.ToSessionID) != "" {
		scope["session_id"] = strings.TrimSpace(*msg.ToSessionID)
	} else if strings.TrimSpace(fallbackSessionID) != "" {
		scope["session_id"] = strings.TrimSpace(fallbackSessionID)
	}
	return scope
}

// PersistSubmittedBotMessageReceipt atomically updates mailbox_deliveries and
// bot_messages after RunSchedulerPort.SubmitMessage succeeds, enforcing the
// three-stage delivery invariant shared by Mailbox and Delegate wakes:
//   - When the wake was queued in run_queue_items and is still waiting, keep
//     bot_messages.status='pending' and stamp queued_at + operation_id=queue_item_id.
//   - When the queue item was already cancelled, drop the provisional claim so
//     the message remains unread.
//   - When the message entered a run immediately ("started"/"steered") or the
//     queue item was already consumed/injected, mark status='consumed' with
//     delivered_at and consumed_at.
func PersistSubmittedBotMessageReceipt(
	ctx context.Context,
	db *dal.DBPair,
	targetSID string,
	batch []*model.BotMessage,
	sub ports.RunSubmissionResult,
) (DeliveryReceiptOutcome, error) {
	if db == nil || len(batch) == 0 {
		return DeliveryReceiptOutcome{}, nil
	}
	msgIDs := make([]string, len(batch))
	for i, m := range batch {
		msgIDs[i] = m.ID
	}
	opID := ResolveDeliveryOperationID(batch[0].ID, sub)
	now := db.NowISO()
	isQueued := sub.Disposition == "queued" || sub.Disposition == "interrupting"

	out := DeliveryReceiptOutcome{Now: now}
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), receiptPersistTimeout)
	defer cancel()

	err := db.WriteTx(persistCtx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		upsertDeliveries := func(operationID string) error {
			if strings.TrimSpace(targetSID) == "" {
				return nil
			}
			for _, id := range msgIDs {
				_, qErr := tx.MailboxDelivery.WithContext(persistCtx).
					Where(
						tx.MailboxDelivery.SessionID.Eq(targetSID),
						tx.MailboxDelivery.MessageID.Eq(id),
					).
					First()
				if errors.Is(qErr, gorm.ErrRecordNotFound) {
					if cErr := tx.MailboxDelivery.WithContext(persistCtx).Create(&model.MailboxDelivery{
						SessionID:   targetSID,
						MessageID:   id,
						OperationID: operationID,
						DeliveredAt: now,
					}); cErr != nil {
						return cErr
					}
					continue
				}
				if qErr != nil {
					return qErr
				}
				if _, uErr := tx.MailboxDelivery.WithContext(persistCtx).
					Where(
						tx.MailboxDelivery.SessionID.Eq(targetSID),
						tx.MailboxDelivery.MessageID.Eq(id),
					).
					UpdateSimple(
						tx.MailboxDelivery.OperationID.Value(operationID),
						tx.MailboxDelivery.DeliveredAt.Value(now),
					); uErr != nil {
					return uErr
				}
			}
			return nil
		}

		if isQueued && sub.QueueItemID != nil && strings.TrimSpace(*sub.QueueItemID) != "" {
			qid := strings.TrimSpace(*sub.QueueItemID)
			qRow, qErr := tx.RunQueueItem.WithContext(persistCtx).Where(tx.RunQueueItem.ID.Eq(qid)).First()
			switch {
			case qErr == nil && qRow != nil && (qRow.Status == "consumed" || qRow.Status == "injected"):
				out.Consumed = true
			case errors.Is(qErr, gorm.ErrRecordNotFound) || (qErr == nil && qRow != nil && qRow.Status == "cancelled"):
				if _, dErr := tx.MailboxDelivery.WithContext(persistCtx).
					Where(tx.MailboxDelivery.SessionID.Eq(targetSID), tx.MailboxDelivery.MessageID.In(msgIDs...)).
					Delete(); dErr != nil {
					return nil, dErr
				}
				return nil, nil
			case qErr != nil:
				return nil, qErr
			default:
				if err := upsertDeliveries(qid); err != nil {
					return nil, err
				}
				if _, err := tx.BotMessage.WithContext(persistCtx).
					Where(tx.BotMessage.ID.In(msgIDs...), tx.BotMessage.Status.Eq("pending")).
					UpdateSimple(tx.BotMessage.QueuedAt.Value(now)); err != nil {
					return nil, err
				}
				out.Queued = true
				events := make([]dal.OutboxEvent, 0, len(batch))
				for _, m := range batch {
					if m.Status != "pending" {
						continue
					}
					ts := now
					events = append(events, dal.OutboxEvent{
						Entity:   "bot_message",
						Action:   dal.ChangeActionUpdated,
						EntityID: m.ID,
						Scope:    BotMessageOutboxScope(m, targetSID),
						Patch:    botMessageReceiptPatch{Status: "pending", QueuedAt: &ts},
					})
				}
				return events, nil
			}
		} else if !isQueued {
			out.Consumed = true
		} else {
			if err := upsertDeliveries(opID); err != nil {
				return nil, err
			}
			if _, err := tx.BotMessage.WithContext(persistCtx).
				Where(tx.BotMessage.ID.In(msgIDs...), tx.BotMessage.Status.Eq("pending")).
				UpdateSimple(tx.BotMessage.QueuedAt.Value(now)); err != nil {
				return nil, err
			}
			out.Queued = true
			return nil, nil
		}

		if err := upsertDeliveries(opID); err != nil {
			return nil, err
		}
		if _, err := tx.BotMessage.WithContext(persistCtx).
			Where(tx.BotMessage.ID.In(msgIDs...), tx.BotMessage.Status.Eq("pending")).
			UpdateSimple(
				tx.BotMessage.Status.Value("consumed"),
				tx.BotMessage.DeliveredAt.Value(now),
				tx.BotMessage.ConsumedAt.Value(now),
			); err != nil {
			return nil, err
		}
		events := make([]dal.OutboxEvent, 0, len(batch))
		for _, m := range batch {
			if m.Status != "pending" {
				continue
			}
			events = append(events, dal.OutboxEvent{
				Entity:   "bot_message",
				Action:   dal.ChangeActionStateChanged,
				EntityID: m.ID,
				Scope:    BotMessageOutboxScope(m, targetSID),
				Patch:    botMessageReceiptPatch{Status: "consumed"},
			})
		}
		return events, nil
	})
	if err != nil {
		return out, err
	}
	for _, m := range batch {
		if m.Status != "pending" {
			continue
		}
		ts := now
		if out.Queued {
			m.QueuedAt = &ts
		} else if out.Consumed {
			m.Status = "consumed"
			m.DeliveredAt = &ts
			m.ConsumedAt = &ts
		}
	}
	return out, nil
}
