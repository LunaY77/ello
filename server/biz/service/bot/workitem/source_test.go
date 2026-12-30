package workitem_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/constants"
)

type realJournalActivityAdapter struct {
	coord *sessjournal.Coordinator
	mu    sync.Mutex
	fail  bool
}

func (a *realJournalActivityAdapter) PublishActivity(
	ctx context.Context,
	sessionID string,
	event sessjournal.SessionActivityEvent,
	runID *string,
) (*model.SessionNode, error) {
	a.mu.Lock()
	shouldFail := a.fail
	a.mu.Unlock()
	if shouldFail {
		return nil, errors.New("simulated activity publish failure")
	}
	return a.coord.PublishActivity(ctx, sessionID, event, runID)
}

func (a *realJournalActivityAdapter) setFail(fail bool) {
	a.mu.Lock()
	a.fail = fail
	a.mu.Unlock()
}

type fakeWakePort struct {
	mu      sync.Mutex
	next    workitem.CommentWakeResult
	nextErr error
	calls   []workitem.CommentWakeRequest
}

func (f *fakeWakePort) WakeSession(_ context.Context, req workitem.CommentWakeRequest) (workitem.CommentWakeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, req)
	return f.next, f.nextErr
}

func (f *fakeWakePort) setNext(res workitem.CommentWakeResult, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next = res
	f.nextErr = err
}

func newRealJournalFixture(t *testing.T) (*testFixture, *sessjournal.Coordinator, *realJournalActivityAdapter) {
	t.Helper()
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("USERPROFILE", tmpDir)

	fx := newTestFixture(t)
	store, err := daljournal.NewStore(daljournal.Options{BaseDir: filepath.Join(tmpDir, "sessions")})
	if err != nil {
		t.Fatalf("daljournal.NewStore: %v", err)
	}
	bus := sse.NewEventBus(sse.BusOptions{})
	t.Cleanup(bus.Close)
	coord := sessjournal.NewCoordinator(fx.db, store)
	coord.SetEventBus(bus)
	adapter := &realJournalActivityAdapter{coord: coord}
	fx.svc.SetActivityPublisher(adapter)

	// Seed synthetic runs referenced by isolated journal/activity tests so
	// session_nodes.run_id and work_item_comments.source_run_id satisfy FKs.
	now := fx.db.NowISO()
	for _, r := range []*model.Run{
		{ID: "run_a_1", SessionID: fx.sessA, BotID: fx.botA, HarnessID: "native", Status: "completed", TriggerKind: "user", CreatedAt: now},
		{ID: "run_b_1", SessionID: fx.sessB, BotID: fx.botB, HarnessID: "native", Status: "completed", TriggerKind: "user", CreatedAt: now},
		{ID: "run_ask_origin", SessionID: fx.sessA, BotID: fx.botA, HarnessID: "native", Status: "completed", TriggerKind: "user", CreatedAt: now},
		{ID: "run_idle_1", SessionID: fx.sessA, BotID: fx.botA, HarnessID: "native", Status: "completed", TriggerKind: "user", CreatedAt: now},
		{ID: "run_steer_1", SessionID: fx.sessA, BotID: fx.botA, HarnessID: "native", Status: "completed", TriggerKind: "user", CreatedAt: now},
		{ID: "run_queued_1", SessionID: fx.sessA, BotID: fx.botA, HarnessID: "native", Status: "completed", TriggerKind: "user", CreatedAt: now},
		{ID: "run_auth_a", SessionID: fx.sessA, BotID: fx.botA, HarnessID: "native", Status: "completed", TriggerKind: "user", CreatedAt: now},
		{ID: "run_auth_b", SessionID: fx.sessB, BotID: fx.botB, HarnessID: "native", Status: "completed", TriggerKind: "user", CreatedAt: now},
		{ID: "run_auth_c", SessionID: fx.sessC, BotID: fx.botC, HarnessID: "native", Status: "completed", TriggerKind: "user", CreatedAt: now},
		{ID: "run_ws_1", SessionID: fx.sessA, BotID: fx.botA, HarnessID: "native", Status: "completed", TriggerKind: "user", CreatedAt: now},
		{ID: "run_unbound_ask", SessionID: fx.sessA, BotID: fx.botA, HarnessID: "native", Status: "completed", TriggerKind: "user", CreatedAt: now},
	} {
		if err := fx.db.WriterQuery.Run.WithContext(context.Background()).Create(r); err != nil {
			t.Fatalf("seed run %s: %v", r.ID, err)
		}
	}
	return fx, coord, adapter
}

func TestWorkItemSourceAnchorsSixActivityPathsAndRevisionSafety(t *testing.T) {
	ctx := context.Background()
	fx, coord, adapter := newRealJournalFixture(t)

	scopeA := workitem.InternalCallerScope{RunID: "run_a_1", SessionID: fx.sessA, BotID: fx.botA}
	scopeB := workitem.InternalCallerScope{RunID: "run_b_1", SessionID: fx.sessB, BotID: fx.botB}

	// Path 1 (cross-session create): caller in sessA creates item bound to sessB.
	// Source anchor must point to caller's sessA activity node without incrementing work_items.revision.
	created, err := fx.svc.InternalCreateItem(ctx, scopeA, workitem.CreateInput{
		OwnerBotID: fx.botA,
		SessionID:  &fx.sessB,
		Title:      "Cross-session deliverable",
		Status:     workitem.StatusPlanned,
	})
	if err != nil {
		t.Fatalf("InternalCreateItem: %v", err)
	}
	if created.Revision != 1 {
		t.Fatalf("expected revision=1 (source backfill must NOT bump revision), got %d", created.Revision)
	}
	if created.Source == nil || created.Source.SessionID != fx.sessA || created.Source.NodeID == "" || created.Source.Seq <= 0 || !created.Source.Reachable {
		t.Fatalf("unexpected cross-session item source: %+v", created.Source)
	}
	if created.Source.RunID == nil || *created.Source.RunID != "run_a_1" {
		t.Fatalf("expected source.run_id=run_a_1, got %+v", created.Source)
	}

	// Path 2 (status transition via UpdateItem): subsequent update using ExpectedRevision=1
	// proves revision was untouched by backfill, and the generated status_change comment gets a source anchor.
	inProg := workitem.StatusInProgress
	updated, err := fx.svc.InternalUpdateItem(ctx, scopeA, created.ID, workitem.UpdateInput{
		ExpectedRevision: 1,
		Status:           &inProg,
	})
	if err != nil {
		t.Fatalf("InternalUpdateItem (ExpectedRevision=1): %v", err)
	}
	if updated.Revision != 2 {
		t.Fatalf("expected revision=2 after status update (backfill must not bump to 3), got %d", updated.Revision)
	}
	detailAfterStatus, err := fx.svc.GetItem(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetItem after status update: %v", err)
	}
	if len(detailAfterStatus.Comments) == 0 {
		t.Fatal("expected status_change comment")
	}
	statusCmt := detailAfterStatus.Comments[len(detailAfterStatus.Comments)-1]
	if statusCmt.Kind != workitem.CommentKindStatusChange || statusCmt.Source == nil || statusCmt.Source.SessionID != fx.sessA || !statusCmt.Source.Reachable {
		t.Fatalf("expected status_change comment with reachable source in sessA, got %+v", statusCmt)
	}

	// Path 3 (AskOnWorkItem existing + repeated follow-up while already needs_you):
	// both asks must emit distinct activity nodes and anchor their respective ask comments.
	itemID := created.ID
	ask1, err := fx.svc.AskOnWorkItem(ctx, scopeA, workitem.AskOnWorkItemInput{
		ItemID:   &itemID,
		Question: "First question?",
		Options:  []workitem.AskOption{{ID: "yes", Label: "Yes"}},
	}, nil)
	if err != nil {
		t.Fatalf("AskOnWorkItem #1: %v", err)
	}
	if ask1.Comment.Source == nil || ask1.Comment.Source.SessionID != fx.sessA || !ask1.Comment.Source.Reachable {
		t.Fatalf("expected ask1 comment source, got %+v", ask1.Comment.Source)
	}
	if ask1.Comment.Ask == nil || ask1.Comment.Ask.CreatedAt == "" {
		t.Fatalf("expected ask1 AskPayload.CreatedAt populated, got %+v", ask1.Comment.Ask)
	}
	if ask1.Item.WaitingSince == nil || *ask1.Item.WaitingSince == "" {
		t.Fatalf("expected ask1 item waiting_since populated, got %+v", ask1.Item.WaitingSince)
	}

	ask2, err := fx.svc.AskOnWorkItem(ctx, scopeA, workitem.AskOnWorkItemInput{
		ItemID:   &itemID,
		Question: "Follow-up question while already needs_you?",
		Options:  []workitem.AskOption{{ID: "go", Label: "Go"}},
	}, nil)
	if err != nil {
		t.Fatalf("AskOnWorkItem #2: %v", err)
	}
	if ask2.Comment.Source == nil || ask2.Comment.Source.NodeID == ask1.Comment.Source.NodeID {
		t.Fatalf("expected repeated ask while needs_you to emit a fresh activity node: ask1=%+v ask2=%+v", ask1.Comment.Source, ask2.Comment.Source)
	}

	// Path 3b (AskOnWorkItem auto-create when ItemID == nil): anchors BOTH work_items and ask comment without bumping revision.
	autoAsk, err := fx.svc.AskOnWorkItem(ctx, scopeB, workitem.AskOnWorkItemInput{
		Question: "Auto-create item question?",
		Options:  []workitem.AskOption{{ID: "ok", Label: "OK"}},
	}, nil)
	if err != nil {
		t.Fatalf("AskOnWorkItem auto-create: %v", err)
	}
	if autoAsk.Item.Revision != 1 {
		t.Fatalf("expected auto-created item revision=1, got %d", autoAsk.Item.Revision)
	}
	if autoAsk.Item.Source == nil || autoAsk.Comment.Source == nil || autoAsk.Item.Source.NodeID != autoAsk.Comment.Source.NodeID {
		t.Fatalf("expected auto-created item and ask comment to share source anchor: item=%+v cmt=%+v", autoAsk.Item.Source, autoAsk.Comment.Source)
	}

	// Path 4 (Public AskNeedsYou while still needs_you): emits fresh activity node and populates comment source.
	curItem, err := fx.svc.GetItem(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetItem before AskNeedsYou: %v", err)
	}
	pubAsk, err := fx.svc.AskNeedsYou(ctx, created.ID, workitem.AskNeedsYouInput{
		ExpectedRevision: curItem.Revision,
		Question:         "Public follow-up question?",
		Options:          []inbox.ChoiceOption{{ID: "a", Label: "A"}},
	})
	if err != nil {
		t.Fatalf("AskNeedsYou: %v", err)
	}
	detailAfterPubAsk, err := fx.svc.GetItem(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetItem after AskNeedsYou: %v", err)
	}
	pubAskCmt := detailAfterPubAsk.Comments[len(detailAfterPubAsk.Comments)-1]
	if pubAskCmt.Source == nil || pubAskCmt.Source.NodeID == ask2.Comment.Source.NodeID {
		t.Fatalf("expected AskNeedsYou to anchor fresh activity node: pubAsk=%+v", pubAskCmt.Source)
	}

	// Path 5 (CancelAsk transitions needs_you -> in_progress once the final open ask is cancelled):
	// cancel earlier coexisting asks first, then cancel pubAsk so status_change comment gets source anchor.
	if _, err := fx.svc.CancelAsk(ctx, scopeA, ask1.InboxItem.ID, nil, nil); err != nil {
		t.Fatalf("CancelAsk ask1: %v", err)
	}
	if _, err := fx.svc.CancelAsk(ctx, scopeA, ask2.InboxItem.ID, nil, nil); err != nil {
		t.Fatalf("CancelAsk ask2: %v", err)
	}
	if _, err := fx.svc.CancelAsk(ctx, scopeA, pubAsk.InboxItem.ID, nil, nil); err != nil {
		t.Fatalf("CancelAsk: %v", err)
	}
	detailAfterCancel, err := fx.svc.GetItem(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetItem after CancelAsk: %v", err)
	}
	cancelStatusCmt := detailAfterCancel.Comments[len(detailAfterCancel.Comments)-1]
	if cancelStatusCmt.Kind != workitem.CommentKindStatusChange || cancelStatusCmt.Source == nil {
		t.Fatalf("expected CancelAsk status_change comment with source, got %+v", cancelStatusCmt)
	}
	if detailAfterCancel.WaitingSince != nil {
		t.Fatalf("expected waiting_since cleared after CancelAsk, got %q", *detailAfterCancel.WaitingSince)
	}

	// Path 6 (InternalAddComment): emits `commented` activity node, backfills comment source, does NOT bump item revision.
	revBeforeComment := detailAfterCancel.Revision
	botCmt, err := fx.svc.InternalAddComment(ctx, scopeA, created.ID, "Progress note from agent", nil)
	if err != nil {
		t.Fatalf("InternalAddComment: %v", err)
	}
	if botCmt.Source == nil || botCmt.Source.SessionID != fx.sessA || !botCmt.Source.Reachable {
		t.Fatalf("expected InternalAddComment source populated, got %+v", botCmt.Source)
	}
	afterCmtDetail, err := fx.svc.GetItem(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetItem after InternalAddComment: %v", err)
	}
	if afterCmtDetail.Revision != revBeforeComment {
		t.Fatalf("InternalAddComment source backfill must not bump revision: before=%d after=%d", revBeforeComment, afterCmtDetail.Revision)
	}
	// Verify the persisted journal activity record actually uses verb="commented".
	nodes, _, _, _, err := coord.ReadNodesPage(ctx, fx.sessA, true, nil, nil, 50)
	if err != nil {
		t.Fatalf("ReadNodesPage: %v", err)
	}
	recs, err := coord.Store().ReadNodes(ctx, fx.sessA, nodes)
	if err != nil {
		t.Fatalf("ReadNodes: %v", err)
	}
	foundCommentedVerb := false
	for i, n := range nodes {
		if n.NodeID == botCmt.Source.NodeID && i < len(recs) && recs[i] != nil {
			if strings.Contains(string(recs[i].Data), `"verb":"commented"`) {
				foundCommentedVerb = true
			}
		}
	}
	if !foundCommentedVerb {
		t.Fatalf("expected activity node %s to persist verb=commented", botCmt.Source.NodeID)
	}

	// Rewind -> reachable=false, Restore -> reachable=true.
	if _, err := fx.db.WriterQuery.SessionNode.WithContext(ctx).
		Where(fx.db.WriterQuery.SessionNode.NodeID.Eq(created.Source.NodeID)).
		Update(fx.db.WriterQuery.SessionNode.IsOnActiveBranch, 0); err != nil {
		t.Fatalf("simulate rewind off-branch: %v", err)
	}
	rewoundItem, err := fx.svc.GetItem(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetItem after rewind: %v", err)
	}
	if rewoundItem.Source == nil || rewoundItem.Source.Reachable {
		t.Fatalf("expected reachable=false after rewind, got %+v", rewoundItem.Source)
	}
	if _, err := fx.db.WriterQuery.SessionNode.WithContext(ctx).
		Where(fx.db.WriterQuery.SessionNode.NodeID.Eq(created.Source.NodeID)).
		Update(fx.db.WriterQuery.SessionNode.IsOnActiveBranch, 1); err != nil {
		t.Fatalf("simulate restore on-branch: %v", err)
	}
	restoredItem, err := fx.svc.GetItem(ctx, created.ID)
	if err != nil || restoredItem.Source == nil || !restoredItem.Source.Reachable {
		t.Fatalf("expected reachable=true after restore, got %+v err=%v", restoredItem, err)
	}

	// Failure resilience: when activity publishing fails, main operations MUST still succeed with source=nil.
	adapter.setFail(true)
	resilientItem, err := fx.svc.InternalCreateItem(ctx, scopeA, workitem.CreateInput{
		OwnerBotID: fx.botA,
		SessionID:  &fx.sessA,
		Title:      "Resilient item under publisher failure",
		Status:     workitem.StatusInProgress,
	})
	if err != nil {
		t.Fatalf("expected InternalCreateItem to succeed despite publisher error, got %v", err)
	}
	if resilientItem.Source != nil {
		t.Fatalf("expected source=nil when publisher failed, got %+v", resilientItem.Source)
	}
	adapter.setFail(false)

	// Existing item without source columns stays source=nil, and deleted session degrades source to nil.
	existingID := constants.MustNewPrefixedID(constants.PrefixWorkItem)
	now := fx.db.NowISO()
	if err := fx.db.WriterQuery.WorkItem.WithContext(ctx).Create(&model.WorkItem{
		ID: existingID, OwnerBotID: fx.botA, SessionID: &fx.sessA, Title: "Existing no-source",
		Status: string(workitem.StatusPlanned), Priority: "p2", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed existing item: %v", err)
	}
	existingDetail, err := fx.svc.GetItem(ctx, existingID)
	if err != nil || existingDetail.Source != nil {
		t.Fatalf("expected existing item source=nil, got %+v err=%v", existingDetail, err)
	}

	// Deleting session removes its session_nodes via FK CASCADE -> hydrated source becomes nil cleanly.
	if _, err := fx.db.WriterSQL().ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, fx.sessB); err != nil {
		t.Fatalf("delete sessB: %v", err)
	}
	deletedSessItem, err := fx.svc.GetItem(ctx, autoAsk.Item.ID)
	if err != nil || deletedSessItem.Source != nil {
		t.Fatalf("expected source=nil after owning source session deleted, got %+v err=%v", deletedSessItem, err)
	}
}

func TestWorkItemSourceAnchorsFourUserWakePaths(t *testing.T) {
	ctx := context.Background()
	fx, coord, _ := newRealJournalFixture(t)
	wake := &fakeWakePort{}
	fx.svc.SetCommentWakePort(wake)

	scopeA := workitem.InternalCallerScope{RunID: "run_ask_origin", SessionID: fx.sessA, BotID: fx.botA}
	item, err := fx.svc.InternalCreateItem(ctx, scopeA, workitem.CreateInput{
		OwnerBotID: fx.botA,
		SessionID:  &fx.sessA,
		Title:      "Wake path coverage",
		Status:     workitem.StatusInProgress,
	})
	if err != nil {
		t.Fatalf("InternalCreateItem: %v", err)
	}

	// Helper to append a real session_node in sessA representing a persisted user wake turn.
	appendWakeNode := func(text, runID string) *model.SessionNode {
		t.Helper()
		rid := runID
		n, aErr := coord.AppendItem(ctx, sessjournal.AppendItemParams{
			SessionID: fx.sessA,
			Role:      "user",
			Content:   text,
			RunID:     &rid,
		})
		if aErr != nil {
			t.Fatalf("AppendItem wake node: %v", aErr)
		}
		return n
	}

	// 1. Plain user comment (Plain=true) does NOT wake Bot and MUST keep source=nil.
	plainCmt, err := fx.svc.AddComment(ctx, item.ID, workitem.CreateCommentInput{
		Body:  "Private memo",
		Plain: true,
	})
	if err != nil {
		t.Fatalf("AddComment plain: %v", err)
	}
	if plainCmt.Source != nil {
		t.Fatalf("expected plain user comment source=nil, got %+v", plainCmt.Source)
	}

	// 2. Wake Path A (Idle start): non-plain user comment wakes idle session -> returns NodeID & RunID.
	nodeIdle := appendWakeNode("wake idle", "run_idle_1")
	idleNID := nodeIdle.NodeID
	idleRID := "run_idle_1"
	wake.setNext(workitem.CommentWakeResult{
		SessionID: fx.sessA,
		NodeID:    &idleNID,
		RunID:     &idleRID,
	}, nil)
	idleCmt, err := fx.svc.AddComment(ctx, item.ID, workitem.CreateCommentInput{
		Body: "Please also check mobile layout",
	})
	if err != nil {
		t.Fatalf("AddComment idle wake: %v", err)
	}
	if idleCmt.Source == nil || idleCmt.Source.NodeID != nodeIdle.NodeID || idleCmt.Source.RunID == nil || *idleCmt.Source.RunID != "run_idle_1" {
		t.Fatalf("expected idle wake comment source=%s/run_idle_1, got %+v", nodeIdle.NodeID, idleCmt.Source)
	}

	// 3. Wake Path B (Live steer): live steer returns NodeID & RunID directly.
	nodeSteer := appendWakeNode("wake steer", "run_steer_1")
	steerNID := nodeSteer.NodeID
	steerRID := "run_steer_1"
	wake.setNext(workitem.CommentWakeResult{
		SessionID: fx.sessA,
		NodeID:    &steerNID,
		RunID:     &steerRID,
	}, nil)
	steerCmt, err := fx.svc.AddComment(ctx, item.ID, workitem.CreateCommentInput{
		Body: "Steer mid-run comment",
	})
	if err != nil {
		t.Fatalf("AddComment steer wake: %v", err)
	}
	if steerCmt.Source == nil || steerCmt.Source.NodeID != nodeSteer.NodeID || steerCmt.Source.RunID == nil || *steerCmt.Source.RunID != "run_steer_1" {
		t.Fatalf("expected live steer comment source=%s/run_steer_1, got %+v", nodeSteer.NodeID, steerCmt.Source)
	}

	// 4. Wake Path C (Queued drain async callback): WakeSession returns queued item (nil NodeID),
	//    comment initially has source=nil, then AttachCommentSourceFromWake attaches source without bumping revision.
	qID := "rq_1"
	wake.setNext(workitem.CommentWakeResult{
		SessionID:   fx.sessA,
		QueueItemID: &qID,
	}, nil)
	queuedCmt, err := fx.svc.AddComment(ctx, item.ID, workitem.CreateCommentInput{
		Body: "Queued wake comment",
	})
	if err != nil {
		t.Fatalf("AddComment queued wake: %v", err)
	}
	if queuedCmt.Source != nil {
		t.Fatalf("expected queued comment source initially nil before drain, got %+v", queuedCmt.Source)
	}
	beforeDrain, err := fx.svc.GetItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetItem before drain: %v", err)
	}
	nodeQueued := appendWakeNode("wake queued drained", "run_queued_1")
	qRun := "run_queued_1"
	fx.svc.AttachCommentSourceFromWake(ctx, queuedCmt.ID, fx.sessA, nodeQueued.NodeID, &qRun)
	afterDrain, err := fx.svc.GetItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetItem after drain: %v", err)
	}
	if afterDrain.Revision != beforeDrain.Revision {
		t.Fatalf("async wake backfill must not bump revision: before=%d after=%d", beforeDrain.Revision, afterDrain.Revision)
	}
	var drainedView *workitem.CommentView
	for i := range afterDrain.Comments {
		if afterDrain.Comments[i].ID == queuedCmt.ID {
			drainedView = &afterDrain.Comments[i]
			break
		}
	}
	if drainedView == nil || drainedView.Source == nil || drainedView.Source.NodeID != nodeQueued.NodeID || drainedView.Source.RunID == nil || *drainedView.Source.RunID != qRun {
		t.Fatalf("expected queued comment hydrated source after AttachCommentSourceFromWake, got %+v", drainedView)
	}

	// 5. Wake Path D (Inline `ello ask --wait` hot path): active waiter receives answer inline and
	//    answer comment anchors back to the ask's originating activity node + run_id.
	waiters := inbox.NewAskWaiterRegistry()
	itemID := item.ID
	askRes, err := fx.svc.AskOnWorkItem(ctx, scopeA, workitem.AskOnWorkItemInput{
		ItemID:   &itemID,
		Question: "Approve hot-path rollout?",
		Options:  []workitem.AskOption{{ID: "ship", Label: "Ship it"}},
	}, waiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem for inline hot path: %v", err)
	}
	waitCh, cancelWait := waiters.RegisterWithCancel(askRes.InboxItem.ID)
	defer cancelWait()

	resolveRes, err := fx.svc.ResolveChoiceInbox(ctx, fx.inbSvc, askRes.InboxItem.ID, inbox.ResolveInput{
		Decision: inbox.ChoiceResolutionDecision{
			Kind:              string(inbox.KindChoice),
			SelectedOptionIDs: []string{"ship"},
		},
		DecidedVia: "app",
	}, waiters)
	if err != nil {
		t.Fatalf("ResolveChoiceInbox inline: %v", err)
	}
	if resolveRes.ResumedVia != "inline" {
		t.Fatalf("expected ResumedVia=inline, got %q", resolveRes.ResumedVia)
	}
	select {
	case gotRes := <-waitCh:
		if gotRes == nil {
			t.Fatal("expected non-nil inline waiter result")
		}
	default:
		t.Fatal("expected inline waiter channel to receive resolution immediately")
	}
	afterInline, err := fx.svc.GetItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetItem after inline answer: %v", err)
	}
	var ansCmt *workitem.CommentView
	for i := range afterInline.Comments {
		if afterInline.Comments[i].Kind == workitem.CommentKindAnswer {
			ansCmt = &afterInline.Comments[i]
		}
	}
	if ansCmt == nil || ansCmt.Source == nil || ansCmt.Source.NodeID != askRes.Comment.Source.NodeID || ansCmt.Source.RunID == nil || *ansCmt.Source.RunID != "run_ask_origin" {
		t.Fatalf("expected inline answer comment to anchor to ask source (%+v), got %+v", askRes.Comment.Source, ansCmt)
	}

	// 6. Dismissed ask rejection comment leaves source=nil.
	askDismiss, err := fx.svc.AskOnWorkItem(ctx, scopeA, workitem.AskOnWorkItemInput{
		ItemID:   &itemID,
		Question: "Dismiss me?",
		Options:  []workitem.AskOption{{ID: "x", Label: "X"}},
	}, nil)
	if err != nil {
		t.Fatalf("AskOnWorkItem dismiss: %v", err)
	}
	dismissed := "dismissed"
	if _, err := fx.svc.ResolveChoiceInbox(ctx, fx.inbSvc, askDismiss.InboxItem.ID, inbox.ResolveInput{
		Decision: inbox.ChoiceResolutionDecision{
			Kind:     string(inbox.KindChoice),
			Decision: &dismissed,
		},
		DecidedVia: "app",
	}, nil); err != nil {
		t.Fatalf("ResolveChoiceInbox dismiss: %v", err)
	}
	afterDismiss, err := fx.svc.GetItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetItem after dismiss: %v", err)
	}
	lastCmt := afterDismiss.Comments[len(afterDismiss.Comments)-1]
	if lastCmt.Kind == workitem.CommentKindAnswer && lastCmt.Source != nil {
		t.Fatalf("expected dismissed answer comment source=nil, got %+v", lastCmt.Source)
	}
}

func TestWorkItemInternalSourceAuthorizationBoundary(t *testing.T) {
	ctx := context.Background()
	fx, _, _ := newRealJournalFixture(t)

	scopeA := workitem.InternalCallerScope{RunID: "run_auth_a", SessionID: fx.sessA, BotID: fx.botA}
	scopeB := workitem.InternalCallerScope{RunID: "run_auth_b", SessionID: fx.sessB, BotID: fx.botB}
	scopeC := workitem.InternalCallerScope{RunID: "run_auth_c", SessionID: fx.sessC, BotID: fx.botC}

	// Bot A creates an item + comment with source anchors in sessA.
	item, err := fx.svc.InternalCreateItem(ctx, scopeA, workitem.CreateInput{
		OwnerBotID: fx.botA,
		SessionID:  &fx.sessA,
		Title:      "Scoped source visibility",
		Status:     workitem.StatusInProgress,
	})
	if err != nil {
		t.Fatalf("InternalCreateItem: %v", err)
	}
	if _, err := fx.svc.InternalAddComment(ctx, scopeA, item.ID, "Internal note", nil); err != nil {
		t.Fatalf("InternalAddComment: %v", err)
	}

	// Share item (read) with Bot C (outside any Swarm with Bot A).
	if _, err := fx.svc.InternalShareItem(ctx, scopeA, item.ID, fx.botC, workitem.ShareAccessRead); err != nil {
		t.Fatalf("InternalShareItem Bot C: %v", err)
	}

	// Place Bot A (sessA) and Bot B (sessB) in the same Swarm referencing item.ID.
	now := fx.db.NowISO()
	if err := fx.db.WriterQuery.DelegationTask.WithContext(ctx).Create(&model.DelegationTask{
		ID:                   "stask_src_auth_1",
		SwarmID:              "swm_src_auth_1",
		CoordinatorSessionID: fx.sessA,
		Title:                "Swarm teammate read",
		SpecJSON:             "{}",
		Status:               "running",
		AssignedBotID:        &fx.botB,
		AssignedSessionID:    &fx.sessB,
		OriginBotID:          &fx.botA,
		WorkItemID:           &item.ID,
		Revision:             1,
		CreatedAt:            now,
		UpdatedAt:            now,
		MaxAttempts:          3,
		Depth:                1,
	}); err != nil {
		t.Fatalf("seed swarm_task: %v", err)
	}

	// 1. Owner Bot A sees item & comment sources.
	detailA, err := fx.svc.InternalGetItem(ctx, scopeA, item.ID)
	if err != nil || detailA.Source == nil || len(detailA.Comments) == 0 || detailA.Comments[0].Source == nil {
		t.Fatalf("expected owner Bot A to see sources, got detail=%+v err=%v", detailA, err)
	}

	// 2. Same-Swarm Bot B sees item & comment sources.
	detailB, err := fx.svc.InternalGetItem(ctx, scopeB, item.ID)
	if err != nil || detailB.Source == nil || len(detailB.Comments) == 0 || detailB.Comments[0].Source == nil {
		t.Fatalf("expected same-Swarm Bot B to see sources, got detail=%+v err=%v", detailB, err)
	}

	// 3. Unrelated read-shared Bot C can read the item/comments, but MUST NOT see sessA source anchors.
	detailC, err := fx.svc.InternalGetItem(ctx, scopeC, item.ID)
	if err != nil {
		t.Fatalf("InternalGetItem Bot C: %v", err)
	}
	if detailC.Source != nil {
		t.Fatalf("expected Bot C item.Source=nil across bot boundary, got %+v", detailC.Source)
	}
	for _, c := range detailC.Comments {
		if c.Source != nil {
			t.Fatalf("expected Bot C comment.Source=nil across bot boundary, got %+v", c.Source)
		}
	}
	listC, err := fx.svc.InternalListItems(ctx, scopeC, workitem.ListOptions{})
	if err != nil || len(listC.Items) != 1 || listC.Items[0].Source != nil {
		t.Fatalf("expected Bot C InternalListItems to strip source, got %+v err=%v", listC, err)
	}
}

func TestWorkItemWaitingSincePriority(t *testing.T) {
	ctx := context.Background()
	fx, _, _ := newRealJournalFixture(t)
	scopeA := workitem.InternalCallerScope{RunID: "run_ws_1", SessionID: fx.sessA, BotID: fx.botA}

	item, err := fx.svc.InternalCreateItem(ctx, scopeA, workitem.CreateInput{
		OwnerBotID: fx.botA,
		SessionID:  &fx.sessA,
		Title:      "Waiting since priority",
		Status:     workitem.StatusInProgress,
	})
	if err != nil {
		t.Fatalf("InternalCreateItem: %v", err)
	}
	if item.WaitingSince != nil {
		t.Fatalf("expected waiting_since=nil on in_progress item, got %q", *item.WaitingSince)
	}

	// Link an earlier pending approval inbox card before asking.
	earlierTS := "2026-12-20T01:00:00.000Z"
	inbID := constants.MustNewPrefixedID(constants.PrefixInboxItem)
	if err := fx.db.WriterQuery.InboxItem.WithContext(ctx).Create(&model.InboxItem{
		ID:          inbID,
		Kind:        string(inbox.KindCmd),
		State:       string(inbox.StatePending),
		BotID:       fx.botA,
		SessionID:   &fx.sessA,
		Title:       "Approve command",
		PayloadJSON: `{"command":"echo hi"}`,
		Revision:    1,
		CreatedAt:   earlierTS,
	}); err != nil {
		t.Fatalf("seed earlier inbox item: %v", err)
	}
	if _, err := fx.svc.InternalAddLink(ctx, scopeA, item.ID, workitem.CreateLinkInput{
		LinkKind:    workitem.LinkKindInboxItem,
		TargetRef:   inbID,
		InboxItemID: &inbID,
		Label:       "Cmd approval",
	}); err != nil {
		t.Fatalf("InternalAddLink inbox: %v", err)
	}

	// Add a later open ask -> waiting_since must pick the earlier pending inbox timestamp.
	itemID := item.ID
	askRes, err := fx.svc.AskOnWorkItem(ctx, scopeA, workitem.AskOnWorkItemInput{
		ItemID:   &itemID,
		Question: "Later question?",
		Options:  []workitem.AskOption{{ID: "ok", Label: "OK"}},
	}, nil)
	if err != nil {
		t.Fatalf("AskOnWorkItem: %v", err)
	}
	if askRes.Item.WaitingSince == nil || *askRes.Item.WaitingSince != earlierTS {
		t.Fatalf("expected waiting_since=%q (earliest pending inbox), got %v", earlierTS, askRes.Item.WaitingSince)
	}

	// Resolve the earlier inbox item -> waiting_since now reflects the open ask's created_at.
	if _, err := fx.db.WriterQuery.InboxItem.WithContext(ctx).
		Where(fx.db.WriterQuery.InboxItem.ID.Eq(inbID)).
		Update(fx.db.WriterQuery.InboxItem.State, string(inbox.StateResolved)); err != nil {
		t.Fatalf("resolve earlier inbox item: %v", err)
	}
	detailAfterEarlier, err := fx.svc.GetItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetItem: %v", err)
	}
	if detailAfterEarlier.WaitingSince == nil || detailAfterEarlier.ActiveAsk == nil ||
		*detailAfterEarlier.WaitingSince != detailAfterEarlier.ActiveAsk.CreatedAt {
		t.Fatalf("expected waiting_since=%q (open ask created_at), got %v", detailAfterEarlier.ActiveAsk.CreatedAt, detailAfterEarlier.WaitingSince)
	}
}

func TestWorkItemCrossSessionUnboundAskAnswerEmitsStatusActivityAndSource(t *testing.T) {
	ctx := context.Background()
	fx, _, _ := newRealJournalFixture(t)
	scopeA := workitem.InternalCallerScope{RunID: "run_unbound_ask", SessionID: fx.sessA, BotID: fx.botA}

	// Create an unbound work item (SessionID == nil).
	item, err := fx.svc.InternalCreateItem(ctx, scopeA, workitem.CreateInput{
		OwnerBotID: fx.botA,
		Title:      "Unbound cross-session item",
		Status:     workitem.StatusInProgress,
	})
	if err != nil {
		t.Fatalf("InternalCreateItem unbound: %v", err)
	}
	if item.SessionID != nil {
		t.Fatalf("expected item.SessionID=nil, got %q", *item.SessionID)
	}

	// Bot asks from sessA on the unbound item -> transitions to needs_you and records ask source in sessA.
	itemID := item.ID
	askRes, err := fx.svc.AskOnWorkItem(ctx, scopeA, workitem.AskOnWorkItemInput{
		ItemID:   &itemID,
		Question: "Proceed with unbound item?",
		Options:  []workitem.AskOption{{ID: "yes", Label: "Yes"}},
	}, nil)
	if err != nil {
		t.Fatalf("AskOnWorkItem unbound: %v", err)
	}
	if askRes.Comment.Source == nil || askRes.Comment.Source.SessionID != fx.sessA {
		t.Fatalf("expected ask source in sessA, got %+v", askRes.Comment.Source)
	}

	// User answers the ask -> item transitions needs_you -> in_progress.
	// Even though item.SessionID is nil, executeAskAnswer must fall back to ask.source_session_id (sessA)
	// and backfill the generated status_change comment's source anchor.
	if _, err := fx.svc.ResolveChoiceInbox(ctx, fx.inbSvc, askRes.InboxItem.ID, inbox.ResolveInput{
		Decision: inbox.ChoiceResolutionDecision{
			Kind:              string(inbox.KindChoice),
			SelectedOptionIDs: []string{"yes"},
		},
		DecidedVia: "app",
	}, nil); err != nil {
		t.Fatalf("ResolveChoiceInbox unbound: %v", err)
	}

	detail, err := fx.svc.GetItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetItem after unbound answer: %v", err)
	}
	var statusCmt *workitem.CommentView
	for i := range detail.Comments {
		if detail.Comments[i].Kind == workitem.CommentKindStatusChange {
			statusCmt = &detail.Comments[i]
		}
	}
	if statusCmt == nil || statusCmt.Source == nil || statusCmt.Source.SessionID != fx.sessA || !statusCmt.Source.Reachable {
		t.Fatalf("expected status_change comment to fall back to sessA with reachable source, got %+v", statusCmt)
	}
}
