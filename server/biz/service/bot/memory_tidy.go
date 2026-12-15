package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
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
	URI          string            `json:"uri"`
	Revision     string            `json:"revision"`
	Maintenance  MemoryMaintenance `json:"maintenance"`
	SnapshotFile string            `json:"snapshot_file"`
}

type tidyManifestMutations struct {
	Added   []tidyManifestAdded   `json:"added"`
	Updated []tidyManifestUpdated `json:"updated"`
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
			Patch:    map[string]any{"status": TidyStatusRunning, "snapshot_dir": snapRel},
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
			Updates(map[string]any{"status": string(TidyStatusUndone), "undone_at": undoneAt})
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
				Patch:    map[string]any{"status": TidyStatusUndone, "scope": scope, "undone_at": undoneAt},
			},
			{
				Entity:   "memory",
				Action:   dal.ChangeActionUpdated,
				EntityID: botID,
				Scope:    map[string]string{"bot_id": botID},
				Patch:    map[string]any{"undone_tidy_run_id": tidyRunID, "scope": scope},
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

func (s *MemoryService) runTidyWithLockHeld(botID, tidyRunID string, plan TidyPlan) (TidyDiffSummary, int64, error) {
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

	diffSummary, manifestMut, err := s.applyTidyMutations(botID, rootRel+"/memory", topicsBefore, plan)
	if err != nil {
		return TidyDiffSummary{}, 0, err
	}
	if err := s.writeInferredCandidatesFiles(rootRel+"/memory/inferred", plan.InferredCandidates); err != nil {
		return TidyDiffSummary{}, 0, err
	}

	topicsAfter, _, err := listTopicsInSandboxDir(s.sandbox, rootRel+"/memory", true)
	if err != nil {
		return TidyDiffSummary{}, 0, err
	}
	afterText := renderMemoryIndex(topicsAfter)
	if plan.MemoryMDOverride != nil {
		afterText = *plan.MemoryMDOverride
	}

	memChanged, memDiff, err := s.finalizeTidySnapshot(botID, rootRel, tidyRunID, snapRel, snap, manifestMut, afterText)
	if err != nil {
		return TidyDiffSummary{}, 0, err
	}
	diffSummary.MemoryMDDiff = memDiff
	topicChanges := int64(len(diffSummary.Adds) + len(diffSummary.Updates) + len(diffSummary.Deletes))
	changesCount := topicChanges
	if memChanged && topicChanges == 0 {
		changesCount = 1
	}
	return diffSummary, changesCount, nil
}

func (s *MemoryService) capturePreTidySnapshot(
	botID, rootRel, snapRel string,
	topics []*parsedTopicFile,
) (*preTidySnapshot, error) {
	if err := s.sandbox.ensureDir(snapRel + "/" + tidyTopicsDirname); err != nil {
		return nil, err
	}
	beforeBytes, _, existed, err := s.sandbox.readRegularFile(rootRel + "/" + MemoryIndexFilename)
	if err != nil {
		return nil, err
	}
	if _, err := s.sandbox.writeFileAtomic(snapRel+"/"+MemoryIndexFilename, beforeBytes); err != nil {
		return nil, err
	}
	topicsBefore := make(map[string]tidyTopicSnapMeta, len(topics))
	for _, t := range topics {
		topicSnapRel := tidyTopicsDirname + "/" + t.Name + ".md"
		if _, err := s.sandbox.writeFileAtomic(snapRel+"/"+topicSnapRel, t.RawBytes); err != nil {
			return nil, err
		}
		topicsBefore[t.Name] = tidyTopicSnapMeta{
			URI:          MemoryURI(botID, t.Name),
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

func (s *MemoryService) applyTidyMutations(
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
		uri := MemoryURI(botID, topicName)
		key := uri + "|" + reasonCode
		if _, exists := skippedSeen[key]; exists {
			return
		}
		skippedSeen[key] = struct{}{}
		summary.Skipped = append(summary.Skipped, TidySkippedEntry{URI: uri, ReasonCode: reasonCode})
	}

	for _, t := range topicsBefore {
		if t.Maintenance == MemoryMaintenanceManual {
			skip(t.Name, "maintenance_manual")
		}
	}
	if err := s.applyTidyAdds(botID, memRel, byName, plan.Adds, &summary, &mut, skip); err != nil {
		return summary, mut, err
	}
	if err := s.applyTidyUpdates(botID, memRel, byName, plan.Updates, &summary, &mut, skip); err != nil {
		return summary, mut, err
	}
	if err := s.applyTidyDeletes(botID, memRel, byName, plan.Deletes, &summary, &mut, skip); err != nil {
		return summary, mut, err
	}
	return summary, mut, nil
}

func (s *MemoryService) applyTidyAdds(
	botID, memRel string,
	byName map[string]*parsedTopicFile,
	drafts []TopicDraft,
	summary *TidyDiffSummary,
	mut *tidyManifestMutations,
	skip func(string, string),
) error {
	for _, d := range drafts {
		if existing, ok := byName[d.Name]; ok {
			if existing.Maintenance == MemoryMaintenanceManual {
				skip(d.Name, "maintenance_manual")
			} else {
				skip(d.Name, "already_exists")
			}
			continue
		}
		loaded, _, err := writeTopicInSandboxDir(s.sandbox, memRel, d, nil, true)
		if err != nil {
			if errors.Is(err, errno.MemoryConflict) {
				skip(d.Name, "conflict")
				continue
			}
			return err
		}
		uri := MemoryURI(botID, d.Name)
		summary.Adds = append(summary.Adds, uri)
		byName[d.Name] = loaded
		mut.Added = append(mut.Added, tidyManifestAdded{Topic: d.Name, URI: uri, AfterRev: loaded.Revision})
	}
	return nil
}

func (s *MemoryService) applyTidyUpdates(
	botID, memRel string,
	byName map[string]*parsedTopicFile,
	drafts []TopicDraft,
	summary *TidyDiffSummary,
	mut *tidyManifestMutations,
	skip func(string, string),
) error {
	for _, d := range drafts {
		existing, ok := byName[d.Name]
		if !ok {
			skip(d.Name, "not_found")
			continue
		}
		if existing.Maintenance == MemoryMaintenanceManual {
			skip(d.Name, "maintenance_manual")
			continue
		}
		beforeRev := existing.Revision
		loaded, _, err := writeTopicInSandboxDir(s.sandbox, memRel, d, &beforeRev, true)
		if err != nil {
			if errors.Is(err, errno.MemoryConflict) {
				skip(d.Name, "concurrent_modification")
				continue
			}
			return err
		}
		if loaded.Revision == beforeRev {
			skip(d.Name, "unchanged")
			continue
		}
		uri := MemoryURI(botID, d.Name)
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
	return nil
}

func (s *MemoryService) applyTidyDeletes(
	botID, memRel string,
	byName map[string]*parsedTopicFile,
	names []string,
	summary *TidyDiffSummary,
	mut *tidyManifestMutations,
	skip func(string, string),
) error {
	for _, name := range names {
		if err := ValidateTopicName(name); err != nil {
			return err
		}
		existing, ok := byName[name]
		if !ok {
			skip(name, "not_found")
			continue
		}
		if existing.Maintenance == MemoryMaintenanceManual {
			skip(name, "maintenance_manual")
			continue
		}
		beforeRev := existing.Revision
		if err := deleteTopicInSandboxDir(s.sandbox, memRel, name, beforeRev, true); err != nil {
			if errors.Is(err, errno.MemoryConflict) {
				skip(name, "concurrent_modification")
				continue
			}
			return err
		}
		uri := MemoryURI(botID, name)
		summary.Deletes = append(summary.Deletes, uri)
		delete(byName, name)
		mut.Deleted = append(mut.Deleted, tidyManifestDeleted{
			Topic:        name,
			URI:          uri,
			BeforeRev:    beforeRev,
			SnapshotFile: tidyTopicsDirname + "/" + name + ".md",
		})
	}
	return nil
}

func (s *MemoryService) writeInferredCandidatesFiles(inferredRel string, candidates []InferredMemoryCandidate) error {
	if len(candidates) == 0 {
		return nil
	}
	if err := s.sandbox.ensureDir(inferredRel); err != nil {
		return err
	}
	for _, c := range candidates {
		if err := ValidateTopicName(c.TopicName); err != nil {
			continue
		}
		raw, err := renderTopicMarkdown(TopicDraft{
			Name:        c.TopicName,
			Description: c.Description,
			Type:        MemoryTypeUser,
			Body:        c.Body,
		})
		if err != nil {
			return err
		}
		if _, err := s.sandbox.writeFileAtomic(inferredRel+"/"+c.TopicName+".md", raw); err != nil {
			return err
		}
	}
	return nil
}

func (s *MemoryService) finalizeTidySnapshot(
	botID, rootRel, tidyRunID, snapRel string,
	snap *preTidySnapshot,
	mut tidyManifestMutations,
	afterText string,
) (bool, string, error) {
	afterBytes := []byte(afterText)
	changed := string(afterBytes) != string(snap.beforeBytes)
	if changed || !snap.beforeExisted {
		if _, err := s.sandbox.writeFileAtomic(rootRel+"/"+MemoryIndexFilename, afterBytes); err != nil {
			return false, "", err
		}
		if _, err := s.sandbox.writeFileAtomic(rootRel+"/memory/"+MemoryIndexFilename, afterBytes); err != nil {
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
	if _, err := s.sandbox.writeFileAtomic(snapRel+"/"+tidyManifestFilename, manifestBytes); err != nil {
		return false, "", err
	}
	s.pruneOldSnapshots(rootRel+"/snapshots", tidySnapshotDirPrefix+tidyRunID)
	return changed, buildSimpleUnifiedDiff(snap.beforeText, afterText), nil
}

func (s *MemoryService) pruneOldSnapshots(snapsDirRel, keepName string) {
	entries, err := s.sandbox.listDirEntries(snapsDirRel)
	if err != nil {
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
		_ = s.sandbox.removeSubtree(snapsDirRel + "/" + stale)
	}
}

func (s *MemoryService) undoTidyFilesLocked(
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
		if err := s.rollbackAddedTopics(memRel, manifest.Mutations.Added, &deletedTopics, &skipped); err != nil {
			return nil, nil, nil, err
		}
		if err := s.rollbackUpdatedTopics(memRel, snapRel, manifest.Mutations.Updated, &restoredTopics, &skipped); err != nil {
			return nil, nil, nil, err
		}
		if err := s.rollbackDeletedTopics(memRel, snapRel, manifest.Mutations.Deleted, &restoredTopics, &skipped); err != nil {
			return nil, nil, nil, err
		}
		if _, err := rebuildIndexInSandboxDir(s.sandbox, memRel, ""); err != nil {
			return nil, nil, nil, err
		}
	}

	restoreBytes := snapMemBytes
	if !manifest.MemoryMD.Existed {
		restoreBytes = []byte(DefaultMemoryIndexContent)
	}
	if _, err := s.sandbox.writeFileAtomic(rootRel+"/"+MemoryIndexFilename, restoreBytes); err != nil {
		return nil, nil, nil, err
	}
	return restoredTopics, deletedTopics, skipped, nil
}

func (s *MemoryService) loadSnapshotArtifacts(snapRel string) (*tidySnapshotManifest, []byte, error) {
	manifestRaw, _, exists, err := s.sandbox.readRegularFile(snapRel + "/" + tidyManifestFilename)
	if err != nil {
		return nil, nil, err
	}
	if !exists {
		return nil, nil, errno.TidySnapshotMissing.WithMessage(fmt.Sprintf("Tidy snapshot manifest not found at %s.", snapRel))
	}
	var manifest tidySnapshotManifest
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		return nil, nil, errno.TidySnapshotMissing.WithMessage("Tidy snapshot manifest is corrupted.").WithCause(err)
	}
	memBytes, _, memExists, err := s.sandbox.readRegularFile(snapRel + "/" + MemoryIndexFilename)
	if err != nil {
		return nil, nil, err
	}
	if !memExists {
		return nil, nil, errno.TidySnapshotMissing.WithMessage(fmt.Sprintf("Tidy snapshot MEMORY.md not found at %s.", snapRel))
	}
	return &manifest, memBytes, nil
}

func (s *MemoryService) rollbackAddedTopics(
	memRel string,
	entries []tidyManifestAdded,
	deletedTopics *[]string,
	skipped *[]SkippedModifiedTopic,
) error {
	for _, entry := range entries {
		targetRel := memRel + "/" + entry.Topic + ".md"
		raw, _, exists, err := s.sandbox.readRegularFile(targetRel)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if ComputeTopicRevision(raw) == entry.AfterRev {
			if err := s.sandbox.removeRegularFile(targetRel); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			*deletedTopics = append(*deletedTopics, entry.URI)
		} else {
			*skipped = append(*skipped, SkippedModifiedTopic{
				URI:        entry.URI,
				Topic:      entry.Topic,
				ReasonCode: "modified_after_tidy",
			})
		}
	}
	return nil
}

func (s *MemoryService) rollbackUpdatedTopics(
	memRel, snapRel string,
	entries []tidyManifestUpdated,
	restoredTopics *[]string,
	skipped *[]SkippedModifiedTopic,
) error {
	for _, entry := range entries {
		targetRel := memRel + "/" + entry.Topic + ".md"
		raw, _, exists, err := s.sandbox.readRegularFile(targetRel)
		if err != nil {
			return err
		}
		if !exists || ComputeTopicRevision(raw) != entry.AfterRev {
			*skipped = append(*skipped, SkippedModifiedTopic{
				URI:        entry.URI,
				Topic:      entry.Topic,
				ReasonCode: "modified_after_tidy",
			})
			continue
		}
		snapRaw, _, snapExists, err := s.sandbox.readRegularFile(snapRel + "/" + entry.SnapshotFile)
		if err != nil {
			return err
		}
		if !snapExists {
			return errno.TidySnapshotMissing.WithMessage(fmt.Sprintf("Snapshot topic file missing: %s", entry.SnapshotFile))
		}
		if _, err := s.sandbox.writeFileAtomic(targetRel, snapRaw); err != nil {
			return err
		}
		*restoredTopics = append(*restoredTopics, entry.URI)
	}
	return nil
}

func (s *MemoryService) rollbackDeletedTopics(
	memRel, snapRel string,
	entries []tidyManifestDeleted,
	restoredTopics *[]string,
	skipped *[]SkippedModifiedTopic,
) error {
	for _, entry := range entries {
		targetRel := memRel + "/" + entry.Topic + ".md"
		_, _, exists, err := s.sandbox.readRegularFile(targetRel)
		if err != nil {
			return err
		}
		if exists {
			*skipped = append(*skipped, SkippedModifiedTopic{
				URI:        entry.URI,
				Topic:      entry.Topic,
				ReasonCode: "recreated_after_tidy",
			})
			continue
		}
		snapRaw, _, snapExists, err := s.sandbox.readRegularFile(snapRel + "/" + entry.SnapshotFile)
		if err != nil {
			return err
		}
		if !snapExists {
			return errno.TidySnapshotMissing.WithMessage(fmt.Sprintf("Snapshot topic file missing: %s", entry.SnapshotFile))
		}
		if _, err := s.sandbox.writeFileAtomic(targetRel, snapRaw); err != nil {
			return err
		}
		*restoredTopics = append(*restoredTopics, entry.URI)
	}
	return nil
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
		payload := map[string]any{
			"bot_id":            botID,
			"topic_name":        c.TopicName,
			"proposed_diff":     c.Body,
			"source_session_id": sessID,
			"confidence":        c.Confidence,
		}
		if _, err := inboxSvc.CreateItem(ctx, CreateInboxItemInput{
			Kind:      InboxKindMemoryCandidate,
			BotID:     botID,
			SessionID: sessID,
			Title:     fmt.Sprintf("Review inferred memory: %s", c.TopicName),
			Summary:   c.Description,
			Payload:   payload,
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
			Updates(map[string]any{
				"status":            string(status),
				"sessions_scanned":  sessionsScanned,
				"changes_count":     changesCount,
				"diff_summary_json": diffJSON,
				"duration_ms":       durationMS,
			})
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
			Patch: map[string]any{
				"status":           status,
				"changes_count":    changesCount,
				"sessions_scanned": sessionsScanned,
			},
		}}, nil
	})
}

func (s *MemoryService) latestTidyRun(ctx context.Context, botID string) (*MemoryTidyRunView, error) {
	row, err := s.db.ReaderQuery.MemoryTidyRun.WithContext(ctx).
		Where(s.db.ReaderQuery.MemoryTidyRun.BotID.Eq(botID)).
		Order(s.db.ReaderQuery.MemoryTidyRun.CreatedAt.Desc(), s.db.ReaderQuery.MemoryTidyRun.ID.Desc()).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("load latest tidy run: %w", err)
	}
	v := tidyRowToView(row)
	return &v, nil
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
