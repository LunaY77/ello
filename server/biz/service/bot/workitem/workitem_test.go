package workitem_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

	// 1. Alpha creates two items: itemShared (explicit share test) and itemSwarm (reverse delegation_tasks.work_item_id test).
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

	// Seed a reverse delegation_tasks row pointing work_item_id -> itemSwarm assigned to Beta (forward work_items.swarm_task_id remains NULL).
	now := fx.db.NowISO()
	if err := fx.db.WriterQuery.DelegationTask.WithContext(ctx).Create(&model.DelegationTask{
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

	// 2. Beta can READ itemSwarm via reverse delegation_tasks.work_item_id, appears in InternalListItems,
	//    but CANNOT write (update/comment/link) to itemSwarm.
	if detail, err := fx.svc.InternalGetItem(ctx, scopeB, itemSwarm.ID); err != nil || detail.ID != itemSwarm.ID {
		t.Fatalf("reverse delegation_tasks.work_item_id read failed: detail=%+v err=%v", detail, err)
	}
	listB, err := fx.svc.InternalListItems(ctx, scopeB, workitem.ListOptions{})
	if err != nil || len(listB.Items) != 1 || listB.Items[0].ID != itemSwarm.ID {
		t.Fatalf("expected Beta list to include itemSwarm only, got %+v err=%v", listB, err)
	}
	newTitle := "hijack"
	if _, err := fx.svc.InternalUpdateItem(ctx, scopeB, itemSwarm.ID, workitem.UpdateInput{
		ExpectedRevision: itemSwarm.Revision,
		Title:            &newTitle,
	}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("reverse swarm read-only should reject update, got %v", err)
	}
	if _, err := fx.svc.InternalAddComment(ctx, scopeB, itemSwarm.ID, "hijack comment", nil); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("reverse swarm read-only should reject comment, got %v", err)
	}
	if _, err := fx.svc.InternalAddLink(ctx, scopeB, itemSwarm.ID, workitem.CreateLinkInput{
		LinkKind: workitem.LinkKindURL, TargetRef: "https://example.com",
	}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("reverse swarm read-only should reject link, got %v", err)
	}

	// 3. Before sharing, Beta cannot read itemShared.
	if _, err := fx.svc.InternalGetItem(ctx, scopeB, itemShared.ID); !errors.Is(err, errno.AuthForbidden) {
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
	// Beta STILL cannot update/comment/link/re-share on read-only share.
	if _, err := fx.svc.InternalUpdateItem(ctx, scopeB, itemShared.ID, workitem.UpdateInput{
		ExpectedRevision: itemShared.Revision + 1,
		Title:            &newTitle,
	}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("read share should reject update, got %v", err)
	}
	if _, err := fx.svc.InternalShareItem(ctx, scopeB, itemShared.ID, "gamma", workitem.ShareAccessRead); !errors.Is(err, errno.AuthForbidden) {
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
	if _, err := fx.svc.InternalGetItem(ctx, scopeC, itemShared.ID); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("Gamma should not access itemShared, got %v", err)
	}
	if _, err := fx.svc.InternalGetItem(ctx, scopeC, itemSwarm.ID); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("Gamma should not access itemSwarm, got %v", err)
	}
}

func TestWorkItemOrphanNeedsYouGuardAndFlatLifecycle(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)

	item, err := fx.svc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: fx.botA,
		Title:      "Flat work item",
		Status:     workitem.StatusInProgress,
	})
	if err != nil {
		t.Fatalf("create item: %v", err)
	}

	// 1. Orphan transition -> needs_you without any linked pending inbox card is rejected with 422 VALIDATION_ERROR.
	stNeedsYou := workitem.StatusNeedsYou
	_, err = fx.svc.UpdateItem(ctx, item.ID, workitem.UpdateInput{
		ExpectedRevision: item.Revision,
		Status:           &stNeedsYou,
	})
	if !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for orphan -> needs_you, got %v", err)
	}

	// 2. AskNeedsYou atomically creates pending inbox + link + transitions to needs_you.
	askRes, err := fx.svc.AskNeedsYou(ctx, item.ID, workitem.AskNeedsYouInput{
		ExpectedRevision: item.Revision,
		Question:         "Proceed with rollout?",
		Options: []inbox.ChoiceOption{
			{ID: "opt_1", Label: "Yes", Recommended: true},
			{ID: "opt_2", Label: "No"},
		},
	})
	if err != nil || askRes.Item.Status != workitem.StatusNeedsYou {
		t.Fatalf("AskNeedsYou failed: %+v err=%v", askRes, err)
	}

	// 3. waiting must not overwrite needs_you without force.
	stWaiting := workitem.StatusWaiting
	if _, err := fx.svc.UpdateItem(ctx, item.ID, workitem.UpdateInput{
		ExpectedRevision: askRes.Item.Revision,
		Status:           &stWaiting,
	}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected WorkItemIllegalTransition for needs_you -> waiting, got %v", err)
	}

	// 4. Resolve the inbox card, move item back to in_progress, then attempting -> needs_you again fails (no pending card).
	if _, err := fx.inbSvc.Resolve(ctx, askRes.InboxItem.ID, inbox.ResolveInput{
		Decision: map[string]any{"decision": "selected", "selected_option_ids": []string{"opt_1"}},
	}); err != nil {
		t.Fatalf("resolve inbox item: %v", err)
	}
	stInProg := workitem.StatusInProgress
	progView, err := fx.svc.UpdateItem(ctx, item.ID, workitem.UpdateInput{
		ExpectedRevision: askRes.Item.Revision,
		Status:           &stInProg,
	})
	if err != nil {
		t.Fatalf("transition back to in_progress: %v", err)
	}
	if _, err := fx.svc.UpdateItem(ctx, item.ID, workitem.UpdateInput{
		ExpectedRevision: progView.Revision,
		Status:           &stNeedsYou,
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError after inbox card was resolved, got %v", err)
	}

	stDone := workitem.StatusDone
	if _, err := fx.svc.UpdateItem(ctx, item.ID, workitem.UpdateInput{
		ExpectedRevision: progView.Revision,
		Status:           &stDone,
	}); err != nil {
		t.Fatalf("mark item done: %v", err)
	}
	detailAfter, err := fx.svc.GetItem(ctx, item.ID)
	if err != nil || detailAfter.Status != workitem.StatusDone {
		t.Fatalf("expected flat completed detail, got %+v err=%v", detailAfter, err)
	}
}

type recordingWakePort struct {
	mu       sync.Mutex
	requests []workitem.CommentWakeRequest
	nextRes  func(req workitem.CommentWakeRequest) (workitem.CommentWakeResult, error)
}

func (p *recordingWakePort) WakeSession(_ context.Context, req workitem.CommentWakeRequest) (workitem.CommentWakeResult, error) {
	p.mu.Lock()
	p.requests = append(p.requests, req)
	fn := p.nextRes
	p.mu.Unlock()
	if fn != nil {
		return fn(req)
	}
	return workitem.CommentWakeResult{SessionID: req.SessionID}, nil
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

	// 1. Flat WorkItems shared with write access allow collaborator Bot A to ask on Bot C's item.
	root, err := fx.svc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: fx.botA,
		SessionID:  &fx.sessA,
		Title:      "Root architecture rollout",
	})
	if err != nil {
		t.Fatalf("CreateItem root: %v", err)
	}
	grandchild, err := fx.svc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: fx.botC,
		SessionID:  &fx.sessC,
		Title:      "Shared schema check",
	})
	if err != nil || grandchild.ID == "" {
		t.Fatalf("CreateItem grandchild: %+v err=%v", grandchild, err)
	}
	if _, err := fx.svc.ShareWorkItem(ctx, grandchild.ID, fx.botA, workitem.ShareAccessWrite, &fx.botC); err != nil {
		t.Fatalf("ShareWorkItem: %v", err)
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
		t.Fatalf("AskOnWorkItem by write-shared bot failed: %v", err)
	}
	if ask1.Item.Status != workitem.StatusNeedsYou || ask1.Item.ActiveAsk == nil || ask1.Comment.Kind != workitem.CommentKindAsk {
		t.Fatalf("unexpected ask1 result: %+v", ask1)
	}

	// 2. Second AskOnWorkItem with explicit ReplaceInboxItemID supersedes ask1 and wakes waitCh1 with nil.
	ask2, err := fx.svc.AskOnWorkItem(ctx, callerA, workitem.AskOnWorkItemInput{
		ItemID:             &grandchild.ID,
		Question:           "Describe target constraint freely",
		Options:            []workitem.AskOption{}, // open-ended: zero preset options!
		ReplaceInboxItemID: &ask1.InboxItem.ID,
	}, waiters)
	if err != nil {
		t.Fatalf("second AskOnWorkItem (open-ended) failed: %v", err)
	}
	if ask2.ReplacedInboxItemID == nil || *ask2.ReplacedInboxItemID != ask1.InboxItem.ID {
		t.Fatalf("expected replaced_inbox_item_id=%q, got %v", ask1.InboxItem.ID, ask2.ReplacedInboxItemID)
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
	if !errors.Is(dupErr, errno.CollabAlreadyResolved) {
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

	// 7. Cancelling an item with an open ask voids the ask & wakes its waiter.
	depUp, err := fx.svc.CreateItem(ctx, workitem.CreateInput{OwnerBotID: fx.botA, Title: "Cancellable item"})
	if err != nil {
		t.Fatalf("CreateItem depUp: %v", err)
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

	// 8. Force done requires non-empty ForceReason; human AllowReopen allows done -> in_progress while non-human rejects it.
	stDone := workitem.StatusDone
	if _, err := fx.svc.UpdateItem(ctx, root.ID, workitem.UpdateInput{
		ExpectedRevision: root.Revision,
		Status:           &stDone,
		Force:            true,
	}); !errors.Is(err, errno.Conflict) {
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
	}); !errors.Is(err, errno.Conflict) {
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

func TestUserCommentWakeIncludesAttachmentsAndDownloadHint(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)

	wakePort := &recordingWakePort{}
	fx.svc.SetCommentWakePort(wakePort)

	item, err := fx.svc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: fx.botA,
		SessionID:  &fx.sessA,
		Title:      "Verify comment attachment wakeups",
		Status:     workitem.StatusInProgress,
	})
	if err != nil {
		t.Fatalf("CreateItem: %v", err)
	}

	// 1. User comment with text + uploaded API URI attachment must pass filename & CLI download hint.
	attURI := "/v1/items/" + item.ID + "/attachments/8f3a1b2c-thumb-test.png"
	if _, err := fx.svc.AddComment(ctx, item.ID, workitem.CreateCommentInput{
		AuthorKind:  workitem.CommentAuthorUser,
		Body:        "请看一下评论里的截图",
		Attachments: []string{attURI},
	}); err != nil {
		t.Fatalf("AddComment with text+attachment: %v", err)
	}

	wakes := wakePort.snapshot()
	if len(wakes) != 1 {
		t.Fatalf("expected 1 wake request, got %d", len(wakes))
	}
	wantCmd1 := "ello items attachment get " + item.ID + " 8f3a1b2c-thumb-test.png --out ./8f3a1b2c-thumb-test.png --json"
	if !strings.Contains(wakes[0].Text, "请看一下评论里的截图") ||
		!strings.Contains(wakes[0].Text, "Attachments: 8f3a1b2c-thumb-test.png") ||
		!strings.Contains(wakes[0].Text, wantCmd1) {
		t.Fatalf("unexpected wake text for comment with attachment:\n%s", wakes[0].Text)
	}

	// 2. Attachment-only comment (empty body) with multiple attachments (including duplicate & traversal input).
	if _, err := fx.svc.AddComment(ctx, item.ID, workitem.CreateCommentInput{
		AuthorKind: workitem.CommentAuthorUser,
		Body:       "",
		Attachments: []string{
			"/v1/items/" + item.ID + "/attachments/shot-a.png",
			"shot-a.png",
			"http://127.0.0.1:18421/v1/items/" + item.ID + "/attachments/shot-b.webp?encoding=base64",
			"../escape.png",
		},
	}); err != nil {
		t.Fatalf("AddComment attachment-only: %v", err)
	}

	wakes = wakePort.snapshot()
	if len(wakes) != 2 {
		t.Fatalf("expected 2 wake requests, got %d", len(wakes))
	}
	wantCmdA := "ello items attachment get " + item.ID + " shot-a.png --out ./shot-a.png --json"
	wantCmdB := "ello items attachment get " + item.ID + " shot-b.webp --out ./shot-b.webp --json"
	if !strings.Contains(wakes[1].Text, "attachment-only comment") ||
		!strings.Contains(wakes[1].Text, "Attachments: shot-a.png, shot-b.webp") ||
		!strings.Contains(wakes[1].Text, wantCmdA) ||
		!strings.Contains(wakes[1].Text, wantCmdB) ||
		strings.Contains(wakes[1].Text, "escape.png") {
		t.Fatalf("unexpected wake text for attachment-only comment:\n%s", wakes[1].Text)
	}

	// 3. Needs you ask + supplementary plain comments carrying attachments + answer with attachment
	//    must forward all filenames and CLI download commands in the cold wake prompt.
	callerA := workitem.InternalCallerScope{BotID: fx.botA, SessionID: fx.sessA, RunID: "run_att_ask"}
	askRes, err := fx.svc.AskOnWorkItem(ctx, callerA, workitem.AskOnWorkItemInput{
		ItemID:   &item.ID,
		Question: "Confirm updated layout?",
		Options:  []workitem.AskOption{{ID: "opt_1", Label: "Looks good", Recommended: true}},
	}, nil)
	if err != nil {
		t.Fatalf("AskOnWorkItem: %v", err)
	}
	if _, err := fx.svc.AddComment(ctx, item.ID, workitem.CreateCommentInput{
		AuthorKind:  workitem.CommentAuthorUser,
		Body:        "附一张亮色截图供参考",
		Attachments: []string{"/v1/items/" + item.ID + "/attachments/plain-light.png"},
		Plain:       true,
	}); err != nil {
		t.Fatalf("AddComment plain text+image: %v", err)
	}
	if _, err := fx.svc.AddComment(ctx, item.ID, workitem.CreateCommentInput{
		AuthorKind:  workitem.CommentAuthorUser,
		Body:        "",
		Attachments: []string{"/v1/items/" + item.ID + "/attachments/plain-dark.png"},
		Plain:       true,
	}); err != nil {
		t.Fatalf("AddComment plain image-only: %v", err)
	}
	if len(wakePort.snapshot()) != 2 {
		t.Fatalf("plain comments during needs_you must not prematurely wake session")
	}

	if _, err := fx.svc.AddComment(ctx, item.ID, workitem.CreateCommentInput{
		AuthorKind:       workitem.CommentAuthorUser,
		Body:             "补充细节见附图",
		Attachments:      []string{"/v1/items/" + item.ID + "/attachments/answer-crop.png"},
		ReplyToAskID:     &askRes.Comment.ID,
		SelectedOptionID: strPtr("opt_1"),
	}); err != nil {
		t.Fatalf("AddComment answer with attachment: %v", err)
	}

	wakes = wakePort.snapshot()
	if len(wakes) != 3 {
		t.Fatalf("expected 3 wake requests after ask answer, got %d", len(wakes))
	}
	askWakeText := wakes[2].Text
	for _, needle := range []string{
		"Attachments: answer-crop.png, plain-light.png, plain-dark.png",
		"ello items attachment get " + item.ID + " answer-crop.png --out ./answer-crop.png --json",
		"ello items attachment get " + item.ID + " plain-light.png --out ./plain-light.png --json",
		"ello items attachment get " + item.ID + " plain-dark.png --out ./plain-dark.png --json",
		"附一张亮色截图供参考 (attachments: plain-light.png)",
		"[attachments: plain-dark.png]",
	} {
		if !strings.Contains(askWakeText, needle) {
			t.Fatalf("ask answer wake text missing %q:\n%s", needle, askWakeText)
		}
	}
}

func TestWaitingNoteAutoClearedWhenLeavingWaiting(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)

	item, err := fx.svc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: fx.botA,
		SessionID:  &fx.sessA,
		Title:      "Waiting note cleanup verification",
		Status:     workitem.StatusInProgress,
	})
	if err != nil {
		t.Fatalf("CreateItem: %v", err)
	}

	setWaiting := func(note string) *workitem.View {
		t.Helper()
		stWaiting := workitem.StatusWaiting
		v, uErr := fx.svc.UpdateItem(ctx, item.ID, workitem.UpdateInput{
			AutoRevision:   true,
			Status:         &stWaiting,
			SetWaitingNote: true,
			WaitingNote:    &note,
		})
		if uErr != nil {
			t.Fatalf("enter waiting(%q): %v", note, uErr)
		}
		if v.WaitingNote == nil || *v.WaitingNote != note {
			t.Fatalf("expected waiting_note=%q, got %v", note, v.WaitingNote)
		}
		return v
	}

	// 1. Staying in waiting while editing title preserves waiting_note.
	setWaiting("等待 CI 完成")
	renamed := "Waiting note cleanup verification (renamed)"
	stayed, err := fx.svc.UpdateItem(ctx, item.ID, workitem.UpdateInput{
		AutoRevision: true,
		Title:        &renamed,
	})
	if err != nil {
		t.Fatalf("title update while waiting: %v", err)
	}
	if stayed.WaitingNote == nil || *stayed.WaitingNote != "等待 CI 完成" {
		t.Fatalf("expected waiting_note preserved while staying in waiting, got %v", stayed.WaitingNote)
	}

	// 2. waiting -> in_progress (without explicit waiting_note) clears waiting_note to nil in DB.
	stInProg := workitem.StatusInProgress
	resumed, err := fx.svc.UpdateItem(ctx, item.ID, workitem.UpdateInput{
		AutoRevision: true,
		Status:       &stInProg,
	})
	if err != nil {
		t.Fatalf("waiting -> in_progress: %v", err)
	}
	if resumed.WaitingNote != nil {
		t.Fatalf("expected waiting_note cleared after leaving waiting -> in_progress, got %q", *resumed.WaitingNote)
	}
	detail, err := fx.svc.GetItem(ctx, item.ID)
	if err != nil || detail.WaitingNote != nil {
		t.Fatalf("expected persisted waiting_note=nil in DB after leaving waiting, got %+v err=%v", detail, err)
	}

	// 3. waiting -> done clears waiting_note.
	setWaiting("等待部署确认")
	stDone := workitem.StatusDone
	doneView, err := fx.svc.UpdateItem(ctx, item.ID, workitem.UpdateInput{
		AutoRevision: true,
		Status:       &stDone,
	})
	if err != nil {
		t.Fatalf("waiting -> done: %v", err)
	}
	if doneView.WaitingNote != nil {
		t.Fatalf("expected waiting_note cleared after waiting -> done, got %q", *doneView.WaitingNote)
	}

	// 4. Reopen -> waiting -> AskOnWorkItem (needs_you) clears waiting_note.
	if _, err := fx.svc.UpdateItem(ctx, item.ID, workitem.UpdateInput{
		AutoRevision: true,
		Status:       &stInProg,
		AllowReopen:  true,
	}); err != nil {
		t.Fatalf("reopen: %v", err)
	}
	setWaiting("等待外部接口")
	callerA := workitem.InternalCallerScope{BotID: fx.botA, SessionID: fx.sessA, RunID: "run_wait_ask"}
	askRes, err := fx.svc.AskOnWorkItem(ctx, callerA, workitem.AskOnWorkItemInput{
		ItemID:   &item.ID,
		Question: "是否改用备用接口？",
		Options:  []workitem.AskOption{{ID: "opt_1", Label: "是"}},
	}, nil)
	if err != nil {
		t.Fatalf("AskOnWorkItem from waiting: %v", err)
	}
	if askRes.Item.WaitingNote != nil {
		t.Fatalf("expected waiting_note cleared on waiting -> needs_you via AskOnWorkItem, got %q", *askRes.Item.WaitingNote)
	}

	// 5. While in needs_you, setting waiting without force is rejected; leaving needs_you -> in_progress first succeeds.
	stWaitBlocked := workitem.StatusWaiting
	if _, err := fx.svc.UpdateItem(ctx, item.ID, workitem.UpdateInput{
		AutoRevision: true,
		Status:       &stWaitBlocked,
	}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected WorkItemIllegalTransition for needs_you -> waiting, got %v", err)
	}
	if _, err := fx.svc.UpdateItem(ctx, item.ID, workitem.UpdateInput{
		AutoRevision: true,
		Status:       &stInProg,
	}); err != nil {
		t.Fatalf("exit needs_you to in_progress: %v", err)
	}

	// 6. Transitioning out of waiting WITH explicit SetWaitingNote keeps the caller's explicit value.
	setWaiting("等待第一轮检查")
	explicitNote := "保留备注给排查参考"
	withExplicit, err := fx.svc.UpdateItem(ctx, item.ID, workitem.UpdateInput{
		AutoRevision:   true,
		Status:         &stInProg,
		SetWaitingNote: true,
		WaitingNote:    &explicitNote,
	})
	if err != nil {
		t.Fatalf("waiting -> in_progress with explicit waiting_note: %v", err)
	}
	if withExplicit.WaitingNote == nil || *withExplicit.WaitingNote != explicitNote {
		t.Fatalf("expected explicit waiting_note %q to be honored, got %v", explicitNote, withExplicit.WaitingNote)
	}

	// 6. waiting -> AskNeedsYou clears waiting_note.
	curWait := setWaiting("等待上线窗口")
	pubAsk, err := fx.svc.AskNeedsYou(ctx, item.ID, workitem.AskNeedsYouInput{
		ExpectedRevision: curWait.Revision,
		Question:         "提前发布吗？",
		Options:          []inbox.ChoiceOption{{ID: "opt_1", Label: "提前"}},
	})
	if err != nil {
		t.Fatalf("AskNeedsYou from waiting: %v", err)
	}
	if pubAsk.Item.WaitingNote != nil {
		t.Fatalf("expected waiting_note cleared on waiting -> needs_you via AskNeedsYou, got %q", *pubAsk.Item.WaitingNote)
	}
}

func TestCreateItemResolvesOwnerBotNameAndRejectsOverlongComment(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)

	// 1. CreateItem resolves active Bot name (including case-insensitive / @-prefixed forms) to canonical bot_ ID.
	byName, err := fx.svc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: "alpha",
		Title:      "Item created by bot name",
	})
	if err != nil {
		t.Fatalf("CreateItem by bot name: %v", err)
	}
	if byName.OwnerBotID != fx.botA {
		t.Fatalf("expected resolved owner_bot_id=%q, got %q", fx.botA, byName.OwnerBotID)
	}

	// 2. Nonexistent bot name fails with 404 ResourceNotFound instead of silently persisting raw name.
	_, err = fx.svc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: "NoSuchBotName",
		Title:      "Should fail",
	})
	if !errors.Is(err, errno.NotFound) {
		t.Fatalf("expected ResourceNotFound for unknown owner bot name, got %v", err)
	}

	// 3. Comment body exceeding 16,000 runes returns ValidationError with exact untruncated counts.
	tooLong := strings.Repeat("中", workitem.MaxCommentBodyRunes+1)
	_, err = fx.svc.AddComment(ctx, byName.ID, workitem.CreateCommentInput{
		AuthorKind: workitem.CommentAuthorUser,
		Body:       tooLong,
	})
	if !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for 16001-rune comment, got %v", err)
	}
	eno, ok := errno.AsError(err)
	if !ok {
		t.Fatalf("expected *errno.Error, got %T", err)
	}
	if !strings.Contains(eno.Detail(), "16000") || !strings.Contains(eno.Detail(), "16001") {
		t.Fatalf("expected untruncated rune counts in error detail, got %q", eno.Detail())
	}
	if eno.Details()["max_runes"] != "16000" || eno.Details()["got_runes"] != "16001" {
		t.Fatalf("expected max_runes=16000 got_runes=16001 in details, got %+v", eno.Details())
	}

	// 4. Exact 16,000-rune comment succeeds.
	exactLimit := strings.Repeat("a", workitem.MaxCommentBodyRunes)
	if _, err := fx.svc.AddComment(ctx, byName.ID, workitem.CreateCommentInput{
		AuthorKind: workitem.CommentAuthorUser,
		Body:       exactLimit,
	}); err != nil {
		t.Fatalf("expected exact 16000-rune comment to succeed, got %v", err)
	}
}

func TestMultiSelectAskPersistsNormalizesAndWakesWithAskAnsweredSourceKind(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)
	wake := &recordingWakePort{}
	fx.svc.SetCommentWakePort(wake)

	// Open-ended multi_select must be rejected.
	if _, err := fx.svc.AskOnWorkItem(ctx, workitem.InternalCallerScope{
		BotID:     fx.botA,
		SessionID: fx.sessA,
	}, workitem.AskOnWorkItemInput{
		Question:    "No options with multi?",
		MultiSelect: true,
	}, nil); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for open-ended multi_select, got %v", err)
	}

	// Create multi-select ask with 3 options.
	askRes, err := fx.svc.AskOnWorkItem(ctx, workitem.InternalCallerScope{
		BotID:     fx.botA,
		SessionID: fx.sessA,
	}, workitem.AskOnWorkItemInput{
		Question:    "Which gates should run?",
		MultiSelect: true,
		Options: []workitem.AskOption{
			{ID: "opt_1", Label: "Unit Tests"},
			{ID: "opt_2", Label: "Lint"},
			{ID: "opt_3", Label: "Storybook"},
		},
	}, nil)
	if err != nil {
		t.Fatalf("AskOnWorkItem(multi): %v", err)
	}
	if askRes.Item.ActiveAsk == nil || !askRes.Item.ActiveAsk.MultiSelect {
		t.Fatalf("expected ActiveAsk.MultiSelect=true, got %+v", askRes.Item.ActiveAsk)
	}

	// Resolve with out-of-order + duplicate option IDs -> normalized in definition order.
	inboxSvc, err := inbox.NewService(fx.db, nil)
	if err != nil {
		t.Fatalf("inbox.NewService: %v", err)
	}
	// Blank option ID inside selected_option_ids MUST be rejected (not silently skipped).
	if _, err := fx.svc.ResolveChoiceInbox(ctx, inboxSvc, askRes.InboxItem.ID, inbox.ResolveInput{
		Decision: inbox.ChoiceResolutionDecision{
			Kind:              string(inbox.KindChoice),
			SelectedOptionIDs: []string{"", "opt_1"},
		},
		DecidedVia: "app",
	}, nil); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected InboxInvalidResolution for blank option ID, got %v", err)
	}
	note := "Run all in parallel"
	resolved, err := fx.svc.ResolveChoiceInbox(ctx, inboxSvc, askRes.InboxItem.ID, inbox.ResolveInput{
		Decision: inbox.ChoiceResolutionDecision{
			Kind:              string(inbox.KindChoice),
			SelectedOptionIDs: []string{"opt_3", "opt_1", "opt_3"},
		},
		Note:       &note,
		DecidedVia: "app",
	}, nil)
	if err != nil {
		t.Fatalf("ResolveChoiceInbox(multi): %v", err)
	}
	if resolved.ResumedVia != "durable_resume" {
		t.Fatalf("expected durable_resume, got %q", resolved.ResumedVia)
	}
	detail := inbox.ExtractChoiceOutcomeDetail(&resolved.ResolutionResult)
	if detail.SelectedLabel != "Unit Tests, Storybook" || len(detail.SelectedOptionIDs) != 2 {
		t.Fatalf("unexpected ExtractChoiceOutcomeDetail: %+v", detail)
	}
	reqs := wake.snapshot()
	if len(reqs) != 1 {
		t.Fatalf("expected 1 wake request, got %d", len(reqs))
	}
	req := reqs[0]
	if req.SourceKind != "work_item_ask_answered" || req.TriggerKind != "user" {
		t.Fatalf("expected SourceKind=work_item_ask_answered TriggerKind=user, got %+v", req)
	}
	if !strings.Contains(req.Text, "Selected options: Unit Tests, Storybook") {
		t.Fatalf("expected plural 'Selected options: Unit Tests, Storybook' in wake text, got:\n%s", req.Text)
	}
}

func strPtr(v string) *string { return &v }

func TestSharedArtifactsStoreRegisterListMetadataAndCompatibility(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	t.Setenv("HOME", dataDir)
	t.Setenv("USERPROFILE", dataDir)

	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	if err := db.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID:                    "bot_art",
		Name:                  "Researcher",
		NameKey:               "researcher",
		Role:                  "Research",
		DefaultHarnessID:      "native",
		DefaultEffort:         "medium",
		DefaultPermissionMode: "accept_edits",
		WhoCanAsk:             "owner_only",
		Enabled:               1,
		Revision:              1,
		CreatedAt:             now,
		UpdatedAt:             now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}

	attachmentsDir := filepath.Join(dataDir, "attachments")
	svc, err := workitem.NewService(db, attachmentsDir, nil)
	if err != nil {
		t.Fatalf("workitem.NewService: %v", err)
	}

	// Empty ListItems MUST serialize JSON with explicit "items":[] key.
	emptyList, err := svc.ListItems(ctx, workitem.ListOptions{})
	if err != nil {
		t.Fatalf("ListItems empty: %v", err)
	}
	rawJSON, err := json.Marshal(emptyList)
	if err != nil {
		t.Fatalf("marshal emptyList: %v", err)
	}
	if !strings.Contains(string(rawJSON), `"items":[]`) {
		t.Fatalf("expected empty ListItems JSON to contain \"items\":[], got %s", string(rawJSON))
	}

	item, err := svc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: "bot_art",
		Title:      "Literature review deliverable",
	})
	if err != nil {
		t.Fatalf("CreateItem: %v", err)
	}

	// 1. Write & register a report inside items/<id>/artifacts/reports/summary.md.
	producer := "bot_art"
	reg1, err := svc.RegisterArtifact(ctx, item.ID, workitem.RegisterArtifactInput{
		Path:          "reports/summary.md",
		Label:         "Executive summary",
		Kind:          "report",
		ProducerBotID: &producer,
		Data:          []byte("# Findings\nKey metrics.\n"),
	})
	if err != nil {
		t.Fatalf("RegisterArtifact bytes: %v", err)
	}
	if reg1.Source != workitem.ArtifactSourceArtifacts || reg1.SHA256 == "" || reg1.Label != "Executive summary" {
		t.Fatalf("unexpected registered artifact: %+v", reg1)
	}

	// 2. Drop a file directly on disk under items/<id>/artifacts/data/metrics.json and register metadata.
	artDir, err := svc.EnsureArtifactsDir(ctx, item.ID)
	if err != nil {
		t.Fatalf("EnsureArtifactsDir: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(artDir, "data"), 0o700); err != nil {
		t.Fatalf("mkdir data: %v", err)
	}
	if err := os.WriteFile(filepath.Join(artDir, "data", "metrics.json"), []byte(`{"latency_ms":12}`), 0o600); err != nil {
		t.Fatalf("write metrics.json: %v", err)
	}
	reg2, err := svc.RegisterArtifact(ctx, item.ID, workitem.RegisterArtifactInput{
		Path:  "data/metrics.json",
		Label: "Latency benchmark",
		Kind:  "data",
	})
	if err != nil || reg2.SizeBytes != 17 || reg2.ContentType != "application/json" {
		t.Fatalf("RegisterArtifact existing file: %+v err=%v", reg2, err)
	}

	// 3. Compatibility read of historical attachments/<item_id>/ files.
	savedAtt, err := svc.SaveAttachment(ctx, item.ID, "compat-note.txt", "text/plain", []byte("from attachments"))
	if err != nil {
		t.Fatalf("SaveAttachment: %v", err)
	}

	listed, err := svc.ListArtifacts(ctx, item.ID)
	if err != nil {
		t.Fatalf("ListArtifacts: %v", err)
	}
	if len(listed.Artifacts) != 3 {
		t.Fatalf("expected 3 artifacts (2 in artifacts/ + 1 in attachments/), got %+v", listed.Artifacts)
	}
	meta, err := svc.GetArtifactMetadata(ctx, item.ID, savedAtt.Filename)
	if err != nil || meta.Source != workitem.ArtifactSourceAttachments || meta.SizeBytes != 16 {
		t.Fatalf("GetArtifactMetadata fallback failed: %+v err=%v", meta, err)
	}

	// 4. DetailView hydrates Artifacts and ArtifactsDir.
	detail, err := svc.GetItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetItem: %v", err)
	}
	if len(detail.Artifacts) != 3 || detail.ArtifactsDir == nil || *detail.ArtifactsDir != artDir {
		t.Fatalf("unexpected DetailView artifacts: dir=%v count=%d", detail.ArtifactsDir, len(detail.Artifacts))
	}

	// 5. Path traversal and Windows reserved names are blocked.
	for _, bad := range []string{"../escape.txt", "CON.txt", "notes.txt::$DATA", ".manifest.json"} {
		if _, err := svc.RegisterArtifact(ctx, item.ID, workitem.RegisterArtifactInput{
			Path: bad,
			Data: []byte("bad"),
		}); !errors.Is(err, errno.WorkspaceInvalidPath) {
			t.Errorf("RegisterArtifact(%q): expected InvalidPathSegment, got %v", bad, err)
		}
	}
}

func TestArtifactStoreConcurrentRegisterManifestRaceFree(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	t.Setenv("HOME", dataDir)
	t.Setenv("USERPROFILE", dataDir)

	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	if err := db.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID:                    "bot_art_race",
		Name:                  "RaceArtBot",
		NameKey:               "raceartbot",
		Role:                  "Engineer",
		DefaultHarnessID:      "native",
		DefaultEffort:         "medium",
		DefaultPermissionMode: "accept_edits",
		WhoCanAsk:             "owner_only",
		Enabled:               1,
		Revision:              1,
		CreatedAt:             now,
		UpdatedAt:             now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}

	svc, err := workitem.NewService(db, filepath.Join(dataDir, "attachments"), nil)
	if err != nil {
		t.Fatalf("workitem.NewService: %v", err)
	}
	item, err := svc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: "bot_art_race",
		Title:      "Concurrent manifest write guard",
	})
	if err != nil {
		t.Fatalf("CreateItem: %v", err)
	}

	const workers = 12
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, errs[idx] = svc.RegisterArtifact(ctx, item.ID, workitem.RegisterArtifactInput{
				Path:  fmt.Sprintf("part-%02d.txt", idx),
				Label: fmt.Sprintf("Artifact %02d", idx),
				Kind:  "report",
				Data:  []byte(fmt.Sprintf("payload-%02d", idx)),
			})
		}(i)
	}
	close(start)
	wg.Wait()

	for i, rErr := range errs {
		if rErr != nil {
			t.Fatalf("worker %d RegisterArtifact failed: %v", i, rErr)
		}
	}
	listed, err := svc.ListArtifacts(ctx, item.ID)
	if err != nil {
		t.Fatalf("ListArtifacts: %v", err)
	}
	if len(listed.Artifacts) != workers {
		t.Fatalf("expected %d artifacts preserved in .manifest.json, got %d", workers, len(listed.Artifacts))
	}
	for _, a := range listed.Artifacts {
		if a.Label == "" || a.Kind != "report" {
			t.Fatalf("manifest metadata lost for %s: %+v", a.Path, a)
		}
	}
}

func TestInternalGetItemResolvesThreeSegmentParentCallIDSwarmScope(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)

	now := fx.db.NowISO()
	swarmID := "swm_3seg_wi_1"
	taskID := "stask_3seg_wi_1"
	if err := fx.db.WriterQuery.DelegationTask.WithContext(ctx).Create(&model.DelegationTask{
		ID:                   taskID,
		SwarmID:              swarmID,
		CoordinatorSessionID: fx.sessA,
		Title:                "Three-segment parent_call_id scope task",
		Status:               "running",
		AssignedBotID:        &fx.botA,
		AssignedSessionID:    &fx.sessA,
		OriginBotID:          &fx.botA,
		Revision:             1,
		CreatedAt:            now,
		UpdatedAt:            now,
	}); err != nil {
		t.Fatalf("seed delegation_task: %v", err)
	}

	item, err := fx.svc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID:  fx.botA,
		SwarmTaskID: &taskID,
		Title:       "Swarm-scoped work item",
	})
	if err != nil {
		t.Fatalf("CreateItem: %v", err)
	}

	// Bot B has a session whose ONLY Swarm membership is 3-segment parent_call_id
	// ("swarm:<swarm_id>:<bot_id>"), with no row in delegation_tasks/delegation_dispatches.
	sameSwarmParent := "swarm:" + swarmID + ":" + fx.botB
	sameSwarmSess := "sess_3seg_same_wi"
	if err := fx.db.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID:           sameSwarmSess,
		SessionKind:  "project",
		BotID:        fx.botB,
		HarnessID:    "native",
		Title:        "Swarm peer session",
		ParentCallID: &sameSwarmParent,
		Revision:     1,
		CreatedAt:    now,
		UpdatedAt:    now,
	}); err != nil {
		t.Fatalf("seed sameSwarmSess: %v", err)
	}

	got, err := fx.svc.InternalGetItem(ctx, workitem.InternalCallerScope{
		BotID:     fx.botB,
		SessionID: sameSwarmSess,
	}, item.ID)
	if err != nil {
		t.Fatalf("InternalGetItem for same-swarm 3-segment parent_call_id failed: %v", err)
	}
	if got.ID != item.ID {
		t.Fatalf("got item %q, want %q", got.ID, item.ID)
	}

	// Bot C with a different 3-segment swarm ID must still be rejected with 403.
	otherSwarmParent := "swarm:swm_other_999:" + fx.botC
	otherSwarmSess := "sess_3seg_other_wi"
	if err := fx.db.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID:           otherSwarmSess,
		SessionKind:  "project",
		BotID:        fx.botC,
		HarnessID:    "native",
		Title:        "Other swarm session",
		ParentCallID: &otherSwarmParent,
		Revision:     1,
		CreatedAt:    now,
		UpdatedAt:    now,
	}); err != nil {
		t.Fatalf("seed otherSwarmSess: %v", err)
	}
	if _, err := fx.svc.InternalGetItem(ctx, workitem.InternalCallerScope{
		BotID:     fx.botC,
		SessionID: otherSwarmSess,
	}, item.ID); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("InternalGetItem for foreign-swarm 3-segment parent_call_id = %v, want 403 auth.forbidden", err)
	}
}
