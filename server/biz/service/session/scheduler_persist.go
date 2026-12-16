package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type runEndedRecordData struct {
	RunID        string    `json:"run_id"`
	At           string    `json:"at"`
	Status       string    `json:"status"`
	Usage        *RunUsage `json:"usage,omitempty"`
	ErrorCode    *string   `json:"error_code,omitempty"`
	ErrorMessage *string   `json:"error_message,omitempty"`
}

type userTurnMetadata struct {
	Segments []json.RawMessage `json:"segments,omitempty"`
	Parts    []json.RawMessage `json:"parts,omitempty"`
}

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
	if !outcome.AssistantPersisted && outcome.AssistantText != "" && s.journal != nil {
		rid := active.runID
		var usage *ItemUsage
		if outcome.Usage != nil {
			usage = &ItemUsage{
				InputTokens:     outcome.Usage.InputTokens,
				OutputTokens:    outcome.Usage.OutputTokens,
				CachedTokens:    outcome.Usage.CacheReadTokens,
				ReasoningTokens: outcome.Usage.ReasoningTokens,
			}
		}
		_, _ = s.journal.AppendItem(ctx, AppendItemParams{
			SessionID:      sessRow.ID,
			Role:           "assistant",
			Content:        []OutputContentPart{{Type: "output_text", Text: outcome.AssistantText}},
			Usage:          usage,
			RunID:          &rid,
			HasFileChanges: outcome.HasFileChanges,
		})
	}
	now := s.db.NowISO()

	_ = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		runAssigns := buildTerminalRunAssigns(tx, outcome, now)
		if _, err := tx.Run.WithContext(ctx).Where(tx.Run.ID.Eq(active.runID)).UpdateSimple(runAssigns...); err != nil {
			return nil, fmt.Errorf("persist terminal run %q: %w", active.runID, err)
		}
		sessAssigns := buildPostRunSessionAssigns(tx, sessRow, outcome, now)
		if _, err := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessRow.ID)).UpdateSimple(sessAssigns...); err != nil {
			return nil, fmt.Errorf("update session after run %q: %w", active.runID, err)
		}
		return []dal.OutboxEvent{{
			Entity:   "run",
			Action:   dal.ChangeActionStateChanged,
			EntityID: active.runID,
			Scope:    map[string]string{"bot_id": sessRow.BotID, "session_id": sessRow.ID, "run_id": active.runID},
			Patch:    runStatusPatch{Status: string(outcome.Status)},
		}}, nil
	})

	if s.journal != nil {
		rid := active.runID
		_, _ = s.journal.AppendControlRecord(ctx, sessRow.ID, journal.KindRunEnded, &rid, runEndedRecordData{
			RunID:        active.runID,
			At:           now,
			Status:       string(outcome.Status),
			Usage:        outcome.Usage,
			ErrorCode:    outcome.ErrorCode,
			ErrorMessage: outcome.ErrorMessage,
		})
	}
	if !outcome.ContextEmitted {
		s.publishContextUpdated(sessRow, active.harnessID, active.runID, outcome)
	}
	s.publishRunState(sessRow.ID, active.harnessID, active.runID, outcome.Status)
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
		if wt, err := s.db.ReaderQuery.Worktree.WithContext(ctx).Where(s.db.ReaderQuery.Worktree.ID.Eq(*sessRow.WorktreeID)).First(); err == nil {
			if ref, cErr := s.gitCheckpoint.CreateCheckpoint(ctx, wt.Path, fmt.Sprintf("turn:%s:%s", sessRow.ID, item.InputID)); cErr == nil && ref != "" {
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
	return s.journal.AppendItem(ctx, AppendItemParams{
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

func (s *RunScheduler) recordRunPID(ctx context.Context, runID string, pid int64) {
	_ = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		_, err := tx.Run.WithContext(ctx).Where(tx.Run.ID.Eq(runID)).Update(tx.Run.HarnessPID, pid)
		return nil, err
	})
}

func (s *RunScheduler) requireSession(ctx context.Context, sessionID string) (*model.Session, error) {
	sess, err := s.db.ReaderQuery.Session.WithContext(ctx).
		Where(s.db.ReaderQuery.Session.ID.Eq(sessionID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Session %q not found.", sessionID))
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
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Run %q not found.", runID))
		}
		return nil, fmt.Errorf("load run %q: %w", runID, err)
	}
	return row, nil
}

func (s *RunScheduler) assertNoActiveRun(ctx context.Context, sessionID string) error {
	if s.ActiveRunID(sessionID) != nil {
		return errno.RunActive.WithMessage(fmt.Sprintf("Session %q has an active run.", sessionID))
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
		return errno.RunActive.WithMessage(fmt.Sprintf("Session %q has an active run %q.", sessionID, row.ID))
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("check active run for session %q: %w", sessionID, err)
	}
	return nil
}

func (s *RunScheduler) readBoolSetting(ctx context.Context, key string, fallback bool) bool {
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
	harness HarnessID,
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
	_, _ = s.bus.Publish(sessRow.ID, EventContextUpdated, harness, &rid, ContextUpdatedEventPayload{
		Tokens:        outcome.ContextTokens,
		PrevTokens:    &prev,
		Window:        window,
		ContextTokens: outcome.ContextTokens,
		ContextWindow: window,
		Breakdown:     outcome.ContextBreakdown,
	})
}

func (s *RunScheduler) publishRunState(sessionID string, harness HarnessID, runID string, status RunStatus) {
	if s.bus == nil || s.bus.IsClosed() {
		return
	}
	rid := runID
	_, _ = s.bus.Publish(sessionID, EventRunState, harness, &rid, RunStateEventPayload{Status: string(status)})
}
