package eventwait

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/page"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

// Option customizes optional dependencies on Service.
type Option func(*Service)

// WithScheduler attaches a RunSchedulerPort used to wake target sessions when
// an armed event wait matches or reaches its deadline.
func WithScheduler(sched ports.RunSchedulerPort) Option {
	return func(s *Service) { s.scheduler = sched }
}

// WithLogger attaches a structured logger to Service.
func WithLogger(l *slog.Logger) Option {
	return func(s *Service) {
		if l != nil {
			s.logger = l
		}
	}
}

// WithOnScheduled attaches a hook invoked whenever a new active wait with a
// deadline is persisted so background timer loops recalculate sleep immediately.
func WithOnScheduled(fn func()) Option {
	return func(s *Service) { s.onScheduled = fn }
}

// Service manages persistent SQLite event_waits registrations, atomic
// single-transaction early event resolution, deadline timeout sweeps, and
// structured session wakeups.
type Service struct {
	db          *dal.DBPair
	scheduler   ports.RunSchedulerPort
	logger      *slog.Logger
	mu          sync.RWMutex
	onScheduled func()
}

var (
	_ ports.EventWaitResolver         = (*Service)(nil)
	_ ports.EventWaitTimeoutSweeper   = (*Service)(nil)
	_ ports.EventWaitExternalResolver = (*Service)(nil)
)

// NewService constructs an eventwait.Service backed by db.
func NewService(db *dal.DBPair, opts ...Option) (*Service, error) {
	if db == nil {
		return nil, errno.InternalError.WithMessage("database pair is required")
	}
	s := &Service{
		db:     db,
		logger: slog.Default(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// SetOnScheduled registers or replaces the wake callback triggered when a new
// wait with a deadline is armed.
func (s *Service) SetOnScheduled(fn func()) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.onScheduled = fn
	s.mu.Unlock()
}

// NotifyDeadlineScheduled nudges any registered background timer loop to
// recalculate its sleep duration after a deadline-bearing wait commits.
func (s *Service) NotifyDeadlineScheduled() {
	s.notifyScheduled()
}

// ArmInTx implements ports.EventWaitResolver so Delegate start/followup can
// register a persistent wait inside the same SQLite WriteTx as dispatch creation.
func (s *Service) ArmInTx(
	ctx context.Context,
	tx *query.Query,
	p ports.ArmEventWaitParams,
	now string,
) (string, []dal.OutboxEvent, error) {
	tp := ""
	if p.Traceparent != nil {
		tp = strings.TrimSpace(*p.Traceparent)
	}
	ts := ""
	if p.Tracestate != nil {
		ts = strings.TrimSpace(*p.Tracestate)
	}
	row, evs, err := s.CreateInTx(ctx, tx, CreateInput{
		TargetBotID:     p.TargetBotID,
		TargetSessionID: p.TargetSessionID,
		WorkItemID:      p.WorkItemID,
		WaitKind:        WaitKind(strings.TrimSpace(p.WaitKind)),
		MatchRefID:      p.MatchRefID,
		PromptNote:      p.PromptNote,
		Traceparent:     tp,
		Tracestate:      ts,
	}, "", p.DeadlineISO, now)
	if err != nil {
		return "", nil, err
	}
	return row.ID, evs, nil
}

func (s *Service) notifyScheduled() {
	if s == nil {
		return
	}
	s.mu.RLock()
	fn := s.onScheduled
	s.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

func validateWaitKind(kind WaitKind) error {
	if kind == "approval_resolved" {
		return errno.ValidationError.WithMessage(
			"wait_kind \"approval_resolved\" is not supported; allowed: delegate_settled|mail_reply|timer|external_event.",
		)
	}
	if !isValidWaitKind(kind) {
		return errno.ValidationError.WithMessage(
			fmt.Sprintf("Invalid wait_kind %q (allowed: delegate_settled|mail_reply|timer|external_event).", kind),
		)
	}
	return nil
}

func normalizeOptionalDeadlineISO(raw *string) (string, bool, error) {
	cleaned := ports.CleanOptionalText(raw)
	if cleaned == nil {
		return "", false, nil
	}
	parsed, err := dal.ParseISO(*cleaned)
	if err != nil {
		return "", false, errno.ValidationError.WithMessage("deadline_at must be a valid RFC3339 timestamp.")
	}
	return dal.FormatISO(parsed), true, nil
}

// Create registers a persistent event wait in SQLite. Callers can immediately
// end their current turn and sleep; either an early matching event or the
// optional deadline alarm will wake TargetSessionID exactly once.
func (s *Service) Create(ctx context.Context, in CreateInput) (*View, error) {
	if err := validateWaitKind(in.WaitKind); err != nil {
		return nil, err
	}
	targetBotID := strings.TrimSpace(in.TargetBotID)
	targetSessionID := strings.TrimSpace(in.TargetSessionID)
	if targetBotID == "" || targetSessionID == "" {
		return nil, errno.ValidationError.WithMessage("target_bot_id and target_session_id are required.")
	}
	waitID, err := constants.NewPrefixedID(constants.PrefixEventWait)
	if err != nil {
		return nil, err
	}
	matchRefID := strings.TrimSpace(in.MatchRefID)
	if in.WaitKind == WaitKindTimer {
		if matchRefID == "" {
			matchRefID = waitID
		}
	} else if matchRefID == "" {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("match_ref_id is required for wait_kind %q.", in.WaitKind))
	}

	now := s.db.Now()
	nowISO := dal.FormatISO(now)
	var deadlinePtr *string
	if in.DeadlineAt != nil {
		dl := dal.FormatISO(in.DeadlineAt.UTC())
		deadlinePtr = &dl
	} else if in.Timeout > 0 {
		dl := dal.FormatISO(now.Add(in.Timeout))
		deadlinePtr = &dl
	}
	if in.WaitKind == WaitKindTimer && deadlinePtr == nil {
		return nil, errno.ValidationError.WithMessage("timer wait requires timeout or deadline_at.")
	}

	var created *model.EventWait
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, evs, txErr := s.CreateInTx(ctx, tx, CreateInput{
			TargetBotID:     targetBotID,
			TargetSessionID: targetSessionID,
			WorkItemID:      ports.CleanOptionalText(in.WorkItemID),
			WaitKind:        in.WaitKind,
			MatchRefID:      matchRefID,
			PromptNote:      strings.TrimSpace(in.PromptNote),
			Traceparent:     strings.TrimSpace(in.Traceparent),
			Tracestate:      strings.TrimSpace(in.Tracestate),
		}, waitID, deadlinePtr, nowISO)
		if txErr != nil {
			return nil, txErr
		}
		created = row
		return evs, nil
	}); err != nil {
		return nil, err
	}
	if deadlinePtr != nil && created.State == string(WaitStateActive) {
		s.notifyScheduled()
	}
	v := rowToView(created)
	return &v, nil
}

// CreateInTx inserts a persistent event_waits row inside an existing WriteTx
// (used by Delegate start/followup to arm a wait atomically with dispatch creation).
// If the referenced event has already settled in SQLite, the row is created
// directly in resolved_by_event with structured outcome_json so callers never
// hang on a missed race.
func (s *Service) CreateInTx(
	ctx context.Context,
	tx *query.Query,
	in CreateInput,
	waitID string,
	deadlineISO *string,
	nowISO string,
) (*model.EventWait, []dal.OutboxEvent, error) {
	if err := validateWaitKind(in.WaitKind); err != nil {
		return nil, nil, err
	}
	var normDeadline *string
	if normStr, ok, err := normalizeOptionalDeadlineISO(deadlineISO); err != nil {
		return nil, nil, err
	} else if ok {
		normDeadline = &normStr
	}
	if waitID == "" {
		var idErr error
		waitID, idErr = constants.NewPrefixedID(constants.PrefixEventWait)
		if idErr != nil {
			return nil, nil, idErr
		}
	}
	state := WaitStateActive
	var (
		resolvedAt  *string
		outcomeJSON *string
	)
	if alreadySettled, sErr := s.checkAlreadySettledInTx(ctx, tx, in.WaitKind, in.MatchRefID); sErr != nil {
		return nil, nil, sErr
	} else if alreadySettled {
		state = WaitStateResolvedByEvent
		ts := nowISO
		resolvedAt = &ts
		out := marshalOutcomeJSON(map[string]any{
			"reason":       "already_settled",
			"wait_kind":    string(in.WaitKind),
			"match_ref_id": strings.TrimSpace(in.MatchRefID),
		})
		outcomeJSON = &out
	}

	tp := strings.TrimSpace(in.Traceparent)
	ts := strings.TrimSpace(in.Tracestate)
	if tp == "" {
		ctxTP, ctxTS := tracer.InjectTraceHeaders(ctx)
		tp = ctxTP
		if ts == "" {
			ts = ctxTS
		}
	}

	var targetSessionPtr *string
	if cleanSID := strings.TrimSpace(in.TargetSessionID); cleanSID != "" {
		targetSessionPtr = &cleanSID
	}
	row := &model.EventWait{
		ID:              waitID,
		TargetBotID:     strings.TrimSpace(in.TargetBotID),
		TargetSessionID: targetSessionPtr,
		WorkItemID:      ports.CleanOptionalText(in.WorkItemID),
		WaitKind:        string(in.WaitKind),
		MatchRefID:      strings.TrimSpace(in.MatchRefID),
		EventFilterJSON: "{}",
		DeadlineAt:      normDeadline,
		PromptNote:      strings.TrimSpace(in.PromptNote),
		State:           string(state),
		OutcomeJSON:     outcomeJSON,
		Traceparent:     tp,
		Tracestate:      ts,
		CreatedAt:       nowISO,
		ResolvedAt:      resolvedAt,
	}
	if err := tx.EventWait.WithContext(ctx).Create(row); err != nil {
		return nil, nil, err
	}
	scope := buildEventWaitOutboxScope(row)
	evs := []dal.OutboxEvent{{
		Entity:   "event_wait",
		Action:   dal.ChangeActionCreated,
		EntityID: row.ID,
		Scope:    scope,
		Patch: eventWaitOutboxPatch{
			WaitKind:   row.WaitKind,
			MatchRefID: row.MatchRefID,
			State:      row.State,
			DeadlineAt: row.DeadlineAt,
			ResolvedAt: row.ResolvedAt,
		},
	}}
	return row, evs, nil
}

func (s *Service) checkAlreadySettledInTx(
	ctx context.Context,
	tx *query.Query,
	kind WaitKind,
	matchRefID string,
) (bool, error) {
	ref := strings.TrimSpace(matchRefID)
	if ref == "" {
		return false, nil
	}
	switch kind {
	case WaitKindDelegateSettled:
		disp, err := tx.DelegationDispatch.WithContext(ctx).
			Select(tx.DelegationDispatch.Status).
			Where(tx.DelegationDispatch.ID.Eq(ref)).
			First()
		if err == nil && disp != nil {
			return disp.Status == "completed" || disp.Status == "failed" || disp.Status == "cancelled", nil
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return false, err
		}
		task, err := tx.DelegationTask.WithContext(ctx).
			Select(tx.DelegationTask.Status).
			Where(tx.DelegationTask.ID.Eq(ref)).
			First()
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return task.Status == "completed" || task.Status == "failed" || task.Status == "cancelled", nil
	case WaitKindMailReply:
		cnt, err := tx.BotMessage.WithContext(ctx).
			Where(
				tx.BotMessage.ReplyToMsgID.Eq(ref),
				tx.BotMessage.Kind.Eq("reply"),
			).
			Count()
		if err != nil {
			return false, err
		}
		return cnt > 0, nil
	}
	return false, nil
}

// List returns persisted event_waits matching filters, ordered newest first.
// Always returns a non-nil slice.
func (s *Service) List(ctx context.Context, in ListInput) ([]View, error) {
	limit := page.ClampLimit(in.Limit, 50, 200)
	db := s.db.ReaderDB.WithContext(ctx).Model(&model.EventWait{})
	if in.TargetBotID != nil && strings.TrimSpace(*in.TargetBotID) != "" {
		db = db.Where("target_bot_id = ?", strings.TrimSpace(*in.TargetBotID))
	}
	if in.TargetSessionID != nil && strings.TrimSpace(*in.TargetSessionID) != "" {
		db = db.Where("target_session_id = ?", strings.TrimSpace(*in.TargetSessionID))
	}
	if in.WorkItemID != nil && strings.TrimSpace(*in.WorkItemID) != "" {
		db = db.Where("work_item_id = ?", strings.TrimSpace(*in.WorkItemID))
	}
	if in.WaitKind != nil && *in.WaitKind != "" {
		if !isValidWaitKind(*in.WaitKind) {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid wait_kind %q.", *in.WaitKind))
		}
		db = db.Where("wait_kind = ?", string(*in.WaitKind))
	}
	if in.MatchRefID != nil && strings.TrimSpace(*in.MatchRefID) != "" {
		db = db.Where("match_ref_id = ?", strings.TrimSpace(*in.MatchRefID))
	}
	if in.State != nil && *in.State != "" {
		if !isValidWaitState(*in.State) {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid wait state %q.", *in.State))
		}
		db = db.Where("state = ?", string(*in.State))
	}
	var rows []*model.EventWait
	if err := db.Order("created_at DESC, id DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]View, len(rows))
	for i, r := range rows {
		out[i] = rowToView(r)
	}
	return out, nil
}

// Cancel transitions an active event_waits row to cancelled atomically.
func (s *Service) Cancel(ctx context.Context, waitID, callerBotID string) (*View, error) {
	cleanID := strings.TrimSpace(waitID)
	if cleanID == "" {
		return nil, errno.ValidationError.WithMessage("wait_id is required.")
	}
	now := s.db.NowISO()
	outcomeJSON := marshalOutcomeJSON(map[string]any{"reason": "cancelled"})
	var updated *model.EventWait
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		ew := tx.EventWait
		row, err := ew.WithContext(ctx).Where(ew.ID.Eq(cleanID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Event wait %q was not found.", cleanID))
			}
			return nil, err
		}
		if strings.TrimSpace(callerBotID) != "" && row.TargetBotID != strings.TrimSpace(callerBotID) {
			return nil, errno.AuthForbidden.WithMessage(
				fmt.Sprintf("Bot %q cannot cancel event wait %q owned by %q.", callerBotID, cleanID, row.TargetBotID),
			)
		}
		if row.State != string(WaitStateActive) {
			updated = row
			return nil, nil
		}
		upd, uErr := ew.WithContext(ctx).
			Where(ew.ID.Eq(cleanID), ew.State.Eq(string(WaitStateActive))).
			UpdateSimple(
				ew.State.Value(string(WaitStateCancelled)),
				ew.OutcomeJSON.Value(outcomeJSON),
				ew.ResolvedAt.Value(now),
			)
		if uErr != nil {
			return nil, uErr
		}
		row.State = string(WaitStateCancelled)
		row.OutcomeJSON = &outcomeJSON
		ts := now
		row.ResolvedAt = &ts
		updated = row
		if upd.RowsAffected == 0 {
			return nil, nil
		}
		return []dal.OutboxEvent{{
			Entity:   "event_wait",
			Action:   dal.ChangeActionStateChanged,
			EntityID: row.ID,
			Scope:    buildEventWaitOutboxScope(row),
			Patch: eventWaitOutboxPatch{
				WaitKind:   row.WaitKind,
				MatchRefID: row.MatchRefID,
				State:      row.State,
				DeadlineAt: row.DeadlineAt,
				ResolvedAt: row.ResolvedAt,
			},
		}}, nil
	}); err != nil {
		return nil, err
	}
	v := rowToView(updated)
	return &v, nil
}

// ResolveMatchingInTx atomically marks every active event_wait matching
// (waitKind, matchRefIDs) as resolved_by_event inside the caller's WriteTx and
// records a structured outcome_json summary. Because the row leaves
// state='active' in the same transaction as the domain event, any armed
// deadline_at alarm is immediately voided with zero double-wake.
func (s *Service) ResolveMatchingInTx(
	ctx context.Context,
	tx *query.Query,
	waitKind string,
	matchRefIDs []string,
	now string,
) ([]ports.ResolvedEventWait, []dal.OutboxEvent, error) {
	return s.resolveMatchingInTxWithSummary(ctx, tx, waitKind, matchRefIDs, "", now)
}

func (s *Service) resolveMatchingInTxWithSummary(
	ctx context.Context,
	tx *query.Query,
	waitKind string,
	matchRefIDs []string,
	outcomeSummary string,
	now string,
) ([]ports.ResolvedEventWait, []dal.OutboxEvent, error) {
	refs := dedupeNonEmpty(matchRefIDs)
	cleanKind := strings.TrimSpace(waitKind)
	if len(refs) == 0 || cleanKind == "" {
		return nil, nil, nil
	}
	ew := tx.EventWait
	q := ew.WithContext(ctx).
		Where(
			ew.State.Eq(string(WaitStateActive)),
			ew.WaitKind.Eq(cleanKind),
			ew.MatchRefID.In(refs...),
		)
	// Filter-based automation waits (wait_*) are dispatched via automation's
	// filtered external-event matcher so they are never double-claimed here.
	if cleanKind == string(WaitKindExternalEvent) {
		q = q.Where(ew.ID.NotLike(constants.PrefixOnceWait + "%"))
	}
	rows, err := q.Order(ew.CreatedAt.Asc(), ew.ID.Asc()).Find()
	if err != nil || len(rows) == 0 {
		return nil, nil, err
	}

	resolved := make([]ports.ResolvedEventWait, 0, len(rows))
	events := make([]dal.OutboxEvent, 0, len(rows))
	for _, r := range rows {
		payload := map[string]any{
			"reason":       "resolved_by_event",
			"wait_kind":    r.WaitKind,
			"match_ref_id": r.MatchRefID,
		}
		if trimmedSummary := strings.TrimSpace(outcomeSummary); trimmedSummary != "" {
			payload["summary"] = trimmedSummary
		}
		outcomeStr := marshalOutcomeJSON(payload)
		upd, uErr := ew.WithContext(ctx).
			Where(ew.ID.Eq(r.ID), ew.State.Eq(string(WaitStateActive))).
			UpdateSimple(
				ew.State.Value(string(WaitStateResolvedByEvent)),
				ew.OutcomeJSON.Value(outcomeStr),
				ew.ResolvedAt.Value(now),
			)
		if uErr != nil {
			return nil, nil, uErr
		}
		if upd.RowsAffected == 0 {
			continue
		}
		resolved = append(resolved, ports.ResolvedEventWait{
			ID:              r.ID,
			TargetBotID:     r.TargetBotID,
			TargetSessionID: derefSessionID(r.TargetSessionID),
			WorkItemID:      r.WorkItemID,
			WaitKind:        r.WaitKind,
			MatchRefID:      r.MatchRefID,
			PromptNote:      r.PromptNote,
			Traceparent:     r.Traceparent,
			Tracestate:      r.Tracestate,
		})
		ts := now
		events = append(events, dal.OutboxEvent{
			Entity:   "event_wait",
			Action:   dal.ChangeActionStateChanged,
			EntityID: r.ID,
			Scope:    buildEventWaitOutboxScope(r),
			Patch: eventWaitOutboxPatch{
				WaitKind:   r.WaitKind,
				MatchRefID: r.MatchRefID,
				State:      string(WaitStateResolvedByEvent),
				DeadlineAt: r.DeadlineAt,
				ResolvedAt: &ts,
			},
		})
	}
	return resolved, events, nil
}

// ResolveExternalEvent implements ports.EventWaitExternalResolver so
// automation.Engine.TriggerEvent resolves matching external_event waits atomically
// and wakes their waiting sessions.
func (s *Service) ResolveExternalEvent(
	ctx context.Context,
	matchRefIDs []string,
	outcomeSummary string,
) ([]ports.ResolvedEventWait, error) {
	return s.ResolveMatching(ctx, WaitKindExternalEvent, matchRefIDs, outcomeSummary)
}

// ResolveMatching is a standalone convenience wrapper that commits an atomic
// early event resolution (persisting outcomeSummary in outcome_json) and
// dispatches wakes to all matched target sessions.
func (s *Service) ResolveMatching(
	ctx context.Context,
	waitKind WaitKind,
	matchRefIDs []string,
	outcomeSummary string,
) ([]ports.ResolvedEventWait, error) {
	now := s.db.NowISO()
	var resolved []ports.ResolvedEventWait
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		r, evs, err := s.resolveMatchingInTxWithSummary(ctx, tx, string(waitKind), matchRefIDs, outcomeSummary, now)
		if err != nil {
			return nil, err
		}
		resolved = r
		return evs, nil
	}); err != nil {
		return nil, err
	}
	s.DispatchResolvedWakes(ctx, resolved, outcomeSummary)
	return resolved, nil
}

// DispatchResolvedWakes wakes every target session whose active event_wait was
// atomically resolved by an early event. Running sessions queue and coalesce
// the wakeup naturally via RunSchedulerPort.
func (s *Service) DispatchResolvedWakes(
	ctx context.Context,
	resolved []ports.ResolvedEventWait,
	outcomeSummary string,
) {
	if s == nil || s.scheduler == nil || len(resolved) == 0 {
		return
	}
	wakeCtx := context.WithoutCancel(ctx)
	for _, w := range resolved {
		if strings.TrimSpace(w.TargetSessionID) == "" {
			continue
		}
		text := formatResolvedWakeText(w, outcomeSummary)
		if _, err := s.scheduler.SubmitMessage(wakeCtx, ports.RunSubmissionRequest{
			SessionID:    w.TargetSessionID,
			InputID:      "ewait:resolved:" + w.ID,
			Text:         text,
			SourceKind:   "event_wait",
			TriggerKind:  "swarm_critical_wake",
			DeliveryMode: "auto",
			Traceparent:  optionalNonEmptyString(w.Traceparent),
			Tracestate:   optionalNonEmptyString(w.Tracestate),
		}); err != nil {
			s.logger.WarnContext(wakeCtx, "eventwait: failed to wake target session on early resolution",
				"wait_id", w.ID, "session_id", w.TargetSessionID, "wait_kind", w.WaitKind, "err", err)
		}
	}
}

// SweepDueTimeouts scans persisted active event_waits whose deadline_at <= now,
// atomically claims each row via CAS (`state='active' -> 'timed_out'`), persists
// structured timeout diagnostics into outcome_json, and wakes target_session_id
// with a structured timeout event.
func (s *Service) SweepDueTimeouts(ctx context.Context, now time.Time) (int, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	nowISO := dal.FormatISO(now.UTC())
	ew := s.db.ReaderQuery.EventWait
	dueRows, err := ew.WithContext(ctx).
		Where(
			ew.State.Eq(string(WaitStateActive)),
			ew.DeadlineAt.IsNotNull(),
			ew.DeadlineAt.Lte(nowISO),
			ew.ID.NotLike(constants.PrefixOnceWait+"%"),
		).
		Order(ew.DeadlineAt.Asc(), ew.ID.Asc()).
		Limit(100).
		Find()
	if err != nil || len(dueRows) == 0 {
		return 0, err
	}

	fired := 0
	for _, cand := range dueRows {
		liveStatus := s.inspectLiveTargetStatus(ctx, WaitKind(cand.WaitKind), cand.MatchRefID)
		outcomePayload := map[string]any{
			"reason":      "timed_out",
			"live_status": liveStatus,
		}
		if cand.DeadlineAt != nil {
			outcomePayload["deadline_at"] = *cand.DeadlineAt
		}
		outcomeStr := marshalOutcomeJSON(outcomePayload)

		claimed := false
		if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			upd, uErr := tx.EventWait.WithContext(ctx).
				Where(tx.EventWait.ID.Eq(cand.ID), tx.EventWait.State.Eq(string(WaitStateActive))).
				UpdateSimple(
					tx.EventWait.State.Value(string(WaitStateTimedOut)),
					tx.EventWait.OutcomeJSON.Value(outcomeStr),
					tx.EventWait.ResolvedAt.Value(nowISO),
				)
			if uErr != nil {
				return nil, uErr
			}
			if upd.RowsAffected == 0 {
				return nil, nil
			}
			claimed = true
			ts := nowISO
			return []dal.OutboxEvent{{
				Entity:   "event_wait",
				Action:   dal.ChangeActionStateChanged,
				EntityID: cand.ID,
				Scope:    buildEventWaitOutboxScope(cand),
				Patch: eventWaitOutboxPatch{
					WaitKind:   cand.WaitKind,
					MatchRefID: cand.MatchRefID,
					State:      string(WaitStateTimedOut),
					DeadlineAt: cand.DeadlineAt,
					ResolvedAt: &ts,
				},
			}}, nil
		}); err != nil {
			s.logger.WarnContext(ctx, "eventwait: failed to claim due timeout row", "wait_id", cand.ID, "err", err)
			continue
		}
		if !claimed {
			continue
		}
		fired++
		targetSID := derefSessionID(cand.TargetSessionID)
		if s.scheduler != nil && strings.TrimSpace(targetSID) != "" {
			text := formatTimeoutWakeText(cand, liveStatus)
			if _, wErr := s.scheduler.SubmitMessage(context.WithoutCancel(ctx), ports.RunSubmissionRequest{
				SessionID:    targetSID,
				InputID:      "ewait:timeout:" + cand.ID,
				Text:         text,
				SourceKind:   "event_wait",
				TriggerKind:  "swarm_critical_wake",
				DeliveryMode: "auto",
				Traceparent:  optionalNonEmptyString(cand.Traceparent),
				Tracestate:   optionalNonEmptyString(cand.Tracestate),
			}); wErr != nil {
				s.logger.WarnContext(ctx, "eventwait: failed to wake target session on timeout",
					"wait_id", cand.ID, "session_id", targetSID, "err", wErr)
			}
		}
	}
	return fired, nil
}

// EarliestDeadline returns the earliest deadline_at among all currently active
// event_waits rows owned by this service (with ok=false when none have deadlines).
func (s *Service) EarliestDeadline(ctx context.Context) (time.Time, bool, error) {
	if s == nil || s.db == nil {
		return time.Time{}, false, nil
	}
	ew := s.db.ReaderQuery.EventWait
	row, err := ew.WithContext(ctx).
		Select(ew.DeadlineAt).
		Where(
			ew.State.Eq(string(WaitStateActive)),
			ew.DeadlineAt.IsNotNull(),
			ew.ID.NotLike(constants.PrefixOnceWait+"%"),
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

func (s *Service) inspectLiveTargetStatus(ctx context.Context, kind WaitKind, matchRefID string) string {
	ref := strings.TrimSpace(matchRefID)
	switch kind {
	case WaitKindDelegateSettled:
		if disp, err := s.db.ReaderQuery.DelegationDispatch.WithContext(ctx).
			Where(s.db.ReaderQuery.DelegationDispatch.ID.Eq(ref)).First(); err == nil && disp != nil {
			return fmt.Sprintf("dispatch=%s status=%s session=%s", disp.ID, disp.Status, disp.SessionID)
		}
		if task, err := s.db.ReaderQuery.DelegationTask.WithContext(ctx).
			Where(s.db.ReaderQuery.DelegationTask.ID.Eq(ref)).First(); err == nil && task != nil {
			return fmt.Sprintf("task=%s status=%s", task.ID, task.Status)
		}
		return fmt.Sprintf("target=%s status=unknown", ref)
	case WaitKindMailReply:
		if msg, err := s.db.ReaderQuery.BotMessage.WithContext(ctx).
			Where(s.db.ReaderQuery.BotMessage.ID.Eq(ref)).First(); err == nil && msg != nil {
			return fmt.Sprintf("message=%s status=%s to_bot=%s", msg.ID, msg.Status, msg.ToBotID)
		}
		return fmt.Sprintf("message=%s status=unknown", ref)
	case WaitKindTimer:
		return "timer_reached"
	default:
		return fmt.Sprintf("ref=%s status=no_event_received", ref)
	}
}

func buildEventWaitOutboxScope(row *model.EventWait) map[string]string {
	scope := map[string]string{"bot_id": row.TargetBotID}
	if row.TargetSessionID != nil && strings.TrimSpace(*row.TargetSessionID) != "" {
		scope["session_id"] = strings.TrimSpace(*row.TargetSessionID)
	}
	if row.WorkItemID != nil && strings.TrimSpace(*row.WorkItemID) != "" {
		scope["work_item_id"] = strings.TrimSpace(*row.WorkItemID)
	}
	return scope
}

func marshalOutcomeJSON(payload map[string]any) string {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

func formatResolvedWakeText(w ports.ResolvedEventWait, outcomeSummary string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[event_wait:resolved] wait_id=%s kind=%s ref=%s", w.ID, w.WaitKind, w.MatchRefID)
	if w.WorkItemID != nil && *w.WorkItemID != "" {
		fmt.Fprintf(&b, " work_item_id=%s", *w.WorkItemID)
	}
	if strings.TrimSpace(w.PromptNote) != "" {
		fmt.Fprintf(&b, "\nNote: %s", strings.TrimSpace(w.PromptNote))
	}
	if strings.TrimSpace(outcomeSummary) != "" {
		fmt.Fprintf(&b, "\nOutcome: %s", strings.TrimSpace(outcomeSummary))
	}
	return b.String()
}

func formatTimeoutWakeText(w *model.EventWait, liveStatus string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[event_wait:timed_out] wait_id=%s kind=%s ref=%s", w.ID, w.WaitKind, w.MatchRefID)
	if w.WorkItemID != nil && *w.WorkItemID != "" {
		fmt.Fprintf(&b, " work_item_id=%s", *w.WorkItemID)
	}
	if w.DeadlineAt != nil && *w.DeadlineAt != "" {
		fmt.Fprintf(&b, " deadline_at=%s", *w.DeadlineAt)
	}
	if strings.TrimSpace(liveStatus) != "" {
		fmt.Fprintf(&b, "\nCurrent target state: %s", strings.TrimSpace(liveStatus))
	}
	if strings.TrimSpace(w.PromptNote) != "" {
		fmt.Fprintf(&b, "\nNote: %s", strings.TrimSpace(w.PromptNote))
	}
	return b.String()
}

func optionalNonEmptyString(raw string) *string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func dedupeNonEmpty(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	return out
}
