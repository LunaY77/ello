package session_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

type recordingGlobalActivity struct {
	mu      sync.Mutex
	events  []scheduler.RunActivityEvent
	cleared []string
}

func (r *recordingGlobalActivity) PublishRunActivity(ev scheduler.RunActivityEvent) {
	r.mu.Lock()
	r.events = append(r.events, ev)
	r.mu.Unlock()
}

func (r *recordingGlobalActivity) ClearRunActivity(runID string) {
	r.mu.Lock()
	r.cleared = append(r.cleared, runID)
	r.mu.Unlock()
}

func (r *recordingGlobalActivity) snapshot() []scheduler.RunActivityEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]scheduler.RunActivityEvent, len(r.events))
	copy(out, r.events)
	return out
}

func TestSessionListParentAndAutomationFilters(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	parent, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA,
		Title: "Coordinator Session",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession parent: %v", err)
	}

	autoID := "auto_filter_1"
	if err := fx.db.WriterDB.WithContext(ctx).Exec(
		`INSERT INTO automations (id, name, bot_id, trigger_kind, timezone, overlap_policy, prompt, delivery_policy, enabled, last_status, revision, created_at, updated_at)
		 VALUES (?, 'Nightly Patrol', ?, 'manual', 'UTC', 'skip', 'Run checks', 'never', 1, 'idle', 1, '2026-12-23T00:00:00Z', '2026-12-23T00:00:00Z')`,
		autoID, fx.botA,
	).Error; err != nil {
		t.Fatalf("insert automation: %v", err)
	}

	autoSess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID:              fx.botA,
		SessionKind:        session.KindAutomation,
		OriginAutomationID: &autoID,
		Title:              "Nightly Run #1",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession automation: %v", err)
	}

	childSessID := "sess_child_filter_1"
	if err := fx.db.WriterDB.WithContext(ctx).Create(&model.Session{
		ID:              childSessID,
		SessionKind:     string(session.KindDelegation),
		BotID:           fx.botB,
		ParentSessionID: &parent.ID,
		HarnessID:       string(sse.HarnessNative),
		Title:           "Delegated Child",
		Revision:        1,
		CreatedAt:       "2026-12-23T00:01:00Z",
		UpdatedAt:       "2026-12-23T00:01:00Z",
	}).Error; err != nil {
		t.Fatalf("insert child session: %v", err)
	}

	byParent, err := fx.svc.ListSessions(ctx, session.ListRequest{ParentSessionID: parent.ID})
	if err != nil {
		t.Fatalf("ListSessions(parent_session_id): %v", err)
	}
	if byParent.Total != 1 || len(byParent.Items) != 1 || byParent.Items[0].ID != childSessID {
		t.Fatalf("expected 1 child session %q, got total=%d items=%+v", childSessID, byParent.Total, byParent.Items)
	}

	byAutomation, err := fx.svc.ListSessions(ctx, session.ListRequest{OriginAutomationID: autoID})
	if err != nil {
		t.Fatalf("ListSessions(origin_automation_id): %v", err)
	}
	if byAutomation.Total != 1 || len(byAutomation.Items) != 1 || byAutomation.Items[0].ID != autoSess.ID {
		t.Fatalf("expected 1 automation session %q, got total=%d items=%+v", autoSess.ID, byAutomation.Total, byAutomation.Items)
	}
}

func TestSessionDelegationsAggregationLiveActivityAndSubWorkerCount(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	db, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "ello.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	jStore, err := daljournal.NewStore(daljournal.Options{BaseDir: filepath.Join(tmp, "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}

	const leakSecret = "sk-delegation-secret-999888777"
	redactor := eventbus.NewSecretRedactor(
		eventbus.WithRegistry(eventbus.NewInMemorySecretRegistry(8, 4, leakSecret)),
	)
	globalAct := &recordingGlobalActivity{}

	svc, err := session.NewService(session.Options{
		DB:             db,
		JournalStore:   jStore,
		Redactor:       redactor,
		GlobalActivity: globalAct,
		ElloHome:       tmp,
	})
	if err != nil {
		t.Fatalf("session.NewService: %v", err)
	}

	now := "2026-12-23T01:00:00.000Z"
	avatarRef := "preset:frontend"
	for _, b := range []*model.Bot{
		{ID: "bot_lead", Name: "lead", NameKey: "lead", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: "bot_dev", Name: "developer", NameKey: "developer", AvatarRef: &avatarRef, DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: "bot_rev", Name: "reviewer", NameKey: "reviewer", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterDB.WithContext(ctx).Create(b).Error; err != nil {
			t.Fatalf("seed bot %s: %v", b.ID, err)
		}
	}

	projID := "proj_del_1"
	wtID := "wt_del_1"
	defaultBranch := "dev"
	if err := db.WriterDB.WithContext(ctx).Create(&model.Project{
		ID: projID, Name: "ello", RootPath: tmp, DefaultBranch: &defaultBranch, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := db.WriterDB.WithContext(ctx).Create(&model.Worktree{
		ID: wtID, ProjectID: projID, Path: filepath.Join(tmp, "wt"), Branch: "feat/delegations",
		KanbanStatus: "in_progress", SleepState: "active", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed worktree: %v", err)
	}

	parentSess, err := svc.CreateSession(ctx, session.CreateRequest{BotID: "bot_lead", Title: "Main Coordinator"}, "")
	if err != nil {
		t.Fatalf("CreateSession parent: %v", err)
	}

	// Child 1: merged with Swarm task (running + 2 recursive active sub-workers + live activity).
	child1SID := "sess_worker_1"
	originLead := "bot_lead"
	if err := db.WriterDB.WithContext(ctx).Create(&model.Session{
		ID: child1SID, SessionKind: "delegation", BotID: "bot_dev", OriginBotID: &originLead,
		ParentSessionID: &parentSess.ID, ProjectID: &projID, WorktreeID: &wtID,
		HarnessID: "native", Title: "Backend contracts", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed child1: %v", err)
	}
	task1ID := "stask_worker_1"
	run1ID := "run_worker_1"
	startedAt := now
	if err := db.WriterDB.WithContext(ctx).Create(&model.Run{
		ID: run1ID, SessionID: child1SID, BotID: "bot_dev", HarnessID: "native",
		Status: string(scheduler.RunStatusRunning), TriggerKind: "delegation", Priority: 80,
		CreatedAt: now, StartedAt: &startedAt,
	}).Error; err != nil {
		t.Fatalf("seed run1: %v", err)
	}
	devBot := "bot_dev"
	if err := db.WriterDB.WithContext(ctx).Create(&model.DelegationTask{
		ID: task1ID, SwarmID: "swarm_del_1", CoordinatorSessionID: parentSess.ID,
		OriginBotID: &originLead, Title: "Implement LiveDelegation API",
		SpecJSON: `{"brief":"Deliver endpoints without exposing ` + leakSecret + `"}`,
		Status:   "running", AssignedBotID: &devBot, AssignedSessionID: &child1SID,
		WorktreeID: &wtID, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed task1: %v", err)
	}

	// Recursive descendants under child1:
	//   - sub1 (active running) -> grandSub1 (active pending inbox) => 2 active sub-workers
	//   - sub2 (completed) => NOT counted
	sub1SID := "sess_sub_1"
	grandSub1SID := "sess_grand_1"
	sub2SID := "sess_sub_done"
	for _, s := range []*model.Session{
		{ID: sub1SID, SessionKind: "delegation", BotID: "bot_dev", ParentSessionID: &child1SID, HarnessID: "native", Title: "Sub 1", Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: grandSub1SID, SessionKind: "delegation", BotID: "bot_rev", ParentSessionID: &sub1SID, HarnessID: "native", Title: "Grand Sub 1", Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: sub2SID, SessionKind: "delegation", BotID: "bot_rev", ParentSessionID: &child1SID, HarnessID: "native", Title: "Sub Done", Revision: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterDB.WithContext(ctx).Create(s).Error; err != nil {
			t.Fatalf("seed descendant session %s: %v", s.ID, err)
		}
	}
	if err := db.WriterDB.WithContext(ctx).Create(&model.Run{
		ID: "run_sub_1", SessionID: sub1SID, BotID: "bot_dev", HarnessID: "native",
		Status: string(scheduler.RunStatusRunning), TriggerKind: "delegation", Priority: 80, CreatedAt: now, StartedAt: &startedAt,
	}).Error; err != nil {
		t.Fatalf("seed run_sub_1: %v", err)
	}
	if err := db.WriterDB.WithContext(ctx).Create(&model.InboxItem{
		ID: "inb_grand_1", Kind: "cmd", State: "pending", BotID: "bot_rev", SessionID: &grandSub1SID,
		Title: "Approve git push", Summary: "git push", PayloadJSON: `{"tool":"bash","command_or_args":"git push","risk_level":"L2","target_paths":[]}`,
		Revision: 1, CreatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed inb_grand_1: %v", err)
	}
	endedAt := "2026-12-23T01:02:00.000Z"
	if err := db.WriterDB.WithContext(ctx).Create(&model.Run{
		ID: "run_sub_done", SessionID: sub2SID, BotID: "bot_rev", HarnessID: "native",
		Status: string(scheduler.RunStatusCompleted), TriggerKind: "delegation", Priority: 80,
		CreatedAt: now, StartedAt: &startedAt, EndedAt: &endedAt,
	}).Error; err != nil {
		t.Fatalf("seed run_sub_done: %v", err)
	}

	// Child 2: pending choice decision (needs_you).
	child2SID := "sess_worker_2"
	if err := db.WriterDB.WithContext(ctx).Create(&model.Session{
		ID: child2SID, SessionKind: "delegation", BotID: "bot_rev", OriginBotID: &originLead,
		ParentSessionID: &parentSess.ID, HarnessID: "native", Title: "Review PR", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed child2: %v", err)
	}
	hash2 := "abc123hash"
	if err := db.WriterDB.WithContext(ctx).Create(&model.InboxItem{
		ID: "inb_choice_child2", Kind: "choice", State: "pending", BotID: "bot_rev", SessionID: &child2SID,
		Title: "Approve schema?", Summary: "Approve schema?",
		PayloadJSON: `{"comment_id":"wicmt_ask_2","question":"Ship with default throttle 1.5s?","options":[{"id":"opt_1","label":"Yes (1.5s)"},{"id":"opt_2","label":"No (2s)"}]}`,
		ArgsHash:    &hash2, Revision: 3, CreatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed inb_choice_child2: %v", err)
	}

	// Simulate live run activity via EventBus (consuming tool.started with secret).
	svc.Scheduler().ActivityTracker().TrackRun(run1ID, "bot_dev", child1SID, &parentSess.ID, scheduler.RunStatusRunning)
	if _, err := svc.Bus().Publish(child1SID, sse.EventToolStarted, sse.HarnessNative, &run1ID, map[string]any{
		"call_id":          "call_1",
		"name":             "bash",
		"display_title":    "Running tests",
		"display_subtitle": "go test -race ./... with " + leakSecret,
	}); err != nil {
		t.Fatalf("Bus.Publish tool.started: %v", err)
	}

	// Verify ActiveRunSummary.CurrentActivity is projected onto GetSession without SQLite writes.
	hydratedChild1, err := svc.GetSession(ctx, child1SID)
	if err != nil {
		t.Fatalf("GetSession(child1): %v", err)
	}
	if hydratedChild1.ActiveRun == nil || hydratedChild1.ActiveRun.CurrentActivity == nil {
		t.Fatalf("expected active_run.current_activity populated, got %+v", hydratedChild1.ActiveRun)
	}
	if strings.Contains(*hydratedChild1.ActiveRun.CurrentActivity, leakSecret) {
		t.Fatalf("secret leaked into active_run.current_activity: %q", *hydratedChild1.ActiveRun.CurrentActivity)
	}
	if !strings.Contains(*hydratedChild1.ActiveRun.CurrentActivity, "Running tests") {
		t.Fatalf("unexpected active_run.current_activity: %q", *hydratedChild1.ActiveRun.CurrentActivity)
	}

	// Verify ListSessionDelegations merges, deduplicates, sorts (needs_you before running), and hydrates all fields.
	resp, err := svc.ListSessionDelegations(ctx, parentSess.ID)
	if err != nil {
		t.Fatalf("ListSessionDelegations: %v", err)
	}
	if len(resp.Items) != 2 {
		t.Fatalf("expected 2 deduplicated delegation items, got %d: %+v", len(resp.Items), resp.Items)
	}
	// Item 0 must be needs_you (child2), Item 1 must be running (child1).
	it0, it1 := resp.Items[0], resp.Items[1]
	if it0.Status != session.DelegationStatusNeedsYou || it0.SessionID != child2SID {
		t.Fatalf("expected needs_you child2 first, got %+v", it0)
	}
	if it0.PendingDecision == nil || it0.PendingDecision.InboxItemID != "inb_choice_child2" ||
		it0.PendingDecision.AskID != "wicmt_ask_2" || it0.PendingDecision.Revision != 3 ||
		it0.PendingDecision.ArgsHash == nil || *it0.PendingDecision.ArgsHash != hash2 ||
		len(it0.PendingDecision.Options) != 2 {
		t.Fatalf("unexpected pending_decision: %+v", it0.PendingDecision)
	}
	if it1.Status != session.DelegationStatusRunning || it1.SessionID != child1SID ||
		it1.TaskID == nil || *it1.TaskID != task1ID ||
		it1.BotName != "developer" || it1.BotAvatarRef == nil || *it1.BotAvatarRef != avatarRef ||
		it1.OriginBotName == nil || *it1.OriginBotName != "lead" ||
		it1.Branch == nil || *it1.Branch != "feat/delegations" ||
		it1.SubWorkerCount != 2 {
		t.Fatalf("unexpected running merged delegation item: %+v", it1)
	}
	if it1.Brief == nil || strings.Contains(*it1.Brief, leakSecret) {
		t.Fatalf("expected redacted non-empty brief, got %v", it1.Brief)
	}
	if it1.CurrentActivity == nil || strings.Contains(*it1.CurrentActivity, leakSecret) || !strings.Contains(*it1.CurrentActivity, "Running tests") {
		t.Fatalf("unexpected delegation current_activity: %v", it1.CurrentActivity)
	}

	// Terminal run.state clears in-memory current_activity and emits terminal Global SSE run.activity.
	if _, err := svc.Bus().Publish(child1SID, sse.EventRunState, sse.HarnessNative, &run1ID, sse.RunStateEventPayload{
		Status: string(scheduler.RunStatusCompleted),
	}); err != nil {
		t.Fatalf("Bus.Publish terminal run.state: %v", err)
	}
	if got := svc.Scheduler().CurrentActivityForRun(run1ID); got != nil {
		t.Fatalf("expected current_activity cleared on terminal run.state, got %q", *got)
	}
	actEvents := globalAct.snapshot()
	if len(actEvents) < 2 {
		t.Fatalf("expected >= 2 global run.activity events, got %+v", actEvents)
	}
	lastAct := actEvents[len(actEvents)-1]
	if lastAct.RunID != run1ID || lastAct.Status != string(scheduler.RunStatusCompleted) || lastAct.ParentSessionID == nil || *lastAct.ParentSessionID != parentSess.ID {
		t.Fatalf("unexpected terminal global run.activity event: %+v", lastAct)
	}
	if raw, err := json.Marshal(actEvents); err != nil || strings.Contains(string(raw), leakSecret) {
		t.Fatalf("secret leaked into global run.activity events: %s (err=%v)", string(raw), err)
	}
}
