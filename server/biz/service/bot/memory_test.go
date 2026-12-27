package bot

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func newTestMemoryService(t *testing.T, db *dal.DBPair, home string) *memory.Service {
	t.Helper()
	inboxSvc, err := inbox.NewService(db, nil)
	if err != nil {
		t.Fatalf("inbox.NewService: %v", err)
	}
	memSvc, err := memory.NewService(db, home, nil,
		memory.WithCandidatePublisher(NewInboxCandidatePublisher(inboxSvc)),
	)
	if err != nil {
		t.Fatalf("memory.NewService: %v", err)
	}
	return memSvc
}

func TestMemorySoulTopicsAndSandboxSecurity(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	home := t.TempDir()

	memSvc := newTestMemoryService(t, db, home)
	botSvc, err := NewService(db, home, memSvc, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	b, err := botSvc.Create(ctx, CreateBotInput{Name: "MemoryBot", Role: "Archivist"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}

	// SOUL.md read + ETag conflict (409) + valid write.
	soul, err := memSvc.ReadSoul(ctx, b.ID)
	if err != nil || soul.ETag == "" || !strings.Contains(soul.Content, "# MemoryBot") {
		t.Fatalf("ReadSoul failed: %+v err=%v", soul, err)
	}
	if _, err := memSvc.WriteSoul(ctx, b.ID, "# Updated\n", "deadbeef00000000"); !errors.Is(err, errno.RevisionConflict) {
		t.Fatalf("expected EtagConflict (409), got %v", err)
	}
	updatedSoul, err := memSvc.WriteSoul(ctx, b.ID, "# Updated Soul\n", soul.ETag)
	if err != nil || updatedSoul.ETag == soul.ETag {
		t.Fatalf("WriteSoul failed: %+v err=%v", updatedSoul, err)
	}

	// Bot topic CRUD + revision conflict + Project shared memory.
	t1, err := memSvc.PutBotTopic(ctx, b.ID, "go_rules", memory.PutTopicInput{
		Description: "Go engineering rules",
		Type:        memory.TypeFeedback,
		Body:        "Always use os.OpenRoot for sandboxes.",
		Maintenance: memory.MaintenanceManual,
	})
	if err != nil || t1.Maintenance != memory.MaintenanceManual {
		t.Fatalf("PutBotTopic failed: %+v err=%v", t1, err)
	}
	if _, err := memSvc.PutBotTopic(ctx, b.ID, "go_rules", memory.PutTopicInput{
		Description:      "conflict",
		Type:             memory.TypeFeedback,
		Body:             "nope",
		ExpectedRevision: strPtr("wrongrev"),
	}); !errors.Is(err, errno.RevisionConflict) {
		t.Fatalf("expected MemoryConflict, got %v", err)
	}

	projID := seedTestProject(t, db, "SharedMem")
	pt, err := memSvc.PutProjectTopic(ctx, projID, "arch_notes", memory.PutTopicInput{
		Description: "Architecture notes",
		Type:        memory.TypeProject,
		Body:        "Dual-pool SQLite WAL.",
	})
	if err != nil || pt.URI != memory.ProjectURI(projID, "arch_notes") {
		t.Fatalf("PutProjectTopic failed: %+v err=%v", pt, err)
	}

	// Invalid path segments, traversal, ADS, and Windows reserved names rejected.
	for _, badTopic := range []string{"../escape", "CON", "NUL", "a:stream", "MEMORY", "soul"} {
		if _, err := memSvc.GetBotTopic(ctx, b.ID, badTopic); !errors.Is(err, errno.ValidationError) {
			t.Errorf("GetBotTopic(%q): expected MemoryInvalid, got %v", badTopic, err)
		}
	}
	sandbox, _ := memory.NewRootSandbox(home)
	for _, badRel := range []string{"../outside.md", "bots/CON.md", "bots/a.md::$DATA", `\\?\C:\secret`, "C:foo", "bots/a.md."} {
		if _, _, _, err := sandbox.ReadRegularFile(badRel); !errors.Is(err, errno.WorkspaceInvalidPath) {
			t.Errorf("ReadRegularFile(%q): expected InvalidPathSegment, got %v", badRel, err)
		}
	}

	// Symlink escape inside os.OpenRoot must fail with SYMLINK_NOT_ALLOWED (400).
	outsideFile := filepath.Join(t.TempDir(), "secret.md")
	if err := os.WriteFile(outsideFile, []byte("TOP SECRET"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	symlinkTarget := filepath.Join(home, "bots", b.ID, "memory", "evil_link.md")
	if err := os.Symlink(outsideFile, symlinkTarget); err == nil {
		_, rErr := memSvc.GetBotTopic(ctx, b.ID, "evil_link")
		if !errors.Is(rErr, errno.WorkspaceInvalidPath) {
			t.Fatalf("expected SymlinkNotAllowed (400), got %v", rErr)
		}
		if errno.FromError(rErr).HTTPStatus() != http.StatusBadRequest {
			t.Fatalf("expected HTTP 400 for WorkspaceInvalidPath, got %d", errno.FromError(rErr).HTTPStatus())
		}
	}
}

func TestMemoryTidySnapshotDiffAndUndo(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	home := t.TempDir()

	memSvc := newTestMemoryService(t, db, home)
	botSvc, err := NewService(db, home, memSvc, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	b, err := botSvc.Create(ctx, CreateBotInput{Name: "TidyBot"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}

	// Seed one manual topic (must be skipped) and two auto topics (one updated, one deleted).
	_, err = memSvc.PutBotTopic(ctx, b.ID, "pinned_manual", memory.PutTopicInput{
		Description: "Pinned manual memory",
		Type:        memory.TypeUser,
		Body:        "Never auto-edit this.",
		Maintenance: memory.MaintenanceManual,
	})
	if err != nil {
		t.Fatalf("PutBotTopic manual: %v", err)
	}
	_, err = memSvc.PutBotTopic(ctx, b.ID, "auto_update", memory.PutTopicInput{
		Description: "Old desc",
		Type:        memory.TypeProject,
		Body:        "Old body",
	})
	if err != nil {
		t.Fatalf("PutBotTopic auto_update: %v", err)
	}
	_, err = memSvc.PutBotTopic(ctx, b.ID, "auto_delete", memory.PutTopicInput{
		Description: "Stale topic",
		Type:        memory.TypeReference,
		Body:        "To be removed",
	})
	if err != nil {
		t.Fatalf("PutBotTopic auto_delete: %v", err)
	}

	run, err := memSvc.RunTidy(ctx, b.ID, b.HomeSessionID, memory.TidyPlan{
		SessionsScanned: 3,
		Adds: []memory.TopicDraft{{
			Name:        "auto_added",
			Description: "New learned fact",
			Type:        memory.TypeFeedback,
			Body:        "Use Go 1.25 os.OpenRoot.",
		}},
		Updates: []memory.TopicDraft{
			{Name: "pinned_manual", Description: "Try overwrite", Type: memory.TypeUser, Body: "Should skip"},
			{Name: "auto_update", Description: "New desc", Type: memory.TypeProject, Body: "New body"},
		},
		Deletes: []string{"pinned_manual", "auto_delete"},
		InferredCandidates: []memory.InferredCandidate{{
			TopicName:   "inferred_pref",
			Description: "Prefers concise Chinese summaries",
			Body:        "User prefers concise Chinese reports.",
			Confidence:  0.92,
		}},
	})
	if err != nil {
		t.Fatalf("RunTidy: %v", err)
	}
	if run.Status != memory.TidyStatusCompleted || run.ChangesCount != 3 {
		t.Fatalf("expected completed with 3 changes, got %+v", run)
	}
	if len(run.DiffSummary.Adds) != 1 || len(run.DiffSummary.Updates) != 1 || len(run.DiffSummary.Deletes) != 1 {
		t.Fatalf("unexpected diff summary: %+v", run.DiffSummary)
	}
	if run.DiffSummary.MemoryMDDiff == "" {
		t.Fatalf("expected non-empty MEMORY.md unified diff")
	}
	if !strings.Contains(run.DiffSummary.MemoryMDDiff, "--- MEMORY.md (before)") ||
		!strings.Contains(run.DiffSummary.MemoryMDDiff, "+++ MEMORY.md (after)") ||
		!strings.Contains(run.DiffSummary.MemoryMDDiff, "@@ ") {
		t.Fatalf("expected true unified diff output, got:\n%s", run.DiffSummary.MemoryMDDiff)
	}

	// Manual topic must remain untouched.
	pinned, err := memSvc.GetBotTopic(ctx, b.ID, "pinned_manual")
	if err != nil || pinned.Body != "Never auto-edit this." {
		t.Fatalf("manual topic was mutated: %+v err=%v", pinned, err)
	}

	// Manually edit auto_added after tidy -> full undo must skip it while restoring auto_update and auto_delete!
	addedCur, err := memSvc.GetBotTopic(ctx, b.ID, "auto_added")
	if err != nil {
		t.Fatalf("GetBotTopic auto_added: %v", err)
	}
	if _, err := memSvc.PutBotTopic(ctx, b.ID, "auto_added", memory.PutTopicInput{
		Description:      addedCur.Description,
		Type:             addedCur.Type,
		Body:             "User manually refined this after tidy.",
		ExpectedRevision: strPtr(addedCur.Revision),
	}); err != nil {
		t.Fatalf("manual post-tidy edit: %v", err)
	}

	undoRes, err := memSvc.UndoTidyRun(ctx, b.ID, run.ID, memory.UndoScopeFull)
	if err != nil {
		t.Fatalf("UndoTidyRun: %v", err)
	}
	if !undoRes.MemoryMDRestored || len(undoRes.RestoredTopics) != 2 || len(undoRes.SkippedModifiedTopics) != 1 {
		t.Fatalf("unexpected undo result: %+v", undoRes)
	}
	restoredUpdate, err := memSvc.GetBotTopic(ctx, b.ID, "auto_update")
	if err != nil || restoredUpdate.Body != "Old body" {
		t.Fatalf("expected auto_update restored to 'Old body', got %+v err=%v", restoredUpdate, err)
	}
	if _, err := memSvc.GetBotTopic(ctx, b.ID, "auto_delete"); err != nil {
		t.Fatalf("expected auto_delete restored, got err=%v", err)
	}

	// Second undo returns TidyRunStateConflict (409).
	if _, err := memSvc.UndoTidyRun(ctx, b.ID, run.ID, memory.UndoScopeFull); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected TidyRunStateConflict on double undo, got %v", err)
	}

	// Missing snapshot returns TidySnapshotMissing (409).
	run2, err := memSvc.RunTidy(ctx, b.ID, nil, memory.TidyPlan{})
	if err != nil {
		t.Fatalf("RunTidy 2: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(home, filepath.FromSlash(run2.SnapshotDir))); err != nil {
		t.Fatalf("remove snapshot dir: %v", err)
	}
	_, err = memSvc.UndoTidyRun(ctx, b.ID, run2.ID, memory.UndoScopeIndexOnly)
	if !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected TidySnapshotMissing (409), got %v", err)
	}
	if errno.FromError(err).HTTPStatus() != http.StatusConflict {
		t.Fatalf("expected HTTP 409 for missing snapshot conflict, got %d", errno.FromError(err).HTTPStatus())
	}
}

func TestMemoryProjectConcurrencyLockAndTidyStateGuard(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	home := t.TempDir()

	memSvc := newTestMemoryService(t, db, home)
	botSvc, err := NewService(db, home, memSvc, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	b, err := botSvc.Create(ctx, CreateBotInput{Name: "GuardBot"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}

	// ExecutePreparedTidy must reject non-running runs (completed & undone) with TidyRunStateConflict (409).
	prepared, err := memSvc.PrepareTidy(ctx, b.ID, b.HomeSessionID)
	if err != nil {
		t.Fatalf("PrepareTidy: %v", err)
	}
	completed, err := memSvc.ExecutePreparedTidy(ctx, prepared.ID, memory.TidyPlan{SessionsScanned: 1})
	if err != nil || completed.Status != memory.TidyStatusCompleted {
		t.Fatalf("first ExecutePreparedTidy: %+v err=%v", completed, err)
	}
	if _, err := memSvc.ExecutePreparedTidy(ctx, prepared.ID, memory.TidyPlan{SessionsScanned: 99}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected TidyRunStateConflict on re-executing completed tidy run, got %v", err)
	}
	if _, err := memSvc.UndoTidyRun(ctx, b.ID, prepared.ID, memory.UndoScopeFull); err != nil {
		t.Fatalf("UndoTidyRun: %v", err)
	}
	if _, err := memSvc.ExecutePreparedTidy(ctx, prepared.ID, memory.TidyPlan{SessionsScanned: 5}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected TidyRunStateConflict on re-executing undone tidy run, got %v", err)
	}
	after, err := memSvc.GetTidyRun(ctx, b.ID, prepared.ID)
	if err != nil || after.Status != memory.TidyStatusUndone {
		t.Fatalf("expected tidy run status to remain undone, got %+v err=%v", after, err)
	}

	// Concurrent PutProjectTopic / DeleteProjectTopic writes must serialize cleanly under -race.
	projID := seedTestProject(t, db, "ConcurrentMemProj")
	const workers = 8
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	wg.Add(workers)
	for i := range workers {
		go func(idx int) {
			defer wg.Done()
			topic := fmt.Sprintf("topic_%d", idx)
			created, pErr := memSvc.PutProjectTopic(ctx, projID, topic, memory.PutTopicInput{
				Description: fmt.Sprintf("Concurrent topic %d", idx),
				Type:        memory.TypeProject,
				Body:        fmt.Sprintf("Body %d", idx),
			})
			if pErr != nil {
				mu.Lock()
				errs = append(errs, pErr)
				mu.Unlock()
				return
			}
			if idx%2 == 1 {
				if dErr := memSvc.DeleteProjectTopic(ctx, projID, topic, created.Revision); dErr != nil {
					mu.Lock()
					errs = append(errs, dErr)
					mu.Unlock()
				}
			}
		}(i)
	}
	wg.Wait()
	if len(errs) != 0 {
		t.Fatalf("concurrent project memory ops failed: %v", errs)
	}
	listView, err := memSvc.ListProjectMemory(ctx, projID, "", 50, true)
	if err != nil {
		t.Fatalf("ListProjectMemory: %v", err)
	}
	if len(listView.Items) != workers/2 {
		t.Fatalf("expected %d remaining project topics, got %d", workers/2, len(listView.Items))
	}
}

func TestMemoryInternalSearchMatchesBodyAndReturnsSnippets(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	home := t.TempDir()

	memSvc, err := memory.NewService(db, home, nil)
	if err != nil {
		t.Fatalf("NewService memory: %v", err)
	}
	botSvc, err := NewService(db, home, memSvc, nil)
	if err != nil {
		t.Fatalf("NewService bot: %v", err)
	}
	b, err := botSvc.Create(ctx, CreateBotInput{Name: "MemSearchBot"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}

	if _, err := memSvc.PutBotTopic(ctx, b.ID, "deploy-runbook", memory.PutTopicInput{
		Description: "Production release steps",
		Type:        memory.TypeReference,
		Body:        "Line 1 overview.\nAlways verify canary-wavelength-42 before promoting traffic.\nLine 3 footer.",
	}); err != nil {
		t.Fatalf("PutBotTopic: %v", err)
	}

	res, err := memSvc.InternalSearch(ctx, b.ID, nil, "canary-wavelength-42", 10, "bot")
	if err != nil {
		t.Fatalf("InternalSearch: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].Topic != "deploy-runbook" {
		t.Fatalf("expected deploy-runbook match in Items, got %+v", res.Items)
	}
	if len(res.Hits) != 1 || !strings.Contains(res.Hits[0].Snippet, "canary-wavelength-42") || res.Hits[0].Path != res.Items[0].URI {
		t.Fatalf("expected matching body snippet in Hits, got %+v", res.Hits)
	}
}

func TestGetMemoryStatsFrontmatterOnlyWithLargeBodies(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	memSvc, err := memory.NewService(db, home, nil)
	if err != nil {
		t.Fatalf("NewService memory: %v", err)
	}
	botSvc, err := NewService(db, home, memSvc, nil)
	if err != nil {
		t.Fatalf("NewService bot: %v", err)
	}
	b, err := botSvc.Create(ctx, CreateBotInput{Name: "MemStatsBot"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}

	largeBody := strings.Repeat("architecture-notes-line-0123456789\n", 15000)
	if _, err := memSvc.PutBotTopic(ctx, b.ID, "large-manual", memory.PutTopicInput{
		Description: "Manual architecture doc with large body",
		Type:        memory.TypeProject,
		Maintenance: memory.MaintenanceManual,
		Body:        largeBody,
	}); err != nil {
		t.Fatalf("PutBotTopic large-manual: %v", err)
	}
	if _, err := memSvc.PutBotTopic(ctx, b.ID, "auto-topic", memory.PutTopicInput{
		Description: "Auto-managed note",
		Type:        memory.TypeFeedback,
		Body:        "concise note",
	}); err != nil {
		t.Fatalf("PutBotTopic auto-topic: %v", err)
	}

	stats, err := memSvc.GetMemoryStats(ctx, b.ID)
	if err != nil {
		t.Fatalf("GetMemoryStats: %v", err)
	}
	if stats.TopicCount != 2 || stats.ManualTopicCount != 1 {
		t.Fatalf("unexpected GetMemoryStats: %+v (want topic_count=2, manual_topic_count=1)", stats)
	}
}

func TestNewWorkItemJournalHookSurvivesCanceledRequestContext(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	home := t.TempDir()

	memSvc, err := memory.NewService(db, home, nil)
	if err != nil {
		t.Fatalf("NewService memory: %v", err)
	}
	botSvc, err := NewService(db, home, memSvc, nil)
	if err != nil {
		t.Fatalf("NewService bot: %v", err)
	}
	b, err := botSvc.Create(ctx, CreateBotInput{Name: "DetachedHookBot"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}

	hook := NewWorkItemJournalHook(memSvc)
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	closedAt := "2026-12-27T12:00:00Z"
	hook(canceledCtx, workitem.View{
		ID:         "wi_detached_001",
		OwnerBotID: b.ID,
		Status:     workitem.StatusDone,
		Title:      "Survived client disconnect",
		ClosedAt:   &closedAt,
		UpdatedAt:  closedAt,
	})

	res, err := memSvc.SearchMemory(ctx, memory.SearchMemoryInput{
		Scope: "bot", BotID: b.ID, Query: "disconnect", Limit: 5,
	})
	if err != nil || len(res.Items) == 0 || res.Items[0].Kind != "journal" {
		t.Fatalf("expected detached journal hook to write & index despite canceled request ctx, got %+v err=%v", res, err)
	}
}
