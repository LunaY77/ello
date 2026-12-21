package swarm_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
)

type slotTrackingSwarmScheduler struct {
	mu           sync.Mutex
	activeRun    string
	submissions  []ports.RunSubmissionRequest
	releases     []string
	reacquires   []string
	cancelledQID []string
	disposition  string
	queueItemID  string
}

func (s *slotTrackingSwarmScheduler) CancelQueueItem(_ context.Context, _ string, queueItemID string) error {
	s.mu.Lock()
	s.cancelledQID = append(s.cancelledQID, queueItemID)
	s.mu.Unlock()
	return nil
}

func (s *slotTrackingSwarmScheduler) SubmitMessage(_ context.Context, req ports.RunSubmissionRequest) (ports.RunSubmissionResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.submissions = append(s.submissions, req)
	disp := s.disposition
	if disp == "" {
		disp = "started"
	}
	res := ports.RunSubmissionResult{Disposition: disp}
	if disp == "queued" && s.queueItemID != "" {
		qid := s.queueItemID
		res.QueueItemID = &qid
	}
	return res, nil
}

func (s *slotTrackingSwarmScheduler) IsRunActive(runID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeRun != "" && s.activeRun == runID
}

func (s *slotTrackingSwarmScheduler) ActiveRunID(_ string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeRun
}

func (s *slotTrackingSwarmScheduler) ReleaseLLMSlot(_ context.Context, runID, _, _, _ string) error {
	s.mu.Lock()
	s.releases = append(s.releases, runID)
	s.mu.Unlock()
	return nil
}

func (s *slotTrackingSwarmScheduler) ReacquireLLMSlot(_ context.Context, runID, _ string, _ int) error {
	s.mu.Lock()
	s.reacquires = append(s.reacquires, runID)
	s.mu.Unlock()
	return nil
}

// TestSwarmWaitActionableInlineConsumptionAndSlotRelease verifies:
//  1. Waiting >= 5s releases and reacquires the coordinator's LLM slot.
//  2. Worker Submit entering awaiting_verification wakes Wait immediately with
//     active_receipt_id, review_command, and inline_consumed_message_id.
//  3. Coordinator notification bot_message is marked consumed inline and ZERO
//     redundant cold SubmitMessage wake is issued to the Coordinator session.
func TestSwarmWaitActionableInlineConsumptionAndSlotRelease(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	db := openSwarmTestDB(t)
	coord := seedSwarmActor(t, db, "CoordWait")
	worker := seedSwarmActor(t, db, "WorkerWait")

	sched := &slotTrackingSwarmScheduler{activeRun: "run_coord_wait_1"}
	svc, err := swarm.NewSwarmService(db, swarm.WithSwarmScheduler(sched))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}
	defer svc.Close()

	now := db.NowISO()
	wtDir := t.TempDir()
	const (
		projID = "proj_wait_1"
		wtID   = "wt_wait_1"
	)
	if err := db.WriterQuery.Project.WithContext(ctx).Create(&model.Project{
		ID: projID, Name: "WaitProj", RootPath: wtDir, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := db.WriterQuery.Worktree.WithContext(ctx).Create(&model.Worktree{
		ID: wtID, ProjectID: projID, Path: wtDir, Branch: "main", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed worktree: %v", err)
	}
	wtPtr := wtID

	spawnRes, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		Spec: swarm.SpawnSpec{
			To:                 worker.BotID,
			Title:              "Deliver report",
			WorktreeID:         &wtPtr,
			VerificationPolicy: json.RawMessage(`{"require_clean_git":false,"require_independent_review":true}`),
		},
		DispatchRun: true,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	taskID := spawnRes.Task.ID
	dispID := spawnRes.Dispatch.ID
	workerSessID := *spawnRes.Task.AssignedSessionID

	// Record baseline submissions (1 worker dispatch).
	sched.mu.Lock()
	baselineSubs := len(sched.submissions)
	sched.mu.Unlock()

	type waitOut struct {
		res *swarm.WaitTaskResult
		err error
	}
	waitCh := make(chan waitOut, 1)
	coordRunID := "run_coord_wait_1"
	go func() {
		r, wErr := svc.Wait(ctx, swarm.WaitTaskInput{
			TaskID:          taskID,
			Until:           swarm.WaitUntilActionable,
			Timeout:         15 * time.Second,
			CallerSessionID: coord.SessionID,
			CallerBotID:     coord.BotID,
			CallerRunID:     &coordRunID,
		})
		waitCh <- waitOut{res: r, err: wErr}
	}()

	// Wait deterministically for the waiter to register and release its slot.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if svc.PendingTaskWaiterCount() == 1 {
			sched.mu.Lock()
			rel := len(sched.releases)
			sched.mu.Unlock()
			if rel == 1 {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if svc.PendingTaskWaiterCount() != 1 {
		t.Fatalf("expected 1 registered task waiter, got %d", svc.PendingTaskWaiterCount())
	}

	handoffJSON, _ := json.Marshal(map[string]any{
		"schema_version": "1.0",
		"task_id":        taskID,
		"dispatch_id":    dispID,
		"summary":        "Ready for independent review",
	})
	if _, err := svc.Submit(ctx, swarm.SubmitTaskInput{
		TaskID:          taskID,
		DispatchID:      dispID,
		HandoffPayload:  handoffJSON,
		CallerSessionID: workerSessID,
		CallerBotID:     worker.BotID,
	}); err != nil {
		t.Fatalf("Submit: %v", err)
	}

	got := <-waitCh
	if got.err != nil {
		t.Fatalf("Wait returned error: %v", got.err)
	}
	if got.res.Status != swarm.SwarmTaskAwaitingVerification || !got.res.MatchedUntil || got.res.TimedOut {
		t.Fatalf("unexpected Wait result: %+v", got.res)
	}
	if got.res.ActiveReceiptID == nil || *got.res.ActiveReceiptID == "" {
		t.Fatalf("expected active_receipt_id populated: %+v", got.res)
	}
	if got.res.ReviewCommand == nil || !strings.Contains(*got.res.ReviewCommand, "ello swarm review --task "+taskID) {
		t.Fatalf("expected executable review_command, got %+v", got.res.ReviewCommand)
	}
	if got.res.InlineConsumedMessageID == nil || *got.res.InlineConsumedMessageID == "" {
		t.Fatalf("expected inline_consumed_message_id populated: %+v", got.res)
	}

	// Verify slot released & reacquired AND zero redundant cold wake sent to Coordinator.
	sched.mu.Lock()
	if len(sched.releases) != 1 || len(sched.reacquires) != 1 {
		sched.mu.Unlock()
		t.Fatalf("expected 1 release and 1 reacquire, got releases=%v reacquires=%v", sched.releases, sched.reacquires)
	}
	if len(sched.submissions) != baselineSubs {
		sched.mu.Unlock()
		t.Fatalf("expected 0 redundant cold SubmitMessage wakes after inline consumption, got %d extra", len(sched.submissions)-baselineSubs)
	}
	sched.mu.Unlock()

	msg, err := db.ReaderQuery.BotMessage.WithContext(ctx).Where(db.ReaderQuery.BotMessage.ID.Eq(*got.res.InlineConsumedMessageID)).First()
	if err != nil {
		t.Fatalf("read inline consumed message: %v", err)
	}
	if msg.Status != "consumed" || msg.DeliveredAt == nil || msg.ConsumedAt == nil {
		t.Fatalf("expected inline wake message consumed, got %+v", msg)
	}
}

// TestSwarmWaitTerminalEarlyExitAndCoordinatorWakeHydration verifies:
//  1. `--until awaiting_verification` exits immediately with matched_until=false
//     when the task transitions to `failed`.
//  2. `<5s` timeout skips ReleaseLLMSlot.
//  3. `Status` hydrates `coordinator_wake` accurately as `queued` when
//     coordinator notification sits in `run_queue_items`.
func TestSwarmWaitTerminalEarlyExitAndCoordinatorWakeHydration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	db := openSwarmTestDB(t)
	coord := seedSwarmActor(t, db, "CoordTerm")
	worker := seedSwarmActor(t, db, "WorkerTerm")
	outsider := seedSwarmActor(t, db, "OutsiderTerm")

	// Seed a real run_queue_item so persistSubmittedBotMessageReceipt keeps state queued.
	now := db.NowISO()
	const qid = "rq_coord_wake_01"
	if err := db.WriterQuery.RunQueueItem.WithContext(ctx).Create(&model.RunQueueItem{
		ID: qid, SessionID: coord.SessionID, InputID: "in_cw_1", PayloadJSON: `{"text":"wake"}`,
		Position: 1, Priority: 90, Status: "queued", TriggerKind: "swarm_critical_wake", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed run_queue_item: %v", err)
	}

	sched := &slotTrackingSwarmScheduler{
		activeRun:   "run_coord_term_1",
		disposition: "queued",
		queueItemID: qid,
	}
	svc, err := swarm.NewSwarmService(db, swarm.WithSwarmScheduler(sched))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}
	defer svc.Close()

	spawnRes, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		Spec: swarm.SpawnSpec{
			To:    worker.BotID,
			Title: "Task that fails",
		},
		DispatchRun: true,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	taskID := spawnRes.Task.ID
	dispID := spawnRes.Dispatch.ID
	workerSessID := *spawnRes.Task.AssignedSessionID

	// Outsider in another swarm must be rejected with 403.
	if _, err := svc.Wait(ctx, swarm.WaitTaskInput{
		TaskID: taskID, Until: swarm.WaitUntilActionable, Timeout: 2 * time.Second,
		CallerSessionID: outsider.SessionID, CallerBotID: outsider.BotID,
	}); err == nil {
		t.Fatal("expected cross-swarm Wait to be rejected")
	}

	// Short timeout (<5s) skips ReleaseLLMSlot and returns timed_out=true.
	shortRunID := "run_coord_term_1"
	shortRes, err := svc.Wait(ctx, swarm.WaitTaskInput{
		TaskID: taskID, Until: swarm.WaitUntilTerminal, Timeout: 80 * time.Millisecond,
		CallerSessionID: coord.SessionID, CallerBotID: coord.BotID, CallerRunID: &shortRunID,
	})
	if err != nil || !shortRes.TimedOut || shortRes.WaitStatus != "timeout" {
		t.Fatalf("short Wait = (%+v, %v), want timeout", shortRes, err)
	}
	sched.mu.Lock()
	if len(sched.releases) != 0 {
		sched.mu.Unlock()
		t.Fatalf("expected <5s Wait to skip ReleaseLLMSlot, got releases=%v", sched.releases)
	}
	sched.mu.Unlock()

	// Waiting for awaiting_verification exits immediately with matched_until=false on failed.
	waitCh := make(chan *swarm.WaitTaskResult, 1)
	go func() {
		r, wErr := svc.Wait(ctx, swarm.WaitTaskInput{
			TaskID: taskID, Until: swarm.WaitUntilAwaitingVerification, Timeout: 20 * time.Second,
			CallerSessionID: workerSessID, CallerBotID: worker.BotID,
		})
		if wErr != nil {
			t.Errorf("Wait(awaiting_verification): %v", wErr)
			waitCh <- nil
			return
		}
		waitCh <- r
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && svc.PendingTaskWaiterCount() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	failSummary := "crash"
	if _, err := svc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID: taskID, DispatchID: dispID, Status: swarm.SwarmTaskFailed,
		Summary: &failSummary, CallerSessionID: workerSessID, CallerBotID: worker.BotID,
	}); err != nil {
		t.Fatalf("Complete(failed): %v", err)
	}
	termRes := <-waitCh
	if termRes == nil || termRes.Status != swarm.SwarmTaskFailed || termRes.MatchedUntil || termRes.WaitStatus != "terminal_exit" {
		t.Fatalf("expected terminal_exit with matched_until=false, got %+v", termRes)
	}

	// Coordinator wasn't waiting, so coordinator notification queued in run_queue_items:
	// Status MUST hydrate coordinator_wake.state == "queued" with queued_at != nil, delivered_at == nil.
	swmID := spawnRes.Task.SwarmID
	stRes, err := svc.Status(ctx, swarm.StatusInput{
		SwarmID: &swmID, CallerSessionID: coord.SessionID,
	})
	if err != nil || len(stRes.Tasks) != 1 {
		t.Fatalf("Status = (%+v, %v)", stRes, err)
	}
	cw := stRes.Tasks[0].CoordinatorWake
	if cw == nil || cw.State != "queued" || cw.QueuedAt == nil || cw.DeliveredAt != nil || cw.MessageID == nil {
		t.Fatalf("expected hydrated coordinator_wake state=queued with queued_at!=nil delivered_at=nil, got %+v", cw)
	}
}

// TestSwarmWaitDoesNotWakePrematurelyDuringDeterministicGate verifies that when
// a task has temporarily entered `awaiting_verification` BEFORE
// RunDeterministicGate finishes persisting a verification receipt (or when
// require_independent_review is false), `Wait` does NOT return early.
func TestSwarmWaitDoesNotWakePrematurelyDuringDeterministicGate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	db := openSwarmTestDB(t)
	coord := seedSwarmActor(t, db, "CoordGate")
	worker := seedSwarmActor(t, db, "WorkerGate")
	sched := &slotTrackingSwarmScheduler{}
	svc, err := swarm.NewSwarmService(db, swarm.WithSwarmScheduler(sched))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}
	defer svc.Close()

	now := db.NowISO()
	wtDir := t.TempDir()
	const (
		projID = "proj_gate_1"
		wtID   = "wt_gate_1"
	)
	if err := db.WriterQuery.Project.WithContext(ctx).Create(&model.Project{
		ID: projID, Name: "GateProj", RootPath: wtDir, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := db.WriterQuery.Worktree.WithContext(ctx).Create(&model.Worktree{
		ID: wtID, ProjectID: projID, Path: wtDir, Branch: "main", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed worktree: %v", err)
	}
	wtPtr := wtID
	spawnRes, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		Spec: swarm.SpawnSpec{
			To:                 worker.BotID,
			Title:              "Slow gate task",
			WorktreeID:         &wtPtr,
			VerificationPolicy: json.RawMessage(`{"require_clean_git":false,"require_independent_review":true}`),
		},
		DispatchRun: true,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	taskID := spawnRes.Task.ID
	dispID := spawnRes.Dispatch.ID

	// Simulate Submit having updated status='awaiting_verification' while
	// RunDeterministicGate is still running (no verification_receipt row yet).
	if _, err := db.WriterQuery.SwarmTask.WithContext(ctx).
		Where(db.WriterQuery.SwarmTask.ID.Eq(taskID)).
		UpdateSimple(db.WriterQuery.SwarmTask.Status.Value(string(swarm.SwarmTaskAwaitingVerification))); err != nil {
		t.Fatalf("set mid-gate status: %v", err)
	}

	midGateRes, err := svc.Wait(ctx, swarm.WaitTaskInput{
		TaskID:          taskID,
		Until:           swarm.WaitUntilActionable,
		Timeout:         120 * time.Millisecond,
		CallerSessionID: coord.SessionID,
		CallerBotID:     coord.BotID,
	})
	if err != nil {
		t.Fatalf("Wait during mid-gate: %v", err)
	}
	if !midGateRes.TimedOut || midGateRes.MatchedUntil {
		t.Fatalf("expected Wait to keep waiting while no verification receipt exists yet, got %+v", midGateRes)
	}

	// Once a pending receipt for active_dispatch_id is persisted, Wait returns immediately with active_receipt_id & review_command.
	if err := db.WriterQuery.VerificationReceipt.WithContext(ctx).Create(&model.VerificationReceipt{
		ID: "vrc_gate_ready_01", TaskID: taskID, DispatchID: dispID,
		HeadSHA: "abc123", Command: "", ExitCode: 0, VerifiedAt: now,
	}); err != nil {
		t.Fatalf("seed receipt: %v", err)
	}
	readyRes, err := svc.Wait(ctx, swarm.WaitTaskInput{
		TaskID:          taskID,
		Until:           swarm.WaitUntilActionable,
		Timeout:         2 * time.Second,
		CallerSessionID: coord.SessionID,
		CallerBotID:     coord.BotID,
	})
	if err != nil {
		t.Fatalf("Wait after receipt persisted: %v", err)
	}
	if readyRes.TimedOut || !readyRes.MatchedUntil || readyRes.ActiveReceiptID == nil || *readyRes.ActiveReceiptID != "vrc_gate_ready_01" {
		t.Fatalf("expected immediate match with receipt vrc_gate_ready_01, got %+v", readyRes)
	}
	if readyRes.ReviewCommand == nil || !strings.Contains(*readyRes.ReviewCommand, "vrc_gate_ready_01") {
		t.Fatalf("expected non-empty review_command referencing vrc_gate_ready_01, got %+v", readyRes.ReviewCommand)
	}
}

// TestSwarmWaitDirectFastPathConsumesCoordinatorWakeAndCancelsQueueItem verifies
// that when a worker finishes Submit BEFORE the coordinator calls Wait, Wait's
// direct fast-path consumes ONLY that task's active dispatch coordinator wake,
// cancels its bound `rq_...` queue item, populates inline_consumed_message_id,
// and never touches unrelated unread messages on the same session.
func TestSwarmWaitDirectFastPathConsumesCoordinatorWakeAndCancelsQueueItem(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	db := openSwarmTestDB(t)
	coord := seedSwarmActor(t, db, "CoordFast")
	worker := seedSwarmActor(t, db, "WorkerFast")

	now := db.NowISO()
	wtDir := t.TempDir()
	const (
		projID = "proj_fast_1"
		wtID   = "wt_fast_1"
		qid    = "rq_fast_wake_01"
	)
	if err := db.WriterQuery.Project.WithContext(ctx).Create(&model.Project{
		ID: projID, Name: "FastProj", RootPath: wtDir, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := db.WriterQuery.Worktree.WithContext(ctx).Create(&model.Worktree{
		ID: wtID, ProjectID: projID, Path: wtDir, Branch: "main", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed worktree: %v", err)
	}
	if err := db.WriterQuery.RunQueueItem.WithContext(ctx).Create(&model.RunQueueItem{
		ID: qid, SessionID: coord.SessionID, InputID: "in_fw_1", PayloadJSON: `{"text":"wake"}`,
		Position: 1, Priority: 90, Status: "queued", TriggerKind: "swarm_critical_wake", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed run_queue_item: %v", err)
	}

	sched := &slotTrackingSwarmScheduler{
		disposition: "queued",
		queueItemID: qid,
	}
	svc, err := swarm.NewSwarmService(db, swarm.WithSwarmScheduler(sched))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}
	defer svc.Close()

	wtPtr := wtID
	spawnRes, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		Spec: swarm.SpawnSpec{
			To:                 worker.BotID,
			Title:              "Fast worker task",
			WorktreeID:         &wtPtr,
			VerificationPolicy: json.RawMessage(`{"require_clean_git":false,"require_independent_review":true}`),
		},
		DispatchRun: true,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	taskID := spawnRes.Task.ID
	dispID := spawnRes.Dispatch.ID
	workerSessID := *spawnRes.Task.AssignedSessionID

	// Seed an UNRELATED unread message on coord.SessionID to verify strict dispatch scoping.
	if err := db.WriterQuery.BotMessage.WithContext(ctx).Create(&model.BotMessage{
		ID: "bmsg_unrelated_fast_1", SwarmID: spawnRes.Task.SwarmID, FromBotID: worker.BotID,
		ToBotID: coord.BotID, ToSessionID: &coord.SessionID, Kind: "handoff",
		PayloadJSON: `{"body":"unrelated"}`, Status: "pending", CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed unrelated msg: %v", err)
	}

	// Worker finishes Submit BEFORE Coordinator calls Wait -> notification queues on qid.
	handoffJSON, _ := json.Marshal(map[string]any{
		"schema_version": "1.0",
		"task_id":        taskID,
		"dispatch_id":    dispID,
		"summary":        "Already finished before Wait",
	})
	if _, err := svc.Submit(ctx, swarm.SubmitTaskInput{
		TaskID: taskID, DispatchID: dispID, HandoffPayload: handoffJSON,
		CallerSessionID: workerSessID, CallerBotID: worker.BotID,
	}); err != nil {
		t.Fatalf("Submit: %v", err)
	}

	// Now Coordinator calls Wait -> hits fast pre-registration direct exit!
	waitRunID := "run_coord_fast_1"
	fastRes, err := svc.Wait(ctx, swarm.WaitTaskInput{
		TaskID:          taskID,
		Until:           swarm.WaitUntilActionable,
		Timeout:         10 * time.Second,
		CallerSessionID: coord.SessionID,
		CallerBotID:     coord.BotID,
		CallerRunID:     &waitRunID,
	})
	if err != nil {
		t.Fatalf("Wait fast-path: %v", err)
	}
	if fastRes.Status != swarm.SwarmTaskAwaitingVerification || !fastRes.MatchedUntil || fastRes.TimedOut {
		t.Fatalf("unexpected fast-path Wait result: %+v", fastRes)
	}
	if fastRes.InlineConsumedMessageID == nil || *fastRes.InlineConsumedMessageID == "" {
		t.Fatalf("expected fast-path Wait to populate inline_consumed_message_id, got %+v", fastRes)
	}
	if *fastRes.InlineConsumedMessageID == "bmsg_unrelated_fast_1" {
		t.Fatal("fast-path Wait must NEVER consume an unrelated bot_message")
	}

	consumedMsg, err := db.ReaderQuery.BotMessage.WithContext(ctx).Where(db.ReaderQuery.BotMessage.ID.Eq(*fastRes.InlineConsumedMessageID)).First()
	if err != nil {
		t.Fatalf("load consumed notification: %v", err)
	}
	if consumedMsg.Status != "consumed" || consumedMsg.ConsumedAt == nil || consumedMsg.DeliveredAt == nil {
		t.Fatalf("expected coordinator notification marked consumed on fast-path Wait, got %+v", consumedMsg)
	}
	unrelatedMsg, err := db.ReaderQuery.BotMessage.WithContext(ctx).Where(db.ReaderQuery.BotMessage.ID.Eq("bmsg_unrelated_fast_1")).First()
	if err != nil {
		t.Fatalf("load unrelated msg: %v", err)
	}
	if unrelatedMsg.Status != "pending" {
		t.Fatalf("expected unrelated message to stay pending, got %+v", unrelatedMsg)
	}
	sched.mu.Lock()
	if len(sched.cancelledQID) != 1 || sched.cancelledQID[0] != qid {
		sched.mu.Unlock()
		t.Fatalf("expected bound queue item %q cancelled on fast-path inline consume, got %v", qid, sched.cancelledQID)
	}
	sched.mu.Unlock()
}
