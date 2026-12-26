package scheduler

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	sessionjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// TestRecordRunPIDStopsImmediatelyOnContextCancel verifies that cancelling ctx
// while waiting between PID persistence retries exits recordRunPID immediately
// without issuing a second write attempt.
func TestRecordRunPIDStopsImmediatelyOnContextCancel(t *testing.T) {
	discardLogger := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Run("cancel_during_retry_backoff_skips_second_attempt", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			sched := &RunScheduler{logger: discardLogger}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			var attempts atomic.Int32
			done := make(chan struct{})
			go func() {
				defer close(done)
				sched.recordRunPIDWith(ctx, "run_pid_cancel_1", 4242, func(context.Context) error {
					attempts.Add(1)
					return errors.New("transient sqlite busy")
				})
			}()

			// Wait until attempt 1 has failed and recordRunPIDWith is blocked in the
			// 10ms retry backoff select.
			synctest.Wait()
			if got := attempts.Load(); got != 1 {
				t.Fatalf("expected 1 attempt before cancel, got %d", got)
			}

			cancel()
			synctest.Wait()

			select {
			case <-done:
			default:
				t.Fatal("expected recordRunPIDWith to return immediately after context cancellation")
			}
			if got := attempts.Load(); got != 1 {
				t.Fatalf("expected no retry after context cancellation (1 attempt), got %d", got)
			}
		})
	})

	t.Run("precancelled_context_skips_all_attempts", func(t *testing.T) {
		sched := &RunScheduler{logger: discardLogger}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		var attempts atomic.Int32
		sched.recordRunPIDWith(ctx, "run_pid_precancel", 4242, func(context.Context) error {
			attempts.Add(1)
			return nil
		})
		if got := attempts.Load(); got != 0 {
			t.Fatalf("expected 0 attempts for already-cancelled context, got %d", got)
		}
	})
}

type stepRecordingRunner struct {
	journal          *sessionjournal.Coordinator
	store            *daljournal.Store
	sawRunStartedErr error
}

func (r *stepRecordingRunner) Capabilities(_ sse.HarnessID) RunnerCapabilities {
	return RunnerCapabilities{}
}

func (r *stepRecordingRunner) StartRun(ctx context.Context, req RunExecRequest) (RunHandle, error) {
	// Verify run.started is ALREADY persisted in the JSONL journal before the
	// runner emits its first reasoning/tool/assistant step.
	recs, err := readAllJSONLRecords(r.store, req.SessionID)
	if err != nil {
		r.sawRunStartedErr = err
	} else {
		found := false
		for _, rec := range recs {
			if rec.Kind == daljournal.KindRunStarted {
				found = true
				break
			}
		}
		if !found {
			r.sawRunStartedErr = errors.New("run.started was not yet persisted when StartRun began")
		}
	}
	return &stepRecordingHandle{
		runID:     req.RunID,
		sessionID: req.SessionID,
		journal:   r.journal,
	}, nil
}

type stepRecordingHandle struct {
	runID     string
	sessionID string
	journal   *sessionjournal.Coordinator
}

func (h *stepRecordingHandle) RunID() string { return h.runID }
func (h *stepRecordingHandle) PID() int      { return 0 }
func (h *stepRecordingHandle) Steer(_ context.Context, _ RunInputItem) (bool, error) {
	return false, nil
}
func (h *stepRecordingHandle) Cancel(_ context.Context) error    { return nil }
func (h *stepRecordingHandle) ForceKill(_ context.Context) error { return nil }

func (h *stepRecordingHandle) Wait(ctx context.Context) (RunOutcome, error) {
	rid := h.runID
	if _, err := h.journal.AppendReasoning(ctx, sessionjournal.AppendReasoningParams{
		SessionID:   h.sessionID,
		SummaryText: "thinking step",
		RunID:       &rid,
	}); err != nil {
		return RunOutcome{}, err
	}
	if _, err := h.journal.AppendFunctionCall(ctx, sessionjournal.AppendFunctionCallParams{
		SessionID: h.sessionID,
		CallID:    "call_1",
		Name:      "Read",
		Arguments: `{"path":"README.md"}`,
		RunID:     &rid,
	}); err != nil {
		return RunOutcome{}, err
	}
	if _, err := h.journal.AppendFunctionCallOutput(ctx, sessionjournal.AppendFunctionCallOutputParams{
		SessionID: h.sessionID,
		CallID:    "call_1",
		Output:    `{"ok":true}`,
		Outcome:   "ok",
		RunID:     &rid,
	}); err != nil {
		return RunOutcome{}, err
	}
	return RunOutcome{
		Status:        RunStatusCompleted,
		AssistantText: "done",
	}, nil
}

func readAllJSONLRecords(store *daljournal.Store, sessionID string) ([]daljournal.Record, error) {
	p, err := store.SessionPath(sessionID)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	var out []daljournal.Record
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 16*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var rec daljournal.Record
		if err := json.Unmarshal(line, &rec); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, sc.Err()
}

func setupSchedulerTestEnv(
	t *testing.T,
	runner RunnerPort,
	policy *ConcurrencyPolicy,
) (*dal.DBPair, *daljournal.Store, *sessionjournal.Coordinator, *RunScheduler, string) {
	t.Helper()
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	store, err := daljournal.NewStore(daljournal.Options{BaseDir: t.TempDir()})
	if err != nil {
		t.Fatalf("daljournal.NewStore: %v", err)
	}
	jCoord := sessionjournal.NewCoordinator(db, store)
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		now := db.NowISO()
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID:                    "bot_sched_1",
			Name:                  "scheduler-test-bot",
			DefaultHarnessID:      string(sse.HarnessAgy),
			DefaultEffort:         "medium",
			DefaultPermissionMode: "accept_edits",
			ComputerTarget:        "local",
			CreatedAt:             now,
			UpdatedAt:             now,
		}); err != nil {
			return nil, err
		}
		if err := tx.Session.WithContext(ctx).Create(&model.Session{
			ID:          "sess_sched_1",
			BotID:       "bot_sched_1",
			SessionKind: "project",
			HarnessID:   string(sse.HarnessAgy),
			Title:       "Scheduler RunStarted Test",
			CreatedAt:   now,
			UpdatedAt:   now,
		}); err != nil {
			return nil, err
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed bot/session: %v", err)
	}
	sched := NewRunScheduler(RunSchedulerOptions{
		DB:      db,
		Journal: jCoord,
		Runner:  runner,
		Gate:    NewConcurrencyGate(policy, nil),
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return db, store, jCoord, sched, "sess_sched_1"
}

// TestRunStartedPersistedStrictlyBeforeRunnerStepsAndAlignedWithDB verifies that
// `run.started` is appended to the session JSONL journal strictly before the
// runner emits reasoning, tool, or assistant items, carries valid `run_id` and
// `at` aligned with SQLite `runs.started_at`, and precedes `run.ended`.
func TestRunStartedPersistedStrictlyBeforeRunnerStepsAndAlignedWithDB(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	runner := &stepRecordingRunner{}
	db, store, jCoord, sched, sessID := setupSchedulerTestEnv(t, runner, &ConcurrencyPolicy{
		MaxGlobalRuns:               4,
		MaxRunsPerBot:               4,
		MaxBackgroundRuns:           2,
		DefaultExternalHarnessLimit: 4,
		LaunchStagger:               time.Nanosecond,
	})
	runner.journal = jCoord
	runner.store = store

	res, err := sched.SubmitMessage(ctx, sessID, RunInputItem{
		InputID: "inp_1",
		Text:    "inspect README",
	}, DeliveryAuto, "user", nil)
	if err != nil {
		t.Fatalf("SubmitMessage: %v", err)
	}
	if res.RunID == nil || *res.RunID == "" {
		t.Fatalf("expected non-empty RunID, got %+v", res)
	}
	if err := sched.WaitActiveRun(ctx, sessID); err != nil {
		t.Fatalf("WaitActiveRun: %v", err)
	}
	if runner.sawRunStartedErr != nil {
		t.Fatalf("StartRun precondition failed: %v", runner.sawRunStartedErr)
	}

	recs, err := readAllJSONLRecords(store, sessID)
	if err != nil {
		t.Fatalf("readAllJSONLRecords: %v", err)
	}

	type stepSig struct {
		kind     string
		itemType string
		role     string
	}
	got := make([]stepSig, 0, len(recs))
	var startedData runStartedRecordData
	var endedData runEndedRecordData
	for _, rec := range recs {
		sig := stepSig{kind: rec.Kind}
		switch rec.Kind {
		case daljournal.KindItem:
			var env struct {
				Item struct {
					Type string `json:"type"`
					Role string `json:"role"`
				} `json:"item"`
			}
			if uErr := json.Unmarshal(rec.Data, &env); uErr != nil {
				t.Fatalf("unmarshal item record seq=%d: %v", rec.Seq, uErr)
			}
			sig.itemType = env.Item.Type
			sig.role = env.Item.Role
		case daljournal.KindRunStarted:
			if uErr := json.Unmarshal(rec.Data, &startedData); uErr != nil {
				t.Fatalf("unmarshal run.started: %v", uErr)
			}
		case daljournal.KindRunEnded:
			if uErr := json.Unmarshal(rec.Data, &endedData); uErr != nil {
				t.Fatalf("unmarshal run.ended: %v", uErr)
			}
		}
		got = append(got, sig)
	}

	want := []stepSig{
		{kind: daljournal.KindItem, itemType: "message", role: "user"},
		{kind: daljournal.KindRunStarted},
		{kind: daljournal.KindItem, itemType: "reasoning"},
		{kind: daljournal.KindItem, itemType: "function_call"},
		{kind: daljournal.KindItem, itemType: "function_call_output"},
		{kind: daljournal.KindItem, itemType: "message", role: "assistant"},
		{kind: daljournal.KindRunEnded},
	}
	if len(got) != len(want) {
		t.Fatalf("journal record count = %d, want %d; got=%+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("journal record[%d] = %+v, want %+v (all=%+v)", i, got[i], want[i], got)
		}
	}
	for i := 1; i < len(recs); i++ {
		if recs[i].Seq <= recs[i-1].Seq {
			t.Fatalf("expected strictly increasing seq, got seq[%d]=%d <= seq[%d]=%d", i, recs[i].Seq, i-1, recs[i-1].Seq)
		}
	}

	if startedData.RunID != *res.RunID {
		t.Fatalf("run.started.run_id = %q, want %q", startedData.RunID, *res.RunID)
	}
	startedTS, err := time.Parse(time.RFC3339Nano, startedData.At)
	if err != nil {
		t.Fatalf("invalid run.started.at %q: %v", startedData.At, err)
	}
	endedTS, err := time.Parse(time.RFC3339Nano, endedData.At)
	if err != nil {
		t.Fatalf("invalid run.ended.at %q: %v", endedData.At, err)
	}
	if endedTS.Before(startedTS) {
		t.Fatalf("run.ended.at (%s) precedes run.started.at (%s)", endedData.At, startedData.At)
	}

	runRow, err := db.ReaderQuery.Run.WithContext(ctx).Where(db.ReaderQuery.Run.ID.Eq(*res.RunID)).First()
	if err != nil {
		t.Fatalf("load run row: %v", err)
	}
	if runRow.StartedAt == nil || *runRow.StartedAt != startedData.At {
		t.Fatalf("SQLite runs.started_at = %v, want exact match with run.started.at %q", runRow.StartedAt, startedData.At)
	}

	// Verify run.started and run.ended are threaded onto the active branch DAG
	// so default branch=active queries return them in chronological order.
	activeNodes, activeRecs, err := jCoord.ReadActiveRecords(ctx, sessID)
	if err != nil {
		t.Fatalf("ReadActiveRecords: %v", err)
	}
	if len(activeNodes) != len(want) || len(activeRecs) != len(want) {
		t.Fatalf("active branch record count = %d/%d, want %d", len(activeNodes), len(activeRecs), len(want))
	}
	if activeRecs[1].Kind != daljournal.KindRunStarted || activeRecs[len(activeRecs)-1].Kind != daljournal.KindRunEnded {
		t.Fatalf("expected run.started at active[1] and run.ended at active[last], got %q and %q",
			activeRecs[1].Kind, activeRecs[len(activeRecs)-1].Kind)
	}
}

// TestQueuedCancelDoesNotPersistRunStarted verifies that cancelling a run while
// it is blocked waiting for a concurrency permit (queued stage) writes only
// `run.ended` (cancelled) and NEVER writes an orphan `run.started` record.
func TestQueuedCancelDoesNotPersistRunStarted(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	db, store, _, sched, sessID := setupSchedulerTestEnv(t, &stepRecordingRunner{}, &ConcurrencyPolicy{
		MaxGlobalRuns:               1,
		MaxRunsPerBot:               1,
		MaxBackgroundRuns:           1,
		DefaultExternalHarnessLimit: 1,
		LaunchStagger:               time.Nanosecond,
	})

	// Hold the sole concurrency permit so the submitted run remains queued.
	blockerPermit, err := sched.Gate().Acquire(ctx, "run_blocker", "bot_other", sse.HarnessNative, PriorityInteractive, false)
	if err != nil {
		t.Fatalf("Acquire blocker permit: %v", err)
	}
	defer sched.Gate().Release(blockerPermit)

	res, err := sched.SubmitMessage(ctx, sessID, RunInputItem{
		InputID: "inp_queued_cancel",
		Text:    "cancel me while queued",
	}, DeliveryAuto, "user", nil)
	if err != nil {
		t.Fatalf("SubmitMessage: %v", err)
	}
	if res.RunID == nil || *res.RunID == "" {
		t.Fatalf("expected non-empty RunID, got %+v", res)
	}

	if _, stopped, err := sched.StopSession(ctx, sessID); err != nil || !stopped {
		t.Fatalf("StopSession while queued: stopped=%v err=%v", stopped, err)
	}
	if err := sched.WaitActiveRun(ctx, sessID); err != nil {
		t.Fatalf("WaitActiveRun after queued cancel: %v", err)
	}

	recs, err := readAllJSONLRecords(store, sessID)
	if err != nil {
		t.Fatalf("readAllJSONLRecords: %v", err)
	}
	var sawUser, sawStarted, sawEnded bool
	var endedStatus string
	for _, rec := range recs {
		switch rec.Kind {
		case daljournal.KindItem:
			sawUser = true
		case daljournal.KindRunStarted:
			sawStarted = true
		case daljournal.KindRunEnded:
			sawEnded = true
			var d runEndedRecordData
			if err := json.Unmarshal(rec.Data, &d); err == nil {
				endedStatus = d.Status
			}
		}
	}
	if !sawUser || !sawEnded || endedStatus != string(RunStatusCancelled) {
		t.Fatalf("expected user + cancelled run.ended records, got sawUser=%v sawEnded=%v status=%q", sawUser, sawEnded, endedStatus)
	}
	if sawStarted {
		t.Fatalf("queued-cancelled run MUST NOT persist run.started control record")
	}

	runRow, err := db.ReaderQuery.Run.WithContext(ctx).Where(db.ReaderQuery.Run.ID.Eq(*res.RunID)).First()
	if err != nil {
		t.Fatalf("load cancelled run row: %v", err)
	}
	if runRow.StartedAt != nil {
		t.Fatalf("expected nil SQLite runs.started_at for queued-cancelled run, got %q", *runRow.StartedAt)
	}
}

type stubbornRunHandle struct {
	runID           string
	releaseOnKill   bool
	cancelCalls     atomic.Int32
	forceKillCalls  atomic.Int32
	unblockCh       chan struct{}
	waitStartedOnce chan struct{}
}

func (h *stubbornRunHandle) RunID() string { return h.runID }
func (h *stubbornRunHandle) PID() int      { return 4242 }
func (h *stubbornRunHandle) Steer(context.Context, RunInputItem) (bool, error) {
	return false, nil
}

func (h *stubbornRunHandle) Cancel(context.Context) error {
	h.cancelCalls.Add(1)
	return nil
}

func (h *stubbornRunHandle) ForceKill(context.Context) error {
	h.forceKillCalls.Add(1)
	if h.releaseOnKill {
		select {
		case <-h.unblockCh:
		default:
			close(h.unblockCh)
		}
	}
	return nil
}

func (h *stubbornRunHandle) Wait(context.Context) (RunOutcome, error) {
	select {
	case <-h.waitStartedOnce:
	default:
		close(h.waitStartedOnce)
	}
	<-h.unblockCh
	return RunOutcome{Status: RunStatusCancelled}, context.Canceled
}

type fixedHandleRunner struct {
	handle RunHandle
}

func (r *fixedHandleRunner) Capabilities(sse.HarnessID) RunnerCapabilities {
	return RunnerCapabilities{}
}

func (r *fixedHandleRunner) StartRun(context.Context, RunExecRequest) (RunHandle, error) {
	return r.handle, nil
}

// TestStopSessionEscalatesForceKillAfterGracePeriodSynctest verifies that when
// a process ignores graceful Cancel, StopSession waits the 3s grace period,
// escalates to ForceKill, persists runs.status='cancelled', and emits both
// entity='run' and entity='session' global Outbox events.
func TestStopSessionEscalatesForceKillAfterGracePeriodSynctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		handle := &stubbornRunHandle{
			runID:           "run_grace_kill",
			releaseOnKill:   true,
			unblockCh:       make(chan struct{}),
			waitStartedOnce: make(chan struct{}),
		}
		db, _, _, sched, sessID := setupSchedulerTestEnv(t, &fixedHandleRunner{handle: handle}, nil)

		var (
			outboxMu       sync.Mutex
			outboxEntities []string
		)
		db.SetOnCommittedChange(func(ev *model.ChangeEvent) {
			if ev != nil && ev.Action == string(dal.ChangeActionStateChanged) {
				outboxMu.Lock()
				outboxEntities = append(outboxEntities, ev.Entity)
				outboxMu.Unlock()
			}
		})

		if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{
			InputID: "inp_force_kill",
			Text:    "hang on graceful cancel",
		}, DeliveryAuto, "user", nil); err != nil {
			t.Fatalf("SubmitMessage: %v", err)
		}
		<-handle.waitStartedOnce

		start := time.Now()
		row, stopped, err := sched.StopSession(ctx, sessID)
		elapsed := time.Since(start)
		if err != nil || !stopped || row == nil || row.Status != string(RunStatusCancelled) {
			t.Fatalf("StopSession expected clean cancelled after ForceKill, got row=%+v stopped=%v err=%v", row, stopped, err)
		}
		if elapsed < defaultStopGraceTimeout {
			t.Fatalf("expected StopSession to wait grace period %v before ForceKill, elapsed=%v", defaultStopGraceTimeout, elapsed)
		}
		if handle.cancelCalls.Load() < 1 || handle.forceKillCalls.Load() != 1 {
			t.Fatalf("expected cancel>=1 and forceKill=1, got cancel=%d forceKill=%d", handle.cancelCalls.Load(), handle.forceKillCalls.Load())
		}
		var sawRun, sawSession bool
		outboxMu.Lock()
		entitiesCopy := append([]string(nil), outboxEntities...)
		outboxMu.Unlock()
		for _, ent := range entitiesCopy {
			if ent == "run" {
				sawRun = true
			}
			if ent == "session" {
				sawSession = true
			}
		}
		if !sawRun || !sawSession {
			t.Fatalf("expected both run and session Outbox SSE events, got %v", entitiesCopy)
		}
	})
}

// TestStopSessionReturnsStopUnknownWhenProcessRefusesToExitSynctest verifies
// that StopSession never swallows an unconfirmed termination and returns
// ErrStopUnknown instead of 200 OK.
func TestStopSessionReturnsStopUnknownWhenProcessRefusesToExitSynctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		handle := &stubbornRunHandle{
			runID:           "run_zombie",
			releaseOnKill:   false,
			unblockCh:       make(chan struct{}),
			waitStartedOnce: make(chan struct{}),
		}
		var unblockOnce sync.Once
		unblock := func() { unblockOnce.Do(func() { close(handle.unblockCh) }) }
		defer unblock()
		_, _, _, sched, sessID := setupSchedulerTestEnv(t, &fixedHandleRunner{handle: handle}, nil)

		if _, err := sched.SubmitMessage(ctx, sessID, RunInputItem{
			InputID: "inp_zombie",
			Text:    "refuse to die",
		}, DeliveryAuto, "user", nil); err != nil {
			t.Fatalf("SubmitMessage: %v", err)
		}
		<-handle.waitStartedOnce

		_, stopped, err := sched.StopSession(ctx, sessID)
		if !errors.Is(err, ErrStopUnknown) || stopped {
			t.Fatalf("expected ErrStopUnknown and stopped=false, got stopped=%v err=%v", stopped, err)
		}
		if handle.forceKillCalls.Load() != 1 {
			t.Fatalf("expected ForceKill attempted once before STOP_UNKNOWN, got %d", handle.forceKillCalls.Load())
		}

		// Unblock the stub handle and wait for run exit while the DB is still
		// open so the synctest bubble drains cleanly without hitting a closed DB.
		unblock()
		if wErr := sched.WaitActiveRun(ctx, sessID); wErr != nil {
			t.Fatalf("WaitActiveRun after unblock: %v", wErr)
		}
	})
}

// TestRecoverOnStartupRecordsServerRestartedAndSkipsBlindDispatchRetries verifies
// that interrupted runs receive error_code=SERVER_RESTARTED + a run.ended record,
// StartupRecoveryReport is exposed via LastRecoveryReport, and interrupted
// delegations are reported without blindly auto-restarting 3 rounds.
func TestRecoverOnStartupRecordsServerRestartedAndSkipsBlindDispatchRetries(t *testing.T) {
	ctx := context.Background()
	db, store, _, sched, sessID := setupSchedulerTestEnv(t, &stepRecordingRunner{}, nil)

	now := db.NowISO()
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Run.WithContext(ctx).Create(&model.Run{
			ID: "run_restart_1", SessionID: sessID, BotID: "bot_sched_1", HarnessID: "native",
			Status: string(RunStatusRunning), TriggerKind: "delegation", Priority: PriorityDelegation,
			CreatedAt: now, StartedAt: &now,
		}); err != nil {
			return nil, err
		}
		if err := tx.DelegationTask.WithContext(ctx).Create(&model.DelegationTask{
			ID: "stask_restart_1", SwarmID: "swm_r1", CoordinatorSessionID: sessID,
			Title: "Interrupted delegation", Status: "running", Revision: 1,
			CreatedAt: now, UpdatedAt: now, MaxAttempts: 3, Depth: 1,
		}); err != nil {
			return nil, err
		}
		return nil, tx.DelegationDispatch.WithContext(ctx).Create(&model.DelegationDispatch{
			ID: "sdisp_restart_1", TaskID: "stask_restart_1", SessionID: sessID,
			BotID: "bot_sched_1", Attempt: 1, Status: "running", StartedAt: now,
		})
	}); err != nil {
		t.Fatalf("seed restart state: %v", err)
	}

	report, err := sched.RecoverOnStartup(ctx)
	if err != nil {
		t.Fatalf("RecoverOnStartup: %v", err)
	}
	if len(report.InterruptedRunIDs) != 1 || report.InterruptedRunIDs[0] != "run_restart_1" {
		t.Fatalf("unexpected InterruptedRunIDs: %+v", report)
	}
	if len(report.InterruptedDispatchIDs) != 1 || report.InterruptedDispatchIDs[0] != "sdisp_restart_1" {
		t.Fatalf("expected InterruptedDispatchIDs=[sdisp_restart_1], got %+v", report)
	}
	if len(report.RecoveredDispatchIDs) != 0 || len(report.AutoResumedSessionIDs) != 0 {
		t.Fatalf("delegations must not be blindly auto-restarted, got %+v", report)
	}
	cached := sched.LastRecoveryReport()
	if len(cached.InterruptedRunIDs) != 1 || cached.InterruptedRunIDs[0] != "run_restart_1" {
		t.Fatalf("expected LastRecoveryReport to match, got %+v", cached)
	}

	runRow, err := db.ReaderQuery.Run.WithContext(ctx).Where(db.ReaderQuery.Run.ID.Eq("run_restart_1")).First()
	if err != nil {
		t.Fatalf("reload run: %v", err)
	}
	if runRow.Status != string(RunStatusInterrupted) || runRow.ErrorCode == nil || *runRow.ErrorCode != ErrCodeServerRestarted {
		t.Fatalf("expected interrupted + common.service_unavailable, got status=%s code=%v", runRow.Status, runRow.ErrorCode)
	}
	dispRow, err := db.ReaderQuery.DelegationDispatch.WithContext(ctx).Where(db.ReaderQuery.DelegationDispatch.ID.Eq("sdisp_restart_1")).First()
	if err != nil || dispRow.Status != "running" {
		t.Fatalf("expected interrupted dispatch row untouched (status=running), got %+v err=%v", dispRow, err)
	}
	recs, err := readAllJSONLRecords(store, sessID)
	if err != nil {
		t.Fatalf("readAllJSONLRecords: %v", err)
	}
	var sawEnded bool
	for _, rec := range recs {
		if rec.Kind == daljournal.KindRunEnded {
			var d runEndedRecordData
			if json.Unmarshal(rec.Data, &d) == nil && d.RunID == "run_restart_1" && d.ErrorCode != nil && *d.ErrorCode == ErrCodeServerRestarted {
				sawEnded = true
			}
		}
	}
	if !sawEnded {
		t.Fatalf("expected common.service_unavailable run.ended journal record")
	}
}

type noReplyRunner struct{}

func (*noReplyRunner) Capabilities(sse.HarnessID) RunnerCapabilities { return RunnerCapabilities{} }
func (*noReplyRunner) StartRun(_ context.Context, req RunExecRequest) (RunHandle, error) {
	return &noReplyHandle{
		runID: req.RunID,
		outcome: RunOutcome{
			Status:        RunStatusCompleted,
			AssistantText: "  NO_REPLY\n",
		},
	}, nil
}

type noReplyHandle struct {
	runID   string
	outcome RunOutcome
}

func (h *noReplyHandle) RunID() string                                     { return h.runID }
func (h *noReplyHandle) PID() int                                          { return 0 }
func (h *noReplyHandle) Steer(context.Context, RunInputItem) (bool, error) { return false, nil }
func (h *noReplyHandle) Cancel(context.Context) error                      { return nil }
func (h *noReplyHandle) ForceKill(context.Context) error                   { return nil }
func (h *noReplyHandle) Wait(context.Context) (RunOutcome, error)          { return h.outcome, nil }

// TestNoReplyTurnSkipsNoisyAssistantMessageAndOnRunCompleted verifies that a
// pure NO_REPLY response completes silently without appending an assistant
// bubble or invoking onRunCompleted notifications.
func TestNoReplyTurnSkipsNoisyAssistantMessageAndOnRunCompleted(t *testing.T) {
	ctx := context.Background()
	db, store, _, sched, sessID := setupSchedulerTestEnv(t, &noReplyRunner{}, nil)

	var onCompletedCalled atomic.Int32
	sched.SetOnRunCompleted(func(context.Context, *model.Session, string) {
		onCompletedCalled.Add(1)
	})

	res, err := sched.SubmitMessage(ctx, sessID, RunInputItem{
		InputID: "inp_no_reply",
		Text:    "nothing to announce",
	}, DeliveryAuto, "user", nil)
	if err != nil {
		t.Fatalf("SubmitMessage: %v", err)
	}
	if err := sched.WaitActiveRun(ctx, sessID); err != nil {
		t.Fatalf("WaitActiveRun: %v", err)
	}
	if onCompletedCalled.Load() != 0 {
		t.Fatalf("expected onRunCompleted skipped for NO_REPLY turn, got %d", onCompletedCalled.Load())
	}
	runRow, err := db.ReaderQuery.Run.WithContext(ctx).Where(db.ReaderQuery.Run.ID.Eq(*res.RunID)).First()
	if err != nil || runRow.Status != string(RunStatusCompleted) {
		t.Fatalf("expected completed run row, got %+v err=%v", runRow, err)
	}
	recs, err := readAllJSONLRecords(store, sessID)
	if err != nil {
		t.Fatalf("readAllJSONLRecords: %v", err)
	}
	var sawAssistant, sawSilentEnded bool
	for _, rec := range recs {
		if rec.Kind == daljournal.KindItem {
			var m map[string]any
			if json.Unmarshal(rec.Data, &m) == nil && m["role"] == "assistant" {
				sawAssistant = true
			}
		}
		if rec.Kind == daljournal.KindRunEnded {
			var d runEndedRecordData
			if json.Unmarshal(rec.Data, &d) == nil && d.Silent {
				sawSilentEnded = true
			}
		}
	}
	if sawAssistant {
		t.Fatalf("pure NO_REPLY turn MUST NOT append a noisy assistant message bubble")
	}
	if !sawSilentEnded {
		t.Fatalf("expected run.ended control record with silent=true")
	}
}

type errInjectRunner struct {
	startErr error
	waitErr  error
}

func (*errInjectRunner) Capabilities(sse.HarnessID) RunnerCapabilities { return RunnerCapabilities{} }

func (r *errInjectRunner) StartRun(_ context.Context, req RunExecRequest) (RunHandle, error) {
	if r.startErr != nil {
		return nil, r.startErr
	}
	return &errInjectHandle{runID: req.RunID, waitErr: r.waitErr}, nil
}

type errInjectHandle struct {
	runID   string
	waitErr error
}

func (h *errInjectHandle) RunID() string                                     { return h.runID }
func (h *errInjectHandle) PID() int                                          { return 0 }
func (h *errInjectHandle) Steer(context.Context, RunInputItem) (bool, error) { return false, nil }
func (h *errInjectHandle) Cancel(context.Context) error                      { return nil }
func (h *errInjectHandle) ForceKill(context.Context) error                   { return nil }
func (h *errInjectHandle) Wait(context.Context) (RunOutcome, error) {
	return RunOutcome{}, h.waitErr
}

// TestTerminalErrorSanitizationNeverLeaksCause verifies that *errno.Error values
// carrying internal causes and unclassified bare errors never leak internal cause
// strings, "[domain.reason]" prefixes, or secrets into runs.error_message,
// run.ended JSONL records, or SSE error events, and that StartRun failures emit
// an SSE error event.
func TestTerminalErrorSanitizationNeverLeaksCause(t *testing.T) {
	const (
		secretCause = "secret-db-cause: SELECT * FROM api_keys"
		secretToken = "sk-live-secret-token-1234567890abcdef"
	)
	cases := []struct {
		name           string
		runner         *errInjectRunner
		wantCode       string
		wantDetail     string
		wantSSEError   bool
		forbiddenTexts []string
	}{
		{
			name: "start_run_errno_with_cause_and_secret",
			runner: &errInjectRunner{
				startErr: errno.HarnessExecutionError.
					WithMessage("Agent start failed for key " + secretToken).
					WithCause(errors.New(secretCause)),
			},
			wantCode:       errno.HarnessExecutionError.Code,
			wantDetail:     "Agent start failed for key [REDACTED]",
			wantSSEError:   true,
			forbiddenTexts: []string{secretCause, secretToken, "[harness.execution_error]"},
		},
		{
			name: "wait_errno_with_cause",
			runner: &errInjectRunner{
				waitErr: errno.HarnessExecutionError.
					WithMessage("Harness turn failed.").
					WithCause(errors.New(secretCause)),
			},
			wantCode:       errno.HarnessExecutionError.Code,
			wantDetail:     "Harness turn failed.",
			wantSSEError:   false,
			forbiddenTexts: []string{secretCause, "[harness.execution_error]"},
		},
		{
			name: "start_run_unclassified_bare_error",
			runner: &errInjectRunner{
				startErr: errors.New("raw-internal-sql: " + secretCause),
			},
			wantCode:       errno.HarnessExecutionError.Code,
			wantDetail:     errno.HarnessExecutionError.DefaultDetail,
			wantSSEError:   true,
			forbiddenTexts: []string{"raw-internal-sql", secretCause},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db, store, jCoord, _, sessID := setupSchedulerTestEnv(t, tc.runner, nil)
			bus := sse.NewEventBus(sse.BusOptions{})
			defer bus.Close()

			redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(
				eventbus.NewInMemorySecretRegistry(16, 4, secretToken),
			))
			sched := NewRunScheduler(RunSchedulerOptions{
				DB:       db,
				Journal:  jCoord,
				Runner:   tc.runner,
				Bus:      bus,
				Redactor: redactor,
				Logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
			})

			sub, err := bus.Subscribe(sessID, "")
			if err != nil {
				t.Fatalf("bus.Subscribe: %v", err)
			}
			defer sub.Close()

			res, err := sched.SubmitMessage(ctx, sessID, RunInputItem{
				InputID: "inp_" + tc.name,
				Text:    "trigger failure",
			}, DeliveryAuto, "user", nil)
			if err != nil || res.RunID == nil {
				t.Fatalf("SubmitMessage: res=%+v err=%v", res, err)
			}
			if err := sched.WaitActiveRun(ctx, sessID); err != nil {
				t.Fatalf("WaitActiveRun: %v", err)
			}

			runRow, err := db.ReaderQuery.Run.WithContext(ctx).Where(db.ReaderQuery.Run.ID.Eq(*res.RunID)).First()
			if err != nil {
				t.Fatalf("load run row: %v", err)
			}
			if runRow.Status != string(RunStatusFailed) || runRow.ErrorCode == nil || *runRow.ErrorCode != tc.wantCode {
				t.Fatalf("unexpected run status/code: status=%s code=%v want=%s", runRow.Status, runRow.ErrorCode, tc.wantCode)
			}
			if runRow.ErrorMessage == nil || *runRow.ErrorMessage != tc.wantDetail {
				t.Fatalf("runs.error_message = %v, want %q", runRow.ErrorMessage, tc.wantDetail)
			}

			recs, err := readAllJSONLRecords(store, sessID)
			if err != nil {
				t.Fatalf("readAllJSONLRecords: %v", err)
			}
			var ended *runEndedRecordData
			for _, rec := range recs {
				if rec.Kind == daljournal.KindRunEnded {
					var d runEndedRecordData
					if json.Unmarshal(rec.Data, &d) == nil && d.RunID == *res.RunID {
						ended = &d
					}
				}
			}
			if ended == nil || ended.Error == nil {
				t.Fatalf("missing run.ended error projection for run %s: %+v", *res.RunID, ended)
			}
			if ended.Error.Code != tc.wantCode || ended.Error.Detail != tc.wantDetail {
				t.Fatalf("run.ended.error = %+v, want code=%q detail=%q", ended.Error, tc.wantCode, tc.wantDetail)
			}
			for _, forbidden := range tc.forbiddenTexts {
				if strings.Contains(*runRow.ErrorMessage, forbidden) {
					t.Fatalf("runs.error_message leaked %q: %q", forbidden, *runRow.ErrorMessage)
				}
				if strings.Contains(ended.Error.Detail, forbidden) {
					t.Fatalf("run.ended.error.detail leaked %q: %q", forbidden, ended.Error.Detail)
				}
			}

			if tc.wantSSEError {
				var gotErrEvent *errno.ProblemDetail
				drainCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
				defer cancel()
				for gotErrEvent == nil {
					item, ok := sub.Next(drainCtx)
					if !ok {
						break
					}
					if item.Event != nil && item.Event.Event == sse.EventError {
						var pd errno.ProblemDetail
						if err := json.Unmarshal(item.Event.Payload, &pd); err != nil {
							t.Fatalf("unmarshal SSE error payload: %v", err)
						}
						gotErrEvent = &pd
					}
				}
				if gotErrEvent == nil {
					t.Fatalf("expected SSE event: error for %s, got none", tc.name)
				}
				if gotErrEvent.Code != tc.wantCode || gotErrEvent.Detail != tc.wantDetail {
					t.Fatalf("SSE ProblemDetail = %+v, want code=%q detail=%q", gotErrEvent, tc.wantCode, tc.wantDetail)
				}
				for _, forbidden := range tc.forbiddenTexts {
					if strings.Contains(gotErrEvent.Detail, forbidden) {
						t.Fatalf("SSE ProblemDetail.detail leaked %q: %q", forbidden, gotErrEvent.Detail)
					}
				}
			}
		})
	}
}
