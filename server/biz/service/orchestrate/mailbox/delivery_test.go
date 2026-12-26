package mailbox

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/eventwait"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/routing"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func TestFormatDeliveryText(t *testing.T) {
	t.Parallel()

	strPtr := func(s string) *string { return &s }

	cases := []struct {
		name string
		row  *model.BotMessage
		want string
	}{
		{
			name: "includes from_session_id when present",
			row: &model.BotMessage{
				ID:            "bmsg_1",
				SwarmID:       strPtr("swm_1"),
				FromBotID:     "bot_sender",
				FromSessionID: strPtr("sess_origin_1"),
				Kind:          "task",
				PayloadJSON:   `{"body":"hello"}`,
			},
			want: "[mail:task] from=bot_sender msg_id=bmsg_1 swarm_id=swm_1 from_session_id=sess_origin_1\n{\"body\":\"hello\"}",
		},
		{
			name: "omits swarm_id for pure point-to-point mail",
			row: &model.BotMessage{
				ID:            "bmsg_p2p",
				SwarmID:       nil,
				FromBotID:     "bot_sender",
				FromSessionID: strPtr("sess_origin_p2p"),
				Kind:          "question",
				PayloadJSON:   `{"question":"ready?"}`,
			},
			want: "[mail:question] from=bot_sender msg_id=bmsg_p2p from_session_id=sess_origin_p2p\n{\"question\":\"ready?\"}",
		},
		{
			name: "trims surrounding whitespace on from_session_id",
			row: &model.BotMessage{
				ID:            "bmsg_2",
				SwarmID:       strPtr("swm_1"),
				FromBotID:     "bot_sender",
				FromSessionID: strPtr("  sess_origin_2  "),
				Kind:          "reply",
				PayloadJSON:   `{"body":"done"}`,
			},
			want: "[mail:reply] from=bot_sender msg_id=bmsg_2 swarm_id=swm_1 from_session_id=sess_origin_2\n{\"body\":\"done\"}",
		},
		{
			name: "omits from_session_id when nil",
			row: &model.BotMessage{
				ID:            "bmsg_3",
				SwarmID:       strPtr("swm_1"),
				FromBotID:     "bot_sender",
				FromSessionID: nil,
				Kind:          "handoff",
				PayloadJSON:   `{"body":"without-origin"}`,
			},
			want: "[mail:handoff] from=bot_sender msg_id=bmsg_3 swarm_id=swm_1\n{\"body\":\"without-origin\"}",
		},
		{
			name: "omits from_session_id when blank",
			row: &model.BotMessage{
				ID:            "bmsg_4",
				SwarmID:       strPtr("swm_1"),
				FromBotID:     "bot_sender",
				FromSessionID: strPtr("   \t  "),
				Kind:          "question",
				PayloadJSON:   `{"question":"status?"}`,
			},
			want: "[mail:question] from=bot_sender msg_id=bmsg_4 swarm_id=swm_1\n{\"question\":\"status?\"}",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := formatDeliveryText(tc.row); got != tc.want {
				t.Fatalf("formatDeliveryText() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFormatBatchDeliveryText(t *testing.T) {
	t.Parallel()

	strPtr := func(s string) *string { return &s }
	m1 := &model.BotMessage{
		ID:            "bmsg_1",
		SwarmID:       strPtr("swm_1"),
		FromBotID:     "bot_1",
		FromSessionID: strPtr("sess_1"),
		Kind:          "reply",
		PayloadJSON:   `{"body":"first"}`,
	}
	m2 := &model.BotMessage{
		ID:            "bmsg_2",
		SwarmID:       strPtr("swm_1"),
		FromBotID:     "bot_2",
		FromSessionID: strPtr("sess_2"),
		Kind:          "reply",
		PayloadJSON:   `{"body":"second"}`,
	}

	// Single-item batch MUST stay byte-for-byte identical to formatDeliveryText.
	if got, want := formatBatchDeliveryText([]*model.BotMessage{m1}), formatDeliveryText(m1); got != want {
		t.Fatalf("single-item batch = %q, want %q", got, want)
	}

	gotMulti := formatBatchDeliveryText([]*model.BotMessage{m1, m2})
	wantMulti := "[mail:batch count=2]\n" +
		"[mail:reply] from=bot_1 msg_id=bmsg_1 swarm_id=swm_1 from_session_id=sess_1\n{\"body\":\"first\"}\n---\n" +
		"[mail:reply] from=bot_2 msg_id=bmsg_2 swarm_id=swm_1 from_session_id=sess_2\n{\"body\":\"second\"}"
	if gotMulti != wantMulti {
		t.Fatalf("multi-item batch =\n%s\nwant:\n%s", gotMulti, wantMulti)
	}
}

type testBusyRunHandle struct {
	runID     string
	releaseCh chan scheduler.RunOutcome
	cancelCh  chan struct{}
	once      sync.Once
}

func (h *testBusyRunHandle) RunID() string { return h.runID }
func (h *testBusyRunHandle) PID() int      { return 0 }
func (h *testBusyRunHandle) Steer(_ context.Context, _ scheduler.RunInputItem) (bool, error) {
	return false, nil
}

func (h *testBusyRunHandle) Cancel(_ context.Context) error {
	h.once.Do(func() { close(h.cancelCh) })
	return nil
}

func (h *testBusyRunHandle) ForceKill(_ context.Context) error {
	h.once.Do(func() { close(h.cancelCh) })
	return nil
}

func (h *testBusyRunHandle) Wait(ctx context.Context) (scheduler.RunOutcome, error) {
	select {
	case out := <-h.releaseCh:
		return out, nil
	case <-h.cancelCh:
		return scheduler.RunOutcome{Status: scheduler.RunStatusCancelled}, nil
	case <-ctx.Done():
		return scheduler.RunOutcome{Status: scheduler.RunStatusCancelled}, ctx.Err()
	}
}

type startedRunEvent struct {
	req    scheduler.RunExecRequest
	handle *testBusyRunHandle
}

type testBusyRunner struct {
	startedCh chan startedRunEvent
}

func (r *testBusyRunner) Capabilities(_ sse.HarnessID) scheduler.RunnerCapabilities {
	return scheduler.RunnerCapabilities{LiveSteer: false}
}

func (r *testBusyRunner) StartRun(_ context.Context, req scheduler.RunExecRequest) (scheduler.RunHandle, error) {
	h := &testBusyRunHandle{
		runID:     req.RunID,
		releaseCh: make(chan scheduler.RunOutcome, 1),
		cancelCh:  make(chan struct{}),
	}
	r.startedCh <- startedRunEvent{req: req, handle: h}
	return h, nil
}

type realSchedulerPort struct {
	sched *scheduler.RunScheduler
}

func (p *realSchedulerPort) SubmitMessage(ctx context.Context, req ports.RunSubmissionRequest) (ports.RunSubmissionResult, error) {
	res, err := p.sched.SubmitMessage(ctx, req.SessionID, scheduler.RunInputItem{
		InputID:    req.InputID,
		Text:       req.Text,
		SourceKind: req.SourceKind,
	}, scheduler.DeliveryMode(req.DeliveryMode), req.TriggerKind, req.DispatchID)
	if err != nil {
		return ports.RunSubmissionResult{}, err
	}
	return ports.RunSubmissionResult{
		RunID:       res.RunID,
		QueueItemID: res.QueueItemID,
		Disposition: string(res.Disposition),
	}, nil
}

func (p *realSchedulerPort) IsRunActive(runID string) bool {
	return p.sched.RunDoneChannel(runID) != nil
}

func (p *realSchedulerPort) ActiveRunID(sessionID string) string {
	if id := p.sched.ActiveRunID(sessionID); id != nil {
		return *id
	}
	return ""
}

func (p *realSchedulerPort) RunDoneChannel(runID string) <-chan struct{} {
	return p.sched.RunDoneChannel(runID)
}

func (p *realSchedulerPort) ReleaseLLMSlot(context.Context, string, string, string, string) error {
	return nil
}

func (p *realSchedulerPort) ReacquireLLMSlot(context.Context, string, string, int) error {
	return nil
}

func seedDeliveryActor(t *testing.T, db *dal.DBPair, name string) (botID, sessID string) {
	t.Helper()
	ctx := context.Background()
	var err error
	botID, err = constants.NewPrefixedID(constants.PrefixBot)
	if err != nil {
		t.Fatalf("NewPrefixedID bot: %v", err)
	}
	sessID, err = constants.NewPrefixedID(constants.PrefixSession)
	if err != nil {
		t.Fatalf("NewPrefixedID session: %v", err)
	}
	now := db.NowISO()
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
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
	}); err != nil {
		t.Fatalf("seedDeliveryActor(%s): %v", name, err)
	}
	return botID, sessID
}

func TestBusyHandoffDedicatedSessionAndExplicitSessionPriorityDrain(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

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
	coord := sessjournal.NewCoordinator(db, store)
	runner := &testBusyRunner{startedCh: make(chan startedRunEvent, 16)}
	gate := scheduler.NewConcurrencyGate(nil, nil)
	sched := scheduler.NewRunScheduler(scheduler.RunSchedulerOptions{
		DB:      db,
		Journal: coord,
		Runner:  runner,
		Bus:     bus,
		Gate:    gate,
	})

	leadBot, leadSess := seedDeliveryActor(t, db, "LeadBusy")
	_, workerSess := seedDeliveryActor(t, db, "WorkerBusy")

	mailSvc, err := NewMailboxService(
		db,
		WithMailboxScheduler(&realSchedulerPort{sched: sched}),
		WithMailboxCoalesceWindow(0),
	)
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	defer mailSvc.Close()

	// 1. Put worker's home session into a long-running busy turn.
	seedTask, err := mailSvc.Send(ctx, MailSendInput{
		FromBotID:     leadBot,
		FromSessionID: leadSess,
		To:            "WorkerBusy",
		Kind:          BotMessageKindTask,
		Body:          "Long-running task #1",
		WakeTarget:    true,
	})
	if err != nil || seedTask.ResolvedToSessionID == nil {
		t.Fatalf("seed task send failed: (%+v, %v)", seedTask, err)
	}
	if seedTask.SwarmCreated || seedTask.Message.SwarmID != nil {
		t.Fatalf("pure P2P mail must not mint swarm_id: %+v", seedTask)
	}
	busySessionID := *seedTask.ResolvedToSessionID
	if busySessionID != workerSess {
		t.Fatalf("expected default --to bot:<name> to route to home session %s, got %s", workerSess, busySessionID)
	}
	busyRun := <-runner.startedCh
	if busyRun.req.SessionID != busySessionID {
		t.Fatalf("expected initial task run on %s, got %s", busySessionID, busyRun.req.SessionID)
	}

	// 2. Sending kind=handoff with --new-session MUST spin up a fresh session and
	//    start running IMMEDIATELY while busyRun on worker home is still blocked.
	handoffRes, err := mailSvc.Send(ctx, MailSendInput{
		FromBotID:     leadBot,
		FromSessionID: leadSess,
		To:            "WorkerBusy",
		NewSession:    true,
		Kind:          BotMessageKindHandoff,
		Body:          "Urgent independent handoff",
		WakeTarget:    true,
	})
	if err != nil {
		t.Fatalf("Send handoff --new-session: %v", err)
	}
	if !handoffRes.CreatedSession || handoffRes.ResolvedToSessionID == nil {
		t.Fatalf("expected new session created for --new-session handoff, got %+v", handoffRes)
	}
	if *handoffRes.ResolvedToSessionID == busySessionID || *handoffRes.ResolvedToSessionID == workerSess {
		t.Fatalf("handoff reused busy/home session %s instead of creating new session", *handoffRes.ResolvedToSessionID)
	}
	if handoffRes.DeliveryDisposition == nil || *handoffRes.DeliveryDisposition != "started" {
		t.Fatalf("expected immediate started disposition for dedicated handoff, got %v", handoffRes.DeliveryDisposition)
	}
	select {
	case hRun := <-runner.startedCh:
		if hRun.req.SessionID != *handoffRes.ResolvedToSessionID {
			t.Fatalf("handoff run started on %s, want %s", hRun.req.SessionID, *handoffRes.ResolvedToSessionID)
		}
		hRun.handle.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for dedicated handoff session to start while peer had busy session")
	}

	// 3. Queue a lower-priority background automation turn on busySessionID, then send an
	//    explicit-session handoff to busySessionID. The mailbox_wake must enqueue at
	//    PriorityDelegation (80) and drain FIRST ahead of the background item as soon as
	//    busyRun finishes.
	if _, qErr := sched.SubmitMessage(ctx, busySessionID, scheduler.RunInputItem{
		InputID:    "auto_low_prio_1",
		Text:       "Low priority background automation",
		SourceKind: "automation",
	}, scheduler.DeliveryQueue, "automation", nil); qErr != nil {
		t.Fatalf("enqueue background automation item: %v", qErr)
	}

	pinnedRes, err := mailSvc.Send(ctx, MailSendInput{
		FromBotID:     leadBot,
		FromSessionID: leadSess,
		To:            busySessionID,
		Kind:          BotMessageKindHandoff,
		Body:          "Pinned follow-up onto busy session",
		WakeTarget:    true,
	})
	if err != nil {
		t.Fatalf("Send handoff to explicit busy session: %v", err)
	}
	if pinnedRes.CreatedSession || pinnedRes.ResolvedToSessionID == nil || *pinnedRes.ResolvedToSessionID != busySessionID {
		t.Fatalf("expected explicit session handoff to target %s without creation, got %+v", busySessionID, pinnedRes)
	}
	if pinnedRes.DeliveryDisposition == nil || *pinnedRes.DeliveryDisposition != "queued" {
		t.Fatalf("expected queued disposition for busy explicit session, got %v", pinnedRes.DeliveryDisposition)
	}

	// Finish busyRun -> PriorityDelegation mailbox_wake must drain immediately before the automation item!
	busyRun.handle.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted}

	select {
	case nextRun := <-runner.startedCh:
		if nextRun.req.SessionID != busySessionID {
			t.Fatalf("drained run on %s, want %s", nextRun.req.SessionID, busySessionID)
		}
		if len(nextRun.req.Inputs) == 0 || !strings.Contains(nextRun.req.Inputs[0].Text, "Pinned follow-up onto busy session") {
			t.Fatalf("expected drained run to carry pinned handoff wake, got inputs=%+v", nextRun.req.Inputs)
		}
		runRow, rErr := db.ReaderQuery.Run.WithContext(ctx).Where(db.ReaderQuery.Run.ID.Eq(nextRun.req.RunID)).First()
		if rErr != nil {
			t.Fatalf("load drained run %s: %v", nextRun.req.RunID, rErr)
		}
		if runRow.TriggerKind != "mailbox_wake" || runRow.Priority != scheduler.PriorityDelegation {
			t.Fatalf("expected mailbox_wake with PriorityDelegation (%d), got trigger=%q priority=%d",
				scheduler.PriorityDelegation, runRow.TriggerKind, runRow.Priority)
		}
		nextRun.handle.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for queued PriorityDelegation mailbox_wake to drain after busy run ended")
	}

	// Drain the remaining background automation item cleanly before closing DB.
	select {
	case bgRun := <-runner.startedCh:
		bgRun.handle.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for remaining background automation item to drain")
	}
	if err := sched.WaitActiveRun(ctx, busySessionID); err != nil {
		t.Fatalf("WaitActiveRun: %v", err)
	}
}

type earlyExitStubScheduler struct {
	db        *dal.DBPair
	botID     string
	wokeRun   string
	startedCh chan struct{}
	releaseCh chan struct{}
	doneCh    chan struct{}
}

func (s *earlyExitStubScheduler) SubmitMessage(ctx context.Context, req ports.RunSubmissionRequest) (ports.RunSubmissionResult, error) {
	now := s.db.NowISO()
	runID := s.wokeRun
	_ = s.db.WriterQuery.Run.WithContext(ctx).Create(&model.Run{
		ID:          runID,
		SessionID:   req.SessionID,
		BotID:       s.botID,
		HarnessID:   "native",
		Status:      "running",
		TriggerKind: req.TriggerKind,
		Priority:    80,
		CreatedAt:   now,
		StartedAt:   &now,
	})
	bgCtx := context.WithoutCancel(ctx)
	go func(asyncCtx context.Context) {
		if s.startedCh != nil {
			close(s.startedCh)
		}
		if s.releaseCh != nil {
			<-s.releaseCh
		}
		end := s.db.NowISO()
		_, _ = s.db.WriterQuery.Run.WithContext(asyncCtx).
			Where(s.db.WriterQuery.Run.ID.Eq(runID)).
			UpdateSimple(
				s.db.WriterQuery.Run.Status.Value("completed"),
				s.db.WriterQuery.Run.EndedAt.Value(end),
			)
		_, _ = s.db.WriterQuery.Session.WithContext(asyncCtx).
			Where(s.db.WriterQuery.Session.ID.Eq(req.SessionID)).
			Update(s.db.WriterQuery.Session.LastMessagePreview, "Checked migrations, looks good")
		close(s.doneCh)
	}(bgCtx)
	return ports.RunSubmissionResult{RunID: &runID, Disposition: "started"}, nil
}

func (s *earlyExitStubScheduler) IsRunActive(runID string) bool {
	if runID != s.wokeRun {
		return false
	}
	select {
	case <-s.doneCh:
		return false
	default:
		return true
	}
}

func (s *earlyExitStubScheduler) ActiveRunID(string) string { return "" }

func (s *earlyExitStubScheduler) RunDoneChannel(runID string) <-chan struct{} {
	if runID == s.wokeRun {
		return s.doneCh
	}
	return nil
}

func (s *earlyExitStubScheduler) ReleaseLLMSlot(context.Context, string, string, string, string) error {
	return nil
}

func (s *earlyExitStubScheduler) ReacquireLLMSlot(context.Context, string, string, int) error {
	return nil
}

// TestAskWaitInstantEarlyExitWhenTargetRunEndsWithoutReply verifies that
// `mail ask --wait` monitors RunDoneChannel and exits immediately instead of
// blocking for the full 180s timeout when the woken peer run finishes without
// calling `ello mail reply`.
func TestAskWaitInstantEarlyExitWhenTargetRunEndsWithoutReply(t *testing.T) {
	t.Parallel()
	db, err := dal.Open(context.Background(), dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	aliceBot, aliceSess := seedDeliveryActor(t, db, "AliceAskHint")
	bobBot, bobSess := seedDeliveryActor(t, db, "BobAskHint")

	synctest.Test(t, func(t *testing.T) {
		sched := &earlyExitStubScheduler{
			db:        db,
			botID:     bobBot,
			wokeRun:   "run_bob_noreply_1",
			startedCh: make(chan struct{}),
			releaseCh: make(chan struct{}),
			doneCh:    make(chan struct{}),
		}
		svc, svcErr := NewMailboxService(db, WithMailboxScheduler(sched), WithMailboxCoalesceWindow(0))
		if svcErr != nil {
			t.Fatalf("NewMailboxService: %v", svcErr)
		}
		defer svc.Close()

		type askResult struct {
			res *MailAskResult
			err error
		}
		askDone := make(chan askResult, 1)
		start := time.Now()
		go func() {
			r, aErr := svc.Ask(context.Background(), MailAskInput{
				FromBotID:     aliceBot,
				FromSessionID: aliceSess,
				To:            bobSess,
				Question:      "Please verify migrations",
				Wait:          true,
				Timeout:       180 * time.Second,
			})
			askDone <- askResult{res: r, err: aErr}
		}()

		<-sched.startedCh
		synctest.Wait()
		close(sched.releaseCh)

		got := <-askDone
		elapsed := time.Since(start)
		if got.err != nil {
			t.Fatalf("Ask: %v", got.err)
		}
		res := got.res
		if elapsed >= time.Second {
			t.Fatalf("expected instant early exit instead of waiting 180s, elapsed=%v", elapsed)
		}
		if res.Status != MailAskTargetExitedWithoutReply || res.WakeMode != MailWakeHot {
			t.Fatalf("expected target_exited_without_reply/hot, got status=%s wake_mode=%s", res.Status, res.WakeMode)
		}
		if res.TargetRunStatus == nil || *res.TargetRunStatus != "completed" {
			t.Fatalf("expected target_run_status=completed, got %v", res.TargetRunStatus)
		}
		if res.TargetLastSummary == nil || !strings.Contains(*res.TargetLastSummary, "Checked migrations") {
			t.Fatalf("expected target_last_summary from peer session, got %v", res.TargetLastSummary)
		}
		if res.UsageHint == nil ||
			!strings.Contains(*res.UsageHint, "run_bob_noreply_1") ||
			!strings.Contains(*res.UsageHint, "ello mail reply --to-msg "+res.Message.ID) {
			t.Fatalf("expected early-exit usage_hint naming finished run and ello mail reply, got %v", res.UsageHint)
		}
	})
}

func TestMailSendInvalidKindReturnsAllFiveKindsHint(t *testing.T) {
	t.Parallel()
	db, err := dal.Open(context.Background(), dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	aliceBot, aliceSess := seedDeliveryActor(t, db, "AliceKind")
	svc, err := NewMailboxService(db)
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	defer svc.Close()

	_, sendErr := svc.Send(context.Background(), MailSendInput{
		FromBotID:     aliceBot,
		FromSessionID: aliceSess,
		To:            "AliceKind",
		Kind:          BotMessageKind("invalid_kind"),
		Body:          "hello",
	})
	if !errors.Is(sendErr, errno.ValidationError) {
		t.Fatalf("expected ValidationError, got %v", sendErr)
	}
	var eno errno.ErrNo
	if !errors.As(sendErr, &eno) {
		t.Fatalf("expected errno.ErrNo, got %T", sendErr)
	}
	const wantKinds = "status|broadcast|handoff|task|question"
	if !strings.Contains(eno.Message, wantKinds) || !strings.Contains(eno.Details["usage_hint"], wantKinds) {
		t.Fatalf("expected message & usage_hint to list %q, got msg=%q details=%+v", wantKinds, eno.Message, eno.Details)
	}
}

// TestPureP2PMailRoutingStatusRedirectAndEventWaitResolution verifies:
//  1. Sending pure P2P mail never mints swarm_id or pollutes FindSwarmIDForSession.
//  2. `--kind status --new-session` is rejected (422).
//  3. `--kind status --item <id>` redirects into a WorkItem comment returning
//     {recorded: true, delivered: false} without waking the target Bot.
//  4. `--kind status` is rejected with 409 + usage_hint when the target Bot has
//     an unanswered question/handoff awaiting a reply from the sender.
//  5. `mail reply` atomically resolves matching `mail_reply` event_waits inside
//     the same WriteTx so deadline alarms are voided.
func TestPureP2PMailRoutingStatusRedirectAndEventWaitResolution(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	leadBot, leadSess := seedDeliveryActor(t, db, "LeadP2P")
	workerBot, workerSess := seedDeliveryActor(t, db, "WorkerP2P")
	now := db.NowISO()
	itemID := constants.MustNewPrefixedID(constants.PrefixWorkItem)
	if err := db.WriterQuery.WorkItem.WithContext(ctx).Create(&model.WorkItem{
		ID: itemID, Depth: 1, OwnerBotID: leadBot, Title: "P2P Status Target",
		Status: "in_progress", Priority: "p2", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed work item: %v", err)
	}

	ewSvc, err := eventwait.NewService(db)
	if err != nil {
		t.Fatalf("eventwait.NewService: %v", err)
	}
	svc, err := NewMailboxService(db, WithMailboxCoalesceWindow(0), WithMailboxEventWaits(ewSvc))
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	defer svc.Close()

	// 1. Reject --kind status --new-session.
	if _, err := svc.Send(ctx, MailSendInput{
		FromBotID:     workerBot,
		FromSessionID: workerSess,
		To:            "LeadP2P",
		Kind:          BotMessageKindStatus,
		NewSession:    true,
		Body:          "invalid combo",
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for --kind status --new-session, got %v", err)
	}

	// 2a. --kind status --item <id> from an unauthorized Bot without write share MUST return 403 WORK_ITEM_SCOPE_FORBIDDEN.
	if _, err := svc.Send(ctx, MailSendInput{
		FromBotID:     workerBot,
		FromSessionID: workerSess,
		To:            "LeadP2P",
		ItemID:        &itemID,
		Kind:          BotMessageKindStatus,
		Body:          "Unauthorized status write",
		WakeTarget:    true,
	}); !errors.Is(err, errno.WorkItemScopeForbidden) {
		t.Fatalf("expected WorkItemScopeForbidden for unauthorized status --item write, got %v", err)
	}

	// Grant workerBot explicit write share on Lead's WorkItem so status comment succeeds.
	if err := db.WriterQuery.WorkItemShare.WithContext(ctx).Create(&model.WorkItemShare{
		ItemID:      itemID,
		BotID:       workerBot,
		AccessLevel: "write",
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("grant write share: %v", err)
	}

	// 2b. --kind status --item <id> from authorized collaborator records comment on WorkItem with delivered=false.
	stRes, err := svc.Send(ctx, MailSendInput{
		FromBotID:     workerBot,
		FromSessionID: workerSess,
		To:            "LeadP2P",
		ItemID:        &itemID,
		Kind:          BotMessageKindStatus,
		Body:          "Benchmark completed in 14ms",
		WakeTarget:    true,
	})
	if err != nil {
		t.Fatalf("Send status --item: %v", err)
	}
	if !stRes.Recorded || stRes.Delivered || stRes.CommentID == nil || stRes.WorkItemID == nil || *stRes.WorkItemID != itemID {
		t.Fatalf("expected recorded=true delivered=false comment on WorkItem, got %+v", stRes)
	}

	// 3. Lead asks Worker (pure P2P -> swarm_id=nil, FindSwarmIDForSession stays "").
	askRes, err := svc.Ask(ctx, MailAskInput{
		FromBotID:     leadBot,
		FromSessionID: leadSess,
		To:            "WorkerP2P",
		Question:      "What is the p99 latency?",
		Wait:          false,
	})
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if askRes.Message.SwarmID != nil {
		t.Fatalf("expected nil swarm_id on pure P2P ask, got %v", *askRes.Message.SwarmID)
	}
	if boundSwarm, err := routing.FindSwarmIDForSession(ctx, db, leadSess); err != nil || boundSwarm != "" {
		t.Fatalf("pure P2P mail must not pollute FindSwarmIDForSession: swarm=%q err=%v", boundSwarm, err)
	}

	// Arm an event_wait for this mail_reply.
	armedWait, err := ewSvc.Create(ctx, eventwait.CreateInput{
		TargetBotID:     leadBot,
		TargetSessionID: leadSess,
		WaitKind:        eventwait.WaitKindMailReply,
		MatchRefID:      askRes.Message.ID,
		Timeout:         10 * time.Minute,
	})
	if err != nil || armedWait.State != eventwait.WaitStateActive {
		t.Fatalf("arm mail_reply event_wait: %+v err=%v", armedWait, err)
	}

	// 4. While Lead's question is unanswered, Worker sending --kind status to Lead MUST be rejected with usage_hint.
	_, blockedErr := svc.Send(ctx, MailSendInput{
		FromBotID:     workerBot,
		FromSessionID: workerSess,
		To:            "LeadP2P",
		ItemID:        &itemID,
		Kind:          BotMessageKindStatus,
		Body:          "Still checking",
	})
	if !errors.Is(blockedErr, errno.Conflict) {
		t.Fatalf("expected Conflict when replying to open question with --kind status, got %v", blockedErr)
	}
	var eno errno.ErrNo
	if !errors.As(blockedErr, &eno) || !strings.Contains(eno.Details["usage_hint"], "ello mail reply --to-msg "+askRes.Message.ID) {
		t.Fatalf("expected usage_hint directing to ello mail reply, got %+v", eno.Details)
	}

	// 5. Worker replies properly -> atomically resolves armed mail_reply event_wait!
	if _, err := svc.Reply(ctx, MailReplyInput{
		FromBotID:     workerBot,
		FromSessionID: workerSess,
		ReplyToMsgID:  askRes.Message.ID,
		Body:          "p99 latency is 14ms",
	}); err != nil {
		t.Fatalf("Reply: %v", err)
	}
	stResolved := eventwait.WaitStateResolvedByEvent
	waits, err := ewSvc.List(ctx, eventwait.ListInput{State: &stResolved, MatchRefID: &askRes.Message.ID})
	if err != nil || len(waits) != 1 || waits[0].ID != armedWait.ID {
		t.Fatalf("expected mail_reply event_wait atomically resolved by Reply, got %+v err=%v", waits, err)
	}
}

func TestAskQueuedBehindBusyRunDoesNotBlameOldRunWhenWokenRunStillRunning(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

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
	coord := sessjournal.NewCoordinator(db, store)
	runner := &testBusyRunner{startedCh: make(chan startedRunEvent, 16)}
	gate := scheduler.NewConcurrencyGate(nil, nil)
	sched := scheduler.NewRunScheduler(scheduler.RunSchedulerOptions{
		DB:      db,
		Journal: coord,
		Runner:  runner,
		Bus:     bus,
		Gate:    gate,
	})

	aliceBot, aliceSess := seedDeliveryActor(t, db, "AliceQueuedAsk")
	_, bobSess := seedDeliveryActor(t, db, "BobQueuedAsk")

	mailSvc, err := NewMailboxService(
		db,
		WithMailboxScheduler(&realSchedulerPort{sched: sched}),
		WithMailboxCoalesceWindow(0),
	)
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	defer mailSvc.Close()

	// 1. Put Bob's session into an unrelated pre-existing busy run (oldRun).
	if _, err := sched.SubmitMessage(ctx, bobSess, scheduler.RunInputItem{
		InputID: "old_busy_turn",
		Text:    "Unrelated prior work",
	}, scheduler.DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("start old busy run: %v", err)
	}
	oldRun := <-runner.startedCh

	// 2. Alice asks Bob with Wait=true; Bob is busy so the wake is queued (DispositionQueued).
	type askOutcome struct {
		res *MailAskResult
		err error
	}
	askCh := make(chan askOutcome, 1)
	go func() {
		res, aErr := mailSvc.Ask(ctx, MailAskInput{
			FromBotID:     aliceBot,
			FromSessionID: aliceSess,
			To:            bobSess,
			Question:      "Check queued wakeup run attribution",
			Wait:          true,
			Timeout:       600 * time.Millisecond,
		})
		askCh <- askOutcome{res: res, err: aErr}
	}()

	// Wait until the mailbox_wake queue item is persisted on bobSess, then complete oldRun.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		qItems, qErr := sched.ListQueue(ctx, bobSess)
		if qErr == nil && len(qItems) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	oldRun.handle.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted}

	// 3. Bob drains the queued Ask wakeup and starts wokenRun; hold wokenRun active
	//    until Alice's Ask times out.
	var wokenRun startedRunEvent
	select {
	case wokenRun = <-runner.startedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for queued Ask wakeup run to start")
	}

	out := <-askCh
	if out.err != nil {
		t.Fatalf("Ask returned error: %v", out.err)
	}
	if out.res.Status != MailAskTimeout || out.res.WakeMode != MailWakeHot {
		t.Fatalf("expected timeout/hot, got status=%s wake_mode=%s", out.res.Status, out.res.WakeMode)
	}
	if out.res.TargetState == nil || *out.res.TargetState != "running" {
		t.Fatalf("expected target_state=running while wokenRun is active, got %v", out.res.TargetState)
	}
	if out.res.TargetActiveRunID == nil || *out.res.TargetActiveRunID != wokenRun.req.RunID {
		t.Fatalf("expected target_active_run_id=%s, got %v", wokenRun.req.RunID, out.res.TargetActiveRunID)
	}
	// CRITICAL: Must NOT falsely report that oldRun finished without calling ello mail reply!
	if out.res.UsageHint != nil && strings.Contains(*out.res.UsageHint, oldRun.req.RunID) {
		t.Fatalf("Ask timeout falsely blamed unrelated prior run %s while woken run %s is still running: %q",
			oldRun.req.RunID, wokenRun.req.RunID, *out.res.UsageHint)
	}
	if out.res.UsageHint != nil && strings.Contains(*out.res.UsageHint, "finished its woken run") {
		t.Fatalf("Ask timeout falsely claimed woken run finished while still running: %q", *out.res.UsageHint)
	}

	// Release wokenRun cleanly so DB closes with zero active goroutines.
	wokenRun.handle.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted}
	if err := sched.WaitActiveRun(ctx, bobSess); err != nil {
		t.Fatalf("WaitActiveRun: %v", err)
	}
}

func TestMailSendStatusAllowedWhenIncomingQuestionExpired(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	aliceBot, aliceSess := seedDeliveryActor(t, db, "AliceExpMail")
	bobBot, bobSess := seedDeliveryActor(t, db, "BobExpMail")
	svc, err := NewMailboxService(db)
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	defer svc.Close()

	now := db.Now()
	nowISO := dal.FormatISO(now)
	pastISO := dal.FormatISO(now.Add(-5 * time.Minute))

	// Seed one incoming question with status='expired' and another with past expires_at.
	for _, row := range []*model.BotMessage{
		{
			ID:           "bmsg_expired_status_1",
			FromBotID:    aliceBot,
			ToBotID:      bobBot,
			Kind:         string(BotMessageKindQuestion),
			PayloadJSON:  `{"body":"old expired status question"}`,
			Status:       string(BotMessageStatusExpired),
			AwaitsAnswer: 1,
			CreatedAt:    pastISO,
		},
		{
			ID:           "bmsg_expired_time_2",
			FromBotID:    aliceBot,
			ToBotID:      bobBot,
			Kind:         string(BotMessageKindQuestion),
			PayloadJSON:  `{"body":"old past expires_at question"}`,
			Status:       string(BotMessageStatusDelivered),
			AwaitsAnswer: 1,
			ExpiresAt:    &pastISO,
			CreatedAt:    nowISO,
		},
	} {
		if err := db.WriterQuery.BotMessage.WithContext(ctx).Create(row); err != nil {
			t.Fatalf("seed expired question %s: %v", row.ID, err)
		}
	}

	// Bob sending --kind status to Alice must NOT be blocked by expired requests.
	res, err := svc.Send(ctx, MailSendInput{
		FromBotID:     bobBot,
		FromSessionID: bobSess,
		To:            aliceSess,
		Kind:          BotMessageKindStatus,
		Body:          "Progress update after expired questions",
	})
	if err != nil {
		t.Fatalf("expected status mail to succeed when incoming questions are expired, got %v", err)
	}
	if res == nil || res.Delivered {
		t.Fatalf("expected non-waking status send result, got %+v", res)
	}

	// Contrast: an active unexpired incoming question MUST still block --kind status with Conflict.
	futureISO := dal.FormatISO(now.Add(10 * time.Minute))
	if err := db.WriterQuery.BotMessage.WithContext(ctx).Create(&model.BotMessage{
		ID:           "bmsg_active_unexpired_3",
		FromBotID:    aliceBot,
		ToBotID:      bobBot,
		Kind:         string(BotMessageKindQuestion),
		PayloadJSON:  `{"body":"active question"}`,
		Status:       string(BotMessageStatusDelivered),
		AwaitsAnswer: 1,
		ExpiresAt:    &futureISO,
		CreatedAt:    nowISO,
	}); err != nil {
		t.Fatalf("seed active question: %v", err)
	}
	if _, err := svc.Send(ctx, MailSendInput{
		FromBotID:     bobBot,
		FromSessionID: bobSess,
		To:            aliceSess,
		Kind:          BotMessageKindStatus,
		Body:          "Should be blocked by active question",
	}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected Conflict when active unexpired question exists, got %v", err)
	}
}
