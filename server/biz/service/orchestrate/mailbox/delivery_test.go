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

func TestDedicatedHandoffAndTaskDedupeBeforeSessionAllocation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	leadBot, leadSess := seedDeliveryActor(t, db, "LeadDedupe")
	workerBot, _ := seedDeliveryActor(t, db, "WorkerDedupe")
	svc, err := NewMailboxService(db, WithMailboxCoalesceWindow(0))
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	defer svc.Close()

	callerRunID := "run_same_turn_handoff_1"
	first, err := svc.Send(ctx, MailSendInput{
		FromBotID:     leadBot,
		FromSessionID: leadSess,
		CallerRunID:   &callerRunID,
		To:            "WorkerDedupe",
		Kind:          BotMessageKindHandoff,
		Body:          "Identical handoff retry in same turn",
		WakeTarget:    false,
	})
	if err != nil {
		t.Fatalf("Send handoff #1: %v", err)
	}
	if !first.CreatedSession || first.ResolvedToSessionID == nil || *first.ResolvedToSessionID == "" {
		t.Fatalf("expected first handoff to create dedicated session, got %+v", first)
	}

	// Retry with identical payload & same CallerRunID (even with @-prefixed case variant):
	// MUST deduplicate BEFORE router.Resolve so zero orphan delegation sessions are created.
	second, err := svc.Send(ctx, MailSendInput{
		FromBotID:     leadBot,
		FromSessionID: leadSess,
		CallerRunID:   &callerRunID,
		To:            "@workerdedupe",
		Kind:          BotMessageKindHandoff,
		Body:          "Identical handoff retry in same turn",
		WakeTarget:    false,
	})
	if err != nil {
		t.Fatalf("Send handoff #2: %v", err)
	}
	if second.DeliveryDisposition == nil || *second.DeliveryDisposition != "deduplicated" {
		t.Fatalf("expected deduplicated disposition on retry, got %+v", second)
	}
	if second.Message.ID != first.Message.ID {
		t.Fatalf("expected deduplicated message ID %s, got %s", first.Message.ID, second.Message.ID)
	}
	if second.CreatedSession {
		t.Fatalf("deduplicated retry must NOT allocate a new delegation session: %+v", second)
	}
	if second.ResolvedToSessionID == nil || *second.ResolvedToSessionID != *first.ResolvedToSessionID {
		t.Fatalf("expected deduplicated ResolvedToSessionID %s, got %v", *first.ResolvedToSessionID, second.ResolvedToSessionID)
	}

	// Verify SQLite has exactly 1 delegation session for WorkerDedupe (zero orphan leak).
	var delegationCount int64
	if err := db.ReaderDB.WithContext(ctx).
		Model(&model.Session{}).
		Where("bot_id = ? AND session_kind = ?", workerBot, "delegation").
		Count(&delegationCount).Error; err != nil {
		t.Fatalf("count delegation sessions: %v", err)
	}
	if delegationCount != 1 {
		t.Fatalf("expected exactly 1 delegation session for WorkerDedupe (no orphan leak), got %d", delegationCount)
	}

	// Same check for kind=task: retry deduplicates without leaking a second task session.
	task1, err := svc.Send(ctx, MailSendInput{
		FromBotID:     leadBot,
		FromSessionID: leadSess,
		CallerRunID:   &callerRunID,
		To:            "WorkerDedupe",
		Kind:          BotMessageKindTask,
		Body:          "Identical task retry in same turn",
		WakeTarget:    false,
	})
	if err != nil {
		t.Fatalf("Send task #1: %v", err)
	}
	task2, err := svc.Send(ctx, MailSendInput{
		FromBotID:     leadBot,
		FromSessionID: leadSess,
		CallerRunID:   &callerRunID,
		To:            "WorkerDedupe",
		Kind:          BotMessageKindTask,
		Body:          "Identical task retry in same turn",
		WakeTarget:    false,
	})
	if err != nil {
		t.Fatalf("Send task #2: %v", err)
	}
	if task2.DeliveryDisposition == nil || *task2.DeliveryDisposition != "deduplicated" || task2.Message.ID != task1.Message.ID || task2.CreatedSession {
		t.Fatalf("expected task retry to deduplicate cleanly, got %+v (orig=%+v)", task2, task1)
	}
	if err := db.ReaderDB.WithContext(ctx).
		Model(&model.Session{}).
		Where("bot_id = ? AND session_kind = ?", workerBot, "delegation").
		Count(&delegationCount).Error; err != nil {
		t.Fatalf("count delegation sessions after task: %v", err)
	}
	if delegationCount != 2 {
		t.Fatalf("expected exactly 2 delegation sessions (1 handoff + 1 task), got %d", delegationCount)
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
	if out.res.UsageHint != nil && *out.res.UsageHint != "" {
		t.Fatalf("expected empty usage_hint while woken run is still actively running, got %q", *out.res.UsageHint)
	}

	// Release wokenRun cleanly so DB closes with zero active goroutines.
	wokenRun.handle.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted}
	if err := sched.WaitActiveRun(ctx, bobSess); err != nil {
		t.Fatalf("WaitActiveRun: %v", err)
	}
}
