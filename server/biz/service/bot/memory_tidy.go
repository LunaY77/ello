package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/bytedance/sonic"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	tidyManifestFilename  = "manifest.json"
	tidyTopicsDirname     = "topics"
	tidySnapshotDirPrefix = "tidy-"
)

// PrepareTidy pre-creates a memory_tidy_runs(status="running") audit record.
func (s *MemoryService) PrepareTidy(ctx context.Context, botID string, sessionID *string) (*MemoryTidyRunView, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return nil, err
	}
	if _, err := s.EnsureBotLayout(ctx, botID, ""); err != nil {
		return nil, err
	}
	tidyRunID, err := constants.NewPrefixedID(constants.PrefixMemoryTidyRun)
	if err != nil {
		return nil, fmt.Errorf("generate tidy run id: %w", err)
	}
	snapRel, err := tidySnapshotRel(botID, tidyRunID)
	if err != nil {
		return nil, err
	}
	now := s.db.NowISO()
	row := &model.MemoryTidyRun{
		ID:              tidyRunID,
		BotID:           botID,
		SessionID:       sessionID,
		Status:          string(TidyStatusRunning),
		SnapshotDir:     snapRel,
		DiffSummaryJSON: "{}",
		CreatedAt:       now,
	}
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.MemoryTidyRun.WithContext(ctx).Create(row); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "memory_tidy",
			Action:   dal.ChangeActionCreated,
			EntityID: tidyRunID,
			Scope:    map[string]string{"bot_id": botID},
			Patch:    memoryTidyPatch{Status: TidyStatusRunning, SnapshotDir: snapRel},
		}}, nil
	}); err != nil {
		return nil, err
	}
	v := tidyRowToView(row)
	return &v, nil
}

// RunTidy performs an end-to-end Memory Tidy run: creates the audit row, writes
// a pre-tidy snapshot via os.OpenRoot, applies non-manual topic mutations,
// persists the unified diff and manifest.json, and emits inferred inbox items.
func (s *MemoryService) RunTidy(ctx context.Context, botID string, sessionID *string, plan TidyPlan) (*MemoryTidyRunView, error) {
	prepared, err := s.PrepareTidy(ctx, botID, sessionID)
	if err != nil {
		return nil, err
	}
	return s.ExecutePreparedTidy(ctx, prepared.ID, plan)
}

// ExecutePreparedTidy executes a previously prepared memory_tidy_runs record
// strictly when its persisted status is still "running".
func (s *MemoryService) ExecutePreparedTidy(ctx context.Context, tidyRunID string, plan TidyPlan) (*MemoryTidyRunView, error) {
	started := time.Now()
	row, err := s.db.ReaderQuery.MemoryTidyRun.WithContext(ctx).Where(s.db.ReaderQuery.MemoryTidyRun.ID.Eq(tidyRunID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Memory tidy run %q was not found.", tidyRunID))
		}
		return nil, err
	}
	if row.Status != string(TidyStatusRunning) {
		return nil, errno.TidyRunStateConflict.WithMessage(
			fmt.Sprintf("Memory tidy run %q has status %q and cannot be executed (expected %q).", tidyRunID, row.Status, TidyStatusRunning),
		)
	}

	mu := s.botLock(row.BotID)
	mu.Lock()
	defer mu.Unlock()

	// Re-check status under the per-bot mutex so concurrent ExecutePreparedTidy
	// invocations on the same tidyRunID cannot race or overwrite snapshots.
	fresh, err := s.db.WriterQuery.MemoryTidyRun.WithContext(ctx).Where(s.db.WriterQuery.MemoryTidyRun.ID.Eq(tidyRunID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Memory tidy run %q was not found.", tidyRunID))
		}
		return nil, err
	}
	if fresh.Status != string(TidyStatusRunning) {
		return nil, errno.TidyRunStateConflict.WithMessage(
			fmt.Sprintf("Memory tidy run %q has status %q and cannot be executed (expected %q).", tidyRunID, fresh.Status, TidyStatusRunning),
		)
	}

	diffSummary, changesCount, execErr := s.runTidyWithLockHeld(fresh.BotID, tidyRunID, plan)
	if execErr != nil {
		durationMS := time.Since(started).Milliseconds()
		_ = s.finishTidyRunTx(ctx, tidyRunID, fresh.BotID, TidyStatusFailed, 0, 0, TidyDiffSummary{}, durationMS)
		return nil, execErr
	}

	if err := s.publishInferredCandidates(ctx, fresh.BotID, fresh.SessionID, plan.InferredCandidates); err != nil {
		durationMS := time.Since(started).Milliseconds()
		_ = s.finishTidyRunTx(ctx, tidyRunID, fresh.BotID, TidyStatusFailed, 0, 0, TidyDiffSummary{}, durationMS)
		return nil, err
	}

	durationMS := max(int64(0), time.Since(started).Milliseconds())
	if err := s.finishTidyRunTx(
		ctx,
		tidyRunID,
		fresh.BotID,
		TidyStatusCompleted,
		int64(plan.SessionsScanned),
		changesCount,
		diffSummary,
		durationMS,
	); err != nil {
		return nil, err
	}
	return s.GetTidyRun(ctx, fresh.BotID, tidyRunID)
}

// GetTidyRun fetches a single memory_tidy_runs record scoped to botID.
func (s *MemoryService) GetTidyRun(ctx context.Context, botID, tidyRunID string) (*MemoryTidyRunView, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return nil, err
	}
	row, err := s.db.ReaderQuery.MemoryTidyRun.WithContext(ctx).Where(s.db.ReaderQuery.MemoryTidyRun.ID.Eq(tidyRunID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Memory tidy run %q was not found.", tidyRunID))
		}
		return nil, err
	}
	if row.BotID != botID {
		return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Memory tidy run %q was not found.", tidyRunID))
	}
	v := tidyRowToView(row)
	return &v, nil
}

// ListTidyRuns returns cursor-paginated Memory Tidy audit history ordered newest first.
func (s *MemoryService) ListTidyRuns(ctx context.Context, botID, cursor string, limit int) (*MemoryTidyRunPage, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return nil, err
	}
	clamped := clampPageLimit(limit, 20, 200)
	curCreatedAt, curID, hasCursor, err := DecodePairCursor(cursor)
	if err != nil {
		return nil, err
	}
	db := s.db.ReaderDB.WithContext(ctx).Model(&model.MemoryTidyRun{}).Where("bot_id = ?", botID)
	if hasCursor {
		db = db.Where("(created_at < ?) OR (created_at = ? AND id < ?)", curCreatedAt, curCreatedAt, curID)
	}
	var rows []*model.MemoryTidyRun
	if err := db.Order("created_at DESC, id DESC").Limit(clamped + 1).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list tidy runs: %w", err)
	}
	hasMore := len(rows) > clamped
	if hasMore {
		rows = rows[:clamped]
	}
	items := make([]MemoryTidyRunView, len(rows))
	for i, r := range rows {
		items[i] = tidyRowToView(r)
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		enc := EncodeCursor(last.CreatedAt, last.ID)
		nextCursor = &enc
	}
	return &MemoryTidyRunPage{Items: items, NextCursor: nextCursor, HasMore: hasMore}, nil
}

// UndoTidyRun rolls back a completed Memory Tidy run from its os.OpenRoot snapshot.
// Missing snapshot artifacts return errno.TidySnapshotMissing (HTTP 409).
func (s *MemoryService) UndoTidyRun(ctx context.Context, botID, tidyRunID string, scope UndoScope) (*UndoTidyResult, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return nil, err
	}
	if scope == "" {
		scope = UndoScopeIndexOnly
	}
	if scope != UndoScopeIndexOnly && scope != UndoScopeFull {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported undo scope %q.", scope))
	}
	snapRel, err := tidySnapshotRel(botID, tidyRunID)
	if err != nil {
		return nil, err
	}

	mu := s.botLock(botID)
	mu.Lock()
	defer mu.Unlock()

	row, err := s.db.ReaderQuery.MemoryTidyRun.WithContext(ctx).Where(s.db.ReaderQuery.MemoryTidyRun.ID.Eq(tidyRunID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Memory tidy run %q was not found.", tidyRunID))
		}
		return nil, err
	}
	if row.BotID != botID {
		return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Memory tidy run %q was not found.", tidyRunID))
	}
	if row.Status == string(TidyStatusUndone) {
		return nil, errno.TidyRunStateConflict.WithMessage(fmt.Sprintf("Tidy run %q has already been undone.", tidyRunID))
	}
	if row.Status != string(TidyStatusCompleted) {
		return nil, errno.TidyRunStateConflict.WithMessage(
			fmt.Sprintf("Tidy run %q with status %q cannot be undone.", tidyRunID, row.Status),
		)
	}

	restored, deleted, skipped, err := s.undoTidyFilesLocked(botID, snapRel, scope)
	if err != nil {
		return nil, err
	}

	undoneAt := s.db.NowISO()
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		res, txErr := tx.MemoryTidyRun.WithContext(ctx).
			Where(tx.MemoryTidyRun.ID.Eq(tidyRunID), tx.MemoryTidyRun.BotID.Eq(botID), tx.MemoryTidyRun.Status.Eq(string(TidyStatusCompleted))).
			UpdateSimple(
				tx.MemoryTidyRun.Status.Value(string(TidyStatusUndone)),
				tx.MemoryTidyRun.UndoneAt.Value(undoneAt),
			)
		if txErr != nil {
			return nil, txErr
		}
		if res.RowsAffected == 0 {
			return nil, errno.TidyRunStateConflict.WithMessage(fmt.Sprintf("Tidy run %q state changed concurrently.", tidyRunID))
		}
		return []dal.OutboxEvent{
			{
				Entity:   "memory_tidy",
				Action:   dal.ChangeActionStateChanged,
				EntityID: tidyRunID,
				Scope:    map[string]string{"bot_id": botID},
				Patch:    memoryTidyPatch{Status: TidyStatusUndone, Scope: scope, UndoneAt: undoneAt},
			},
			{
				Entity:   "memory",
				Action:   dal.ChangeActionUpdated,
				EntityID: botID,
				Scope:    map[string]string{"bot_id": botID},
				Patch:    memoryUndoPatch{UndoneTidyRunID: tidyRunID, Scope: scope},
			},
		}, nil
	}); err != nil {
		return nil, err
	}

	return &UndoTidyResult{
		TidyRunID:             tidyRunID,
		BotID:                 botID,
		Scope:                 scope,
		Status:                TidyStatusUndone,
		UndoneAt:              undoneAt,
		MemoryMDRestored:      true,
		RestoredTopics:        restored,
		DeletedTopics:         deleted,
		SkippedModifiedTopics: skipped,
	}, nil
}

func (s *MemoryService) publishInferredCandidates(
	ctx context.Context,
	botID string,
	sessionID *string,
	candidates []InferredMemoryCandidate,
) error {
	if len(candidates) == 0 {
		return nil
	}
	inboxSvc, err := NewInboxService(s.db, s.logger)
	if err != nil {
		return err
	}
	for _, c := range candidates {
		sessID := c.SourceSessionID
		if sessID == nil {
			sessID = sessionID
		}
		conf := c.Confidence
		payloadBytes, pErr := marshalCanonicalJSON(memoryCandidateInboxPayload{
			BotID:           botID,
			TopicName:       c.TopicName,
			ProposedDiff:    c.Body,
			SourceSessionID: sessID,
			Confidence:      &conf,
		})
		if pErr != nil {
			return pErr
		}
		if _, err := inboxSvc.CreateItem(ctx, CreateInboxItemInput{
			Kind:      InboxKindMemoryCandidate,
			BotID:     botID,
			SessionID: sessID,
			Title:     fmt.Sprintf("Review inferred memory: %s", c.TopicName),
			Summary:   c.Description,
			Payload:   json.RawMessage(payloadBytes),
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *MemoryService) finishTidyRunTx(
	ctx context.Context,
	tidyRunID, botID string,
	status MemoryTidyStatus,
	sessionsScanned, changesCount int64,
	diff TidyDiffSummary,
	durationMS int64,
) error {
	diffJSON, err := sonic.MarshalString(diff)
	if err != nil {
		diffJSON = "{}"
	}
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		res, err := tx.MemoryTidyRun.WithContext(ctx).
			Where(tx.MemoryTidyRun.ID.Eq(tidyRunID), tx.MemoryTidyRun.Status.Eq(string(TidyStatusRunning))).
			UpdateSimple(
				tx.MemoryTidyRun.Status.Value(string(status)),
				tx.MemoryTidyRun.SessionsScanned.Value(sessionsScanned),
				tx.MemoryTidyRun.ChangesCount.Value(changesCount),
				tx.MemoryTidyRun.DiffSummaryJSON.Value(diffJSON),
				tx.MemoryTidyRun.DurationMS.Value(durationMS),
			)
		if err != nil {
			return nil, err
		}
		if res.RowsAffected == 0 {
			return nil, errno.TidyRunStateConflict.WithMessage(fmt.Sprintf("Memory tidy run %q is no longer running.", tidyRunID))
		}
		return []dal.OutboxEvent{{
			Entity:   "memory_tidy",
			Action:   dal.ChangeActionUpdated,
			EntityID: tidyRunID,
			Scope:    map[string]string{"bot_id": botID},
			Patch: memoryTidyFinishedPatch{
				Status:          status,
				ChangesCount:    changesCount,
				SessionsScanned: sessionsScanned,
			},
		}}, nil
	})
}

func (s *MemoryService) latestTidyRun(ctx context.Context, botID string) (MemoryTidyRunView, bool, error) {
	row, err := s.db.ReaderQuery.MemoryTidyRun.WithContext(ctx).
		Where(s.db.ReaderQuery.MemoryTidyRun.BotID.Eq(botID)).
		Order(s.db.ReaderQuery.MemoryTidyRun.CreatedAt.Desc(), s.db.ReaderQuery.MemoryTidyRun.ID.Desc()).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return MemoryTidyRunView{}, false, nil
		}
		return MemoryTidyRunView{}, false, fmt.Errorf("load latest tidy run: %w", err)
	}
	return tidyRowToView(row), true, nil
}

func tidySnapshotRel(botID, tidyRunID string) (string, error) {
	safeBot, err := ValidateSafeSegment(botID, "bot_id")
	if err != nil {
		return "", err
	}
	safeRun, err := ValidateSafeSegment(tidyRunID, "tidy_run_id")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("bots/%s/snapshots/%s%s", safeBot, tidySnapshotDirPrefix, safeRun), nil
}

func tidyRowToView(row *model.MemoryTidyRun) MemoryTidyRunView {
	diff := TidyDiffSummary{
		Adds:    []string{},
		Updates: []TidyUpdateEntry{},
		Deletes: []string{},
		Skipped: []TidySkippedEntry{},
	}
	if row.DiffSummaryJSON != "" {
		_ = json.Unmarshal([]byte(row.DiffSummaryJSON), &diff)
	}
	return MemoryTidyRunView{
		ID:              row.ID,
		BotID:           row.BotID,
		SessionID:       row.SessionID,
		Status:          MemoryTidyStatus(row.Status),
		SnapshotDir:     row.SnapshotDir,
		SessionsScanned: row.SessionsScanned,
		ChangesCount:    row.ChangesCount,
		DiffSummary:     diff,
		DurationMS:      row.DurationMS,
		CreatedAt:       row.CreatedAt,
		UndoneAt:        row.UndoneAt,
	}
}
