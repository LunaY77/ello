package scheduler

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	sessionjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
)

type controllableQueueHandle struct {
	runID     string
	releaseCh chan RunOutcome
}

func (h *controllableQueueHandle) RunID() string { return h.runID }
func (h *controllableQueueHandle) PID() int      { return 0 }
func (h *controllableQueueHandle) Steer(_ context.Context, _ RunInputItem) (bool, error) {
	return false, nil
}
func (h *controllableQueueHandle) Cancel(_ context.Context) error    { return nil }
func (h *controllableQueueHandle) ForceKill(_ context.Context) error { return nil }
func (h *controllableQueueHandle) Wait(ctx context.Context) (RunOutcome, error) {
	select {
	case out := <-h.releaseCh:
		return out, nil
	case <-ctx.Done():
		return RunOutcome{Status: RunStatusCancelled}, nil
	}
}

type startedQueueRun struct {
	req    RunExecRequest
	handle *controllableQueueHandle
}

type controllableQueueRunner struct {
	startedCh chan startedQueueRun
}

func (r *controllableQueueRunner) Capabilities(_ sse.HarnessID) RunnerCapabilities {
	return RunnerCapabilities{}
}

func (r *controllableQueueRunner) StartRun(_ context.Context, req RunExecRequest) (RunHandle, error) {
	h := &controllableQueueHandle{runID: req.RunID, releaseCh: make(chan RunOutcome, 1)}
	r.startedCh <- startedQueueRun{req: req, handle: h}
	return h, nil
}

func seedQueueOrderingSession(t *testing.T, db *dal.DBPair) string {
	t.Helper()
	ctx := context.Background()
	now := db.NowISO()
	const (
		botID  = "bot_qorder_1"
		sessID = "sess_qorder_1"
	)
	if err := db.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID:                    botID,
		Name:                  "QueueOrderBot",
		NameKey:               "queueorderbot",
		Role:                  "Tester",
		DefaultHarnessID:      "native",
		DefaultEffort:         "medium",
		DefaultPermissionMode: "full_access",
		ComputerTarget:        "local",
		WhoCanAsk:             "owner_only",
		Enabled:               1,
		Revision:              1,
		CreatedAt:             now,
		UpdatedAt:             now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := db.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID:          sessID,
		SessionKind: "home",
		BotID:       botID,
		HarnessID:   "native",
		Title:       "Queue Ordering Session",
		Revision:    1,
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	return sessID
}

// TestPromotePositionInvariantAndListQueueMatchesDrainOrder verifies:
//  1. After consuming an earlier queued row (so subsequent pending items start
//     at Position >= 2), PromoteQueueItem still assigns Position <= 0 and
//     repeated promotions decrement strictly below the current front.
//  2. A normal enqueueItem always assigns Position >= 1 even when existing rows
//     have Position <= 0.
//  3. ListQueue returns items in the exact effective execution order used by
//     drainNextQueuedItem (promoted <= 0 first, then higher priority, then FIFO).
func TestPromotePositionInvariantAndListQueueMatchesDrainOrder(t *testing.T) {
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
	runner := &controllableQueueRunner{startedCh: make(chan startedQueueRun, 16)}
	gate := NewConcurrencyGate(nil, nil)
	sched := NewRunScheduler(RunSchedulerOptions{
		DB:      db,
		Journal: coord,
		Runner:  runner,
		Bus:     bus,
		Gate:    gate,
	})
	sessID := seedQueueOrderingSession(t, db)

	waitRun := func(label string) startedQueueRun {
		t.Helper()
		select {
		case r := <-runner.startedCh:
			return r
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for %s run", label)
			return startedQueueRun{}
		}
	}

	// Step 1: Start an initial run and consume one queued item (Position=1) so
	// subsequent enqueued rows start at Position >= 2.
	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "in_0", Text: "RUN_0"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("submit RUN_0: %v", err)
	}
	run0 := waitRun("RUN_0")
	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "in_1", Text: "CONSUMED_POS_1"}, DeliveryQueue, "user", nil); err != nil {
		t.Fatalf("enqueue CONSUMED_POS_1: %v", err)
	}
	run0.handle.releaseCh <- RunOutcome{Status: RunStatusCompleted}

	// CONSUMED_POS_1 starts immediately as active run; hold it busy while queuing
	// low-priority automation (Position=2) and high-priority mailbox_wake (Position=3).
	busyRun := waitRun("CONSUMED_POS_1")
	autoSub, err := sched.SubmitMessage(ctx, sessID, RunInputItem{
		InputID:    "in_auto",
		Text:       "PROMOTED_AUTOMATION",
		SourceKind: "automation",
	}, DeliveryQueue, "automation", nil)
	if err != nil || autoSub.QueueItemID == nil {
		t.Fatalf("enqueue automation: (%+v, %v)", autoSub, err)
	}
	mailSub, err := sched.SubmitMessage(ctx, sessID, RunInputItem{
		InputID:    "in_mail",
		Text:       "HIGH_MAILBOX_WAKE",
		SourceKind: "mailbox_wake",
	}, DeliveryQueue, "mailbox_wake", nil)
	if err != nil || mailSub.QueueItemID == nil {
		t.Fatalf("enqueue mailbox_wake: (%+v, %v)", mailSub, err)
	}

	// Before any explicit promotion, ListQueue MUST show HIGH_MAILBOX_WAKE ahead
	// of PROMOTED_AUTOMATION to match actual priority drain order.
	listed, err := sched.ListQueue(ctx, sessID)
	if err != nil || len(listed) != 2 {
		t.Fatalf("ListQueue before promote = (%d items, %v), want 2", len(listed), err)
	}
	if listed[0].ID != *mailSub.QueueItemID || listed[1].ID != *autoSub.QueueItemID {
		t.Fatalf("ListQueue before promote order = [%s (pos=%d prio=%d), %s (pos=%d prio=%d)], want [mailbox_wake, automation]",
			listed[0].ID, listed[0].Position, listed[0].Priority,
			listed[1].ID, listed[1].Position, listed[1].Priority)
	}

	// Explicitly promote low-priority automation; even though first.Position >= 2,
	// promoted.Position MUST be <= 0 so it strictly outranks HIGH_MAILBOX_WAKE.
	promotedAuto, err := sched.PromoteQueueItem(ctx, sessID, *autoSub.QueueItemID)
	if err != nil {
		t.Fatalf("PromoteQueueItem(automation): %v", err)
	}
	if promotedAuto.Position > 0 {
		t.Fatalf("expected promoted automation Position <= 0, got %d", promotedAuto.Position)
	}

	// Enqueue another background item and promote it too -> must get Position < promotedAuto.Position
	// and move to the very front ahead of both promotedAuto and HIGH_MAILBOX_WAKE.
	auto2Sub, err := sched.SubmitMessage(ctx, sessID, RunInputItem{
		InputID:    "in_auto2",
		Text:       "SECOND_PROMOTED_AUTOMATION",
		SourceKind: "automation",
	}, DeliveryQueue, "automation", nil)
	if err != nil || auto2Sub.QueueItemID == nil {
		t.Fatalf("enqueue automation2: (%+v, %v)", auto2Sub, err)
	}
	promotedAuto2, err := sched.PromoteQueueItem(ctx, sessID, *auto2Sub.QueueItemID)
	if err != nil {
		t.Fatalf("PromoteQueueItem(automation2): %v", err)
	}
	if promotedAuto2.Position >= promotedAuto.Position {
		t.Fatalf("expected second promotion position (%d) < first promotion position (%d)", promotedAuto2.Position, promotedAuto.Position)
	}

	// ListQueue order must match exact drain execution order:
	// [SECOND_PROMOTED_AUTOMATION, PROMOTED_AUTOMATION, HIGH_MAILBOX_WAKE].
	listedAfter, err := sched.ListQueue(ctx, sessID)
	if err != nil || len(listedAfter) != 3 {
		t.Fatalf("ListQueue after promote = (%d items, %v), want 3", len(listedAfter), err)
	}
	wantIDs := []string{*auto2Sub.QueueItemID, *autoSub.QueueItemID, *mailSub.QueueItemID}
	for i, wantID := range wantIDs {
		if listedAfter[i].ID != wantID {
			t.Fatalf("ListQueue[%d] = %s (pos=%d prio=%d), want %s", i, listedAfter[i].ID, listedAfter[i].Position, listedAfter[i].Priority, wantID)
		}
	}

	// Release busyRun and verify drainNextQueuedItem executes in the exact ListQueue order.
	busyRun.handle.releaseCh <- RunOutcome{Status: RunStatusCompleted}
	wantTexts := []string{"SECOND_PROMOTED_AUTOMATION", "PROMOTED_AUTOMATION", "HIGH_MAILBOX_WAKE"}
	for _, wantText := range wantTexts {
		next := waitRun(wantText)
		if len(next.req.Inputs) == 0 || next.req.Inputs[0].Text != wantText {
			t.Fatalf("drained run text = %+v, want %q", next.req.Inputs, wantText)
		}
		next.handle.releaseCh <- RunOutcome{Status: RunStatusCompleted}
	}
	if err := sched.WaitActiveRun(ctx, sessID); err != nil {
		t.Fatalf("WaitActiveRun: %v", err)
	}

	// Verify normal enqueueItem invariant when the ONLY existing row for a fresh
	// session has Position <= 0: subsequent normal enqueue MUST still get Position >= 1.
	sessFresh := "sess_qorder_fresh"
	now := db.NowISO()
	if err := db.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID:          sessFresh,
		SessionKind: "delegation",
		BotID:       "bot_qorder_1",
		HarnessID:   "native",
		Title:       "Fresh Queue Session",
		Revision:    1,
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		t.Fatalf("seed fresh session: %v", err)
	}
	freshSessRow, err := sched.RequireSession(ctx, sessFresh)
	if err != nil {
		t.Fatalf("RequireSession(fresh): %v", err)
	}
	q1, err := sched.enqueueItem(ctx, freshSessRow, RunInputItem{InputID: "f1", Text: "first"}, DeliveryQueue, QueueStatusQueued, "automation", PriorityBackground, nil)
	if err != nil {
		t.Fatalf("enqueue f1: %v", err)
	}
	if _, err := sched.promoteQueueItemRow(ctx, freshSessRow, q1.ID); err != nil {
		t.Fatalf("promote f1 (1): %v", err)
	}
	if _, err := sched.promoteQueueItemRow(ctx, freshSessRow, q1.ID); err != nil {
		t.Fatalf("promote f1 (2): %v", err)
	}
	q2, err := sched.enqueueItem(ctx, freshSessRow, RunInputItem{InputID: "f2", Text: "second"}, DeliveryQueue, QueueStatusQueued, "mailbox_wake", PriorityDelegation, nil)
	if err != nil {
		t.Fatalf("enqueue f2: %v", err)
	}
	if q2.Position < 1 {
		t.Fatalf("expected normal enqueueItem Position >= 1 even after negative promoted row, got %d", q2.Position)
	}
}
