package session_test

import (
	"context"
	"encoding/json"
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
	sessionjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/biz/service/session/visuals"
	"github.com/LunaY77/ello/server/pkg/errno"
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
		if item.Event != nil && strings.Contains(string(item.Event.Payload), errno.ServiceUnavailable.Code) {
			sawErrEvent = true
			break
		}
	}
	if !sawErrEvent {
		t.Fatalf("expected SSE error event containing %s", errno.ServiceUnavailable.Code)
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

func TestCodeCommentBatchThreeTierPermissionsExternalContextAndApprovalResume(t *testing.T) {
	ctx := context.Background()
	runner := newFakeRunnerPort(true)
	runner.caps.NativeRewindAnyNode = true
	fx := newTestFixture(t, runner, nil)
	t.Setenv("HOME", fx.tmpDir)
	t.Setenv("USERPROFILE", fx.tmpDir)
	t.Setenv("ELLO_HOME", fx.tmpDir)

	if err := os.MkdirAll(filepath.Join(fx.wtPath, "pkg"), 0o755); err != nil {
		t.Fatalf("mkdir wt pkg: %v", err)
	}
	srcFile := filepath.Join(fx.wtPath, "pkg", "calc.go")
	if err := os.WriteFile(srcFile, []byte("package pkg\n\nfunc Add(a, b int) int {\n\treturn a - b\n}\n"), 0o600); err != nil {
		t.Fatalf("write calc.go: %v", err)
	}

	// 1. Seed global default_permission_mode = "smart_auto" & continue_threads_after_restart = true in "global" JSON.
	now := fx.db.NowISO()
	if err := fx.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.AppSetting.WithContext(ctx).Create(&model.AppSetting{
			Key:       "global",
			ValueJSON: `{"default_permission_mode":"smart_auto","continue_threads_after_restart":true,"default_delivery_mode":"steer"}`,
			Revision:  1,
			UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		// Set botB (Codex) to inherit from global.
		if _, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(fx.botB)).Update(tx.Bot.DefaultPermissionMode, "inherit"); err != nil {
			return nil, err
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed global settings: %v", err)
	}

	// Create Codex session on botB (DefaultPermissionMode="inherit") -> inherits global "smart_auto".
	codexHarness := sse.HarnessCodex
	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID:       fx.botB,
		SessionKind: session.KindProject,
		ProjectID:   &fx.projID,
		WorktreeID:  &fx.wtID,
		HarnessID:   &codexHarness,
		Title:       "Codex 326 Session",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if sess.EffectiveConfig.PermissionMode != "smart_auto" {
		t.Fatalf("expected inherited global smart_auto, got %q", sess.EffectiveConfig.PermissionMode)
	}

	// Override session permission mode to full_access, then restore "inherit".
	fullMode := "full_access"
	patched, err := fx.svc.PatchSession(ctx, sess.ID, session.PatchRequest{
		ExpectedRevision:       sess.Revision,
		PermissionModeOverride: session.OptionalField[string]{Set: true, Value: &fullMode},
	})
	if err != nil || patched.EffectiveConfig.PermissionMode != "full_access" {
		t.Fatalf("expected session override full_access, got %+v err=%v", patched, err)
	}
	inheritMode := "inherit"
	restoredPerm, err := fx.svc.PatchSession(ctx, sess.ID, session.PatchRequest{
		ExpectedRevision:       patched.Revision,
		PermissionModeOverride: session.OptionalField[string]{Set: true, Value: &inheritMode},
	})
	if err != nil || restoredPerm.Overrides.PermissionMode != nil || restoredPerm.EffectiveConfig.PermissionMode != "smart_auto" {
		t.Fatalf("expected 'inherit' patch to clear override and restore smart_auto, got %+v err=%v", restoredPerm, err)
	}

	// 2. Seed an open code_comment and send message with code_comment_batch.
	commentID := "ccom_326_1"
	if err := fx.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.CodeComment.WithContext(ctx).Create(&model.CodeComment{
			ID: commentID, SessionID: sess.ID, ProjectID: fx.projID, WorktreeID: fx.wtID,
			FilePath: "pkg/calc.go", StartLine: 3, EndLine: 5, Side: "file",
			Body: "Subtraction bug in Add()", Status: "open", Revision: 1,
			CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seed code_comment: %v", err)
	}

	codexRef := "codex_thread_326"
	runner.mu.Lock()
	runner.autoReply = &scheduler.RunOutcome{
		Status:        scheduler.RunStatusCompleted,
		AssistantText: "Fixed Add()",
		HarnessRef:    &codexRef,
		ContextTokens: 4200,
	}
	runner.mu.Unlock()

	send1, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("Please fix these review comments"),
		Parts: []json.RawMessage{
			json.RawMessage(`{"type":"code_comment_batch","comment_ids":["` + commentID + `"]}`),
		},
	}, "")
	if err != nil {
		t.Fatalf("SendMessage with code_comment_batch: %v", err)
	}
	if strings.Contains(send1.RenderedText, "return a - b") {
		t.Fatalf("RenderedText should stay concise without code dump, got %q", send1.RenderedText)
	}
	<-runner.calledCh
	<-runner.startedCh
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun 1: %v", err)
	}

	req1 := runner.lastRequest()
	for _, want := range []string{"<code_comments", "pkg/calc.go", "return a - b", "Subtraction bug in Add()"} {
		if !strings.Contains(req1.Inputs[0].Text, want) {
			t.Fatalf("expanded code_comment_batch missing %q in model input:\n%s", want, req1.Inputs[0].Text)
		}
	}
	ccRow, err := fx.db.ReaderQuery.CodeComment.WithContext(ctx).Where(fx.db.ReaderQuery.CodeComment.ID.Eq(commentID)).First()
	if err != nil || ccRow.Status != "sent" {
		t.Fatalf("expected code_comment status='sent', got %+v err=%v", ccRow, err)
	}

	// 3. Fork btw side-chat, verify MergeSideChat blocks while side-chat run is active, then merges & injects once.
	forkedBtw, err := fx.svc.ForkSession(ctx, sess.ID, session.ForkRequest{Mode: session.ForkModeBtw})
	if err != nil {
		t.Fatalf("ForkSession btw: %v", err)
	}
	runner.mu.Lock()
	runner.autoReply = nil
	runner.mu.Unlock()

	if _, err := fx.svc.SendMessage(ctx, forkedBtw.Session.ID, session.MessageIngressRequest{
		Segments: textSegments("Side exploration"),
	}, ""); err != nil {
		t.Fatalf("SendMessage btw: %v", err)
	}
	btwHandle := <-runner.startedCh
	<-runner.calledCh

	if _, mErr := fx.svc.MergeSideChat(ctx, sess.ID, forkedBtw.Session.ID, session.MergeSideChatRequest{}); !errors.Is(mErr, errno.ResourceBusy) {
		t.Fatalf("expected MergeSideChat to reject active side-chat run with errno.ResourceBusy, got %v", mErr)
	}
	btwHandle.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted, AssistantText: "Side answer: use safefs.Open"}
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, forkedBtw.Session.ID); err != nil {
		t.Fatalf("WaitActiveRun btw: %v", err)
	}

	conclusion := "BTW_MERGED_CONCLUSION_MARKER"
	if _, err := fx.svc.MergeSideChat(ctx, sess.ID, forkedBtw.Session.ID, session.MergeSideChatRequest{
		Mode:       sessionjournal.SideChatMergeSummary,
		Conclusion: &conclusion,
	}); err != nil {
		t.Fatalf("MergeSideChat: %v", err)
	}

	runner.mu.Lock()
	runner.autoReply = &scheduler.RunOutcome{
		Status:        scheduler.RunStatusCompleted,
		AssistantText: "Turn 2 reply",
		HarnessRef:    &codexRef,
		ContextTokens: 6400,
	}
	runner.mu.Unlock()

	send2, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("Turn 2 after btw merge"),
	}, "")
	if err != nil {
		t.Fatalf("SendMessage 2: %v", err)
	}
	<-runner.calledCh
	<-runner.startedCh
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun 2: %v", err)
	}
	req2 := runner.lastRequest()
	if !strings.Contains(req2.HandoffMarkdown, "BTW_MERGED_CONCLUSION_MARKER") {
		t.Fatalf("expected Turn 2 HandoffMarkdown to contain btw conclusion, got %q", req2.HandoffMarkdown)
	}

	// 4. Rewind Turn 2 on Codex: ignores pending inbox item with Outbox event, recalculates ContextTokens,
	//    and sets RollbackTurns=1 + FallbackHandoffMarkdown on the next Codex run!
	pendingInboxID := "ibx_rewind_326"
	if err := fx.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.InboxItem.WithContext(ctx).Create(&model.InboxItem{
			ID: pendingInboxID, Kind: "cmd", State: "pending", BotID: fx.botB,
			SessionID: &sess.ID, RunID: send2.RunID, Title: "Approve cmd",
			Summary: "rm -rf build", PayloadJSON: `{"tool":"bash"}`,
			Revision: 1, CreatedAt: fx.db.NowISO(),
		})
	}); err != nil {
		t.Fatalf("seed pending inbox: %v", err)
	}

	rwResp, err := fx.svc.RewindSession(ctx, sess.ID, session.RewindRequest{
		BeforeNodeID: *send2.NodeID,
	})
	if err != nil || rwResp.HarnessContextResetRequired {
		t.Fatalf("expected Codex non-zero-turn rewind without full reset, got %+v err=%v", rwResp, err)
	}
	ibAfterRw, err := fx.db.ReaderQuery.InboxItem.WithContext(ctx).Where(fx.db.ReaderQuery.InboxItem.ID.Eq(pendingInboxID)).First()
	if err != nil || ibAfterRw.State != "ignored" || ibAfterRw.Revision != 2 {
		t.Fatalf("expected rewound inbox item state='ignored' rev=2, got %+v err=%v", ibAfterRw, err)
	}
	var inboxOutboxCount int64
	if err := fx.db.ReaderDB.WithContext(ctx).Model(&model.ChangeEvent{}).
		Where("entity = 'inbox' AND entity_id = ?", pendingInboxID).
		Count(&inboxOutboxCount).Error; err != nil || inboxOutboxCount != 1 {
		t.Fatalf("expected 1 Outbox event for ignored inbox item, got count=%d err=%v", inboxOutboxCount, err)
	}

	if _, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("Turn 2b after rewind"),
	}, ""); err != nil {
		t.Fatalf("SendMessage 2b: %v", err)
	}
	<-runner.calledCh
	<-runner.startedCh
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun 2b: %v", err)
	}
	req2b := runner.lastRequest()
	if req2b.RollbackTurns != 1 || !strings.Contains(req2b.FallbackHandoffMarkdown, "Subtraction bug in Add()") {
		t.Fatalf("expected RollbackTurns=1 and pre-rewind FallbackHandoffMarkdown, got rollback=%d fb=%q",
			req2b.RollbackTurns, req2b.FallbackHandoffMarkdown)
	}

	// 5. CompactSession on external harness sets HarnessRefStale=1 and feeds compacted summary on next run.
	compactResp, err := fx.svc.CompactSession(ctx, sess.ID, session.CompactSessionRequest{})
	if err != nil || !compactResp.Compacted {
		t.Fatalf("CompactSession: resp=%+v err=%v", compactResp, err)
	}
	if _, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("Turn 3 after compact"),
	}, ""); err != nil {
		t.Fatalf("SendMessage 3: %v", err)
	}
	<-runner.calledCh
	<-runner.startedCh
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun 3: %v", err)
	}
	req3 := runner.lastRequest()
	if req3.HarnessRef != nil || !strings.Contains(req3.HandoffMarkdown, "Compacted Conversation Summary") {
		t.Fatalf("expected nil HarnessRef and Compacted Conversation Summary after /compact, got ref=%v handoff=%q",
			req3.HarnessRef, req3.HandoffMarkdown)
	}

	// 6. Cross-Bot HandoverSession(fork_new_session) injects handoff.received into target external harness first run.
	handoverResp, err := fx.svc.HandoverSession(ctx, sess.ID, session.HandoverRequest{
		TargetBotID:   fx.botA,
		HarnessPolicy: session.HandoverForkNewSession,
	})
	if err != nil {
		t.Fatalf("HandoverSession: %v", err)
	}
	<-runner.calledCh
	<-runner.startedCh
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, handoverResp.Session.ID); err != nil {
		t.Fatalf("WaitActiveRun handover: %v", err)
	}
	reqHandover := runner.lastRequest()
	if !strings.Contains(reqHandover.HandoffMarkdown, "Handoff Pack") {
		t.Fatalf("expected Handoff Pack in target session first run, got %q", reqHandover.HandoffMarkdown)
	}

	// 7. RecoverOnStartup reads "global" continue_threads_after_restart=true, resets steering queue items,
	//    holds sessions with pending startup approval cards, and spawns approval_resume once approved!
	orphanSess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID:       fx.botA,
		SessionKind: session.KindProject,
		ProjectID:   &fx.projID,
		WorktreeID:  &fx.wtID,
		Title:       "Orphan Approval Session",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession orphan: %v", err)
	}
	autoSess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID:       fx.botB,
		SessionKind: session.KindProject,
		ProjectID:   &fx.projID,
		WorktreeID:  &fx.wtID,
		Title:       "Auto Resume Session",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession auto: %v", err)
	}
	orphanRunID := "run_orphan_326"
	orphanInboxID := "ibx_orphan_326"
	if err := fx.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Run.WithContext(ctx).Create(&model.Run{
			ID: orphanRunID, SessionID: orphanSess.ID, BotID: fx.botA, HarnessID: "claude",
			Status: string(scheduler.RunStatusRunning), TriggerKind: "user", Priority: 100, CreatedAt: now,
		}); err != nil {
			return nil, err
		}
		if err := tx.InboxItem.WithContext(ctx).Create(&model.InboxItem{
			ID: orphanInboxID, Kind: "cmd", State: "pending", BotID: fx.botA,
			SessionID: &orphanSess.ID, RunID: &orphanRunID, Title: "Approve bash",
			Summary: "python3 deploy.py", PayloadJSON: `{"tool":"bash","command_or_args":{"command":"python3 deploy.py"}}`,
			Revision: 1, CreatedAt: now,
		}); err != nil {
			return nil, err
		}
		if err := tx.Run.WithContext(ctx).Create(&model.Run{
			ID: "run_auto_326", SessionID: autoSess.ID, BotID: fx.botB, HarnessID: "codex",
			Status: string(scheduler.RunStatusRunning), TriggerKind: "user", Priority: 100, CreatedAt: now,
		}); err != nil {
			return nil, err
		}
		return nil, tx.RunQueueItem.WithContext(ctx).Create(&model.RunQueueItem{
			ID: "rq_steer_326", SessionID: autoSess.ID, DeliveryMode: "steer",
			Status: string(scheduler.QueueStatusSteering), InputID: "inp_q_326",
			PayloadJSON: `{"input_id":"inp_q_326","text":"Drained from stranded steering"}`,
			Position:    1, TriggerKind: "user", Priority: 100, CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seed startup recovery rows: %v", err)
	}

	report, err := fx.svc.Scheduler().RecoverOnStartup(ctx)
	if err != nil {
		t.Fatalf("RecoverOnStartup: %v", err)
	}
	if !report.ContinueThreadsAfterRestart {
		t.Fatalf("expected ContinueThreadsAfterRestart=true from global settings, got %+v", report)
	}
	<-runner.calledCh
	<-runner.startedCh
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, autoSess.ID); err != nil {
		t.Fatalf("WaitActiveRun autoSess: %v", err)
	}
	// orphanSess must NOT have been auto-resumed yet while orphanInboxID is still pending.
	if fx.svc.Scheduler().ActiveRunID(orphanSess.ID) != nil {
		t.Fatal("orphanSess should wait until pending approval card is resolved")
	}

	// Resolve orphanInboxID as approved -> watcher triggers approval_resume run automatically!
	approvedJSON := `{"outcome":"approved","decision":"approve","remember_scope":"session"}`
	if err := fx.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		_, uErr := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(orphanInboxID)).UpdateSimple(
			tx.InboxItem.State.Value("resolved"),
			tx.InboxItem.ResolutionJSON.Value(approvedJSON),
			tx.InboxItem.ResolvedAt.Value(fx.db.NowISO()),
			tx.InboxItem.Revision.Value(2),
		)
		return nil, uErr
	}); err != nil {
		t.Fatalf("resolve orphan inbox item: %v", err)
	}

	waitCtx, cancelWait := context.WithTimeout(ctx, 5*time.Second)
	defer cancelWait()
	var resumedReq scheduler.RunExecRequest
	select {
	case resumedReq = <-runner.calledCh:
		<-runner.startedCh
	case <-waitCtx.Done():
		t.Fatal("timed out waiting for orphan approval_resume run wakeup")
	}
	if resumedReq.SessionID != orphanSess.ID || !strings.Contains(resumedReq.Inputs[0].Text, "python3 deploy.py") {
		t.Fatalf("unexpected approval_resume request: %+v", resumedReq)
	}
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, orphanSess.ID); err != nil {
		t.Fatalf("WaitActiveRun orphanSess: %v", err)
	}
	var approvalRuns []*model.Run
	if err := fx.db.ReaderDB.WithContext(ctx).
		Where("session_id = ? AND trigger_kind = 'approval_resume'", orphanSess.ID).
		Find(&approvalRuns).Error; err != nil || len(approvalRuns) != 1 {
		t.Fatalf("expected 1 approval_resume run in DB, got len=%d err=%v", len(approvalRuns), err)
	}
}

func TestCodexRewindRollbackWatermarkPreservedAfterFailedStartRun(t *testing.T) {
	ctx := context.Background()
	runner := newFakeRunnerPort(false)
	runner.caps.NativeRewindAnyNode = true
	codexRef := "codex_thr_watermark_1"
	runner.autoReply = &scheduler.RunOutcome{
		Status:        scheduler.RunStatusCompleted,
		AssistantText: "codex turn ok",
		HarnessRef:    &codexRef,
	}
	fx := newTestFixture(t, runner, nil)
	t.Setenv("HOME", fx.tmpDir)
	t.Setenv("USERPROFILE", fx.tmpDir)
	t.Setenv("ELLO_HOME", fx.tmpDir)

	codexHarness := sse.HarnessCodex
	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID:       fx.botB,
		SessionKind: session.KindProject,
		ProjectID:   &fx.projID,
		WorktreeID:  &fx.wtID,
		HarnessID:   &codexHarness,
		Title:       "Codex Rollback Watermark Retry",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Complete two turns on codex_thr_watermark_1.
	if _, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("Turn 1 keep"),
	}, ""); err != nil {
		t.Fatalf("SendMessage(Turn 1): %v", err)
	}
	<-runner.calledCh
	<-runner.startedCh
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun(Turn 1): %v", err)
	}

	send2, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("Turn 2 discard"),
	}, "")
	if err != nil || send2.NodeID == nil {
		t.Fatalf("SendMessage(Turn 2): resp=%+v err=%v", send2, err)
	}
	<-runner.calledCh
	<-runner.startedCh
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun(Turn 2): %v", err)
	}

	// Rewind before Turn 2 -> discards 1 user turn.
	if _, err := fx.svc.RewindSession(ctx, sess.ID, session.RewindRequest{BeforeNodeID: *send2.NodeID}); err != nil {
		t.Fatalf("RewindSession: %v", err)
	}

	// Attempt 1 after Rewind: StartRun fails before Codex executes thread/rollback.
	runner.mu.Lock()
	runner.startErr = errors.New("codex app-server launch failed")
	runner.mu.Unlock()
	if _, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("Turn 3 first attempt fails"),
	}, ""); err != nil {
		t.Fatalf("SendMessage attempt 1: %v", err)
	}
	reqFail := <-runner.calledCh
	if reqFail.RollbackTurns != 1 {
		t.Fatalf("attempt 1 expected RollbackTurns=1, got %d", reqFail.RollbackTurns)
	}
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun attempt 1: %v", err)
	}

	// Attempt 2 retry: failed prior run MUST NOT have consumed the rollback watermark.
	runner.mu.Lock()
	runner.startErr = nil
	runner.autoReply = &scheduler.RunOutcome{
		Status:            scheduler.RunStatusCompleted,
		AssistantText:     "codex retry ok",
		HarnessRef:        &codexRef,
		RollbackCommitted: true,
	}
	runner.mu.Unlock()
	if _, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("Turn 3 retry succeeds"),
	}, ""); err != nil {
		t.Fatalf("SendMessage attempt 2: %v", err)
	}
	reqRetry := <-runner.calledCh
	<-runner.startedCh
	if reqRetry.RollbackTurns != 1 {
		t.Fatalf("retry after failed StartRun lost pending rollback turns: got RollbackTurns=%d, want 1", reqRetry.RollbackTurns)
	}
	if strings.TrimSpace(reqRetry.FallbackHandoffMarkdown) == "" {
		t.Fatal("expected non-empty FallbackHandoffMarkdown on retry carrying RollbackTurns=1")
	}
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun attempt 2: %v", err)
	}

	// Attempt 3 after successful rollback/run: watermark is now consumed -> RollbackTurns == 0.
	if _, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("Turn 4 clean"),
	}, ""); err != nil {
		t.Fatalf("SendMessage attempt 3: %v", err)
	}
	reqAfter := <-runner.calledCh
	<-runner.startedCh
	if reqAfter.RollbackTurns != 0 {
		t.Fatalf("expected RollbackTurns=0 after committed rollback run, got %d", reqAfter.RollbackTurns)
	}
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun attempt 3: %v", err)
	}
}

func TestOrphanApprovalWatcherAndResumeSessionIdempotentSingleRun(t *testing.T) {
	ctx := context.Background()
	runner := newFakeRunnerPort(false)
	runner.autoReply = &scheduler.RunOutcome{
		Status:        scheduler.RunStatusCompleted,
		AssistantText: "single approval resume ok",
	}
	fx := newTestFixture(t, runner, nil)
	t.Setenv("HOME", fx.tmpDir)
	t.Setenv("USERPROFILE", fx.tmpDir)
	t.Setenv("ELLO_HOME", fx.tmpDir)

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID:       fx.botA,
		SessionKind: session.KindProject,
		ProjectID:   &fx.projID,
		WorktreeID:  &fx.wtID,
		Title:       "Orphan Approval Concurrency",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	now := fx.db.NowISO()
	orphanRunID := "run_orphan_race_1"
	orphanInboxID := "ibx_orphan_race_1"
	if err := fx.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Run.WithContext(ctx).Create(&model.Run{
			ID: orphanRunID, SessionID: sess.ID, BotID: fx.botA, HarnessID: "native",
			Status: string(scheduler.RunStatusRunning), TriggerKind: "user", Priority: 100, CreatedAt: now,
		}); err != nil {
			return nil, err
		}
		return nil, tx.InboxItem.WithContext(ctx).Create(&model.InboxItem{
			ID: orphanInboxID, Kind: "cmd", State: "pending", BotID: fx.botA,
			SessionID: &sess.ID, RunID: &orphanRunID, Title: "Approve deploy",
			Summary: "python3 deploy.py", PayloadJSON: `{"tool":"bash","command_or_args":{"command":"python3 deploy.py"}}`,
			Revision: 1, CreatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seed orphan run and inbox: %v", err)
	}

	if _, err := fx.svc.Scheduler().RecoverOnStartup(ctx); err != nil {
		t.Fatalf("RecoverOnStartup: %v", err)
	}

	// Mark the approval card resolved as approved.
	approvedJSON := `{"kind":"cmd","decision":"allow","outcome":"approved","remember_scope":"session"}`
	if err := fx.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		_, uErr := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(orphanInboxID)).UpdateSimple(
			tx.InboxItem.State.Value("resolved"),
			tx.InboxItem.ResolutionJSON.Value(approvedJSON),
			tx.InboxItem.ResolvedAt.Value(fx.db.NowISO()),
			tx.InboxItem.Revision.Value(2),
		)
		return nil, uErr
	}); err != nil {
		t.Fatalf("resolve orphan inbox card: %v", err)
	}

	resolvedRow, err := fx.db.ReaderQuery.InboxItem.WithContext(ctx).
		Where(fx.db.ReaderQuery.InboxItem.ID.Eq(orphanInboxID)).First()
	if err != nil {
		t.Fatalf("load resolved inbox row: %v", err)
	}

	// Race watcher wakeup, ResumeSession, and direct ResumeAfterApproval concurrently.
	startGate := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		<-startGate
		fx.svc.Scheduler().NotifyInboxChanged()
	}()
	go func() {
		defer wg.Done()
		<-startGate
		_, _ = fx.svc.ResumeSession(ctx, sess.ID, scheduler.ResumeSessionRequest{})
	}()
	go func() {
		defer wg.Done()
		<-startGate
		_, _ = fx.svc.Scheduler().ResumeAfterApproval(ctx, resolvedRow)
	}()
	close(startGate)
	wg.Wait()

	// Wait for the single triggered approval_resume run to start and complete.
	waitCtx, cancelWait := context.WithTimeout(ctx, 5*time.Second)
	defer cancelWait()
	select {
	case <-runner.calledCh:
		<-runner.startedCh
	case <-waitCtx.Done():
		t.Fatal("timed out waiting for approval_resume run")
	}
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun: %v", err)
	}

	// A late duplicate ResumeAfterApproval after run completion must be rejected cleanly.
	if _, dupErr := fx.svc.Scheduler().ResumeAfterApproval(ctx, resolvedRow); !errors.Is(dupErr, scheduler.ErrNoRecoverableRun) {
		t.Fatalf("expected ErrNoRecoverableRun on late duplicate ResumeAfterApproval, got %v", dupErr)
	}
	fx.svc.Scheduler().NotifyInboxChanged()

	// Confirm strictly ONE approval_resume run exists and runner was invoked exactly once.
	runner.mu.Lock()
	gotStarts := len(runner.requests)
	runner.mu.Unlock()
	if gotStarts != 1 {
		t.Fatalf("expected runner.StartRun called exactly once, got %d", gotStarts)
	}
	var approvalRuns []*model.Run
	if err := fx.db.ReaderDB.WithContext(ctx).
		Where("session_id = ? AND trigger_kind = 'approval_resume'", sess.ID).
		Find(&approvalRuns).Error; err != nil || len(approvalRuns) != 1 {
		t.Fatalf("expected exactly 1 approval_resume run in DB, got %d (err=%v)", len(approvalRuns), err)
	}
}

func TestSecondCompactUsesLatestCompactionWindowForTokensBefore(t *testing.T) {
	ctx := context.Background()
	runner := newFakeRunnerPort(false)
	runner.autoReply = &scheduler.RunOutcome{
		Status:        scheduler.RunStatusCompleted,
		AssistantText: "short ack",
	}
	fx := newTestFixture(t, runner, nil)
	t.Setenv("HOME", fx.tmpDir)
	t.Setenv("USERPROFILE", fx.tmpDir)
	t.Setenv("ELLO_HOME", fx.tmpDir)

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID:       fx.botA,
		SessionKind: session.KindProject,
		ProjectID:   &fx.projID,
		WorktreeID:  &fx.wtID,
		Title:       "Second Compact Window Tokens",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Turn 1 has a large payload (~1200+ tokens); Turn 2 is short.
	hugeTurn1 := strings.Repeat("verbose architecture analysis sentence with distinct detail. ", 180)
	for _, msg := range []string{hugeTurn1, "Turn 2 short follow-up"} {
		if _, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
			Segments: textSegments(msg),
		}, ""); err != nil {
			t.Fatalf("SendMessage: %v", err)
		}
		<-runner.calledCh
		<-runner.startedCh
		if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
			t.Fatalf("WaitActiveRun: %v", err)
		}
	}

	comp1, err := fx.svc.CompactSession(ctx, sess.ID, session.CompactSessionRequest{})
	if err != nil || !comp1.Compacted {
		t.Fatalf("first CompactSession: resp=%+v err=%v", comp1, err)
	}

	// Add short Turn 3, then run a second manual /compact.
	if _, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("Turn 3 short follow-up"),
	}, ""); err != nil {
		t.Fatalf("SendMessage turn 3: %v", err)
	}
	<-runner.calledCh
	<-runner.startedCh
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun turn 3: %v", err)
	}

	comp2, err := fx.svc.CompactSession(ctx, sess.ID, session.CompactSessionRequest{})
	if err != nil || !comp2.Compacted {
		t.Fatalf("second CompactSession: resp=%+v err=%v", comp2, err)
	}
	// Second compaction's TokensBefore must reflect the effective post-comp1
	// window rather than re-counting the compacted-away huge Turn 1.
	if comp2.TokensBefore >= comp1.TokensBefore {
		t.Fatalf("second compact inflated TokensBefore from pre-compaction turns: comp2.TokensBefore=%d >= comp1.TokensBefore=%d (comp1.TokensAfter=%d)",
			comp2.TokensBefore, comp1.TokensBefore, comp1.TokensAfter)
	}
}
