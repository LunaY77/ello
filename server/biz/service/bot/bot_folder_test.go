package bot

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func openTestDBPair(t *testing.T) *dal.DBPair {
	t.Helper()
	pair, err := dal.Open(context.Background(), dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open(:memory:) failed: %v", err)
	}
	t.Cleanup(func() {
		_ = pair.Close()
	})
	return pair
}

func seedTestProject(t *testing.T, db *dal.DBPair, name string) string {
	t.Helper()
	pid := constants.MustNewPrefixedID(constants.PrefixProject)
	now := db.NowISO()
	err := db.WriterQuery.Project.WithContext(context.Background()).Create(&model.Project{
		ID:        pid,
		Name:      name,
		RootPath:  "/tmp/" + pid,
		HostID:    "local",
		Revision:  1,
		CreatedAt: now,
		UpdatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed project: %v", err)
	}
	return pid
}

func strPtr(s string) *string { return &s }
func int64Ptr(v int64) *int64 { return &v }
func boolPtr(v bool) *bool    { return &v }

func TestBotNamingAndMentionMatching(t *testing.T) {
	// Leading '@' stripped, horizontal whitespace collapsed.
	got, err := ValidateBotName("  @@Dev   Lead  ")
	if err != nil || got != "Dev Lead" {
		t.Fatalf("expected 'Dev Lead', got %q err=%v", got, err)
	}
	// Forbidden characters & control chars rejected with InvalidBotName.
	for _, bad := range []string{"", "   ", "@@@", "dev/ops", `dev\ops`, "dev`bot", "dev@ops", "line1\nline2", "a[b]", "a<b"} {
		if _, err := ValidateBotName(bad); !errors.Is(err, errno.ValidationError) {
			t.Errorf("ValidateBotName(%q): expected InvalidBotName, got %v", bad, err)
		}
	}

	// Longest-prefix @mention matching ignoring code blocks & URLs.
	bots := []MentionTarget{
		{ID: "bot_1", Name: "Dev", NameKey: "dev"},
		{ID: "bot_2", Name: "Dev Lead", NameKey: "dev lead"},
		{ID: "bot_3", Name: "后端专家", NameKey: "后端专家"},
	}
	text := "Please check @Dev Lead and `@Dev` and https://example.com/@Dev and (@后端专家) and alice@dev.com"
	hits := MatchBotMentionsLongest(text, bots)
	if len(hits) != 2 || hits[0].ID != "bot_2" || hits[1].ID != "bot_3" {
		t.Fatalf("unexpected mention hits: %+v", hits)
	}
	leadHit, body, ok := MatchLeadingBotMention("@Dev Lead review PR #181", bots)
	if !ok || leadHit.ID != "bot_2" || body != "review PR #181" {
		t.Fatalf("unexpected leading mention: hit=%+v body=%q ok=%v", leadHit, body, ok)
	}
}

func TestBotServiceLifecycleOptimisticLockAndDeletePolicy(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	home := t.TempDir()

	memSvc := newTestMemoryService(t, db, home)
	svc, err := NewService(db, home, memSvc, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	projID := seedTestProject(t, db, "Ello")

	// Create strips '@' and rejects case-insensitive duplicate name_key.
	bot1, err := svc.Create(ctx, CreateBotInput{
		Name:       "@Developer",
		Role:       "Full-stack Go engineer",
		ProjectIDs: []string{projID},
	})
	if err != nil {
		t.Fatalf("Create bot1: %v", err)
	}
	if bot1.Name != "Developer" || bot1.HomeSessionID == nil || bot1.SoulRevision == "" {
		t.Fatalf("unexpected bot1: %+v", bot1)
	}
	if _, err := svc.Create(ctx, CreateBotInput{Name: "developer"}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected BotNameConflict, got %v", err)
	}

	// Optimistic lock mismatch -> RevisionConflict (409).
	if _, err := svc.Update(ctx, bot1.ID, UpdateBotInput{
		ExpectedRevision: 99,
		Role:             strPtr("wrong rev"),
	}); !errors.Is(err, errno.RevisionConflict) {
		t.Fatalf("expected RevisionConflict, got %v", err)
	}

	// Valid update increments revision.
	updated, err := svc.Update(ctx, bot1.ID, UpdateBotInput{
		ExpectedRevision: bot1.Revision,
		Role:             strPtr("Lead Go engineer"),
		DefaultFast:      boolPtr(true),
	})
	if err != nil || updated.Revision != 2 || !updated.DefaultFast {
		t.Fatalf("expected updated rev=2 default_fast=true, got %+v err=%v", updated, err)
	}

	// Pause / Mute toggles work.
	paused, err := svc.Pause(ctx, bot1.ID, int64Ptr(updated.Revision))
	if err != nil || !paused.Paused {
		t.Fatalf("Pause failed: %+v err=%v", paused, err)
	}

	// Hard delete without reassign or allow_orphan_archive -> common.validation_error (422).
	_, err = svc.Delete(ctx, bot1.ID, DeleteBotOptions{Mode: DeleteHard})
	if !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError, got %v", err)
	}
	if errno.FromError(err).HTTPStatus() != http.StatusUnprocessableEntity {
		t.Fatalf("expected HTTP 422 for bot delete policy validation, got %d", errno.FromError(err).HTTPStatus())
	}

	// Hard delete self-reassign -> BOT_DELETE_POLICY_VIOLATION (400).
	_, err = svc.Delete(ctx, bot1.ID, DeleteBotOptions{Mode: DeleteHard, ReassignToBotID: strPtr(bot1.ID)})
	if !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected self-reassign BotDeletePolicyViolation, got %v", err)
	}

	// Create bot2 to test atomic reassignment hard delete.
	bot2, err := svc.Create(ctx, CreateBotInput{Name: "Reviewer"})
	if err != nil {
		t.Fatalf("Create bot2: %v", err)
	}
	resHard, err := svc.Delete(ctx, bot1.ID, DeleteBotOptions{
		Mode:            DeleteHard,
		ReassignToBotID: strPtr(bot2.ID),
	})
	if err != nil || !resHard.HardDeleted || resHard.ArchivedSessionCount != 1 {
		t.Fatalf("hard delete reassign failed: %+v err=%v", resHard, err)
	}

	// Soft archive on bot2 marks archived and blocks further updates with BotArchived.
	archRes, err := svc.Delete(ctx, bot2.ID, DeleteBotOptions{Mode: DeleteArchive})
	if err != nil || !archRes.BotArchived || archRes.HardDeleted {
		t.Fatalf("soft archive failed: %+v err=%v", archRes, err)
	}
	if _, err := svc.Pause(ctx, bot2.ID, nil); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected BotArchived on archived bot, got %v", err)
	}

	// Orphan archive with historical run tombstones bot3 and frees its name.
	bot3, err := svc.Create(ctx, CreateBotInput{Name: "AuditedBot"})
	if err != nil {
		t.Fatalf("Create bot3: %v", err)
	}
	now := db.NowISO()
	if err := db.WriterQuery.Run.WithContext(ctx).Create(&model.Run{
		ID:          constants.MustNewPrefixedID(constants.PrefixRun),
		SessionID:   *bot3.HomeSessionID,
		BotID:       bot3.ID,
		HarnessID:   "native",
		Status:      "completed",
		TriggerKind: "user",
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("seed historical run: %v", err)
	}
	orphanRes, err := svc.Delete(ctx, bot3.ID, DeleteBotOptions{
		Mode:               DeleteHard,
		AllowOrphanArchive: true,
	})
	if err != nil || orphanRes.HardDeleted || !orphanRes.OrphanArchived {
		t.Fatalf("expected orphan tombstone archive, got %+v err=%v", orphanRes, err)
	}
	// Original name is now reusable.
	if _, err := svc.Create(ctx, CreateBotInput{Name: "AuditedBot"}); err != nil {
		t.Fatalf("expected freed name 'AuditedBot' to be reusable, got %v", err)
	}
}

func TestFolderServiceCRUDOrderingOptimisticLockAndSafeDissolve(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	home := t.TempDir()

	botSvc, err := NewService(db, home, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	folderSvc, err := NewFolderService(db)
	if err != nil {
		t.Fatalf("NewFolderService: %v", err)
	}

	b1, err := botSvc.Create(ctx, CreateBotInput{Name: "Alpha"})
	if err != nil {
		t.Fatalf("create b1: %v", err)
	}
	f1, err := folderSvc.CreateFolder(ctx, CreateBotFolderInput{Name: "Core", BotIDs: []string{b1.ID}})
	if err != nil || f1.Position != 0 {
		t.Fatalf("create f1: %+v err=%v", f1, err)
	}
	f2, err := folderSvc.CreateFolder(ctx, CreateBotFolderInput{Name: "Ops", Position: int64Ptr(0)})
	if err != nil || f2.Position != 0 {
		t.Fatalf("create f2 at pos 0: %+v err=%v", f2, err)
	}

	// Optimistic lock mismatch on UpdateFolder.
	if _, err := folderSvc.UpdateFolder(ctx, f2.ID, UpdateBotFolderInput{
		ExpectedRevision: int64Ptr(99),
		Name:             strPtr("Stale"),
	}); !errors.Is(err, errno.RevisionConflict) {
		t.Fatalf("expected RevisionConflict on folder update, got %v", err)
	}

	// Reorder swaps [f1, f2].
	reordered, err := folderSvc.ReorderFolders(ctx, []string{f1.ID, f2.ID})
	if err != nil || len(reordered) != 2 || reordered[0].ID != f1.ID || reordered[0].Position != 0 || reordered[1].Position != 1 {
		t.Fatalf("unexpected reorder result: %+v err=%v", reordered, err)
	}

	// MarkAllRead updates unread sessions for bots in folder f1.
	if _, err := db.WriterQuery.Session.WithContext(ctx).
		Where(db.WriterQuery.Session.ID.Eq(*b1.HomeSessionID)).
		Update(db.WriterQuery.Session.LatestSeq, int64(5)); err != nil {
		t.Fatalf("update latest_seq: %v", err)
	}
	markRes, err := folderSvc.MarkAllRead(ctx, f1.ID)
	if err != nil || markRes.MarkedSessionCount != 1 {
		t.Fatalf("expected MarkedSessionCount=1, got %+v err=%v", markRes, err)
	}

	// DeleteFolder safely dissolves f1 without deleting b1.
	if err := folderSvc.DeleteFolder(ctx, f1.ID); err != nil {
		t.Fatalf("DeleteFolder: %v", err)
	}
	b1After, err := botSvc.Get(ctx, b1.ID)
	if err != nil || b1After.FolderID != nil || b1After.FolderPosition != 0 {
		t.Fatalf("expected b1 released from dissolved folder, got %+v err=%v", b1After, err)
	}
}

func TestResetHomeSessionForceStopEmitsRunAndInboxOutboxAndWakesWaiters(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	homeDir := t.TempDir()

	botSvc, err := NewService(db, homeDir, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	inboxSvc, err := inbox.NewService(db, nil)
	if err != nil {
		t.Fatalf("NewInboxService: %v", err)
	}
	waiters := inbox.NewAskWaiterRegistry()
	botSvc.SetAskWaiters(waiters)

	created, err := botSvc.Create(ctx, CreateBotInput{Name: "reset_outbox_bot"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}
	homeID := *created.HomeSessionID
	runID := constants.MustNewPrefixedID(constants.PrefixRun)
	if err := db.WriterQuery.Run.WithContext(ctx).Create(&model.Run{
		ID:          runID,
		SessionID:   homeID,
		BotID:       created.ID,
		HarnessID:   "native",
		Status:      "waiting_for_user",
		TriggerKind: "user",
		Priority:    0,
		CreatedAt:   db.NowISO(),
	}); err != nil {
		t.Fatalf("seed run: %v", err)
	}

	itemID := constants.MustNewPrefixedID(constants.PrefixInboxItem)
	waitCh := waiters.Register(itemID)
	defer waiters.Discard(itemID)

	if _, err := inboxSvc.CreateItem(ctx, inbox.CreateItemInput{
		ID:        itemID,
		Kind:      inbox.KindChoice,
		BotID:     created.ID,
		SessionID: &homeID,
		RunID:     &runID,
		Title:     "Approve reset?",
		Payload:   json.RawMessage(`{"question":"Approve reset?","options":[{"id":"opt_1","label":"Yes"}]}`),
	}); err != nil {
		t.Fatalf("CreateItem: %v", err)
	}

	if _, err := botSvc.ResetHomeSession(ctx, created.ID, HomeSessionResetInput{ForceStop: false}); !errors.Is(err, ErrHomeSessionBusy) {
		t.Fatalf("expected ErrHomeSessionBusy without ForceStop, got %v", err)
	}

	if _, err := botSvc.ResetHomeSession(ctx, created.ID, HomeSessionResetInput{ForceStop: true}); err != nil {
		t.Fatalf("ResetHomeSession(ForceStop=true): %v", err)
	}

	select {
	case res := <-waitCh:
		var resMeta struct {
			Reason string `json:"reason"`
		}
		if res != nil {
			_ = json.Unmarshal(res.Resolution, &resMeta)
		}
		if res == nil || res.Item.State != inbox.StateIgnored || res.Outcome != inbox.OutcomeDismissed || resMeta.Reason != "home_session_reset" {
			t.Fatalf("unexpected waiter notification: %+v", res)
		}
	default:
		t.Fatal("expected ResetHomeSession(ForceStop=true) to wake registered AskWaiter immediately")
	}

	events, err := db.ReaderQuery.ChangeEvent.WithContext(ctx).Find()
	if err != nil {
		t.Fatalf("list change_events: %v", err)
	}
	var sawRunCancelled, sawInboxIgnored bool
	for _, ev := range events {
		if ev.Entity == "run" && ev.EntityID == runID && ev.Action == string(dal.ChangeActionStateChanged) {
			sawRunCancelled = true
		}
		if ev.Entity == "inbox" && ev.EntityID == itemID && ev.Action == string(dal.ChangeActionStateChanged) {
			sawInboxIgnored = true
		}
	}
	if !sawRunCancelled || !sawInboxIgnored {
		t.Fatalf("missing atomic outbox events: sawRunCancelled=%v sawInboxIgnored=%v", sawRunCancelled, sawInboxIgnored)
	}
}

// TestUpdateSimpleSQLNullClearingAndZeroValues verifies that gorm/gen UpdateSimple
// writes real SQL NULL (not empty strings) when clearing nullable columns and
// persists explicit zero values ("", 0, false) across Bot, Folder, and Delete flows.
func TestUpdateSimpleSQLNullClearingAndZeroValues(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	homeDir := t.TempDir()

	botSvc, err := NewService(db, homeDir, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	folderSvc, err := NewFolderService(db)
	if err != nil {
		t.Fatalf("NewFolderService: %v", err)
	}
	folder, err := folderSvc.CreateFolder(ctx, CreateBotFolderInput{Name: "NullableFolder"})
	if err != nil {
		t.Fatalf("CreateFolder: %v", err)
	}

	b, err := botSvc.Create(ctx, CreateBotInput{
		Name:           "NullClearBot",
		Role:           "Initial role",
		AvatarRef:      strPtr("avatar://bot.png"),
		DefaultModel:   strPtr("gpt-5"),
		FallbackModel:  strPtr("gpt-4.1"),
		DefaultFast:    true,
		FolderID:       strPtr(folder.ID),
		FolderPosition: 3,
	})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}

	// Clear all nullable columns to nil AND set explicit zero values ("", false, 0).
	updated, err := botSvc.Update(ctx, b.ID, UpdateBotInput{
		ExpectedRevision: b.Revision,
		Role:             strPtr(""),
		Enabled:          boolPtr(false),
		DefaultFast:      boolPtr(false),
		AvatarRef:        pack.PatchNull[string](),
		DefaultModel:     pack.PatchNull[string](),
		FallbackModel:    pack.PatchNull[string](),
		FolderID:         pack.PatchNull[string](),
	})
	if err != nil {
		t.Fatalf("Update bot clear nulls & zeros: %v", err)
	}
	if updated.Role != "" || updated.Enabled || updated.DefaultFast ||
		updated.AvatarRef != nil || updated.DefaultModel != nil ||
		updated.FallbackModel != nil || updated.FolderID != nil || updated.FolderPosition != 0 {
		t.Fatalf("unexpected view after null/zero update: %+v", updated)
	}

	// Query SQLite directly with IS NULL checks so "" cannot masquerade as NULL.
	type botNullCheck struct {
		AvatarIsNull   int
		DefModelIsNull int
		FbModelIsNull  int
		FolderIsNull   int
		FolderPos      int64
		Role           string
		Enabled        int64
		DefaultFast    int64
	}
	var chk botNullCheck
	if err := db.ReaderDB.WithContext(ctx).Raw(`
		SELECT
			(avatar_ref IS NULL) AS avatar_is_null,
			(default_model IS NULL) AS def_model_is_null,
			(fallback_model IS NULL) AS fb_model_is_null,
			(folder_id IS NULL) AS folder_is_null,
			folder_position AS folder_pos,
			role,
			enabled,
			default_fast
		FROM bots WHERE id = ?
	`, b.ID).Scan(&chk).Error; err != nil {
		t.Fatalf("raw SQL null check: %v", err)
	}
	if chk.AvatarIsNull != 1 || chk.DefModelIsNull != 1 || chk.FbModelIsNull != 1 ||
		chk.FolderIsNull != 1 || chk.FolderPos != 0 || chk.Role != "" ||
		chk.Enabled != 0 || chk.DefaultFast != 0 {
		t.Fatalf("SQLite row did not persist real NULL / zero values: %+v", chk)
	}

	// Verify hard-delete orphan archive clears external project/worktree refs to SQL NULL.
	projID := seedTestProject(t, db, "RefProject")
	wtID := constants.MustNewPrefixedID(constants.PrefixWorktree)
	now := db.NowISO()
	if _, err := db.WriterQuery.Project.WithContext(ctx).
		Where(db.WriterQuery.Project.ID.Eq(projID)).
		UpdateSimple(db.WriterQuery.Project.DefaultBotID.Value(b.ID)); err != nil {
		t.Fatalf("bind project default_bot_id: %v", err)
	}
	if err := db.WriterQuery.Worktree.WithContext(ctx).Create(&model.Worktree{
		ID:         wtID,
		ProjectID:  projID,
		Path:       "/tmp/" + wtID,
		Branch:     "main",
		OwnerBotID: strPtr(b.ID),
		Revision:   1,
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		t.Fatalf("seed worktree: %v", err)
	}

	if _, err := botSvc.Delete(ctx, b.ID, DeleteBotOptions{
		Mode:               DeleteHard,
		AllowOrphanArchive: true,
	}); err != nil {
		t.Fatalf("Delete orphan archive: %v", err)
	}

	var projNull, wtNull int
	if err := db.ReaderDB.WithContext(ctx).Raw("SELECT (default_bot_id IS NULL) FROM projects WHERE id = ?", projID).Scan(&projNull).Error; err != nil {
		t.Fatalf("query project null: %v", err)
	}
	if err := db.ReaderDB.WithContext(ctx).Raw("SELECT (owner_bot_id IS NULL) FROM worktrees WHERE id = ?", wtID).Scan(&wtNull).Error; err != nil {
		t.Fatalf("query worktree null: %v", err)
	}
	if projNull != 1 || wtNull != 1 {
		t.Fatalf("expected project.default_bot_id and worktree.owner_bot_id to be SQL NULL, got proj=%d wt=%d", projNull, wtNull)
	}
}

// TestBotViewConfigDefaultsAndPartialOverrideHydration verifies that Bots with
// default "{}" JSON columns hydrate canonical OpenAPI defaults and that
// partial persisted JSON overlays cleanly (including explicit false overrides).
func TestBotViewConfigDefaultsAndPartialOverrideHydration(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	homeDir := t.TempDir()

	botSvc, err := NewService(db, homeDir, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// 1. Default Bot created without explicit config structs (DB stores "{}").
	def, err := botSvc.Create(ctx, CreateBotInput{Name: "DefaultConfigBot"})
	if err != nil {
		t.Fatalf("Create default bot: %v", err)
	}
	if !def.MemTidyConfig.Enabled || def.MemTidyConfig.Cron != "0 4 * * *" || def.MemTidyConfig.StaleDays != 30 {
		t.Fatalf("unexpected default MemTidyConfig: %+v", def.MemTidyConfig)
	}
	if !def.NotifyPrefs.Ask || def.NotifyPrefs.Done || !def.NotifyPrefs.Fail {
		t.Fatalf("unexpected default NotifyPrefs: %+v", def.NotifyPrefs)
	}

	// 2. Partial stored JSON columns with explicit false overrides keep untouched defaults.
	if _, err := db.WriterQuery.Bot.WithContext(ctx).
		Where(db.WriterQuery.Bot.ID.Eq(def.ID)).
		UpdateSimple(
			db.WriterQuery.Bot.MemTidyConfigJSON.Value(`{"enabled":false}`),
			db.WriterQuery.Bot.NotifyPrefsJSON.Value(`{"ask":false,"done":true}`),
		); err != nil {
		t.Fatalf("seed partial config JSON: %v", err)
	}

	hydrated, err := botSvc.Get(ctx, def.ID)
	if err != nil {
		t.Fatalf("Get bot after partial JSON: %v", err)
	}
	if hydrated.MemTidyConfig.Enabled || hydrated.MemTidyConfig.Cron != "0 4 * * *" || hydrated.MemTidyConfig.StaleDays != 30 {
		t.Fatalf("partial MemTidyConfig mismatch: %+v", hydrated.MemTidyConfig)
	}
	if hydrated.NotifyPrefs.Ask || !hydrated.NotifyPrefs.Done || !hydrated.NotifyPrefs.Fail {
		t.Fatalf("partial NotifyPrefs mismatch: %+v", hydrated.NotifyPrefs)
	}
}

func TestBotFolderPositionAutoIncrementsInWriteTxAndOrdersDeterministically(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	homeDir := t.TempDir()

	botSvc, err := NewService(db, homeDir, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	folderSvc, err := NewFolderService(db)
	if err != nil {
		t.Fatalf("NewFolderService: %v", err)
	}
	folder, err := folderSvc.CreateFolder(ctx, CreateBotFolderInput{Name: "Engineering"})
	if err != nil {
		t.Fatalf("CreateFolder: %v", err)
	}

	names := []string{"lead", "developer", "reviewer", "researcher"}
	createdIDs := make([]string, 0, len(names))
	for i, name := range names {
		fid := folder.ID
		b, cErr := botSvc.Create(ctx, CreateBotInput{
			Name:     name,
			FolderID: &fid,
		})
		if cErr != nil {
			t.Fatalf("Create %q: %v", name, cErr)
		}
		wantPos := int64(i + 1)
		if b.FolderPosition != wantPos {
			t.Fatalf("bot %q folder_position = %d, want %d", name, b.FolderPosition, wantPos)
		}
		createdIDs = append(createdIDs, b.ID)
	}

	// List filtered by folder preserves deterministic 1, 2, 3, 4 insertion order.
	page1, err := botSvc.List(ctx, ListBotsOptions{FolderID: &folder.ID, Limit: 2})
	if err != nil || len(page1.Items) != 2 || !page1.HasMore || page1.NextCursor == nil {
		t.Fatalf("List page1: %+v err=%v", page1, err)
	}
	page2, err := botSvc.List(ctx, ListBotsOptions{FolderID: &folder.ID, Limit: 10, Cursor: *page1.NextCursor})
	if err != nil || len(page2.Items) != 2 || page2.HasMore {
		t.Fatalf("List page2: %+v err=%v", page2, err)
	}
	gotNames := []string{
		page1.Items[0].Name,
		page1.Items[1].Name,
		page2.Items[0].Name,
		page2.Items[1].Name,
	}
	for i, want := range names {
		if gotNames[i] != want {
			t.Fatalf("ordered bot[%d] = %q, want %q (all=%v)", i, gotNames[i], want, gotNames)
		}
	}

	// Moving an ungrouped bot into the folder via Update auto-assigns MAX+1 (5).
	mover, err := botSvc.Create(ctx, CreateBotInput{Name: "qa"})
	if err != nil {
		t.Fatalf("Create mover: %v", err)
	}
	moved, err := botSvc.Update(ctx, mover.ID, UpdateBotInput{
		ExpectedRevision: mover.Revision,
		FolderID:         pack.Patch[string]{Set: true, Value: folder.ID},
	})
	if err != nil {
		t.Fatalf("Update move into folder: %v", err)
	}
	if moved.FolderPosition != 5 {
		t.Fatalf("moved bot folder_position = %d, want 5", moved.FolderPosition)
	}
	_ = createdIDs
}

func TestBotAGYModelWriteTimeFoldingAnd422FailFast(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	homeDir := t.TempDir()

	botSvc, err := NewService(db, homeDir, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	// Inject deterministic AGY model pool normalizer matching real AGY pool behavior.
	allowedPool := map[string]struct{}{
		"claude-sonnet-5-5": {},
		"gemini-4-helium":   {},
	}
	botSvc.SetModelNormalizer(func(_ context.Context, harnessID, rawModel, effort string, effortExplicit bool) (NormalizedModelSelection, error) {
		if harnessID != "agy" {
			return NormalizedModelSelection{Model: rawModel, Effort: effort}, nil
		}
		if _, ok := allowedPool[rawModel]; ok {
			return NormalizedModelSelection{Model: rawModel, Effort: effort}, nil
		}
		folded := foldAGYModelSuffixFallback(rawModel, effort, effortExplicit)
		if folded.Folded {
			if _, ok := allowedPool[folded.Model]; ok {
				return folded, nil
			}
		}
		return NormalizedModelSelection{}, errno.ValidationError.
			WithMessage("Unknown AGY model " + rawModel).
			WithDetails(map[string]string{
				"field":            "model",
				"harness_id":       "agy",
				"model":            rawModel,
				"available_models": "claude-sonnet-5-5, gemini-4-helium",
			})
	})

	// 1. POST /v1/bots folds suffix into default_model + default_effort when effort omitted.
	b1, err := botSvc.Create(ctx, CreateBotInput{
		Name:             "agy-folded-create",
		DefaultHarnessID: "agy",
		DefaultModel:     strPtr("claude-sonnet-5-5-high"),
	})
	if err != nil {
		t.Fatalf("Create AGY folded bot: %v", err)
	}
	if b1.DefaultModel == nil || *b1.DefaultModel != "claude-sonnet-5-5" || b1.DefaultEffort != "high" {
		t.Fatalf("Create fold mismatch: model=%v effort=%q", b1.DefaultModel, b1.DefaultEffort)
	}

	// 2. Explicit default_effort takes priority over suffix while still folding model ID.
	b2, err := botSvc.Create(ctx, CreateBotInput{
		Name:             "agy-explicit-effort",
		DefaultHarnessID: "agy",
		DefaultModel:     strPtr("claude-sonnet-5-5-high"),
		DefaultEffort:    "low",
	})
	if err != nil {
		t.Fatalf("Create AGY explicit effort bot: %v", err)
	}
	if b2.DefaultModel == nil || *b2.DefaultModel != "claude-sonnet-5-5" || b2.DefaultEffort != "low" {
		t.Fatalf("explicit effort mismatch: model=%v effort=%q", b2.DefaultModel, b2.DefaultEffort)
	}

	// 3. PATCH /v1/bots/:id folds default_model suffix and updates default_effort when omitted.
	patched, err := botSvc.Update(ctx, b2.ID, UpdateBotInput{
		ExpectedRevision: b2.Revision,
		DefaultModel:     pack.Patch[string]{Set: true, Value: "gemini-4-helium-xhigh"},
	})
	if err != nil {
		t.Fatalf("Update AGY folded model: %v", err)
	}
	if patched.DefaultModel == nil || *patched.DefaultModel != "gemini-4-helium" || patched.DefaultEffort != "xhigh" {
		t.Fatalf("PATCH fold mismatch: model=%v effort=%q", patched.DefaultModel, patched.DefaultEffort)
	}

	// 4. PATCH switching another engine bot to agy folds model and updates effort.
	claudeBot, err := botSvc.Create(ctx, CreateBotInput{
		Name:             "switch-to-agy",
		DefaultHarnessID: "claude",
	})
	if err != nil {
		t.Fatalf("Create claudeBot: %v", err)
	}
	switched, err := botSvc.Update(ctx, claudeBot.ID, UpdateBotInput{
		ExpectedRevision: claudeBot.Revision,
		DefaultHarnessID: strPtr("agy"),
		DefaultModel:     pack.Patch[string]{Set: true, Value: "claude-sonnet-5-5-high"},
	})
	if err != nil {
		t.Fatalf("Update switch to agy: %v", err)
	}
	if switched.DefaultHarnessID != "agy" || switched.DefaultModel == nil || *switched.DefaultModel != "claude-sonnet-5-5" || switched.DefaultEffort != "high" {
		t.Fatalf("switch-to-agy mismatch: harness=%q model=%v effort=%q", switched.DefaultHarnessID, switched.DefaultModel, switched.DefaultEffort)
	}

	// 5. Unknown AGY model fails fast with HTTP 422 common.validation_error and does not mutate DB.
	_, err = botSvc.Update(ctx, patched.ID, UpdateBotInput{
		ExpectedRevision: patched.Revision,
		DefaultModel:     pack.Patch[string]{Set: true, Value: "bogus-nonexistent-agy-model-999"},
	})
	if !errors.Is(err, errno.ValidationError) {
		t.Fatalf("Update unknown AGY model = %v, want errno.ValidationError", err)
	}
	appErr := errno.FromError(err)
	if appErr.HTTPStatus() != http.StatusUnprocessableEntity || appErr.Code() != "common.validation_error" {
		t.Fatalf("unexpected error status=%d code=%q", appErr.HTTPStatus(), appErr.Code())
	}
	afterReject, err := botSvc.Get(ctx, patched.ID)
	if err != nil {
		t.Fatalf("Get after 422 reject: %v", err)
	}
	if afterReject.Revision != patched.Revision || afterReject.DefaultModel == nil || *afterReject.DefaultModel != "gemini-4-helium" {
		t.Fatalf("DB mutated after 422 reject: got rev=%d model=%v", afterReject.Revision, afterReject.DefaultModel)
	}
}
