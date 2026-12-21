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
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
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
				SwarmID:       "swm_1",
				FromBotID:     "bot_sender",
				FromSessionID: strPtr("sess_origin_1"),
				Kind:          "task",
				PayloadJSON:   `{"body":"hello"}`,
			},
			want: "[mail:task] from=bot_sender msg_id=bmsg_1 swarm_id=swm_1 from_session_id=sess_origin_1\n{\"body\":\"hello\"}",
		},
		{
			name: "trims surrounding whitespace on from_session_id",
			row: &model.BotMessage{
				ID:            "bmsg_2",
				SwarmID:       "swm_1",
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
				SwarmID:       "swm_1",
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
				SwarmID:       "swm_1",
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
		SwarmID:       "swm_1",
		FromBotID:     "bot_1",
		FromSessionID: strPtr("sess_1"),
		Kind:          "reply",
		PayloadJSON:   `{"body":"first"}`,
	}
	m2 := &model.BotMessage{
		ID:            "bmsg_2",
		SwarmID:       "swm_1",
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

func (p *realSchedulerPort) IsRunActive(runID string) bool { return false }
func (p *realSchedulerPort) ActiveRunID(sessionID string) string {
	if id := p.sched.ActiveRunID(sessionID); id != nil {
		return *id
	}
	return ""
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

	// 1. Put worker's initial swarm delegation session into a long-running busy turn.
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
	busySessionID := *seedTask.ResolvedToSessionID
	busyRun := <-runner.startedCh
	if busyRun.req.SessionID != busySessionID {
		t.Fatalf("expected initial task run on %s, got %s", busySessionID, busyRun.req.SessionID)
	}

	// 2. Sending kind=handoff by Bot name (without pinning to_session_id) MUST spin up a
	//    dedicated delegation session and start running IMMEDIATELY while busyRun is still blocked.
	handoffRes, err := mailSvc.Send(ctx, MailSendInput{
		FromBotID:     leadBot,
		FromSessionID: leadSess,
		To:            "WorkerBusy",
		Kind:          BotMessageKindHandoff,
		Body:          "Urgent independent handoff",
		WakeTarget:    true,
	})
	if err != nil {
		t.Fatalf("Send handoff by bot name: %v", err)
	}
	if !handoffRes.CreatedSession || handoffRes.ResolvedToSessionID == nil {
		t.Fatalf("expected dedicated delegation session created for handoff, got %+v", handoffRes)
	}
	if *handoffRes.ResolvedToSessionID == busySessionID || *handoffRes.ResolvedToSessionID == workerSess {
		t.Fatalf("handoff reused busy/home session %s instead of creating dedicated session", *handoffRes.ResolvedToSessionID)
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

	// 3. Queue a lower-priority background workflow turn on busySessionID, then send an
	//    explicit-session handoff to busySessionID. The mailbox_wake must enqueue at
	//    PriorityDelegation (80) and drain FIRST ahead of the background item as soon as
	//    busyRun finishes.
	if _, qErr := sched.SubmitMessage(ctx, busySessionID, scheduler.RunInputItem{
		InputID:    "wf_low_prio_1",
		Text:       "Low priority background workflow",
		SourceKind: "workflow",
	}, scheduler.DeliveryQueue, "workflow", nil); qErr != nil {
		t.Fatalf("enqueue background workflow item: %v", qErr)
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

	// Finish busyRun -> PriorityDelegation mailbox_wake must drain immediately before the workflow item!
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

	// Drain the remaining background workflow item cleanly before closing DB.
	select {
	case bgRun := <-runner.startedCh:
		bgRun.handle.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for remaining background workflow item to drain")
	}
	if err := sched.WaitActiveRun(ctx, busySessionID); err != nil {
		t.Fatalf("WaitActiveRun: %v", err)
	}
}

type finishedRunStubScheduler struct {
	db      *dal.DBPair
	botID   string
	wokeRun string
}

func (s *finishedRunStubScheduler) SubmitMessage(ctx context.Context, req ports.RunSubmissionRequest) (ports.RunSubmissionResult, error) {
	now := s.db.NowISO()
	runID := s.wokeRun
	_ = s.db.WriterQuery.Run.WithContext(ctx).Create(&model.Run{
		ID:          runID,
		SessionID:   req.SessionID,
		BotID:       s.botID,
		HarnessID:   "native",
		Status:      "completed",
		TriggerKind: req.TriggerKind,
		Priority:    80,
		CreatedAt:   now,
		StartedAt:   &now,
		EndedAt:     &now,
	})
	return ports.RunSubmissionResult{RunID: &runID, Disposition: "started"}, nil
}

func (s *finishedRunStubScheduler) IsRunActive(string) bool { return false }

func (s *finishedRunStubScheduler) ActiveRunID(string) string { return "" }

func (s *finishedRunStubScheduler) ReleaseLLMSlot(context.Context, string, string, string, string) error {
	return nil
}

func (s *finishedRunStubScheduler) ReacquireLLMSlot(context.Context, string, string, int) error {
	return nil
}

func TestAskTimeoutReportsHotWakeModeAndNoReplyHint(t *testing.T) {
	t.Parallel()
	db, err := dal.Open(context.Background(), dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	aliceBot, aliceSess := seedDeliveryActor(t, db, "AliceAskHint")
	bobBot, bobSess := seedDeliveryActor(t, db, "BobAskHint")

	synctest.Test(t, func(t *testing.T) {
		sched := &finishedRunStubScheduler{db: db, botID: bobBot, wokeRun: "run_bob_noreply_1"}
		svc, svcErr := NewMailboxService(db, WithMailboxScheduler(sched), WithMailboxCoalesceWindow(0))
		if svcErr != nil {
			t.Fatalf("NewMailboxService: %v", svcErr)
		}
		defer svc.Close()

		res, askErr := svc.Ask(context.Background(), MailAskInput{
			FromBotID:     aliceBot,
			FromSessionID: aliceSess,
			To:            bobSess,
			Question:      "Please verify migrations",
			Wait:          true,
			Timeout:       3 * time.Second,
		})
		if askErr != nil {
			t.Fatalf("Ask: %v", askErr)
		}
		if res.Status != MailAskTimeout || res.WakeMode != MailWakeHot {
			t.Fatalf("expected timeout/hot, got status=%s wake_mode=%s", res.Status, res.WakeMode)
		}
		if res.UsageHint == nil ||
			!strings.Contains(*res.UsageHint, "run_bob_noreply_1") ||
			!strings.Contains(*res.UsageHint, "ello mail reply --to-msg "+res.Message.ID) {
			t.Fatalf("expected timeout usage_hint naming finished run and ello mail reply, got %v", res.UsageHint)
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
