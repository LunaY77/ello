package workitem_test

import (
	"context"
	"sync"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
)

type recordedWorkItemActivity struct {
	sessionID string
	runID     *string
	event     sessjournal.SessionActivityEvent
}

type fakeWorkItemActivityPublisher struct {
	mu     sync.Mutex
	events []recordedWorkItemActivity
}

func (f *fakeWorkItemActivityPublisher) PublishActivity(
	_ context.Context,
	sessionID string,
	event sessjournal.SessionActivityEvent,
	runID *string,
) (*model.SessionNode, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ridCopy *string
	if runID != nil {
		v := *runID
		ridCopy = &v
	}
	f.events = append(f.events, recordedWorkItemActivity{
		sessionID: sessionID,
		runID:     ridCopy,
		event:     event,
	})
	return &model.SessionNode{NodeID: "node_fake", Seq: int64(len(f.events))}, nil
}

func (f *fakeWorkItemActivityPublisher) snapshot() []recordedWorkItemActivity {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedWorkItemActivity, len(f.events))
	copy(out, f.events)
	return out
}

func TestWorkItemActivityPublisherEmitsOnCreateAndTransitions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	const (
		botID  = "bot_wi_act_1"
		sessID = "sess_wi_act_1"
		runID  = "run_wi_act_1"
	)
	if err := db.WriterDB.Create(&model.Bot{
		ID: botID, Name: "ItemActBot", NameKey: "itemactbot", DefaultHarnessID: "native",
		Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := db.WriterDB.Create(&model.Session{
		ID: sessID, SessionKind: "home", BotID: botID, HarnessID: "native", Title: "Home",
		Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed session: %v", err)
	}

	svc, err := workitem.NewService(db, "", nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	pub := &fakeWorkItemActivityPublisher{}
	svc.SetActivityPublisher(pub)

	caller := workitem.InternalCallerScope{RunID: runID, SessionID: sessID, BotID: botID}
	sidCopy := sessID
	originCopy := botID
	created, err := svc.InternalCreateItem(ctx, caller, workitem.CreateInput{
		OwnerBotID:  botID,
		OriginBotID: &originCopy,
		SessionID:   &sidCopy,
		Title:       "Deliver unified activity stream",
		Status:      workitem.StatusPlanned,
	})
	if err != nil {
		t.Fatalf("InternalCreateItem: %v", err)
	}

	// Title-only update without status change must NOT emit duplicate status-transition activity.
	newTitle := "Deliver unified 4-domain activity stream"
	if _, err := svc.InternalUpdateItem(ctx, caller, created.ID, workitem.UpdateInput{
		AutoRevision: true,
		Title:        &newTitle,
	}); err != nil {
		t.Fatalf("InternalUpdateItem title-only: %v", err)
	}

	// Transition planned -> in_progress -> waiting -> done.
	for _, next := range []workitem.Status{workitem.StatusInProgress, workitem.StatusWaiting, workitem.StatusDone} {
		st := next
		in := workitem.UpdateInput{AutoRevision: true, Status: &st}
		if next == workitem.StatusWaiting {
			note := "Waiting for CI"
			in.SetWaitingNote = true
			in.WaitingNote = &note
		}
		if _, err := svc.InternalUpdateItem(ctx, caller, created.ID, in); err != nil {
			t.Fatalf("InternalUpdateItem -> %s: %v", next, err)
		}
	}

	// Create a second item and cancel it to cover cancelled state too.
	created2, err := svc.InternalCreateItem(ctx, caller, workitem.CreateInput{
		OwnerBotID:  botID,
		OriginBotID: &originCopy,
		SessionID:   &sidCopy,
		Title:       "Obsolete task",
		Status:      workitem.StatusPlanned,
	})
	if err != nil {
		t.Fatalf("InternalCreateItem #2: %v", err)
	}
	cancelled := workitem.StatusCancelled
	if _, err := svc.InternalUpdateItem(ctx, caller, created2.ID, workitem.UpdateInput{
		AutoRevision: true,
		Status:       &cancelled,
	}); err != nil {
		t.Fatalf("InternalUpdateItem -> cancelled: %v", err)
	}

	got := pub.snapshot()
	wantStates := []string{"planned", "in_progress", "waiting", "done", "planned", "cancelled"}
	if len(got) != len(wantStates) {
		t.Fatalf("published %d work_item activities, want %d: %+v", len(got), len(wantStates), got)
	}
	for i, wantState := range wantStates {
		ev := got[i]
		if ev.sessionID != sessID {
			t.Fatalf("[%d] sessionID = %q, want %q", i, ev.sessionID, sessID)
		}
		if ev.runID == nil || *ev.runID != runID {
			t.Fatalf("[%d] runID = %v, want %q", i, ev.runID, runID)
		}
		if ev.event.Domain != sessjournal.ActivityDomainWorkItem ||
			ev.event.Verb != sessjournal.ActivityVerbItemUpdated ||
			ev.event.State != wantState ||
			ev.event.TargetKind != sessjournal.ActivityTargetWorkItem {
			t.Fatalf("[%d] unexpected activity event: %+v", i, ev.event)
		}
		if ev.event.TargetID == "" || ev.event.SubjectLabel == "" || ev.event.Summary == "" {
			t.Fatalf("[%d] missing required label/summary/target: %+v", i, ev.event)
		}
	}
	if got[2].event.Summary != "Waiting: Waiting for CI" {
		t.Fatalf("waiting summary = %q, want %q", got[2].event.Summary, "Waiting: Waiting for CI")
	}
}

func TestWorkItemAskNeedsYouEmitsFreshActivityPerAsk(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	const (
		botID  = "bot_wi_dedup_1"
		sessID = "sess_wi_dedup_1"
		runID  = "run_wi_dedup_1"
	)
	if err := db.WriterDB.Create(&model.Bot{
		ID: botID, Name: "DedupBot", NameKey: "dedupbot", DefaultHarnessID: "native",
		Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := db.WriterDB.Create(&model.Session{
		ID: sessID, SessionKind: "home", BotID: botID, HarnessID: "native", Title: "Home",
		Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed session: %v", err)
	}

	svc, err := workitem.NewService(db, "", nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	pub := &fakeWorkItemActivityPublisher{}
	svc.SetActivityPublisher(pub)

	caller := workitem.InternalCallerScope{RunID: runID, SessionID: sessID, BotID: botID}
	sidCopy := sessID
	originCopy := botID
	created, err := svc.InternalCreateItem(ctx, caller, workitem.CreateInput{
		OwnerBotID:  botID,
		OriginBotID: &originCopy,
		SessionID:   &sidCopy,
		Title:       "Confirm release rollout",
		Status:      workitem.StatusInProgress,
	})
	if err != nil {
		t.Fatalf("InternalCreateItem: %v", err)
	}

	// 1st ask transitions in_progress -> needs_you (emits 1 needs_you activity).
	itemID := created.ID
	ask1, err := svc.AskOnWorkItem(ctx, caller, workitem.AskOnWorkItemInput{
		ItemID:   &itemID,
		Question: "Deploy canary first?",
		Options:  []workitem.AskOption{{ID: "yes", Label: "Yes"}},
	}, nil)
	if err != nil {
		t.Fatalf("AskOnWorkItem #1: %v", err)
	}

	// 2nd and 3rd asks keep status=needs_you (needs_you -> needs_you): each follow-up ask emits a fresh activity node for source anchoring.
	openAskIDs := []string{ask1.InboxItem.ID}
	for i := 2; i <= 3; i++ {
		nextAsk, aErr := svc.AskOnWorkItem(ctx, caller, workitem.AskOnWorkItemInput{
			ItemID:   &itemID,
			Question: "Follow-up question while still needs_you?",
			Options:  []workitem.AskOption{{ID: "ok", Label: "OK"}},
		}, nil)
		if aErr != nil {
			t.Fatalf("AskOnWorkItem #%d: %v", i, aErr)
		}
		openAskIDs = append(openAskIDs, nextAsk.InboxItem.ID)
	}

	// Public AskNeedsYou while still in needs_you also emits a fresh activity node.
	cur, err := svc.GetItem(ctx, itemID)
	if err != nil {
		t.Fatalf("GetItem: %v", err)
	}
	askPub, err := svc.AskNeedsYou(ctx, itemID, workitem.AskNeedsYouInput{
		ExpectedRevision: cur.Revision,
		Question:         "Public re-ask while needs_you?",
		Options:          []inbox.ChoiceOption{{ID: "a", Label: "A"}},
	})
	if err != nil {
		t.Fatalf("AskNeedsYou on needs_you: %v", err)
	}

	// Cancelling all coexisting open asks transitions needs_you -> in_progress on the final cancel (emits 1 in_progress activity).
	for _, id := range openAskIDs {
		if _, err := svc.CancelAsk(ctx, caller, id, nil, nil); err != nil {
			t.Fatalf("CancelAsk %s: %v", id, err)
		}
	}
	if _, err := svc.CancelAsk(ctx, caller, askPub.InboxItem.ID, nil, nil); err != nil {
		t.Fatalf("CancelAsk: %v", err)
	}

	// Asking again transitions in_progress -> needs_you (emits 1 needs_you activity).
	if _, err := svc.AskOnWorkItem(ctx, caller, workitem.AskOnWorkItemInput{
		ItemID:   &itemID,
		Question: "Ready after resume?",
		Options:  []workitem.AskOption{{ID: "go", Label: "Go"}},
	}, nil); err != nil {
		t.Fatalf("AskOnWorkItem after resume: %v", err)
	}

	// Auto-creating a new work item directly in needs_you (ItemID == nil) emits 1 needs_you activity.
	autoAsk, err := svc.AskOnWorkItem(ctx, caller, workitem.AskOnWorkItemInput{
		Question: "Auto-created ask item?",
		Options:  []workitem.AskOption{{ID: "y", Label: "Yes"}},
	}, nil)
	if err != nil {
		t.Fatalf("AskOnWorkItem auto-create: %v", err)
	}

	_ = ask1
	got := pub.snapshot()
	wantStates := []string{
		"in_progress",
		"needs_you",
		"needs_you",
		"needs_you",
		"needs_you",
		"in_progress",
		"needs_you",
		"needs_you",
	}
	if len(got) != len(wantStates) {
		t.Fatalf("published %d work_item activities, want %d (fresh activity per ask): %+v", len(got), len(wantStates), got)
	}
	for i, want := range wantStates {
		if got[i].event.State != want {
			t.Fatalf("[%d] state = %q, want %q", i, got[i].event.State, want)
		}
	}
	if got[len(got)-1].event.EntityID != autoAsk.Item.ID {
		t.Fatalf("last activity entity_id = %q, want auto-created item %q", got[len(got)-1].event.EntityID, autoAsk.Item.ID)
	}
}
