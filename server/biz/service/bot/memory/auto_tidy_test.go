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

func TestAutoTidySupersededByRetireCapFullRewindAndCanceledLeaseRelease(t *testing.T) {
	ctx := context.Background()
	db, homeDir := openMemoryTestEnv(t)

	spy := &spyTidyPlanner{
		ops: []memory.TidyOp{
			{
				Op:           memory.TidyOpRetire,
				TargetTopic:  "old-dup",
				SupersededBy: "primary-doc",
				Reason:       "superseded by primary-doc",
			},
			{
				Op:          memory.TidyOpRetire,
				TargetTopic: "second-retire",
				Reason:      "exceeds 25% cap",
			},
		},
	}
	memSvc, err := memory.NewService(db, homeDir, nil, memory.WithTidyPlanner(spy))
	if err != nil {
		t.Fatalf("memory.NewService: %v", err)
	}

	now := db.NowISO()
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	seedBotRow(t, db, botID)
	_, _ = memSvc.EnsureBotLayout(ctx, botID, "# Tidy Meta Bot\n")

	for _, name := range []string{"primary-doc", "old-dup", "second-retire", "keep-four"} {
		if _, err := memSvc.PutBotTopic(ctx, botID, name, memory.PutTopicInput{
			Description: "Desc " + name,
			Type:        memory.TypeReference,
			Body:        "Body " + name,
		}); err != nil {
			t.Fatalf("PutBotTopic %s: %v", name, err)
		}
	}

	// Seed a fully rewound session (session_nodes exist, none on active branch, raw .v4.jsonl still has old text).
	rewoundSID := constants.MustNewPrefixedID(constants.PrefixSession)
	if err := db.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID: rewoundSID, SessionKind: "home", BotID: botID, HarnessID: "native", Title: "Rewound",
		LatestSeq: 0, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create rewound session: %v", err)
	}
	jStore, err := daljournal.NewStore(daljournal.Options{BaseDir: filepath.Join(homeDir, "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	payload, _ := json.Marshal(map[string]any{
		"item": map[string]any{"type": "message", "role": "user", "content": "REWOUND_PHANTOM_MESSAGE"},
	})
	loc, err := jStore.Append(ctx, rewoundSID, daljournal.Record{
		V: daljournal.FormatVersionV4, NodeID: "n_rewound_1", Seq: 1,
		Kind: daljournal.KindItem, CreatedAt: now, Data: payload,
	})
	if err != nil {
		t.Fatalf("append rewound journal: %v", err)
	}
	roleUser := "user"
	if err := db.WriterQuery.SessionNode.WithContext(ctx).Create(&model.SessionNode{
		NodeID: "n_rewound_1", SessionID: rewoundSID, Seq: 1, Kind: daljournal.KindItem,
		Role: &roleUser, ByteOffset: loc.ByteOffset, ByteLength: loc.ByteLength,
		IsOnActiveBranch: 0, CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed inactive rewound node: %v", err)
	}

	prepared, err := memSvc.PrepareTidy(ctx, botID, nil)
	if err != nil {
		t.Fatalf("PrepareTidy: %v", err)
	}
	doneRun, err := memSvc.ExecuteAutoTidy(ctx, prepared.ID)
	if err != nil {
		t.Fatalf("ExecuteAutoTidy: %v", err)
	}

	// NB8: Full-rewound session must NOT leak raw .v4.jsonl text into CleanOwnerTurns.
	for _, st := range spy.capturedInput.CleanOwnerTurns {
		if strings.Contains(strings.Join(st.Texts, "\n"), "REWOUND_PHANTOM_MESSAGE") {
			t.Fatalf("full-rewound session leaked raw .v4.jsonl turn into Auto-Tidy: %+v", st)
		}
	}

	// NB7: old-dup is archived with status="superseded" and superseded_by="primary-doc",
	// and archive.md records the custom reason; second-retire is recorded with retire_cap_exceeded.
	archivedDup, err := memSvc.GetBotTopic(ctx, botID, "old-dup")
	if err != nil {
		t.Fatalf("GetBotTopic old-dup: %v", err)
	}
	if archivedDup.Status != memory.TopicStatusSuperseded || archivedDup.SupersededBy != "primary-doc" {
		t.Fatalf("expected old-dup status=superseded superseded_by=primary-doc, got %+v", archivedDup)
	}
	archLogBytes, err := os.ReadFile(filepath.Join(homeDir, "bots", botID, "memory", "archive.md"))
	if err != nil || !strings.Contains(string(archLogBytes), "superseded by primary-doc") {
		t.Fatalf("expected custom reason in archive.md, got %q err=%v", string(archLogBytes), err)
	}
	foundCapSkip := false
	for _, sk := range doneRun.DiffSummary.Skipped {
		if strings.HasSuffix(sk.URI, "/second-retire") && sk.ReasonCode == memory.ReasonRetireCapExceeded {
			foundCapSkip = true
			break
		}
	}
	if !foundCapSkip {
		t.Fatalf("expected second-retire recorded with %q in Skipped, got %+v", memory.ReasonRetireCapExceeded, doneRun.DiffSummary.Skipped)
	}

	// NB8: Early error on requireBot inside ExecutePreparedTidy must still release the 5-minute lease.
	prepCancel, err := memSvc.PrepareTidy(ctx, botID, nil)
	if err != nil {
		t.Fatalf("PrepareTidy for cancel lease test: %v", err)
	}
	canceledCtx, cancelFn := context.WithCancel(ctx)
	cancelFn()
	baseGen := int64(0)
	if _, err := memSvc.ExecutePreparedTidy(canceledCtx, prepCancel.ID, memory.TidyPlan{BaseGeneration: &baseGen}); err == nil {
		t.Fatal("expected ExecutePreparedTidy with canceled context to fail")
	}
	// Lease must already be released -> immediate PrepareTidy succeeds instead of ResourceBusy.
	reacquired, err := memSvc.PrepareTidy(ctx, botID, nil)
	if err != nil {
		t.Fatalf("expected lease released on requireBot early exit, got PrepareTidy err=%v", err)
	}
	if _, err := memSvc.ExecutePreparedTidy(ctx, reacquired.ID, memory.TidyPlan{}); err != nil {
		t.Fatalf("finish reacquired tidy: %v", err)
	}
}

func TestAutoTidyEdgeCasesEmptySmallLibraryAllManualCodeRefTraversalAndUnboundBot(t *testing.T) {
	ctx := context.Background()
	db, homeDir := openMemoryTestEnv(t)

	pub := &captureCandidatePublisher{}
	memSvc, err := memory.NewService(db, homeDir, nil, memory.WithCandidatePublisher(pub))
	if err != nil {
		t.Fatalf("memory.NewService: %v", err)
	}

	now := db.NowISO()
	emptyBot := constants.MustNewPrefixedID(constants.PrefixBot)
	smallBot := constants.MustNewPrefixedID(constants.PrefixBot)
	manualBot := constants.MustNewPrefixedID(constants.PrefixBot)
	unboundBot := constants.MustNewPrefixedID(constants.PrefixBot)
	for _, id := range []string{emptyBot, smallBot, manualBot, unboundBot} {
		seedBotRow(t, db, id)
		_, _ = memSvc.EnsureBotLayout(ctx, id, "# Edge Bot\n")
	}

	// 1. Empty memory/ directory -> clean NO-OP with 0 changes.
	pEmpty, err := memSvc.PrepareTidy(ctx, emptyBot, nil)
	if err != nil {
		t.Fatalf("PrepareTidy empty: %v", err)
	}
	rEmpty, err := memSvc.ExecuteAutoTidy(ctx, pEmpty.ID)
	if err != nil || rEmpty.Status != memory.TidyStatusCompleted || rEmpty.ChangesCount != 0 {
		t.Fatalf("empty tidy expected completed NO-OP, got %+v err=%v", rEmpty, err)
	}

	// 2. Small library (3 topics): 25% cap floor(3*0.25)=0 -> missing code_refs proposes candidate instead of auto-retiring.
	repoDir := filepath.Join(homeDir, "small-repo")
	if err := os.MkdirAll(repoDir, 0o700); err != nil {
		t.Fatalf("mkdir small-repo: %v", err)
	}
	projID := constants.MustNewPrefixedID(constants.PrefixProject)
	if err := db.WriterQuery.Project.WithContext(ctx).Create(&model.Project{
		ID: projID, Name: "SmallRepo", RootPath: repoDir, HostID: "local", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := db.WriterQuery.BotProject.WithContext(ctx).Create(&model.BotProject{
		BotID: smallBot, ProjectID: projID, AccessRole: "member", CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed bot_project: %v", err)
	}
	for _, tp := range []struct {
		name string
		refs []string
	}{
		{"small-1", []string{"gone/file.go"}},
		{"small-2", nil},
		{"small-3", nil},
	} {
		if _, err := memSvc.PutBotTopic(ctx, smallBot, tp.name, memory.PutTopicInput{
			Description: tp.name, Type: memory.TypeReference, Body: "Body " + tp.name, CodeRefs: tp.refs,
		}); err != nil {
			t.Fatalf("PutBotTopic %s: %v", tp.name, err)
		}
	}
	pSmall, err := memSvc.PrepareTidy(ctx, smallBot, nil)
	if err != nil {
		t.Fatalf("PrepareTidy small: %v", err)
	}
	rSmall, err := memSvc.ExecuteAutoTidy(ctx, pSmall.ID)
	if err != nil || rSmall.ChangesCount != 0 {
		t.Fatalf("3-topic tidy must not auto-retire (floor(3*0.25)=0), got %+v err=%v", rSmall, err)
	}
	if stillActive, err := memSvc.GetBotTopic(ctx, smallBot, "small-1"); err != nil || stillActive.Status != memory.TopicStatusActive {
		t.Fatalf("small-1 should stay active under 25%% cap, got %+v err=%v", stillActive, err)
	}
	if len(pub.candidates) != 1 || pub.candidates[0].TopicName != "drift-small-1" {
		t.Fatalf("expected drift-small-1 candidate alert for small library, got %+v", pub.candidates)
	}

	// 3. All-manual library -> 0 mutations, every manual topic recorded in Skipped.
	for _, name := range []string{"man-1", "man-2"} {
		if _, err := memSvc.PutBotTopic(ctx, manualBot, name, memory.PutTopicInput{
			Description: name, Type: memory.TypeUser, Body: "Dup line.\nDup line.", Maintenance: memory.MaintenanceManual,
		}); err != nil {
			t.Fatalf("PutBotTopic %s: %v", name, err)
		}
	}
	pMan, err := memSvc.PrepareTidy(ctx, manualBot, nil)
	if err != nil {
		t.Fatalf("PrepareTidy manual: %v", err)
	}
	rMan, err := memSvc.ExecuteAutoTidy(ctx, pMan.ID)
	if err != nil || rMan.ChangesCount != 0 || len(rMan.DiffSummary.Skipped) != 2 {
		t.Fatalf("all-manual tidy expected 0 changes & 2 manual skips, got %+v err=%v", rMan, err)
	}

	// 4. code_refs path traversal rejected on write, and unbound Bot produces zero false-positive drift alerts.
	for _, badRef := range []string{"../etc/passwd", "/abs/path.go", `C:\win\file.go`, "a.go:$DATA"} {
		if _, err := memSvc.PutBotTopic(ctx, unboundBot, "bad-ref", memory.PutTopicInput{
			Description: "Bad ref", Type: memory.TypeReference, Body: "Body", CodeRefs: []string{badRef},
		}); !errors.Is(err, errno.ValidationError) {
			t.Fatalf("code_refs %q = %v, want ValidationError", badRef, err)
		}
	}
	if _, err := memSvc.PutBotTopic(ctx, unboundBot, "unbound-ref", memory.PutTopicInput{
		Description: "Unbound repo ref", Type: memory.TypeReference, Body: "Body", CodeRefs: []string{"server/any.go"},
	}); err != nil {
		t.Fatalf("PutBotTopic unbound-ref: %v", err)
	}
	prevCands := len(pub.candidates)
	pUnbound, err := memSvc.PrepareTidy(ctx, unboundBot, nil)
	if err != nil {
		t.Fatalf("PrepareTidy unbound: %v", err)
	}
	rUnbound, err := memSvc.ExecuteAutoTidy(ctx, pUnbound.ID)
	if err != nil || rUnbound.ChangesCount != 0 || len(pub.candidates) != prevCands {
		t.Fatalf("unbound bot must not report false-positive missing code_refs: run=%+v cands=%d err=%v", rUnbound, len(pub.candidates)-prevCands, err)
	}
}
