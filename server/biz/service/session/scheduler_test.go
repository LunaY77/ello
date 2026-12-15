package session_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/session"
)

type fakeRunHandle struct {
	runID     string
	releaseCh chan session.RunOutcome
	steerCh   chan session.RunInputItem
	cancelCh  chan struct{}
	once      sync.Once
}

func newFakeRunHandle(runID string) *fakeRunHandle {
	return &fakeRunHandle{
		runID:     runID,
		releaseCh: make(chan session.RunOutcome, 1),
		steerCh:   make(chan session.RunInputItem, 8),
		cancelCh:  make(chan struct{}),
	}
}

func (h *fakeRunHandle) RunID() string { return h.runID }
func (h *fakeRunHandle) PID() int      { return 4242 }

func (h *fakeRunHandle) Steer(_ context.Context, item session.RunInputItem) (bool, error) {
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

func (h *fakeRunHandle) Wait(ctx context.Context) (session.RunOutcome, error) {
	select {
	case out := <-h.releaseCh:
		return out, nil
	case <-h.cancelCh:
		return session.RunOutcome{Status: session.RunStatusCancelled}, nil
	case <-ctx.Done():
		return session.RunOutcome{Status: session.RunStatusCancelled}, ctx.Err()
	}
}

type fakeRunnerPort struct {
	caps      session.RunnerCapabilities
	startedCh chan *fakeRunHandle
	mu        sync.Mutex
	requests  []session.RunExecRequest
	autoReply *session.RunOutcome
}

func newFakeRunnerPort(liveSteer bool) *fakeRunnerPort {
	return &fakeRunnerPort{
		caps:      session.RunnerCapabilities{LiveSteer: liveSteer, NativeCompact: true},
		startedCh: make(chan *fakeRunHandle, 16),
	}
}

func (r *fakeRunnerPort) Capabilities(_ session.HarnessID) session.RunnerCapabilities {
	return r.caps
}

func (r *fakeRunnerPort) StartRun(_ context.Context, req session.RunExecRequest) (session.RunHandle, error) {
	r.mu.Lock()
	r.requests = append(r.requests, req)
	auto := r.autoReply
	r.mu.Unlock()

	h := newFakeRunHandle(req.RunID)
	if auto != nil {
		h.releaseCh <- *auto
	}
	r.startedCh <- h
	return h, nil
}

func (r *fakeRunnerPort) lastRequest() session.RunExecRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.requests[len(r.requests)-1]
}

func TestSchedulerSerialRunSteerAndQueueOps(t *testing.T) {
	ctx := context.Background()
	runner := newFakeRunnerPort(true)
	fx := newTestFixture(t, runner, nil)

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(session.HarnessClaude),
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// HTTP-132: First message starts active run #1.
	sub1, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("build parser"),
	}, "msg-1")
	if err != nil {
		t.Fatalf("SendMessage #1: %v", err)
	}
	if sub1.Disposition != session.DispositionStarted || sub1.RunID == nil {
		t.Fatalf("expected started run, got %+v", sub1)
	}
	h1 := <-runner.startedCh

	// Mid-run live steer delivers into active handle.
	steerRes, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments:     textSegments("also support comments"),
		DeliveryMode: session.DeliverySteer,
	}, "")
	if err != nil {
		t.Fatalf("SendMessage steer: %v", err)
	}
	if steerRes.Disposition != session.DispositionSteered {
		t.Fatalf("expected steered disposition, got %+v", steerRes)
	}
	steeredItem := <-h1.steerCh
	if steeredItem.Text != "also support comments" {
		t.Fatalf("unexpected steered text: %q", steeredItem.Text)
	}

	// Mid-run queued items: HTTP-133..136 (list/patch/delete/promote).
	q1, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("second task"), DeliveryMode: session.DeliveryQueue,
	}, "")
	if err != nil || q1.Disposition != session.DispositionQueued || q1.QueueItemID == nil {
		t.Fatalf("queue #1 failed: res=%+v err=%v", q1, err)
	}
	q2, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("urgent third task"), DeliveryMode: session.DeliveryQueue,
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
	if err != nil || promoted.Status != session.QueueStatusInjected {
		t.Fatalf("PromoteQueueItem expected injected via live steer, got %+v err=%v", promoted, err)
	}
	promotedSteer := <-h1.steerCh
	if promotedSteer.Text != "super urgent task" {
		t.Fatalf("expected promoted item steered live, got %q", promotedSteer.Text)
	}

	// Enqueue q3 and delete q1 so q3 remains to test post-run auto-drain.
	q3, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("auto drain task"), DeliveryMode: session.DeliveryQueue,
	}, "")
	if err != nil || q3.QueueItemID == nil {
		t.Fatalf("queue #3 failed: %+v err=%v", q3, err)
	}
	if err := fx.svc.DeleteQueueItem(ctx, sess.ID, *q1.QueueItemID); err != nil {
		t.Fatalf("DeleteQueueItem: %v", err)
	}

	// Finish run #1 -> scheduler auto-drains promoted q2 into run #2.
	h1.releaseCh <- session.RunOutcome{
		Status:        session.RunStatusCompleted,
		AssistantText: "parser built",
		Usage:         &session.RunUsage{InputTokens: 100, OutputTokens: 50},
	}

	select {
	case h2 := <-runner.startedCh:
		h2.releaseCh <- session.RunOutcome{
			Status:        session.RunStatusCompleted,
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
		BotID: fx.botA, HarnessID: harnessPtr(session.HarnessClaude),
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	_, err = fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{Segments: textSegments("long task")}, "")
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	<-runner.startedCh

	// HTTP-145 / HTTP-137: StopSession & CancelSession cancel active run cleanly.
	stopped, err := fx.svc.StopSession(ctx, sess.ID)
	if err != nil || !stopped.Stopped {
		t.Fatalf("StopSession expected stopped=true, got %+v err=%v", stopped, err)
	}
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun after stop: %v", err)
	}

	// HTTP-146: ResumeSession with fallback_model starts a fresh resumed run.
	runner.autoReply = &session.RunOutcome{
		Status:        session.RunStatusCompleted,
		AssistantText: "resumed ok",
	}
	resumed, err := fx.svc.ResumeSession(ctx, sess.ID, session.ResumeSessionRequest{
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
	runner.autoReply = &session.RunOutcome{Status: session.RunStatusCompleted, AssistantText: "recovered"}
	fx := newTestFixture(t, runner, nil)

	sess1, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(session.HarnessClaude), Title: "Crashed Running",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession sess1: %v", err)
	}
	sess2, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(session.HarnessClaude), Title: "Idle With Queue",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession sess2: %v", err)
	}

	now := fx.db.NowISO()
	lingeringRunID := "run_lingering_crash"
	if err := fx.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Run.WithContext(ctx).Create(&model.Run{
			ID: lingeringRunID, SessionID: sess1.ID, BotID: fx.botA,
			HarnessID: string(session.HarnessClaude), Status: string(session.RunStatusRunning),
			TriggerKind: "user", Priority: session.PriorityInteractive,
			StartedAt: &now, CreatedAt: now,
		}); err != nil {
			return nil, err
		}
		if err := tx.RunQueueItem.WithContext(ctx).Create(&model.RunQueueItem{
			ID: "qi_idle_1", SessionID: sess2.ID, Position: 0, InputID: "inp_idle_1",
			PayloadJSON: `{"text":"queued before crash"}`, DeliveryMode: "queue", Status: "queued",
			TriggerKind: "user", Priority: session.PriorityInteractive,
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
	if runRow.Status != string(session.RunStatusInterrupted) {
		t.Fatalf("expected interrupted status, got %s", runRow.Status)
	}
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess2.ID); err != nil {
		t.Fatalf("WaitActiveRun sess2: %v", err)
	}
}

func TestConcurrencyGatePriorityAndStaggerSynctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		policy := session.DefaultConcurrencyPolicy()
		policy.MaxGlobalRuns = 2
		policy.LaunchStagger = 300 * time.Millisecond
		gate := session.NewConcurrencyGate(&policy, time.Now)

		start := time.Now()
		waited1, err := gate.ApplyLaunchStagger(ctx, session.HarnessAgy)
		if err != nil || waited1 != 0 {
			t.Fatalf("first stagger: waited=%v err=%v", waited1, err)
		}
		waited2, err := gate.ApplyLaunchStagger(ctx, session.HarnessAgy)
		if err != nil || waited2 < 300*time.Millisecond || time.Since(start) < 300*time.Millisecond {
			t.Fatalf("expected >=300ms per-harness stagger, waited=%v elapsed=%v err=%v", waited2, time.Since(start), err)
		}

		p1, err := gate.Acquire(ctx, "r1", "b1", session.HarnessAgy, session.PriorityInteractive, false)
		if err != nil {
			t.Fatalf("Acquire p1: %v", err)
		}
		p2, err := gate.Acquire(ctx, "r2", "b2", session.HarnessAgy, session.PriorityInteractive, false)
		if err != nil {
			t.Fatalf("Acquire p2: %v", err)
		}

		// With MaxGlobalRuns=2 occupied, enqueue Background and Interactive waiters;
		// releasing one slot must wake Interactive before Background.
		order := make(chan string, 2)
		go func() {
			p, aErr := gate.Acquire(ctx, "r3", "b3", session.HarnessClaude, session.PriorityBackground, false)
			if aErr == nil {
				order <- "low"
				gate.Release(p)
			}
		}()
		synctest.Wait()
		go func() {
			p, aErr := gate.Acquire(ctx, "r4", "b4", session.HarnessClaude, session.PriorityInteractive, false)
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

// TestSessionServiceParityGapsRound2 verifies P1-3 #2, #3, #4:
// - HandoverSwitchOnNextTurn consumes pending_harness_switch on next turn with HandoffMarkdown;
// - ResumeSession returns 409 NO_RECOVERABLE_RUN on idle session and consumes pending queue items;
// - drainNextQueuedItem skips future NotBeforeAt items without starving ready items behind them.
func TestSessionServiceParityGapsRound2(t *testing.T) {
	ctx := context.Background()
	runner := newFakeRunnerPort(false)
	fx := newTestFixture(t, runner, nil)

	// 1. P1-3 #3: ResumeSession on fresh idle session returns 409 NO_RECOVERABLE_RUN.
	idleSess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(session.HarnessClaude), Title: "Fresh Idle",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession idle: %v", err)
	}
	if _, err := fx.svc.ResumeSession(ctx, idleSess.ID, session.ResumeSessionRequest{}); !errors.Is(err, session.ErrNoRecoverableRun) {
		t.Fatalf("expected 409 NO_RECOVERABLE_RUN on idle session, got %v", err)
	}

	// ResumeSession on idle session with a pending queue item consumes the queued item.
	now := fx.db.NowISO()
	if err := fx.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.RunQueueItem.WithContext(ctx).Create(&model.RunQueueItem{
			ID: "rqi_resume_1", SessionID: idleSess.ID, Status: string(session.QueueStatusQueued),
			DeliveryMode: string(session.DeliveryQueue), InputID: "inp_r1",
			PayloadJSON: `{"input_id":"inp_r1","text":"queued resume prompt","source_kind":"app"}`,
			TriggerKind: "user", Priority: session.PriorityInteractive, Position: 1,
			CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seed queue item for resume: %v", err)
	}
	runner.autoReply = &session.RunOutcome{Status: session.RunStatusCompleted, AssistantText: "resumed queue ok"}
	resumed, err := fx.svc.ResumeSession(ctx, idleSess.ID, session.ResumeSessionRequest{})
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
		BotID: fx.botA, HarnessID: harnessPtr(session.HarnessClaude), Title: "Switch Next Turn",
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
	if err != nil || hoRes.PendingHarnessSwitch == nil || *hoRes.PendingHarnessSwitch != string(session.HarnessCodex) {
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
	if lastReq.HarnessID != session.HarnessCodex {
		t.Fatalf("expected next turn to run on codex, got %s", lastReq.HarnessID)
	}
	if len(lastReq.HandoffMarkdown) == 0 {
		t.Fatalf("expected non-empty HandoffMarkdown after pending_harness_switch consumption")
	}
	dbSess, err := fx.db.ReaderQuery.Session.WithContext(ctx).Where(fx.db.ReaderQuery.Session.ID.Eq(hoSess.ID)).First()
	if err != nil || dbSess.HarnessID != string(session.HarnessCodex) || dbSess.PendingHarnessSwitch != nil {
		t.Fatalf("expected DB harness_id=codex and pending_harness_switch=nil, got harness=%s pending=%v err=%v", dbSess.HarnessID, dbSess.PendingHarnessSwitch, err)
	}

	// 3. P1-3 #4: drainNextQueuedItem skips future NotBeforeAt item without starving ready item behind it.
	runner.autoReply = nil
	qSess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(session.HarnessClaude), Title: "NotBeforeAt Skip",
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
				ID: "rqi_delayed_head", SessionID: qSess.ID, Status: string(session.QueueStatusQueued),
				DeliveryMode: string(session.DeliveryQueue), InputID: "inp_d1",
				PayloadJSON: `{"input_id":"inp_d1","text":"delayed item 1","source_kind":"app"}`,
				TriggerKind: "user", Priority: session.PriorityInteractive, Position: 1,
				NotBeforeAt: &futureISO, CreatedAt: now, UpdatedAt: now,
			},
			{
				ID: "rqi_ready_second", SessionID: qSess.ID, Status: string(session.QueueStatusQueued),
				DeliveryMode: string(session.DeliveryQueue), InputID: "inp_r2",
				PayloadJSON: `{"input_id":"inp_r2","text":"ready item 2","source_kind":"app"}`,
				TriggerKind: "user", Priority: session.PriorityInteractive, Position: 2,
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
	hBlock.releaseCh <- session.RunOutcome{Status: session.RunStatusCompleted, AssistantText: "run 1 done"}
	select {
	case hReady := <-runner.startedCh:
		hReady.releaseCh <- session.RunOutcome{Status: session.RunStatusCompleted, AssistantText: "ready 2 done"}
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
