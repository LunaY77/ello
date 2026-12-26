package swarm_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/eventwait"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

type swarmTestActor struct {
	BotID     string
	BotName   string
	SessionID string
}

type stubSwarmScheduler struct {
	mu           sync.Mutex
	submissions  []ports.RunSubmissionRequest
	activeBySess map[string]string
}

func (s *stubSwarmScheduler) SubmitMessage(_ context.Context, req ports.RunSubmissionRequest) (ports.RunSubmissionResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.submissions = append(s.submissions, req)
	// Return nil RunID to avoid FK constraint against nonexistent runs table rows in unit tests.
	return ports.RunSubmissionResult{Disposition: "started"}, nil
}

func (s *stubSwarmScheduler) IsRunActive(_ string) bool { return false }
func (s *stubSwarmScheduler) ActiveRunID(sessionID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeBySess == nil {
		return ""
	}
	return s.activeBySess[sessionID]
}
func (s *stubSwarmScheduler) RunDoneChannel(_ string) <-chan struct{} { return nil }
func (s *stubSwarmScheduler) ReleaseLLMSlot(_ context.Context, _, _, _, _ string) error {
	return nil
}

func (s *stubSwarmScheduler) ReacquireLLMSlot(_ context.Context, _, _ string, _ int) error {
	return nil
}

func (s *stubSwarmScheduler) lastSubmission() ports.RunSubmissionRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.submissions) == 0 {
		return ports.RunSubmissionRequest{}
	}
	return s.submissions[len(s.submissions)-1]
}

func (s *stubSwarmScheduler) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.submissions)
}

func openSwarmTestDB(t *testing.T) *dal.DBPair {
	t.Helper()
	db, err := dal.Open(context.Background(), dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func seedSwarmActor(t *testing.T, db *dal.DBPair, name string) swarmTestActor {
	t.Helper()
	ctx := context.Background()
	botID, err := constants.NewPrefixedID(constants.PrefixBot)
	if err != nil {
		t.Fatalf("bot id: %v", err)
	}
	sessID, err := constants.NewPrefixedID(constants.PrefixSession)
	if err != nil {
		t.Fatalf("sess id: %v", err)
	}
	now := db.NowISO()
	err = db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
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
	})
	if err != nil {
		t.Fatalf("seedSwarmActor(%s): %v", name, err)
	}
	return swarmTestActor{BotID: botID, BotName: name, SessionID: sessID}
}

func TestSwarmSpawnPreflightMissingTargetLeavesZeroOrphans(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openSwarmTestDB(t)
	sched := &stubSwarmScheduler{}

	lead := seedSwarmActor(t, db, "LeadBot")
	worker := seedSwarmActor(t, db, "WorkerBot")

	svc, err := swarm.NewSwarmService(db, swarm.WithSwarmScheduler(sched))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	var beforeSessions int64
	if err := db.ReaderDB.WithContext(ctx).Model(&model.Session{}).Count(&beforeSessions).Error; err != nil {
		t.Fatalf("count sessions: %v", err)
	}

	// 1. Spawning onto a missing target fails preflight without leaking rows.
	_, err = svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:    "NonExistentBot",
			Title: "Run go test",
		},
		DispatchRun: true,
	})
	if err == nil {
		t.Fatal("expected preflight error for missing target bot, got nil")
	}

	var afterSessions, taskCount, dispatchCount int64
	_ = db.ReaderDB.WithContext(ctx).Model(&model.Session{}).Count(&afterSessions).Error
	_ = db.ReaderDB.WithContext(ctx).Model(&model.DelegationTask{}).Count(&taskCount).Error
	_ = db.ReaderDB.WithContext(ctx).Model(&model.DelegationDispatch{}).Count(&dispatchCount).Error
	if afterSessions != beforeSessions || taskCount != 0 || dispatchCount != 0 {
		t.Fatalf("preflight rejection leaked rows: sessions %d->%d tasks=%d dispatches=%d", beforeSessions, afterSessions, taskCount, dispatchCount)
	}

	// 2. Spawning onto an existing Bot succeeds directly without any extra flag.
	spawned, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:    worker.BotID,
			Title: "Summarize specification",
		},
		DispatchRun: true,
	})
	if err != nil {
		t.Fatalf("Spawn onto existing bot failed: %v", err)
	}
	if spawned.Task.AssignedBotID == nil || *spawned.Task.AssignedBotID != worker.BotID {
		t.Fatalf("unexpected assigned bot: %+v", spawned.Task)
	}
	if sched.count() != 1 {
		t.Fatalf("expected 1 scheduler dispatch, got %d", sched.count())
	}
}

func TestSwarmDispatchRunFalsePendingProgressAndRepeatComplete409(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openSwarmTestDB(t)
	sched := &stubSwarmScheduler{}

	lead := seedSwarmActor(t, db, "LeadLifecycle")
	worker := seedSwarmActor(t, db, "WorkerLifecycle")

	svc, err := swarm.NewSwarmService(db, swarm.WithSwarmScheduler(sched))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}
	mailSvc, err := mailbox.NewMailboxService(db, mailbox.WithMailboxScheduler(sched), mailbox.WithMailboxCoalesceWindow(0))
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	defer mailSvc.Close()

	// 1. Spawn with DispatchRun=false -> both task and dispatch report status=pending and scheduler is NOT woken.
	spawnRes, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:    worker.BotName,
			Title: "Deferred staging task",
		},
		DispatchRun: false,
	})
	if err != nil {
		t.Fatalf("Spawn(dispatch_run=false): %v", err)
	}
	if spawnRes.Task.Status != swarm.SwarmTaskPending {
		t.Fatalf("expected task status=pending for dispatch_run=false, got %s", spawnRes.Task.Status)
	}
	if spawnRes.Dispatch.Status != swarm.SwarmDispatchPending {
		t.Fatalf("expected dispatch status=pending for dispatch_run=false, got %s", spawnRes.Dispatch.Status)
	}
	if sched.count() != 0 {
		t.Fatalf("expected 0 scheduler submissions when dispatch_run=false, got %d", sched.count())
	}

	swarmID := spawnRes.Task.SwarmID
	statusBefore, err := svc.Status(ctx, swarm.StatusInput{
		SwarmID:         &swarmID,
		CallerSessionID: lead.SessionID,
	})
	if err != nil {
		t.Fatalf("Status before progress: %v", err)
	}
	if len(statusBefore.Tasks) != 1 || statusBefore.Tasks[0].Status != swarm.SwarmTaskPending {
		t.Fatalf("Status task mismatch: %+v", statusBefore.Tasks)
	}
	if len(statusBefore.Dispatches) != 1 || statusBefore.Dispatches[0].Status != swarm.SwarmDispatchPending {
		t.Fatalf("Status dispatch mismatch: %+v", statusBefore.Dispatches)
	}

	// 2. Progress update via Complete(status=running, summary=...) persists progress_summary / progress_note.
	progNote := "Running integration suite (2/4)"
	progRes, err := svc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          spawnRes.Task.ID,
		DispatchID:      spawnRes.Dispatch.ID,
		CallerSessionID: spawnRes.Target.SessionID,
		CallerBotID:     worker.BotID,
		Status:          swarm.SwarmTaskRunning,
		Summary:         &progNote,
	})
	if err != nil {
		t.Fatalf("Complete(status=running): %v", err)
	}
	if progRes.Task.Status != swarm.SwarmTaskRunning {
		t.Fatalf("expected task status=running after progress update, got %s", progRes.Task.Status)
	}
	if progRes.Dispatch.ProgressNote == nil || *progRes.Dispatch.ProgressNote != progNote {
		t.Fatalf("expected dispatch progress_note persisted, got %v", progRes.Dispatch.ProgressNote)
	}
	statusRunning, err := svc.Status(ctx, swarm.StatusInput{
		SwarmID:         &swarmID,
		CallerSessionID: lead.SessionID,
	})
	if err != nil {
		t.Fatalf("Status while running: %v", err)
	}
	if statusRunning.Tasks[0].ProgressSummary == nil || *statusRunning.Tasks[0].ProgressSummary != progNote {
		t.Fatalf("expected task progress_summary in Status, got %+v", statusRunning.Tasks[0])
	}
	if statusRunning.Dispatches[0].ProgressNote == nil || *statusRunning.Dispatches[0].ProgressNote != progNote {
		t.Fatalf("expected dispatch progress_note in Status, got %+v", statusRunning.Dispatches[0])
	}

	// 3. Final Complete(status=completed) settles task and injects completion receipt as consumed (no inbox duplicate).
	doneNote := "All checks green"
	doneRes, err := svc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          spawnRes.Task.ID,
		DispatchID:      spawnRes.Dispatch.ID,
		CallerSessionID: spawnRes.Target.SessionID,
		CallerBotID:     worker.BotID,
		Status:          swarm.SwarmTaskCompleted,
		Summary:         &doneNote,
	})
	if err != nil {
		t.Fatalf("Complete(status=completed): %v", err)
	}
	if doneRes.Task.Status != swarm.SwarmTaskCompleted {
		t.Fatalf("expected task status=completed, got %s", doneRes.Task.Status)
	}
	if sched.count() != 1 {
		t.Fatalf("expected 1 coordinator wake for settled completion, got %d", sched.count())
	}

	// Coordinator's default mail inbox MUST NOT duplicate the scheduler-injected completion receipt.
	leadInbox, err := mailSvc.Inbox(ctx, mailbox.MailInboxInput{
		SessionID:    lead.SessionID,
		BotID:        lead.BotID,
		SwarmID:      &swarmID,
		MarkConsumed: false,
	})
	if err != nil {
		t.Fatalf("Lead Inbox: %v", err)
	}
	if len(leadInbox) != 0 {
		t.Fatalf("expected 0 duplicate completion receipts in Lead inbox after scheduler injection, got %d: %+v", len(leadInbox), leadInbox)
	}

	var consumedReceipts int64
	if err := db.ReaderDB.WithContext(ctx).Model(&model.BotMessage{}).
		Where("dispatch_id = ? AND to_session_id = ? AND status = ? AND delivered_at IS NOT NULL AND consumed_at IS NOT NULL",
			spawnRes.Dispatch.ID, lead.SessionID, string(mailbox.BotMessageStatusConsumed)).
		Count(&consumedReceipts).Error; err != nil {
		t.Fatalf("count consumed receipts: %v", err)
	}
	if consumedReceipts != 1 {
		t.Fatalf("expected 1 consumed completion receipt with delivered_at + consumed_at, got %d", consumedReceipts)
	}

	// 4. Repeat Complete on an already-terminal task returns 409 TASK_ALREADY_TERMINAL.
	dupNote := "Duplicate complete call"
	_, err = svc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          spawnRes.Task.ID,
		DispatchID:      spawnRes.Dispatch.ID,
		CallerSessionID: spawnRes.Target.SessionID,
		CallerBotID:     worker.BotID,
		Status:          swarm.SwarmTaskCompleted,
		Summary:         &dupNote,
	})
	if !errors.Is(err, swarm.ErrTaskAlreadyTerminal) {
		t.Fatalf("expected 409 TASK_ALREADY_TERMINAL on repeat complete, got %v", err)
	}
}

func TestSwarmEmitsUnifiedSessionActivityOnSpawnAndSettle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openSwarmTestDB(t)
	sched := &stubSwarmScheduler{}

	store, err := daljournal.NewStore(daljournal.Options{BaseDir: filepath.Join(t.TempDir(), "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	bus := sse.NewEventBus(sse.BusOptions{})
	defer bus.Close()
	coord := sessjournal.NewCoordinator(db, store)
	activityPub := sessjournal.NewActivityPublisher(coord, bus)

	lead := seedSwarmActor(t, db, "LeadAct")
	worker := seedSwarmActor(t, db, "WorkerAct")
	if _, err := coord.InitSession(ctx, lead.SessionID, "", "native", "default", nil, nil); err != nil {
		t.Fatalf("InitSession lead: %v", err)
	}

	sub, err := bus.Subscribe(lead.SessionID, "")
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()

	svc, err := swarm.NewSwarmService(
		db,
		swarm.WithSwarmScheduler(sched),
		swarm.WithSwarmActivityPublisher(activityPub),
	)
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	readActivity := func() sessjournal.SessionActivitySSEPayload {
		t.Helper()
		readCtx, readCancel := context.WithTimeout(ctx, 2*time.Second)
		defer readCancel()
		item, ok := sub.Next(readCtx)
		if !ok || item.Event == nil {
			t.Fatal("timed out waiting for swarm session.activity SSE event")
		}
		if item.Event.Event != sse.EventSystemNotice {
			t.Fatalf("expected system.notice SSE event, got %s", item.Event.Event)
		}
		var p sessjournal.SessionActivitySSEPayload
		if uErr := json.Unmarshal(item.Event.Payload, &p); uErr != nil {
			t.Fatalf("unmarshal activity payload: %v", uErr)
		}
		return p
	}

	spawned, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:    worker.BotName,
			Title: "Implement terminal policy",
		},
		DispatchRun: true,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	spawnEv := readActivity()
	if spawnEv.Code != sessjournal.SessionActivityNoticeCode ||
		spawnEv.Metadata.ActivityID != "swarm:"+spawned.Task.ID ||
		spawnEv.Metadata.Domain != sessjournal.ActivityDomainSwarm ||
		spawnEv.Metadata.Verb != sessjournal.ActivityVerbSpawned ||
		spawnEv.Metadata.State != "running" ||
		spawnEv.Metadata.SubjectLabel != "WorkerAct" ||
		spawnEv.Metadata.TargetID != spawned.Target.SessionID {
		t.Fatalf("unexpected spawn activity event: %+v", spawnEv)
	}

	// Verify task prompt message injected into worker session is also auto-marked consumed.
	var workerPending int64
	if err := db.ReaderDB.WithContext(ctx).Model(&model.BotMessage{}).
		Where("dispatch_id = ? AND to_session_id = ? AND status != ?",
			spawned.Dispatch.ID, spawned.Target.SessionID, string(mailbox.BotMessageStatusConsumed)).
		Count(&workerPending).Error; err != nil {
		t.Fatalf("count worker unconsumed task msgs: %v", err)
	}
	if workerPending != 0 {
		t.Fatalf("expected spawned worker task message to be auto-consumed after scheduler injection, found %d non-consumed", workerPending)
	}

	doneSummary := "Policy enforced on all 4 engines"
	if _, err := svc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          spawned.Task.ID,
		DispatchID:      spawned.Dispatch.ID,
		CallerSessionID: spawned.Target.SessionID,
		CallerBotID:     worker.BotID,
		Status:          swarm.SwarmTaskCompleted,
		Summary:         &doneSummary,
	}); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	settledEv := readActivity()
	if settledEv.Metadata.ActivityID != spawnEv.Metadata.ActivityID ||
		settledEv.Metadata.State != "completed" ||
		!strings.Contains(settledEv.Metadata.Summary, "Policy enforced on all 4 engines") {
		t.Fatalf("unexpected settled swarm activity event: %+v", settledEv)
	}
}

func TestSwarmSpawnAndTerminalSettlementRecordWorkItemTimelineEvents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openSwarmTestDB(t)

	lead := seedSwarmActor(t, db, "LeadTimeline")
	worker := seedSwarmActor(t, db, "DevTimeline")

	wiSvc, err := workitem.NewService(db, "", nil)
	if err != nil {
		t.Fatalf("workitem.NewService: %v", err)
	}
	item, err := wiSvc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: lead.BotID,
		SessionID:  &lead.SessionID,
		Title:      "交付工作项自动动态",
		Status:     workitem.StatusInProgress,
	})
	if err != nil {
		t.Fatalf("CreateItem: %v", err)
	}

	svc, err := swarm.NewSwarmService(db)
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	// 1. Spawn linked subtask #1 -> completes cleanly (single dispatch entry, no duplicate share noise).
	sp1, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:         worker.BotName,
			Title:      "后端六类自动动态",
			WorkItemID: &item.ID,
		},
		DispatchRun: true,
	})
	if err != nil {
		t.Fatalf("Spawn #1: %v", err)
	}
	if _, err := svc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          sp1.Task.ID,
		DispatchID:      sp1.Dispatch.ID,
		CallerSessionID: sp1.Target.SessionID,
		CallerBotID:     worker.BotID,
		Status:          swarm.SwarmTaskCompleted,
	}); err != nil {
		t.Fatalf("Complete #1: %v", err)
	}

	// 2. Spawn linked subtask #2 -> settles as failed.
	sp2, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		SwarmID:              &sp1.Task.SwarmID,
		Spec: swarm.SpawnSpec{
			To:         worker.BotName,
			Title:      "端到端回归检查",
			WorkItemID: &item.ID,
		},
		DispatchRun: true,
	})
	if err != nil {
		t.Fatalf("Spawn #2: %v", err)
	}
	if _, err := svc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          sp2.Task.ID,
		DispatchID:      sp2.Dispatch.ID,
		CallerSessionID: sp2.Target.SessionID,
		CallerBotID:     worker.BotID,
		Status:          swarm.SwarmTaskFailed,
	}); err != nil {
		t.Fatalf("Fail #2: %v", err)
	}

	// 3. Spawn linked subtask #3 whose external worktree lease fails -> compensated as cancelled.
	wtID := "wt_cancel_369"
	projID := "proj_cancel_369"
	now := db.NowISO()
	if err := db.WriterDB.Create(&model.Project{
		ID: projID, Name: "CancelProj", RootPath: t.TempDir(), Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := db.WriterDB.Create(&model.Worktree{
		ID: wtID, ProjectID: projID, Path: t.TempDir(), Branch: "main",
		IsPrimary: 1, SleepState: "active", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed worktree: %v", err)
	}
	svcFailLease, err := swarm.NewSwarmService(db, swarm.WithSwarmWorktreePort(&failingSwarmLeasePort{failAcquire: true}))
	if err != nil {
		t.Fatalf("NewSwarmService failing lease: %v", err)
	}
	if _, err := svcFailLease.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		SwarmID:              &sp1.Task.SwarmID,
		Spec: swarm.SpawnSpec{
			To:           worker.BotName,
			Title:        "租约冲突回滚子任务",
			WorkItemID:   &item.ID,
			WorktreeID:   &wtID,
			WorktreeMode: swarm.WorktreeModeExistingExclusive,
		},
		DispatchRun: true,
	}); err == nil {
		t.Fatalf("expected external lease conflict error on spawn #3")
	}

	detail, err := wiSvc.GetItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetItem: %v", err)
	}
	var got []string
	for _, c := range detail.Comments {
		if c.AuthorKind == workitem.CommentAuthorSystem {
			got = append(got, c.Body)
		}
	}
	want := []string{
		"已派发子任务给 DevTimeline：后端六类自动动态",
		"子任务已完成（DevTimeline）：后端六类自动动态",
		"已派发子任务给 DevTimeline：端到端回归检查",
		"子任务失败（DevTimeline）：端到端回归检查",
		"已派发子任务给 DevTimeline：租约冲突回滚子任务",
		"子任务已取消（DevTimeline）：租约冲突回滚子任务",
	}
	if len(got) != len(want) {
		t.Fatalf("system comments len = %d, want %d: %#v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("system comment[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

type failingSwarmLeasePort struct {
	mu          sync.Mutex
	failAcquire bool
	acquireErr  error
	createCalls int
	lastMode    string
}

func (f *failingSwarmLeasePort) CreateChildWorktree(_ context.Context, _ string, _ *string, _, _ string) (string, error) {
	f.mu.Lock()
	f.createCalls++
	f.mu.Unlock()
	return "wt_child_unused", nil
}

func (f *failingSwarmLeasePort) AcquireLease(_ context.Context, _, _, _, mode string) error {
	f.mu.Lock()
	f.lastMode = mode
	fail := f.failAcquire
	err := f.acquireErr
	f.mu.Unlock()
	if fail {
		if err != nil {
			return err
		}
		return errno.Conflict.WithMessage("worktree lease conflict")
	}
	return nil
}

func (f *failingSwarmLeasePort) ReleaseDispatchLeases(_ context.Context, _ string) error {
	return nil
}

type stubModelPoolValidator struct {
	allowed map[string]map[string]bool
}

func (v stubModelPoolValidator) ValidateSessionModel(_ context.Context, harnessID, modelName string) error {
	if m, ok := v.allowed[harnessID]; ok && m[modelName] {
		return nil
	}
	return errno.ValidationError.WithMessage("model not in configured pool: " + harnessID + "/" + modelName)
}

type controllableRunCanceller struct {
	mu          sync.Mutex
	errToReturn error
	stopped     bool
	calls       int
}

func (c *controllableRunCanceller) CancelDispatchRun(_ context.Context, _, _, _ string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	return c.stopped, c.errToReturn
}

func TestDelegateNonGitExecutionAndArtifactHandles(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openSwarmTestDB(t)
	sched := &stubSwarmScheduler{}
	lead := seedSwarmActor(t, db, "LeadNonGit")
	analyst := seedSwarmActor(t, db, "AnalystNonGit")

	svc, err := swarm.NewSwarmService(db, swarm.WithSwarmScheduler(sched))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	// Default worktree_mode=none: succeeds with zero project/worktree configured.
	spawned, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:    "bot:" + analyst.BotName,
			Title: "Prepare competitive summary",
		},
		DispatchRun: true,
	})
	if err != nil {
		t.Fatalf("Spawn non-Git task: %v", err)
	}
	if spawned.Task.WorktreeID != nil {
		t.Fatalf("expected nil WorktreeID for default non-Git delegation, got %v", *spawned.Task.WorktreeID)
	}

	var leaseCount int64
	_ = db.ReaderDB.WithContext(ctx).Model(&model.WorktreeLease{}).Count(&leaseCount).Error
	if leaseCount != 0 {
		t.Fatalf("expected 0 worktree leases for non-Git task, got %d", leaseCount)
	}

	summary := "Summary drafted with source table"
	done, err := svc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          spawned.Task.ID,
		DispatchID:      spawned.Dispatch.ID,
		Status:          swarm.SwarmTaskCompleted,
		Summary:         &summary,
		CallerSessionID: spawned.Target.SessionID,
		CallerBotID:     analyst.BotID,
		Artifacts: []swarm.ArtifactHandle{
			{Kind: "file", Ref: "items/wi_1/artifacts/summary.md", Label: "Report"},
			{Kind: "url", Ref: "https://example.com/pr/42", Label: "Reference"},
		},
	})
	if err != nil {
		t.Fatalf("Complete with artifacts: %v", err)
	}
	var parsed struct {
		Summary   string                 `json:"summary"`
		Artifacts []swarm.ArtifactHandle `json:"artifacts"`
	}
	if err := json.Unmarshal(done.Task.Result, &parsed); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if parsed.Summary != summary || len(parsed.Artifacts) != 2 || parsed.Artifacts[0].Ref != "items/wi_1/artifacts/summary.md" {
		t.Fatalf("unexpected result payload: %+v", parsed)
	}
}

func TestDelegateSessionModelOverrideValidationAndBotDefaultIsolation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openSwarmTestDB(t)
	sched := &stubSwarmScheduler{}
	lead := seedSwarmActor(t, db, "LeadModel")
	worker := seedSwarmActor(t, db, "WorkerModel")

	validator := stubModelPoolValidator{
		allowed: map[string]map[string]bool{
			"claude": {"claude-sonnet-4-6": true},
			"native": {"gpt-5-mini": true},
		},
	}
	svc, err := swarm.NewSwarmService(db, swarm.WithSwarmScheduler(sched), swarm.WithSwarmModelValidator(validator))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	badModel := "unknown-model-999"
	if _, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:    worker.BotID,
			Title: "Invalid model check",
			Model: &badModel,
		},
		DispatchRun: true,
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected 422 VALIDATION_ERROR for unconfigured model, got %v", err)
	}

	overrideHarness := "claude"
	overrideModel := "claude-sonnet-4-6"
	overrideEffort := "high"
	spawned, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:             worker.BotID,
			Title:          "Model override task",
			HarnessID:      &overrideHarness,
			Model:          &overrideModel,
			ThinkingEffort: &overrideEffort,
		},
		DispatchRun: true,
	})
	if err != nil {
		t.Fatalf("Spawn with valid model override: %v", err)
	}

	// Session holds the override.
	sess, err := db.ReaderQuery.Session.WithContext(ctx).
		Where(db.ReaderQuery.Session.ID.Eq(spawned.Target.SessionID)).First()
	if err != nil {
		t.Fatalf("load session: %v", err)
	}
	if sess.HarnessID != overrideHarness ||
		sess.ModelOverride == nil || *sess.ModelOverride != overrideModel ||
		sess.EffortOverride == nil || *sess.EffortOverride != overrideEffort {
		t.Fatalf("expected session-level overrides persisted, got harness=%q model=%v effort=%v",
			sess.HarnessID, sess.ModelOverride, sess.EffortOverride)
	}

	// Target Bot global defaults MUST remain completely unchanged.
	botRow, err := db.ReaderQuery.Bot.WithContext(ctx).
		Where(db.ReaderQuery.Bot.ID.Eq(worker.BotID)).First()
	if err != nil {
		t.Fatalf("load bot: %v", err)
	}
	if botRow.DefaultHarnessID != "native" || botRow.DefaultModel != nil || botRow.DefaultEffort != "medium" {
		t.Fatalf("target bot defaults were mutated: harness=%q model=%v effort=%q",
			botRow.DefaultHarnessID, botRow.DefaultModel, botRow.DefaultEffort)
	}
}

func TestDelegateFollowupThreeTierSessionReuseVsFresh(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openSwarmTestDB(t)
	sched := &stubSwarmScheduler{activeBySess: make(map[string]string)}
	lead := seedSwarmActor(t, db, "LeadFollow")
	worker := seedSwarmActor(t, db, "WorkerFollow")

	svc, err := swarm.NewSwarmService(db, swarm.WithSwarmScheduler(sched))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	sp, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:    worker.BotID,
			Title: "Iterative analysis",
		},
		DispatchRun: true,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	origSID := sp.Target.SessionID
	firstDispID := sp.Dispatch.ID

	// Tier 1: live_reuse while session has an active run.
	sched.mu.Lock()
	sched.activeBySess[origSID] = "run_live_1"
	sched.mu.Unlock()
	inst1 := "Add latency breakdown"
	fu1, err := svc.Followup(ctx, swarm.FollowupTaskInput{
		TaskID:          sp.Task.ID,
		CallerSessionID: lead.SessionID,
		CallerBotID:     lead.BotID,
		Instruction:     &inst1,
		DispatchRun:     true,
	})
	if err != nil {
		t.Fatalf("Followup Tier 1: %v", err)
	}
	if fu1.SessionReuseMode != swarm.SessionReuseLive || fu1.Target.SessionID != origSID {
		t.Fatalf("expected live_reuse on %s, got mode=%s sid=%s", origSID, fu1.SessionReuseMode, fu1.Target.SessionID)
	}

	// Fencing check: stale first dispatch MUST be rejected with 409 STALE_DISPATCH.
	staleNote := "late arrival"
	if _, err := svc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          sp.Task.ID,
		DispatchID:      firstDispID,
		Status:          swarm.SwarmTaskCompleted,
		Summary:         &staleNote,
		CallerSessionID: origSID,
		CallerBotID:     worker.BotID,
	}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected 409 STALE_DISPATCH for superseded dispatch, got %v", err)
	}

	// Tier 2: dormant resumable session (native harness, no active run).
	sched.mu.Lock()
	delete(sched.activeBySess, origSID)
	sched.mu.Unlock()
	inst2 := "Include p99 chart"
	fu2, err := svc.Followup(ctx, swarm.FollowupTaskInput{
		TaskID:          sp.Task.ID,
		CallerSessionID: lead.SessionID,
		CallerBotID:     lead.BotID,
		Instruction:     &inst2,
		DispatchRun:     true,
	})
	if err != nil {
		t.Fatalf("Followup Tier 2: %v", err)
	}
	if fu2.SessionReuseMode != swarm.SessionReuseResumed || fu2.Target.SessionID != origSID {
		t.Fatalf("expected resumed on %s, got mode=%s sid=%s", origSID, fu2.SessionReuseMode, fu2.Target.SessionID)
	}

	// Complete dispatch 2 with summary + artifact so Tier 3 can inject handoff context.
	priorSummary := "Completed latency draft"
	if _, err := svc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          sp.Task.ID,
		DispatchID:      fu2.Dispatch.ID,
		Status:          swarm.SwarmTaskCompleted,
		Summary:         &priorSummary,
		Artifacts:       []swarm.ArtifactHandle{{Kind: "file", Ref: "items/wi_9/artifacts/latency.csv"}},
		CallerSessionID: origSID,
		CallerBotID:     worker.BotID,
	}); err != nil {
		t.Fatalf("Complete before Tier 3: %v", err)
	}

	// Simulate an external harness session whose harness_ref is missing/non-resumable -> Tier 3.
	if _, err := db.WriterQuery.Session.WithContext(ctx).
		Where(db.WriterQuery.Session.ID.Eq(origSID)).
		UpdateSimple(db.WriterQuery.Session.HarnessID.Value("codex"), db.WriterQuery.Session.HarnessRef.Null()); err != nil {
		t.Fatalf("make session non-resumable: %v", err)
	}
	inst3 := "Refine conclusions"
	fu3, err := svc.Followup(ctx, swarm.FollowupTaskInput{
		TaskID:          sp.Task.ID,
		CallerSessionID: lead.SessionID,
		CallerBotID:     lead.BotID,
		Instruction:     &inst3,
		DispatchRun:     true,
	})
	if err != nil {
		t.Fatalf("Followup Tier 3: %v", err)
	}
	if fu3.SessionReuseMode != swarm.SessionReuseFreshWithHandoff || fu3.Target.SessionID == origSID {
		t.Fatalf("expected fresh_with_handoff on new session, got mode=%s sid=%s", fu3.SessionReuseMode, fu3.Target.SessionID)
	}
	tier3Prompt := sched.lastSubmission().Text
	if !strings.Contains(tier3Prompt, priorSummary) || !strings.Contains(tier3Prompt, "items/wi_9/artifacts/latency.csv") || !strings.Contains(tier3Prompt, inst3) {
		t.Fatalf("expected Tier 3 fallback prompt to inject prior summary, artifact, and new instruction; got:\n%s", tier3Prompt)
	}

	// Explicit --fresh -> brand-new blank session.
	inst4 := "Start over cleanly"
	fu4, err := svc.Followup(ctx, swarm.FollowupTaskInput{
		TaskID:          sp.Task.ID,
		CallerSessionID: lead.SessionID,
		CallerBotID:     lead.BotID,
		Instruction:     &inst4,
		Fresh:           true,
		DispatchRun:     true,
	})
	if err != nil {
		t.Fatalf("Followup --fresh: %v", err)
	}
	if fu4.SessionReuseMode != swarm.SessionReuseFreshBlank || fu4.Target.SessionID == fu3.Target.SessionID {
		t.Fatalf("expected fresh_blank on brand-new session, got mode=%s sid=%s", fu4.SessionReuseMode, fu4.Target.SessionID)
	}
}

func TestDelegateStrongCancelPropagatesStopUnknownAndRetainsLease(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openSwarmTestDB(t)
	sched := &stubSwarmScheduler{}
	canceller := &controllableRunCanceller{errToReturn: scheduler.ErrStopUnknown}
	lead := seedSwarmActor(t, db, "LeadCancel")
	worker := seedSwarmActor(t, db, "WorkerCancel")

	now := db.NowISO()
	projID, wtID := "proj_cancel_su", "wt_cancel_su"
	_ = db.WriterDB.Create(&model.Project{ID: projID, Name: "P", RootPath: t.TempDir(), Revision: 1, CreatedAt: now, UpdatedAt: now}).Error
	_ = db.WriterDB.Create(&model.Worktree{ID: wtID, ProjectID: projID, Path: t.TempDir(), Branch: "main", Revision: 1, CreatedAt: now, UpdatedAt: now}).Error

	ewSvc, err := eventwait.NewService(db, eventwait.WithScheduler(sched))
	if err != nil {
		t.Fatalf("eventwait.NewService: %v", err)
	}
	svc, err := swarm.NewSwarmService(db,
		swarm.WithSwarmScheduler(sched),
		swarm.WithSwarmRunCanceller(canceller),
		swarm.WithSwarmEventWaits(ewSvc),
	)
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	sp, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		WaitTimeout:          5 * time.Minute,
		Spec: swarm.SpawnSpec{
			To:           worker.BotID,
			Title:        "Long build",
			WorktreeID:   &wtID,
			WorktreeMode: swarm.WorktreeModeExistingExclusive,
		},
		DispatchRun: true,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	// 1. Cancel when process exit cannot be confirmed MUST return STOP_UNKNOWN
	//    and retain both worktree_leases and running status (never 200 OK).
	_, err = svc.Cancel(ctx, swarm.CancelTaskInput{
		TaskID:          sp.Task.ID,
		CallerSessionID: lead.SessionID,
		CallerBotID:     lead.BotID,
	})
	if !errors.Is(err, scheduler.ErrStopUnknown) {
		t.Fatalf("expected STOP_UNKNOWN when canceller fails, got %v", err)
	}
	var leaseCnt int64
	_ = db.ReaderDB.WithContext(ctx).Model(&model.WorktreeLease{}).Where("holder_dispatch_id = ?", sp.Dispatch.ID).Count(&leaseCnt).Error
	if leaseCnt != 1 {
		t.Fatalf("expected worktree lease retained on STOP_UNKNOWN, got %d", leaseCnt)
	}

	// 2. Once canceller confirms exit, retry Cancel succeeds, releases lease, and voids event_wait.
	canceller.mu.Lock()
	canceller.errToReturn = nil
	canceller.stopped = true
	canceller.mu.Unlock()

	cancelRes, err := svc.Cancel(ctx, swarm.CancelTaskInput{
		TaskID:          sp.Task.ID,
		CallerSessionID: lead.SessionID,
		CallerBotID:     lead.BotID,
	})
	if err != nil || cancelRes.Status != swarm.SwarmTaskCancelled || !cancelRes.RunCancelled {
		t.Fatalf("expected clean Cancel after confirmed stop, got res=%+v err=%v", cancelRes, err)
	}
	_ = db.ReaderDB.WithContext(ctx).Model(&model.WorktreeLease{}).Where("holder_dispatch_id = ?", sp.Dispatch.ID).Count(&leaseCnt).Error
	if leaseCnt != 0 {
		t.Fatalf("expected worktree lease deleted after confirmed Cancel, got %d", leaseCnt)
	}
	waits, err := ewSvc.List(ctx, eventwait.ListInput{MatchRefID: &sp.Dispatch.ID})
	if err != nil || len(waits) != 1 || waits[0].State != eventwait.WaitStateResolvedByEvent {
		t.Fatalf("expected armed event_wait atomically resolved on Cancel, got %+v (err=%v)", waits, err)
	}
}

func TestDelegateEventWaitAtomicDedupAndOwnerChildSessionSilence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openSwarmTestDB(t)
	sched := &stubSwarmScheduler{}
	lead := seedSwarmActor(t, db, "LeadEW")
	worker := seedSwarmActor(t, db, "WorkerEW")

	ewSvc, err := eventwait.NewService(db, eventwait.WithScheduler(sched))
	if err != nil {
		t.Fatalf("eventwait.NewService: %v", err)
	}
	svc, err := swarm.NewSwarmService(db,
		swarm.WithSwarmScheduler(sched),
		swarm.WithSwarmEventWaits(ewSvc),
	)
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	sp, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		WaitTimeout:          10 * time.Minute,
		Spec: swarm.SpawnSpec{
			To:    worker.BotID,
			Title: "Background research",
		},
		DispatchRun: true,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if sp.EventWaitID == nil || *sp.EventWaitID == "" {
		t.Fatal("expected EventWaitID armed when WaitTimeout > 0")
	}

	// Simulate Owner chatting directly inside the child delegation session
	// (a user-triggered run completes there): MUST NOT wake parent/coordinator
	// and MUST NOT resolve the active delegate_settled event_wait.
	now := db.NowISO()
	if err := db.WriterQuery.Run.WithContext(ctx).Create(&model.Run{
		ID: "run_owner_chat_1", SessionID: sp.Target.SessionID, BotID: worker.BotID,
		HarnessID: "native", Status: "completed", TriggerKind: "user", CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed owner chat run: %v", err)
	}
	swmID := sp.Task.SwarmID
	st, err := svc.Status(ctx, swarm.StatusInput{SwarmID: &swmID, CallerSessionID: lead.SessionID})
	if err != nil || len(st.Tasks) != 1 || st.Tasks[0].Status != swarm.SwarmTaskRunning {
		t.Fatalf("expected task to stay running after owner child chat, got %+v (err=%v)", st, err)
	}
	if sched.count() != 1 {
		t.Fatalf("expected 0 parent wakeups from owner child-session chat, got total submissions=%d", sched.count())
	}

	// Early Complete atomically resolves event_wait and wakes coordinator ONCE (zero double-wake).
	doneText := "Research complete"
	if _, err := svc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          sp.Task.ID,
		DispatchID:      sp.Dispatch.ID,
		Status:          swarm.SwarmTaskCompleted,
		Summary:         &doneText,
		CallerSessionID: sp.Target.SessionID,
		CallerBotID:     worker.BotID,
	}); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if sched.count() != 2 {
		t.Fatalf("expected exactly 1 coordinator wake (no double-wake from event_wait + notify), got total submissions=%d", sched.count())
	}

	// Sweeping past the 10-minute deadline MUST fire 0 timeout wakes because the alarm was voided atomically.
	fired, err := ewSvc.SweepDueTimeouts(ctx, time.Now().UTC().Add(20*time.Minute))
	if err != nil {
		t.Fatalf("SweepDueTimeouts: %v", err)
	}
	if fired != 0 || sched.count() != 2 {
		t.Fatalf("expected 0 timeout wakes after early settlement, got fired=%d subs=%d", fired, sched.count())
	}
}

func TestWorktreeLeaseFailureCancelsOrphanEventWait(t *testing.T) {
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	lead := seedSwarmActor(t, db, "LeadLeaseComp")
	worker := seedSwarmActor(t, db, "WorkerLeaseComp")
	now := db.NowISO()
	projID := constants.MustNewPrefixedID(constants.PrefixProject)
	wtID := constants.MustNewPrefixedID(constants.PrefixWorktree)
	if err := db.WriterQuery.Project.WithContext(ctx).Create(&model.Project{
		ID: projID, Name: "LeaseProj", RootPath: t.TempDir(), CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := db.WriterQuery.Worktree.WithContext(ctx).Create(&model.Worktree{
		ID: wtID, ProjectID: projID, Branch: "dev", Path: t.TempDir(),
		IsPrimary: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed worktree: %v", err)
	}

	sched := &stubSwarmScheduler{}
	ewSvc, err := eventwait.NewService(db, eventwait.WithScheduler(sched))
	if err != nil {
		t.Fatalf("eventwait.NewService: %v", err)
	}
	wtPort := &failingSwarmLeasePort{failAcquire: true}
	svc, err := swarm.NewSwarmService(
		db,
		swarm.WithSwarmScheduler(sched),
		swarm.WithSwarmWorktreePort(wtPort),
		swarm.WithSwarmEventWaits(ewSvc),
	)
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	// 1. Spawn lease failure must cancel the armed event_wait so deadline sweep wakes nobody.
	if _, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:           worker.BotName,
			Title:        "Spawn lease fail",
			WorktreeID:   &wtID,
			WorktreeMode: swarm.WorktreeModeExistingExclusive,
		},
		WaitTimeout: 5 * time.Minute,
		DispatchRun: true,
	}); err == nil {
		t.Fatal("expected Spawn to fail on AcquireLease conflict")
	}

	waits, err := ewSvc.List(ctx, eventwait.ListInput{TargetBotID: &lead.BotID})
	if err != nil || len(waits) != 1 || waits[0].State != eventwait.WaitStateCancelled {
		t.Fatalf("expected spawn orphan event_wait cancelled, got %+v err=%v", waits, err)
	}
	if fired, sErr := ewSvc.SweepDueTimeouts(ctx, time.Now().UTC().Add(10*time.Minute)); sErr != nil || fired != 0 || sched.count() != 0 {
		t.Fatalf("expected 0 timeout wakes after spawn compensation, got fired=%d subs=%d err=%v", fired, sched.count(), sErr)
	}

	// 2. Followup lease failure must cancel its newly armed event_wait and restore prior task state.
	wtPort.failAcquire = false
	sp, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:           worker.BotName,
			Title:        "Followup lease fail",
			WorktreeID:   &wtID,
			WorktreeMode: swarm.WorktreeModeExistingExclusive,
		},
		DispatchRun: true,
	})
	if err != nil {
		t.Fatalf("initial Spawn: %v", err)
	}
	beforeSubs := sched.count()

	wtPort.failAcquire = true
	instr := "retry on busy worktree"
	if _, err := svc.Followup(ctx, swarm.FollowupTaskInput{
		TaskID:          sp.Task.ID,
		CallerSessionID: lead.SessionID,
		CallerBotID:     lead.BotID,
		To:              worker.BotName,
		Instruction:     &instr,
		WaitTimeout:     5 * time.Minute,
	}); err == nil {
		t.Fatal("expected Followup to fail on AcquireLease conflict")
	}

	waits2, err := ewSvc.List(ctx, eventwait.ListInput{TargetBotID: &lead.BotID})
	if err != nil || len(waits2) != 2 {
		t.Fatalf("expected 2 total event_waits (both cancelled), got %+v err=%v", waits2, err)
	}
	for _, w := range waits2 {
		if w.State != eventwait.WaitStateCancelled {
			t.Fatalf("expected all compensated event_waits to be cancelled, got %+v", w)
		}
	}
	if fired, sErr := ewSvc.SweepDueTimeouts(ctx, time.Now().UTC().Add(10*time.Minute)); sErr != nil || fired != 0 || sched.count() != beforeSubs {
		t.Fatalf("expected 0 timeout wakes after followup compensation, got fired=%d subs=%d (want %d) err=%v", fired, sched.count(), beforeSubs, sErr)
	}
}

func TestValidateSessionOverridesRejectsInvalidHarnessAndThinkingWithoutModel(t *testing.T) {
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	lead := seedSwarmActor(t, db, "LeadOverrides")
	worker := seedSwarmActor(t, db, "WorkerOverrides")
	svc, err := swarm.NewSwarmService(db, swarm.WithSwarmScheduler(&stubSwarmScheduler{}))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	badHarness := "unknown_engine"
	if _, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:        worker.BotName,
			Title:     "Bad harness without model",
			HarnessID: &badHarness,
		},
		DispatchRun: true,
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for invalid harness without model, got %v", err)
	}

	badThinking := "turbo_max"
	if _, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:             worker.BotName,
			Title:          "Bad thinking without model",
			ThinkingEffort: &badThinking,
		},
		DispatchRun: true,
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for invalid thinking_effort without model, got %v", err)
	}

	// Verify Followup also validates harness_id and thinking_effort without model.
	sp, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:    worker.BotName,
			Title: "Valid baseline task",
		},
		DispatchRun: true,
	})
	if err != nil {
		t.Fatalf("baseline Spawn: %v", err)
	}
	if _, err := svc.Followup(ctx, swarm.FollowupTaskInput{
		TaskID:          sp.Task.ID,
		CallerSessionID: lead.SessionID,
		CallerBotID:     lead.BotID,
		To:              worker.BotName,
		HarnessID:       &badHarness,
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected Followup ValidationError for invalid harness without model, got %v", err)
	}
	if _, err := svc.Followup(ctx, swarm.FollowupTaskInput{
		TaskID:          sp.Task.ID,
		CallerSessionID: lead.SessionID,
		CallerBotID:     lead.BotID,
		To:              worker.BotName,
		ThinkingEffort:  &badThinking,
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected Followup ValidationError for invalid thinking_effort without model, got %v", err)
	}
}

func TestSwarmCompleteTraceparentFallbackWhenNoInboundHeader(t *testing.T) {
	ctx := context.Background()
	prevTP := otel.GetTracerProvider()
	prevProp := otel.GetTextMapPropagator()
	memExp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(memExp))
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(tracer.NewW3CPropagator())
	t.Cleanup(func() {
		_ = tp.Shutdown(context.Background())
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
	})

	db := openSwarmTestDB(t)
	sched := &stubSwarmScheduler{}
	lead := seedSwarmActor(t, db, "LeadTrace")
	worker := seedSwarmActor(t, db, "WorkerTrace")

	svc, err := swarm.NewSwarmService(db, swarm.WithSwarmScheduler(sched))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	// 1. Spawn task under Coordinator's trace so delegation_dispatches.traceparent is recorded.
	coordCtx, coordSpan := tracer.StartSpan(ctx, "coordinator.root")
	coordTP, _ := tracer.InjectTraceHeaders(coordCtx)
	sp1, err := svc.Spawn(coordCtx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Traceparent:          &coordTP,
		Spec: swarm.SpawnSpec{
			To:    worker.BotName,
			Title: "Trace fallback task",
		},
		DispatchRun: true,
	})
	coordSpan.End()
	if err != nil {
		t.Fatalf("Spawn #1: %v", err)
	}

	// Complete with a brand-new LOCAL root span (simulating an HTTP server span
	// with NO inbound Traceparent header): MUST fall back to dispRow.Traceparent.
	localHTTPCtx, localHTTPSpan := tracer.StartSpan(ctx, "http.no_inbound_traceparent")
	summary1 := "done without inbound header"
	if _, err := svc.Complete(localHTTPCtx, swarm.CompleteTaskInput{
		TaskID:          sp1.Task.ID,
		DispatchID:      sp1.Dispatch.ID,
		CallerSessionID: sp1.Target.SessionID,
		CallerBotID:     worker.BotID,
		Status:          swarm.SwarmTaskCompleted,
		Summary:         &summary1,
	}); err != nil {
		t.Fatalf("Complete #1: %v", err)
	}
	localHTTPSpan.End()

	sub1 := sched.lastSubmission()
	if sub1.Traceparent == nil || *sub1.Traceparent != coordTP {
		got := "<nil>"
		if sub1.Traceparent != nil {
			got = *sub1.Traceparent
		}
		t.Fatalf("expected coordinator notification to fall back to dispatch traceparent %q, got %q", coordTP, got)
	}

	// 2. Spawn another task and complete WITH an inbound remote parent header:
	// MUST prefer the inbound propagated span over dispRow.Traceparent.
	coordCtx2, coordSpan2 := tracer.StartSpan(ctx, "coordinator.root.2")
	coordTP2, _ := tracer.InjectTraceHeaders(coordCtx2)
	sp2, err := svc.Spawn(coordCtx2, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Traceparent:          &coordTP2,
		Spec: swarm.SpawnSpec{
			To:    worker.BotName,
			Title: "Trace inbound header task",
		},
		DispatchRun: true,
	})
	coordSpan2.End()
	if err != nil {
		t.Fatalf("Spawn #2: %v", err)
	}

	remoteParentCtx, remoteParentSpan := tracer.StartSpan(ctx, "worker.caller")
	inboundHeaderTP, _ := tracer.InjectTraceHeaders(remoteParentCtx)
	remoteParentSpan.End()

	extractedCtx := tracer.ExtractTraceContext(ctx, inboundHeaderTP, "")
	inboundHTTPCtx, inboundHTTPSpan := tracer.StartSpan(extractedCtx, "http.with_inbound_traceparent")
	expectedInboundTP, _ := tracer.InjectTraceHeaders(inboundHTTPCtx)
	summary2 := "done with inbound header"
	if _, err := svc.Complete(inboundHTTPCtx, swarm.CompleteTaskInput{
		TaskID:          sp2.Task.ID,
		DispatchID:      sp2.Dispatch.ID,
		CallerSessionID: sp2.Target.SessionID,
		CallerBotID:     worker.BotID,
		Status:          swarm.SwarmTaskCompleted,
		Summary:         &summary2,
	}); err != nil {
		t.Fatalf("Complete #2: %v", err)
	}
	inboundHTTPSpan.End()

	sub2 := sched.lastSubmission()
	if sub2.Traceparent == nil || *sub2.Traceparent != expectedInboundTP {
		got := "<nil>"
		if sub2.Traceparent != nil {
			got = *sub2.Traceparent
		}
		t.Fatalf("expected coordinator notification to prefer inbound traceparent %q, got %q", expectedInboundTP, got)
	}
}

func TestFollowupSessionSwitchCancelsPriorRunAndPreservesReadOnlyLeaseMode(t *testing.T) {
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	lead := seedSwarmActor(t, db, "LeadFU")
	workerA := seedSwarmActor(t, db, "WorkerFUA")
	workerB := seedSwarmActor(t, db, "WorkerFUB")

	now := db.NowISO()
	projID := constants.MustNewPrefixedID(constants.PrefixProject)
	wtID := constants.MustNewPrefixedID(constants.PrefixWorktree)
	if err := db.WriterQuery.Project.WithContext(ctx).Create(&model.Project{
		ID: projID, Name: "ReadonlyProj", RootPath: t.TempDir(), CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := db.WriterQuery.Worktree.WithContext(ctx).Create(&model.Worktree{
		ID: wtID, ProjectID: projID, Branch: "dev", Path: t.TempDir(),
		IsPrimary: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed worktree: %v", err)
	}

	sched := &stubSwarmScheduler{}
	canceller := &controllableRunCanceller{stopped: true}
	wtPort := &failingSwarmLeasePort{failAcquire: false}
	svc, err := swarm.NewSwarmService(
		db,
		swarm.WithSwarmScheduler(sched),
		swarm.WithSwarmRunCanceller(canceller),
		swarm.WithSwarmWorktreePort(wtPort),
	)
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	// 1. Spawn a shared_readonly task on wtID.
	sp1, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:           workerA.BotName,
			Title:        "Readonly review A",
			WorktreeID:   &wtID,
			WorktreeMode: swarm.WorktreeModeExistingSharedReadonly,
		},
		DispatchRun: true,
	})
	if err != nil {
		t.Fatalf("Spawn readonly A: %v", err)
	}

	// 2. If CancelDispatchRun fails with ErrStopUnknown during Fresh session switch,
	//    Followup MUST fail closed and leave prior dispatch running.
	canceller.mu.Lock()
	canceller.errToReturn = scheduler.ErrStopUnknown
	canceller.mu.Unlock()
	instrFail := "Switch session while stop fails"
	if _, err := svc.Followup(ctx, swarm.FollowupTaskInput{
		TaskID:          sp1.Task.ID,
		CallerSessionID: lead.SessionID,
		CallerBotID:     lead.BotID,
		Instruction:     &instrFail,
		Fresh:           true,
		DispatchRun:     true,
	}); err == nil {
		t.Fatal("expected Followup(Fresh=true) to fail closed when CancelDispatchRun returns ErrStopUnknown")
	}

	// 3. When CancelDispatchRun succeeds, Followup(Fresh=true) cancels prior
	//    dispatch AND preserves shared_readonly lease mode so a sibling readonly
	//    worker can still share wtID concurrently!
	canceller.mu.Lock()
	canceller.errToReturn = nil
	canceller.calls = 0
	canceller.mu.Unlock()

	instrOK := "Re-check in fresh session"
	fu, err := svc.Followup(ctx, swarm.FollowupTaskInput{
		TaskID:          sp1.Task.ID,
		CallerSessionID: lead.SessionID,
		CallerBotID:     lead.BotID,
		Instruction:     &instrOK,
		Fresh:           true,
		DispatchRun:     true,
	})
	if err != nil {
		t.Fatalf("Followup(Fresh=true): %v", err)
	}
	canceller.mu.Lock()
	cancelCalls := canceller.calls
	canceller.mu.Unlock()
	if cancelCalls != 1 {
		t.Fatalf("expected CancelDispatchRun called once on session switch, got %d", cancelCalls)
	}
	wtPort.mu.Lock()
	gotMode := wtPort.lastMode
	wtPort.mu.Unlock()
	if gotMode != "shared_readonly" {
		t.Fatalf("Followup overwrote lease mode: got %q want shared_readonly", gotMode)
	}

	// Sibling shared_readonly task on the same wtID MUST succeed (no exclusive lock regression).
	if _, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		SwarmID:              &sp1.Task.SwarmID,
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:           workerB.BotName,
			Title:        "Readonly review B",
			WorktreeID:   &wtID,
			WorktreeMode: swarm.WorktreeModeExistingSharedReadonly,
		},
		DispatchRun: false,
	}); err != nil {
		t.Fatalf("sibling shared_readonly Spawn failed after Followup (lease mode likely degraded to exclusive): %v", err)
	}
	if fu.Dispatch.SessionID == sp1.Dispatch.SessionID {
		t.Fatalf("expected new session on Fresh=true followup, still %s", fu.Dispatch.SessionID)
	}
}

func TestSpawnInvalidMaxAttemptsPreValidatedBeforeWorktreeCreation(t *testing.T) {
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	lead := seedSwarmActor(t, db, "LeadPreval")
	worker := seedSwarmActor(t, db, "WorkerPreval")
	now := db.NowISO()
	projID := constants.MustNewPrefixedID(constants.PrefixProject)
	if err := db.WriterQuery.Project.WithContext(ctx).Create(&model.Project{
		ID: projID, Name: "PrevalProj", RootPath: t.TempDir(), CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if _, err := db.WriterQuery.Session.WithContext(ctx).
		Where(db.WriterQuery.Session.ID.Eq(lead.SessionID)).
		UpdateSimple(db.WriterQuery.Session.ProjectID.Value(projID)); err != nil {
		t.Fatalf("bind lead session project: %v", err)
	}

	wtPort := &failingSwarmLeasePort{}
	svc, err := swarm.NewSwarmService(db, swarm.WithSwarmWorktreePort(wtPort))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	var beforeSessions int64
	_ = db.ReaderDB.WithContext(ctx).Model(&model.Session{}).Count(&beforeSessions).Error

	_, err = svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:           worker.BotName,
			Title:        "Invalid attempts",
			MaxAttempts:  99,
			WorktreeMode: swarm.WorktreeModeNewChild,
		},
	})
	if !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected 422 ValidationError for max_attempts=99, got %v", err)
	}
	wtPort.mu.Lock()
	creates := wtPort.createCalls
	wtPort.mu.Unlock()
	if creates != 0 {
		t.Fatalf("CreateChildWorktree called %d times on invalid max_attempts, want 0", creates)
	}
	var afterSessions int64
	_ = db.ReaderDB.WithContext(ctx).Model(&model.Session{}).Count(&afterSessions).Error
	if afterSessions != beforeSessions {
		t.Fatalf("orphan sessions created on invalid max_attempts: before=%d after=%d", beforeSessions, afterSessions)
	}
}

func TestCompleteRejectsUnknownAndCrossTaskDispatchWithoutLeakingActiveID(t *testing.T) {
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	lead := seedSwarmActor(t, db, "LeadLeak")
	workerA := seedSwarmActor(t, db, "WorkerLeakA")
	workerB := seedSwarmActor(t, db, "WorkerLeakB")
	svc, err := swarm.NewSwarmService(db, swarm.WithSwarmScheduler(&stubSwarmScheduler{}))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	spA, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID, CoordinatorBotID: lead.BotID,
		Spec: swarm.SpawnSpec{To: workerA.BotName, Title: "Victim task A"},
	})
	if err != nil {
		t.Fatalf("Spawn A: %v", err)
	}
	spB, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		SwarmID: &spA.Task.SwarmID, CoordinatorSessionID: lead.SessionID, CoordinatorBotID: lead.BotID,
		Spec: swarm.SpawnSpec{To: workerB.BotName, Title: "Attacker task B"},
	})
	if err != nil {
		t.Fatalf("Spawn B: %v", err)
	}

	assertNoActiveIDLeak := func(label string, gotErr error, wantSentinel error) {
		t.Helper()
		if !errors.Is(gotErr, wantSentinel) {
			t.Fatalf("%s: got %v, want %v", label, gotErr, wantSentinel)
		}
		if strings.Contains(gotErr.Error(), spA.Dispatch.ID) {
			t.Fatalf("%s leaked victim active_dispatch_id %q in error string: %v", label, spA.Dispatch.ID, gotErr)
		}
		if eno, ok := errno.AsError(gotErr); ok {
			for k, v := range eno.Details() {
				if strings.Contains(v, spA.Dispatch.ID) {
					t.Fatalf("%s leaked victim active_dispatch_id %q in detail[%q]=%q", label, spA.Dispatch.ID, k, v)
				}
			}
		}
	}

	// 1. Unknown dispatch_id targeting victim task A -> 404 NotFound, zero active_dispatch_id leak.
	_, errUnknown := svc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          spA.Task.ID,
		DispatchID:      "sdisp_nonexistent_probe",
		CallerSessionID: workerB.SessionID,
		CallerBotID:     workerB.BotID,
		Status:          swarm.SwarmTaskCompleted,
	})
	assertNoActiveIDLeak("unknown_dispatch", errUnknown, errno.NotFound)

	// 2. Valid dispatch_id belonging to task B used against task A -> 403 AuthForbidden, zero leak.
	_, errCross := svc.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:          spA.Task.ID,
		DispatchID:      spB.Dispatch.ID,
		CallerSessionID: spB.Target.SessionID,
		CallerBotID:     workerB.BotID,
		Status:          swarm.SwarmTaskCompleted,
	})
	assertNoActiveIDLeak("cross_task_dispatch", errCross, errno.AuthForbidden)
}

func TestRecoverOrphanRunningTasksNotifiesCoordinator(t *testing.T) {
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	lead := seedSwarmActor(t, db, "LeadOrphanNotify")
	worker := seedSwarmActor(t, db, "WorkerOrphanNotify")
	sched := &stubSwarmScheduler{}
	svc, err := swarm.NewSwarmService(db, swarm.WithSwarmScheduler(sched))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	sp, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec:                 swarm.SpawnSpec{To: worker.BotName, Title: "Orphan crash task"},
		DispatchRun:          true,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	// Mark the run row terminal in SQLite while leaving task/dispatch running (simulates server restart).
	now := db.NowISO()
	runID := "run_dead_orphan_1"
	if err := db.WriterQuery.Run.WithContext(ctx).Create(&model.Run{
		ID:          runID,
		SessionID:   sp.Target.SessionID,
		BotID:       worker.BotID,
		HarnessID:   "native",
		TriggerKind: "delegation",
		Status:      "failed",
		Priority:    100,
		CreatedAt:   now,
		EndedAt:     &now,
	}); err != nil {
		t.Fatalf("seed dead run: %v", err)
	}
	if _, err := db.WriterQuery.DelegationDispatch.WithContext(ctx).
		Where(db.WriterQuery.DelegationDispatch.ID.Eq(sp.Dispatch.ID)).
		UpdateSimple(db.WriterQuery.DelegationDispatch.RunID.Value(runID)); err != nil {
		t.Fatalf("attach dead run to dispatch: %v", err)
	}

	beforeSubs := sched.count()
	recovered, err := svc.RecoverOrphanRunningTasks(ctx)
	if err != nil {
		t.Fatalf("RecoverOrphanRunningTasks: %v", err)
	}
	if len(recovered) != 1 || recovered[0] != sp.Task.ID {
		t.Fatalf("expected 1 recovered orphan task (%s), got %+v", sp.Task.ID, recovered)
	}
	if sched.count() <= beforeSubs {
		t.Fatalf("expected RecoverOrphanRunningTasks to notify coordinator session, subs stayed at %d", sched.count())
	}
	lastSub := sched.lastSubmission()
	if lastSub.SessionID != lead.SessionID || !strings.Contains(lastSub.Text, sp.Task.ID) {
		t.Fatalf("unexpected coordinator orphan wake: session=%s text=%q", lastSub.SessionID, lastSub.Text)
	}
}
