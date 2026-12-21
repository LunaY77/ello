package mailbox

// Queue visibility projection and inline-consumption queue cancellation helpers
// for the three-stage mailbox delivery state machine (pending -> queued -> consumed).
//
// Invariants:
//   - While a mailbox message is queued in run_queue_items (`status == "pending"`
//     and `queued_at != nil`), `ello mail inbox` surfaces it with
//     `delivery_state = "queued"`, `queued_reason = "session_busy"`, and the
//     bound `queue_item_id` (`rqi_...`) resolved from `mailbox_deliveries`.
//   - If an agent explicitly consumes a queued message via `ello mail inbox
//     --consume` / `--mark-consumed`, any pending `run_queue_item` whose linked
//     messages are now all consumed is cancelled immediately so the turn ending
//     never triggers a duplicate wake.

import (
	"context"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/constants"
)

const queuedReasonSessionBusy = "session_busy"

// lookupQueueItemIDsForMessages batch-loads bound `rqi_...` queue item IDs from
// mailbox_deliveries for the supplied bot_messages rows in a single query.
func (s *Service) lookupQueueItemIDsForMessages(ctx context.Context, rows []*model.BotMessage) map[string]string {
	if s == nil || s.db == nil || len(rows) == 0 {
		return nil
	}
	msgIDs := make([]string, 0, len(rows))
	for _, r := range rows {
		if r == nil || r.Status == string(BotMessageStatusConsumed) || r.Status == string(BotMessageStatusExpired) {
			continue
		}
		if r.QueuedAt != nil && strings.TrimSpace(*r.QueuedAt) != "" {
			msgIDs = append(msgIDs, r.ID)
		}
	}
	if len(msgIDs) == 0 {
		return nil
	}
	md := s.db.ReaderQuery.MailboxDelivery
	deliveries, err := md.WithContext(ctx).Where(md.MessageID.In(msgIDs...)).Find()
	if err != nil || len(deliveries) == 0 {
		return nil
	}
	out := make(map[string]string, len(deliveries))
	for _, d := range deliveries {
		if d == nil {
			continue
		}
		opID := strings.TrimSpace(d.OperationID)
		if strings.HasPrefix(opID, constants.PrefixRunQueue) {
			out[d.MessageID] = opID
		}
	}
	return out
}

// cancelSupersededQueueItemsForConsumedMessages cancels any pending wake
// `run_queue_items` bound to consumedMessageIDs once every message linked to
// that queue item has reached a consumed/expired state.
func (s *Service) cancelSupersededQueueItemsForConsumedMessages(
	ctx context.Context,
	sessionID string,
	consumedMessageIDs []string,
) {
	cleanSID := strings.TrimSpace(sessionID)
	if s == nil || s.db == nil || cleanSID == "" || len(consumedMessageIDs) == 0 {
		return
	}
	md := s.db.ReaderQuery.MailboxDelivery
	deliveries, err := md.WithContext(ctx).
		Where(md.SessionID.Eq(cleanSID), md.MessageID.In(consumedMessageIDs...)).
		Find()
	if err != nil || len(deliveries) == 0 {
		return
	}
	queueIDs := make(map[string]struct{})
	for _, d := range deliveries {
		if d == nil {
			continue
		}
		opID := strings.TrimSpace(d.OperationID)
		if strings.HasPrefix(opID, constants.PrefixRunQueue) {
			queueIDs[opID] = struct{}{}
		}
	}
	if len(queueIDs) == 0 {
		return
	}

	qCanceller, hasCanceller := s.scheduler.(ports.QueueCancelPort)
	for qid := range queueIDs {
		if s.queueItemHasRemainingUnreadMessages(ctx, cleanSID, qid) {
			continue
		}
		if hasCanceller {
			if cErr := qCanceller.CancelQueueItem(ctx, cleanSID, qid); cErr != nil {
				s.logger.Warn("mailbox: failed to cancel superseded queue item after inbox mark-consumed",
					"session_id", cleanSID, "queue_item_id", qid, "err", cErr)
			}
			continue
		}
		// Fallback for unit tests wiring a stub scheduler without QueueCancelPort:
		// cancel the pending run_queue_item directly in SQLite.
		now := s.db.NowISO()
		_ = s.db.WriteTx(context.WithoutCancel(ctx), func(tx *query.Query) ([]dal.OutboxEvent, error) {
			_, _ = tx.RunQueueItem.WithContext(ctx).
				Where(
					tx.RunQueueItem.ID.Eq(qid),
					tx.RunQueueItem.SessionID.Eq(cleanSID),
					tx.RunQueueItem.Status.In("queued", "steering"),
				).
				UpdateSimple(
					tx.RunQueueItem.Status.Value("cancelled"),
					tx.RunQueueItem.UpdatedAt.Value(now),
				)
			return nil, nil
		})
	}
}

func (s *Service) queueItemHasRemainingUnreadMessages(ctx context.Context, sessionID, queueItemID string) bool {
	var unreadCount int64
	if err := s.db.ReaderDB.WithContext(ctx).
		Table("mailbox_deliveries AS md").
		Joins("JOIN bot_messages AS bm ON bm.id = md.message_id").
		Where("md.session_id = ? AND md.operation_id = ? AND bm.status IN ?", sessionID, queueItemID, []string{
			string(BotMessageStatusPending),
			string(BotMessageStatusDelivered),
		}).
		Count(&unreadCount).Error; err != nil {
		// Fail closed: keep the queue item if we cannot verify unread count.
		return true
	}
	return unreadCount > 0
}
