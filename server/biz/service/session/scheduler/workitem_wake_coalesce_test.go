package scheduler

import (
	"context"
	"errors"
	"fmt"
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
	"github.com/LunaY77/ello/server/pkg/constants"
)

type steerRecordingHandle struct {
	runID     string
	releaseCh chan RunOutcome
	steerFn   func(ctx context.Context, item RunInputItem) (bool, error)
}

func (h *steerRecordingHandle) RunID() string { return h.runID }
func (h *steerRecordingHandle) PID() int      { return 0 }
func (h *steerRecordingHandle) Steer(ctx context.Context, item RunInputItem) (bool, error) {
	if h.steerFn != nil {
		return h.steerFn(ctx, item)
	}
	return false, nil
}
func (h *steerRecordingHandle) Cancel(_ context.Context) error    { return nil }
func (h *steerRecordingHandle) ForceKill(_ context.Context) error { return nil }
func (h *steerRecordingHandle) Wait(ctx context.Context) (RunOutcome, error) {
	select {
	case out := <-h.releaseCh:
		return out, nil
	case <-ctx.Done():
		return RunOutcome{Status: RunStatusCancelled}, nil
	}
}

type startedCoalesceRun struct {
	req    RunExecRequest
	handle *steerRecordingHandle
}

type coalesceTestRunner struct {
	liveSteer bool
	steerFn   func(ctx context.Context, item RunInputItem) (bool, error)
	startedCh chan startedCoalesceRun
}

func (r *coalesceTestRunner) Capabilities(_ sse.HarnessID) RunnerCapabilities {
	return RunnerCapabilities{LiveSteer: r.liveSteer}
}

func (r *coalesceTestRunner) StartRun(_ context.Context, req RunExecRequest) (RunHandle, error) {
	h := &steerRecordingHandle{
		runID:     req.RunID,
		releaseCh: make(chan RunOutcome, 1),
		steerFn:   r.steerFn,
	}
	r.startedCh <- startedCoalesceRun{req: req, handle: h}
	return h, nil
}

func newWorkItemWakeTestEnv(
	t *testing.T,
	runner RunnerPort,
) (*dal.DBPair, *RunScheduler, string) {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	store, err := daljournal.NewStore(daljournal.Options{BaseDir: filepath.Join(tmp, "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	bus := sse.NewEventBus(sse.BusOptions{})
	t.Cleanup(bus.Close)
	coord := sessionjournal.NewCoordinator(db, store)
	sched := NewRunScheduler(RunSchedulerOptions{
		DB:      db,
		Journal: coord,
		Runner:  runner,
		Bus:     bus,
		Gate:    NewConcurrencyGate(nil, nil),
	})
	sessID := seedQueueOrderingSession(t, db)
	return db, sched, sessID
}

// TestWorkItemWakePrefersLiveSteerWithoutGlobalSetting verifies that when the
// active harness advertises Capabilities.LiveSteer == true, both
// work_item_ask_answered and work_item_comment wakes attempt immediate live
// steer injection even when global follow_up_behavior is NOT set to "steer",
// and gracefully degrade to queued (with drainQueueOnExit preserved) if
// handle.Steer fails or returns false.
func TestWorkItemWakePrefersLiveSteerWithoutGlobalSetting(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var (
		mu       sync.Mutex
		steered  []RunInputItem
		failNext bool
	)
	runner := &coalesceTestRunner{
		liveSteer: true,
		startedCh: make(chan startedCoalesceRun, 8),
		steerFn: func(_ context.Context, item RunInputItem) (bool, error) {
			mu.Lock()
			defer mu.Unlock()
			if failNext {
				failNext = false
				return false, errors.New("transient steer pipe closed")
			}
			steered = append(steered, item)
			return true, nil
		},
	}
	_, sched, sessID := newWorkItemWakeTestEnv(t, runner)

	waitRun := func(label string) startedCoalesceRun {
		t.Helper()
		select {
		case r := <-runner.startedCh:
			return r
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for %s", label)
			return startedCoalesceRun{}
		}
	}

	// Start active run with default settings (no follow_up_behavior="steer").
	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "in_0", Text: "initial"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("submit initial: %v", err)
	}
	activeRun := waitRun("initial run")

	// Normal app user message stays queued because global follow_up_behavior is not "steer".
	normalRes, err := sched.SubmitMessage(ctx, sessID, RunInputItem{
		InputID:    "in_normal",
		Text:       "normal user message",
		SourceKind: "app",
	}, DeliveryAuto, "user", nil)
	if err != nil || normalRes.Disposition != DispositionQueued {
		t.Fatalf("expected normal app message to queue when steer disabled, got (%+v, %v)", normalRes, err)
	}

	// work_item_ask_answered and work_item_comment MUST live-steer immediately.
	askRes, err := sched.SubmitMessage(ctx, sessID, RunInputItem{
		InputID:    "wiask:1",
		Text:       "[work_item_ask_answered] item=witem_1\nQuestion: Proceed?\nSelected option: Yes",
		SourceKind: "work_item_ask_answered",
	}, DeliveryAuto, "user", nil)
	if err != nil || askRes.Disposition != DispositionSteered {
		t.Fatalf("expected work_item_ask_answered to live-steer, got (%+v, %v)", askRes, err)
	}
	cmtRes, err := sched.SubmitMessage(ctx, sessID, RunInputItem{
		InputID:    "wicmt:1",
		Text:       "[work_item_comment] item=witem_1\nUser comment",
		SourceKind: "work_item_comment",
	}, DeliveryAuto, "user", nil)
	if err != nil || cmtRes.Disposition != DispositionSteered {
		t.Fatalf("expected work_item_comment to live-steer, got (%+v, %v)", cmtRes, err)
	}

	mu.Lock()
	gotSteeredLen := len(steered)
	failNext = true
	mu.Unlock()
	if gotSteeredLen != 2 {
		t.Fatalf("expected 2 live-steered items, got %d", gotSteeredLen)
	}

	// When handle.Steer fails, work_item_ask_answered gracefully degrades to queued
	// and drains automatically once the active run exits.
	degradedRes, err := sched.SubmitMessage(ctx, sessID, RunInputItem{
		InputID:    "wiask:2",
		Text:       "[work_item_ask_answered] item=witem_2\nQuestion: Retry?\nSelected option: Yes",
		SourceKind: "work_item_ask_answered",
	}, DeliveryAuto, "user", nil)
	if err != nil || degradedRes.Disposition != DispositionQueued {
		t.Fatalf("expected failed steer to degrade to queued, got (%+v, %v)", degradedRes, err)
	}

	activeRun.handle.releaseCh <- RunOutcome{Status: RunStatusCompleted}

	// Normal message was enqueued before degraded wiask:2 at the same interactive priority -> FIFO order preserved.
	next1 := waitRun("normal message")
	if len(next1.req.Inputs) != 1 || next1.req.Inputs[0].InputID != "in_normal" {
		t.Fatalf("expected in_normal next, got %+v", next1.req.Inputs)
	}
	next1.handle.releaseCh <- RunOutcome{Status: RunStatusCompleted}

	next2 := waitRun("degraded work item ask")
	if len(next2.req.Inputs) != 1 || next2.req.Inputs[0].InputID != "wiask:2" {
		t.Fatalf("expected wiask:2 next, got %+v", next2.req.Inputs)
	}
	next2.handle.releaseCh <- RunOutcome{Status: RunStatusCompleted}
	if err := sched.WaitActiveRun(ctx, sessID); err != nil {
		t.Fatalf("WaitActiveRun: %v", err)
	}
}

// TestWorkItemAskAnswersCoalesceIntoSingleRunAndJumpAheadOfBackground verifies:
//  1. On a non-LiveSteer harness, 5 pending work_item_ask_answered wakes queued
//     behind delegation and automation items jump ahead of them via
//     PriorityInteractive (100) and coalesce into ONE single RunExecRequest
//     containing all 5 RunInputItem entries in FIFO order.
//  2. All 5 persisted user SessionNode rows share the exact coalesced runID and
//     retain source_kind="work_item_ask_answered".
//  3. A normal user message queued after the 5 answers is NOT swallowed into
//     the coalesced batch and runs in the following turn, ahead of delegation
//     and automation items.
func TestWorkItemAskAnswersCoalesceIntoSingleRunAndJumpAheadOfBackground(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	runner := &coalesceTestRunner{
		liveSteer: false,
		startedCh: make(chan startedCoalesceRun, 16),
	}
	db, sched, sessID := newWorkItemWakeTestEnv(t, runner)

	waitRun := func(label string) startedCoalesceRun {
		t.Helper()
		select {
		case r := <-runner.startedCh:
			return r
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for %s", label)
			return startedCoalesceRun{}
		}
	}

	// Occupy the session with an active run.
	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{InputID: "in_0", Text: "busy"}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("submit busy run: %v", err)
	}
	busy := waitRun("busy run")

	// Enqueue lower-priority delegation & automation items FIRST.
	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{
		InputID:    "in_del",
		Text:       "DELEGATION_WAKE",
		SourceKind: "mailbox_wake",
	}, DeliveryAuto, "mailbox_wake", nil); err != nil {
		t.Fatalf("enqueue mailbox_wake: %v", err)
	}
	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{
		InputID:    "in_auto",
		Text:       "BACKGROUND_AUTOMATION",
		SourceKind: "automation",
	}, DeliveryAuto, "automation", nil); err != nil {
		t.Fatalf("enqueue automation: %v", err)
	}

	// Enqueue 5 rapid work_item_ask_answered wakes while the session is busy.
	for i := 1; i <= 5; i++ {
		res, err := sched.SubmitMessage(ctx, sessID, RunInputItem{
			InputID:    fmt.Sprintf("wiask:card_%d", i),
			Text:       fmt.Sprintf("[work_item_ask_answered] item=witem_%d\nQuestion: Q%d?\nSelected option: A%d", i, i, i),
			SourceKind: "work_item_ask_answered",
		}, DeliveryAuto, "user", nil)
		if err != nil || res.Disposition != DispositionQueued {
			t.Fatalf("enqueue card_%d: (%+v, %v)", i, res, err)
		}
	}

	// Also enqueue a regular interactive user message right after the 5 cards.
	if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{
		InputID:    "in_after_cards",
		Text:       "REGULAR_USER_MSG",
		SourceKind: "app",
	}, DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("enqueue regular user msg: %v", err)
	}

	// Finish busy run -> all 5 work_item_ask_answered cards MUST drain in ONE single coalesced run!
	busy.handle.releaseCh <- RunOutcome{Status: RunStatusCompleted}
	coalesced := waitRun("coalesced 5-card run")
	if len(coalesced.req.Inputs) != 5 {
		t.Fatalf("expected 5 coalesced inputs in a single run, got %d: %+v", len(coalesced.req.Inputs), coalesced.req.Inputs)
	}
	for i := range 5 {
		wantID := fmt.Sprintf("wiask:card_%d", i+1)
		if coalesced.req.Inputs[i].InputID != wantID {
			t.Fatalf("coalesced input[%d].InputID = %q, want %q", i, coalesced.req.Inputs[i].InputID, wantID)
		}
	}

	// Verify all 5 persisted user SessionNode rows bind to the exact same coalesced runID.
	sn := db.ReaderQuery.SessionNode
	nodes, err := sn.WithContext(ctx).
		Where(sn.SessionID.Eq(sessID), sn.RunID.Eq(coalesced.req.RunID), sn.Role.Eq("user")).
		Order(sn.Seq.Asc()).
		Find()
	if err != nil {
		t.Fatalf("query coalesced user nodes: %v", err)
	}
	if len(nodes) != 5 {
		t.Fatalf("expected 5 user turn nodes bound to run %s, got %d", coalesced.req.RunID, len(nodes))
	}
	for i, n := range nodes {
		if n.SourceKind == nil || *n.SourceKind != "work_item_ask_answered" {
			t.Fatalf("node[%d].SourceKind = %v, want work_item_ask_answered", i, n.SourceKind)
		}
	}

	// Complete coalesced run and verify remaining drain order:
	// REGULAR_USER_MSG (Priority 100) -> DELEGATION_WAKE (Priority 80) -> BACKGROUND_AUTOMATION (Priority 20).
	coalesced.handle.releaseCh <- RunOutcome{Status: RunStatusCompleted}
	for _, want := range []string{"in_after_cards", "in_del", "in_auto"} {
		next := waitRun(want)
		if len(next.req.Inputs) != 1 || next.req.Inputs[0].InputID != want {
			t.Fatalf("expected single input %q, got %+v", want, next.req.Inputs)
		}
		next.handle.releaseCh <- RunOutcome{Status: RunStatusCompleted}
	}
	if err := sched.WaitActiveRun(ctx, sessID); err != nil {
		t.Fatalf("WaitActiveRun: %v", err)
	}
}

// TestWorkItemCoalesceRollbackOnSpawnFailure verifies that when
// spawnManagedRunLocked fails after consuming a coalesced batch of work item
// wake items, every row in the batch is rolled back to QueueStatusQueued.
func TestWorkItemCoalesceRollbackOnSpawnFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	runner := &coalesceTestRunner{
		liveSteer: false,
		startedCh: make(chan startedCoalesceRun, 8),
	}
	db, sched, sessID := newWorkItemWakeTestEnv(t, runner)
	sessRow, err := sched.RequireSession(ctx, sessID)
	if err != nil {
		t.Fatalf("RequireSession: %v", err)
	}

	var queuedIDs []string
	for i := 1; i <= 3; i++ {
		qRow, qErr := sched.enqueueItem(
			ctx,
			sessRow,
			RunInputItem{
				InputID:    fmt.Sprintf("wiask:rb_%d", i),
				Text:       fmt.Sprintf("answer %d", i),
				SourceKind: "work_item_ask_answered",
			},
			DeliveryAuto,
			QueueStatusQueued,
			"user",
			PriorityInteractive,
			nil,
		)
		if qErr != nil {
			t.Fatalf("enqueue rb_%d: %v", i, qErr)
		}
		queuedIDs = append(queuedIDs, qRow.ID)
	}

	// Inject a deterministic SQLite trigger failure on runs INSERT so
	// spawnManagedRunLocked fails after the 3-item batch has been consumed.
	if err := db.WriterDB.WithContext(ctx).Exec(
		`CREATE TRIGGER fail_run_insert_for_rollback BEFORE INSERT ON runs BEGIN SELECT RAISE(ABORT, 'injected_spawn_failure'); END;`,
	).Error; err != nil {
		t.Fatalf("create rollback test trigger: %v", err)
	}

	sched.drainNextQueuedItem(ctx, sessID)

	rq := db.ReaderQuery.RunQueueItem
	for _, qid := range queuedIDs {
		row, rErr := rq.WithContext(ctx).Where(rq.ID.Eq(qid)).First()
		if rErr != nil {
			t.Fatalf("reload queue item %s: %v", qid, rErr)
		}
		if row.Status != string(QueueStatusQueued) {
			t.Fatalf("expected queue item %s rolled back to queued after spawn failure, got %q", qid, row.Status)
		}
	}
}

func TestDeleteQueuedRunRowRollbackEmitsCompensatingDeletedOutboxEvent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	runner := &coalesceTestRunner{
		liveSteer: false,
		startedCh: make(chan startedCoalesceRun, 4),
	}
	db, sched, sessID := newWorkItemWakeTestEnv(t, runner)
	sessRow, err := sched.RequireSession(ctx, sessID)
	if err != nil {
		t.Fatalf("RequireSession: %v", err)
	}

	var (
		evMu      sync.Mutex
		runEvents []*model.ChangeEvent
	)
	db.SetOnCommittedChange(func(ev *model.ChangeEvent) {
		if ev != nil && ev.Entity == "run" {
			evMu.Lock()
			runEvents = append(runEvents, ev)
			evMu.Unlock()
		}
	})

	runID := constants.MustNewPrefixedID(constants.PrefixRun)
	if err := sched.createQueuedRunRowLocked(ctx, sessRow, "user", PriorityInteractive, runID, nil); err != nil {
		t.Fatalf("createQueuedRunRowLocked: %v", err)
	}
	sched.deleteQueuedRunRowLocked(ctx, runID)

	// Row must be gone.
	cnt, err := db.ReaderQuery.Run.WithContext(ctx).Where(db.ReaderQuery.Run.ID.Eq(runID)).Count()
	if err != nil || cnt != 0 {
		t.Fatalf("expected rolled-back queued run deleted, got count=%d err=%v", cnt, err)
	}
	// Repeating rollback on already-deleted row must not emit duplicate deleted event.
	sched.deleteQueuedRunRowLocked(ctx, runID)

	// Running rows must never be deleted by deleteQueuedRunRowLocked.
	liveRunID := constants.MustNewPrefixedID(constants.PrefixRun)
	if err := db.WriterQuery.Run.WithContext(ctx).Create(&model.Run{
		ID: liveRunID, SessionID: sessRow.ID, BotID: sessRow.BotID, HarnessID: sessRow.HarnessID,
		Status: string(RunStatusRunning), TriggerKind: "user", CreatedAt: db.NowISO(),
	}); err != nil {
		t.Fatalf("seed running run: %v", err)
	}
	sched.deleteQueuedRunRowLocked(ctx, liveRunID)
	liveCnt, err := db.ReaderQuery.Run.WithContext(ctx).Where(db.ReaderQuery.Run.ID.Eq(liveRunID)).Count()
	if err != nil || liveCnt != 1 {
		t.Fatalf("expected running run untouched by deleteQueuedRunRowLocked, got count=%d err=%v", liveCnt, err)
	}

	evMu.Lock()
	defer evMu.Unlock()
	if len(runEvents) != 2 {
		t.Fatalf("expected strictly 2 run change_events (created + deleted), got %d: %+v", len(runEvents), runEvents)
	}
	if runEvents[0].Action != string(dal.ChangeActionCreated) || runEvents[0].EntityID != runID {
		t.Fatalf("unexpected first run event: %+v", runEvents[0])
	}
	if runEvents[1].Action != string(dal.ChangeActionDeleted) || runEvents[1].EntityID != runID {
		t.Fatalf("unexpected compensating delete event: %+v", runEvents[1])
	}
	if runEvents[1].Seq <= runEvents[0].Seq {
		t.Fatalf("expected strictly monotonic seq: created=%d deleted=%d", runEvents[0].Seq, runEvents[1].Seq)
	}
	if !strings.Contains(runEvents[1].ScopeJSON, sessRow.ID) || !strings.Contains(runEvents[1].ScopeJSON, runID) {
		t.Fatalf("unexpected compensating delete scope_json: %s", runEvents[1].ScopeJSON)
	}
}
