package memory_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func openMemoryTestEnv(t *testing.T) (*dal.DBPair, string) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	pair, err := dal.Open(context.Background(), dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() {
		_ = pair.Close()
	})
	return pair, tmp
}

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

func TestAutoTidyScansRecentSessionsProtectsManualTopicsAndSupportsFullUndo(t *testing.T) {
	ctx := context.Background()
	db, homeDir := openMemoryTestEnv(t)

	pub := &captureCandidatePublisher{}
	memSvc, err := memory.NewService(db, homeDir, nil, memory.WithCandidatePublisher(pub))
	if err != nil {
		t.Fatalf("memory.NewService: %v", err)
	}

	now := db.NowISO()
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	sessID := constants.MustNewPrefixedID(constants.PrefixSession)
	if err := db.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID:                    botID,
		Name:                  "auto-tidy-bot",
		NameKey:               "auto-tidy-bot",
		DefaultHarnessID:      "native",
		DefaultEffort:         "medium",
		DefaultPermissionMode: "inherit",
		ComputerTarget:        "local",
		WhoCanAsk:             "owner_only",
		ToolsConfigJSON:       "{}",
		AllowedSkillsJSON:     "[]",
		PatrolConfigJSON:      "{}",
		MemTidyConfigJSON:     "{}",
		NotifyPrefsJSON:       "{}",
		SoulRevision:          "init",
		Revision:              1,
		CreatedAt:             now,
		UpdatedAt:             now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if _, err := memSvc.EnsureBotLayout(ctx, botID, "# auto-tidy-bot\n"); err != nil {
		t.Fatalf("EnsureBotLayout: %v", err)
	}

	// Seed a manual topic to verify skip reason_code == "manual_maintenance".
	if _, err := memSvc.PutBotTopic(ctx, botID, "manual-keep", memory.PutTopicInput{
		Description: "Protected manual notes",
		Type:        memory.TypeUser,
		Body:        "Keep this untouched.",
		Maintenance: memory.MaintenanceManual,
	}); err != nil {
		t.Fatalf("PutBotTopic manual-keep: %v", err)
	}

	if err := db.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID:          sessID,
		SessionKind: "home",
		BotID:       botID,
		HarnessID:   "native",
		Title:       "auto-tidy-bot",
		LatestSeq:   2,
		Revision:    1,
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	jStore, err := daljournal.NewStore(daljournal.Options{BaseDir: homeDir + "/sessions"})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	userPayload, _ := json.Marshal(map[string]any{
		"item": map[string]any{
			"type": "message",
			"role": "user",
			"content": strings.Join([]string{
				"请记住：所有 commit message 严禁添加 Co-Authored-By 署名行",
				"我平时习惯先看结论再看代码细节",
			}, "\n"),
		},
		"meta": map[string]any{"at": now},
	})
	if _, err := jStore.Append(ctx, sessID, daljournal.Record{
		V:         daljournal.FormatVersionV4,
		NodeID:    "node_01",
		Seq:       1,
		Kind:      daljournal.KindItem,
		CreatedAt: now,
		Data:      userPayload,
	}); err != nil {
		t.Fatalf("jStore.Append: %v", err)
	}

	prepared, err := memSvc.PrepareTidy(ctx, botID, nil)
	if err != nil {
		t.Fatalf("PrepareTidy: %v", err)
	}
	doneRun, err := memSvc.ExecuteAutoTidy(ctx, prepared.ID)
	if err != nil {
		t.Fatalf("ExecuteAutoTidy: %v", err)
	}
	if doneRun.Status != memory.TidyStatusCompleted {
		t.Fatalf("expected completed status, got %+v", doneRun)
	}
	if doneRun.SessionsScanned != 1 || doneRun.ChangesCount != 1 || len(doneRun.DiffSummary.Adds) != 1 {
		t.Fatalf("expected 1 scanned session and 1 added topic, got %+v", doneRun)
	}
	if len(doneRun.DiffSummary.Skipped) != 1 || doneRun.DiffSummary.Skipped[0].ReasonCode != "manual_maintenance" {
		t.Fatalf("expected manual-keep skipped with reason_code=manual_maintenance, got %+v", doneRun.DiffSummary.Skipped)
	}
	if len(pub.candidates) != 1 {
		t.Fatalf("expected 1 inferred memory_candidate published, got %+v", pub.candidates)
	}

	// Undo with scope="full" rolls back the added topic while preserving manual-keep.
	undoRes, err := memSvc.UndoTidyRun(ctx, botID, doneRun.ID, memory.UndoScopeFull)
	if err != nil {
		t.Fatalf("UndoTidyRun: %v", err)
	}
	if len(undoRes.DeletedTopics) != 1 || !undoRes.MemoryMDRestored {
		t.Fatalf("unexpected undo result: %+v", undoRes)
	}
	listed, err := memSvc.ListBotMemory(ctx, botID, "", 50, true)
	if err != nil {
		t.Fatalf("ListBotMemory: %v", err)
	}
	if len(listed.Items) != 1 || listed.Items[0].Name != "manual-keep" {
		t.Fatalf("expected only manual-keep after full undo, got %+v", listed.Items)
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
	if err := db.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID:                    botID,
		Name:                  "scope-bot",
		NameKey:               "scope-bot",
		DefaultHarnessID:      "native",
		DefaultEffort:         "medium",
		DefaultPermissionMode: "inherit",
		ComputerTarget:        "local",
		WhoCanAsk:             "owner_only",
		ToolsConfigJSON:       "{}",
		AllowedSkillsJSON:     "[]",
		PatrolConfigJSON:      "{}",
		MemTidyConfigJSON:     "{}",
		NotifyPrefsJSON:       "{}",
		SoulRevision:          "init",
		Revision:              1,
		CreatedAt:             now,
		UpdatedAt:             now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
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
