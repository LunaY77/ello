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

// OnceWaitState represents the external lifecycle projection of a one-shot
// filtered external_event row stored in event_waits.
type OnceWaitState string

// Canonical external once-wait states mapped to event_waits.state.
const (
	OnceWaitArmed     OnceWaitState = "armed"
	OnceWaitFired     OnceWaitState = "fired"
	OnceWaitExpired   OnceWaitState = "expired"
	OnceWaitCancelled OnceWaitState = "cancelled"
)

const (
	eventWaitKindExternal   = "external_event"
	eventWaitStateActive    = "active"
	eventWaitStateResolved  = "resolved_by_event"
	eventWaitStateTimedOut  = "timed_out"
	eventWaitStateCancelled = "cancelled"
)

// OnceWaitView is the immutable read-only projection of a one-shot external
// event wait row stored in event_waits.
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

func eventWaitStateToOnceWaitState(st string) OnceWaitState {
	switch st {
	case eventWaitStateActive:
		return OnceWaitArmed
	case eventWaitStateResolved:
		return OnceWaitFired
	case eventWaitStateTimedOut:
		return OnceWaitExpired
	case eventWaitStateCancelled:
		return OnceWaitCancelled
	default:
		return OnceWaitState(st)
	}
}

func onceWaitStateToEventWaitState(st OnceWaitState) string {
	switch st {
	case OnceWaitArmed:
		return eventWaitStateActive
	case OnceWaitFired:
		return eventWaitStateResolved
	case OnceWaitExpired:
		return eventWaitStateTimedOut
	case OnceWaitCancelled:
		return eventWaitStateCancelled
	default:
		return string(st)
	}
}

func rowToOnceWaitView(row *model.EventWait) OnceWaitView {
	deadlineAt := ""
	if row.DeadlineAt != nil {
		deadlineAt = *row.DeadlineAt
	}
	return OnceWaitView{
		ID:             row.ID,
		OwnerBotID:     row.TargetBotID,
		OwnerSessionID: row.TargetSessionID,
		WorkItemID:     row.WorkItemID,
		EventType:      row.MatchRefID,
		EventFilter:    ports.ParseStoredJSONObject(row.EventFilterJSON),
		Prompt:         row.PromptNote,
		DeadlineAt:     deadlineAt,
		State:          eventWaitStateToOnceWaitState(row.State),
		Outcome:        ports.ParseOptionalStoredJSONObject(row.OutcomeJSON),
		CreatedAt:      row.CreatedAt,
		ConsumedAt:     row.ResolvedAt,
	}
}

// OnceWaitWakeFunc is invoked when a filtered external_event row in event_waits
// transitions atomically out of the active state due to a matching event or
// deadline expiration.
type OnceWaitWakeFunc func(ctx context.Context, wait *model.EventWait, state OnceWaitState, outcome json.RawMessage, trust ...*EventTrustContext)

// OnceWaitService manages filtered one-shot external event/deadline waits stored
// in the unified event_waits table with single-row CAS consumption
// (`WHERE id = ? AND state = 'active'`) so an arriving event and deadline
// expiry can never double-fire.
type OnceWaitService struct {
	db     *dal.DBPair
	onWake OnceWaitWakeFunc
}

// NewOnceWaitService constructs a OnceWaitService backed by db.
func NewOnceWaitService(db *dal.DBPair, onWake OnceWaitWakeFunc) *OnceWaitService {
	return &OnceWaitService{db: db, onWake: onWake}
}

// CreateWait arms a new filtered external_event row in event_waits with a
// UTC-millisecond-normalized deadline_at timestamp.
func (s *OnceWaitService) CreateWait(ctx context.Context, in CreateOnceWaitInput) (*OnceWaitView, error) {
	eventType := strings.TrimSpace(in.EventType)
	if eventType == "" {
		return nil, errno.ValidationError.WithMessage("once_wait event_type must not be empty.")
	}
	parsedDeadline, err := dal.ParseISO(strings.TrimSpace(in.DeadlineAt))
	if err != nil {
		return nil, errno.ValidationError.WithMessage("once_wait deadline_at must be a valid RFC3339 timestamp.")
	}
	normDeadline := dal.FormatISO(parsedDeadline)
	filterJSON, err := ports.NormalizeJSONObject(in.EventFilter, false)
	if err != nil {
		return nil, err
	}
	wid, err := constants.NewPrefixedID(constants.PrefixOnceWait)
	if err != nil {
		return nil, err
	}
	now := s.db.NowISO()
	row := &model.EventWait{
		ID:              wid,
		TargetBotID:     in.OwnerBotID,
		TargetSessionID: ports.CleanOptionalText(in.OwnerSessionID),
		WorkItemID:      ports.CleanOptionalText(in.WorkItemID),
		WaitKind:        eventWaitKindExternal,
		MatchRefID:      eventType,
		EventFilterJSON: string(filterJSON),
		PromptNote:      in.Prompt,
		DeadlineAt:      &normDeadline,
		State:           eventWaitStateActive,
		CreatedAt:       now,
	}
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.EventWait.WithContext(ctx).Create(row); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "event_wait",
			Action:   dal.ChangeActionCreated,
			EntityID: wid,
			Scope:    map[string]string{"bot_id": row.TargetBotID},
			Patch:    onceWaitOutboxPatch{WaitID: wid, State: string(OnceWaitArmed), EventType: eventType, WorkItemID: row.WorkItemID},
		}}, nil
	}); err != nil {
		return nil, err
	}
	v := rowToOnceWaitView(row)
	return &v, nil
}

// ListArmed returns currently active filtered external_event waits ordered by creation time.
func (s *OnceWaitService) ListArmed(ctx context.Context, eventTypePrefix string) ([]OnceWaitView, error) {
	ew := s.db.ReaderQuery.EventWait
	q := ew.WithContext(ctx).
		Where(
			ew.State.Eq(eventWaitStateActive),
			ew.WaitKind.Eq(eventWaitKindExternal),
			ew.ID.Like(constants.PrefixOnceWait+"%"),
		)
	if strings.TrimSpace(eventTypePrefix) != "" {
		q = q.Where(ew.MatchRefID.Like(strings.TrimSpace(eventTypePrefix) + "%"))
	}
	rows, err := q.Order(ew.CreatedAt.Asc(), ew.ID.Asc()).Find()
	if err != nil {
		return nil, err
	}
	views := make([]OnceWaitView, len(rows))
	for i, r := range rows {
		views[i] = rowToOnceWaitView(r)
	}
	return views, nil
}

// DispatchEvent matches active filtered external_event waits against eventType
// and payload and atomically claims each matching row via
// `WHERE id = ? AND state = 'active'`.
func (s *OnceWaitService) DispatchEvent(ctx context.Context, eventType string, payload json.RawMessage, trust ...*EventTrustContext) ([]OnceWaitView, error) {
	normPayload, err := ports.NormalizeJSONObject(payload, false)
	if err != nil {
		return nil, err
	}
	var verifiedTrust *EventTrustContext
	if len(trust) > 0 {
		verifiedTrust = trust[0]
	}
	ew := s.db.ReaderQuery.EventWait
	candidates, err := ew.WithContext(ctx).
		Where(
			ew.State.Eq(eventWaitStateActive),
			ew.WaitKind.Eq(eventWaitKindExternal),
			ew.ID.Like(constants.PrefixOnceWait+"%"),
		).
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
		if !matchesWaitEventType(cand.MatchRefID, eventType) {
			continue
		}
		if !MatchesEventFilter(ports.ParseStoredJSONObject(cand.EventFilterJSON), normPayload, eventType) {
			continue
		}
		claimed, ok, cErr := s.claimWait(ctx, cand.ID, OnceWaitFired, json.RawMessage(outcomeBytes))
		if cErr != nil {
			return nil, cErr
		}
		if !ok || claimed == nil {
			continue
		}
		fired = append(fired, rowToOnceWaitView(claimed))
		if s.onWake != nil {
			s.onWake(ctx, claimed, OnceWaitFired, normPayload, verifiedTrust)
		}
	}
	return fired, nil
}

// SweepExpired atomically expires all active filtered external_event waits
// whose normalized deadline_at <= now using idx_event_waits_active_deadline.
func (s *OnceWaitService) SweepExpired(ctx context.Context, now time.Time) ([]OnceWaitView, error) {
	cutoffISO := dal.FormatISO(now.UTC())
	ew := s.db.ReaderQuery.EventWait
	candidates, err := ew.WithContext(ctx).
		Where(
			ew.State.Eq(eventWaitStateActive),
			ew.WaitKind.Eq(eventWaitKindExternal),
			ew.ID.Like(constants.PrefixOnceWait+"%"),
			ew.DeadlineAt.IsNotNull(),
			ew.DeadlineAt.Lte(cutoffISO),
		).
		Order(ew.DeadlineAt.Asc(), ew.ID.Asc()).
		Find()
	if err != nil {
		return nil, err
	}
	var expired []OnceWaitView
	for _, cand := range candidates {
		dlStr := ""
		if cand.DeadlineAt != nil {
			dlStr = *cand.DeadlineAt
		}
		outcomeBytes, mErr := ports.MarshalJSONNoEscape(struct {
			Reason     string `json:"reason"`
			DeadlineAt string `json:"deadline_at"`
		}{
			Reason:     "deadline_expired",
			DeadlineAt: dlStr,
		})
		if mErr != nil {
			return nil, mErr
		}
		claimed, ok, cErr := s.claimWait(ctx, cand.ID, OnceWaitExpired, json.RawMessage(outcomeBytes))
		if cErr != nil {
			return nil, cErr
		}
		if !ok || claimed == nil {
			continue
		}
		expired = append(expired, rowToOnceWaitView(claimed))
		if s.onWake != nil {
			s.onWake(ctx, claimed, OnceWaitExpired, json.RawMessage(outcomeBytes))
		}
	}
	return expired, nil
}

// CancelWait cancels an active wait or returns the existing wait if already terminal.
// Only one-shot filtered external_event rows (PrefixOnceWait) are eligible;
// ordinary orchestration event_waits (PrefixEventWait) return errno.NotFound.
func (s *OnceWaitService) CancelWait(ctx context.Context, waitID string) (*OnceWaitView, error) {
	cleanID := strings.TrimSpace(waitID)
	if !strings.HasPrefix(cleanID, constants.PrefixOnceWait) {
		return nil, errno.NotFound.WithMessage(fmt.Sprintf("Once wait %q was not found.", waitID))
	}
	outcomeBytes, _ := ports.MarshalJSONNoEscape(struct {
		Reason string `json:"reason"`
	}{Reason: "cancelled"})
	claimed, ok, err := s.claimWait(ctx, cleanID, OnceWaitCancelled, json.RawMessage(outcomeBytes))
	if err != nil {
		return nil, err
	}
	if ok && claimed != nil {
		v := rowToOnceWaitView(claimed)
		return &v, nil
	}
	ew := s.db.ReaderQuery.EventWait
	existing, err := ew.WithContext(ctx).
		Where(
			ew.ID.Eq(cleanID),
			ew.ID.Like(constants.PrefixOnceWait+"%"),
			ew.WaitKind.Eq(eventWaitKindExternal),
		).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Once wait %q was not found.", waitID))
		}
		return nil, err
	}
	v := rowToOnceWaitView(existing)
	return &v, nil
}

// EarliestDeadline returns the soonest deadline among active filtered external
// waits using idx_event_waits_active_deadline.
func (s *OnceWaitService) EarliestDeadline(ctx context.Context) (time.Time, bool, error) {
	ew := s.db.ReaderQuery.EventWait
	row, err := ew.WithContext(ctx).
		Select(ew.DeadlineAt).
		Where(
			ew.State.Eq(eventWaitStateActive),
			ew.WaitKind.Eq(eventWaitKindExternal),
			ew.ID.Like(constants.PrefixOnceWait+"%"),
			ew.DeadlineAt.IsNotNull(),
		).
		Order(ew.DeadlineAt.Asc()).
		First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	if row == nil || row.DeadlineAt == nil {
		return time.Time{}, false, nil
	}
	t, pErr := dal.ParseISO(*row.DeadlineAt)
	if pErr != nil {
		return time.Time{}, false, nil
	}
	return t, true, nil
}

func (s *OnceWaitService) claimWait(ctx context.Context, waitID string, newState OnceWaitState, outcome json.RawMessage) (*model.EventWait, bool, error) {
	cleanID := strings.TrimSpace(waitID)
	if !strings.HasPrefix(cleanID, constants.PrefixOnceWait) {
		return nil, false, nil
	}
	now := s.db.NowISO()
	outcomeStr := string(outcome)
	dbState := onceWaitStateToEventWaitState(newState)
	var claimed *model.EventWait
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		ew := tx.EventWait
		upd, uErr := ew.WithContext(ctx).
			Where(
				ew.ID.Eq(cleanID),
				ew.ID.Like(constants.PrefixOnceWait+"%"),
				ew.WaitKind.Eq(eventWaitKindExternal),
				ew.State.Eq(eventWaitStateActive),
			).
			UpdateSimple(
				ew.State.Value(dbState),
				ew.OutcomeJSON.Value(outcomeStr),
				ew.ResolvedAt.Value(now),
			)
		if uErr != nil {
			return nil, uErr
		}
		if upd.RowsAffected == 0 {
			return nil, nil
		}
		row, qErr := ew.WithContext(ctx).
			Where(
				ew.ID.Eq(cleanID),
				ew.ID.Like(constants.PrefixOnceWait+"%"),
				ew.WaitKind.Eq(eventWaitKindExternal),
			).
			First()
		if qErr != nil {
			return nil, qErr
		}
		claimed = row
		return []dal.OutboxEvent{{
			Entity:   "event_wait",
			Action:   dal.ChangeActionStateChanged,
			EntityID: row.ID,
			Scope:    map[string]string{"bot_id": row.TargetBotID},
			Patch:    onceWaitOutboxPatch{WaitID: row.ID, State: string(newState), EventType: row.MatchRefID, WorkItemID: row.WorkItemID},
		}}, nil
	})
	return claimed, claimed != nil, err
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
