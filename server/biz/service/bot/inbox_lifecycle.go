package bot

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
)

// ExpireDue marks all pending inbox items whose expires_at <= cutoff as expired
// using RFC3339 time parsing (via dal.ParseISO) and atomic Outbox events.
func (s *InboxService) ExpireDue(ctx context.Context, cutoff *time.Time) (int, error) {
	nowTime := s.db.Now()
	if cutoff != nil {
		nowTime = cutoff.UTC()
	}
	nowISO := dal.FormatISO(nowTime)
	expired := 0

	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		pending, txErr := tx.InboxItem.WithContext(ctx).
			Where(tx.InboxItem.State.Eq(string(InboxStatePending)), tx.InboxItem.ExpiresAt.IsNotNull()).
			Find()
		if txErr != nil {
			return nil, txErr
		}
		var events []dal.OutboxEvent
		for _, row := range pending {
			if !isInboxExpired(row, nowTime) {
				continue
			}
			nextRev := row.Revision + 1
			if _, err := tx.InboxItem.WithContext(ctx).
				Where(tx.InboxItem.ID.Eq(row.ID), tx.InboxItem.State.Eq(string(InboxStatePending))).
				UpdateSimple(
					tx.InboxItem.State.Value(string(InboxStateExpired)),
					tx.InboxItem.ResolvedAt.Value(nowISO),
					tx.InboxItem.Revision.Value(nextRev),
				); err != nil {
				return nil, err
			}
			expired++
			events = append(events, dal.OutboxEvent{
				Entity:   "inbox",
				Action:   dal.ChangeActionStateChanged,
				EntityID: row.ID,
				Scope:    map[string]string{"bot_id": row.BotID},
				Revision: &nextRev,
				Patch:    inboxStatePatch{State: InboxStateExpired},
			})
		}
		return events, nil
	})
	return expired, err
}

// IgnorePendingForSession atomically transitions pending inbox items associated
// with sessionID (optionally filtered by runIDs) to state="ignored".
func (s *InboxService) IgnorePendingForSession(
	ctx context.Context,
	sessionID, reason string,
	runIDs []string,
) ([]InboxItemView, error) {
	nowISO := s.db.NowISO()
	resBytes, err := marshalCanonicalJSON(systemDismissedResolution{
		Outcome: InboxOutcomeDismissed,
		Reason:  reason,
	})
	if err != nil {
		return nil, err
	}
	resStr := string(resBytes)
	var updated []*model.InboxItem
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		q := tx.InboxItem.WithContext(ctx).
			Where(tx.InboxItem.SessionID.Eq(sessionID), tx.InboxItem.State.Eq(string(InboxStatePending)))
		if len(runIDs) > 0 {
			q = q.Where(tx.InboxItem.RunID.In(runIDs...))
		}
		rows, txErr := q.Find()
		if txErr != nil || len(rows) == 0 {
			return nil, txErr
		}
		events := make([]dal.OutboxEvent, 0, len(rows))
		for _, row := range rows {
			nextRev := row.Revision + 1
			if _, err := tx.InboxItem.WithContext(ctx).
				Where(tx.InboxItem.ID.Eq(row.ID)).
				UpdateSimple(
					tx.InboxItem.State.Value(string(InboxStateIgnored)),
					tx.InboxItem.ResolutionJSON.Value(resStr),
					tx.InboxItem.DecidedVia.Value("system"),
					tx.InboxItem.ResolvedAt.Value(nowISO),
					tx.InboxItem.Revision.Value(nextRev),
				); err != nil {
				return nil, err
			}
			via := "system"
			row.State = string(InboxStateIgnored)
			row.ResolutionJSON = &resStr
			row.DecidedVia = &via
			row.ResolvedAt = &nowISO
			row.Revision = nextRev
			updated = append(updated, row)
			events = append(events, dal.OutboxEvent{
				Entity:   "inbox",
				Action:   dal.ChangeActionStateChanged,
				EntityID: row.ID,
				Scope:    map[string]string{"bot_id": row.BotID, "session_id": sessionID},
				Revision: &nextRev,
				Patch:    inboxStatePatch{State: InboxStateIgnored, Reason: reason},
			})
		}
		return events, nil
	}); err != nil {
		return nil, err
	}

	views := make([]InboxItemView, len(updated))
	for i, r := range updated {
		views[i] = inboxRowToView(r)
	}
	return views, nil
}

func (s *InboxService) expireSingleIfPending(ctx context.Context, itemID, nowISO string) error {
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, err := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(itemID)).First()
		if err != nil || row.State != string(InboxStatePending) {
			return nil, nil
		}
		nextRev := row.Revision + 1
		if _, err := tx.InboxItem.WithContext(ctx).
			Where(tx.InboxItem.ID.Eq(itemID)).
			UpdateSimple(
				tx.InboxItem.State.Value(string(InboxStateExpired)),
				tx.InboxItem.ResolvedAt.Value(nowISO),
				tx.InboxItem.Revision.Value(nextRev),
			); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "inbox",
			Action:   dal.ChangeActionStateChanged,
			EntityID: itemID,
			Scope:    map[string]string{"bot_id": row.BotID},
			Revision: &nextRev,
			Patch:    inboxStatePatch{State: InboxStateExpired},
		}}, nil
	})
}

func isInboxExpired(row *model.InboxItem, now time.Time) bool {
	if row.ExpiresAt == nil || strings.TrimSpace(*row.ExpiresAt) == "" {
		return false
	}
	exp, err := dal.ParseISO(*row.ExpiresAt)
	if err != nil {
		return false
	}
	return !exp.After(now.UTC())
}

func parseStoredJSONObject(raw string) json.RawMessage {
	trimmed := bytes.TrimSpace([]byte(raw))
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return json.RawMessage("{}")
	}
	return json.RawMessage(trimmed)
}

func inboxRowToView(row *model.InboxItem) InboxItemView {
	var resRaw json.RawMessage
	var outcome *InboxResolutionOutcome
	if row.ResolutionJSON != nil && *row.ResolutionJSON != "" {
		resRaw = parseStoredJSONObject(*row.ResolutionJSON)
		var meta struct {
			Outcome string `json:"outcome"`
		}
		if err := json.Unmarshal(resRaw, &meta); err == nil && meta.Outcome != "" {
			o := InboxResolutionOutcome(meta.Outcome)
			outcome = &o
		}
	}
	return InboxItemView{
		ID:         row.ID,
		Kind:       InboxKind(row.Kind),
		State:      InboxState(row.State),
		Outcome:    outcome,
		BotID:      row.BotID,
		SessionID:  row.SessionID,
		RunID:      row.RunID,
		CallID:     row.CallID,
		Title:      row.Title,
		Summary:    row.Summary,
		Payload:    parseStoredJSONObject(row.PayloadJSON),
		ArgsHash:   row.ArgsHash,
		Resolution: resRaw,
		DecidedVia: row.DecidedVia,
		ExpiresAt:  row.ExpiresAt,
		Revision:   row.Revision,
		CreatedAt:  row.CreatedAt,
		ResolvedAt: row.ResolvedAt,
	}
}
