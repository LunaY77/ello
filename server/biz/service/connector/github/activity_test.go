package github_test

import (
	"context"
	"sync"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/connector/github"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
)

type recordedWatchActivity struct {
	sessionID string
	event     sessjournal.SessionActivityEvent
}

type fakeWatchActivityPublisher struct {
	mu     sync.Mutex
	events []recordedWatchActivity
}

func (f *fakeWatchActivityPublisher) PublishActivity(
	_ context.Context,
	sessionID string,
	event sessjournal.SessionActivityEvent,
	_ *string,
) (*model.SessionNode, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, recordedWatchActivity{
		sessionID: sessionID,
		event:     event,
	})
	return &model.SessionNode{NodeID: "node_watch", Seq: int64(len(f.events))}, nil
}

func (f *fakeWatchActivityPublisher) snapshot() []recordedWatchActivity {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedWatchActivity, len(f.events))
	copy(out, f.events)
	return out
}

func TestWatchPRAndCancelEmitSessionActivity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	const (
		botID  = "bot_gh_act_1"
		sessID = "sess_gh_act_1"
	)
	if err := db.WriterDB.Create(&model.Bot{
		ID: botID, Name: "GHWatchBot", NameKey: "ghwatchbot", DefaultHarnessID: "native",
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

	svc := github.NewGitHubService(db, nil, nil, nil)
	pub := &fakeWatchActivityPublisher{}
	svc.SetActivityPublisher(pub)

	sid := sessID
	view, err := svc.WatchPR(ctx, github.WatchPRInput{
		Subject:        "LunaY77/ello#362",
		BotID:          botID,
		SessionID:      &sid,
		TimeoutSeconds: 3600,
		FixAttempt:     1,
		MaxFix:         2,
	})
	if err != nil {
		t.Fatalf("WatchPR: %v", err)
	}
	// Re-arming the same active PR watch is idempotent and must NOT emit a duplicate watch_armed event.
	if _, err := svc.WatchPR(ctx, github.WatchPRInput{
		Subject:        "LunaY77/ello#362",
		BotID:          botID,
		SessionID:      &sid,
		TimeoutSeconds: 3600,
		FixAttempt:     1,
		MaxFix:         2,
	}); err != nil {
		t.Fatalf("WatchPR second call: %v", err)
	}

	if _, err := svc.CancelWatchPR(ctx, view.WaitID, botID); err != nil {
		t.Fatalf("CancelWatchPR: %v", err)
	}
	// Second cancel is idempotent and must NOT emit a duplicate watch_cancelled event.
	if _, err := svc.CancelWatchPR(ctx, view.WaitID, botID); err != nil {
		t.Fatalf("CancelWatchPR second call: %v", err)
	}

	got := pub.snapshot()
	if len(got) != 2 {
		t.Fatalf("expected 2 watch activities (armed + cancelled), got %d: %+v", len(got), got)
	}

	armed := got[0]
	if armed.sessionID != sessID ||
		armed.event.Domain != sessjournal.ActivityDomainWatch ||
		armed.event.Verb != sessjournal.ActivityVerbWatchArmed ||
		armed.event.State != "running" ||
		armed.event.SubjectLabel != "PR LunaY77/ello#362" ||
		armed.event.Summary != "" ||
		armed.event.TargetKind != sessjournal.ActivityTargetURL ||
		armed.event.TargetID != "https://github.com/LunaY77/ello/pull/362" ||
		armed.event.ActivityID != "watch:"+view.WaitID {
		t.Fatalf("unexpected watch_armed activity: %+v", armed)
	}

	cancelled := got[1]
	if cancelled.sessionID != sessID ||
		cancelled.event.Domain != sessjournal.ActivityDomainWatch ||
		cancelled.event.Verb != sessjournal.ActivityVerbWatchCancelled ||
		cancelled.event.State != "cancelled" ||
		cancelled.event.SubjectLabel != "PR LunaY77/ello#362" ||
		cancelled.event.Summary != "" ||
		cancelled.event.TargetKind != sessjournal.ActivityTargetURL ||
		cancelled.event.TargetID != "https://github.com/LunaY77/ello/pull/362" ||
		cancelled.event.ActivityID != "watch:"+view.WaitID {
		t.Fatalf("unexpected watch_cancelled activity: %+v", cancelled)
	}
}

func TestWatchPRWorkItemAutoResolutionLinkAndTimelineEvents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	const (
		botID      = "bot_gh_wi_1"
		sessDirect = "sess_gh_wi_direct"
		sessLink   = "sess_gh_wi_link"
		sessMulti  = "sess_gh_wi_multi"
	)
	if err := db.WriterDB.Create(&model.Bot{
		ID: botID, Name: "GHWorkItemBot", NameKey: "ghworkitembot", DefaultHarnessID: "native",
		Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	for _, sid := range []string{sessDirect, sessLink, sessMulti} {
		if err := db.WriterDB.Create(&model.Session{
			ID: sid, SessionKind: "delegation", BotID: botID, HarnessID: "native", Title: sid,
			Revision: 1, CreatedAt: now, UpdatedAt: now,
		}).Error; err != nil {
			t.Fatalf("seed session %s: %v", sid, err)
		}
	}

	wiSvc, err := workitem.NewService(db, "", nil)
	if err != nil {
		t.Fatalf("workitem.NewService: %v", err)
	}
	ghSvc := github.NewGitHubService(db, nil, nil, nil)

	// 1. Direct session binding: 1 completed item + 1 active item -> uniquely resolves the active item!
	sidDirect := sessDirect
	if _, err := wiSvc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: botID, SessionID: &sidDirect, Title: "Already done", Status: workitem.StatusDone,
	}); err != nil {
		t.Fatalf("create done item: %v", err)
	}
	activeDirect, err := wiSvc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: botID, SessionID: &sidDirect, Title: "Active PR item", Status: workitem.StatusInProgress,
	})
	if err != nil {
		t.Fatalf("create activeDirect: %v", err)
	}

	w1, err := ghSvc.WatchPR(ctx, github.WatchPRInput{
		Subject:        "LunaY77/ello#369",
		BotID:          botID,
		SessionID:      &sidDirect,
		TimeoutSeconds: 3600,
		FixAttempt:     1,
		MaxFix:         2,
	})
	if err != nil {
		t.Fatalf("WatchPR auto-resolve direct: %v", err)
	}
	if w1.WorkItemID == nil || *w1.WorkItemID != activeDirect.ID {
		t.Fatalf("expected auto-resolved work_item_id=%s, got %v", activeDirect.ID, w1.WorkItemID)
	}
	// Idempotent re-arm must NOT duplicate the timeline comment or PR link.
	if _, err := ghSvc.WatchPR(ctx, github.WatchPRInput{
		Subject:        "LunaY77/ello#369",
		BotID:          botID,
		SessionID:      &sidDirect,
		TimeoutSeconds: 3600,
		FixAttempt:     1,
		MaxFix:         2,
	}); err != nil {
		t.Fatalf("WatchPR idempotent re-arm: %v", err)
	}
	// CancelWatchPR records cancellation once; second cancel is idempotent.
	if _, err := ghSvc.CancelWatchPR(ctx, w1.WaitID, botID); err != nil {
		t.Fatalf("CancelWatchPR #1: %v", err)
	}
	if _, err := ghSvc.CancelWatchPR(ctx, w1.WaitID, botID); err != nil {
		t.Fatalf("CancelWatchPR #2: %v", err)
	}

	detailDirect, err := wiSvc.GetItem(ctx, activeDirect.ID)
	if err != nil {
		t.Fatalf("GetItem activeDirect: %v", err)
	}
	var prLinkCount int
	for _, l := range detailDirect.Links {
		if l.LinkKind == workitem.LinkKindGitHubPR && l.TargetRef == "LunaY77/ello#369" {
			prLinkCount++
		}
	}
	if prLinkCount != 1 {
		t.Fatalf("expected 1 auto-bound PR link, got %d (%+v)", prLinkCount, detailDirect.Links)
	}
	var directSys []string
	for _, c := range detailDirect.Comments {
		if c.AuthorKind == workitem.CommentAuthorSystem {
			directSys = append(directSys, c.Body)
		}
	}
	wantDirect := []string{
		"开始监听 PR LunaY77/ello#369",
		"已取消监听 PR LunaY77/ello#369",
	}
	if len(directSys) != len(wantDirect) || directSys[0] != wantDirect[0] || directSys[1] != wantDirect[1] {
		t.Fatalf("direct system comments = %#v, want %#v", directSys, wantDirect)
	}

	// 2. Auto-resolve via work_item_links(link_kind="session").
	linkedItem, err := wiSvc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: botID, Title: "Linked session item", Status: workitem.StatusInProgress,
	})
	if err != nil {
		t.Fatalf("create linkedItem: %v", err)
	}
	if _, err := wiSvc.AddLink(ctx, linkedItem.ID, workitem.CreateLinkInput{
		LinkKind: workitem.LinkKindSession, TargetRef: sessLink, Label: "执行会话",
	}); err != nil {
		t.Fatalf("AddLink session: %v", err)
	}
	sidLink := sessLink
	w2, err := ghSvc.WatchPR(ctx, github.WatchPRInput{
		Subject:        "LunaY77/ello#370",
		BotID:          botID,
		SessionID:      &sidLink,
		TimeoutSeconds: 3600,
		FixAttempt:     1,
		MaxFix:         2,
	})
	if err != nil {
		t.Fatalf("WatchPR auto-resolve via link: %v", err)
	}
	if w2.WorkItemID == nil || *w2.WorkItemID != linkedItem.ID {
		t.Fatalf("expected auto-resolved work_item_id=%s via link, got %v", linkedItem.ID, w2.WorkItemID)
	}

	// 3. Ambiguous session with 2 active items must NOT guess or auto-bind either item.
	sidMulti := sessMulti
	if _, err := wiSvc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: botID, SessionID: &sidMulti, Title: "Active 1", Status: workitem.StatusInProgress,
	}); err != nil {
		t.Fatalf("create multi #1: %v", err)
	}
	if _, err := wiSvc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: botID, SessionID: &sidMulti, Title: "Active 2", Status: workitem.StatusWaiting,
	}); err != nil {
		t.Fatalf("create multi #2: %v", err)
	}
	w3, err := ghSvc.WatchPR(ctx, github.WatchPRInput{
		Subject:        "LunaY77/ello#371",
		BotID:          botID,
		SessionID:      &sidMulti,
		TimeoutSeconds: 3600,
		FixAttempt:     1,
		MaxFix:         2,
	})
	if err != nil {
		t.Fatalf("WatchPR ambiguous session: %v", err)
	}
	if w3.WorkItemID != nil {
		t.Fatalf("expected nil work_item_id when session has 2 active items, got %q", *w3.WorkItemID)
	}
}
