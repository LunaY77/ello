package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	sessionjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

const (
	terminalPersistMaxAttempts = 3
	pidPersistMaxAttempts      = 2
)

var terminalPersistBackoffs = []time.Duration{
	10 * time.Millisecond,
	30 * time.Millisecond,
}

// runStartedRecordData is the JSON payload persisted in `run.started` journal
// control records, matching the session transcript schema (`run_id`, `at`).
type runStartedRecordData struct {
	RunID string `json:"run_id"`
	At    string `json:"at"`
}

type runEndedRecordData struct {
	RunID             string               `json:"run_id"`
	At                string               `json:"at"`
	Status            string               `json:"status"`
	Silent            bool                 `json:"silent,omitempty"`
	Usage             *RunUsage            `json:"usage,omitempty"`
	RollbackCommitted bool                 `json:"rollback_committed,omitempty"`
	ErrorCode         *string              `json:"error_code,omitempty"`
	ErrorMessage      *string              `json:"error_message,omitempty"`
	Error             *errno.ProblemDetail `json:"error,omitempty"`
}

type sessionRunStatePatch struct {
	RunID  string `json:"run_id"`
	Status string `json:"status"`
}

type userTurnMetadata struct {
	Segments []json.RawMessage `json:"segments,omitempty"`
	Parts    []json.RawMessage `json:"parts,omitempty"`
}

type runStatusPatch struct {
	Status         string `json:"status"`
	PreviousStatus string `json:"previous_status,omitempty"`
}

type sessionPendingSwitchClearedPatch struct {
	PendingHarnessSwitch *string `json:"pending_harness_switch"`
}

type sessionHarnessSwitchPatch struct {
	HarnessID            string  `json:"harness_id"`
	HarnessRef           *string `json:"harness_ref"`
	PendingHarnessSwitch *string `json:"pending_harness_switch"`
}

type sessionFallbackModelPatch struct {
	ModelOverride   string `json:"model_override"`
	HarnessRefStale bool   `json:"harness_ref_stale"`
}

type queueItemCreatedPatch struct {
	Status   string `json:"status"`
	Position int64  `json:"position"`
}

type queueItemStatusPatch struct {
	Status    string `json:"status"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

type queueItemPositionPatch struct {
	Position int64 `json:"position"`
}

type queueItemUpdatePatch struct {
	DeliveryMode *string `json:"delivery_mode,omitempty"`
	PayloadJSON  *string `json:"payload_json,omitempty"`
	Status       *string `json:"status,omitempty"`
	UpdatedAt    string  `json:"updated_at"`
}

// appendRunStartedRecord persists the `run.started` control record once a run
// transitions from queued to running, strictly before invoking the harness
// runner so its journal sequence precedes any streamed reasoning, tool, or
// assistant items. Persistence failures are logged at Warn level without
// interrupting run execution.
func (s *RunScheduler) appendRunStartedRecord(ctx context.Context, sessionID, runID, startedAt string) {
	if s.journal == nil {
		return
	}
	rid := runID
	if _, err := s.journal.AppendRunLifecycleRecord(ctx, sessionID, daljournal.KindRunStarted, &rid, runStartedRecordData{
		RunID: runID,
		At:    startedAt,
	}); err != nil && !errors.Is(err, context.Canceled) {
		s.logger.WarnContext(ctx, "failed to append run.started control record",
			"run_id", runID,
			"session_id", sessionID,
			"error", err,
		)
	}
}

// persistTerminalOutcome durably commits the run's terminal status, assistant
// output, and control record. It retries transient SQLite write errors with
// bounded backoff; if all attempts still fail, it logs a structured Error and
// broadcasts an explicit persistence-inconsistency SSE error instead of
// falsely announcing a normal terminal completion.
func (s *RunScheduler) persistTerminalOutcome(
	ctx context.Context,
	sessRow *model.Session,
	active *activeRunState,
	outcome RunOutcome,
) {
	if outcome.ContextTokens <= 0 && outcome.Usage != nil {
		if total := outcome.Usage.InputTokens + outcome.Usage.OutputTokens; total > 0 {
			outcome.ContextTokens = total
		}
	}
	if outcome.Status == RunStatusCompleted && (outcome.Silent || IsNoReplyText(outcome.AssistantText)) {
		outcome.Silent = true
	}
	if !outcome.Silent && !outcome.AssistantPersisted && outcome.AssistantText != "" && s.journal != nil {
		rid := active.runID
		var usage *sessionjournal.ItemUsage
		if outcome.Usage != nil {
			usage = &sessionjournal.ItemUsage{
				InputTokens:     outcome.Usage.InputTokens,
				OutputTokens:    outcome.Usage.OutputTokens,
				CachedTokens:    outcome.Usage.CacheReadTokens,
				ReasoningTokens: outcome.Usage.ReasoningTokens,
			}
		}
		if _, err := s.journal.AppendItem(ctx, sessionjournal.AppendItemParams{
			SessionID:      sessRow.ID,
			Role:           "assistant",
			Content:        []sessionjournal.OutputContentPart{{Type: "output_text", Text: outcome.AssistantText}},
			Usage:          usage,
			RunID:          &rid,
			HasFileChanges: outcome.HasFileChanges,
		}); err != nil {
			s.logger.ErrorContext(ctx, "failed to persist assistant journal item for terminal run",
				"run_id", active.runID,
				"session_id", sessRow.ID,
				"error", err,
			)
		}
	}
	now := s.db.NowISO()

	if outcome.Status == RunStatusCancelled && (outcome.ErrorCode == nil || strings.TrimSpace(*outcome.ErrorCode) == "") {
		code := errno.SessionRunCancelled.Code
		outcome.ErrorCode = &code
	}
	if outcome.ErrorCode != nil && strings.TrimSpace(*outcome.ErrorCode) != "" {
		if spec, ok := errno.Lookup(strings.TrimSpace(*outcome.ErrorCode)); ok {
			normalized := spec.Code
			outcome.ErrorCode = &normalized
		} else {
			fallback := errno.InternalError.Code
			outcome.ErrorCode = &fallback
		}
	}
	if outcome.ErrorMessage != nil {
		redacted := strings.TrimSpace(s.redactText(*outcome.ErrorMessage))
		if redacted == "" {
			outcome.ErrorMessage = nil
		} else {
			outcome.ErrorMessage = &redacted
		}
	}

	writeErr := s.writeTerminalOutcomeWithRetry(ctx, sessRow, active, outcome, now)
	if writeErr != nil {
		s.logger.ErrorContext(ctx, "failed to persist terminal run outcome after retries; state requires recovery",
			"run_id", active.runID,
			"session_id", sessRow.ID,
			"intended_status", string(outcome.Status),
			"error", writeErr,
		)
		s.publishError(
			ctx,
			sessRow.ID,
			active.harnessID,
			&active.runID,
			errno.InternalError.
				WithMessage(fmt.Sprintf("Failed to persist terminal run state (%s).", outcome.Status)).
				WithCause(writeErr).
				WithDiagnosis(errno.CategoryStorage, errno.StageDALTx, "run_persistence_failed"),
		)
		return
	}

	if s.journal != nil {
		rid := active.runID
		var projectedErr *errno.ProblemDetail
		if outcome.ErrorCode != nil && strings.TrimSpace(*outcome.ErrorCode) != "" {
			detail := ""
			if outcome.ErrorMessage != nil {
				detail = *outcome.ErrorMessage
			}
			active.mu.Lock()
			tid := active.traceID
			active.mu.Unlock()
			if tid == "" {
				tid = tracer.ActiveTraceID(ctx)
			}
			pd := errno.Project(*outcome.ErrorCode, detail)
			pd.TraceID = tid
			projectedErr = &pd
		}
		if _, err := s.journal.AppendRunLifecycleRecord(ctx, sessRow.ID, daljournal.KindRunEnded, &rid, runEndedRecordData{
			RunID:             active.runID,
			At:                now,
			Status:            string(outcome.Status),
			Silent:            outcome.Silent,
			Usage:             outcome.Usage,
			RollbackCommitted: outcome.RollbackCommitted,
			ErrorCode:         outcome.ErrorCode,
			ErrorMessage:      outcome.ErrorMessage,
			Error:             projectedErr,
		}); err != nil {
			s.logger.ErrorContext(ctx, "failed to append run.ended control record",
				"run_id", active.runID,
				"session_id", sessRow.ID,
				"error", err,
			)
		}
	}
	if !outcome.ContextEmitted {
		s.publishContextUpdated(sessRow, active.harnessID, active.runID, outcome)
	}
	s.publishRunState(sessRow.ID, active.harnessID, active.runID, outcome.Status)
	if outcome.Status == RunStatusCompleted && !outcome.Silent {
		if fn := s.getOnRunCompleted(); fn != nil {
			fn(ctx, sessRow, active.runID)
		}
	}
}

func (s *RunScheduler) writeTerminalOutcomeWithRetry(
	ctx context.Context,
	sessRow *model.Session,
	active *activeRunState,
	outcome RunOutcome,
	now string,
) error {
	var lastErr error
	for attempt := range terminalPersistMaxAttempts {
		lastErr = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			runAssigns := buildTerminalRunAssigns(tx, outcome, now)
			if _, err := tx.Run.WithContext(ctx).Where(tx.Run.ID.Eq(active.runID)).UpdateSimple(runAssigns...); err != nil {
				return nil, fmt.Errorf("persist terminal run %q: %w", active.runID, err)
			}
			sessAssigns := buildPostRunSessionAssigns(tx, sessRow, outcome, now)
			if _, err := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessRow.ID)).UpdateSimple(sessAssigns...); err != nil {
				return nil, fmt.Errorf("update session after run %q: %w", active.runID, err)
			}
			events := []dal.OutboxEvent{{
				Entity:   "run",
				Action:   dal.ChangeActionStateChanged,
				EntityID: active.runID,
				Scope:    map[string]string{"bot_id": sessRow.BotID, "session_id": sessRow.ID, "run_id": active.runID},
				Patch:    runStatusPatch{Status: string(outcome.Status)},
			}}
			if outcome.Status == RunStatusCancelled || outcome.Status == RunStatusFailed || outcome.Status == RunStatusInterrupted {
				events = append(events, dal.OutboxEvent{
					Entity:   "session",
					Action:   dal.ChangeActionStateChanged,
					EntityID: sessRow.ID,
					Scope:    map[string]string{"bot_id": sessRow.BotID, "session_id": sessRow.ID},
					Patch:    sessionRunStatePatch{RunID: active.runID, Status: string(outcome.Status)},
				})
			}
			return events, nil
		})
		if lastErr == nil {
			return nil
		}
		if attempt < len(terminalPersistBackoffs) {
			s.logger.WarnContext(ctx, "retrying terminal run persistence after transient error",
				"run_id", active.runID,
				"attempt", attempt+1,
				"error", lastErr,
			)
			timer := time.NewTimer(terminalPersistBackoffs[attempt])
			select {
			case <-ctx.Done():
				timer.Stop()
				return lastErr
			case <-timer.C:
			}
		}
	}
	return lastErr
}

func buildTerminalRunAssigns(tx *query.Query, outcome RunOutcome, now string) []field.AssignExpr {
	r := tx.Run
	assigns := []field.AssignExpr{
		r.Status.Value(string(outcome.Status)),
		r.EndedAt.Value(now),
		r.CostUSDEst.Value(outcome.CostUSDEst),
		r.CacheSavingsUSDEst.Value(outcome.CacheSavingsUSDEst),
	}
	if outcome.Usage != nil {
		if raw, err := json.Marshal(outcome.Usage); err == nil {
			assigns = append(assigns, r.UsageJSON.Value(string(raw)))
		}
	}
	if outcome.ErrorCode != nil {
		assigns = append(assigns, r.ErrorCode.Value(*outcome.ErrorCode))
	}
	if outcome.ErrorMessage != nil {
		assigns = append(assigns, r.ErrorMessage.Value(*outcome.ErrorMessage))
	}
	return assigns
}

func buildPostRunSessionAssigns(tx *query.Query, sessRow *model.Session, outcome RunOutcome, now string) []field.AssignExpr {
	s := tx.Session
	assigns := []field.AssignExpr{s.UpdatedAt.Value(now)}
	if outcome.HarnessRef != nil && *outcome.HarnessRef != "" {
		assigns = append(assigns,
			s.HarnessRef.Value(*outcome.HarnessRef),
			s.HarnessRefStale.Value(0),
		)
	}
	if outcome.ContextTokens > 0 {
		assigns = append(assigns,
			s.ContextPrevTokens.Value(sessRow.ContextTokens),
			s.ContextTokens.Value(outcome.ContextTokens),
		)
	}
	if outcome.ContextWindow > 0 {
		assigns = append(assigns, s.ContextWindow.Value(outcome.ContextWindow))
	}
	if outcome.ContextBreakdown != nil {
		if raw, err := json.Marshal(outcome.ContextBreakdown); err == nil {
			assigns = append(assigns, s.ContextBreakdownJSON.Value(string(raw)))
		}
	}
	if outcome.LastSuggestion != nil {
		assigns = append(assigns, s.LastSuggestion.Value(*outcome.LastSuggestion))
	}
	return assigns
}

func (s *RunScheduler) appendUserTurnNode(
	ctx context.Context,
	sessRow *model.Session,
	item RunInputItem,
	runID *string,
) (*model.SessionNode, error) {
	var checkpointRef *string
	if sessRow.WorktreeID != nil && s.gitCheckpoint != nil {
		wt, err := s.db.ReaderQuery.Worktree.WithContext(ctx).
			Where(s.db.ReaderQuery.Worktree.ID.Eq(*sessRow.WorktreeID)).
			First()
		if err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				s.logger.WarnContext(ctx, "failed to load worktree for turn checkpoint",
					"session_id", sessRow.ID,
					"worktree_id", *sessRow.WorktreeID,
					"error", err,
				)
			}
		} else if wt != nil {
			ref, cErr := s.gitCheckpoint.CreateCheckpoint(ctx, wt.Path, fmt.Sprintf("turn:%s:%s", sessRow.ID, item.InputID))
			if cErr != nil {
				s.logger.WarnContext(ctx, "failed to create git checkpoint before turn; rewind file rollback will be unavailable for this turn",
					"session_id", sessRow.ID,
					"worktree_id", wt.ID,
					"error", cErr,
				)
			} else if ref != "" {
				checkpointRef = &ref
			}
		}
	}
	var content any = item.Text
	if len(item.Parts) > 0 {
		content = item.Parts
	}
	var meta any
	if len(item.Segments) > 0 || len(item.Parts) > 0 {
		meta = userTurnMetadata{
			Segments: item.Segments,
			Parts:    item.Parts,
		}
	}
	hasImages := false
	for _, p := range item.Parts {
		if partTypeOfRaw(p) == "input_image" {
			hasImages = true
			break
		}
	}
	var srcKind *string
	if item.SourceKind != "" {
		sk := item.SourceKind
		srcKind = &sk
	}
	inpID := item.InputID
	return s.journal.AppendItem(ctx, sessionjournal.AppendItemParams{
		SessionID:         sessRow.ID,
		Role:              "user",
		Content:           content,
		Metadata:          meta,
		ReplyToNodeID:     item.ReplyToNodeID,
		RunID:             runID,
		InputID:           &inpID,
		SourceKind:        srcKind,
		SourceConnectorID: item.SourceConnectorID,
		GitCheckpointRef:  checkpointRef,
		HasImages:         hasImages,
	})
}

func partTypeOfRaw(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return ""
	}
	var hdr struct {
		Type json.RawMessage `json:"type"`
	}
	if err := json.Unmarshal(trimmed, &hdr); err != nil {
		return ""
	}
	t, _ := sse.ExtractStrictJSONString(hdr.Type)
	return t
}

func (s *RunScheduler) updateRunStatus(
	ctx context.Context,
	runID, sessionID, botID string,
	status RunStatus,
	errCode, errMsg *string,
) (*model.Run, error) {
	now := s.db.NowISO()
	var updated *model.Run
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		r := tx.Run
		assigns := []field.AssignExpr{r.Status.Value(string(status))}
		if status == RunStatusRunning {
			assigns = append(assigns, r.StartedAt.Value(now))
		}
		if status == RunStatusCompleted || status == RunStatusFailed || status == RunStatusCancelled || status == RunStatusInterrupted {
			assigns = append(assigns, r.EndedAt.Value(now))
		}
		if errCode != nil {
			assigns = append(assigns, r.ErrorCode.Value(*errCode))
		}
		if errMsg != nil {
			assigns = append(assigns, r.ErrorMessage.Value(*errMsg))
		}
		if _, uErr := r.WithContext(ctx).Where(r.ID.Eq(runID)).UpdateSimple(assigns...); uErr != nil {
			return nil, fmt.Errorf("update run %q status to %q: %w", runID, status, uErr)
		}
		row, gErr := r.WithContext(ctx).Where(r.ID.Eq(runID)).First()
		if gErr != nil {
			return nil, fmt.Errorf("reload run %q: %w", runID, gErr)
		}
		updated = row
		return []dal.OutboxEvent{{
			Entity:   "run",
			Action:   dal.ChangeActionStateChanged,
			EntityID: runID,
			Scope:    map[string]string{"bot_id": botID, "session_id": sessionID, "run_id": runID},
			Patch:    runStatusPatch{Status: string(status)},
		}}, nil
	})
	return updated, err
}

func (s *RunScheduler) recordRunTraceID(ctx context.Context, runID, traceID, parentSpanID string) {
	if s.db == nil || strings.TrimSpace(runID) == "" || !tracer.IsValidTraceID(traceID) {
		return
	}
	writeCtx := context.WithoutCancel(ctx)
	err := s.db.WriteTx(writeCtx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		r := tx.Run
		assigns := []field.AssignExpr{r.TraceID.Value(strings.TrimSpace(traceID))}
		if trimmedParent := strings.TrimSpace(parentSpanID); trimmedParent != "" {
			assigns = append(assigns, r.ParentSpanID.Value(trimmedParent))
		}
		_, uErr := r.WithContext(writeCtx).Where(r.ID.Eq(runID)).UpdateSimple(assigns...)
		return nil, uErr
	})
	if err != nil {
		s.logger.WarnContext(writeCtx, "failed to record run trace_id",
			"run_id", runID,
			"error", err,
		)
	}
}

func (s *RunScheduler) recordRunPID(ctx context.Context, runID string, pid int64) {
	s.recordRunPIDWith(ctx, runID, pid, func(txCtx context.Context) error {
		return s.db.WriteTx(txCtx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			_, err := tx.Run.WithContext(txCtx).Where(tx.Run.ID.Eq(runID)).Update(tx.Run.HarnessPID, pid)
			return nil, err
		})
	})
}

func (s *RunScheduler) recordRunPIDWith(ctx context.Context, runID string, pid int64, writeFn func(context.Context) error) {
	var lastErr error
	for attempt := range pidPersistMaxAttempts {
		if ctx.Err() != nil {
			lastErr = ctx.Err()
			break
		}
		lastErr = writeFn(ctx)
		if lastErr == nil {
			return
		}
		if attempt+1 < pidPersistMaxAttempts {
			if ctx.Err() != nil {
				break
			}
			timer := time.NewTimer(10 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				s.logger.ErrorContext(ctx, "failed to record harness subprocess PID for run",
					"run_id", runID,
					"pid", pid,
					"error", lastErr,
				)
				return
			case <-timer.C:
			}
		}
	}
	s.logger.ErrorContext(ctx, "failed to record harness subprocess PID for run",
		"run_id", runID,
		"pid", pid,
		"error", lastErr,
	)
}

// RequireSession loads sessionID or returns errno.NotFound when absent.
func (s *RunScheduler) RequireSession(ctx context.Context, sessionID string) (*model.Session, error) {
	sess, err := s.db.ReaderQuery.Session.WithContext(ctx).
		Where(s.db.ReaderQuery.Session.ID.Eq(sessionID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Session %q not found.", sessionID))
		}
		return nil, fmt.Errorf("load session %q: %w", sessionID, err)
	}
	return sess, nil
}

func (s *RunScheduler) loadRunByID(ctx context.Context, runID string) (*model.Run, error) {
	row, err := s.db.ReaderQuery.Run.WithContext(ctx).
		Where(s.db.ReaderQuery.Run.ID.Eq(runID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Run %q not found.", runID))
		}
		return nil, fmt.Errorf("load run %q: %w", runID, err)
	}
	return row, nil
}

// AssertNoActiveRun verifies neither in-memory state nor SQLite has an active
// run for sessionID, returning errno.ResourceBusy if one is found.
func (s *RunScheduler) AssertNoActiveRun(ctx context.Context, sessionID string) error {
	if s.ActiveRunID(sessionID) != nil {
		return errno.ResourceBusy.WithMessage(fmt.Sprintf("Session %q has an active run.", sessionID))
	}
	r := s.db.ReaderQuery.Run
	row, err := r.WithContext(ctx).
		Where(
			r.SessionID.Eq(sessionID),
			r.Status.In(
				string(RunStatusQueued),
				string(RunStatusRunning),
				string(RunStatusWaitingForUser),
				string(RunStatusWaitingForPeer),
			),
		).
		First()
	if err == nil && row != nil {
		return errno.ResourceBusy.WithMessage(fmt.Sprintf("Session %q has an active run %q.", sessionID, row.ID))
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("check active run for session %q: %w", sessionID, err)
	}
	return nil
}

func (s *RunScheduler) readBoolSetting(ctx context.Context, key string, fallback bool) bool {
	if s.db == nil {
		return fallback
	}
	if globalRow, err := s.db.Settings().Get(ctx, "global"); err == nil && globalRow != nil && globalRow.ValueJSON != "" {
		var fields map[string]json.RawMessage
		if json.Unmarshal([]byte(globalRow.ValueJSON), &fields) == nil {
			if rawVal, ok := fields[key]; ok {
				var b bool
				if json.Unmarshal(rawVal, &b) == nil {
					return b
				}
			}
		}
	}
	row, err := s.db.Settings().Get(ctx, key)
	if err != nil || row == nil {
		return fallback
	}
	var b bool
	if err := json.Unmarshal([]byte(row.ValueJSON), &b); err == nil {
		return b
	}
	return fallback
}

func (s *RunScheduler) publishContextUpdated(
	sessRow *model.Session,
	harness sse.HarnessID,
	runID string,
	outcome RunOutcome,
) {
	if s.bus == nil || s.bus.IsClosed() || sessRow == nil {
		return
	}
	if outcome.ContextTokens <= 0 && outcome.ContextBreakdown == nil {
		return
	}
	window := outcome.ContextWindow
	if window <= 0 {
		window = sessRow.ContextWindow
	}
	prev := sessRow.ContextTokens
	rid := runID
	_, _ = s.bus.Publish(sessRow.ID, sse.EventContextUpdated, harness, &rid, sse.ContextUpdatedEventPayload{
		Tokens:        outcome.ContextTokens,
		PrevTokens:    &prev,
		Window:        window,
		ContextTokens: outcome.ContextTokens,
		ContextWindow: window,
		Breakdown:     outcome.ContextBreakdown,
	})
}

func (s *RunScheduler) publishRunState(sessionID string, harness sse.HarnessID, runID string, status RunStatus) {
	if s.bus == nil || s.bus.IsClosed() {
		return
	}
	rid := runID
	_, _ = s.bus.Publish(sessionID, sse.EventRunState, harness, &rid, sse.RunStateEventPayload{Status: string(status)})
}

func (s *RunScheduler) redactText(text string) string {
	if text == "" {
		return ""
	}
	if s != nil && s.redactor != nil {
		return s.redactor.RedactText(text)
	}
	return eventbus.NewSecretRedactor().RedactText(text)
}

// safeErrorForOutcome maps err into a canonical domain.reason code and a
// secret-redacted public detail message. For *errno.Error values it extracts
// Detail() exclusively (never .Error(), which includes internal causes and
// "[code]" prefixes); for unclassified bare errors it degrades to
// fallbackSpec.DefaultDetail so raw internal errors never reach storage or SSE.
func (s *RunScheduler) safeErrorForOutcome(err error, fallbackSpec errno.Spec) (*errno.Error, string, string) {
	if appErr, ok := errno.AsError(err); ok {
		detail := strings.TrimSpace(s.redactText(appErr.Detail()))
		if detail == "" {
			detail = appErr.Spec().DefaultDetail
		}
		return appErr.WithMessage(detail), appErr.Code(), detail
	}
	detail := fallbackSpec.DefaultDetail
	return fallbackSpec.WithMessage(detail).WithCause(err), fallbackSpec.Code, detail
}

func (s *RunScheduler) publishError(ctx context.Context, sessionID string, harness sse.HarnessID, runID *string, err error) {
	if s.bus == nil || s.bus.IsClosed() {
		return
	}
	appErr := errno.FromError(err)
	detail := strings.TrimSpace(s.redactText(appErr.Detail()))
	if detail == "" {
		detail = appErr.Spec().DefaultDetail
	}
	_, _ = s.bus.Publish(sessionID, sse.EventError, harness, runID, appErr.WithMessage(detail).ToProblemDetail("", "", tracer.ActiveTraceID(ctx)))
}

func nullableStringAssign(col field.String, val *string) field.AssignExpr {
	if val == nil {
		return col.Null()
	}
	return col.Value(*val)
}
