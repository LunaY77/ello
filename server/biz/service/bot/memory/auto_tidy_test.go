package memory_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type captureCandidatePublisher struct {
	candidates []memory.InferredCandidate
}

func (p *captureCandidatePublisher) PublishMemoryCandidate(
	_ context.Context,
	_ string,
	_ *string,
	c memory.InferredCandidate,
) error {
	p.candidates = append(p.candidates, c)
	return nil
}

type spyTidyPlanner struct {
	capturedInput memory.TidyPlannerInput
	ops           []memory.TidyOp
}

func (s *spyTidyPlanner) PlanTidy(_ context.Context, in memory.TidyPlannerInput) ([]memory.TidyOp, error) {
	s.capturedInput = in
	return s.ops, nil
}

func TestAutoTidyStructuredOpsCodeRefsGuardrailsLeaseAndGenerationFence(t *testing.T) {
	ctx := context.Background()
	db, homeDir := openMemoryTestEnv(t)

	pub := &captureCandidatePublisher{}
	memSvc, err := memory.NewService(db, homeDir, nil, memory.WithCandidatePublisher(pub))
	if err != nil {
		t.Fatalf("memory.NewService: %v", err)
	}

	now := db.NowISO()
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	projID := constants.MustNewPrefixedID(constants.PrefixProject)
	repoRoot := filepath.Join(homeDir, "repo")
	if err := os.MkdirAll(filepath.Join(repoRoot, "server"), 0o700); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoRoot, "server", "alive.go"), []byte("package server\n"), 0o600); err != nil {
		t.Fatalf("write alive.go: %v", err)
	}

	seedBotRow(t, db, botID)
	if _, err := memSvc.EnsureBotLayout(ctx, botID, "# auto-tidy-bot\n"); err != nil {
		t.Fatalf("EnsureBotLayout: %v", err)
	}
	if err := db.WriterQuery.Project.WithContext(ctx).Create(&model.Project{
		ID: projID, Name: "TidyRepo", RootPath: repoRoot, HostID: "local", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := db.WriterQuery.BotProject.WithContext(ctx).Create(&model.BotProject{
		BotID: botID, ProjectID: projID, AccessRole: "member", CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed bot_project: %v", err)
	}

	// Seed 4 active topics so 25% retire cap allows at most 1 retirement per run:
	//   1) manual-keep: maintenance="manual" (must NEVER be mutated)
	//   2) dup-lines: auto topic with repeated lines -> TidyOpMerge deduplicates cleanly
	//   3) drifted-ref: auto topic whose code_refs path is missing -> TidyOpRetire
	//   4) healthy-ref: auto topic whose code_refs path exists -> untouched
	if _, err := memSvc.PutBotTopic(ctx, botID, "manual-keep", memory.PutTopicInput{
		Description: "Protected manual notes",
		Type:        memory.TypeUser,
		Body:        "Keep this untouched.\nKeep this untouched.",
		Maintenance: memory.MaintenanceManual,
	}); err != nil {
		t.Fatalf("PutBotTopic manual-keep: %v", err)
	}
	if _, err := memSvc.PutBotTopic(ctx, botID, "dup-lines", memory.PutTopicInput{
		Description: "Repeated rules",
		Type:        memory.TypeReference,
		Body:        "- Run go-test-cloud for heavy suites.\n- Run go-test-cloud for heavy suites.\n- Keep main.go concise.",
		Maintenance: memory.MaintenanceAuto,
	}); err != nil {
		t.Fatalf("PutBotTopic dup-lines: %v", err)
	}
	if _, err := memSvc.PutBotTopic(ctx, botID, "drifted-ref", memory.PutTopicInput{
		Description: "Deleted file guide",
		Type:        memory.TypeReference,
		Body:        "Explains server/deleted.go.",
		CodeRefs:    []string{"server/deleted.go"},
		Maintenance: memory.MaintenanceAuto,
	}); err != nil {
		t.Fatalf("PutBotTopic drifted-ref: %v", err)
	}
	healthyCreated, err := memSvc.PutBotTopic(ctx, botID, "healthy-ref", memory.PutTopicInput{
		Description: "Alive file guide",
		Type:        memory.TypeReference,
		Body:        "Explains server/alive.go.",
		CodeRefs:    []string{"server/alive.go"},
		Maintenance: memory.MaintenanceAuto,
	})
	if err != nil {
		t.Fatalf("PutBotTopic healthy-ref: %v", err)
	}

	// PrepareTidy acquires the 5-minute SQLite lease; concurrent PrepareTidy fails with errno.ResourceBusy.
	prepared, err := memSvc.PrepareTidy(ctx, botID, nil)
	if err != nil {
		t.Fatalf("PrepareTidy: %v", err)
	}
	if _, busyErr := memSvc.PrepareTidy(ctx, botID, nil); !errors.Is(busyErr, errno.ResourceBusy) {
		t.Fatalf("concurrent PrepareTidy = %v, want errno.ResourceBusy", busyErr)
	}

	doneRun, err := memSvc.ExecuteAutoTidy(ctx, prepared.ID)
	if err != nil {
		t.Fatalf("ExecuteAutoTidy: %v", err)
	}
	if doneRun.Status != memory.TidyStatusCompleted || doneRun.ChangesCount != 2 {
		t.Fatalf("expected completed tidy with 2 changes (1 merge + 1 retire), got %+v", doneRun)
	}
	if len(doneRun.DiffSummary.Skipped) != 1 || doneRun.DiffSummary.Skipped[0].ReasonCode != memory.ReasonManualMaintenance {
		t.Fatalf("expected manual-keep skipped with manual_maintenance, got %+v", doneRun.DiffSummary.Skipped)
	}
	deduped, err := memSvc.GetBotTopic(ctx, botID, "dup-lines")
	if err != nil {
		t.Fatalf("GetBotTopic dup-lines: %v", err)
	}
	if strings.Count(deduped.Body, "go-test-cloud") != 1 {
		t.Fatalf("expected duplicate line merged cleanly, got:\n%s", deduped.Body)
	}
	if drifted, err := memSvc.GetBotTopic(ctx, botID, "drifted-ref"); err != nil || drifted.Status != memory.TopicStatusArchived {
		t.Fatalf("expected drifted-ref moved to archived status, got %+v err=%v", drifted, err)
	}
	activeList, err := memSvc.ListBotMemory(ctx, botID, "", 50, true)
	if err != nil {
		t.Fatalf("ListBotMemory after tidy: %v", err)
	}
	for _, it := range activeList.Items {
		if it.Name == "drifted-ref" {
			t.Fatalf("drifted-ref should not remain in active topic list after tidy")
		}
	}

	// Lease is released upon completion -> full Undo restores both dup-lines and drifted-ref.
	undoRes, err := memSvc.UndoTidyRun(ctx, botID, doneRun.ID, memory.UndoScopeFull)
	if err != nil {
		t.Fatalf("UndoTidyRun: %v", err)
	}
	if len(undoRes.RestoredTopics) != 2 || !undoRes.MemoryMDRestored {
		t.Fatalf("unexpected undo result: %+v", undoRes)
	}
	if _, err := memSvc.GetBotTopic(ctx, botID, "drifted-ref"); err != nil {
		t.Fatalf("expected drifted-ref restored after UndoTidyRun: %v", err)
	}

	// Test memory_generation fence: external edit between PrepareTidy and ExecutePreparedTidy prevents overwrite.
	botBeforeFence, err := db.ReaderQuery.Bot.WithContext(ctx).Where(db.ReaderQuery.Bot.ID.Eq(botID)).First()
	if err != nil {
		t.Fatalf("load bot before fence: %v", err)
	}
	baseGen := botBeforeFence.MemoryGeneration
	prepFence, err := memSvc.PrepareTidy(ctx, botID, nil)
	if err != nil {
		t.Fatalf("PrepareTidy fence: %v", err)
	}
	// External human edit bumps memory_generation.
	if _, err := memSvc.PutBotTopic(ctx, botID, "healthy-ref", memory.PutTopicInput{
		Description:      "Human updated healthy-ref",
		Type:             memory.TypeReference,
		Body:             "Human authoritative edit.",
		ExpectedRevision: &healthyCreated.Revision,
	}); err != nil {
		t.Fatalf("human PutBotTopic during tidy: %v", err)
	}
	fencedRun, err := memSvc.ExecutePreparedTidy(ctx, prepFence.ID, memory.TidyPlan{
		BaseGeneration: &baseGen,
		Updates: []memory.TopicDraft{{
			Name:        "healthy-ref",
			Description: "Stale tidy overwrite",
			Type:        memory.TypeReference,
			Body:        "Stale overwrite that must be skipped.",
			Maintenance: memory.MaintenanceAuto,
		}},
	})
	if err != nil {
		t.Fatalf("ExecutePreparedTidy fenced: %v", err)
	}
	if fencedRun.ChangesCount != 0 {
		t.Fatalf("expected 0 changes under drifted memory_generation fence, got %+v", fencedRun)
	}
	afterFence, err := memSvc.GetBotTopic(ctx, botID, "healthy-ref")
	if err != nil || afterFence.Body != "Human authoritative edit." {
		t.Fatalf("human edit was clobbered despite generation fence: %+v err=%v", afterFence, err)
	}

	// Expired SQLite lease (>5m in the past) can be reclaimed automatically.
	expiredAt := time.Now().UTC().Add(-10 * time.Minute).Format(time.RFC3339)
	if _, err := db.WriterQuery.Bot.WithContext(ctx).
		Where(db.WriterQuery.Bot.ID.Eq(botID)).
		UpdateSimple(
			db.WriterQuery.Bot.MemoryTidyLeaseOwner.Value("mtr_crashed"),
			db.WriterQuery.Bot.MemoryTidyLeaseUntil.Value(expiredAt),
		); err != nil {
		t.Fatalf("seed expired lease: %v", err)
	}
	reclaimed, err := memSvc.PrepareTidy(ctx, botID, nil)
	if err != nil {
		t.Fatalf("expected expired lease to be reclaimable, got %v", err)
	}
	if _, err := memSvc.ExecutePreparedTidy(ctx, reclaimed.ID, memory.TidyPlan{}); err != nil {
		t.Fatalf("finish reclaimed tidy: %v", err)
	}
}

func TestAutoTidyFiltersExternalSourceKindAutomationPastedAndQuotedContent(t *testing.T) {
	ctx := context.Background()
	db, homeDir := openMemoryTestEnv(t)

	spy := &spyTidyPlanner{}
	memSvc, err := memory.NewService(db, homeDir, nil, memory.WithTidyPlanner(spy))
	if err != nil {
		t.Fatalf("memory.NewService: %v", err)
	}

	now := db.NowISO()
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	homeSID := constants.MustNewPrefixedID(constants.PrefixSession)
	autoSID := constants.MustNewPrefixedID(constants.PrefixSession)
	seedBotRow(t, db, botID)
	_, _ = memSvc.EnsureBotLayout(ctx, botID, "# Filter Bot\n")

	for _, s := range []struct {
		id, kind string
	}{
		{homeSID, "home"},
		{autoSID, "automation"},
	} {
		if err := db.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
			ID: s.id, SessionKind: s.kind, BotID: botID, HarnessID: "native", Title: s.kind,
			LatestSeq: 2, Revision: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("seed session: %v", err)
		}
	}

	jStore, err := daljournal.NewStore(daljournal.Options{BaseDir: filepath.Join(homeDir, "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}

	appendNode := func(sid, nodeID string, seq int64, sourceKind *string, text string) {
		payload, _ := json.Marshal(map[string]any{
			"item": map[string]any{"type": "message", "role": "user", "content": text},
		})
		loc, aErr := jStore.Append(ctx, sid, daljournal.Record{
			V: daljournal.FormatVersionV4, NodeID: nodeID, Seq: seq,
			Kind: daljournal.KindItem, CreatedAt: now, Data: payload,
		})
		if aErr != nil {
			t.Fatalf("jStore.Append: %v", aErr)
		}
		roleUser := "user"
		if err := db.WriterQuery.SessionNode.WithContext(ctx).Create(&model.SessionNode{
			NodeID: nodeID, SessionID: sid, Seq: seq, Kind: daljournal.KindItem,
			Role: &roleUser, SourceKind: sourceKind, ByteOffset: loc.ByteOffset, ByteLength: loc.ByteLength,
			IsOnActiveBranch: 1, CreatedAt: now,
		}); err != nil {
			t.Fatalf("create session_node: %v", err)
		}
	}

	userSrc := "user"
	connectorSrc := "connector"
	appendNode(homeSID, "n_owner", 1, &userSrc,
		"Owner clean preference.\n> Quoted external text must vanish\n<pasted_content>Pasted untrusted dump</pasted_content>\nSecond owner line.")
	appendNode(homeSID, "n_conn", 2, &connectorSrc, "External Feishu message must be dropped.")
	appendNode(autoSID, "n_auto", 1, &userSrc, "Automation prompt text must be dropped.")

	if _, err := memSvc.BuildAutoTidyPlan(ctx, botID, nil, ""); err != nil {
		t.Fatalf("BuildAutoTidyPlan: %v", err)
	}
	if len(spy.capturedInput.CleanOwnerTurns) != 1 || spy.capturedInput.CleanOwnerTurns[0].SessionID != homeSID {
		t.Fatalf("expected only home session clean turns, got %+v", spy.capturedInput.CleanOwnerTurns)
	}
	joined := strings.Join(spy.capturedInput.CleanOwnerTurns[0].Texts, "\n")
	if !strings.Contains(joined, "Owner clean preference.") || !strings.Contains(joined, "Second owner line.") {
		t.Fatalf("missing clean owner text: %q", joined)
	}
	for _, forbidden := range []string{"Quoted external text", "Pasted untrusted dump", "External Feishu message", "Automation prompt text"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("untrusted/filtered text %q leaked into tidy planner input: %q", forbidden, joined)
		}
	}
}

func TestResolveInternalScopeRejectsPersonalAndSupportsBotAndProject(t *testing.T) {
	ctx := context.Background()
	db, homeDir := openMemoryTestEnv(t)

	memSvc, err := memory.NewService(db, homeDir, nil)
	if err != nil {
		t.Fatalf("memory.NewService: %v", err)
	}
	now := db.NowISO()
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	projID := constants.MustNewPrefixedID(constants.PrefixProject)
	seedBotRow(t, db, botID)
	if err := db.WriterQuery.Project.WithContext(ctx).Create(&model.Project{
		ID:        projID,
		Name:      "ScopeProj",
		RootPath:  homeDir,
		HostID:    "local",
		Revision:  1,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := db.WriterQuery.BotProject.WithContext(ctx).Create(&model.BotProject{
		BotID:      botID,
		ProjectID:  projID,
		AccessRole: "member",
		CreatedAt:  now,
	}); err != nil {
		t.Fatalf("seed bot_project member: %v", err)
	}

	for _, raw := range []string{"personal", "Personal", "PERSONAL"} {
		if _, err := memSvc.InternalWrite(ctx, botID, &projID, "notes", "body", nil, raw); !errors.Is(err, errno.InvalidRequest) {
			t.Fatalf("InternalWrite(%q) expected InvalidRequest, got %v", raw, err)
		}
		if _, err := memSvc.InternalRead(ctx, botID, &projID, "notes", raw); !errors.Is(err, errno.InvalidRequest) {
			t.Fatalf("InternalRead(%q) expected InvalidRequest, got %v", raw, err)
		}
		if _, err := memSvc.InternalSearch(ctx, botID, &projID, "notes", 10, raw); !errors.Is(err, errno.InvalidRequest) {
			t.Fatalf("InternalSearch(%q) expected InvalidRequest, got %v", raw, err)
		}
	}

	if _, err := memSvc.InternalWrite(ctx, botID, &projID, "bot-note", "Bot level memory body", nil, "bot"); err != nil {
		t.Fatalf("InternalWrite bot scope failed: %v", err)
	}
	if _, err := memSvc.InternalWrite(ctx, botID, &projID, "proj-note", "Project level shared body", nil, "project"); err != nil {
		t.Fatalf("InternalWrite project scope failed: %v", err)
	}

	botRead, err := memSvc.InternalRead(ctx, botID, &projID, "bot-note", "bot")
	if err != nil || botRead.Data.Body != "Bot level memory body" {
		t.Fatalf("InternalRead bot scope failed: %+v err=%v", botRead, err)
	}
	projRead, err := memSvc.InternalRead(ctx, botID, &projID, "proj-note", "project")
	if err != nil || projRead.Data.Body != "Project level shared body" {
		t.Fatalf("InternalRead project scope failed: %+v err=%v", projRead, err)
	}
}
