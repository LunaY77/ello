package swarm_test

import (
	"context"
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
	releaseCh    chan struct{}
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

func (s *slotTrackingSwarmScheduler) RunDoneChannel(_ string) <-chan struct{} { return nil }

func (s *slotTrackingSwarmScheduler) ReleaseLLMSlot(_ context.Context, runID, _, _, _ string) error {
	s.mu.Lock()
	s.releases = append(s.releases, runID)
	ch := s.releaseCh
	s.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	return nil
}

func (s *slotTrackingSwarmScheduler) ReacquireLLMSlot(_ context.Context, runID, _ string, _ int) error {
	s.mu.Lock()
	s.reacquires = append(s.reacquires, runID)
	s.mu.Unlock()
	return nil
}

func TestSwarmWaitTerminalInlineConsumptionAndSlotRelease(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	db := openSwarmTestDB(t)
	coord := seedSwarmActor(t, db, "CoordWait")
	worker := seedSwarmActor(t, db, "WorkerWait")

	releaseCh := make(chan struct{}, 1)
	sched := &slotTrackingSwarmScheduler{activeRun: "run_coord_wait_1", releaseCh: releaseCh}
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
			Title: "Deliver report",
		},
		DispatchRun: true,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	taskID := spawnRes.Task.ID
	dispID := spawnRes.Dispatch.ID
	workerSessID := *spawnRes.Task.AssignedSessionID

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
			Until:           swarm.WaitUntilTerminal,
			Timeout:         15 * time.Second,
			CallerSessionID: coord.SessionID,
			CallerBotID:     coord.BotID,
			CallerRunID:     &coordRunID,
		})
		waitCh <- waitOut{res: r, err: wErr}
	}()

	select {
	case <-releaseCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for Wait to release LLM slot")
	}

	doneSummary := "Report completed"
	if _, err := svc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          taskID,
		DispatchID:      dispID,
		Status:          swarm.SwarmTaskCompleted,
		Summary:         &doneSummary,
		CallerSessionID: workerSessID,
		CallerBotID:     worker.BotID,
	}); err != nil {
		t.Fatalf("Complete: %v", err)
	}

	got := <-waitCh
	if got.err != nil {
		t.Fatalf("Wait returned error: %v", got.err)
	}
	if got.res.Status != swarm.SwarmTaskCompleted || !got.res.MatchedUntil || got.res.TimedOut {
		t.Fatalf("unexpected Wait result: %+v", got.res)
	}
	if got.res.InlineConsumedMessageID == nil || *got.res.InlineConsumedMessageID == "" {
		t.Fatalf("expected inline_consumed_message_id populated: %+v", got.res)
	}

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
}

func TestSwarmWaitFastPathConsumesCoordinatorWakeAndCancelsQueueItem(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	db := openSwarmTestDB(t)
	coord := seedSwarmActor(t, db, "CoordFast")
	worker := seedSwarmActor(t, db, "WorkerFast")

	now := db.NowISO()
	const qid = "rq_fast_wake_01"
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

	spawnRes, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coord.SessionID,
		CoordinatorBotID:     coord.BotID,
		Spec: swarm.SpawnSpec{
			To:    worker.BotID,
			Title: "Fast worker task",
		},
		DispatchRun: true,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	taskID := spawnRes.Task.ID
	dispID := spawnRes.Dispatch.ID
	workerSessID := *spawnRes.Task.AssignedSessionID

	swarmPtr := spawnRes.Task.SwarmID
	if err := db.WriterQuery.BotMessage.WithContext(ctx).Create(&model.BotMessage{
		ID: "bmsg_unrelated_fast_1", SwarmID: &swarmPtr, FromBotID: worker.BotID,
		ToBotID: coord.BotID, ToSessionID: &coord.SessionID, Kind: "handoff",
		PayloadJSON: `{"body":"unrelated"}`, Status: "pending", CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed unrelated msg: %v", err)
	}

	summary := "Finished before Wait"
	if _, err := svc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID: taskID, DispatchID: dispID, Status: swarm.SwarmTaskCompleted, Summary: &summary,
		CallerSessionID: workerSessID, CallerBotID: worker.BotID,
	}); err != nil {
		t.Fatalf("Complete: %v", err)
	}

	// Coordinator wake is currently queued -> Status hydrates coordinator_wake.state == "queued".
	swmID := spawnRes.Task.SwarmID
	stRes, err := svc.Status(ctx, swarm.StatusInput{SwarmID: &swmID, CallerSessionID: coord.SessionID})
	if err != nil || len(stRes.Tasks) != 1 || stRes.Tasks[0].CoordinatorWake == nil || stRes.Tasks[0].CoordinatorWake.State != "queued" {
		t.Fatalf("expected queued coordinator_wake before Wait, got %+v (err=%v)", stRes, err)
	}

	waitRunID := "run_coord_fast_1"
	fastRes, err := svc.Wait(ctx, swarm.WaitTaskInput{
		TaskID:          taskID,
		Until:           swarm.WaitUntilTerminal,
		Timeout:         10 * time.Second,
		CallerSessionID: coord.SessionID,
		CallerBotID:     coord.BotID,
		CallerRunID:     &waitRunID,
	})
	if err != nil {
		t.Fatalf("Wait fast-path: %v", err)
	}
	if fastRes.Status != swarm.SwarmTaskCompleted || !fastRes.MatchedUntil || fastRes.TimedOut {
		t.Fatalf("unexpected fast-path Wait result: %+v", fastRes)
	}
	if fastRes.InlineConsumedMessageID == nil || *fastRes.InlineConsumedMessageID == "" || *fastRes.InlineConsumedMessageID == "bmsg_unrelated_fast_1" {
		t.Fatalf("unexpected inline_consumed_message_id: %+v", fastRes.InlineConsumedMessageID)
	}
	unrelatedMsg, err := db.ReaderQuery.BotMessage.WithContext(ctx).Where(db.ReaderQuery.BotMessage.ID.Eq("bmsg_unrelated_fast_1")).First()
	if err != nil || unrelatedMsg.Status != "pending" {
		t.Fatalf("unrelated message should stay pending, got %+v (err=%v)", unrelatedMsg, err)
	}
	sched.mu.Lock()
	if len(sched.cancelledQID) != 1 || sched.cancelledQID[0] != qid {
		sched.mu.Unlock()
		t.Fatalf("expected bound queue item %q cancelled, got %v", qid, sched.cancelledQID)
	}
	sched.mu.Unlock()
}
