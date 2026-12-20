package workitem_test

import (
	"context"
	"errors"
	"strings"
	"sync"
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

type recordingWakePort struct {
	mu       sync.Mutex
	requests []workitem.CommentWakeRequest
}

func (p *recordingWakePort) WakeSession(_ context.Context, req workitem.CommentWakeRequest) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests = append(p.requests, req)
	return nil
}

func (p *recordingWakePort) snapshot() []workitem.CommentWakeRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]workitem.CommentWakeRequest, len(p.requests))
	copy(out, p.requests)
	return out
}

func TestNeedsYouUnifiedLifecycleScopeAndGates(t *testing.T) {
	fx := newTestFixture(t)
	ctx := context.Background()

	wakePort := &recordingWakePort{}
	waiters := inbox.NewAskWaiterRegistry()
	fx.svc.SetCommentWakePort(wakePort)
	fx.svc.SetAskWaiters(waiters)

	// 1. 3-level hierarchy: root owned by botA -> child owned by botB -> grandchild owned by botC.
	// Root owner botA MUST have write scope to ask on the depth=3 grandchild!
	root, err := fx.svc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: fx.botA,
		SessionID:  &fx.sessA,
		Title:      "Root architecture rollout",
	})
	if err != nil {
		t.Fatalf("CreateItem root: %v", err)
	}
	child, err := fx.svc.CreateItem(ctx, workitem.CreateInput{
		ParentItemID: &root.ID,
		OwnerBotID:   fx.botB,
		SessionID:    &fx.sessB,
		Title:        "Child migration task",
	})
	if err != nil {
		t.Fatalf("CreateItem child: %v", err)
	}
	grandchild, err := fx.svc.CreateItem(ctx, workitem.CreateInput{
		ParentItemID: &child.ID,
		OwnerBotID:   fx.botC,
		SessionID:    &fx.sessC,
		Title:        "Grandchild schema check",
	})
	if err != nil || grandchild.Depth != 3 {
		t.Fatalf("CreateItem grandchild: %+v err=%v", grandchild, err)
	}

	callerA := workitem.InternalCallerScope{
		BotID:     fx.botA,
		SessionID: fx.sessA,
		RunID:     "run_root_a",
	}
	waitCh1 := waiters.Register("inb_pre_1")
	defer waiters.Discard("inb_pre_1")
	ask1, err := fx.svc.AskOnWorkItem(ctx, callerA, workitem.AskOnWorkItemInput{
		PreInboxItemID: "inb_pre_1",
		ItemID:         &grandchild.ID,
		Question:       "Use strict schema check?",
		Options: []workitem.AskOption{
			{ID: "opt_1", Label: "Strict", Recommended: true},
			{ID: "opt_2", Label: "Lenient"},
		},
	}, waiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem by ancestor root owner on depth=3 grandchild failed: %v", err)
	}
	if ask1.Item.Status != workitem.StatusNeedsYou || ask1.Item.ActiveAsk == nil || ask1.Comment.Kind != workitem.CommentKindAsk {
		t.Fatalf("unexpected ask1 result: %+v", ask1)
	}

	// 2. Second AskOnWorkItem on the same grandchild supersedes ask1 and wakes waitCh1 with nil.
	ask2, err := fx.svc.AskOnWorkItem(ctx, callerA, workitem.AskOnWorkItemInput{
		ItemID:   &grandchild.ID,
		Question: "Describe target constraint freely",
		Options:  []workitem.AskOption{}, // open-ended: zero preset options!
	}, waiters)
	if err != nil {
		t.Fatalf("second AskOnWorkItem (open-ended) failed: %v", err)
	}
	if len(ask2.Item.ActiveAsk.Options) != 0 {
		t.Fatalf("expected open-ended options=[] without Approve/Deny injection, got %+v", ask2.Item.ActiveAsk.Options)
	}
	select {
	case supersededRes := <-waitCh1:
		if supersededRes != nil {
			t.Fatalf("expected nil superseded wake signal on waitCh1, got %+v", supersededRes)
		}
	default:
		t.Fatalf("expected superseded ask waiter waitCh1 to be woken immediately")
	}

	// 3. Plain comment (Plain=true) keeps status=needs_you and does NOT wake CommentWakePort.
	plainCmt, err := fx.svc.AddComment(ctx, grandchild.ID, workitem.CreateCommentInput{
		AuthorKind: workitem.CommentAuthorUser,
		Body:       "Side note: check foreign keys too",
		Plain:      true,
	})
	if err != nil || plainCmt.Kind != workitem.CommentKindComment {
		t.Fatalf("AddComment plain=true failed: %+v err=%v", plainCmt, err)
	}
	if len(wakePort.snapshot()) != 0 {
		t.Fatalf("plain=true comment must NOT wake session, got %+v", wakePort.snapshot())
	}
	gcAfterPlain, err := fx.svc.GetItem(ctx, grandchild.ID)
	if err != nil || gcAfterPlain.Status != workitem.StatusNeedsYou || gcAfterPlain.ActiveAsk == nil {
		t.Fatalf("expected grandchild still needs_you after plain comment, got %+v err=%v", gcAfterPlain, err)
	}

	// 4. Cold answer via AddComment (no live waiter registered for ask2) marks ask2 answered,
	// resolves inbox card, restores status=in_progress, and dispatches cold wake bundling the plain note!
	ansCmt, err := fx.svc.AddComment(ctx, grandchild.ID, workitem.CreateCommentInput{
		AuthorKind:   workitem.CommentAuthorUser,
		Body:         "Enforce ON DELETE CASCADE across child links",
		ReplyToAskID: &ask2.Comment.ID,
		Waiters:      waiters,
	})
	if err != nil {
		t.Fatalf("AddComment answer open-ended ask failed: %v", err)
	}
	if ansCmt.Kind != workitem.CommentKindAnswer || ansCmt.ReplyToCommentID == nil || *ansCmt.ReplyToCommentID != ask2.Comment.ID {
		t.Fatalf("unexpected answer comment view: %+v", ansCmt)
	}
	wakes := wakePort.snapshot()
	if len(wakes) != 1 || !strings.Contains(wakes[0].Text, "Side note: check foreign keys too") || !strings.Contains(wakes[0].Text, "Enforce ON DELETE CASCADE") {
		t.Fatalf("expected 1 cold wake bundling plain note + answer, got %+v", wakes)
	}
	gcAfterAns, err := fx.svc.GetItem(ctx, grandchild.ID)
	if err != nil || gcAfterAns.Status != workitem.StatusInProgress || gcAfterAns.ActiveAsk != nil {
		t.Fatalf("expected grandchild back to in_progress with nil ActiveAsk, got %+v err=%v", gcAfterAns, err)
	}
	commentsPage, err := fx.svc.ListComments(ctx, grandchild.ID, "", 50)
	if err != nil {
		t.Fatalf("ListComments grandchild: %v", err)
	}
	var seenSuperseded, seenAnswered bool
	for _, c := range commentsPage.Items {
		if c.ID == ask1.Comment.ID && c.Ask != nil && c.Ask.State == workitem.AskStateSuperseded {
			seenSuperseded = true
		}
		if c.ID == ask2.Comment.ID && c.Ask != nil && c.Ask.State == workitem.AskStateAnswered {
			seenAnswered = true
		}
	}
	if !seenSuperseded || !seenAnswered {
		t.Fatalf("expected ask1=superseded and ask2=answered in timeline comments, got %+v", commentsPage.Items)
	}

	// 5. Repeat answer on already-answered ask2 returns 409 InboxAlreadyResolved.
	_, dupErr := fx.svc.AddComment(ctx, grandchild.ID, workitem.CreateCommentInput{
		AuthorKind:   workitem.CommentAuthorUser,
		Body:         "Duplicate answer",
		ReplyToAskID: &ask2.Comment.ID,
	})
	if !errors.Is(dupErr, errno.InboxAlreadyResolved) {
		t.Fatalf("expected InboxAlreadyResolved on repeat answer, got %v", dupErr)
	}

	// 6. AskOnWorkItem WITHOUT ItemID auto-creates a new bound WorkItem, and ResolveChoiceInbox
	// runs the exact same unified transaction + hot waiter wakeup; cancelling voids open asks.
	waitChAuto := waiters.Register("inb_auto_1")
	defer waiters.Discard("inb_auto_1")
	autoAsk, err := fx.svc.AskOnWorkItem(ctx, callerA, workitem.AskOnWorkItemInput{
		PreInboxItemID: "inb_auto_1",
		Question:       "Approve release window?",
		Options: []workitem.AskOption{
			{ID: "opt_1", Label: "Tonight"},
			{ID: "opt_2", Label: "Tomorrow"},
		},
	}, waiters)
	if err != nil || autoAsk.Item.ID == "" || autoAsk.Item.Status != workitem.StatusNeedsYou {
		t.Fatalf("AskOnWorkItem auto-create failed: %+v err=%v", autoAsk, err)
	}
	if _, err := fx.svc.ResolveChoiceInbox(ctx, fx.inbSvc, autoAsk.InboxItem.ID, inbox.ResolveInput{
		Decision:   inbox.ChoiceResolutionDecision{Kind: "choice", SelectedOptionIDs: []string{"opt_2"}},
		DecidedVia: "app",
	}, waiters); err != nil {
		t.Fatalf("ResolveChoiceInbox failed: %v", err)
	}
	select {
	case hotRes := <-waitChAuto:
		if hotRes == nil || hotRes.Outcome != inbox.OutcomeSelected {
			t.Fatalf("expected hot waiter resolution on waitChAuto, got %+v", hotRes)
		}
	default:
		t.Fatalf("expected ResolveChoiceInbox to wake hot waiter")
	}

	// 7. Cancelling an upstream dependency unblocks downstream blocked_by_item_ids,
	// and cancelling an item with an open ask voids the ask & wakes its waiter.
	depUp, err := fx.svc.CreateItem(ctx, workitem.CreateInput{OwnerBotID: fx.botA, Title: "Optional upstream"})
	if err != nil {
		t.Fatalf("CreateItem depUp: %v", err)
	}
	depDown, err := fx.svc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID:       fx.botA,
		Title:            "Downstream item",
		DependsOnItemIDs: []string{depUp.ID},
	})
	if err != nil || len(depDown.BlockedByItemIDs) != 1 {
		t.Fatalf("expected depDown blocked by depUp, got %+v err=%v", depDown, err)
	}
	waitChCancel := waiters.Register("inb_cancel_1")
	defer waiters.Discard("inb_cancel_1")
	cancelAsk, err := fx.svc.AskOnWorkItem(ctx, callerA, workitem.AskOnWorkItemInput{
		PreInboxItemID: "inb_cancel_1",
		ItemID:         &depUp.ID,
		Question:       "Still needed?",
	}, waiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem on depUp: %v", err)
	}
	stCancelled := workitem.StatusCancelled
	if _, err := fx.svc.UpdateItem(ctx, depUp.ID, workitem.UpdateInput{
		ExpectedRevision: cancelAsk.Item.Revision,
		Status:           &stCancelled,
	}); err != nil {
		t.Fatalf("cancel depUp: %v", err)
	}
	select {
	case <-waitChCancel:
	default:
		t.Fatalf("expected cancelling work item to wake open ask waiter")
	}
	downAfterCancel, err := fx.svc.GetItem(ctx, depDown.ID)
	if err != nil || len(downAfterCancel.BlockedByItemIDs) != 0 {
		t.Fatalf("expected cancelled upstream to unblock downstream, got %+v err=%v", downAfterCancel, err)
	}

	// 8. Force done requires non-empty ForceReason; human AllowReopen allows done -> in_progress while non-human rejects it.
	stDone := workitem.StatusDone
	if _, err := fx.svc.UpdateItem(ctx, root.ID, workitem.UpdateInput{
		ExpectedRevision: root.Revision,
		Status:           &stDone,
		Force:            true,
	}); !errors.Is(err, errno.WorkItemGateFailed) {
		t.Fatalf("expected WorkItemGateFailed when Force=true without ForceReason, got %v", err)
	}
	forceReason := "Child tasks migrated to next sprint"
	forcedRoot, err := fx.svc.UpdateItem(ctx, root.ID, workitem.UpdateInput{
		ExpectedRevision: root.Revision,
		Status:           &stDone,
		Force:            true,
		ForceReason:      &forceReason,
	})
	if err != nil || forcedRoot.Status != workitem.StatusDone {
		t.Fatalf("expected forced done on root, got %+v err=%v", forcedRoot, err)
	}
	stInProg := workitem.StatusInProgress
	if _, err := fx.svc.UpdateItem(ctx, root.ID, workitem.UpdateInput{
		ExpectedRevision: forcedRoot.Revision,
		Status:           &stInProg,
		AllowReopen:      false,
	}); !errors.Is(err, errno.WorkItemIllegalTransition) {
		t.Fatalf("expected WorkItemIllegalTransition when AllowReopen=false, got %v", err)
	}
	reopenedRoot, err := fx.svc.UpdateItem(ctx, root.ID, workitem.UpdateInput{
		ExpectedRevision: forcedRoot.Revision,
		Status:           &stInProg,
		AllowReopen:      true,
	})
	if err != nil || reopenedRoot.Status != workitem.StatusInProgress || reopenedRoot.ClosedAt != nil {
		t.Fatalf("expected human AllowReopen=true to reopen root -> in_progress, got %+v err=%v", reopenedRoot, err)
	}

	// 9. Force done on a needs_you item MUST void open asks, close pending choice inbox items, and wake blocked waiters.
	waitChForceDone := waiters.Register("inb_force_done_1")
	defer waiters.Discard("inb_force_done_1")
	forceAsk, err := fx.svc.AskOnWorkItem(ctx, callerA, workitem.AskOnWorkItemInput{
		PreInboxItemID: "inb_force_done_1",
		ItemID:         &reopenedRoot.ID,
		Question:       "Need owner sign-off before forced close?",
		Options: []workitem.AskOption{
			{ID: "opt_1", Label: "Wait"},
			{ID: "opt_2", Label: "Close"},
		},
	}, waiters)
	if err != nil || forceAsk.Item.Status != workitem.StatusNeedsYou || forceAsk.Item.ActiveAsk == nil {
		t.Fatalf("AskOnWorkItem for force-done test failed: %+v err=%v", forceAsk, err)
	}
	forceCloseReason := "Owner overrode pending question"
	forcedClosed, err := fx.svc.UpdateItem(ctx, reopenedRoot.ID, workitem.UpdateInput{
		ExpectedRevision: forceAsk.Item.Revision,
		Status:           &stDone,
		Force:            true,
		ForceReason:      &forceCloseReason,
		Waiters:          waiters,
	})
	if err != nil || forcedClosed.Status != workitem.StatusDone || forcedClosed.ActiveAsk != nil || forcedClosed.PendingInboxCount != 0 {
		t.Fatalf("expected force-done to clear active_ask and pending_inbox_count, got %+v err=%v", forcedClosed, err)
	}
	select {
	case wakeRes := <-waitChForceDone:
		if wakeRes != nil {
			t.Fatalf("expected nil dismissed wake signal on force-done, got %+v", wakeRes)
		}
	default:
		t.Fatalf("expected force-done on needs_you item to immediately wake blocked waiter")
	}
	forceInb, err := fx.inbSvc.GetItem(ctx, forceAsk.InboxItem.ID)
	if err != nil || forceInb.State != inbox.StateIgnored {
		t.Fatalf("expected linked choice inbox item state=ignored after force-done, got %+v err=%v", forceInb, err)
	}

	// 10. Manual transition out of needs_you (e.g. needs_you -> in_progress) also voids open asks and wakes waiters,
	// and answering a preset option with identical label text in body deduplicates resolution_json.note.
	manualItem, err := fx.svc.CreateItem(ctx, workitem.CreateInput{OwnerBotID: fx.botA, Title: "Manual exit & dedup check"})
	if err != nil {
		t.Fatalf("CreateItem manualItem: %v", err)
	}
	waitChManual := waiters.Register("inb_manual_exit_1")
	defer waiters.Discard("inb_manual_exit_1")
	manualAsk, err := fx.svc.AskOnWorkItem(ctx, callerA, workitem.AskOnWorkItemInput{
		PreInboxItemID: "inb_manual_exit_1",
		ItemID:         &manualItem.ID,
		Question:       "Pick mode",
		Options:        []workitem.AskOption{{ID: "opt_1", Label: "Staging"}},
	}, waiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem manualAsk: %v", err)
	}
	manualExited, err := fx.svc.UpdateItem(ctx, manualItem.ID, workitem.UpdateInput{
		ExpectedRevision: manualAsk.Item.Revision,
		Status:           &stInProg,
		Waiters:          waiters,
	})
	if err != nil || manualExited.ActiveAsk != nil || manualExited.PendingInboxCount != 0 {
		t.Fatalf("expected manual exit from needs_you to void open ask, got %+v err=%v", manualExited, err)
	}
	select {
	case <-waitChManual:
	default:
		t.Fatalf("expected manual exit from needs_you to wake blocked waiter")
	}

	// Verify same-label body is deduplicated out of resolution_json.note.
	waitChDedup := waiters.Register("inb_dedup_note_1")
	defer waiters.Discard("inb_dedup_note_1")
	dedupAsk, err := fx.svc.AskOnWorkItem(ctx, callerA, workitem.AskOnWorkItemInput{
		PreInboxItemID: "inb_dedup_note_1",
		ItemID:         &manualItem.ID,
		Question:       "Choose deployment target",
		Options:        []workitem.AskOption{{ID: "opt_1", Label: "Staging", Recommended: true}},
	}, waiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem dedupAsk: %v", err)
	}
	dedupAns, err := fx.svc.AddComment(ctx, manualItem.ID, workitem.CreateCommentInput{
		AuthorKind:       workitem.CommentAuthorUser,
		Body:             "Staging",
		ReplyToAskID:     &dedupAsk.Comment.ID,
		SelectedOptionID: strPtr("opt_1"),
		Waiters:          waiters,
	})
	if err != nil || dedupAns.Body != "Staging" {
		t.Fatalf("expected deduplicated answer body 'Staging', got %+v err=%v", dedupAns, err)
	}
	select {
	case res := <-waitChDedup:
		detail := inbox.ExtractChoiceOutcomeDetail(res)
		if detail.SelectedLabel != "Staging" || detail.Note != "" {
			t.Fatalf("expected empty note when body duplicates option label, got %+v", detail)
		}
	default:
		t.Fatalf("expected dedup answer to wake waiter")
	}
}

func TestAttachmentUploadImageMagicByteVerification(t *testing.T) {
	ctx := context.Background()
	store, err := workitem.NewAttachmentStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAttachmentStore: %v", err)
	}

	pngMagic := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 13, 'I', 'H', 'D', 'R'}
	jpegMagic := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}
	gifMagic := []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;")
	webpMagic := []byte("RIFF\x1a\x00\x00\x00WEBPVP8 \x0e\x00\x00\x00")
	bmpMagic := []byte{'B', 'M', 0x36, 0x00, 0x00, 0x00}
	icoMagic := []byte{0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x10, 0x10}

	cases := []struct {
		name       string
		filename   string
		declaredCT string
		data       []byte
		wantMIME   string
	}{
		{"real png", "shot.png", "image/png", pngMagic, "image/png"},
		{"real jpeg", "photo.jpg", "image/jpeg", jpegMagic, "image/jpeg"},
		{"real gif", "anim.gif", "", gifMagic, "image/gif"},
		{"real webp", "hero.webp", "", webpMagic, "image/webp"},
		{"real bmp", "scan.bmp", "", bmpMagic, "image/bmp"},
		{"real ico", "fav.ico", "", icoMagic, "image/x-icon"},
		{"jpeg bytes with png ext uses real magic", "disguised.png", "image/png", jpegMagic, "image/jpeg"},
		{"spoofed png carrying plain text", "fake.png", "image/png", []byte("not really a png"), "application/octet-stream"},
		{"spoofed jpg carrying html", "fake.jpg", "image/jpeg", []byte("<html><script>alert(1)</script></html>"), "application/octet-stream"},
		{"spoofed png carrying svg", "fake.png", "image/png", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), "application/octet-stream"},
		{"spoofed bin declaring image/png", "payload.bin", "image/png", []byte{0x00, 0x01, 0x02, 0x03, 0x04}, "application/octet-stream"},
		{"svg ext with real png bytes stays downgraded", "icon.svg", "image/png", pngMagic, "application/octet-stream"},
		{"html ext stays downgraded", "page.html", "text/html", []byte("<h1>hi</h1>"), "application/octet-stream"},
		{"js ext stays downgraded", "app.js", "application/javascript", []byte("console.log(1)"), "application/octet-stream"},
		{"xml ext stays downgraded", "data.xml", "application/xml", []byte("<root/>"), "application/octet-stream"},
		{"plain text preserved", "notes.txt", "text/plain", []byte("hello world"), "text/plain; charset=utf-8"},
		{"markdown preserved", "readme.md", "", []byte("# Title\nbody"), "text/plain; charset=utf-8"},
		{"json preserved", "spec.json", "application/json", []byte(`{"ok":true}`), "application/json"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view, saveErr := store.Save(ctx, "witem_mime_test", tc.filename, tc.declaredCT, tc.data)
			if saveErr != nil {
				t.Fatalf("Save(%s): %v", tc.filename, saveErr)
			}
			if view.ContentType != tc.wantMIME {
				t.Fatalf("Save(%s) ContentType = %q, want %q", tc.filename, view.ContentType, tc.wantMIME)
			}
			readView, readErr := store.ReadBase64(ctx, "witem_mime_test", view.Filename)
			if readErr != nil {
				t.Fatalf("ReadBase64(%s): %v", view.Filename, readErr)
			}
			if readView.ContentType != tc.wantMIME {
				t.Fatalf("ReadBase64(%s) ContentType = %q, want %q", view.Filename, readView.ContentType, tc.wantMIME)
			}
		})
	}
}

func strPtr(v string) *string { return &v }
