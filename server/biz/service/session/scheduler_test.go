package session_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/biz/service/session/visuals"
)

type fakeRunHandle struct {
	runID         string
	releaseCh     chan scheduler.RunOutcome
	steerCh       chan scheduler.RunInputItem
	cancelCh      chan struct{}
	once          sync.Once
	mu            sync.Mutex
	cancelOutcome *scheduler.RunOutcome
	cancelErr     error
	releaseErr    error
}

func newFakeRunHandle(runID string) *fakeRunHandle {
	return &fakeRunHandle{
		runID:     runID,
		releaseCh: make(chan scheduler.RunOutcome, 1),
		steerCh:   make(chan scheduler.RunInputItem, 8),
		cancelCh:  make(chan struct{}),
	}
}

func (h *fakeRunHandle) RunID() string { return h.runID }
func (h *fakeRunHandle) PID() int      { return 4242 }

func (h *fakeRunHandle) Steer(_ context.Context, item scheduler.RunInputItem) (bool, error) {
	h.steerCh <- item
	return true, nil
}

func (h *fakeRunHandle) Cancel(_ context.Context) error {
	h.once.Do(func() { close(h.cancelCh) })
	return nil
}

func (h *fakeRunHandle) ForceKill(_ context.Context) error {
	h.once.Do(func() { close(h.cancelCh) })
	return nil
}

func (h *fakeRunHandle) Wait(ctx context.Context) (scheduler.RunOutcome, error) {
	select {
	case out := <-h.releaseCh:
		h.mu.Lock()
		rErr := h.releaseErr
		h.mu.Unlock()
		return out, rErr
	case <-h.cancelCh:
		h.mu.Lock()
		cOut := h.cancelOutcome
		cErr := h.cancelErr
		h.mu.Unlock()
		if cOut != nil {
			return *cOut, cErr
		}
		return scheduler.RunOutcome{Status: scheduler.RunStatusCancelled}, cErr
	case <-ctx.Done():
		h.mu.Lock()
		cOut := h.cancelOutcome
		h.mu.Unlock()
		if cOut != nil {
			return *cOut, ctx.Err()
		}
		return scheduler.RunOutcome{Status: scheduler.RunStatusCancelled}, ctx.Err()
	}
}

type fakeRunnerPort struct {
	caps      scheduler.RunnerCapabilities
	startedCh chan *fakeRunHandle
	calledCh  chan scheduler.RunExecRequest
	mu        sync.Mutex
	requests  []scheduler.RunExecRequest
	autoReply *scheduler.RunOutcome
	startErr  error
}

func newFakeRunnerPort(liveSteer bool) *fakeRunnerPort {
	return &fakeRunnerPort{
		caps:      scheduler.RunnerCapabilities{LiveSteer: liveSteer, NativeCompact: true},
		startedCh: make(chan *fakeRunHandle, 16),
		calledCh:  make(chan scheduler.RunExecRequest, 16),
	}
}

func (r *fakeRunnerPort) Capabilities(_ sse.HarnessID) scheduler.RunnerCapabilities {
	return r.caps
}

func (r *fakeRunnerPort) StartRun(_ context.Context, req scheduler.RunExecRequest) (scheduler.RunHandle, error) {
	r.mu.Lock()
	r.requests = append(r.requests, req)
	auto := r.autoReply
	sErr := r.startErr
	r.mu.Unlock()

	select {
	case r.calledCh <- req:
	default:
	}
	if sErr != nil {
		return nil, sErr
	}
	h := newFakeRunHandle(req.RunID)
	if auto != nil {
		h.releaseCh <- *auto
	}
	r.startedCh <- h
	return h, nil
}

func (r *fakeRunnerPort) lastRequest() scheduler.RunExecRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.requests[len(r.requests)-1]
}

func TestSchedulerSerialRunSteerAndQueueOps(t *testing.T) {
	ctx := context.Background()
	runner := newFakeRunnerPort(true)
	fx := newTestFixture(t, runner, nil)

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(sse.HarnessClaude),
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// First message starts active run #1.
	sub1, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("build parser"),
	}, "msg-1")
	if err != nil {
		t.Fatalf("SendMessage #1: %v", err)
	}
	if sub1.Disposition != scheduler.DispositionStarted || sub1.RunID == nil {
		t.Fatalf("expected started run, got %+v", sub1)
	}
	h1 := <-runner.startedCh

	// Mid-run live steer delivers into active handle.
	steerRes, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments:     textSegments("also support comments"),
		DeliveryMode: scheduler.DeliverySteer,
	}, "")
	if err != nil {
		t.Fatalf("SendMessage steer: %v", err)
	}
	if steerRes.Disposition != scheduler.DispositionSteered {
		t.Fatalf("expected steered disposition, got %+v", steerRes)
	}
	steeredItem := <-h1.steerCh
	if steeredItem.Text != "also support comments" {
		t.Fatalf("unexpected steered text: %q", steeredItem.Text)
	}

	// Mid-run queued items: list/patch/delete/promote.
	q1, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("second task"), DeliveryMode: scheduler.DeliveryQueue,
	}, "")
	if err != nil || q1.Disposition != scheduler.DispositionQueued || q1.QueueItemID == nil {
		t.Fatalf("queue #1 failed: res=%+v err=%v", q1, err)
	}
	q2, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("urgent third task"), DeliveryMode: scheduler.DeliveryQueue,
	}, "")
	if err != nil || q2.QueueItemID == nil {
		t.Fatalf("queue #2 failed: res=%+v err=%v", q2, err)
	}

	qList, err := fx.svc.ListQueue(ctx, sess.ID)
	if err != nil || len(qList.Items) != 2 {
		t.Fatalf("ListQueue expected 2 items, got %+v err=%v", qList, err)
	}
	patched, err := fx.svc.PatchQueueItem(ctx, sess.ID, *q2.QueueItemID, session.QueueItemPatchRequest{
		Segments: textSegments("super urgent task"),
	})
	if err != nil || patched.Text != "super urgent task" {
		t.Fatalf("PatchQueueItem: %+v err=%v", patched, err)
	}
	// PromoteQueueItem immediately steers q2 into the live-steer-capable run.
	promoted, err := fx.svc.PromoteQueueItem(ctx, sess.ID, *q2.QueueItemID)
	if err != nil || promoted.Status != scheduler.QueueStatusInjected {
		t.Fatalf("PromoteQueueItem expected injected via live steer, got %+v err=%v", promoted, err)
	}
	promotedSteer := <-h1.steerCh
	if promotedSteer.Text != "super urgent task" {
		t.Fatalf("expected promoted item steered live, got %q", promotedSteer.Text)
	}

	// Enqueue q3 and delete q1 so q3 remains to test post-run auto-drain.
	q3, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("auto drain task"), DeliveryMode: scheduler.DeliveryQueue,
	}, "")
	if err != nil || q3.QueueItemID == nil {
		t.Fatalf("queue #3 failed: %+v err=%v", q3, err)
	}
	if err := fx.svc.DeleteQueueItem(ctx, sess.ID, *q1.QueueItemID); err != nil {
		t.Fatalf("DeleteQueueItem: %v", err)
	}

	// Finish run #1 -> scheduler auto-drains promoted q2 into run #2.
	h1.releaseCh <- scheduler.RunOutcome{
		Status:        scheduler.RunStatusCompleted,
		AssistantText: "parser built",
		Usage:         &scheduler.RunUsage{InputTokens: 100, OutputTokens: 50},
	}

	select {
	case h2 := <-runner.startedCh:
		h2.releaseCh <- scheduler.RunOutcome{
			Status:        scheduler.RunStatusCompleted,
			AssistantText: "urgent task done",
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for queued item to auto-drain")
	}

	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun: %v", err)
	}
	afterQ, err := fx.svc.ListQueue(ctx, sess.ID)
	if err != nil || len(afterQ.Items) != 0 {
		t.Fatalf("expected empty queue after drain, got %+v err=%v", afterQ, err)
	}
}

func TestSchedulerStopCancelAndResume(t *testing.T) {
	ctx := context.Background()
	runner := newFakeRunnerPort(false)
	fx := newTestFixture(t, runner, nil)

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(sse.HarnessClaude),
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	_, err = fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{Segments: textSegments("long task")}, "")
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	<-runner.startedCh

	// StopSession & CancelSession cancel active run cleanly.
	stopped, err := fx.svc.StopSession(ctx, sess.ID)
	if err != nil || !stopped.Stopped {
		t.Fatalf("StopSession expected stopped=true, got %+v err=%v", stopped, err)
	}
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun after stop: %v", err)
	}

	// ResumeSession with fallback_model starts a fresh resumed run.
	runner.autoReply = &scheduler.RunOutcome{
		Status:        scheduler.RunStatusCompleted,
		AssistantText: "resumed ok",
	}
	resumed, err := fx.svc.ResumeSession(ctx, sess.ID, scheduler.ResumeSessionRequest{
		FallbackModel:       strPtr("claude-opus-4-6"),
		AllowInPlaceHandoff: true,
	})
	if err != nil || resumed.RunID == "" {
		t.Fatalf("ResumeSession failed: %+v err=%v", resumed, err)
	}
	<-runner.startedCh
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun after resume: %v", err)
	}
	if gotModel := runner.lastRequest().Model; gotModel != "claude-opus-4-6" {
		t.Fatalf("expected fallback model claude-opus-4-6, got %q", gotModel)
	}
}

func TestSchedulerCrashRecoveryOnStartup(t *testing.T) {
	ctx := context.Background()
	runner := newFakeRunnerPort(false)
	runner.autoReply = &scheduler.RunOutcome{Status: scheduler.RunStatusCompleted, AssistantText: "recovered"}
	fx := newTestFixture(t, runner, nil)

	sess1, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(sse.HarnessClaude), Title: "Crashed Running",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession sess1: %v", err)
	}
	sess2, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(sse.HarnessClaude), Title: "Idle With Queue",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession sess2: %v", err)
	}

	now := fx.db.NowISO()
	lingeringRunID := "run_lingering_crash"
	if err := fx.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Run.WithContext(ctx).Create(&model.Run{
			ID: lingeringRunID, SessionID: sess1.ID, BotID: fx.botA,
			HarnessID: string(sse.HarnessClaude), Status: string(scheduler.RunStatusRunning),
			TriggerKind: "user", Priority: scheduler.PriorityInteractive,
			StartedAt: &now, CreatedAt: now,
		}); err != nil {
			return nil, err
		}
		if err := tx.RunQueueItem.WithContext(ctx).Create(&model.RunQueueItem{
			ID: "qi_idle_1", SessionID: sess2.ID, Position: 0, InputID: "inp_idle_1",
			PayloadJSON: `{"text":"queued before crash"}`, DeliveryMode: "queue", Status: "queued",
			TriggerKind: "user", Priority: scheduler.PriorityInteractive,
			CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed crashed state: %v", err)
	}

	report, err := fx.svc.Scheduler().RecoverOnStartup(ctx)
	if err != nil {
		t.Fatalf("RecoverOnStartup: %v", err)
	}
	if len(report.InterruptedRunIDs) != 1 || report.InterruptedRunIDs[0] != lingeringRunID {
		t.Fatalf("expected lingering run interrupted, got %+v", report)
	}
	if len(report.DrainedQueueSessionIDs) != 1 || report.DrainedQueueSessionIDs[0] != sess2.ID {
		t.Fatalf("expected sess2 queue drained, got %+v", report)
	}

	// Verify DB row transitioned to interrupted and released unique active run slot.
	var runRow model.Run
	if err := fx.db.ReaderDB.Where("id = ?", lingeringRunID).First(&runRow).Error; err != nil {
		t.Fatalf("reload lingering run: %v", err)
	}
	if runRow.Status != string(scheduler.RunStatusInterrupted) {
		t.Fatalf("expected interrupted status, got %s", runRow.Status)
	}
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess2.ID); err != nil {
		t.Fatalf("WaitActiveRun sess2: %v", err)
	}
}

func TestConcurrencyGatePriorityAndStaggerSynctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		policy := scheduler.DefaultConcurrencyPolicy()
		policy.MaxGlobalRuns = 2
		policy.LaunchStagger = 300 * time.Millisecond
		gate := scheduler.NewConcurrencyGate(&policy, time.Now)

		start := time.Now()
		waited1, err := gate.ApplyLaunchStagger(ctx, sse.HarnessAgy)
		if err != nil || waited1 != 0 {
			t.Fatalf("first stagger: waited=%v err=%v", waited1, err)
		}
		waited2, err := gate.ApplyLaunchStagger(ctx, sse.HarnessAgy)
		if err != nil || waited2 < 300*time.Millisecond || time.Since(start) < 300*time.Millisecond {
			t.Fatalf("expected >=300ms per-harness stagger, waited=%v elapsed=%v err=%v", waited2, time.Since(start), err)
		}

		p1, err := gate.Acquire(ctx, "r1", "b1", sse.HarnessAgy, scheduler.PriorityInteractive, false)
		if err != nil {
			t.Fatalf("Acquire p1: %v", err)
		}
		p2, err := gate.Acquire(ctx, "r2", "b2", sse.HarnessAgy, scheduler.PriorityInteractive, false)
		if err != nil {
			t.Fatalf("Acquire p2: %v", err)
		}

		// With MaxGlobalRuns=2 occupied, enqueue Background and Interactive waiters;
		// releasing one slot must wake Interactive before Background.
		order := make(chan string, 2)
		go func() {
			p, aErr := gate.Acquire(ctx, "r3", "b3", sse.HarnessClaude, scheduler.PriorityBackground, false)
			if aErr == nil {
				order <- "low"
				gate.Release(p)
			}
		}()
		synctest.Wait()
		go func() {
			p, aErr := gate.Acquire(ctx, "r4", "b4", sse.HarnessClaude, scheduler.PriorityInteractive, false)
			if aErr == nil {
				order <- "high"
				gate.Release(p)
			}
		}()
		synctest.Wait()

		gate.Release(p1)
		synctest.Wait()
		first := <-order
		gate.Release(p2)
		synctest.Wait()
		second := <-order

		if first != "high" || second != "low" {
			t.Fatalf("expected priority order [high, low], got [%s, %s]", first, second)
		}
	})
}

// TestSessionServiceEdgeCases verifies session service invariants:
// - HandoverSwitchOnNextTurn consumes pending_harness_switch on next turn with HandoffMarkdown;
// - ResumeSession returns 409 NO_RECOVERABLE_RUN on idle session and consumes pending queue items;
// - drainNextQueuedItem skips future NotBeforeAt items without starving ready items behind them.
func TestSessionServiceEdgeCases(t *testing.T) {
	ctx := context.Background()
	runner := newFakeRunnerPort(false)
	fx := newTestFixture(t, runner, nil)

	// 1. P1-3 #3: ResumeSession on fresh idle session returns 409 NO_RECOVERABLE_RUN.
	idleSess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(sse.HarnessClaude), Title: "Fresh Idle",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession idle: %v", err)
	}
	if _, err := fx.svc.ResumeSession(ctx, idleSess.ID, scheduler.ResumeSessionRequest{}); !errors.Is(err, scheduler.ErrNoRecoverableRun) {
		t.Fatalf("expected 409 NO_RECOVERABLE_RUN on idle session, got %v", err)
	}

	// ResumeSession on idle session with a pending queue item consumes the queued item.
	now := fx.db.NowISO()
	if err := fx.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.RunQueueItem.WithContext(ctx).Create(&model.RunQueueItem{
			ID: "rqi_resume_1", SessionID: idleSess.ID, Status: string(scheduler.QueueStatusQueued),
			DeliveryMode: string(scheduler.DeliveryQueue), InputID: "inp_r1",
			PayloadJSON: `{"input_id":"inp_r1","text":"queued resume prompt","source_kind":"app"}`,
			TriggerKind: "user", Priority: scheduler.PriorityInteractive, Position: 1,
			CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seed queue item for resume: %v", err)
	}
	runner.autoReply = &scheduler.RunOutcome{Status: scheduler.RunStatusCompleted, AssistantText: "resumed queue ok"}
	resumed, err := fx.svc.ResumeSession(ctx, idleSess.ID, scheduler.ResumeSessionRequest{})
	if err != nil || resumed.RunID == "" {
		t.Fatalf("ResumeSession with pending queue failed: %+v err=%v", resumed, err)
	}
	<-runner.startedCh
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, idleSess.ID); err != nil {
		t.Fatalf("WaitActiveRun idle resume: %v", err)
	}
	if got := runner.lastRequest().Inputs; len(got) != 1 || got[0].Text != "queued resume prompt" {
		t.Fatalf("expected ResumeSession to consume queued prompt, got %+v", got)
	}

	// 2. P1-3 #2: HandoverSwitchOnNextTurn consumes pending_harness_switch on next turn + compiles HandoffMarkdown.
	hoSess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(sse.HarnessClaude), Title: "Switch Next Turn",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession hoSess: %v", err)
	}
	appendTurn(t, fx, hoSess.ID, "user", "earlier architecture decision", false)
	appendTurn(t, fx, hoSess.ID, "assistant", "decided on Go + Hertz", false)
	hoRes, err := fx.svc.HandoverSession(ctx, hoSess.ID, session.HandoverRequest{
		TargetBotID:   fx.botB, // botB defaults to codex
		HarnessPolicy: session.HandoverSwitchOnNextTurn,
	})
	if err != nil || hoRes.PendingHarnessSwitch == nil || *hoRes.PendingHarnessSwitch != string(sse.HarnessCodex) {
		t.Fatalf("HandoverSwitchOnNextTurn failed: %+v err=%v", hoRes, err)
	}
	if _, err := fx.svc.SendMessage(ctx, hoSess.ID, session.MessageIngressRequest{
		Segments: textSegments("continue on codex"),
	}, ""); err != nil {
		t.Fatalf("SendMessage after handover switch: %v", err)
	}
	<-runner.startedCh
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, hoSess.ID); err != nil {
		t.Fatalf("WaitActiveRun handover switch: %v", err)
	}
	lastReq := runner.lastRequest()
	if lastReq.HarnessID != sse.HarnessCodex {
		t.Fatalf("expected next turn to run on codex, got %s", lastReq.HarnessID)
	}
	if len(lastReq.HandoffMarkdown) == 0 {
		t.Fatalf("expected non-empty HandoffMarkdown after pending_harness_switch consumption")
	}
	dbSess, err := fx.db.ReaderQuery.Session.WithContext(ctx).Where(fx.db.ReaderQuery.Session.ID.Eq(hoSess.ID)).First()
	if err != nil || dbSess.HarnessID != string(sse.HarnessCodex) || dbSess.PendingHarnessSwitch != nil {
		t.Fatalf("expected DB harness_id=codex and pending_harness_switch=nil, got harness=%s pending=%v err=%v", dbSess.HarnessID, dbSess.PendingHarnessSwitch, err)
	}

	// 3. P1-3 #4: drainNextQueuedItem skips future NotBeforeAt item without starving ready item behind it.
	runner.autoReply = nil
	qSess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(sse.HarnessClaude), Title: "NotBeforeAt Skip",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession qSess: %v", err)
	}
	if _, err := fx.svc.SendMessage(ctx, qSess.ID, session.MessageIngressRequest{
		Segments: textSegments("blocking run 1"),
	}, ""); err != nil {
		t.Fatalf("SendMessage blocking run 1: %v", err)
	}
	hBlock := <-runner.startedCh

	futureISO := dal.FormatISO(time.Now().UTC().Add(1 * time.Hour))
	if err := fx.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		for _, item := range []*model.RunQueueItem{
			{
				ID: "rqi_delayed_head", SessionID: qSess.ID, Status: string(scheduler.QueueStatusQueued),
				DeliveryMode: string(scheduler.DeliveryQueue), InputID: "inp_d1",
				PayloadJSON: `{"input_id":"inp_d1","text":"delayed item 1","source_kind":"app"}`,
				TriggerKind: "user", Priority: scheduler.PriorityInteractive, Position: 1,
				NotBeforeAt: &futureISO, CreatedAt: now, UpdatedAt: now,
			},
			{
				ID: "rqi_ready_second", SessionID: qSess.ID, Status: string(scheduler.QueueStatusQueued),
				DeliveryMode: string(scheduler.DeliveryQueue), InputID: "inp_r2",
				PayloadJSON: `{"input_id":"inp_r2","text":"ready item 2","source_kind":"app"}`,
				TriggerKind: "user", Priority: scheduler.PriorityInteractive, Position: 2,
				CreatedAt: now, UpdatedAt: now,
			},
		} {
			if cErr := tx.RunQueueItem.WithContext(ctx).Create(item); cErr != nil {
				return nil, cErr
			}
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed delayed+ready queue items: %v", err)
	}

	// Complete blocking run 1 -> drainNextQueuedItem must skip rqi_delayed_head and run rqi_ready_second!
	hBlock.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted, AssistantText: "run 1 done"}
	select {
	case hReady := <-runner.startedCh:
		hReady.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted, AssistantText: "ready 2 done"}
	case <-time.After(3 * time.Second):
		t.Fatalf("ready item 2 was starved by future NotBeforeAt head item!")
	}
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, qSess.ID); err != nil {
		t.Fatalf("WaitActiveRun after ready item 2: %v", err)
	}
	if got := runner.lastRequest().Inputs; len(got) != 1 || got[0].Text != "ready item 2" {
		t.Fatalf("expected drained item 'ready item 2', got %+v", got)
	}
	remainingQ, err := fx.svc.ListQueue(ctx, qSess.ID)
	if err != nil || len(remainingQ.Items) != 1 || remainingQ.Items[0].ID != "rqi_delayed_head" {
		t.Fatalf("expected only rqi_delayed_head remaining queued, got %+v err=%v", remainingQ, err)
	}
}

func TestSchedulerNilRunnerFailsAndQueueDrainRollback(t *testing.T) {
	ctx := context.Background()

	// 1. Nil runner must fail the run (never fake completed) and emit SSE error.
	fxNil := newTestFixture(t, nil, nil)
	sessNil, err := fxNil.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fxNil.botA, HarnessID: harnessPtr(sse.HarnessClaude), Title: "Nil Runner",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession nil runner: %v", err)
	}
	subNil, err := fxNil.svc.Bus().Subscribe(sessNil.ID, "")
	if err != nil {
		t.Fatalf("Subscribe nil runner: %v", err)
	}
	defer subNil.Close()

	if _, err := fxNil.svc.SendMessage(ctx, sessNil.ID, session.MessageIngressRequest{
		Segments: textSegments("hello with nil runner"),
	}, ""); err != nil {
		t.Fatalf("SendMessage nil runner: %v", err)
	}
	if err := fxNil.svc.Scheduler().WaitActiveRun(ctx, sessNil.ID); err != nil {
		t.Fatalf("WaitActiveRun nil runner: %v", err)
	}
	runs, err := fxNil.db.ReaderQuery.Run.WithContext(ctx).Where(fxNil.db.ReaderQuery.Run.SessionID.Eq(sessNil.ID)).Find()
	if err != nil || len(runs) != 1 {
		t.Fatalf("expected 1 run row, got %d err=%v", len(runs), err)
	}
	if runs[0].Status != string(scheduler.RunStatusFailed) {
		t.Fatalf("nil runner must persist failed status, got %q", runs[0].Status)
	}
	sawErrEvent := false
	drainCtx, drainCancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer drainCancel()
	for {
		item, ok := subNil.Next(drainCtx)
		if !ok {
			break
		}
		if item.Event != nil && strings.Contains(string(item.Event.Payload), "RUNNER_UNAVAILABLE") {
			sawErrEvent = true
			break
		}
	}
	if !sawErrEvent {
		t.Fatalf("expected SSE error event containing RUNNER_UNAVAILABLE")
	}

	// 2. Queued run drained after run 1 fails explicitly when StartRun returns an error.
	runner := newFakeRunnerPort(false)
	fxQ := newTestFixture(t, runner, nil)
	sessQ, err := fxQ.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fxQ.botA, HarnessID: harnessPtr(sse.HarnessClaude), Title: "Queue Drain Failure",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession queue drain failure: %v", err)
	}

	if _, err := fxQ.svc.SendMessage(ctx, sessQ.ID, session.MessageIngressRequest{
		Segments: textSegments("run 1"),
	}, ""); err != nil {
		t.Fatalf("SendMessage run 1: %v", err)
	}
	h1 := <-runner.startedCh
	<-runner.calledCh

	if _, err := fxQ.svc.SendMessage(ctx, sessQ.ID, session.MessageIngressRequest{
		Segments:     textSegments("queued run 2"),
		DeliveryMode: scheduler.DeliveryQueue,
	}, ""); err != nil {
		t.Fatalf("SendMessage queued run 2: %v", err)
	}

	// Inject runner StartRun failure before finishing run 1.
	runner.mu.Lock()
	runner.startErr = errors.New("backend temporarily unavailable")
	runner.mu.Unlock()

	h1.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted, AssistantText: "run 1 ok"}
	select {
	case req2 := <-runner.calledCh:
		if len(req2.Inputs) != 1 || req2.Inputs[0].Text != "queued run 2" {
			t.Fatalf("expected drained queued run 2, got %+v", req2.Inputs)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for queued run 2 drain")
	}
	if err := fxQ.svc.Scheduler().WaitActiveRun(ctx, sessQ.ID); err != nil {
		t.Fatalf("WaitActiveRun queued run 2: %v", err)
	}
	runsQ, err := fxQ.db.ReaderQuery.Run.WithContext(ctx).
		Where(fxQ.db.ReaderQuery.Run.SessionID.Eq(sessQ.ID)).
		Order(fxQ.db.ReaderQuery.Run.CreatedAt.Asc()).
		Find()
	if err != nil || len(runsQ) != 2 {
		t.Fatalf("expected 2 run rows for sessQ, got %d err=%v", len(runsQ), err)
	}
	if runsQ[1].Status != string(scheduler.RunStatusFailed) {
		t.Fatalf("expected drained run 2 to record failed status, got %q", runsQ[1].Status)
	}

	// 3. DeleteSession removes both session journal file and chat-scratch directory.
	scratchDir, err := visuals.NewVisualScratchService(fxQ.tmpDir).ScratchDirFor(sessQ.ID)
	if err != nil {
		t.Fatalf("ScratchDirFor: %v", err)
	}
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		t.Fatalf("MkdirAll scratch: %v", err)
	}
	if err := os.WriteFile(filepath.Join(scratchDir, "note.html"), []byte("<p>hi</p>"), 0o644); err != nil {
		t.Fatalf("write scratch file: %v", err)
	}
	journalPath, err := fxQ.svc.Journal().Store().SessionPath(sessQ.ID)
	if err != nil {
		t.Fatalf("SessionPath: %v", err)
	}
	if _, err := os.Stat(journalPath); err != nil {
		t.Fatalf("expected journal file %s before delete: %v", journalPath, err)
	}
	if err := fxQ.svc.DeleteSession(ctx, sessQ.ID); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if _, err := os.Stat(journalPath); !os.IsNotExist(err) {
		t.Fatalf("expected journal file removed after DeleteSession, got err=%v", err)
	}
	if _, err := os.Stat(scratchDir); !os.IsNotExist(err) {
		t.Fatalf("expected scratch dir removed after DeleteSession, got err=%v", err)
	}
}

func TestSchedulerCancelAndFailurePreservePartialOutcome(t *testing.T) {
	ctx := context.Background()
	runner := newFakeRunnerPort(false)
	fx := newTestFixture(t, runner, nil)

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(sse.HarnessAgy), Title: "Cancel Partial Outcome",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// 1. Cancel a running handle whose Wait returns context.Canceled alongside partial AssistantText & HarnessRef.
	if _, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("generate long answer"),
	}, ""); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	h1 := <-runner.startedCh
	<-runner.calledCh

	ref1 := "acp_partial_ref_1"
	h1.mu.Lock()
	h1.cancelOutcome = &scheduler.RunOutcome{
		Status:         scheduler.RunStatusCancelled,
		AssistantText:  "partial answer before cancel",
		HarnessRef:     &ref1,
		Usage:          &scheduler.RunUsage{InputTokens: 120, OutputTokens: 45},
		HasFileChanges: true,
		ContextTokens:  165,
	}
	h1.cancelErr = context.Canceled
	h1.mu.Unlock()

	if _, err := fx.svc.StopSession(ctx, sess.ID); err != nil {
		t.Fatalf("StopSession: %v", err)
	}
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun cancel: %v", err)
	}

	// Verify session harness_ref and assistant partial output in .v4.jsonl were preserved.
	sessRowAfter, err := fx.db.ReaderQuery.Session.WithContext(ctx).
		Where(fx.db.ReaderQuery.Session.ID.Eq(sess.ID)).First()
	if err != nil {
		t.Fatalf("load session row: %v", err)
	}
	if sessRowAfter.HarnessRef == nil || *sessRowAfter.HarnessRef != ref1 {
		t.Fatalf("expected preserved HarnessRef %q, got %v", ref1, sessRowAfter.HarnessRef)
	}
	recs, err := fx.svc.ListRecords(ctx, sess.ID, session.RecordsRequest{Limit: 50})
	if err != nil {
		t.Fatalf("ListRecords: %v", err)
	}
	foundPartial := false
	for _, rec := range recs.Items {
		if strings.Contains(string(rec.Data), "partial answer before cancel") {
			foundPartial = true
			break
		}
	}
	if !foundPartial {
		t.Fatalf("expected partial assistant text persisted in .v4.jsonl after cancel, got %+v", recs.Items)
	}

	// 2. Non-cancel waitErr != nil also preserves partial AssistantText and HarnessRef with failed status.
	if _, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("second turn fails mid-stream"),
	}, ""); err != nil {
		t.Fatalf("SendMessage 2: %v", err)
	}
	h2 := <-runner.startedCh
	<-runner.calledCh

	ref2 := "acp_partial_ref_2"
	h2.mu.Lock()
	h2.releaseErr = errors.New("stream disconnected")
	h2.mu.Unlock()
	h2.releaseCh <- scheduler.RunOutcome{
		AssistantText: "partial text before disconnect",
		HarnessRef:    &ref2,
	}
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun fail: %v", err)
	}
	sessRowAfter2, err := fx.db.ReaderQuery.Session.WithContext(ctx).
		Where(fx.db.ReaderQuery.Session.ID.Eq(sess.ID)).First()
	if err != nil {
		t.Fatalf("load session row 2: %v", err)
	}
	if sessRowAfter2.HarnessRef == nil || *sessRowAfter2.HarnessRef != ref2 {
		t.Fatalf("expected preserved HarnessRef %q on waitErr, got %v", ref2, sessRowAfter2.HarnessRef)
	}
	recs2, err := fx.svc.ListRecords(ctx, sess.ID, session.RecordsRequest{Limit: 50})
	if err != nil {
		t.Fatalf("ListRecords 2: %v", err)
	}
	foundFailPartial := false
	for _, rec := range recs2.Items {
		if strings.Contains(string(rec.Data), "partial text before disconnect") {
			foundFailPartial = true
			break
		}
	}
	if !foundFailPartial {
		t.Fatalf("expected partial assistant text persisted on waitErr, got %+v", recs2.Items)
	}
}
