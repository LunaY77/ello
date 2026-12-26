package bot

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func newTempElloHome(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	return tmp
}

func TestHardDeleteBotHandlesSwarmDispatchesAndMailboxMessagesWithoutFKError(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	homeDir := newTempElloHome(t)

	svc, err := NewService(db, homeDir, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	botA, err := svc.Create(ctx, CreateBotInput{Name: "swarm-sender"})
	if err != nil {
		t.Fatalf("Create botA: %v", err)
	}
	botB, err := svc.Create(ctx, CreateBotInput{Name: "swarm-receiver"})
	if err != nil {
		t.Fatalf("Create botB: %v", err)
	}

	now := db.NowISO()
	taskID := constants.MustNewPrefixedID(constants.PrefixSwarmTask)
	if err := db.WriterQuery.DelegationTask.WithContext(ctx).Create(&model.DelegationTask{
		ID:                   taskID,
		SwarmID:              "swm_test_01",
		CoordinatorSessionID: *botB.HomeSessionID,
		Title:                "Parallel task",
		Status:               "completed",
		AssignedBotID:        strPtr(botA.ID),
		OriginBotID:          strPtr(botB.ID),
		Revision:             1,
		CreatedAt:            now,
		UpdatedAt:            now,
	}); err != nil {
		t.Fatalf("seed swarm_task: %v", err)
	}

	dispatchID := constants.MustNewPrefixedID(constants.PrefixSwarmDispatch)
	if err := db.WriterQuery.DelegationDispatch.WithContext(ctx).Create(&model.DelegationDispatch{
		ID:        dispatchID,
		TaskID:    taskID,
		SessionID: *botA.HomeSessionID,
		BotID:     botA.ID,
		Attempt:   1,
		Status:    "completed",
		StartedAt: now,
		EndedAt:   &now,
	}); err != nil {
		t.Fatalf("seed swarm_dispatch: %v", err)
	}

	msgOutID := constants.MustNewPrefixedID(constants.PrefixBotMessage)
	if err := db.WriterQuery.BotMessage.WithContext(ctx).Create(&model.BotMessage{
		ID:            msgOutID,
		FromSessionID: botA.HomeSessionID,
		FromBotID:     botA.ID,
		ToSessionID:   botB.HomeSessionID,
		ToBotID:       botB.ID,
		Kind:          "handoff",
		PayloadJSON:   `{"note":"take over"}`,
		Status:        "delivered",
		CreatedAt:     now,
	}); err != nil {
		t.Fatalf("seed outbound bot_message: %v", err)
	}

	msgInID := constants.MustNewPrefixedID(constants.PrefixBotMessage)
	if err := db.WriterQuery.BotMessage.WithContext(ctx).Create(&model.BotMessage{
		ID:            msgInID,
		FromSessionID: botB.HomeSessionID,
		FromBotID:     botB.ID,
		ToSessionID:   botA.HomeSessionID,
		ToBotID:       botA.ID,
		Kind:          "reply",
		PayloadJSON:   `{"note":"ack"}`,
		Status:        "consumed",
		CreatedAt:     now,
	}); err != nil {
		t.Fatalf("seed inbound bot_message: %v", err)
	}

	// 1. Hard delete botA with reassignment to botB must succeed without FK 500.
	delRes, err := svc.Delete(ctx, botA.ID, DeleteBotOptions{
		Mode:            DeleteHard,
		ReassignToBotID: strPtr(botB.ID),
	})
	if err != nil {
		t.Fatalf("HardDelete botA with reassign failed: %v", err)
	}
	if !delRes.HardDeleted {
		t.Fatalf("expected HardDeleted=true, got %+v", delRes)
	}

	dispRow, err := db.ReaderQuery.DelegationDispatch.WithContext(ctx).Where(db.ReaderQuery.DelegationDispatch.ID.Eq(dispatchID)).First()
	if err != nil || dispRow.BotID != botB.ID {
		t.Fatalf("expected swarm_dispatch reassigned to botB, got %+v err=%v", dispRow, err)
	}
	for _, mid := range []string{msgOutID, msgInID} {
		msgRow, mErr := db.ReaderQuery.BotMessage.WithContext(ctx).Where(db.ReaderQuery.BotMessage.ID.Eq(mid)).First()
		if mErr != nil || msgRow.FromBotID != botB.ID || msgRow.ToBotID != botB.ID {
			t.Fatalf("expected bot_message %s reassigned to botB, got %+v err=%v", mid, msgRow, mErr)
		}
	}

	// 2. Hard delete the last remaining botB via allow_orphan_archive=true must tombstone cleanly and free its name_key.
	orphanRes, err := svc.Delete(ctx, botB.ID, DeleteBotOptions{
		Mode:               DeleteHard,
		AllowOrphanArchive: true,
	})
	if err != nil {
		t.Fatalf("HardDelete last botB with AllowOrphanArchive failed: %v", err)
	}
	if !orphanRes.OrphanArchived || !orphanRes.BotArchived {
		t.Fatalf("expected OrphanArchived=true for bot with swarm/mailbox audit, got %+v", orphanRes)
	}

	// Original name "swarm-receiver" must be immediately reusable.
	recreated, err := svc.Create(ctx, CreateBotInput{Name: "swarm-receiver"})
	if err != nil || recreated.ID == botB.ID {
		t.Fatalf("expected original name freed after tombstone delete, got %+v err=%v", recreated, err)
	}
}

func TestBotPausedAndEnabledRemainSynchronizedAcrossAllMutations(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	homeDir := newTempElloHome(t)

	svc, err := NewService(db, homeDir, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// Create with paused=true syncs enabled=false.
	b, err := svc.Create(ctx, CreateBotInput{
		Name:   "pause-sync-bot",
		Paused: boolPtr(true),
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !b.Paused || b.Enabled {
		t.Fatalf("expected paused=true enabled=false on create, got paused=%v enabled=%v", b.Paused, b.Enabled)
	}

	// Resume sets paused=false and enabled=true.
	resumed, err := svc.Resume(ctx, b.ID, &b.Revision)
	if err != nil || resumed.Paused || !resumed.Enabled {
		t.Fatalf("expected paused=false enabled=true after Resume, got %+v err=%v", resumed, err)
	}

	// Pause sets paused=true and enabled=false.
	paused, err := svc.Pause(ctx, b.ID, &resumed.Revision)
	if err != nil || !paused.Paused || paused.Enabled {
		t.Fatalf("expected paused=true enabled=false after Pause, got %+v err=%v", paused, err)
	}

	// Update via Enabled=true syncs Paused=false.
	viaEnabled, err := svc.Update(ctx, b.ID, UpdateBotInput{
		ExpectedRevision: paused.Revision,
		Enabled:          boolPtr(true),
	})
	if err != nil || viaEnabled.Paused || !viaEnabled.Enabled {
		t.Fatalf("expected Update(Enabled=true) to sync Paused=false, got %+v err=%v", viaEnabled, err)
	}

	// Update via Paused=true syncs Enabled=false.
	viaPaused, err := svc.Update(ctx, b.ID, UpdateBotInput{
		ExpectedRevision: viaEnabled.Revision,
		Paused:           boolPtr(true),
	})
	if err != nil || !viaPaused.Paused || viaPaused.Enabled {
		t.Fatalf("expected Update(Paused=true) to sync Enabled=false, got %+v err=%v", viaPaused, err)
	}
}

func TestResetHomeSessionForceStopCancelsRunsClearsQueueArchivesBtwAndRevertsNeedsYouItems(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	homeDir := newTempElloHome(t)

	svc, err := NewService(db, homeDir, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	inboxSvc, err := inbox.NewService(db, nil)
	if err != nil {
		t.Fatalf("inbox.NewService: %v", err)
	}
	waiters := inbox.NewAskWaiterRegistry()
	svc.SetAskWaiters(waiters)

	var (
		cancelMu     sync.Mutex
		cancelledIDs []string
	)
	svc.SetRunCanceller(func(_ context.Context, sessionID string) error {
		cancelMu.Lock()
		cancelledIDs = append(cancelledIDs, sessionID)
		cancelMu.Unlock()
		return nil
	})

	b, err := svc.Create(ctx, CreateBotInput{Name: "force-reset-bot"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}
	oldHomeID := *b.HomeSessionID
	now := db.NowISO()

	// Seed a waiting_for_peer run to verify busy detection includes waiting_for_peer.
	peerRunID := constants.MustNewPrefixedID(constants.PrefixRun)
	if err := db.WriterQuery.Run.WithContext(ctx).Create(&model.Run{
		ID:          peerRunID,
		SessionID:   oldHomeID,
		BotID:       b.ID,
		HarnessID:   "native",
		Status:      "waiting_for_peer",
		TriggerKind: "user",
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("seed waiting_for_peer run: %v", err)
	}

	// ForceStop=false must reject waiting_for_peer with ErrHomeSessionBusy (409).
	if _, err := svc.ResetHomeSession(ctx, b.ID, HomeSessionResetInput{ForceStop: false}); !errors.Is(err, ErrHomeSessionBusy) {
		t.Fatalf("expected ErrHomeSessionBusy for waiting_for_peer run, got %v", err)
	}

	// Seed pending run_queue_items on oldHomeID.
	queueID := constants.MustNewPrefixedID(constants.PrefixRunQueue)
	if err := db.WriterQuery.RunQueueItem.WithContext(ctx).Create(&model.RunQueueItem{
		ID:           queueID,
		SessionID:    oldHomeID,
		DeliveryMode: "queue",
		Status:       "queued",
		InputID:      constants.MustNewPrefixedID("inp_"),
		PayloadJSON:  `{"text":"queued follow up"}`,
		Position:     1,
		CreatedAt:    now,
		UpdatedAt:    now,
	}); err != nil {
		t.Fatalf("seed run_queue_item: %v", err)
	}

	// Seed an unarchived btw child thread forked from oldHomeID.
	btwID := constants.MustNewPrefixedID(constants.PrefixSession)
	if err := db.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID:                  btwID,
		SessionKind:         "btw",
		BotID:               b.ID,
		HarnessID:           "native",
		ForkedFromSessionID: &oldHomeID,
		Ephemeral:           1,
		Title:               "Side exploration",
		Revision:            1,
		CreatedAt:           now,
		UpdatedAt:           now,
	}); err != nil {
		t.Fatalf("seed btw session: %v", err)
	}

	// Seed a pending choice inbox item + linked needs_you work item.
	inbID := constants.MustNewPrefixedID(constants.PrefixInboxItem)
	if _, err := inboxSvc.CreateItem(ctx, inbox.CreateItemInput{
		ID:        inbID,
		Kind:      inbox.KindChoice,
		BotID:     b.ID,
		SessionID: &oldHomeID,
		RunID:     &peerRunID,
		Title:     "Which deployment target?",
		Payload:   json.RawMessage(`{"question":"Which deployment target?","options":[{"id":"opt_1","label":"Staging"}]}`),
	}); err != nil {
		t.Fatalf("CreateItem: %v", err)
	}
	itemID := constants.MustNewPrefixedID(constants.PrefixWorkItem)
	if err := db.WriterQuery.WorkItem.WithContext(ctx).Create(&model.WorkItem{
		ID:         itemID,
		OwnerBotID: b.ID,
		SessionID:  &oldHomeID,
		Title:      "Deploy service",
		Status:     "needs_you",
		Priority:   "p1",
		Revision:   1,
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		t.Fatalf("seed work_item: %v", err)
	}
	linkID := constants.MustNewPrefixedID(constants.PrefixWorkItemLink)
	if err := db.WriterQuery.WorkItemLink.WithContext(ctx).Create(&model.WorkItemLink{
		ID:          linkID,
		ItemID:      itemID,
		LinkKind:    "inbox_item",
		TargetRef:   inbID,
		InboxItemID: &inbID,
		Label:       "Which deployment target?",
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("seed work_item_link: %v", err)
	}

	res, err := svc.ResetHomeSession(ctx, b.ID, HomeSessionResetInput{ForceStop: true})
	if err != nil {
		t.Fatalf("ResetHomeSession(ForceStop=true): %v", err)
	}
	if res.ArchivedSessionID != oldHomeID || res.Session.ID == oldHomeID {
		t.Fatalf("unexpected reset result: %+v", res)
	}

	// Verify RunCanceller hook invoked for oldHomeID and btwID.
	cancelMu.Lock()
	gotCancelled := append([]string(nil), cancelledIDs...)
	cancelMu.Unlock()
	if len(gotCancelled) != 2 || gotCancelled[0] != oldHomeID || gotCancelled[1] != btwID {
		t.Fatalf("expected RunCanceller called on [%s, %s], got %v", oldHomeID, btwID, gotCancelled)
	}

	// Verify waiting_for_peer run cancelled.
	runAfter, err := db.ReaderQuery.Run.WithContext(ctx).Where(db.ReaderQuery.Run.ID.Eq(peerRunID)).First()
	if err != nil || runAfter.Status != "cancelled" {
		t.Fatalf("expected waiting_for_peer run cancelled, got %+v err=%v", runAfter, err)
	}

	// Verify run_queue_items cleared.
	remQueue, err := db.ReaderQuery.RunQueueItem.WithContext(ctx).Where(db.ReaderQuery.RunQueueItem.SessionID.Eq(oldHomeID)).Count()
	if err != nil || remQueue != 0 {
		t.Fatalf("expected 0 remaining run_queue_items, got %d err=%v", remQueue, err)
	}

	// Verify btw child thread archived.
	btwAfter, err := db.ReaderQuery.Session.WithContext(ctx).Where(db.ReaderQuery.Session.ID.Eq(btwID)).First()
	if err != nil || btwAfter.ArchivedAt == nil {
		t.Fatalf("expected btw child thread archived, got %+v err=%v", btwAfter, err)
	}

	// Verify linked needs_you work item reverted to in_progress with system comment.
	wiAfter, err := db.ReaderQuery.WorkItem.WithContext(ctx).Where(db.ReaderQuery.WorkItem.ID.Eq(itemID)).First()
	if err != nil || wiAfter.Status != "in_progress" {
		t.Fatalf("expected needs_you work item reverted to in_progress, got %+v err=%v", wiAfter, err)
	}
	comments, err := db.ReaderQuery.WorkItemComment.WithContext(ctx).Where(db.ReaderQuery.WorkItemComment.ItemID.Eq(itemID)).Find()
	if err != nil || len(comments) != 1 || comments[0].AuthorKind != "system" || comments[0].Body != homeResetSystemComment {
		t.Fatalf("expected system comment %q, got %+v err=%v", homeResetSystemComment, comments, err)
	}
}

func TestUnreadSessionCountAndFolderMarkReadExcludeMutedSessions(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	homeDir := newTempElloHome(t)

	svc, err := NewService(db, homeDir, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	folderSvc, err := NewFolderService(db)
	if err != nil {
		t.Fatalf("NewFolderService: %v", err)
	}

	b, err := svc.Create(ctx, CreateBotInput{Name: "unread-filter-bot"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}
	f, err := folderSvc.CreateFolder(ctx, CreateBotFolderInput{
		Name:   "Ops",
		BotIDs: []string{b.ID},
	})
	if err != nil {
		t.Fatalf("CreateFolder: %v", err)
	}

	now := db.NowISO()
	unmutedID := constants.MustNewPrefixedID(constants.PrefixSession)
	mutedID := constants.MustNewPrefixedID(constants.PrefixSession)
	for _, s := range []*model.Session{
		{
			ID:          unmutedID,
			SessionKind: "project",
			BotID:       b.ID,
			HarnessID:   "native",
			Title:       "Active Unmuted",
			LatestSeq:   8,
			LastReadSeq: 0,
			Muted:       0,
			Revision:    1,
			CreatedAt:   now,
			UpdatedAt:   now,
		},
		{
			ID:          mutedID,
			SessionKind: "project",
			BotID:       b.ID,
			HarnessID:   "native",
			Title:       "Quiet Muted",
			LatestSeq:   12,
			LastReadSeq: 0,
			Muted:       1,
			Revision:    1,
			CreatedAt:   now,
			UpdatedAt:   now,
		},
	} {
		if err := db.WriterQuery.Session.WithContext(ctx).Create(s); err != nil {
			t.Fatalf("seed session %s: %v", s.ID, err)
		}
	}

	view, err := svc.Get(ctx, b.ID)
	if err != nil {
		t.Fatalf("Get bot: %v", err)
	}
	if view.RuntimeSummary.UnreadSessionCount != 1 {
		t.Fatalf("expected UnreadSessionCount=1 (excluding muted session), got %d", view.RuntimeSummary.UnreadSessionCount)
	}

	markRes, err := folderSvc.MarkAllRead(ctx, f.ID)
	if err != nil || markRes.MarkedSessionCount != 1 {
		t.Fatalf("expected MarkAllRead MarkedSessionCount=1, got %+v err=%v", markRes, err)
	}

	mutedAfter, err := db.ReaderQuery.Session.WithContext(ctx).Where(db.ReaderQuery.Session.ID.Eq(mutedID)).First()
	if err != nil || mutedAfter.LastReadSeq != 0 {
		t.Fatalf("expected muted session LastReadSeq untouched (0), got %+v err=%v", mutedAfter, err)
	}
	viewAfter, err := svc.Get(ctx, b.ID)
	if err != nil || viewAfter.RuntimeSummary.UnreadSessionCount != 0 {
		t.Fatalf("expected UnreadSessionCount=0 after marking unmuted session read, got %+v err=%v", viewAfter, err)
	}
}

func TestBotRuntimeSummarySessionCountAndQueuedRun(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	homeDir := newTempElloHome(t)

	svc, err := NewService(db, homeDir, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	b, err := svc.Create(ctx, CreateBotInput{Name: "summary-count-bot"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}
	// Newly created Bot starts with 1 non-archived non-ephemeral session (its home session).
	if b.RuntimeSummary.SessionCount != 1 {
		t.Fatalf("expected initial SessionCount=1 (home session), got %d", b.RuntimeSummary.SessionCount)
	}

	now := db.NowISO()
	archivedAt := now
	projSessID := constants.MustNewPrefixedID(constants.PrefixSession)
	ephemSessID := constants.MustNewPrefixedID(constants.PrefixSession)
	archSessID := constants.MustNewPrefixedID(constants.PrefixSession)
	for _, s := range []*model.Session{
		{
			ID: projSessID, SessionKind: "project", BotID: b.ID, HarnessID: "native",
			Title: "Active Project", Ephemeral: 0, Revision: 1, CreatedAt: now, UpdatedAt: now,
		},
		{
			ID: ephemSessID, SessionKind: "btw", BotID: b.ID, HarnessID: "native",
			Title: "Ephemeral Btw", Ephemeral: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
		},
		{
			ID: archSessID, SessionKind: "project", BotID: b.ID, HarnessID: "native",
			Title: "Archived Project", Ephemeral: 0, ArchivedAt: &archivedAt, Revision: 1, CreatedAt: now, UpdatedAt: now,
		},
	} {
		if err := db.WriterQuery.Session.WithContext(ctx).Create(s); err != nil {
			t.Fatalf("seed session %s: %v", s.ID, err)
		}
	}

	// Seed a queued run to confirm active_run_count aligns with live predicate (includes queued).
	runID := constants.MustNewPrefixedID(constants.PrefixRun)
	if err := db.WriterQuery.Run.WithContext(ctx).Create(&model.Run{
		ID: runID, SessionID: projSessID, BotID: b.ID, HarnessID: "native", Status: "queued",
		TriggerKind: "user", CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed queued run: %v", err)
	}

	view, err := svc.Get(ctx, b.ID)
	if err != nil {
		t.Fatalf("Get bot: %v", err)
	}
	// home + active project = 2 (excludes ephemeral btw and archived project).
	if view.RuntimeSummary.SessionCount != 2 {
		t.Fatalf("expected SessionCount=2, got %d", view.RuntimeSummary.SessionCount)
	}
	if view.RuntimeSummary.ActiveRunCount != 1 {
		t.Fatalf("expected ActiveRunCount=1 (including queued run), got %d", view.RuntimeSummary.ActiveRunCount)
	}
}

func TestResetHomeSessionContextBreakdownSerializesNull(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	homeDir := newTempElloHome(t)

	svc, err := NewService(db, homeDir, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	b, err := svc.Create(ctx, CreateBotInput{Name: "reset-breakdown-bot"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}

	resetRes, err := svc.ResetHomeSession(ctx, b.ID, HomeSessionResetInput{})
	if err != nil {
		t.Fatalf("ResetHomeSession: %v", err)
	}
	if resetRes.Session.Context.Breakdown != nil {
		t.Fatalf("expected Session.Context.Breakdown=nil, got %+v", resetRes.Session.Context.Breakdown)
	}

	raw, err := json.Marshal(resetRes)
	if err != nil {
		t.Fatalf("json.Marshal resetRes: %v", err)
	}
	var decoded struct {
		Session struct {
			Context map[string]json.RawMessage `json:"context"`
		} `json:"session"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal resetRes: %v", err)
	}
	if got := string(decoded.Session.Context["breakdown"]); got != "null" {
		t.Fatalf("expected session.context.breakdown JSON to be null, got %s", got)
	}
}

func TestHardDeleteReassignsEventWaitsAndConnectorRoutes(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	homeDir := newTempElloHome(t)

	svc, err := NewService(db, homeDir, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	botA, err := svc.Create(ctx, CreateBotInput{Name: "reassign-src"})
	if err != nil {
		t.Fatalf("Create botA: %v", err)
	}
	botB, err := svc.Create(ctx, CreateBotInput{Name: "reassign-dst"})
	if err != nil {
		t.Fatalf("Create botB: %v", err)
	}
	now := db.NowISO()
	connID := constants.MustNewPrefixedID(constants.PrefixConnector)
	if err := db.WriterQuery.Connector.WithContext(ctx).Create(&model.Connector{
		ID: connID, Kind: "feishu", Name: "Feishu Test", Enabled: 1,
		ConfigJSON: "{}", ConnectionState: "connected", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed connector: %v", err)
	}
	sessA1 := constants.MustNewPrefixedID(constants.PrefixSession)
	sessA2 := constants.MustNewPrefixedID(constants.PrefixSession)
	sessB1 := constants.MustNewPrefixedID(constants.PrefixSession)
	for _, s := range []*model.Session{
		{ID: sessA1, SessionKind: "project", BotID: botA.ID, HarnessID: "native", Title: "A1", Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: sessA2, SessionKind: "project", BotID: botA.ID, HarnessID: "native", Title: "A2", Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: sessB1, SessionKind: "project", BotID: botB.ID, HarnessID: "native", Title: "B1", Revision: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterQuery.Session.WithContext(ctx).Create(s); err != nil {
			t.Fatalf("seed session %s: %v", s.ID, err)
		}
	}

	waitID := constants.MustNewPrefixedID(constants.PrefixEventWait)
	if err := db.WriterQuery.EventWait.WithContext(ctx).Create(&model.EventWait{
		ID: waitID, WaitKind: "timer", TargetBotID: botA.ID, TargetSessionID: &sessA1,
		State: "active", CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed event_wait: %v", err)
	}
	for _, r := range []*model.ConnectorRoute{
		{ConnectorID: connID, PeerID: "peer_unique", BotID: botA.ID, ActiveSessionID: sessA1, UpdatedAt: now},
		{ConnectorID: connID, PeerID: "peer_shared", BotID: botA.ID, ActiveSessionID: sessA2, UpdatedAt: now},
		{ConnectorID: connID, PeerID: "peer_shared", BotID: botB.ID, ActiveSessionID: sessB1, UpdatedAt: now},
	} {
		if err := db.WriterQuery.ConnectorRoute.WithContext(ctx).Create(r); err != nil {
			t.Fatalf("seed connector_route %s/%s: %v", r.PeerID, r.BotID, err)
		}
	}

	delRes, err := svc.Delete(ctx, botA.ID, DeleteBotOptions{
		Mode:            DeleteHard,
		ReassignToBotID: strPtr(botB.ID),
	})
	if err != nil || !delRes.HardDeleted {
		t.Fatalf("hard delete botA with reassign: (%+v, %v)", delRes, err)
	}

	ewRow, err := db.ReaderQuery.EventWait.WithContext(ctx).Where(db.ReaderQuery.EventWait.ID.Eq(waitID)).First()
	if err != nil || ewRow.TargetBotID != botB.ID {
		t.Fatalf("expected event_wait reassigned to %s, got (%+v, %v)", botB.ID, ewRow, err)
	}
	cr := db.ReaderQuery.ConnectorRoute
	uniqueRoute, err := cr.WithContext(ctx).Where(cr.ConnectorID.Eq(connID), cr.PeerID.Eq("peer_unique"), cr.BotID.Eq(botB.ID)).First()
	if err != nil || uniqueRoute.ActiveSessionID != sessA1 {
		t.Fatalf("expected non-colliding connector_route transferred to botB -> %s, got (%+v, %v)", sessA1, uniqueRoute, err)
	}
	sharedRoute, err := cr.WithContext(ctx).Where(cr.ConnectorID.Eq(connID), cr.PeerID.Eq("peer_shared"), cr.BotID.Eq(botB.ID)).First()
	if err != nil || sharedRoute.ActiveSessionID != sessB1 {
		t.Fatalf("expected existing botB connector_route preserved -> %s, got (%+v, %v)", sessB1, sharedRoute, err)
	}
}

func TestArchivedBotNameReuseUnarchiveConflictAndPreservedOrphanName(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	homeDir := newTempElloHome(t)

	svc, err := NewService(db, homeDir, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	bot1, err := svc.Create(ctx, CreateBotInput{Name: "ReusableBot"})
	if err != nil {
		t.Fatalf("Create bot1: %v", err)
	}
	if _, err := svc.Delete(ctx, bot1.ID, DeleteBotOptions{Mode: DeleteArchive}); err != nil {
		t.Fatalf("archive bot1: %v", err)
	}

	// Active partial unique index releases name_key immediately upon archive.
	bot2, err := svc.Create(ctx, CreateBotInput{Name: "reusablebot"})
	if err != nil || bot2.ID == bot1.ID {
		t.Fatalf("expected archived bot name immediately reusable, got (%+v, %v)", bot2, err)
	}

	// Unarchiving bot1 while bot2 owns the active name_key must return errno.Conflict.
	if _, err := svc.Unarchive(ctx, bot1.ID, nil); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected errno.Conflict on Unarchive collision, got %v", err)
	}

	// Once bot2 is archived, unarchiving bot1 succeeds cleanly.
	if _, err := svc.Delete(ctx, bot2.ID, DeleteBotOptions{Mode: DeleteArchive}); err != nil {
		t.Fatalf("archive bot2: %v", err)
	}
	restored, err := svc.Unarchive(ctx, bot1.ID, nil)
	if err != nil || restored.ArchivedAt != nil || restored.Name != "ReusableBot" {
		t.Fatalf("expected bot1 restored with original name, got (%+v, %v)", restored, err)
	}

	// Orphan-archiving a bot with historical runs preserves its original Name/NameKey
	// without renaming to "deleted-..." and still allows reusing the same name.
	now := db.NowISO()
	if err := db.WriterQuery.Run.WithContext(ctx).Create(&model.Run{
		ID: constants.MustNewPrefixedID(constants.PrefixRun), SessionID: *bot1.HomeSessionID,
		BotID: bot1.ID, HarnessID: "native", Status: "completed", TriggerKind: "user", CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed audit run: %v", err)
	}
	orphanRes, err := svc.Delete(ctx, bot1.ID, DeleteBotOptions{Mode: DeleteHard, AllowOrphanArchive: true})
	if err != nil || !orphanRes.OrphanArchived {
		t.Fatalf("orphan archive bot1: (%+v, %v)", orphanRes, err)
	}
	rawBot1, err := db.ReaderQuery.Bot.WithContext(ctx).Where(db.ReaderQuery.Bot.ID.Eq(bot1.ID)).First()
	if err != nil || rawBot1.Name != "ReusableBot" || rawBot1.NameKey != "reusablebot" {
		t.Fatalf("expected orphan-archived bot to retain original name/name_key, got (%+v, %v)", rawBot1, err)
	}
	bot3, err := svc.Create(ctx, CreateBotInput{Name: "ReusableBot"})
	if err != nil || bot3.ID == bot1.ID {
		t.Fatalf("expected name reusable after orphan archive, got (%+v, %v)", bot3, err)
	}
}
