package mailbox_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/constants"
)

type mailTestActor struct {
	BotID     string
	BotName   string
	SessionID string
}

type recordingScheduler struct {
	mu          sync.Mutex
	submissions []ports.RunSubmissionRequest
}

func (s *recordingScheduler) SubmitMessage(_ context.Context, req ports.RunSubmissionRequest) (ports.RunSubmissionResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.submissions = append(s.submissions, req)
	runID := "run_mail_test_" + string(rune('a'+len(s.submissions)-1))
	return ports.RunSubmissionResult{RunID: &runID, Disposition: "started"}, nil
}

func (s *recordingScheduler) IsRunActive(_ string) bool               { return false }
func (s *recordingScheduler) ActiveRunID(_ string) string             { return "" }
func (s *recordingScheduler) RunDoneChannel(_ string) <-chan struct{} { return nil }
func (s *recordingScheduler) ReleaseLLMSlot(_ context.Context, _, _, _, _ string) error {
	return nil
}

func (s *recordingScheduler) ReacquireLLMSlot(_ context.Context, _, _ string, _ int) error {
	return nil
}

func (s *recordingScheduler) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.submissions)
}

func openMailTestDB(t *testing.T) *dal.DBPair {
	t.Helper()
	db, err := dal.Open(context.Background(), dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func seedMailActor(t *testing.T, db *dal.DBPair, name string) mailTestActor {
	t.Helper()
	ctx := context.Background()
	botID, err := constants.NewPrefixedID(constants.PrefixBot)
	if err != nil {
		t.Fatalf("NewPrefixedID bot: %v", err)
	}
	sessID, err := constants.NewPrefixedID(constants.PrefixSession)
	if err != nil {
		t.Fatalf("NewPrefixedID session: %v", err)
	}
	now := db.NowISO()
	err = db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if cErr := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID:               botID,
			Name:             name,
			NameKey:          strings.ToLower(name),
			DefaultHarnessID: "native",
			Enabled:          1,
			Revision:         1,
			CreatedAt:        now,
			UpdatedAt:        now,
		}); cErr != nil {
			return nil, cErr
		}
		if cErr := tx.Session.WithContext(ctx).Create(&model.Session{
			ID:          sessID,
			SessionKind: "home",
			BotID:       botID,
			HarnessID:   "native",
			Title:       "Home " + name,
			Revision:    1,
			CreatedAt:   now,
			UpdatedAt:   now,
		}); cErr != nil {
			return nil, cErr
		}
		return nil, nil
	})
	if err != nil {
		t.Fatalf("seedMailActor(%s): %v", name, err)
	}
	return mailTestActor{BotID: botID, BotName: name, SessionID: sessID}
}

func countAllSessions(t *testing.T, db *dal.DBPair) int64 {
	t.Helper()
	var n int64
	if err := db.ReaderDB.WithContext(context.Background()).Model(&model.Session{}).Count(&n).Error; err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	return n
}

func TestMailboxStatusNeverCreatesGhostSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openMailTestDB(t)
	sched := &recordingScheduler{}

	alice := seedMailActor(t, db, "Alice")
	_ = seedMailActor(t, db, "Bob")
	beforeSessions := countAllSessions(t, db)

	svc, err := mailbox.NewMailboxService(db, mailbox.WithMailboxScheduler(sched), mailbox.WithMailboxCoalesceWindow(0))
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	defer svc.Close()

	// 1. Sending kind=status without --item physically does not wake Bob or create any session.
	res1, err := svc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: alice.SessionID,
		FromBotID:     alice.BotID,
		To:            "Bob",
		Kind:          mailbox.BotMessageKindStatus,
		Body:          "Step 1 finished cleanly",
		WakeTarget:    true,
	})
	if err != nil {
		t.Fatalf("Send status to Bob: %v", err)
	}
	if res1.CreatedSession || res1.Delivered || res1.Recorded {
		t.Fatalf("expected created_session=false delivered=false recorded=false for bare status, got %+v", res1)
	}
	if sched.count() != 0 {
		t.Fatalf("expected 0 scheduler wakes for status mail, got %d", sched.count())
	}
	if after := countAllSessions(t, db); after != beforeSessions {
		t.Fatalf("status mail must never create ghost sessions: before=%d after=%d", beforeSessions, after)
	}
}

func TestMailboxSchedulerInjectionAutoConsumesAndDeduplicatesInbox(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openMailTestDB(t)
	sched := &recordingScheduler{}

	alice := seedMailActor(t, db, "AliceDedupe")
	bob := seedMailActor(t, db, "BobDedupe")

	svc, err := mailbox.NewMailboxService(db, mailbox.WithMailboxScheduler(sched), mailbox.WithMailboxCoalesceWindow(0))
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	defer svc.Close()

	swarmID := "swm_dedupe_inbox"
	now := db.NowISO()
	if err := db.WriterQuery.DelegationTask.WithContext(ctx).Create(&model.DelegationTask{
		ID:                   "stask_dedupe_inbox_1",
		SwarmID:              swarmID,
		CoordinatorSessionID: alice.SessionID,
		Title:                "Dedupe inbox swarm scope",
		Status:               "running",
		AssignedBotID:        &bob.BotID,
		AssignedSessionID:    &bob.SessionID,
		OriginBotID:          &alice.BotID,
		Revision:             1,
		CreatedAt:            now,
		UpdatedAt:            now,
	}); err != nil {
		t.Fatalf("seed delegation_task for swarm scope: %v", err)
	}

	// 1. Wake-injected handoff -> delivered via scheduler -> auto-marked consumed with delivered_at + consumed_at.
	wokeHandoff, err := svc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: alice.SessionID,
		FromBotID:     alice.BotID,
		To:            bob.SessionID,
		SwarmID:       &swarmID,
		Kind:          mailbox.BotMessageKindHandoff,
		Body:          "Injected directly into dialogue",
		WakeTarget:    true,
	})
	if err != nil {
		t.Fatalf("Send woke handoff: %v", err)
	}
	if wokeHandoff.Message.Status != mailbox.BotMessageStatusConsumed {
		t.Fatalf("expected woke handoff status=consumed, got %s", wokeHandoff.Message.Status)
	}
	if wokeHandoff.Message.DeliveredAt == nil || wokeHandoff.Message.ConsumedAt == nil {
		t.Fatalf("expected delivered_at and consumed_at timestamps on woke handoff, got %+v", wokeHandoff.Message)
	}

	// 2. Wake-injected question via Ask (wait=false) -> auto-marked consumed.
	askRes, err := svc.Ask(ctx, mailbox.MailAskInput{
		FromSessionID: alice.SessionID,
		FromBotID:     alice.BotID,
		To:            bob.SessionID,
		SwarmID:       &swarmID,
		Question:      "Injected question via scheduler",
		Wait:          false,
	})
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if askRes.Message.Status != mailbox.BotMessageStatusConsumed {
		t.Fatalf("expected scheduler-injected question status=consumed, got %s", askRes.Message.Status)
	}

	// 3. Async --wake=false handoff remains pending for pull-only inbox retrieval.
	asyncHandoff, err := svc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: alice.SessionID,
		FromBotID:     alice.BotID,
		To:            bob.SessionID,
		SwarmID:       &swarmID,
		Kind:          mailbox.BotMessageKindHandoff,
		Body:          "Async non-wake handoff",
		WakeTarget:    false,
	})
	if err != nil {
		t.Fatalf("Send async handoff: %v", err)
	}

	// Bob's default inbox MUST contain ONLY the 1 unread async message, zero duplicates of injected messages.
	inbox, err := svc.Inbox(ctx, mailbox.MailInboxInput{
		SessionID:    bob.SessionID,
		BotID:        bob.BotID,
		SwarmID:      &swarmID,
		MarkConsumed: false,
	})
	if err != nil {
		t.Fatalf("Bob Inbox: %v", err)
	}
	if len(inbox) != 1 || inbox[0].ID != asyncHandoff.Message.ID {
		t.Fatalf("expected exactly 1 unread inbox item (%s), got %+v", asyncHandoff.Message.ID, inbox)
	}

	// 4. Cold reply injected into Alice's dialogue is also auto-marked consumed so Alice's inbox stays clean.
	replyRes, err := svc.Reply(ctx, mailbox.MailReplyInput{
		ReplyToMsgID:    askRes.Message.ID,
		FromSessionID:   bob.SessionID,
		FromBotID:       bob.BotID,
		Body:            "Here is my answer",
		ExpectedSwarmID: &swarmID,
	})
	if err != nil {
		t.Fatalf("Reply: %v", err)
	}
	if replyRes.Message.Status != mailbox.BotMessageStatusConsumed {
		t.Fatalf("expected scheduler-injected reply status=consumed, got %s", replyRes.Message.Status)
	}
	aliceInbox, err := svc.Inbox(ctx, mailbox.MailInboxInput{
		SessionID:    alice.SessionID,
		BotID:        alice.BotID,
		SwarmID:      &swarmID,
		MarkConsumed: false,
	})
	if err != nil {
		t.Fatalf("Alice Inbox: %v", err)
	}
	if len(aliceInbox) != 0 {
		t.Fatalf("expected 0 unread items in Alice inbox after reply was injected into dialogue, got %d", len(aliceInbox))
	}
}

func TestMailboxEmitsUnifiedSessionActivityToJournalAndSSE(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openMailTestDB(t)
	sched := &recordingScheduler{}

	store, err := daljournal.NewStore(daljournal.Options{BaseDir: filepath.Join(t.TempDir(), "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	bus := sse.NewEventBus(sse.BusOptions{})
	defer bus.Close()
	coord := sessjournal.NewCoordinator(db, store)
	activityPub := sessjournal.NewActivityPublisher(coord, bus)

	alice := seedMailActor(t, db, "AliceAct")
	bob := seedMailActor(t, db, "BobAct")
	if _, err := coord.InitSession(ctx, alice.SessionID, "", "native", "default", nil, nil); err != nil {
		t.Fatalf("InitSession alice: %v", err)
	}

	sub, err := bus.Subscribe(alice.SessionID, "")
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()

	svc, err := mailbox.NewMailboxService(
		db,
		mailbox.WithMailboxScheduler(sched),
		mailbox.WithMailboxCoalesceWindow(0),
		mailbox.WithMailboxActivityPublisher(activityPub),
	)
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	defer svc.Close()

	// 1. Ask emits mail/asked activity (state=waiting).
	askRes, err := svc.Ask(ctx, mailbox.MailAskInput{
		FromSessionID: alice.SessionID,
		FromBotID:     alice.BotID,
		To:            bob.SessionID,
		Question:      "Can you check build logs?",
		Wait:          false,
	})
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}

	readActivity := func() sessjournal.SessionActivitySSEPayload {
		t.Helper()
		readCtx, readCancel := context.WithTimeout(ctx, 2*time.Second)
		defer readCancel()
		item, ok := sub.Next(readCtx)
		if !ok || item.Event == nil {
			t.Fatal("timed out waiting for session.activity SSE event")
		}
		if item.Event.Event != sse.EventSystemNotice {
			t.Fatalf("expected system.notice SSE event, got %s", item.Event.Event)
		}
		var p sessjournal.SessionActivitySSEPayload
		if uErr := json.Unmarshal(item.Event.Payload, &p); uErr != nil {
			t.Fatalf("unmarshal activity SSE payload: %v", uErr)
		}
		return p
	}

	askedEv := readActivity()
	if askedEv.Code != sessjournal.SessionActivityNoticeCode ||
		askedEv.Metadata.ActivityID != "mail:"+askRes.Message.ID ||
		askedEv.Metadata.Domain != sessjournal.ActivityDomainMail ||
		askedEv.Metadata.Verb != sessjournal.ActivityVerbAsked ||
		askedEv.Metadata.State != "waiting" ||
		askedEv.Metadata.SubjectLabel != "BobAct" ||
		strings.HasPrefix(askedEv.Metadata.SubjectLabel, "@") {
		t.Fatalf("unexpected asked activity payload: %+v", askedEv)
	}

	// 2. Reply refreshes the same activity_id with state=replied.
	if _, err := svc.Reply(ctx, mailbox.MailReplyInput{
		ReplyToMsgID:  askRes.Message.ID,
		FromSessionID: bob.SessionID,
		FromBotID:     bob.BotID,
		Body:          "Build logs are clean",
	}); err != nil {
		t.Fatalf("Reply: %v", err)
	}
	repliedEv := readActivity()
	if repliedEv.Metadata.ActivityID != askedEv.Metadata.ActivityID ||
		repliedEv.Metadata.State != "replied" ||
		!strings.Contains(repliedEv.Metadata.Summary, "Build logs are clean") {
		t.Fatalf("unexpected replied activity update: %+v", repliedEv)
	}

	// 3. Handoff emits mail/handed activity.
	handoffRes, err := svc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: alice.SessionID,
		FromBotID:     alice.BotID,
		To:            bob.SessionID,
		Kind:          mailbox.BotMessageKindHandoff,
		Body:          "Own release checklist",
		WakeTarget:    true,
	})
	if err != nil {
		t.Fatalf("Send handoff: %v", err)
	}
	handedEv := readActivity()
	if handedEv.Metadata.ActivityID != "mail:"+handoffRes.Message.ID ||
		handedEv.Metadata.Domain != sessjournal.ActivityDomainMail ||
		handedEv.Metadata.Verb != sessjournal.ActivityVerbHanded ||
		handedEv.Metadata.State != "delivered" {
		t.Fatalf("unexpected handed activity payload: %+v", handedEv)
	}

	// Verify all 3 activity notices were persisted to session_nodes and .v4.jsonl.
	var nodeCount int64
	if err := db.ReaderDB.WithContext(ctx).Model(&model.SessionNode{}).
		Where("session_id = ? AND kind = ?", alice.SessionID, daljournal.KindSystemNotice).
		Count(&nodeCount).Error; err != nil {
		t.Fatalf("count session_nodes: %v", err)
	}
	if nodeCount != 3 {
		t.Fatalf("expected 3 persisted session.activity nodes, got %d", nodeCount)
	}
}
