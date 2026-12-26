package automation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// OnceWaitState represents the lifecycle state of a once_waits row.
type OnceWaitState string

// Canonical once_waits states.
const (
	OnceWaitArmed     OnceWaitState = "armed"
	OnceWaitFired     OnceWaitState = "fired"
	OnceWaitExpired   OnceWaitState = "expired"
	OnceWaitCancelled OnceWaitState = "cancelled"
)

// OnceWaitView is the immutable read-only projection of a once_waits row.
type OnceWaitView struct {
	ID             string          `json:"id"`
	OwnerBotID     string          `json:"owner_bot_id"`
	OwnerSessionID *string         `json:"owner_session_id,omitempty"`
	WorkItemID     *string         `json:"work_item_id,omitempty"`
	EventType      string          `json:"event_type"`
	EventFilter    json.RawMessage `json:"event_filter"`
	Prompt         string          `json:"prompt"`
	DeadlineAt     string          `json:"deadline_at"`
	State          OnceWaitState   `json:"state"`
	Outcome        json.RawMessage `json:"outcome,omitempty"`
	CreatedAt      string          `json:"created_at"`
	ConsumedAt     *string         `json:"consumed_at,omitempty"`
}

// CreateOnceWaitInput captures parameters for arming a one-shot event/deadline wait.
type CreateOnceWaitInput struct {
	OwnerBotID     string
	OwnerSessionID *string
	WorkItemID     *string
	EventType      string
	EventFilter    json.RawMessage
	Prompt         string
	DeadlineAt     string
}

type onceWaitOutboxPatch struct {
	WaitID     string  `json:"wait_id"`
	State      string  `json:"state"`
	EventType  string  `json:"event_type"`
	WorkItemID *string `json:"work_item_id,omitempty"`
}

func rowToOnceWaitView(row *model.OnceWait) OnceWaitView {
	return OnceWaitView{
		ID:             row.ID,
		OwnerBotID:     row.OwnerBotID,
		OwnerSessionID: row.OwnerSessionID,
		WorkItemID:     row.WorkItemID,
		EventType:      row.EventType,
		EventFilter:    ports.ParseStoredJSONObject(row.EventFilterJSON),
		Prompt:         row.Prompt,
		DeadlineAt:     row.DeadlineAt,
		State:          OnceWaitState(row.State),
		Outcome:        ports.ParseOptionalStoredJSONObject(row.OutcomeJSON),
		CreatedAt:      row.CreatedAt,
		ConsumedAt:     row.ConsumedAt,
	}
}

// OnceWaitWakeFunc is invoked when a once_wait transitions atomically out of
// the armed state due to a matching event or deadline expiration.
type OnceWaitWakeFunc func(ctx context.Context, wait *model.OnceWait, state OnceWaitState, outcome json.RawMessage, trust ...*EventTrustContext)

// OnceWaitService manages one-shot event/deadline waits with single-row CAS
// consumption (`WHERE id = ? AND state = 'armed'`) so an arriving event and
// deadline expiry can never double-fire.
type OnceWaitService struct {
	db     *dal.DBPair
	onWake OnceWaitWakeFunc
}

// NewOnceWaitService constructs a OnceWaitService backed by db.
func NewOnceWaitService(db *dal.DBPair, onWake OnceWaitWakeFunc) *OnceWaitService {
	return &OnceWaitService{db: db, onWake: onWake}
}

// CreateWait arms a new one-shot event/deadline wait row.
func (s *OnceWaitService) CreateWait(ctx context.Context, in CreateOnceWaitInput) (*OnceWaitView, error) {
	eventType := strings.TrimSpace(in.EventType)
	if eventType == "" {
		return nil, errno.WorkflowValidationError.WithMessage("once_wait event_type must not be empty.")
	}
	if _, err := dal.ParseISO(strings.TrimSpace(in.DeadlineAt)); err != nil {
		return nil, errno.WorkflowInvalidSchedule.WithMessage("once_wait deadline_at must be a valid RFC3339 timestamp.")
	}
	filterJSON, err := ports.NormalizeJSONObject(in.EventFilter, false)
	if err != nil {
		return nil, err
	}
	wid, err := constants.NewPrefixedID(constants.PrefixOnceWait)
	if err != nil {
		return nil, err
	}
	now := s.db.NowISO()
	row := &model.OnceWait{
		ID:              wid,
		OwnerBotID:      in.OwnerBotID,
		OwnerSessionID:  ports.CleanOptionalText(in.OwnerSessionID),
		WorkItemID:      ports.CleanOptionalText(in.WorkItemID),
		EventType:       eventType,
		EventFilterJSON: string(filterJSON),
		Prompt:          in.Prompt,
		DeadlineAt:      strings.TrimSpace(in.DeadlineAt),
		State:           string(OnceWaitArmed),
		CreatedAt:       now,
	}
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.OnceWait.WithContext(ctx).Create(row); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "once_wait",
			Action:   dal.ChangeActionCreated,
			EntityID: wid,
			Scope:    map[string]string{"bot_id": row.OwnerBotID},
			Patch:    onceWaitOutboxPatch{WaitID: wid, State: string(OnceWaitArmed), EventType: eventType, WorkItemID: row.WorkItemID},
		}}, nil
	}); err != nil {
		return nil, err
	}
	v := rowToOnceWaitView(row)
	return &v, nil
}

// ListArmed returns currently armed waits ordered by creation time.
func (s *OnceWaitService) ListArmed(ctx context.Context, eventTypePrefix string) ([]OnceWaitView, error) {
	q := s.db.ReaderQuery.OnceWait.WithContext(ctx).
		Where(s.db.ReaderQuery.OnceWait.State.Eq(string(OnceWaitArmed)))
	if strings.TrimSpace(eventTypePrefix) != "" {
		q = q.Where(s.db.ReaderQuery.OnceWait.EventType.Like(strings.TrimSpace(eventTypePrefix) + "%"))
	}
	rows, err := q.Order(s.db.ReaderQuery.OnceWait.CreatedAt.Asc(), s.db.ReaderQuery.OnceWait.ID.Asc()).Find()
	if err != nil {
		return nil, err
	}
	views := make([]OnceWaitView, len(rows))
	for i, r := range rows {
		views[i] = rowToOnceWaitView(r)
	}
	return views, nil
}

// DispatchEvent matches armed waits against eventType and payload and
// atomically claims each matching row via WHERE id = ? AND state = 'armed'.
func (s *OnceWaitService) DispatchEvent(ctx context.Context, eventType string, payload json.RawMessage, trust ...*EventTrustContext) ([]OnceWaitView, error) {
	normPayload, err := ports.NormalizeJSONObject(payload, false)
	if err != nil {
		return nil, err
	}
	var verifiedTrust *EventTrustContext
	if len(trust) > 0 {
		verifiedTrust = trust[0]
	}
	candidates, err := s.db.ReaderQuery.OnceWait.WithContext(ctx).
		Where(s.db.ReaderQuery.OnceWait.State.Eq(string(OnceWaitArmed))).
		Find()
	if err != nil {
		return nil, err
	}
	outcomeBytes, err := ports.MarshalJSONNoEscape(struct {
		EventType string          `json:"event_type"`
		Payload   json.RawMessage `json:"payload"`
	}{
		EventType: eventType,
		Payload:   normPayload,
	})
	if err != nil {
		return nil, err
	}
	var fired []OnceWaitView
	for _, cand := range candidates {
		if !matchesWaitEventType(cand.EventType, eventType) {
			continue
		}
		if !MatchesEventFilter(ports.ParseStoredJSONObject(cand.EventFilterJSON), normPayload, eventType) {
			continue
		}
		claimed, cErr := s.claimWait(ctx, cand.ID, OnceWaitFired, json.RawMessage(outcomeBytes))
		if cErr != nil {
			return nil, cErr
		}
		if claimed == nil {
			continue
		}
		fired = append(fired, rowToOnceWaitView(claimed))
		if s.onWake != nil {
			s.onWake(ctx, claimed, OnceWaitFired, normPayload, verifiedTrust)
		}
	}
	return fired, nil
}

// SweepExpired atomically expires all armed waits whose deadline_at <= now.
func (s *OnceWaitService) SweepExpired(ctx context.Context, now time.Time) ([]OnceWaitView, error) {
	cutoff := now.UTC()
	candidates, err := s.db.ReaderQuery.OnceWait.WithContext(ctx).
		Where(s.db.ReaderQuery.OnceWait.State.Eq(string(OnceWaitArmed))).
		Find()
	if err != nil {
		return nil, err
	}
	var expired []OnceWaitView
	for _, cand := range candidates {
		dl, pErr := dal.ParseISO(cand.DeadlineAt)
		if pErr != nil || dl.After(cutoff) {
			continue
		}
		outcomeBytes, mErr := ports.MarshalJSONNoEscape(struct {
			Reason     string `json:"reason"`
			DeadlineAt string `json:"deadline_at"`
		}{
			Reason:     "deadline_expired",
			DeadlineAt: cand.DeadlineAt,
		})
		if mErr != nil {
			return nil, mErr
		}
		claimed, cErr := s.claimWait(ctx, cand.ID, OnceWaitExpired, json.RawMessage(outcomeBytes))
		if cErr != nil {
			return nil, cErr
		}
		if claimed == nil {
			continue
		}
		expired = append(expired, rowToOnceWaitView(claimed))
		if s.onWake != nil {
			s.onWake(ctx, claimed, OnceWaitExpired, json.RawMessage(outcomeBytes))
		}
	}
	return expired, nil
}

// CancelWait cancels an armed wait or returns the existing wait if already terminal.
func (s *OnceWaitService) CancelWait(ctx context.Context, waitID string) (*OnceWaitView, error) {
	outcomeBytes, _ := ports.MarshalJSONNoEscape(struct {
		Reason string `json:"reason"`
	}{Reason: "cancelled"})
	claimed, err := s.claimWait(ctx, waitID, OnceWaitCancelled, json.RawMessage(outcomeBytes))
	if err != nil {
		return nil, err
	}
	if claimed != nil {
		v := rowToOnceWaitView(claimed)
		return &v, nil
	}
	existing, err := s.db.ReaderQuery.OnceWait.WithContext(ctx).
		Where(s.db.ReaderQuery.OnceWait.ID.Eq(waitID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Once wait %q was not found.", waitID))
		}
		return nil, err
	}
	v := rowToOnceWaitView(existing)
	return &v, nil
}

// EarliestDeadline returns the soonest deadline among armed waits, if any.
func (s *OnceWaitService) EarliestDeadline(ctx context.Context) (*time.Time, error) {
	rows, err := s.db.ReaderQuery.OnceWait.WithContext(ctx).
		Select(s.db.ReaderQuery.OnceWait.DeadlineAt).
		Where(s.db.ReaderQuery.OnceWait.State.Eq(string(OnceWaitArmed))).
		Find()
	if err != nil {
		return nil, err
	}
	var earliest *time.Time
	for _, r := range rows {
		t, pErr := dal.ParseISO(r.DeadlineAt)
		if pErr != nil {
			continue
		}
		if earliest == nil || t.Before(*earliest) {
			tc := t
			earliest = &tc
		}
	}
	return earliest, nil
}

func (s *OnceWaitService) claimWait(ctx context.Context, waitID string, newState OnceWaitState, outcome json.RawMessage) (*model.OnceWait, error) {
	now := s.db.NowISO()
	outcomeStr := string(outcome)
	var claimed *model.OnceWait
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		upd, uErr := tx.OnceWait.WithContext(ctx).
			Where(tx.OnceWait.ID.Eq(waitID), tx.OnceWait.State.Eq(string(OnceWaitArmed))).
			UpdateSimple(
				tx.OnceWait.State.Value(string(newState)),
				tx.OnceWait.OutcomeJSON.Value(outcomeStr),
				tx.OnceWait.ConsumedAt.Value(now),
			)
		if uErr != nil {
			return nil, uErr
		}
		if upd.RowsAffected == 0 {
			return nil, nil
		}
		row, qErr := tx.OnceWait.WithContext(ctx).Where(tx.OnceWait.ID.Eq(waitID)).First()
		if qErr != nil {
			return nil, qErr
		}
		claimed = row
		return []dal.OutboxEvent{{
			Entity:   "once_wait",
			Action:   dal.ChangeActionStateChanged,
			EntityID: row.ID,
			Scope:    map[string]string{"bot_id": row.OwnerBotID},
			Patch:    onceWaitOutboxPatch{WaitID: row.ID, State: string(newState), EventType: row.EventType, WorkItemID: row.WorkItemID},
		}}, nil
	})
	return claimed, err
}

func matchesWaitEventType(pattern, eventType string) bool {
	cleaned := strings.TrimSpace(pattern)
	if cleaned == eventType {
		return true
	}
	if strings.ContainsAny(cleaned, "*?") {
		return MatchesEventPattern(cleaned, eventType)
	}
	if strings.Contains(cleaned, ",") {
		for _, part := range strings.Split(cleaned, ",") {
			if strings.TrimSpace(part) == eventType {
				return true
			}
		}
	}
	return false
}

// MatchesEventFilter checks whether payload satisfies all filter criteria
// (flat JSON value equality, "events" array membership, and "contains" substring).
func MatchesEventFilter(filterRaw, payloadRaw json.RawMessage, eventType string) bool {
	var filter map[string]json.RawMessage
	if err := json.Unmarshal(filterRaw, &filter); err != nil || len(filter) == 0 {
		return true
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(payloadRaw, &payload); err != nil {
		payload = map[string]json.RawMessage{}
	}
	for k, expected := range filter {
		if !matchFilterEntry(k, expected, payload, payloadRaw, eventType) {
			return false
		}
	}
	return true
}

func matchFilterEntry(key string, expected json.RawMessage, payload map[string]json.RawMessage, rawPayload json.RawMessage, eventType string) bool {
	if key == "contains" {
		var substr string
		if err := json.Unmarshal(expected, &substr); err != nil {
			substr = strings.TrimSpace(string(expected))
		}
		return strings.Contains(string(rawPayload), substr)
	}
	if key == "events" {
		var list []string
		if err := json.Unmarshal(expected, &list); err == nil {
			for _, item := range list {
				if item == eventType {
					return true
				}
			}
			return false
		}
	}
	actual, ok := payload[key]
	if !ok {
		return false
	}
	var ba, bb bytes.Buffer
	if json.Compact(&ba, actual) != nil || json.Compact(&bb, expected) != nil {
		return bytes.Equal(bytes.TrimSpace(actual), bytes.TrimSpace(expected))
	}
	return bytes.Equal(ba.Bytes(), bb.Bytes())
}
