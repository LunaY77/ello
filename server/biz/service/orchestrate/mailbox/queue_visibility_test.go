package mailbox

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
)

type queuedStubScheduler struct {
	mu           sync.Mutex
	db           *dal.DBPair
	queueItemID  string
	cancelledIDs []string
}

func (s *queuedStubScheduler) SubmitMessage(ctx context.Context, req ports.RunSubmissionRequest) (ports.RunSubmissionResult, error) {
	s.mu.Lock()
	qid := s.queueItemID
	s.mu.Unlock()
	now := s.db.NowISO()
	_ = s.db.WriterQuery.RunQueueItem.WithContext(ctx).Create(&model.RunQueueItem{
		ID:          qid,
		SessionID:   req.SessionID,
		InputID:     "inp_queued_1",
		PayloadJSON: `{"text":"queued mail"}`,
		Position:    1,
		Priority:    60,
		Status:      "queued",
		TriggerKind: req.TriggerKind,
		CreatedAt:   now,
		UpdatedAt:   now,
	})
	return ports.RunSubmissionResult{
		Disposition: "queued",
		QueueItemID: &qid,
	}, nil
}

func (s *queuedStubScheduler) IsRunActive(_ string) bool { return true }

func (s *queuedStubScheduler) ActiveRunID(_ string) string { return "run_busy_1" }

func (s *queuedStubScheduler) RunDoneChannel(_ string) <-chan struct{} { return nil }

func (s *queuedStubScheduler) ReleaseLLMSlot(_ context.Context, _, _, _, _ string) error { return nil }

func (s *queuedStubScheduler) ReacquireLLMSlot(_ context.Context, _, _ string, _ int) error {
	return nil
}

func (s *queuedStubScheduler) CancelQueueItem(ctx context.Context, _ string, queueItemID string) error {
	s.mu.Lock()
	s.cancelledIDs = append(s.cancelledIDs, queueItemID)
	s.mu.Unlock()
	_, err := s.db.WriterQuery.RunQueueItem.WithContext(ctx).
		Where(s.db.WriterQuery.RunQueueItem.ID.Eq(queueItemID)).
		UpdateSimple(s.db.WriterQuery.RunQueueItem.Status.Value("cancelled"))
	return err
}

// TestMailboxThreeStageQueuedVisibilityAndManualConsumeCancelsQueueItem verifies:
//  1. When SubmitMessage returns Disposition=="queued", bot_messages stays
//     status="pending" with queued_at != nil and delivered_at == nil (NEVER
//     prematurely marked consumed).
//  2. Inbox(IncludeQueued: nil/true) returns the queued message with
//     delivery_state="queued", queued_reason="session_busy", queue_item_id.
//  3. Inbox(IncludeQueued: false) excludes queued messages.
//  4. Inbox(Consume: true) marks the message consumed AND cancels the bound
//     run_queue_item so the recipient is not double-woken after its turn ends.
func TestMailboxThreeStageQueuedVisibilityAndManualConsumeCancelsQueueItem(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	now := db.NowISO()
	const (
		botA  = "bot_mvis_a"
		botB  = "bot_mvis_b"
		sessA = "sess_mvis_a"
		sessB = "sess_mvis_b"
	)
	for _, b := range []*model.Bot{
		{ID: botA, Name: "Sender", NameKey: "sender", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: botB, Name: "Target", NameKey: "target", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterQuery.Bot.WithContext(ctx).Create(b); err != nil {
			t.Fatalf("seed bot %s: %v", b.ID, err)
		}
	}
	for _, s := range []*model.Session{
		{ID: sessA, SessionKind: "home", BotID: botA, HarnessID: "native", Title: "A", Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: sessB, SessionKind: "home", BotID: botB, HarnessID: "native", Title: "B", Revision: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterQuery.Session.WithContext(ctx).Create(s); err != nil {
			t.Fatalf("seed sess %s: %v", s.ID, err)
		}
	}

	sched := &queuedStubScheduler{db: db, queueItemID: "rq_mvis_01"}
	svc, err := NewMailboxService(
		db,
		WithMailboxScheduler(sched),
		WithMailboxCoalesceWindow(0),
	)
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	defer svc.Close()

	sendRes, err := svc.Send(ctx, MailSendInput{
		FromSessionID: sessA,
		FromBotID:     botA,
		To:            sessB,
		Kind:          BotMessageKindHandoff,
		Body:          "Please review once current step finishes.",
		WakeTarget:    true,
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if sendRes.DeliveryDisposition == nil || *sendRes.DeliveryDisposition != "queued" {
		t.Fatalf("expected delivery_disposition=queued, got %+v", sendRes.DeliveryDisposition)
	}

	// Verify DB row stayed pending with queued_at set and delivered_at nil.
	row, err := db.ReaderQuery.BotMessage.WithContext(ctx).Where(db.ReaderQuery.BotMessage.ID.Eq(sendRes.Message.ID)).First()
	if err != nil {
		t.Fatalf("read bot_message: %v", err)
	}
	if row.Status != "pending" || row.QueuedAt == nil || row.DeliveredAt != nil || row.ConsumedAt != nil {
		t.Fatalf("expected 3-stage queued state (status=pending, queued_at!=nil, delivered_at=nil), got %+v", row)
	}

	// Inbox default (IncludeQueued=nil -> true) surfaces queued message with full metadata.
	items, err := svc.Inbox(ctx, MailInboxInput{BotID: botB, SessionID: sessB})
	if err != nil || len(items) != 1 {
		t.Fatalf("Inbox(default) = (%d items, %v), want 1", len(items), err)
	}
	got := items[0]
	if got.DeliveryState != "queued" || got.QueuedAt == nil ||
		got.QueuedReason == nil || *got.QueuedReason != "session_busy" ||
		got.QueueItemID == nil || *got.QueueItemID != "rq_mvis_01" {
		t.Fatalf("unexpected queued inbox metadata: %+v", got)
	}

	// Inbox with IncludeQueued=false hides queued messages.
	incFalse := false
	pendingOnly, err := svc.Inbox(ctx, MailInboxInput{BotID: botB, SessionID: sessB, IncludeQueued: &incFalse})
	if err != nil || len(pendingOnly) != 0 {
		t.Fatalf("Inbox(include_queued=false) = (%d items, %v), want 0", len(pendingOnly), err)
	}

	// Inbox with MarkConsumed=true marks message consumed AND cancels superseded run_queue_item.
	consumed, err := svc.Inbox(ctx, MailInboxInput{BotID: botB, SessionID: sessB, MarkConsumed: true})
	if err != nil || len(consumed) != 1 {
		t.Fatalf("Inbox(mark_consumed=true) = (%d items, %v), want 1", len(consumed), err)
	}
	if consumed[0].DeliveryState != "consumed" || consumed[0].Status != "consumed" || consumed[0].ConsumedAt == nil {
		t.Fatalf("expected consumed state after --mark-consumed, got %+v", consumed[0])
	}
	sched.mu.Lock()
	if len(sched.cancelledIDs) != 1 || sched.cancelledIDs[0] != "rq_mvis_01" {
		sched.mu.Unlock()
		t.Fatalf("expected superseded run_queue_item cancelled, got %v", sched.cancelledIDs)
	}
	sched.mu.Unlock()
}
