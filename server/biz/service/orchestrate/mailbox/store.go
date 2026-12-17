package mailbox

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Transactional & idempotency invariants for Mailbox persistence:
//
//  1. Single-transaction reply+consume: persistReplyAndConsumeOriginal marks
//     the original question consumed AND creates the reply row inside one
//     SQLite IMMEDIATE write transaction, emitting both Outbox events atomically.
//  2. Deterministic same-turn deduplication: computeMailDedupeKey hashes the
//     canonical key-sorted JSON payload together with sender/receiver/run/thread
//     coordinates so retries within the same turn never duplicate messages.
//  3. Strict recipient scope check: verifyReplyScope enforces that only the
//     intended recipient bot/session within the expected Swarm may reply.

type createMessageParams struct {
	messageID     string
	swarmID       string
	fromSessionID *string
	fromBotID     string
	toSessionID   *string
	toBotID       string
	threadID      *string
	kind          BotMessageKind
	payloadJSON   string
	dispatchID    *string
	traceparent   *string
	tracestate    *string
	hopCount      int64
	dedupeKey     *string
	awaitsAnswer  int64
}

func (s *Service) createMessageRow(ctx context.Context, p createMessageParams) (*model.BotMessage, error) {
	mid := p.messageID
	if mid == "" {
		var err error
		mid, err = constants.NewPrefixedID(constants.PrefixBotMessage)
		if err != nil {
			return nil, err
		}
	}
	now := s.db.NowISO()
	row := &model.BotMessage{
		ID:            mid,
		SwarmID:       p.swarmID,
		FromSessionID: p.fromSessionID,
		FromBotID:     p.fromBotID,
		ToSessionID:   p.toSessionID,
		ToBotID:       p.toBotID,
		ThreadID:      p.threadID,
		Kind:          string(p.kind),
		PayloadJSON:   p.payloadJSON,
		Status:        string(BotMessageStatusPending),
		DispatchID:    p.dispatchID,
		Traceparent:   p.traceparent,
		Tracestate:    p.tracestate,
		HopCount:      p.hopCount,
		DedupeKey:     p.dedupeKey,
		AwaitsAnswer:  p.awaitsAnswer,
		CreatedAt:     now,
	}
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.BotMessage.WithContext(ctx).Create(row); err != nil {
			return nil, err
		}
		scope := map[string]string{"swarm_id": p.swarmID, "bot_id": p.toBotID}
		if p.toSessionID != nil {
			scope["session_id"] = *p.toSessionID
		}
		return []dal.OutboxEvent{{
			Entity:   "bot_message",
			Action:   dal.ChangeActionCreated,
			EntityID: mid,
			Scope:    scope,
			Patch: botMessageOutboxPatch{
				Kind:     string(p.kind),
				Status:   string(BotMessageStatusPending),
				ThreadID: p.threadID,
			},
		}}, nil
	}); err != nil {
		return nil, err
	}
	return row, nil
}

func (s *Service) persistReplyAndConsumeOriginal(
	ctx context.Context,
	original *model.BotMessage,
	in MailReplyInput,
	payloadJSON string,
	hopCount int64,
) (*model.BotMessage, *model.BotMessage, error) {
	replyID, err := constants.NewPrefixedID(constants.PrefixBotMessage)
	if err != nil {
		return nil, nil, err
	}
	now := s.db.NowISO()
	var (
		replyRow     *model.BotMessage
		consumedOrig *model.BotMessage
	)
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		origRow, qErr := tx.BotMessage.WithContext(ctx).Where(tx.BotMessage.ID.Eq(original.ID)).First()
		if qErr != nil {
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return nil, errno.SwarmTargetNotFound.WithMessage(fmt.Sprintf("Bot message %q was not found.", original.ID))
			}
			return nil, qErr
		}
		events := make([]dal.OutboxEvent, 0, 2)
		if origRow.Status != string(BotMessageStatusConsumed) {
			deliveredAt := origRow.DeliveredAt
			if deliveredAt == nil {
				deliveredAt = &now
			}
			if _, uErr := tx.BotMessage.WithContext(ctx).
				Where(tx.BotMessage.ID.Eq(origRow.ID)).
				UpdateSimple(
					tx.BotMessage.Status.Value(string(BotMessageStatusConsumed)),
					tx.BotMessage.DeliveredAt.Value(*deliveredAt),
					tx.BotMessage.ConsumedAt.Value(now),
				); uErr != nil {
				return nil, uErr
			}
			origRow.Status = string(BotMessageStatusConsumed)
			origRow.DeliveredAt = deliveredAt
			origRow.ConsumedAt = &now
			origScope := map[string]string{"swarm_id": origRow.SwarmID, "bot_id": origRow.ToBotID}
			if origRow.ToSessionID != nil {
				origScope["session_id"] = *origRow.ToSessionID
			}
			events = append(events, dal.OutboxEvent{
				Entity:   "bot_message",
				Action:   dal.ChangeActionUpdated,
				EntityID: origRow.ID,
				Scope:    origScope,
				Patch:    botMessageOutboxPatch{Status: string(BotMessageStatusConsumed)},
			})
		}
		consumedOrig = origRow

		replyRow = &model.BotMessage{
			ID:            replyID,
			SwarmID:       origRow.SwarmID,
			FromSessionID: &in.FromSessionID,
			FromBotID:     in.FromBotID,
			ToSessionID:   origRow.FromSessionID,
			ToBotID:       origRow.FromBotID,
			ThreadID:      origRow.ThreadID,
			ReplyToMsgID:  &origRow.ID,
			Kind:          string(BotMessageKindReply),
			PayloadJSON:   payloadJSON,
			Status:        string(BotMessageStatusPending),
			DispatchID:    ports.CleanOptionalText(in.DispatchID),
			Traceparent:   ports.CleanOptionalText(in.Traceparent),
			Tracestate:    ports.CleanOptionalText(in.Tracestate),
			HopCount:      hopCount,
			AwaitsAnswer:  0,
			CreatedAt:     now,
		}
		if err := tx.BotMessage.WithContext(ctx).Create(replyRow); err != nil {
			return nil, err
		}
		replyScope := map[string]string{"swarm_id": replyRow.SwarmID, "bot_id": replyRow.ToBotID}
		if replyRow.ToSessionID != nil {
			replyScope["session_id"] = *replyRow.ToSessionID
		}
		events = append(events, dal.OutboxEvent{
			Entity:   "bot_message",
			Action:   dal.ChangeActionCreated,
			EntityID: replyID,
			Scope:    replyScope,
			Patch: botMessageOutboxPatch{
				Kind:         string(BotMessageKindReply),
				Status:       string(BotMessageStatusPending),
				ThreadID:     replyRow.ThreadID,
				ReplyToMsgID: &origRow.ID,
			},
		})
		return events, nil
	})
	return replyRow, consumedOrig, err
}

func (s *Service) markMessagesConsumed(ctx context.Context, ids []string) ([]*model.BotMessage, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	now := s.db.NowISO()
	var updated []*model.BotMessage
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		rows, qErr := tx.BotMessage.WithContext(ctx).Where(tx.BotMessage.ID.In(ids...)).Find()
		if qErr != nil {
			return nil, qErr
		}
		events := make([]dal.OutboxEvent, 0, len(rows))
		for _, r := range rows {
			if r.Status == string(BotMessageStatusConsumed) {
				continue
			}
			deliv := now
			if r.DeliveredAt != nil {
				deliv = *r.DeliveredAt
			}
			if _, uErr := tx.BotMessage.WithContext(ctx).
				Where(tx.BotMessage.ID.Eq(r.ID)).
				UpdateSimple(
					tx.BotMessage.Status.Value(string(BotMessageStatusConsumed)),
					tx.BotMessage.DeliveredAt.Value(deliv),
					tx.BotMessage.ConsumedAt.Value(now),
				); uErr != nil {
				return nil, uErr
			}
			r.Status = string(BotMessageStatusConsumed)
			r.DeliveredAt = &deliv
			r.ConsumedAt = &now
			updated = append(updated, r)
			scope := map[string]string{"swarm_id": r.SwarmID, "bot_id": r.ToBotID}
			if r.ToSessionID != nil {
				scope["session_id"] = *r.ToSessionID
			}
			events = append(events, dal.OutboxEvent{
				Entity:   "bot_message",
				Action:   dal.ChangeActionUpdated,
				EntityID: r.ID,
				Scope:    scope,
				Patch:    botMessageOutboxPatch{Status: string(BotMessageStatusConsumed)},
			})
		}
		return events, nil
	})
	return updated, err
}

func (s *Service) maxHopInThread(ctx context.Context, threadID string) (int64, error) {
	row, err := s.db.ReaderQuery.BotMessage.WithContext(ctx).
		Select(s.db.ReaderQuery.BotMessage.HopCount).
		Where(s.db.ReaderQuery.BotMessage.ThreadID.Eq(threadID)).
		Order(s.db.ReaderQuery.BotMessage.HopCount.Desc()).
		First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return row.HopCount, nil
}

func (s *Service) computeNextReplyHop(ctx context.Context, orig *model.BotMessage) (int64, error) {
	if orig.ThreadID != nil && *orig.ThreadID != "" {
		maxHop, err := s.maxHopInThread(ctx, *orig.ThreadID)
		if err != nil {
			return 0, err
		}
		return max(orig.HopCount, maxHop) + 1, nil
	}
	cnt, err := s.db.ReaderQuery.BotMessage.WithContext(ctx).
		Where(s.db.ReaderQuery.BotMessage.ReplyToMsgID.Eq(orig.ID)).
		Count()
	if err != nil {
		return 0, err
	}
	return orig.HopCount + cnt + 1, nil
}

func (s *Service) findByDedupeKey(ctx context.Context, dedupeKey string, activeOnly bool) (*model.BotMessage, bool, error) {
	q := s.db.ReaderQuery.BotMessage.WithContext(ctx).
		Where(s.db.ReaderQuery.BotMessage.DedupeKey.Eq(dedupeKey))
	if activeOnly {
		q = q.Where(s.db.ReaderQuery.BotMessage.Status.In(string(BotMessageStatusPending), string(BotMessageStatusDelivered)))
	}
	row, err := q.Order(s.db.ReaderQuery.BotMessage.CreatedAt.Desc()).First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return row, true, nil
}

func verifyReplyScope(original *model.BotMessage, fromBotID, fromSessionID string, expectedSwarmID *string) error {
	if expectedSwarmID != nil && strings.TrimSpace(*expectedSwarmID) != "" && original.SwarmID != strings.TrimSpace(*expectedSwarmID) {
		return errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Message %q belongs to swarm %q, not %q.", original.ID, original.SwarmID, *expectedSwarmID),
		)
	}
	if original.ToBotID != fromBotID {
		return errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Bot %q is not the recipient of message %q.", fromBotID, original.ID),
		)
	}
	if original.ToSessionID != nil && *original.ToSessionID != fromSessionID {
		return errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Session %q is not the recipient session of message %q.", fromSessionID, original.ID),
		)
	}
	return nil
}

func mergeBodyPayload(raw json.RawMessage, textKey, textVal string, requireNonEmpty bool) (json.RawMessage, error) {
	norm, err := ports.NormalizeJSONObject(raw, false)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(norm, &fields); err != nil {
		return nil, errno.ValidationError.WithMessage("payload must be a JSON object.")
	}
	if strings.TrimSpace(textVal) != "" {
		tb, err := ports.MarshalJSONNoEscape(textVal)
		if err != nil {
			return nil, err
		}
		fields[textKey] = json.RawMessage(tb)
	}
	if requireNonEmpty && len(fields) == 0 {
		return nil, errno.ValidationError.WithMessage("Provide non-empty 'body' or 'payload'.")
	}
	encoded, err := ports.MarshalJSONNoEscape(fields)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(encoded), nil
}

func computeMailDedupeKey(fromSID, toSID, kind, fromRunID string, dispatchID, threadID *string, payload json.RawMessage) string {
	disp := ""
	if dispatchID != nil {
		disp = *dispatchID
	}
	th := ""
	if threadID != nil {
		th = *threadID
	}
	canonical := canonicalizeFlatJSON(payload)
	raw := strings.Join([]string{fromSID, toSID, kind, fromRunID, disp, th, canonical}, "|")
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])[:32]
}

func canonicalizeFlatJSON(raw json.RawMessage) string {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return string(bytes.TrimSpace(raw))
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, _ := ports.MarshalJSONNoEscape(k)
		b.Write(kb)
		b.WriteByte(':')
		b.Write(bytes.TrimSpace(fields[k]))
	}
	b.WriteByte('}')
	return b.String()
}
