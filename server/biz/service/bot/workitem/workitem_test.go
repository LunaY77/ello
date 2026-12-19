package workitem_test

import (
	"context"
	"errors"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type testFixture struct {
	db     *dal.DBPair
	svc    *workitem.Service
	inbSvc *inbox.Service
	botA   string
	botB   string
	botC   string
	sessA  string
	sessB  string
	sessC  string
}

func newTestFixture(t *testing.T) *testFixture {
	t.Helper()
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	seedBot := func(id, name, nameKey, sessID string) {
		t.Helper()
		if err := db.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
			ID:                    id,
			Name:                  name,
			NameKey:               nameKey,
			Role:                  "Tester",
			DefaultHarnessID:      "native",
			DefaultEffort:         "medium",
			DefaultPermissionMode: "accept_edits",
			ComputerTarget:        "local",
			WhoCanAsk:             "owner_only",
			Enabled:               1,
			Revision:              1,
			CreatedAt:             now,
			UpdatedAt:             now,
		}); err != nil {
			t.Fatalf("seed bot %s: %v", id, err)
		}
		if err := db.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
			ID:          sessID,
			SessionKind: "home",
			BotID:       id,
			HarnessID:   "native",
			Title:       name + " Home",
			Revision:    1,
			CreatedAt:   now,
			UpdatedAt:   now,
		}); err != nil {
			t.Fatalf("seed session %s: %v", sessID, err)
		}
	}

	seedBot("bot_alpha", "Alpha", "alpha", "sess_alpha")
	seedBot("bot_beta", "Beta", "beta", "sess_beta")
	seedBot("bot_gamma", "Gamma", "gamma", "sess_gamma")

	svc, err := workitem.NewService(db, "", nil)
	if err != nil {
		t.Fatalf("workitem.NewService: %v", err)
	}
	inbSvc, err := inbox.NewService(db, nil)
	if err != nil {
		t.Fatalf("inbox.NewService: %v", err)
	}
	return &testFixture{
		db:     db,
		svc:    svc,
		inbSvc: inbSvc,
		botA:   "bot_alpha",
		botB:   "bot_beta",
		botC:   "bot_gamma",
		sessA:  "sess_alpha",
		sessB:  "sess_beta",
		sessC:  "sess_gamma",
	}
}

func TestWorkItemCrossBotSharingAndReverseSwarmVisibility(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)

	scopeA := workitem.InternalCallerScope{RunID: "run_a", SessionID: fx.sessA, BotID: fx.botA}
	scopeB := workitem.InternalCallerScope{RunID: "run_b", SessionID: fx.sessB, BotID: fx.botB}
	scopeC := workitem.InternalCallerScope{RunID: "run_c", SessionID: fx.sessC, BotID: fx.botC}

	// 1. Alpha creates two items: itemShared (explicit share test) and itemSwarm (reverse swarm_tasks.work_item_id test).
	itemShared, err := fx.svc.InternalCreateItem(ctx, scopeA, workitem.CreateInput{
		OwnerBotID: fx.botA,
		Title:      "Shared Deliverable",
		SessionID:  &fx.sessA,
	})
	if err != nil {
		t.Fatalf("create itemShared: %v", err)
	}
	itemSwarm, err := fx.svc.InternalCreateItem(ctx, scopeA, workitem.CreateInput{
		OwnerBotID: fx.botA,
		Title:      "Swarm Review Deliverable",
		SessionID:  &fx.sessA,
	})
	if err != nil {
		t.Fatalf("create itemSwarm: %v", err)
	}

	// Seed a reverse swarm_tasks row pointing work_item_id -> itemSwarm assigned to Beta (forward work_items.swarm_task_id remains NULL).
	now := fx.db.NowISO()
	if err := fx.db.WriterQuery.SwarmTask.WithContext(ctx).Create(&model.SwarmTask{
		ID:                   "stask_rev_1",
		SwarmID:              "swm_rev_1",
		CoordinatorSessionID: fx.sessA,
		Title:                "Review itemSwarm",
		SpecJSON:             "{}",
		Status:               "running",
		AssignedBotID:        &fx.botB,
		AssignedSessionID:    &fx.sessB,
		OriginBotID:          &fx.botA,
		WorkItemID:           &itemSwarm.ID,
		Revision:             1,
		CreatedAt:            now,
		UpdatedAt:            now,
		MaxAttempts:          3,
		Depth:                1,
	}); err != nil {
		t.Fatalf("seed reverse swarm_task: %v", err)
	}

	// 2. Beta can READ itemSwarm via reverse swarm_tasks.work_item_id, appears in InternalListItems,
	//    but CANNOT write (update/comment/link) to itemSwarm.
	if detail, err := fx.svc.InternalGetItem(ctx, scopeB, itemSwarm.ID); err != nil || detail.ID != itemSwarm.ID {
		t.Fatalf("reverse swarm_tasks.work_item_id read failed: detail=%+v err=%v", detail, err)
	}
	listB, err := fx.svc.InternalListItems(ctx, scopeB, workitem.ListOptions{})
	if err != nil || len(listB.Items) != 1 || listB.Items[0].ID != itemSwarm.ID {
		t.Fatalf("expected Beta list to include itemSwarm only, got %+v err=%v", listB, err)
	}
	newTitle := "hijack"
	if _, err := fx.svc.InternalUpdateItem(ctx, scopeB, itemSwarm.ID, workitem.UpdateInput{
		ExpectedRevision: itemSwarm.Revision,
		Title:            &newTitle,
	}); !errors.Is(err, errno.WorkItemScopeForbidden) {
		t.Fatalf("reverse swarm read-only should reject update, got %v", err)
	}
	if _, err := fx.svc.InternalAddComment(ctx, scopeB, itemSwarm.ID, "hijack comment", nil); !errors.Is(err, errno.WorkItemScopeForbidden) {
		t.Fatalf("reverse swarm read-only should reject comment, got %v", err)
	}
	if _, err := fx.svc.InternalAddLink(ctx, scopeB, itemSwarm.ID, workitem.CreateLinkInput{
		LinkKind: workitem.LinkKindURL, TargetRef: "https://example.com",
	}); !errors.Is(err, errno.WorkItemScopeForbidden) {
		t.Fatalf("reverse swarm read-only should reject link, got %v", err)
	}

	// 3. Before sharing, Beta cannot read itemShared.
	if _, err := fx.svc.InternalGetItem(ctx, scopeB, itemShared.ID); !errors.Is(err, errno.WorkItemScopeForbidden) {
		t.Fatalf("expected WorkItemScopeForbidden before share, got %v", err)
	}

	// 4. Alpha shares itemShared with Beta (by Bot name) with default read access.
	shRead, err := fx.svc.InternalShareItem(ctx, scopeA, itemShared.ID, "beta", "")
	if err != nil || shRead.BotID != fx.botB || shRead.BotName != "Beta" || shRead.AccessLevel != workitem.ShareAccessRead {
		t.Fatalf("InternalShareItem read failed: %+v err=%v", shRead, err)
	}
	if detail, err := fx.svc.InternalGetItem(ctx, scopeB, itemShared.ID); err != nil || detail.ID != itemShared.ID {
		t.Fatalf("Beta read after share failed: %+v err=%v", detail, err)
	}
	// Beta can depend on a read-shared item when creating its own item.
	if _, err := fx.svc.InternalCreateItem(ctx, scopeB, workitem.CreateInput{
		OwnerBotID:       fx.botB,
		Title:            "Downstream depending on shared item",
		DependsOnItemIDs: []string{itemShared.ID},
	}); err != nil {
		t.Fatalf("expected Beta to depend on read-shared item, got %v", err)
	}
	// Beta STILL cannot update/comment/link/re-share on read-only share.
	if _, err := fx.svc.InternalUpdateItem(ctx, scopeB, itemShared.ID, workitem.UpdateInput{
		ExpectedRevision: itemShared.Revision + 1,
		Title:            &newTitle,
	}); !errors.Is(err, errno.WorkItemScopeForbidden) {
		t.Fatalf("read share should reject update, got %v", err)
	}
	if _, err := fx.svc.InternalShareItem(ctx, scopeB, itemShared.ID, "gamma", workitem.ShareAccessRead); !errors.Is(err, errno.WorkItemScopeForbidden) {
		t.Fatalf("read-only holder must not re-share item, got %v", err)
	}

	// 5. Upgrade Beta share to write -> Beta can now update, comment, and link.
	shWrite, err := fx.svc.InternalShareItem(ctx, scopeA, itemShared.ID, fx.botB, workitem.ShareAccessWrite)
	if err != nil || shWrite.AccessLevel != workitem.ShareAccessWrite {
		t.Fatalf("InternalShareItem write upgrade failed: %+v err=%v", shWrite, err)
	}
	cur, err := fx.svc.InternalGetItem(ctx, scopeB, itemShared.ID)
	if err != nil {
		t.Fatalf("InternalGetItem before write: %v", err)
	}
	updatedTitle := "Updated by Beta"
	upd, err := fx.svc.InternalUpdateItem(ctx, scopeB, itemShared.ID, workitem.UpdateInput{
		ExpectedRevision: cur.Revision,
		Title:            &updatedTitle,
	})
	if err != nil || upd.Title != updatedTitle {
		t.Fatalf("Beta write-share update failed: %+v err=%v", upd, err)
	}
	if _, err := fx.svc.InternalAddComment(ctx, scopeB, itemShared.ID, "Approved with write share", nil); err != nil {
		t.Fatalf("Beta write-share comment failed: %v", err)
	}
	if _, err := fx.svc.InternalAddLink(ctx, scopeB, itemShared.ID, workitem.CreateLinkInput{
		LinkKind: workitem.LinkKindURL, TargetRef: "https://example.com/pr/1", Label: "PR",
	}); err != nil {
		t.Fatalf("Beta write-share link failed: %v", err)
	}

	// 6. Unrelated Gamma remains strictly forbidden from both items.
	if _, err := fx.svc.InternalGetItem(ctx, scopeC, itemShared.ID); !errors.Is(err, errno.WorkItemScopeForbidden) {
		t.Fatalf("Gamma should not access itemShared, got %v", err)
	}
	if _, err := fx.svc.InternalGetItem(ctx, scopeC, itemSwarm.ID); !errors.Is(err, errno.WorkItemScopeForbidden) {
		t.Fatalf("Gamma should not access itemSwarm, got %v", err)
	}
}

func TestWorkItemOrphanNeedsYouGuardAndBlockedByLifecycle(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)

	upstream, err := fx.svc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: fx.botA,
		Title:      "Upstream dependency",
		Status:     workitem.StatusInProgress,
	})
	if err != nil {
		t.Fatalf("create upstream: %v", err)
	}
	downstream, err := fx.svc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID:       fx.botA,
		Title:            "Downstream task",
		Status:           workitem.StatusPlanned,
		DependsOnItemIDs: []string{upstream.ID},
	})
	if err != nil {
		t.Fatalf("create downstream: %v", err)
	}

	// 1. Orphan transition -> needs_you without any linked pending inbox card is rejected with 422 VALIDATION_ERROR.
	stNeedsYou := workitem.StatusNeedsYou
	_, err = fx.svc.UpdateItem(ctx, upstream.ID, workitem.UpdateInput{
		ExpectedRevision: upstream.Revision,
		Status:           &stNeedsYou,
	})
	if !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for orphan -> needs_you, got %v", err)
	}

	// 2. AskNeedsYou atomically creates pending inbox + link + transitions to needs_you.
	askRes, err := fx.svc.AskNeedsYou(ctx, upstream.ID, workitem.AskNeedsYouInput{
		ExpectedRevision: upstream.Revision,
		Question:         "Proceed with rollout?",
		Options: []inbox.ChoiceOption{
			{ID: "opt_1", Label: "Yes", Recommended: true},
			{ID: "opt_2", Label: "No"},
		},
	})
	if err != nil || askRes.Item.Status != workitem.StatusNeedsYou {
		t.Fatalf("AskNeedsYou failed: %+v err=%v", askRes, err)
	}

	// 3. Resolve the inbox card, move item back to in_progress, then attempting -> needs_you again fails (no pending card).
	if _, err := fx.inbSvc.Resolve(ctx, askRes.InboxItem.ID, inbox.ResolveInput{
		Decision: map[string]any{"decision": "selected", "selected_option_ids": []string{"opt_1"}},
	}); err != nil {
		t.Fatalf("resolve inbox item: %v", err)
	}
	stInProg := workitem.StatusInProgress
	progView, err := fx.svc.UpdateItem(ctx, upstream.ID, workitem.UpdateInput{
		ExpectedRevision: askRes.Item.Revision,
		Status:           &stInProg,
	})
	if err != nil {
		t.Fatalf("transition back to in_progress: %v", err)
	}
	if _, err := fx.svc.UpdateItem(ctx, upstream.ID, workitem.UpdateInput{
		ExpectedRevision: progView.Revision,
		Status:           &stNeedsYou,
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError after inbox card was resolved, got %v", err)
	}

	// 4. BLOCKED_BY projection: downstream is blocked while upstream != done, and clears automatically when upstream -> done.
	detailBefore, err := fx.svc.GetItem(ctx, downstream.ID)
	if err != nil || len(detailBefore.BlockedByItemIDs) != 1 || detailBefore.BlockedByItemIDs[0] != upstream.ID {
		t.Fatalf("expected downstream blocked_by=[%s], got %+v err=%v", upstream.ID, detailBefore, err)
	}
	stDone := workitem.StatusDone
	if _, err := fx.svc.UpdateItem(ctx, upstream.ID, workitem.UpdateInput{
		ExpectedRevision: progView.Revision,
		Status:           &stDone,
	}); err != nil {
		t.Fatalf("mark upstream done: %v", err)
	}
	detailAfter, err := fx.svc.GetItem(ctx, downstream.ID)
	if err != nil || len(detailAfter.BlockedByItemIDs) != 0 {
		t.Fatalf("expected downstream blocked_by to clear after upstream done, got %+v err=%v", detailAfter, err)
	}
	listAfter, err := fx.svc.ListItems(ctx, workitem.ListOptions{OwnerBotID: &fx.botA})
	if err != nil {
		t.Fatalf("ListItems after upstream done: %v", err)
	}
	for _, it := range listAfter.Items {
		if it.ID == downstream.ID && len(it.BlockedByItemIDs) != 0 {
			t.Fatalf("expected list blocked_by empty after upstream done, got %v", it.BlockedByItemIDs)
		}
	}
}
