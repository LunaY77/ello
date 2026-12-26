package scheduler

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	sessionjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type syncLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type steerableTestHandle struct {
	runID     string
	releaseCh chan RunOutcome
	mu        sync.Mutex
	steered   []RunInputItem
}

func (h *steerableTestHandle) RunID() string { return h.runID }
func (h *steerableTestHandle) PID() int      { return 0 }
func (h *steerableTestHandle) Steer(_ context.Context, item RunInputItem) (bool, error) {
	h.mu.Lock()
	h.steered = append(h.steered, item)
	h.mu.Unlock()
	return true, nil
}
func (h *steerableTestHandle) Cancel(_ context.Context) error    { return nil }
func (h *steerableTestHandle) ForceKill(_ context.Context) error { return nil }
func (h *steerableTestHandle) Wait(ctx context.Context) (RunOutcome, error) {
	select {
	case out := <-h.releaseCh:
		return out, nil
	case <-ctx.Done():
		return RunOutcome{Status: RunStatusCancelled}, nil
	}
}

type steerableTestRunner struct {
	liveSteer bool
	startedCh chan *steerableTestHandle
}

func (r *steerableTestRunner) Capabilities(_ sse.HarnessID) RunnerCapabilities {
	return RunnerCapabilities{LiveSteer: r.liveSteer}
}

func (r *steerableTestRunner) StartRun(_ context.Context, req RunExecRequest) (RunHandle, error) {
	h := &steerableTestHandle{runID: req.RunID, releaseCh: make(chan RunOutcome, 1)}
	r.startedCh <- h
	return h, nil
}

// TestSwarmCriticalPriorityLiveSteerAndWakeDelayWarning verifies:
//  1. `swarm_critical_wake` gets PrioritySwarmCritical (90), outranking
//     `mailbox_wake` (PriorityDelegation = 80) while remaining below interactive user (100).
//  2. `mailbox_wake` and `swarm_critical_wake` trigger LiveSteer when the
//     active runner advertises LiveSteer=true and dispatchID is nil.
//  3. CheckDelayedWakeQueueItems emits `wake_delivery_delayed` once per
//     delayed wake item (>30s) and never duplicates on subsequent sweeps.
func TestSwarmCriticalPriorityLiveSteerAndWakeDelayWarning(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tmp := t.TempDir()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	store, err := daljournal.NewStore(daljournal.Options{BaseDir: filepath.Join(tmp, "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	bus := sse.NewEventBus(sse.BusOptions{})
	defer bus.Close()
	coord := sessionjournal.NewCoordinator(db, store)

	var logBuf syncLogBuffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))

	runner := &steerableTestRunner{liveSteer: true, startedCh: make(chan *steerableTestHandle, 8)}
	sched := NewRunScheduler(RunSchedulerOptions{
		DB:      db,
		Journal: coord,
		Runner:  runner,
		Bus:     bus,
		Gate:    NewConcurrencyGate(nil, nil),
		Logger:  logger,
	})
	sessID := seedQueueOrderingSession(t, db)

	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "u0", Text: "active"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("submit active run: %v", err)
	}
	hActive := <-runner.startedCh

	// Both mailbox_wake and swarm_critical_wake must LiveSteer on a LiveSteer-capable runner.
	sub1, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "m1", Text: "mail wake", SourceKind: "mailbox_wake"}, DeliveryAuto, "mailbox_wake", nil)
	if err != nil || sub1.Disposition != "steered" {
		t.Fatalf("mailbox_wake SubmitMessage = (%+v, %v), want steered", sub1, err)
	}
	sub2, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "s1", Text: "swarm critical wake", SourceKind: "swarm_critical_wake"}, DeliveryAuto, "swarm_critical_wake", nil)
	if err != nil || sub2.Disposition != "steered" {
		t.Fatalf("swarm_critical_wake SubmitMessage = (%+v, %v), want steered", sub2, err)
	}
	hActive.mu.Lock()
	if len(hActive.steered) != 2 {
		hActive.mu.Unlock()
		t.Fatalf("expected 2 steered inputs, got %d", len(hActive.steered))
	}
	hActive.mu.Unlock()

	// Explicit DeliveryQueue checks priority ordering: interactive(100) > swarm_critical(90) > mailbox_wake(80).
	qMail, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "qm", Text: "normal mail"}, DeliveryQueue, "mailbox_wake", nil)
	if err != nil || qMail.QueueItemID == nil {
		t.Fatalf("queue mailbox_wake: (%+v, %v)", qMail, err)
	}
	qCrit, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "qc", Text: "critical wake"}, DeliveryQueue, "swarm_critical_wake", nil)
	if err != nil || qCrit.QueueItemID == nil {
		t.Fatalf("queue swarm_critical_wake: (%+v, %v)", qCrit, err)
	}
	qUser, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "qu", Text: "user msg"}, DeliveryQueue, "user", nil)
	if err != nil || qUser.QueueItemID == nil {
		t.Fatalf("queue user: (%+v, %v)", qUser, err)
	}

	listed, err := sched.ListQueue(ctx, sessID)
	if err != nil || len(listed) != 3 {
		t.Fatalf("ListQueue = (%d, %v), want 3", len(listed), err)
	}
	if listed[0].ID != *qUser.QueueItemID || listed[1].ID != *qCrit.QueueItemID || listed[2].ID != *qMail.QueueItemID {
		t.Fatalf("unexpected priority queue order: got [%s(%d), %s(%d), %s(%d)]",
			listed[0].ID, listed[0].Priority, listed[1].ID, listed[1].Priority, listed[2].ID, listed[2].Priority)
	}

	// Backdate qCrit by 45s and verify wake_delivery_delayed fires ONCE across two sweeps.
	oldTS := time.Now().UTC().Add(-45 * time.Second).Format("2006-01-02T15:04:05.000Z")
	if _, err := db.WriterQuery.RunQueueItem.WithContext(ctx).
		Where(db.WriterQuery.RunQueueItem.ID.Eq(*qCrit.QueueItemID)).
		UpdateSimple(db.WriterQuery.RunQueueItem.CreatedAt.Value(oldTS)); err != nil {
		t.Fatalf("backdate queue item: %v", err)
	}
	sched.CheckDelayedWakeQueueItems(ctx)
	sched.CheckDelayedWakeQueueItems(ctx)
	if count := strings.Count(logBuf.String(), "wake_delivery_delayed"); count != 1 {
		t.Fatalf("expected exactly 1 wake_delivery_delayed warning log across two sweeps, got %d:\n%s", count, logBuf.String())
	}
	if !strings.Contains(logBuf.String(), *qCrit.QueueItemID) {
		t.Fatalf("expected wake_delivery_delayed warning log with queue_item_id, got:\n%s", logBuf.String())
	}

	// Release active run and drain queued runs cleanly.
	hActive.releaseCh <- RunOutcome{Status: RunStatusCompleted}
	for i := range 3 {
		select {
		case next := <-runner.startedCh:
			next.releaseCh <- RunOutcome{Status: RunStatusCompleted}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for drained run %d/3; logs:\n%s", i+1, logBuf.String())
		}
	}
	if err := sched.WaitActiveRun(ctx, sessID); err != nil {
		t.Fatalf("WaitActiveRun: %v", err)
	}
}

// TestQueueConsumeAndCancelSyncLinkedBotMessages verifies that:
//   - Deleting/cancelling a queued item clears mailbox_deliveries and resets bot_messages.queued_at = NULL.
//   - Draining a queued item into a Run atomically marks linked bot_messages consumed with delivered_at/consumed_at.
func TestQueueConsumeAndCancelSyncLinkedBotMessages(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tmp := t.TempDir()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	store, err := daljournal.NewStore(daljournal.Options{BaseDir: filepath.Join(tmp, "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	bus := sse.NewEventBus(sse.BusOptions{})
	defer bus.Close()
	runner := &controllableQueueRunner{startedCh: make(chan startedQueueRun, 8)}
	sched := NewRunScheduler(RunSchedulerOptions{
		DB:      db,
		Journal: sessionjournal.NewCoordinator(db, store),
		Runner:  runner,
		Bus:     bus,
		Gate:    NewConcurrencyGate(nil, nil),
	})
	sessID := seedQueueOrderingSession(t, db)
	now := db.NowISO()

	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "busy", Text: "hold"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("start busy run: %v", err)
	}
	busyRun := <-runner.startedCh

	qCancel, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "qc1", Text: "to cancel"}, DeliveryQueue, "mailbox_wake", nil)
	if err != nil || qCancel.QueueItemID == nil {
		t.Fatalf("enqueue cancel target: (%+v, %v)", qCancel, err)
	}
	qDrain, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "qd1", Text: "to drain"}, DeliveryQueue, "swarm_critical_wake", nil)
	if err != nil || qDrain.QueueItemID == nil {
		t.Fatalf("enqueue drain target: (%+v, %v)", qDrain, err)
	}

	// Seed two pending bot_messages linked via mailbox_deliveries.operation_id.
	qAt := now
	for _, tc := range []struct{ msgID, opID string }{
		{"bmsg_cancel_1", *qCancel.QueueItemID},
		{"bmsg_drain_1", *qDrain.QueueItemID},
	} {
		if err := db.WriterQuery.BotMessage.WithContext(ctx).Create(&model.BotMessage{
			ID: tc.msgID, FromBotID: "bot_qorder_1", ToBotID: "bot_qorder_1",
			ToSessionID: &sessID, Kind: "handoff", Status: "pending", QueuedAt: &qAt, CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed %s: %v", tc.msgID, err)
		}
		if err := db.WriterQuery.MailboxDelivery.WithContext(ctx).Create(&model.MailboxDelivery{
			SessionID: sessID, MessageID: tc.msgID, OperationID: tc.opID, DeliveredAt: now,
		}); err != nil {
			t.Fatalf("seed delivery %s: %v", tc.msgID, err)
		}
	}

	// 1. DeleteQueueItem must release mailbox_deliveries claim and clear queued_at.
	if _, err := sched.DeleteQueueItem(ctx, sessID, *qCancel.QueueItemID); err != nil {
		t.Fatalf("DeleteQueueItem: %v", err)
	}
	msgCancelled, err := db.ReaderQuery.BotMessage.WithContext(ctx).Where(db.ReaderQuery.BotMessage.ID.Eq("bmsg_cancel_1")).First()
	if err != nil {
		t.Fatalf("read bmsg_cancel_1: %v", err)
	}
	if msgCancelled.Status != "pending" || msgCancelled.QueuedAt != nil {
		t.Fatalf("expected cancelled queue item to reset queued_at=nil status=pending, got status=%s queued_at=%v", msgCancelled.Status, msgCancelled.QueuedAt)
	}
	if cnt, _ := db.ReaderQuery.MailboxDelivery.WithContext(ctx).Where(db.ReaderQuery.MailboxDelivery.MessageID.Eq("bmsg_cancel_1")).Count(); cnt != 0 {
		t.Fatalf("expected mailbox_deliveries claim cleared on cancel, got count=%d", cnt)
	}

	// 2. Draining qDrain into a Run must atomically mark bmsg_drain_1 consumed with delivered_at & consumed_at.
	busyRun.handle.releaseCh <- RunOutcome{Status: RunStatusCompleted}
	drainedRun := <-runner.startedCh
	drainedRun.handle.releaseCh <- RunOutcome{Status: RunStatusCompleted}
	if err := sched.WaitActiveRun(ctx, sessID); err != nil {
		t.Fatalf("WaitActiveRun: %v", err)
	}

	msgDrained, err := db.ReaderQuery.BotMessage.WithContext(ctx).Where(db.ReaderQuery.BotMessage.ID.Eq("bmsg_drain_1")).First()
	if err != nil {
		t.Fatalf("read bmsg_drain_1: %v", err)
	}
	if msgDrained.Status != "consumed" || msgDrained.DeliveredAt == nil || msgDrained.ConsumedAt == nil || msgDrained.QueuedAt == nil {
		t.Fatalf("expected bmsg_drain_1 consumed with queued_at/delivered_at/consumed_at populated, got %+v", msgDrained)
	}
}

// TestRunSchedulerCloseCancelsActiveRunsAndSuppressesQueueDrain verifies that
// Close() cancels in-flight runs, prevents queued follow-up items from
// draining during teardown, rejects new submissions with ServiceUnavailable,
// and finishes all background goroutines before DB teardown.
func TestRunSchedulerCloseCancelsActiveRunsAndSuppressesQueueDrain(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	store, err := daljournal.NewStore(daljournal.Options{BaseDir: filepath.Join(tmp, "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	bus := sse.NewEventBus(sse.BusOptions{})
	defer bus.Close()

	var logBuf syncLogBuffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	runner := &controllableQueueRunner{startedCh: make(chan startedQueueRun, 4)}
	sched := NewRunScheduler(RunSchedulerOptions{
		DB:      db,
		Journal: sessionjournal.NewCoordinator(db, store),
		Runner:  runner,
		Bus:     bus,
		Gate:    NewConcurrencyGate(nil, nil),
		Logger:  logger,
	})
	sessID := seedQueueOrderingSession(t, db)

	firstSub, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "close_1", Text: "active run"}, DeliveryAuto, "user", nil)
	if err != nil || firstSub.RunID == nil {
		t.Fatalf("start active run: (%+v, %v)", firstSub, err)
	}
	<-runner.startedCh

	queuedSub, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "close_2", Text: "queued follow-up"}, DeliveryQueue, "automation", nil)
	if err != nil || queuedSub.QueueItemID == nil {
		t.Fatalf("enqueue follow-up: (%+v, %v)", queuedSub, err)
	}

	sched.Close()
	// Verify Close is idempotent.
	sched.Close()

	if aid := sched.ActiveRunID(sessID); aid != nil {
		t.Fatalf("expected no active run after Close, got %q", *aid)
	}
	select {
	case extra := <-runner.startedCh:
		t.Fatalf("expected queued follow-up not to drain during Close, but run %q started", extra.req.RunID)
	default:
	}

	runRow, err := db.ReaderQuery.Run.WithContext(ctx).Where(db.ReaderQuery.Run.ID.Eq(*firstSub.RunID)).First()
	if err != nil {
		t.Fatalf("load cancelled run row: %v", err)
	}
	if runRow.Status != string(RunStatusCancelled) {
		t.Fatalf("expected cancelled run status after Close, got %q", runRow.Status)
	}
	qRow, err := db.ReaderQuery.RunQueueItem.WithContext(ctx).Where(db.ReaderQuery.RunQueueItem.ID.Eq(*queuedSub.QueueItemID)).First()
	if err != nil {
		t.Fatalf("load queued follow-up row: %v", err)
	}
	if qRow.Status != string(QueueStatusQueued) {
		t.Fatalf("expected follow-up item to stay queued after Close, got %q", qRow.Status)
	}

	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "close_3", Text: "after close"}, DeliveryAuto, "user", nil); !errors.Is(err, errno.ServiceUnavailable) {
		t.Fatalf("expected ServiceUnavailable after Close, got %v", err)
	}

	if err := db.Close(); err != nil {
		t.Fatalf("db.Close: %v", err)
	}
	if logs := logBuf.String(); strings.Contains(logs, "database is closed") {
		t.Fatalf("unexpected closed-database warning after Close: %s", logs)
	}
}
