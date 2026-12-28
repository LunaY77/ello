package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/bytedance/sonic"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/dalfield"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/page"
)

const (
	tidyManifestFilename  = "manifest.json"
	tidyTopicsDirname     = "topics"
	tidySnapshotDirPrefix = "tidy-"

	// DefaultMemoryTidyLeaseDuration is the automatic expiry window for
	// bots.memory_tidy_lease_until so crashed tidy workers never deadlock a Bot.
	DefaultMemoryTidyLeaseDuration = 5 * time.Minute

	// ReasonManualMaintenance is the canonical skip reason_code recorded when
	// Memory Tidy leaves a maintenance="manual" topic untouched, matching the
	// frontend MemoryTidyReceipt audit view.
	ReasonManualMaintenance = "manual_maintenance"
	// ReasonMemoryGenerationChanged is recorded when concurrent external memory
	// edits bump bots.memory_generation while a TidyPlan was being computed.
	ReasonMemoryGenerationChanged = "memory_generation_changed"
	// ReasonRetireCapExceeded is recorded when net deletes/retires exceed the
	// 25% single-run safety cap.
	ReasonRetireCapExceeded = "retire_cap_exceeded"
	// ReasonProtectedDocument is recorded when an op targets SOUL.md / RULES.md.
	ReasonProtectedDocument = "protected_document"
)

type tidySnapshotManifest struct {
	TidyRunID    string                       `json:"tidy_run_id"`
	BotID        string                       `json:"bot_id"`
	CreatedAt    string                       `json:"created_at"`
	MemoryMD     tidySnapshotMemoryMDMeta     `json:"memory_md"`
	TopicsBefore map[string]tidyTopicSnapMeta `json:"topics_before"`
	Mutations    tidyManifestMutations        `json:"mutations"`
}

type tidySnapshotMemoryMDMeta struct {
	Existed    bool   `json:"existed"`
	BeforeETag string `json:"before_etag"`
	AfterETag  string `json:"after_etag"`
}

type tidyTopicSnapMeta struct {
	URI          string      `json:"uri"`
	Revision     string      `json:"revision"`
	Maintenance  Maintenance `json:"maintenance"`
	SnapshotFile string      `json:"snapshot_file"`
}

type tidyManifestMutations struct {
	Added   []tidyManifestAdded   `json:"added"`
	Updated []tidyManifestUpdated `json:"updated"`
	Retired []tidyManifestDeleted `json:"retired,omitempty"`
	Deleted []tidyManifestDeleted `json:"deleted"`
}

type tidyManifestAdded struct {
	Topic    string `json:"topic"`
	URI      string `json:"uri"`
	AfterRev string `json:"after_rev"`
}

type tidyManifestUpdated struct {
	Topic        string `json:"topic"`
	URI          string `json:"uri"`
	BeforeRev    string `json:"before_rev"`
	AfterRev     string `json:"after_rev"`
	SnapshotFile string `json:"snapshot_file"`
}

type tidyManifestDeleted struct {
	Topic        string `json:"topic"`
	URI          string `json:"uri"`
	BeforeRev    string `json:"before_rev"`
	SnapshotFile string `json:"snapshot_file"`
}

type preTidySnapshot struct {
	beforeBytes   []byte
	beforeExisted bool
	beforeText    string
	topicsBefore  map[string]tidyTopicSnapMeta
}

// PrepareTidy atomically acquires the 5-minute SQLite timeout lease
// (bots.memory_tidy_lease_until / bots.memory_tidy_lease_owner) and pre-creates
// a memory_tidy_runs(status="running") audit record. Returns errno.ResourceBusy
// when another unexpired tidy run already holds the lease.
func (s *Service) PrepareTidy(ctx context.Context, botID string, sessionID *string) (*TidyRunView, error) {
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
	nowTime := s.db.Now()
	now := dal.FormatISO(nowTime)
	leaseUntil := dal.FormatISO(nowTime.Add(DefaultMemoryTidyLeaseDuration))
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
		botRow, bErr := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).First()
		if bErr != nil {
			if errors.Is(bErr, gorm.ErrRecordNotFound) {
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
			}
			return nil, bErr
		}
		if botRow.MemoryTidyLeaseUntil != nil && strings.TrimSpace(*botRow.MemoryTidyLeaseUntil) != "" {
			if expTime, pErr := dal.ParseISO(*botRow.MemoryTidyLeaseUntil); pErr == nil && expTime.After(nowTime) {
				owner := ""
				if botRow.MemoryTidyLeaseOwner != nil {
					owner = *botRow.MemoryTidyLeaseOwner
				}
				return nil, errno.ResourceBusy.WithMessage(
					fmt.Sprintf("Memory tidy is already running for bot %q (owner=%s, lease_until=%s).", botID, owner, *botRow.MemoryTidyLeaseUntil),
				)
			}
		}
		if _, uErr := tx.Bot.WithContext(ctx).
			Where(tx.Bot.ID.Eq(botID)).
			UpdateSimple(
				tx.Bot.MemoryTidyLeaseOwner.Value(tidyRunID),
				tx.Bot.MemoryTidyLeaseUntil.Value(leaseUntil),
			); uErr != nil {
			return nil, uErr
		}
		if err := tx.MemoryTidyRun.WithContext(ctx).Create(row); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "memory_tidy",
			Action:   dal.ChangeActionCreated,
			EntityID: tidyRunID,
			Scope:    map[string]string{"bot_id": botID},
			Patch:    tidyPatch{Status: TidyStatusRunning, SnapshotDir: snapRel},
		}}, nil
	}); err != nil {
		return nil, err
	}
	v := tidyRowToView(row)
	return &v, nil
}

// RunTidy performs an end-to-end Memory Tidy run: acquires the SQLite lease and
// creates the audit row, writes a pre-tidy snapshot via os.OpenRoot, applies
// non-manual topic mutations, persists the unified diff and manifest.json,
// updates SQLite FTS5, and emits inferred inbox items.
func (s *Service) RunTidy(ctx context.Context, botID string, sessionID *string, plan TidyPlan) (*TidyRunView, error) {
	prepared, err := s.PrepareTidy(ctx, botID, sessionID)
	if err != nil {
		return nil, err
	}
	return s.ExecutePreparedTidy(ctx, prepared.ID, plan)
}

// ExecutePreparedTidy executes a previously prepared memory_tidy_runs record
// strictly when its persisted status is still "running".
func (s *Service) ExecutePreparedTidy(ctx context.Context, tidyRunID string, plan TidyPlan) (*TidyRunView, error) {
	started := time.Now()
	row, err := s.db.ReaderQuery.MemoryTidyRun.WithContext(ctx).Where(s.db.ReaderQuery.MemoryTidyRun.ID.Eq(tidyRunID)).First()
	if err != nil {
		if ctx.Err() != nil {
			cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if fallbackRow, fErr := s.db.ReaderQuery.MemoryTidyRun.WithContext(cleanCtx).
				Where(s.db.ReaderQuery.MemoryTidyRun.ID.Eq(tidyRunID)).First(); fErr == nil && fallbackRow.Status == string(TidyStatusRunning) {
				_ = s.finishTidyRunTx(cleanCtx, tidyRunID, fallbackRow.BotID, TidyStatusFailed, 0, 0, TidyDiffSummary{}, 0)
			}
			return nil, err
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Memory tidy run %q was not found.", tidyRunID))
		}
		return nil, err
	}
	if row.Status != string(TidyStatusRunning) {
		return nil, errno.Conflict.WithMessage(
			fmt.Sprintf("Memory tidy run %q has status %q and cannot be executed (expected %q).", tidyRunID, row.Status, TidyStatusRunning),
		)
	}

	unlock := s.locks.Lock("bot:" + row.BotID)
	defer unlock()

	// Re-check status under the per-bot mutex using the read pool so concurrent
	// ExecutePreparedTidy invocations on the same tidyRunID cannot race.
	fresh, err := s.db.ReaderQuery.MemoryTidyRun.WithContext(ctx).Where(s.db.ReaderQuery.MemoryTidyRun.ID.Eq(tidyRunID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Memory tidy run %q was not found.", tidyRunID))
		}
		return nil, err
	}
	if fresh.Status != string(TidyStatusRunning) {
		return nil, errno.Conflict.WithMessage(
			fmt.Sprintf("Memory tidy run %q has status %q and cannot be executed (expected %q).", tidyRunID, fresh.Status, TidyStatusRunning),
		)
	}

	// Enforce memory_generation fence when BaseGeneration was captured before planning.
	generationDrifted := false
	if plan.BaseGeneration != nil {
		botRow, bErr := s.requireBot(ctx, fresh.BotID)
		if bErr != nil {
			durationMS := max(int64(0), time.Since(started).Milliseconds())
			if failErr := s.finishTidyRunTx(ctx, tidyRunID, fresh.BotID, TidyStatusFailed, 0, 0, TidyDiffSummary{}, durationMS); failErr != nil {
				s.logger.ErrorContext(ctx, "memory tidy: failed to persist failed status after bot lookup error",
					"tidy_run_id", tidyRunID, "bot_id", fresh.BotID, "lookup_error", bErr, "persist_error", failErr)
			}
			return nil, bErr
		}
		if botRow.MemoryGeneration != *plan.BaseGeneration {
			generationDrifted = true
		}
	}

	diffSummary, changesCount, execErr := s.runTidyWithLockHeld(fresh.BotID, tidyRunID, plan, generationDrifted)
	if execErr != nil {
		durationMS := time.Since(started).Milliseconds()
		if failErr := s.finishTidyRunTx(ctx, tidyRunID, fresh.BotID, TidyStatusFailed, 0, 0, TidyDiffSummary{}, durationMS); failErr != nil {
			s.logger.ErrorContext(ctx, "memory tidy: failed to persist failed status",
				"tidy_run_id", tidyRunID, "bot_id", fresh.BotID, "exec_error", execErr, "persist_error", failErr)
		}
		return nil, execErr
	}

	if changesCount > 0 {
		if rootRel, rErr := botRootRel(fresh.BotID); rErr == nil {
			if _, idxErr := s.rebuildBotScopeLocked(ctx, fresh.BotID, rootRel); idxErr != nil {
				s.logger.WarnContext(ctx, "memory tidy: failed to sync FTS5 index after tidy mutations",
					"bot_id", fresh.BotID, "tidy_run_id", tidyRunID, "error", idxErr)
			}
		}
	}

	if err := s.publishInferredCandidates(ctx, fresh.BotID, fresh.SessionID, plan.InferredCandidates); err != nil {
		durationMS := time.Since(started).Milliseconds()
		if failErr := s.finishTidyRunTx(ctx, tidyRunID, fresh.BotID, TidyStatusFailed, 0, 0, TidyDiffSummary{}, durationMS); failErr != nil {
			s.logger.ErrorContext(ctx, "memory tidy: failed to persist failed status after candidate publish error",
				"tidy_run_id", tidyRunID, "bot_id", fresh.BotID, "publish_error", err, "persist_error", failErr)
		}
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
	if changesCount > 0 {
		s.notifyMemoryMutation(WriteCaller{}, "bot", fresh.BotID)
	}
	return s.GetTidyRun(ctx, fresh.BotID, tidyRunID)
}

// GetTidyRun fetches a single memory_tidy_runs record scoped to botID.
func (s *Service) GetTidyRun(ctx context.Context, botID, tidyRunID string) (*TidyRunView, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return nil, err
	}
	row, err := s.db.ReaderQuery.MemoryTidyRun.WithContext(ctx).Where(s.db.ReaderQuery.MemoryTidyRun.ID.Eq(tidyRunID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Memory tidy run %q was not found.", tidyRunID))
		}
		return nil, err
	}
	if row.BotID != botID {
		return nil, errno.NotFound.WithMessage(fmt.Sprintf("Memory tidy run %q was not found.", tidyRunID))
	}
	v := tidyRowToView(row)
	return &v, nil
}

// ListTidyRuns returns cursor-paginated Memory Tidy audit history ordered newest first.
func (s *Service) ListTidyRuns(ctx context.Context, botID, cursor string, limit int) (*TidyRunPage, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return nil, err
	}
	clamped := page.ClampLimit(limit, 20, 200)
	curCreatedAt, curID, hasCursor, err := page.DecodePairCursor(cursor)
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
	items := make([]TidyRunView, len(rows))
	for i, r := range rows {
		items[i] = tidyRowToView(r)
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		enc := page.EncodeCursor(last.CreatedAt, last.ID)
		nextCursor = &enc
	}
	return &TidyRunPage{Items: items, NextCursor: nextCursor, HasMore: hasMore}, nil
}

// UndoTidyRun rolls back a completed Memory Tidy run from its os.OpenRoot snapshot.
// Missing snapshot artifacts return errno.Conflict (HTTP 409).
func (s *Service) UndoTidyRun(ctx context.Context, botID, tidyRunID string, scope UndoScope) (*UndoTidyResult, error) {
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

	unlock := s.locks.Lock("bot:" + botID)
	defer unlock()

	row, err := s.db.ReaderQuery.MemoryTidyRun.WithContext(ctx).Where(s.db.ReaderQuery.MemoryTidyRun.ID.Eq(tidyRunID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Memory tidy run %q was not found.", tidyRunID))
		}
		return nil, err
	}
	if row.BotID != botID {
		return nil, errno.NotFound.WithMessage(fmt.Sprintf("Memory tidy run %q was not found.", tidyRunID))
	}
	if row.Status == string(TidyStatusUndone) {
		return nil, errno.Conflict.WithMessage(fmt.Sprintf("Tidy run %q has already been undone.", tidyRunID))
	}
	if row.Status != string(TidyStatusCompleted) {
		return nil, errno.Conflict.WithMessage(
			fmt.Sprintf("Tidy run %q with status %q cannot be undone.", tidyRunID, row.Status),
		)
	}

	restored, deleted, skipped, err := s.undoTidyFilesLocked(botID, snapRel, scope)
	if err != nil {
		return nil, err
	}

	if scope == UndoScopeFull {
		if rootRel, rErr := botRootRel(botID); rErr == nil {
			_, _ = s.rebuildBotScopeLocked(ctx, botID, rootRel)
		}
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
			return nil, errno.Conflict.WithMessage(fmt.Sprintf("Tidy run %q state changed concurrently.", tidyRunID))
		}
		if err := incrementBotMemoryGenerationInTx(ctx, tx, botID, undoneAt); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{
			{
				Entity:   "memory_tidy",
				Action:   dal.ChangeActionStateChanged,
				EntityID: tidyRunID,
				Scope:    map[string]string{"bot_id": botID},
				Patch:    tidyPatch{Status: TidyStatusUndone, Scope: scope, UndoneAt: undoneAt},
			},
			{
				Entity:   "memory",
				Action:   dal.ChangeActionUpdated,
				EntityID: botID,
				Scope:    map[string]string{"bot_id": botID},
				Patch:    undoPatch{UndoneTidyRunID: tidyRunID, Scope: scope},
			},
		}, nil
	}); err != nil {
		return nil, err
	}

	s.notifyMemoryMutation(WriteCaller{}, "bot", botID)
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

func (s *Service) runTidyWithLockHeld(
	botID, tidyRunID string,
	plan TidyPlan,
	generationDrifted bool,
) (TidyDiffSummary, int64, error) {
	rootRel, err := botRootRel(botID)
	if err != nil {
		return TidyDiffSummary{}, 0, err
	}
	snapRel, err := tidySnapshotRel(botID, tidyRunID)
	if err != nil {
		return TidyDiffSummary{}, 0, err
	}

	topicsBefore, _, err := listTopicsInSandboxDir(s.sandbox, rootRel+"/memory", true)
	if err != nil {
		return TidyDiffSummary{}, 0, err
	}
	snap, err := s.capturePreTidySnapshot(botID, rootRel, snapRel, topicsBefore)
	if err != nil {
		return TidyDiffSummary{}, 0, err
	}

	var (
		diffSummary TidyDiffSummary
		manifestMut tidyManifestMutations
	)
	if generationDrifted {
		diffSummary = buildGenerationDriftedSummary(botID, topicsBefore, plan)
	} else {
		diffSummary, manifestMut, err = s.applyTidyMutations(botID, rootRel+"/memory", topicsBefore, plan)
		if err != nil {
			return TidyDiffSummary{}, 0, err
		}
	}
	if err := s.writeInferredCandidatesFiles(rootRel+"/memory/inferred", plan.InferredCandidates); err != nil {
		return TidyDiffSummary{}, 0, err
	}

	topicChanges := int64(len(diffSummary.Adds) + len(diffSummary.Updates) + len(diffSummary.Deletes))
	afterText := snap.beforeText
	if topicChanges > 0 || plan.MemoryMDOverride != nil || !snap.beforeExisted {
		topicsAfter, _, lErr := listTopicsInSandboxDir(s.sandbox, rootRel+"/memory", true)
		if lErr != nil {
			return TidyDiffSummary{}, 0, lErr
		}
		afterText = renderMemoryIndex(topicsAfter)
		if plan.MemoryMDOverride != nil && !generationDrifted {
			afterText = *plan.MemoryMDOverride
		}
	}

	memChanged, memDiff, err := s.finalizeTidySnapshot(botID, rootRel, tidyRunID, snapRel, snap, manifestMut, afterText)
	if err != nil {
		return TidyDiffSummary{}, 0, err
	}
	diffSummary.MemoryMDDiff = memDiff
	changesCount := topicChanges
	if memChanged && topicChanges == 0 {
		changesCount = 1
	}
	return diffSummary, changesCount, nil
}

func buildGenerationDriftedSummary(botID string, topicsBefore []*parsedTopicFile, plan TidyPlan) TidyDiffSummary {
	summary := TidyDiffSummary{
		Adds:    []string{},
		Updates: []TidyUpdateEntry{},
		Deletes: []string{},
		Skipped: []TidySkippedEntry{},
	}
	seen := make(map[string]struct{})
	addSkip := func(name, reason string) {
		if name == "" {
			return
		}
		uri := BotURI(botID, name)
		key := uri + "|" + reason
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		summary.Skipped = append(summary.Skipped, TidySkippedEntry{URI: uri, ReasonCode: reason})
	}
	for _, t := range topicsBefore {
		if t.Maintenance == MaintenanceManual {
			addSkip(t.Name, ReasonManualMaintenance)
		}
	}
	for _, d := range plan.Adds {
		addSkip(d.Name, ReasonMemoryGenerationChanged)
	}
	for _, d := range plan.Updates {
		addSkip(d.Name, ReasonMemoryGenerationChanged)
	}
	for _, name := range plan.Retires {
		addSkip(name, ReasonMemoryGenerationChanged)
	}
	for _, name := range plan.Deletes {
		addSkip(name, ReasonMemoryGenerationChanged)
	}
	for _, pre := range plan.PreSkipped {
		key := pre.URI + "|" + pre.ReasonCode
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		summary.Skipped = append(summary.Skipped, pre)
	}
	return summary
}

func (s *Service) capturePreTidySnapshot(
	botID, rootRel, snapRel string,
	topics []*parsedTopicFile,
) (*preTidySnapshot, error) {
	if err := s.sandbox.EnsureDir(snapRel + "/" + tidyTopicsDirname); err != nil {
		return nil, err
	}
	beforeBytes, _, existed, err := s.sandbox.ReadRegularFile(rootRel + "/" + MemoryIndexFilename)
	if err != nil {
		return nil, err
	}
	if _, err := s.sandbox.WriteFileAtomic(snapRel+"/"+MemoryIndexFilename, beforeBytes); err != nil {
		return nil, err
	}
	topicsBefore := make(map[string]tidyTopicSnapMeta, len(topics))
	for _, t := range topics {
		topicSnapRel := tidyTopicsDirname + "/" + t.Name + ".md"
		if _, err := s.sandbox.WriteFileAtomic(snapRel+"/"+topicSnapRel, t.RawBytes); err != nil {
			return nil, err
		}
		topicsBefore[t.Name] = tidyTopicSnapMeta{
			URI:          BotURI(botID, t.Name),
			Revision:     t.Revision,
			Maintenance:  t.Maintenance,
			SnapshotFile: topicSnapRel,
		}
	}
	return &preTidySnapshot{
		beforeBytes:   beforeBytes,
		beforeExisted: existed,
		beforeText:    string(beforeBytes),
		topicsBefore:  topicsBefore,
	}, nil
}

func (s *Service) applyTidyMutations(
	botID, memRel string,
	topicsBefore []*parsedTopicFile,
	plan TidyPlan,
) (TidyDiffSummary, tidyManifestMutations, error) {
	byName := make(map[string]*parsedTopicFile, len(topicsBefore))
	for _, t := range topicsBefore {
		byName[t.Name] = t
	}
	summary := TidyDiffSummary{
		Adds:    []string{},
		Updates: []TidyUpdateEntry{},
		Deletes: []string{},
		Skipped: []TidySkippedEntry{},
	}
	var mut tidyManifestMutations
	skippedSeen := make(map[string]struct{})
	skip := func(topicName, reasonCode string) {
		uri := BotURI(botID, topicName)
		key := uri + "|" + reasonCode
		if _, exists := skippedSeen[key]; exists {
			return
		}
		skippedSeen[key] = struct{}{}
		summary.Skipped = append(summary.Skipped, TidySkippedEntry{URI: uri, ReasonCode: reasonCode})
	}

	for _, t := range topicsBefore {
		if t.Maintenance == MaintenanceManual {
			skip(t.Name, ReasonManualMaintenance)
		}
	}
	for _, pre := range plan.PreSkipped {
		key := pre.URI + "|" + pre.ReasonCode
		if _, exists := skippedSeen[key]; exists {
			continue
		}
		skippedSeen[key] = struct{}{}
		summary.Skipped = append(summary.Skipped, pre)
	}

	nowISO := s.db.NowISO()
	for _, d := range plan.Adds {
		if existing, ok := byName[d.Name]; ok {
			if existing.Maintenance == MaintenanceManual {
				skip(d.Name, ReasonManualMaintenance)
			} else {
				skip(d.Name, "already_exists")
			}
			continue
		}
		if d.UpdatedAt == "" {
			d.UpdatedAt = nowISO
		}
		if d.Source == "" {
			d.Source = SourceAgent
		}
		loaded, _, err := writeTopicInSandboxDir(s.sandbox, memRel, d, nil, true)
		if err != nil {
			if errors.Is(err, errno.RevisionConflict) {
				skip(d.Name, "conflict")
				continue
			}
			return summary, mut, err
		}
		uri := BotURI(botID, d.Name)
		summary.Adds = append(summary.Adds, uri)
		byName[d.Name] = loaded
		mut.Added = append(mut.Added, tidyManifestAdded{Topic: d.Name, URI: uri, AfterRev: loaded.Revision})
	}

	for _, d := range plan.Updates {
		existing, ok := byName[d.Name]
		if !ok {
			skip(d.Name, "not_found")
			continue
		}
		if existing.Maintenance == MaintenanceManual {
			skip(d.Name, ReasonManualMaintenance)
			continue
		}
		beforeRev := existing.Revision
		if d.UpdatedAt == "" {
			d.UpdatedAt = nowISO
		}
		if d.Source == "" {
			d.Source = existing.Source
		}
		if d.CodeRefs == nil {
			d.CodeRefs = existing.CodeRefs
		}
		loaded, _, err := writeTopicInSandboxDir(s.sandbox, memRel, d, &beforeRev, true)
		if err != nil {
			if errors.Is(err, errno.RevisionConflict) {
				skip(d.Name, "concurrent_modification")
				continue
			}
			return summary, mut, err
		}
		if loaded.Revision == beforeRev {
			skip(d.Name, "unchanged")
			continue
		}
		uri := BotURI(botID, d.Name)
		summary.Updates = append(summary.Updates, TidyUpdateEntry{URI: uri, BeforeRev: beforeRev, AfterRev: loaded.Revision})
		byName[d.Name] = loaded
		mut.Updated = append(mut.Updated, tidyManifestUpdated{
			Topic:        d.Name,
			URI:          uri,
			BeforeRev:    beforeRev,
			AfterRev:     loaded.Revision,
			SnapshotFile: tidyTopicsDirname + "/" + d.Name + ".md",
		})
	}

	for _, name := range plan.Retires {
		if err := ValidateTopicName(name); err != nil {
			skip(name, ReasonProtectedDocument)
			continue
		}
		existing, ok := byName[name]
		if !ok {
			skip(name, "not_found")
			continue
		}
		if existing.Maintenance == MaintenanceManual {
			skip(name, ReasonManualMaintenance)
			continue
		}
		beforeRev := existing.Revision
		meta := plan.RetireMeta[name]
		supersededBy := strings.TrimSpace(meta.SupersededBy)
		if supersededBy == name || (supersededBy != "" && ValidateTopicName(supersededBy) != nil) {
			supersededBy = ""
		}
		reason := strings.TrimSpace(meta.Reason)
		if reason == "" {
			reason = "retired by memory tidy"
		}
		if _, err := archiveTopicInSandboxDir(s.sandbox, memRel, name, &beforeRev, supersededBy, reason, nowISO, true); err != nil {
			if errors.Is(err, errno.RevisionConflict) {
				skip(name, "concurrent_modification")
				continue
			}
			return summary, mut, err
		}
		uri := BotURI(botID, name)
		summary.Deletes = append(summary.Deletes, uri)
		delete(byName, name)
		mut.Retired = append(mut.Retired, tidyManifestDeleted{
			Topic:        name,
			URI:          uri,
			BeforeRev:    beforeRev,
			SnapshotFile: tidyTopicsDirname + "/" + name + ".md",
		})
	}

	for _, name := range plan.Deletes {
		if err := ValidateTopicName(name); err != nil {
			return summary, mut, err
		}
		existing, ok := byName[name]
		if !ok {
			skip(name, "not_found")
			continue
		}
		if existing.Maintenance == MaintenanceManual {
			skip(name, ReasonManualMaintenance)
			continue
		}
		beforeRev := existing.Revision
		if err := deleteTopicInSandboxDir(s.sandbox, memRel, name, beforeRev, true); err != nil {
			if errors.Is(err, errno.RevisionConflict) {
				skip(name, "concurrent_modification")
				continue
			}
			return summary, mut, err
		}
		uri := BotURI(botID, name)
		summary.Deletes = append(summary.Deletes, uri)
		delete(byName, name)
		mut.Deleted = append(mut.Deleted, tidyManifestDeleted{
			Topic:        name,
			URI:          uri,
			BeforeRev:    beforeRev,
			SnapshotFile: tidyTopicsDirname + "/" + name + ".md",
		})
	}

	return summary, mut, nil
}

func (s *Service) writeInferredCandidatesFiles(inferredRel string, candidates []InferredCandidate) error {
	if len(candidates) == 0 {
		return nil
	}
	if err := s.sandbox.EnsureDir(inferredRel); err != nil {
		return err
	}
	nowISO := s.db.NowISO()
	for _, c := range candidates {
		if err := ValidateTopicName(c.TopicName); err != nil {
			s.logger.Warn("memory tidy: skipping inferred candidate with invalid topic name",
				"topic_name", c.TopicName, "error", err)
			continue
		}
		if err := s.ValidateMemoryContentSafety(c.Description, c.Body); err != nil {
			s.logger.Warn("memory tidy: skipping unsafe inferred candidate",
				"topic_name", c.TopicName, "error", err)
			continue
		}
		memType := c.MemoryType
		if _, ok := validTypes[memType]; !ok {
			memType = TypeUser
		}
		src := c.Source
		if src == "" {
			src = SourceAgent
		}
		raw, err := renderTopicMarkdown(TopicDraft{
			Name:        c.TopicName,
			Description: c.Description,
			Type:        memType,
			Body:        c.Body,
			Status:      TopicStatusActive,
			UpdatedAt:   nowISO,
			Source:      src,
		})
		if err != nil {
			return err
		}
		if _, err := s.sandbox.WriteFileAtomic(inferredRel+"/"+c.TopicName+".md", raw); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) finalizeTidySnapshot(
	botID, rootRel, tidyRunID, snapRel string,
	snap *preTidySnapshot,
	mut tidyManifestMutations,
	afterText string,
) (bool, string, error) {
	afterBytes := []byte(afterText)
	changed := string(afterBytes) != string(snap.beforeBytes)
	if changed || !snap.beforeExisted {
		if _, err := s.sandbox.WriteFileAtomic(rootRel+"/"+MemoryIndexFilename, afterBytes); err != nil {
			return false, "", err
		}
	}
	manifest := tidySnapshotManifest{
		TidyRunID: tidyRunID,
		BotID:     botID,
		CreatedAt: s.db.NowISO(),
		MemoryMD: tidySnapshotMemoryMDMeta{
			Existed:    snap.beforeExisted,
			BeforeETag: ComputeETag(snap.beforeBytes),
			AfterETag:  ComputeETag(afterBytes),
		},
		TopicsBefore: snap.topicsBefore,
		Mutations:    mut,
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return false, "", fmt.Errorf("marshal tidy manifest: %w", err)
	}
	if _, err := s.sandbox.WriteFileAtomic(snapRel+"/"+tidyManifestFilename, manifestBytes); err != nil {
		return false, "", err
	}
	s.pruneOldSnapshots(rootRel+"/snapshots", tidySnapshotDirPrefix+tidyRunID)
	return changed, buildUnifiedDiff(snap.beforeText, afterText), nil
}

func (s *Service) pruneOldSnapshots(snapsDirRel, keepName string) {
	entries, err := s.sandbox.ListDirEntries(snapsDirRel)
	if err != nil {
		s.logger.Warn("memory tidy: failed to list snapshot directory for pruning",
			"dir", snapsDirRel, "error", err)
		return
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), tidySnapshotDirPrefix) {
			names = append(names, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	if len(names) <= s.maxSnapshots {
		return
	}
	for _, stale := range names[s.maxSnapshots:] {
		if stale == keepName {
			continue
		}
		staleRel := snapsDirRel + "/" + stale
		if rmErr := s.sandbox.RemoveSubtree(staleRel); rmErr != nil {
			s.logger.Warn("memory tidy: failed to prune stale snapshot",
				"snapshot_dir", staleRel, "error", rmErr)
		}
	}
}

func (s *Service) undoTidyFilesLocked(
	botID, snapRel string,
	scope UndoScope,
) (restoredTopics, deletedTopics []string, skipped []SkippedModifiedTopic, err error) {
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, nil, nil, err
	}
	manifest, snapMemBytes, err := s.loadSnapshotArtifacts(snapRel)
	if err != nil {
		return nil, nil, nil, err
	}
	restoredTopics = []string{}
	deletedTopics = []string{}
	skipped = []SkippedModifiedTopic{}

	if scope == UndoScopeFull {
		memRel := rootRel + "/memory"
		for _, entry := range manifest.Mutations.Added {
			targetRel := memRel + "/" + entry.Topic + ".md"
			raw, _, exists, rErr := s.sandbox.ReadRegularFile(targetRel)
			if rErr != nil {
				return nil, nil, nil, rErr
			}
			if !exists {
				continue
			}
			if ComputeTopicRevision(raw) == entry.AfterRev {
				if rmErr := s.sandbox.RemoveRegularFile(targetRel); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
					return nil, nil, nil, rmErr
				}
				deletedTopics = append(deletedTopics, entry.URI)
			} else {
				skipped = append(skipped, SkippedModifiedTopic{
					URI:        entry.URI,
					Topic:      entry.Topic,
					ReasonCode: "modified_after_tidy",
				})
			}
		}

		for _, entry := range manifest.Mutations.Updated {
			targetRel := memRel + "/" + entry.Topic + ".md"
			raw, _, exists, rErr := s.sandbox.ReadRegularFile(targetRel)
			if rErr != nil {
				return nil, nil, nil, rErr
			}
			if !exists || ComputeTopicRevision(raw) != entry.AfterRev {
				skipped = append(skipped, SkippedModifiedTopic{
					URI:        entry.URI,
					Topic:      entry.Topic,
					ReasonCode: "modified_after_tidy",
				})
				continue
			}
			snapRaw, _, snapExists, sErr := s.sandbox.ReadRegularFile(snapRel + "/" + entry.SnapshotFile)
			if sErr != nil {
				return nil, nil, nil, sErr
			}
			if !snapExists {
				return nil, nil, nil, errno.Conflict.WithMessage(fmt.Sprintf("Snapshot topic file missing: %s", entry.SnapshotFile))
			}
			if _, wErr := s.sandbox.WriteFileAtomic(targetRel, snapRaw); wErr != nil {
				return nil, nil, nil, wErr
			}
			restoredTopics = append(restoredTopics, entry.URI)
		}

		for _, entry := range manifest.Mutations.Retired {
			targetRel := memRel + "/" + entry.Topic + ".md"
			_, _, exists, rErr := s.sandbox.ReadRegularFile(targetRel)
			if rErr != nil {
				return nil, nil, nil, rErr
			}
			if exists {
				skipped = append(skipped, SkippedModifiedTopic{
					URI:        entry.URI,
					Topic:      entry.Topic,
					ReasonCode: "recreated_after_tidy",
				})
				continue
			}
			snapRaw, _, snapExists, sErr := s.sandbox.ReadRegularFile(snapRel + "/" + entry.SnapshotFile)
			if sErr != nil {
				return nil, nil, nil, sErr
			}
			if !snapExists {
				return nil, nil, nil, errno.Conflict.WithMessage(fmt.Sprintf("Snapshot topic file missing: %s", entry.SnapshotFile))
			}
			if _, wErr := s.sandbox.WriteFileAtomic(targetRel, snapRaw); wErr != nil {
				return nil, nil, nil, wErr
			}
			_ = s.sandbox.RemoveRegularFile(memRel + "/archive/" + entry.Topic + ".md")
			restoredTopics = append(restoredTopics, entry.URI)
		}

		for _, entry := range manifest.Mutations.Deleted {
			targetRel := memRel + "/" + entry.Topic + ".md"
			_, _, exists, rErr := s.sandbox.ReadRegularFile(targetRel)
			if rErr != nil {
				return nil, nil, nil, rErr
			}
			if exists {
				skipped = append(skipped, SkippedModifiedTopic{
					URI:        entry.URI,
					Topic:      entry.Topic,
					ReasonCode: "recreated_after_tidy",
				})
				continue
			}
			snapRaw, _, snapExists, sErr := s.sandbox.ReadRegularFile(snapRel + "/" + entry.SnapshotFile)
			if sErr != nil {
				return nil, nil, nil, sErr
			}
			if !snapExists {
				return nil, nil, nil, errno.Conflict.WithMessage(fmt.Sprintf("Snapshot topic file missing: %s", entry.SnapshotFile))
			}
			if _, wErr := s.sandbox.WriteFileAtomic(targetRel, snapRaw); wErr != nil {
				return nil, nil, nil, wErr
			}
			restoredTopics = append(restoredTopics, entry.URI)
		}

		if len(skipped) > 0 {
			if _, err := rebuildIndexInSandboxDir(s.sandbox, memRel, rootRel+"/"+MemoryIndexFilename); err != nil {
				return nil, nil, nil, err
			}
			return restoredTopics, deletedTopics, skipped, nil
		}
	}

	restoreBytes := snapMemBytes
	if !manifest.MemoryMD.Existed {
		restoreBytes = []byte(DefaultMemoryIndexContent)
	}
	if _, err := s.sandbox.WriteFileAtomic(rootRel+"/"+MemoryIndexFilename, restoreBytes); err != nil {
		return nil, nil, nil, err
	}
	return restoredTopics, deletedTopics, skipped, nil
}

func (s *Service) loadSnapshotArtifacts(snapRel string) (*tidySnapshotManifest, []byte, error) {
	manifestRaw, _, exists, err := s.sandbox.ReadRegularFile(snapRel + "/" + tidyManifestFilename)
	if err != nil {
		return nil, nil, err
	}
	if !exists {
		return nil, nil, errno.Conflict.WithMessage(fmt.Sprintf("Tidy snapshot manifest not found at %s.", snapRel))
	}
	var manifest tidySnapshotManifest
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		return nil, nil, errno.Conflict.WithMessage("Tidy snapshot manifest is corrupted.").WithCause(err)
	}
	memBytes, _, memExists, err := s.sandbox.ReadRegularFile(snapRel + "/" + MemoryIndexFilename)
	if err != nil {
		return nil, nil, err
	}
	if !memExists {
		return nil, nil, errno.Conflict.WithMessage(fmt.Sprintf("Tidy snapshot MEMORY.md not found at %s.", snapRel))
	}
	return &manifest, memBytes, nil
}

func (s *Service) publishInferredCandidates(
	ctx context.Context,
	botID string,
	sessionID *string,
	candidates []InferredCandidate,
) error {
	if len(candidates) == 0 {
		return nil
	}
	if s.candidatePublisher == nil {
		s.logger.WarnContext(ctx, "memory tidy: inferred candidates generated without candidate publisher configured",
			"bot_id", botID, "count", len(candidates))
		return nil
	}
	for _, c := range candidates {
		if err := s.candidatePublisher.PublishMemoryCandidate(ctx, botID, sessionID, c); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) finishTidyRunTx(
	ctx context.Context,
	tidyRunID, botID string,
	status TidyStatus,
	sessionsScanned, changesCount int64,
	diff TidyDiffSummary,
	durationMS int64,
) error {
	diffJSON, err := sonic.MarshalString(diff)
	if err != nil {
		return fmt.Errorf("marshal tidy diff summary: %w", err)
	}
	txCtx := ctx
	var cancel context.CancelFunc
	if status == TidyStatusFailed || ctx.Err() != nil {
		txCtx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
	}
	nowISO := s.db.NowISO()
	return s.db.WriteTx(txCtx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		res, err := tx.MemoryTidyRun.WithContext(txCtx).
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
			return nil, errno.Conflict.WithMessage(fmt.Sprintf("Memory tidy run %q is no longer running.", tidyRunID))
		}

		// Release the 5-minute tidy lease owned by tidyRunID and bump memory_generation on mutations.
		_, _ = tx.Bot.WithContext(txCtx).
			Where(tx.Bot.ID.Eq(botID), tx.Bot.MemoryTidyLeaseOwner.Eq(tidyRunID)).
			UpdateSimple(
				dalfield.NullableString(tx.Bot.MemoryTidyLeaseOwner, nil),
				dalfield.NullableString(tx.Bot.MemoryTidyLeaseUntil, nil),
			)
		if status == TidyStatusCompleted && changesCount > 0 {
			if err := incrementBotMemoryGenerationInTx(txCtx, tx, botID, nowISO); err != nil {
				return nil, err
			}
		}

		return []dal.OutboxEvent{{
			Entity:   "memory_tidy",
			Action:   dal.ChangeActionUpdated,
			EntityID: tidyRunID,
			Scope:    map[string]string{"bot_id": botID},
			Patch: tidyFinishedPatch{
				Status:          status,
				ChangesCount:    changesCount,
				SessionsScanned: sessionsScanned,
			},
		}}, nil
	})
}

func (s *Service) latestTidyRun(ctx context.Context, botID string) (TidyRunView, bool, error) {
	row, err := s.db.ReaderQuery.MemoryTidyRun.WithContext(ctx).
		Where(s.db.ReaderQuery.MemoryTidyRun.BotID.Eq(botID)).
		Order(s.db.ReaderQuery.MemoryTidyRun.CreatedAt.Desc(), s.db.ReaderQuery.MemoryTidyRun.ID.Desc()).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return TidyRunView{}, false, nil
		}
		return TidyRunView{}, false, fmt.Errorf("load latest tidy run: %w", err)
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

func tidyRowToView(row *model.MemoryTidyRun) TidyRunView {
	diff := TidyDiffSummary{
		Adds:    []string{},
		Updates: []TidyUpdateEntry{},
		Deletes: []string{},
		Skipped: []TidySkippedEntry{},
	}
	if row.DiffSummaryJSON != "" {
		if err := json.Unmarshal([]byte(row.DiffSummaryJSON), &diff); err != nil {
			slog.Warn("memory tidy: failed to decode persisted diff_summary_json",
				"tidy_run_id", row.ID, "error", err)
		}
	}
	return TidyRunView{
		ID:              row.ID,
		BotID:           row.BotID,
		SessionID:       row.SessionID,
		Status:          TidyStatus(row.Status),
		SnapshotDir:     row.SnapshotDir,
		SessionsScanned: row.SessionsScanned,
		ChangesCount:    row.ChangesCount,
		DiffSummary:     diff,
		DurationMS:      row.DurationMS,
		CreatedAt:       row.CreatedAt,
		UndoneAt:        row.UndoneAt,
	}
}
