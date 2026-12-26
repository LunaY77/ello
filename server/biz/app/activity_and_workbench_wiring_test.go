package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/connector/github"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/workspacert/workbench"
)

func TestAppFourDomainSessionActivityOfferSilenceAndWorkbenchWiring(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	cfg := DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Database.Path = filepath.Join(tmp, "wiring.db")

	rt, err := New(ctx, Options{
		Config:       cfg,
		DataDir:      tmp,
		RefusePublic: true,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })

	// Create two Bots (Lead + Worker) with initialized home sessions.
	leadBot, err := rt.domains.botSvc.Create(ctx, botsvc.CreateBotInput{
		Name:             "LeadAct",
		Role:             "Lead",
		DefaultHarnessID: "native",
	})
	if err != nil || leadBot.HomeSessionID == nil || *leadBot.HomeSessionID == "" {
		t.Fatalf("create leadBot: %v (%+v)", err, leadBot)
	}
	workerBot, err := rt.domains.botSvc.Create(ctx, botsvc.CreateBotInput{
		Name:             "WorkerAct",
		Role:             "Worker",
		DefaultHarnessID: "native",
	})
	if err != nil || workerBot.HomeSessionID == nil || *workerBot.HomeSessionID == "" {
		t.Fatalf("create workerBot: %v (%+v)", err, workerBot)
	}
	leadSID := *leadBot.HomeSessionID

	// Initialize session journals so session.activity records append cleanly.
	for _, sid := range []string{leadSID, *workerBot.HomeSessionID} {
		if _, initErr := rt.Sessions.Journal().InitSession(ctx, sid, "", "native", "", nil, nil); initErr != nil {
			t.Fatalf("InitSession(%s): %v", sid, initErr)
		}
	}

	// 1. Bot offer resolution must NOT pollute proposer's mailbox or create an empty swarm.
	offer, err := rt.Sessions.CreateBotOffer(ctx, leadSID, leadBot.ID, nil, sessionsvc.BotCreateOfferRequest{
		Name: "CleanOfferHelper",
		Role: "Helper",
	})
	if err != nil {
		t.Fatalf("CreateBotOffer: %v", err)
	}
	createdID := "bot_clean_offer_1"
	createdName := "CleanOfferHelper"
	if _, err := rt.Sessions.ResolveBotOffer(ctx, leadSID, offer.OfferID, sessionsvc.ResolveBotOfferRequest{
		Status:         sessionsvc.BotOfferCreated,
		CreatedBotID:   &createdID,
		CreatedBotName: &createdName,
	}); err != nil {
		t.Fatalf("ResolveBotOffer: %v", err)
	}
	var msgCnt, taskCnt int64
	if err := rt.DB.ReaderDB.WithContext(ctx).Model(&model.BotMessage{}).Count(&msgCnt).Error; err != nil {
		t.Fatalf("count bot_messages: %v", err)
	}
	if err := rt.DB.ReaderDB.WithContext(ctx).Model(&model.DelegationTask{}).Count(&taskCnt).Error; err != nil {
		t.Fatalf("count delegation_tasks: %v", err)
	}
	if msgCnt != 0 || taskCnt != 0 {
		t.Fatalf("ResolveBotOffer polluted mailbox/swarms: bot_messages=%d delegation_tasks=%d, want 0/0", msgCnt, taskCnt)
	}

	// 2. Domain 1: work_item create + status transition -> session.activity.
	nowISO := rt.DB.NowISO()
	if err := rt.DB.WriterQuery.Run.WithContext(ctx).Create(&model.Run{
		ID: "run_act_1", SessionID: leadSID, BotID: leadBot.ID, HarnessID: "native",
		Status: "running", TriggerKind: "user", CreatedAt: nowISO,
	}); err != nil {
		t.Fatalf("seed run_act_1: %v", err)
	}
	caller := workitem.InternalCallerScope{RunID: "run_act_1", SessionID: leadSID, BotID: leadBot.ID}
	originID := leadBot.ID
	sidPtr := leadSID
	wi, err := rt.domains.workItemSvc.InternalCreateItem(ctx, caller, workitem.CreateInput{
		OwnerBotID:  leadBot.ID,
		OriginBotID: &originID,
		SessionID:   &sidPtr,
		Title:       "Wire four-domain activity",
		Status:      workitem.StatusPlanned,
	})
	if err != nil {
		t.Fatalf("InternalCreateItem: %v", err)
	}
	doneStatus := workitem.StatusDone
	if _, err := rt.domains.workItemSvc.InternalUpdateItem(ctx, caller, wi.ID, workitem.UpdateInput{
		AutoRevision: true,
		Status:       &doneStatus,
	}); err != nil {
		t.Fatalf("InternalUpdateItem -> done: %v", err)
	}

	// 3. Domain 2: mail handoff -> session.activity.
	if _, err := rt.Mailbox.Send(ctx, mailbox.MailSendInput{
		FromBotID:     leadBot.ID,
		FromSessionID: leadSID,
		To:            workerBot.ID,
		Kind:          mailbox.BotMessageKindHandoff,
		Body:          "Please review patch",
		WakeTarget:    false,
	}); err != nil {
		t.Fatalf("Mailbox.Send handoff: %v", err)
	}

	// 4. Domain 3: swarm spawn -> session.activity.
	if _, err := rt.Swarm.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorBotID:     leadBot.ID,
		CoordinatorSessionID: leadSID,
		Spec: swarm.SpawnSpec{
			To:    workerBot.ID,
			Title: "Run verification suite",
		},
		DispatchRun: false,
	}); err != nil {
		t.Fatalf("Swarm.Spawn: %v", err)
	}

	// 5. Domain 4: watch-pr arm, cancel, and once_wait firing -> watch_armed, watch_cancelled, watch_over.
	wCancel, err := rt.GitHub.WatchPR(ctx, github.WatchPRInput{
		Subject:        "LunaY77/ello#362",
		BotID:          leadBot.ID,
		SessionID:      &sidPtr,
		TimeoutSeconds: 3600,
		FixAttempt:     1,
		MaxFix:         2,
	})
	if err != nil {
		t.Fatalf("WatchPR (cancel): %v", err)
	}
	if _, err := rt.GitHub.CancelWatchPR(ctx, wCancel.WaitID, leadBot.ID); err != nil {
		t.Fatalf("CancelWatchPR: %v", err)
	}

	wFire, err := rt.GitHub.WatchPR(ctx, github.WatchPRInput{
		Subject:        "LunaY77/ello#363",
		BotID:          leadBot.ID,
		SessionID:      &sidPtr,
		TimeoutSeconds: 3600,
		FixAttempt:     1,
		MaxFix:         2,
	})
	if err != nil {
		t.Fatalf("WatchPR (fire): %v", err)
	}
	evPayload, _ := json.Marshal(github.NormalizedEvent{
		EventType: "github.ci_passed",
		Host:      "github.com",
		Owner:     "LunaY77",
		Repo:      "ello",
		Number:    363,
		Subject:   "LunaY77/ello#363",
	})
	if _, err := rt.Automations.OnceWaits().DispatchEvent(ctx, "github.ci_passed", evPayload); err != nil {
		t.Fatalf("OnceWaits.DispatchEvent: %v", err)
	}

	// Wait briefly for the async once_wait wake goroutine to emit watch_over into leadSID's journal.
	var activities []sessjournal.SessionActivityEvent
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		activities = readSessionActivityNotices(ctx, t, rt.Sessions.Journal(), leadSID)
		hasWatchOver := false
		for _, act := range activities {
			if act.Domain == sessjournal.ActivityDomainWatch && act.Verb == sessjournal.ActivityVerbWatchOver && act.EntityID == wFire.WaitID {
				hasWatchOver = true
				break
			}
		}
		if hasWatchOver {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	var sawItemPlanned, sawItemDone, sawMail, sawSwarm, sawWatchArmed, sawWatchCancelled, sawWatchOver bool
	for _, act := range activities {
		switch {
		case act.Domain == sessjournal.ActivityDomainWorkItem && act.Verb == sessjournal.ActivityVerbItemUpdated && act.State == "planned":
			sawItemPlanned = true
		case act.Domain == sessjournal.ActivityDomainWorkItem && act.Verb == sessjournal.ActivityVerbItemUpdated && act.State == "done":
			sawItemDone = true
		case act.Domain == sessjournal.ActivityDomainMail && act.Verb == sessjournal.ActivityVerbHanded:
			sawMail = true
		case act.Domain == sessjournal.ActivityDomainSwarm && act.Verb == sessjournal.ActivityVerbSpawned:
			sawSwarm = true
		case act.Domain == sessjournal.ActivityDomainWatch && act.Verb == sessjournal.ActivityVerbWatchArmed && act.SubjectLabel == "PR LunaY77/ello#362":
			sawWatchArmed = true
		case act.Domain == sessjournal.ActivityDomainWatch && act.Verb == sessjournal.ActivityVerbWatchCancelled && act.EntityID == wCancel.WaitID:
			sawWatchCancelled = true
		case act.Domain == sessjournal.ActivityDomainWatch && act.Verb == sessjournal.ActivityVerbWatchOver && act.EntityID == wFire.WaitID && act.State == "done" && strings.Contains(act.Summary, "github.ci_passed"):
			sawWatchOver = true
		}
	}
	if !sawItemPlanned || !sawItemDone || !sawMail || !sawSwarm || !sawWatchArmed || !sawWatchCancelled || !sawWatchOver {
		t.Fatalf("missing expected 4-domain session.activity events (itemPlanned=%v itemDone=%v mail=%v swarm=%v watchArmed=%v watchCancelled=%v watchOver=%v):\n%+v",
			sawItemPlanned, sawItemDone, sawMail, sawSwarm, sawWatchArmed, sawWatchCancelled, sawWatchOver, activities)
	}

	// 6. Workbench ManagedBrowserOpener wiring: BrowserOpen returns real btab_* and reuses same origin; Stage --no-open skips browser tab.
	wbCaller := workbench.CallerScope{RunID: "run_wb_wire", SessionID: leadSID, BotID: leadBot.ID}
	open1, err := rt.Workbench.BrowserOpen(ctx, wbCaller, workbench.SpaceBrowserOpenRequest{
		URL:         "http://127.0.0.1:18234/home",
		ReuseOrigin: true,
		Focus:       true,
	})
	if err != nil {
		t.Fatalf("Workbench.BrowserOpen #1: %v", err)
	}
	if open1.BrowserTabID == nil || !strings.HasPrefix(*open1.BrowserTabID, "btab_") || open1.Reused {
		t.Fatalf("unexpected BrowserOpen #1 result: %+v", open1)
	}
	open2, err := rt.Workbench.BrowserOpen(ctx, wbCaller, workbench.SpaceBrowserOpenRequest{
		URL:         "http://127.0.0.1:18234/settings",
		ReuseOrigin: true,
		Focus:       true,
	})
	if err != nil {
		t.Fatalf("Workbench.BrowserOpen #2: %v", err)
	}
	if open2.BrowserTabID == nil || *open2.BrowserTabID != *open1.BrowserTabID || !open2.Reused {
		t.Fatalf("expected BrowserOpen #2 to reuse %q, got %+v", *open1.BrowserTabID, open2)
	}

	stageCmd := "echo staged-ok"
	if runtime.GOOS == "windows" {
		stageCmd = "Write-Output 'staged-ok'"
	}
	stageNoOpen, err := rt.Workbench.Stage(ctx, wbCaller, workbench.SpaceStageRequest{
		Cmd:    stageCmd,
		Name:   "no-open-stage",
		URL:    "http://127.0.0.1:18235",
		NoOpen: true,
	})
	if err != nil {
		t.Fatalf("Workbench.Stage NoOpen: %v", err)
	}
	if !stageNoOpen.NoOpen || stageNoOpen.BrowserTabID != nil {
		t.Fatalf("expected Stage NoOpen to omit browser_tab_id, got %+v", stageNoOpen)
	}

	// 7. Session archive releases SQLite worktree_leases rows held by that session.
	now := rt.DB.NowISO()
	projID := "proj_lease_arch_1"
	wtID := "wt_lease_arch_1"
	if err := rt.DB.WriterDB.Create(&model.Project{
		ID: projID, Name: "LeaseArch", RootPath: tmp, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed project: %v", err)
	}
	dispName := "main"
	if err := rt.DB.WriterDB.Create(&model.Worktree{
		ID: wtID, ProjectID: projID, Path: tmp, Branch: "main", DisplayName: &dispName,
		IsPrimary: 1, SleepState: "active", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed worktree: %v", err)
	}
	archSess, err := rt.Sessions.CreateSession(ctx, sessionsvc.CreateRequest{
		BotID:      leadBot.ID,
		ProjectID:  &projID,
		WorktreeID: &wtID,
		Title:      "Temp Lease Session",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	archSID := archSess.ID
	if err := rt.DB.WriterDB.Create(&model.WorktreeLease{
		WorktreeID:      wtID,
		HolderKey:       "session:" + archSID,
		HolderSessionID: &archSID,
		Mode:            "exclusive",
		AcquiredAt:      now,
	}).Error; err != nil {
		t.Fatalf("seed worktree_lease: %v", err)
	}
	archiveTrue := true
	if _, err := rt.Sessions.PatchSession(ctx, archSID, sessionsvc.PatchRequest{
		ExpectedRevision: archSess.Revision,
		Archived:         sessionsvc.OptionalField[bool]{Set: true, Value: &archiveTrue},
	}); err != nil {
		t.Fatalf("PatchSession(archived=true): %v", err)
	}

	leaseDeadline := time.Now().Add(3 * time.Second)
	var remainingLeases int64 = -1
	for time.Now().Before(leaseDeadline) {
		if err := rt.DB.ReaderDB.WithContext(ctx).Model(&model.WorktreeLease{}).
			Where("holder_session_id = ?", archSID).
			Count(&remainingLeases).Error; err != nil {
			t.Fatalf("count worktree_leases: %v", err)
		}
		if remainingLeases == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if remainingLeases != 0 {
		t.Fatalf("expected archived session worktree_leases to be released automatically, got %d remaining", remainingLeases)
	}
}

func readSessionActivityNotices(
	ctx context.Context,
	t *testing.T,
	coord *sessjournal.Coordinator,
	sessionID string,
) []sessjournal.SessionActivityEvent {
	t.Helper()
	_, recs, err := coord.ReadActiveRecords(ctx, sessionID)
	if err != nil {
		t.Fatalf("ReadActiveRecords(%s): %v", sessionID, err)
	}
	var out []sessjournal.SessionActivityEvent
	for _, rec := range recs {
		if rec == nil || rec.Kind != daljournal.KindSystemNotice {
			continue
		}
		var env struct {
			Code     string                           `json:"code"`
			Metadata sessjournal.SessionActivityEvent `json:"metadata"`
		}
		if json.Unmarshal(rec.Data, &env) == nil && env.Code == sessjournal.SessionActivityNoticeCode {
			out = append(out, env.Metadata)
		}
	}
	return out
}

func TestDescribeOnceWaitActivityTarget(t *testing.T) {
	t.Parallel()

	wiID := "  wi_362_target  "
	cases := []struct {
		name      string
		row       *model.EventWait
		wantLabel string
		wantKind  sessjournal.ActivityTargetKind
		wantID    string
	}{
		{
			name:      "nil row falls back to session",
			row:       nil,
			wantLabel: "ow_fallback",
			wantKind:  sessjournal.ActivityTargetSession,
			wantID:    "sess_1",
		},
		{
			name: "github PR subject takes precedence over work_item_id",
			row: &model.EventWait{
				EventFilterJSON: `{"host":"github.com","subject":"LunaY77/ello#362"}`,
				WorkItemID:      &wiID,
			},
			wantLabel: "PR LunaY77/ello#362",
			wantKind:  sessjournal.ActivityTargetURL,
			wantID:    "https://github.com/LunaY77/ello/pull/362",
		},
		{
			name: "empty event filter still resolves linked work_item_id",
			row: &model.EventWait{
				EventFilterJSON: "",
				WorkItemID:      &wiID,
			},
			wantLabel: "ow_fallback",
			wantKind:  sessjournal.ActivityTargetWorkItem,
			wantID:    "wi_362_target",
		},
		{
			name: "event filter without subject resolves linked work_item_id",
			row: &model.EventWait{
				EventFilterJSON: `{"host":"github.com"}`,
				WorkItemID:      &wiID,
			},
			wantLabel: "ow_fallback",
			wantKind:  sessjournal.ActivityTargetWorkItem,
			wantID:    "wi_362_target",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotLabel, gotKind, gotID := describeOnceWaitActivityTarget(tc.row, "ow_fallback", "sess_1")
			if gotLabel != tc.wantLabel || gotKind != tc.wantKind || gotID != tc.wantID {
				t.Fatalf("describeOnceWaitActivityTarget() = (%q, %q, %q), want (%q, %q, %q)",
					gotLabel, gotKind, gotID, tc.wantLabel, tc.wantKind, tc.wantID)
			}
		})
	}
}

func TestOnceWaitTriggerAndExpiryRecordWorkItemTimelineEvents(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	cfg := DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Database.Path = filepath.Join(tmp, "once_wait_wi.db")

	rt, err := New(ctx, Options{
		Config:       cfg,
		DataDir:      tmp,
		RefusePublic: true,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })

	leadBot, err := rt.domains.botSvc.Create(ctx, botsvc.CreateBotInput{
		Name:             "WatchTimelineBot",
		Role:             "Lead",
		DefaultHarnessID: "native",
	})
	if err != nil || leadBot.HomeSessionID == nil {
		t.Fatalf("create bot: %v", err)
	}
	leadSID := *leadBot.HomeSessionID
	if _, err := rt.Sessions.Journal().InitSession(ctx, leadSID, "", "native", "", nil, nil); err != nil {
		t.Fatalf("InitSession: %v", err)
	}

	item, err := rt.domains.workItemSvc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: leadBot.ID,
		SessionID:  &leadSID,
		Title:      "PR 监听生命周期回写验证",
		Status:     workitem.StatusInProgress,
	})
	if err != nil {
		t.Fatalf("CreateItem: %v", err)
	}

	// 1. Event-triggered watch-pr (auto-resolved to the unique active item).
	wFire, err := rt.GitHub.WatchPR(ctx, github.WatchPRInput{
		Subject:        "LunaY77/ello#369",
		BotID:          leadBot.ID,
		SessionID:      &leadSID,
		TimeoutSeconds: 3600,
		FixAttempt:     1,
		MaxFix:         2,
	})
	if err != nil || wFire.WorkItemID == nil || *wFire.WorkItemID != item.ID {
		t.Fatalf("WatchPR fire: %+v err=%v", wFire, err)
	}
	evPayload, _ := json.Marshal(github.NormalizedEvent{
		EventType: "github.ci_passed",
		Host:      "github.com",
		Owner:     "LunaY77",
		Repo:      "ello",
		Number:    369,
		Subject:   "LunaY77/ello#369",
	})
	if _, err := rt.Automations.OnceWaits().DispatchEvent(ctx, "github.ci_passed", evPayload); err != nil {
		t.Fatalf("OnceWaits.DispatchEvent: %v", err)
	}

	// 2. Deadline-expired watch-pr with explicit WorkItemID.
	if _, err := rt.GitHub.WatchPR(ctx, github.WatchPRInput{
		Subject:        "LunaY77/ello#370",
		BotID:          leadBot.ID,
		SessionID:      &leadSID,
		WorkItemID:     &item.ID,
		TimeoutSeconds: 60,
		FixAttempt:     1,
		MaxFix:         2,
	}); err != nil {
		t.Fatalf("WatchPR expire: %v", err)
	}
	if _, err := rt.Automations.OnceWaits().SweepExpired(ctx, rt.DB.Now().Add(2*time.Minute)); err != nil {
		t.Fatalf("SweepExpired: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	var bodies []string
	for time.Now().Before(deadline) {
		detail, gErr := rt.domains.workItemSvc.GetItem(ctx, item.ID)
		if gErr == nil {
			bodies = nil
			for _, c := range detail.Comments {
				if c.AuthorKind == workitem.CommentAuthorSystem {
					bodies = append(bodies, c.Body)
				}
			}
			var hasFired, hasExpired bool
			for _, b := range bodies {
				if b == "PR 监听触发（LunaY77/ello#369）：CI 检查已通过" {
					hasFired = true
				}
				if b == "PR 监听触发（LunaY77/ello#370）：到达等待截止时间" {
					hasExpired = true
				}
			}
			if hasFired && hasExpired {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}

	required := []string{
		"开始监听 PR LunaY77/ello#369",
		"开始监听 PR LunaY77/ello#370",
		"PR 监听触发（LunaY77/ello#369）：CI 检查已通过",
		"PR 监听触发（LunaY77/ello#370）：到达等待截止时间",
	}
	for _, want := range required {
		found := false
		for _, got := range bodies {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing expected work item system comment %q in %#v", want, bodies)
		}
	}
}
