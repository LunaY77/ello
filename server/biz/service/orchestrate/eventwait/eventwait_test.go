package eventwait_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/eventwait"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type recordingScheduler struct {
	mu      sync.Mutex
	submits []ports.RunSubmissionRequest
}

func (s *recordingScheduler) SubmitMessage(_ context.Context, req ports.RunSubmissionRequest) (ports.RunSubmissionResult, error) {
	s.mu.Lock()
	s.submits = append(s.submits, req)
	s.mu.Unlock()
	rid := "run_ewait_wake"
	return ports.RunSubmissionResult{RunID: &rid, Disposition: "started"}, nil
}

func (*recordingScheduler) IsRunActive(string) bool               { return false }
func (*recordingScheduler) ActiveRunID(string) string             { return "" }
func (*recordingScheduler) RunDoneChannel(string) <-chan struct{} { return nil }
func (*recordingScheduler) ReleaseLLMSlot(context.Context, string, string, string, string) error {
	return nil
}

func (*recordingScheduler) ReacquireLLMSlot(context.Context, string, string, int) error { return nil }

func (s *recordingScheduler) snapshot() []ports.RunSubmissionRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ports.RunSubmissionRequest, len(s.submits))
	copy(out, s.submits)
	return out
}

func seedBotAndSession(t *testing.T, db *dal.DBPair, botID, sessID string) {
	t.Helper()
	ctx := context.Background()
	now := db.NowISO()
	if err := db.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID:                    botID,
		Name:                  botID,
		NameKey:               strings.ToLower(botID),
		Role:                  "Coordinator",
		DefaultHarnessID:      "native",
		DefaultEffort:         "medium",
		DefaultPermissionMode: "accept_edits",
		ComputerTarget:        "local",
		WhoCanAsk:             "owner_only",
		Enabled:               1,
		Revision:              1,
		CreatedAt:             now,
		UpdatedAt:             now,
	}); err != nil {
		t.Fatalf("seed bot %s: %v", botID, err)
	}
	if err := db.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID:          sessID,
		SessionKind: "home",
		BotID:       botID,
		HarnessID:   "native",
		Title:       botID + " Home",
		Revision:    1,
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		t.Fatalf("seed session %s: %v", sessID, err)
	}
}

// TestEventWaitEarlyMatchAtomicallyVoidsDeadlineAlarm verifies that when an
// early event resolves an active wait inside WriteTx, its deadline alarm is
// atomically voided and SweepDueTimeouts after deadline causes zero double-wake.
func TestEventWaitEarlyMatchAtomicallyVoidsDeadlineAlarm(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		db, err := dal.Open(ctx, dal.Options{Path: ":memory:", Clock: time.Now})
		if err != nil {
			t.Fatalf("dal.Open: %v", err)
		}
		defer func() { _ = db.Close() }()
		seedBotAndSession(t, db, "bot_lead", "sess_lead")

		sched := &recordingScheduler{}
		svc, err := eventwait.NewService(db, eventwait.WithScheduler(sched))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}

		armed, err := svc.Create(ctx, eventwait.CreateInput{
			TargetBotID:     "bot_lead",
			TargetSessionID: "sess_lead",
			WaitKind:        eventwait.WaitKindDelegateSettled,
			MatchRefID:      "sdisp_early_1",
			Timeout:         10 * time.Minute,
			PromptNote:      "Check worker output once done",
			Traceparent:     "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
			Tracestate:      "ello=early",
		})
		if err != nil || armed.State != eventwait.WaitStateActive || armed.DeadlineAt == nil {
			t.Fatalf("Create armed wait: %+v err=%v", armed, err)
		}

		// Early match happens after 2 minutes inside a single WriteTx.
		time.Sleep(2 * time.Minute)
		var resolved []ports.ResolvedEventWait
		if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			var evs []dal.OutboxEvent
			var rErr error
			resolved, evs, rErr = svc.ResolveMatchingInTx(ctx, tx, string(eventwait.WaitKindDelegateSettled), []string{"sdisp_early_1"}, db.NowISO())
			return evs, rErr
		}); err != nil {
			t.Fatalf("ResolveMatchingInTx: %v", err)
		}
		if len(resolved) != 1 || resolved[0].ID != armed.ID {
			t.Fatalf("expected 1 resolved wait, got %+v", resolved)
		}
		svc.DispatchResolvedWakes(ctx, resolved, "Worker completed implementation")

		// Advance past original 10-minute deadline and sweep -> MUST fire 0 timeouts!
		time.Sleep(10 * time.Minute)
		fired, err := svc.SweepDueTimeouts(ctx, time.Now())
		if err != nil || fired != 0 {
			t.Fatalf("expected 0 timeout wakes after early resolution, got fired=%d err=%v", fired, err)
		}

		wakes := sched.snapshot()
		if len(wakes) != 1 || !strings.Contains(wakes[0].Text, "[event_wait:resolved]") || !strings.Contains(wakes[0].Text, "Worker completed implementation") {
			t.Fatalf("expected exactly 1 early-resolved wake, got %+v", wakes)
		}
		if wakes[0].Traceparent == nil || *wakes[0].Traceparent != "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01" ||
			wakes[0].Tracestate == nil || *wakes[0].Tracestate != "ello=early" {
			t.Fatalf("expected traceparent/tracestate propagated on early-resolved wake, got %+v", wakes[0])
		}
	})
}

// TestEventWaitDeadlineTimeoutWakeAndRestartRecovery verifies that when no
// early event arrives before deadline_at, a freshly constructed Service (after
// simulated server restart) recovers the persisted SQLite active wait, marks
// it timed_out, and delivers a structured timeout wake with live target status.
func TestEventWaitDeadlineTimeoutWakeAndRestartRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		db, err := dal.Open(ctx, dal.Options{Path: ":memory:", Clock: time.Now})
		if err != nil {
			t.Fatalf("dal.Open: %v", err)
		}
		defer func() { _ = db.Close() }()
		seedBotAndSession(t, db, "bot_lead", "sess_lead")

		now := db.NowISO()
		if err := db.WriterQuery.DelegationTask.WithContext(ctx).Create(&model.DelegationTask{
			ID: "stask_slow_1", SwarmID: "swm_slow_1", CoordinatorSessionID: "sess_lead",
			Title: "Long task", Status: "running", Revision: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("seed task: %v", err)
		}
		if err := db.WriterQuery.DelegationDispatch.WithContext(ctx).Create(&model.DelegationDispatch{
			ID: "sdisp_slow_1", TaskID: "stask_slow_1", SessionID: "sess_lead",
			BotID: "bot_lead", Attempt: 1, Status: "running", StartedAt: now,
		}); err != nil {
			t.Fatalf("seed dispatch: %v", err)
		}

		// Register wait before restart.
		svcBeforeRestart, err := eventwait.NewService(db)
		if err != nil {
			t.Fatalf("NewService before restart: %v", err)
		}
		armed, err := svcBeforeRestart.Create(ctx, eventwait.CreateInput{
			TargetBotID:     "bot_lead",
			TargetSessionID: "sess_lead",
			WaitKind:        eventwait.WaitKindDelegateSettled,
			MatchRefID:      "sdisp_slow_1",
			Timeout:         5 * time.Minute,
			PromptNote:      "Follow up if still running",
			Traceparent:     "00-abcdef0123456789abcdef0123456789-1122334455667788-01",
			Tracestate:      "ello=timeout",
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}

		// Simulate server restart: construct a brand-new Service on the same SQLite DB.
		schedAfter := &recordingScheduler{}
		svcAfterRestart, err := eventwait.NewService(db, eventwait.WithScheduler(schedAfter))
		if err != nil {
			t.Fatalf("NewService after restart: %v", err)
		}
		dl, ok, err := svcAfterRestart.EarliestDeadline(ctx)
		if err != nil || !ok {
			t.Fatalf("expected persisted EarliestDeadline after restart, got dl=%v ok=%v err=%v", dl, ok, err)
		}

		// Advance past 5-minute deadline and sweep.
		time.Sleep(6 * time.Minute)
		fired, err := svcAfterRestart.SweepDueTimeouts(ctx, time.Now())
		if err != nil || fired != 1 {
			t.Fatalf("expected 1 timeout fired after restart, got fired=%d err=%v", fired, err)
		}

		// Second sweep must be idempotent (0 fired).
		fired2, err := svcAfterRestart.SweepDueTimeouts(ctx, time.Now())
		if err != nil || fired2 != 0 {
			t.Fatalf("expected 0 fired on second sweep, got fired=%d err=%v", fired2, err)
		}

		wakes := schedAfter.snapshot()
		if len(wakes) != 1 || !strings.Contains(wakes[0].Text, "[event_wait:timed_out]") || !strings.Contains(wakes[0].Text, "dispatch=sdisp_slow_1 status=running") {
			t.Fatalf("expected structured timeout wake with live target status, got %+v", wakes)
		}
		if wakes[0].Traceparent == nil || *wakes[0].Traceparent != "00-abcdef0123456789abcdef0123456789-1122334455667788-01" ||
			wakes[0].Tracestate == nil || *wakes[0].Tracestate != "ello=timeout" {
			t.Fatalf("expected traceparent/tracestate preserved across restart timeout wake, got %+v", wakes[0])
		}

		// Verify persisted state is timed_out.
		stTimedOut := eventwait.WaitStateTimedOut
		rows, err := svcAfterRestart.List(ctx, eventwait.ListInput{State: &stTimedOut})
		if err != nil || len(rows) != 1 || rows[0].ID != armed.ID {
			t.Fatalf("expected wait %s in timed_out state, got %+v err=%v", armed.ID, rows, err)
		}
	})
}

// TestEventWaitCancelPreventsTimeoutWake verifies that cancelling an active
// wait transitions it to cancelled and suppresses future deadline wakes.
func TestEventWaitCancelPreventsTimeoutWake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		db, err := dal.Open(ctx, dal.Options{Path: ":memory:", Clock: time.Now})
		if err != nil {
			t.Fatalf("dal.Open: %v", err)
		}
		defer func() { _ = db.Close() }()
		seedBotAndSession(t, db, "bot_lead", "sess_lead")

		sched := &recordingScheduler{}
		svc, err := eventwait.NewService(db, eventwait.WithScheduler(sched))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}

		armed, err := svc.Create(ctx, eventwait.CreateInput{
			TargetBotID:     "bot_lead",
			TargetSessionID: "sess_lead",
			WaitKind:        eventwait.WaitKindTimer,
			Timeout:         2 * time.Minute,
			PromptNote:      "Reminder",
		})
		if err != nil {
			t.Fatalf("Create timer wait: %v", err)
		}
		cancelled, err := svc.Cancel(ctx, armed.ID, "bot_lead")
		if err != nil || cancelled.State != eventwait.WaitStateCancelled {
			t.Fatalf("Cancel: %+v err=%v", cancelled, err)
		}
		time.Sleep(3 * time.Minute)
		fired, err := svc.SweepDueTimeouts(ctx, time.Now())
		if err != nil || fired != 0 || len(sched.snapshot()) != 0 {
			t.Fatalf("cancelled wait must not fire timeout: fired=%d wakes=%d err=%v", fired, len(sched.snapshot()), err)
		}
	})
}

func TestEventWaitCreateRejectsUnsupportedApprovalResolved(t *testing.T) {
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	seedBotAndSession(t, db, "bot_wait_rej", "sess_wait_rej")

	svc, err := eventwait.NewService(db)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	_, err = svc.Create(ctx, eventwait.CreateInput{
		TargetBotID:     "bot_wait_rej",
		TargetSessionID: "sess_wait_rej",
		WaitKind:        eventwait.WaitKind("approval_resolved"),
		MatchRefID:      "inb_1",
	})
	if !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for approval_resolved wait creation, got %v", err)
	}
}

func TestEventWaitPersistsOutcomeJSONOnResolveTimeoutAndCancel(t *testing.T) {
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	seedBotAndSession(t, db, "bot_outcome", "sess_outcome")

	svc, err := eventwait.NewService(db)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	wResolve, err := svc.Create(ctx, eventwait.CreateInput{
		TargetBotID: "bot_outcome", TargetSessionID: "sess_outcome",
		WaitKind: eventwait.WaitKindExternalEvent, MatchRefID: "ci.green",
	})
	if err != nil {
		t.Fatalf("Create resolve wait: %v", err)
	}
	if _, err := svc.ResolveExternalEvent(ctx, []string{"ci.green"}, "all checks passed"); err != nil {
		t.Fatalf("ResolveExternalEvent: %v", err)
	}
	rowR, err := db.ReaderQuery.EventWait.WithContext(ctx).Where(db.ReaderQuery.EventWait.ID.Eq(wResolve.ID)).First()
	if err != nil || rowR.OutcomeJSON == nil || !strings.Contains(*rowR.OutcomeJSON, "all checks passed") {
		t.Fatalf("expected resolved outcome_json with summary, got %+v err=%v", rowR, err)
	}

	wCancel, err := svc.Create(ctx, eventwait.CreateInput{
		TargetBotID: "bot_outcome", TargetSessionID: "sess_outcome",
		WaitKind: eventwait.WaitKindTimer, Timeout: time.Hour,
	})
	if err != nil {
		t.Fatalf("Create cancel wait: %v", err)
	}
	if _, err := svc.Cancel(ctx, wCancel.ID, "bot_outcome"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	rowC, err := db.ReaderQuery.EventWait.WithContext(ctx).Where(db.ReaderQuery.EventWait.ID.Eq(wCancel.ID)).First()
	if err != nil || rowC.OutcomeJSON == nil || !strings.Contains(*rowC.OutcomeJSON, `"cancelled"`) {
		t.Fatalf("expected cancelled outcome_json, got %+v err=%v", rowC, err)
	}

	wTimeout, err := svc.Create(ctx, eventwait.CreateInput{
		TargetBotID: "bot_outcome", TargetSessionID: "sess_outcome",
		WaitKind: eventwait.WaitKindTimer, Timeout: time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Create timeout wait: %v", err)
	}
	if fired, err := svc.SweepDueTimeouts(ctx, db.Now().Add(time.Second)); err != nil || fired != 1 {
		t.Fatalf("SweepDueTimeouts: fired=%d err=%v", fired, err)
	}
	rowT, err := db.ReaderQuery.EventWait.WithContext(ctx).Where(db.ReaderQuery.EventWait.ID.Eq(wTimeout.ID)).First()
	if err != nil || rowT.OutcomeJSON == nil || !strings.Contains(*rowT.OutcomeJSON, `"timed_out"`) {
		t.Fatalf("expected timed_out outcome_json, got %+v err=%v", rowT, err)
	}
}
