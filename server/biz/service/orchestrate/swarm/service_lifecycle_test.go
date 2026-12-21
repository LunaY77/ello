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

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/constants"
)

type swarmTestActor struct {
	BotID     string
	BotName   string
	SessionID string
}

type stubSwarmScheduler struct {
	mu          sync.Mutex
	submissions []ports.RunSubmissionRequest
}

func (s *stubSwarmScheduler) SubmitMessage(_ context.Context, req ports.RunSubmissionRequest) (ports.RunSubmissionResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.submissions = append(s.submissions, req)
	// Return nil RunID to avoid FK constraint against nonexistent runs table rows in unit tests.
	return ports.RunSubmissionResult{Disposition: "started"}, nil
}

func (s *stubSwarmScheduler) IsRunActive(_ string) bool   { return false }
func (s *stubSwarmScheduler) ActiveRunID(_ string) string { return "" }
func (s *stubSwarmScheduler) ReleaseLLMSlot(_ context.Context, _, _, _, _ string) error {
	return nil
}

func (s *stubSwarmScheduler) ReacquireLLMSlot(_ context.Context, _, _ string, _ int) error {
	return nil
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

func seedSwarmActor(t *testing.T, db *dal.DBPair, name, toolsConfigJSON string) swarmTestActor {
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
	if strings.TrimSpace(toolsConfigJSON) == "" {
		toolsConfigJSON = "{}"
	}
	now := db.NowISO()
	err = db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if cErr := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID:               botID,
			Name:             name,
			NameKey:          strings.ToLower(name),
			DefaultHarnessID: "native",
			ToolsConfigJSON:  toolsConfigJSON,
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

func TestSwarmSpawnPreflightTerminalDisabledAndAllowOptIn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openSwarmTestDB(t)
	sched := &stubSwarmScheduler{}

	lead := seedSwarmActor(t, db, "LeadBot", `{"terminal":true}`)
	chatOnly := seedSwarmActor(t, db, "ChatOnlyBot", `{"terminal":false}`)

	svc, err := swarm.NewSwarmService(db, swarm.WithSwarmScheduler(sched))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}

	var beforeSessions int64
	if err := db.ReaderDB.WithContext(ctx).Model(&model.Session{}).Count(&beforeSessions).Error; err != nil {
		t.Fatalf("count sessions: %v", err)
	}

	// 1. Spawning a terminal=false Bot without allow_no_terminal fails preflight with 422 SWARM_TARGET_TERMINAL_DISABLED.
	_, err = svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:    "ChatOnlyBot",
			Title: "Run go test",
		},
		DispatchRun: true,
	})
	if !errors.Is(err, swarm.ErrSwarmTargetTerminalDisabled) {
		t.Fatalf("expected 422 SWARM_TARGET_TERMINAL_DISABLED, got %v", err)
	}

	// Verify zero orphan delegation sessions, swarm_tasks, or swarm_dispatches were created.
	var afterSessions, taskCount, dispatchCount int64
	_ = db.ReaderDB.WithContext(ctx).Model(&model.Session{}).Count(&afterSessions).Error
	_ = db.ReaderDB.WithContext(ctx).Model(&model.SwarmTask{}).Count(&taskCount).Error
	_ = db.ReaderDB.WithContext(ctx).Model(&model.SwarmDispatch{}).Count(&dispatchCount).Error
	if afterSessions != beforeSessions || taskCount != 0 || dispatchCount != 0 {
		t.Fatalf("preflight rejection leaked rows: sessions %d->%d tasks=%d dispatches=%d", beforeSessions, afterSessions, taskCount, dispatchCount)
	}

	// 2. Explicit opt-in via spec.allow_no_terminal=true succeeds.
	spawned, err := svc.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: lead.SessionID,
		CoordinatorBotID:     lead.BotID,
		Spec: swarm.SpawnSpec{
			To:    chatOnly.BotID,
			Title: "Summarize specification",
			Spec:  json.RawMessage(`{"allow_no_terminal":true}`),
		},
		DispatchRun: true,
	})
	if err != nil {
		t.Fatalf("Spawn with allow_no_terminal=true failed: %v", err)
	}
	if spawned.Task.AssignedBotID == nil || *spawned.Task.AssignedBotID != chatOnly.BotID {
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

	lead := seedSwarmActor(t, db, "LeadLifecycle", `{"terminal":true}`)
	worker := seedSwarmActor(t, db, "WorkerLifecycle", `{"terminal":true}`)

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
		Where("swarm_id = ? AND to_session_id = ? AND status = ? AND delivered_at IS NOT NULL AND consumed_at IS NOT NULL",
			swarmID, lead.SessionID, string(mailbox.BotMessageStatusConsumed)).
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

	lead := seedSwarmActor(t, db, "LeadAct", `{"terminal":true}`)
	worker := seedSwarmActor(t, db, "WorkerAct", `{"terminal":true}`)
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
		Where("swarm_id = ? AND to_session_id = ? AND status != ?",
			spawned.Task.SwarmID, spawned.Target.SessionID, string(mailbox.BotMessageStatusConsumed)).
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

	lead := seedSwarmActor(t, db, "LeadTimeline", `{}`)
	worker := seedSwarmActor(t, db, "DevTimeline", `{}`)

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
	svcFailLease, err := swarm.NewSwarmService(db, swarm.WithSwarmWorktreePort(failingSwarmLeasePort{}))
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

type failingSwarmLeasePort struct{}

func (failingSwarmLeasePort) CreateChildWorktree(_ context.Context, _ string, _ *string, _, _ string) (string, error) {
	return "", nil
}

func (failingSwarmLeasePort) AcquireLease(_ context.Context, _, _, _, _ string) error {
	return errors.New("simulated external worktree lease conflict")
}

func (failingSwarmLeasePort) ReleaseDispatchLeases(_ context.Context, _ string) error {
	return nil
}
