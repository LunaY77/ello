package github_test

import (
	"context"
	"sync"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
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
