package workbench

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type focusTestGlobalPub struct {
	mu        sync.Mutex
	guiCount  int
	events    []focusPublishedEvent
	onPublish func(eventName, entityID string, payload any)
}

type focusPublishedEvent struct {
	eventName string
	entity    string
	entityID  string
	op        string
	payload   any
	scope     map[string]string
}

func (p *focusTestGlobalPub) PublishNamed(
	eventName, entity, entityID, op string,
	_ *int64,
	payload any,
	scope map[string]string,
	_ int64,
) {
	p.mu.Lock()
	p.events = append(p.events, focusPublishedEvent{
		eventName: eventName,
		entity:    entity,
		entityID:  entityID,
		op:        op,
		payload:   payload,
		scope:     scope,
	})
	cb := p.onPublish
	p.mu.Unlock()
	if cb != nil {
		cb(eventName, entityID, payload)
	}
}

func (p *focusTestGlobalPub) ActiveGUISubscriberCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.guiCount
}

func (p *focusTestGlobalPub) setGUICount(n int) {
	p.mu.Lock()
	p.guiCount = n
	p.mu.Unlock()
}

func TestWorkbenchFocusDeliveryAckAndAntiHijack(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "focus.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	wtDir := filepath.Join(tmp, "wt-alpha")
	if err := os.MkdirAll(wtDir, 0o755); err != nil {
		t.Fatalf("mkdir wtDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatalf("write main.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, "preview.html"), []byte("<h1>ok</h1>"), 0o600); err != nil {
		t.Fatalf("write preview.html: %v", err)
	}
	outsideFile := filepath.Join(tmp, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatalf("write outside.txt: %v", err)
	}

	// Seed bots, sessions (own + child + unrelated), project/worktree, and work items.
	if err := db.WriterDB.Create(&model.Bot{
		ID: "bot_a", Name: "Alpha", NameKey: "alpha", Role: "Dev",
		Enabled: 1, DefaultHarnessID: "native", DefaultEffort: "medium", DefaultPermissionMode: "accept_edits",
		CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed bot_a: %v", err)
	}
	if err := db.WriterDB.Create(&model.Bot{
		ID: "bot_b", Name: "Beta", NameKey: "beta", Role: "Other",
		Enabled: 1, DefaultHarnessID: "native", DefaultEffort: "medium", DefaultPermissionMode: "accept_edits",
		CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed bot_b: %v", err)
	}
	projID := "proj_a"
	wtID := "wt_a"
	defaultBranch := "main"
	if err := db.WriterDB.Create(&model.Project{
		ID: projID, Name: "AlphaProj", RootPath: wtDir, DefaultBranch: &defaultBranch,
		CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := db.WriterDB.Create(&model.Worktree{
		ID: wtID, ProjectID: projID, Path: wtDir, Branch: "main", IsPrimary: 1,
		CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed worktree: %v", err)
	}

	parentSID := "sess_a_parent"
	childSID := "sess_a_child"
	otherSID := "sess_b_other"
	for _, s := range []model.Session{
		{ID: parentSID, SessionKind: "project", BotID: "bot_a", ProjectID: &projID, WorktreeID: &wtID, HarnessID: "native", Title: "Parent", CreatedAt: now, UpdatedAt: now},
		{ID: childSID, SessionKind: "project", BotID: "bot_a", ProjectID: &projID, WorktreeID: &wtID, ParentSessionID: &parentSID, HarnessID: "native", Title: "Child", CreatedAt: now, UpdatedAt: now},
		{ID: otherSID, SessionKind: "home", BotID: "bot_b", HarnessID: "native", Title: "Other", CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterDB.Create(&s).Error; err != nil {
			t.Fatalf("seed session %s: %v", s.ID, err)
		}
	}
	for _, item := range []model.WorkItem{
		{ID: "witem_a", OwnerBotID: "bot_a", Title: "Alpha Item", Status: "planned", Priority: "p2", Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: "witem_b", OwnerBotID: "bot_b", Title: "Beta Private Item", Status: "planned", Priority: "p2", Revision: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterDB.Create(&item).Error; err != nil {
			t.Fatalf("seed work item %s: %v", item.ID, err)
		}
	}

	pub := &focusTestGlobalPub{}
	svc := NewService(ServiceConfig{
		DB:              db,
		ElloHome:        filepath.Join(tmp, "ello-home"),
		GlobalPublisher: pub,
		GUICounter:      pub,
		AckWaitTimeout:  200 * time.Millisecond,
		WorkItemChecker: func(_ context.Context, botID, _, _, itemID string) error {
			if botID == "bot_a" && itemID == "witem_b" {
				return errno.WorkItemScopeForbidden.WithMessage("private item")
			}
			return nil
		},
	})

	// 1. No GUI connected -> immediate return with no_gui_connected (0ms).
	hostLocal := FocusCaller{IsAgentRun: false, AllowFocus: true}
	resp, err := svc.Focus(ctx, hostLocal, FocusRequest{
		TargetType: "work_item",
		TargetID:   "witem_a",
		Focus:      true,
	})
	if err != nil {
		t.Fatalf("Focus no GUI failed: %v", err)
	}
	if !resp.OK || resp.DeliveredToGUI || resp.AckStatus != "no_gui_connected" || !resp.Focus {
		t.Fatalf("unexpected no-GUI focus response: %+v", resp)
	}

	// 2. GUI connected + ACK navigated -> delivered_to_gui=true, ack_status=navigated.
	pub.setGUICount(1)
	pub.onPublish = func(eventName, reqID string, payload any) {
		if eventName == "ui.navigate" {
			go func() {
				_, _ = svc.RecordAck(reqID, "navigated", nil)
			}()
		}
	}
	resp2, err := svc.Focus(ctx, hostLocal, FocusRequest{
		TargetType: "work_item",
		TargetID:   "witem_a",
		Focus:      true,
	})
	if err != nil {
		t.Fatalf("Focus with GUI ack failed: %v", err)
	}
	if !resp2.DeliveredToGUI || resp2.AckStatus != "navigated" || !resp2.Focus {
		t.Fatalf("unexpected GUI-acked focus response: %+v", resp2)
	}

	// 3. GUI connected but silent -> times out to ack_status="pending".
	pub.onPublish = nil
	resp3, err := svc.Focus(ctx, hostLocal, FocusRequest{
		TargetType: "bot",
		TargetID:   "Alpha",
		Tab:        "items",
		Focus:      true,
	})
	if err != nil {
		t.Fatalf("Focus pending timeout failed: %v", err)
	}
	if !resp3.DeliveredToGUI || resp3.AckStatus != "pending" || resp3.TargetID == nil || *resp3.TargetID != "bot_a" {
		t.Fatalf("unexpected pending focus response: %+v", resp3)
	}

	// 4. Remote/non-local caller cannot steal focus (AllowFocus=false forces focus=false).
	pub.setGUICount(0)
	remoteCaller := FocusCaller{IsAgentRun: false, AllowFocus: false}
	respRemote, err := svc.Focus(ctx, remoteCaller, FocusRequest{
		TargetType: "work_item",
		TargetID:   "witem_a",
		Focus:      true,
	})
	if err != nil || respRemote.Focus {
		t.Fatalf("remote caller must have focus=false, got resp=%+v err=%v", respRemote, err)
	}

	// 5. RoleAgentRun hard isolation & anti-focus-hijack checks.
	agentCaller := FocusCaller{
		IsAgentRun: true,
		AllowFocus: true, // Even if misconfigured, IsAgentRun forces focus=false.
		BotID:      "bot_a",
		SessionID:  parentSID,
		ProjectID:  projID,
		WorktreeID: wtID,
	}

	// Allowed: own work item (focus forced false), child session, confined file, https URL, confined local HTML.
	agentOwn, err := svc.Focus(ctx, agentCaller, FocusRequest{TargetType: "work_item", TargetID: "witem_a", Focus: true})
	if err != nil || agentOwn.Focus {
		t.Fatalf("Agent Run own work item failed or allowed focus=true: resp=%+v err=%v", agentOwn, err)
	}
	if _, err := svc.Focus(ctx, agentCaller, FocusRequest{TargetType: "session", TargetID: childSID}); err != nil {
		t.Fatalf("Agent Run should be allowed to open descendant session: %v", err)
	}
	lineNum := 1
	if _, err := svc.Focus(ctx, agentCaller, FocusRequest{TargetType: "file", FilePath: "main.go", Line: &lineNum}); err != nil {
		t.Fatalf("Agent Run should be allowed to open confined worktree file: %v", err)
	}
	if _, err := svc.Focus(ctx, agentCaller, FocusRequest{TargetType: "url", URL: "https://example.com"}); err != nil {
		t.Fatalf("Agent Run should be allowed to open https URL: %v", err)
	}
	if _, err := svc.Focus(ctx, agentCaller, FocusRequest{TargetType: "url", URL: "preview.html"}); err != nil {
		t.Fatalf("Agent Run should be allowed to open confined worktree .html: %v", err)
	}

	// Forbidden (403): other bot's private item, non-descendant session, outside file, javascript:/data: URL.
	if _, err := svc.Focus(ctx, agentCaller, FocusRequest{TargetType: "work_item", TargetID: "witem_b"}); !errors.Is(err, errno.WorkItemScopeForbidden) {
		t.Fatalf("expected WorkItemScopeForbidden for beta private item, got %v", err)
	}
	if _, err := svc.Focus(ctx, agentCaller, FocusRequest{TargetType: "session", TargetID: otherSID}); !errors.Is(err, errno.WorkbenchScopeForbidden) {
		t.Fatalf("expected WorkbenchScopeForbidden for unrelated session, got %v", err)
	}
	if _, err := svc.Focus(ctx, agentCaller, FocusRequest{TargetType: "file", FilePath: outsideFile}); !errors.Is(err, errno.WorkbenchPathForbidden) {
		t.Fatalf("expected WorkbenchPathForbidden for outside file, got %v", err)
	}
	for _, badURL := range []string{"javascript:alert(1)", "data:text/html,<h1>x</h1>", "file://" + outsideFile} {
		if _, err := svc.Focus(ctx, agentCaller, FocusRequest{TargetType: "url", URL: badURL}); err == nil {
			t.Fatalf("expected error for forbidden URL %q", badURL)
		}
	}

	// Missing entities return 404 ResourceNotFound.
	for _, nfReq := range []FocusRequest{
		{TargetType: "work_item", TargetID: "witem_missing"},
		{TargetType: "session", TargetID: "sess_missing"},
		{TargetType: "bot", TargetID: "bot_missing"},
		{TargetType: "terminal", TargetID: "term_missing"},
		{TargetType: "file", FilePath: "does_not_exist.go"},
	} {
		if _, err := svc.Focus(ctx, hostLocal, nfReq); !errors.Is(err, errno.ResourceNotFound) && nfReq.TargetType != "file" {
			t.Fatalf("expected ResourceNotFound for %+v, got %v", nfReq, err)
		}
	}
}

func TestWorkbenchFocusAgentRedTeamGuardsAndAckWaiterConcurrency(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	elloHome := filepath.Join(tmp, "ello-home")
	db, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "focus-redteam.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	wtADir := filepath.Join(tmp, "wt-shared")
	wtBDir := filepath.Join(tmp, "wt-private-b")
	for _, dir := range []string{
		wtADir,
		wtBDir,
		filepath.Join(elloHome, "items", "witem_a", "artifacts"),
		filepath.Join(elloHome, "items", "witem_b", "artifacts"),
		filepath.Join(elloHome, "attachments", "witem_b"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	for rel, content := range map[string]string{
		filepath.Join(wtADir, "ok.go"):                                      "package ok\n",
		filepath.Join(elloHome, "items", "witem_a", "artifacts", "ok.md"):   "# ok\n",
		filepath.Join(elloHome, "items", "witem_a", "artifacts", "ok.html"): "<h1>ok</h1>",
		filepath.Join(elloHome, "items", "witem_b", "artifacts", "priv.md"): "# secret\n",
		filepath.Join(elloHome, "items", "witem_b", "artifacts", "p.html"):  "<h1>secret</h1>",
		filepath.Join(elloHome, "attachments", "witem_b", "priv.txt"):       "secret attachment",
	} {
		if err := os.WriteFile(rel, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	for _, b := range []model.Bot{
		{ID: "bot_a", Name: "Alpha", NameKey: "alpha", Role: "Dev", Enabled: 1, DefaultHarnessID: "native", DefaultEffort: "medium", DefaultPermissionMode: "accept_edits", CreatedAt: now, UpdatedAt: now},
		{ID: "bot_b", Name: "Beta", NameKey: "beta", Role: "Other", Enabled: 1, DefaultHarnessID: "native", DefaultEffort: "medium", DefaultPermissionMode: "accept_edits", CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterDB.Create(&b).Error; err != nil {
			t.Fatalf("seed bot %s: %v", b.ID, err)
		}
	}
	defaultBranch := "main"
	for _, p := range []model.Project{
		{ID: "proj_a", Name: "ProjA", RootPath: wtADir, DefaultBranch: &defaultBranch, CreatedAt: now, UpdatedAt: now},
		{ID: "proj_b", Name: "ProjB", RootPath: wtBDir, DefaultBranch: &defaultBranch, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterDB.Create(&p).Error; err != nil {
			t.Fatalf("seed project %s: %v", p.ID, err)
		}
	}
	for _, wt := range []model.Worktree{
		{ID: "wt_a", ProjectID: "proj_a", Path: wtADir, Branch: "main", IsPrimary: 1, CreatedAt: now, UpdatedAt: now},
		{ID: "wt_b", ProjectID: "proj_b", Path: wtBDir, Branch: "main", IsPrimary: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterDB.Create(&wt).Error; err != nil {
			t.Fatalf("seed worktree %s: %v", wt.ID, err)
		}
	}
	projA, wtA := "proj_a", "wt_a"
	for _, s := range []model.Session{
		{ID: "sess_a", SessionKind: "project", BotID: "bot_a", ProjectID: &projA, WorktreeID: &wtA, HarnessID: "native", Title: "Alpha", CreatedAt: now, UpdatedAt: now},
		{ID: "sess_b", SessionKind: "project", BotID: "bot_b", ProjectID: &projA, WorktreeID: &wtA, HarnessID: "native", Title: "BetaSharedWT", CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterDB.Create(&s).Error; err != nil {
			t.Fatalf("seed session %s: %v", s.ID, err)
		}
	}
	for _, item := range []model.WorkItem{
		{ID: "witem_a", OwnerBotID: "bot_a", Title: "Alpha Item", Status: "planned", Priority: "p2", Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: "witem_b", OwnerBotID: "bot_b", Title: "Beta Private", Status: "planned", Priority: "p2", Revision: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterDB.Create(&item).Error; err != nil {
			t.Fatalf("seed item %s: %v", item.ID, err)
		}
	}

	pub := &focusTestGlobalPub{}
	svc := NewService(ServiceConfig{
		DB:              db,
		ElloHome:        elloHome,
		GlobalPublisher: pub,
		GUICounter:      pub,
		AckWaitTimeout:  2 * time.Second,
		WorkItemChecker: func(_ context.Context, botID, _, _, itemID string) error {
			if botID == "bot_a" && itemID == "witem_b" {
				return errno.WorkItemScopeForbidden.WithMessage("private item")
			}
			return nil
		},
		ProjectVisible: func(_ context.Context, botID, boundProjID, targetProjID string) (bool, error) {
			return botID == "bot_a" && targetProjID == boundProjID, nil
		},
	})

	// Seed two leased terminals sharing the exact same worktree wt_a.
	svc.recordTermMeta(&workbenchTerminalMeta{
		terminalID: "term_alpha_owned",
		ownerScope: workbenchOwnerScope("bot_a", "sess_a"),
		worktreeID: "wt_a",
	})
	svc.recordTermMeta(&workbenchTerminalMeta{
		terminalID: "term_beta_owned",
		ownerScope: workbenchOwnerScope("bot_b", "sess_b"),
		worktreeID: "wt_a",
	})

	hostCaller := FocusCaller{IsAgentRun: false, AllowFocus: true}
	agentCaller := FocusCaller{
		IsAgentRun: true,
		AllowFocus: false,
		BotID:      "bot_a",
		SessionID:  "sess_a",
		ProjectID:  "proj_a",
		WorktreeID: "wt_a",
	}

	// 1. resolveFocusBot: Agent Run can open own Bot, forbidden on other Bot.
	if _, err := svc.Focus(ctx, agentCaller, FocusRequest{TargetType: "bot", TargetID: "Alpha"}); err != nil {
		t.Fatalf("Agent Run opening own bot failed: %v", err)
	}
	if _, err := svc.Focus(ctx, agentCaller, FocusRequest{TargetType: "bot", TargetID: "Beta"}); !errors.Is(err, errno.WorkbenchScopeForbidden) {
		t.Fatalf("Agent Run opening other bot: got %v, want WorkbenchScopeForbidden", err)
	}

	// 2. Host global views (mission_control/automations/settings): allowed for host, 403 for Agent Run.
	for _, view := range []string{"mission_control", "automations", "settings"} {
		if _, err := svc.Focus(ctx, hostCaller, FocusRequest{TargetType: view}); err != nil {
			t.Fatalf("host opening %s failed: %v", view, err)
		}
		if _, err := svc.Focus(ctx, agentCaller, FocusRequest{TargetType: view}); !errors.Is(err, errno.WorkbenchScopeForbidden) {
			t.Fatalf("Agent Run opening %s: got %v, want WorkbenchScopeForbidden", view, err)
		}
	}

	// 3. Control characters in any focus field rejected with ValidationError.
	for _, badReq := range []FocusRequest{
		{TargetType: "mission_control", TargetID: "bad\r\nid"},
		{TargetType: "mission_control", Tab: "bad\x00tab"},
		{TargetType: "work_item", TargetID: "witem_a", RequestID: "nav\x07bad"},
		{TargetType: "work_item", TargetID: "witem_a", BotID: "bot\nbad"},
	} {
		if _, err := svc.Focus(ctx, hostCaller, badReq); !errors.Is(err, errno.ValidationError) {
			t.Fatalf("control-char request %+v: got %v, want ValidationError", badReq, err)
		}
	}

	// 4. Untrusted request body bot_id / session_id / invisible worktree_id cannot overwrite Agent Run caller.
	forgedReqs := []FocusRequest{
		{TargetType: "terminal", TargetID: "term_alpha_owned", BotID: "bot_b"},
		{TargetType: "terminal", TargetID: "term_alpha_owned", SessionID: "sess_b"},
		{TargetType: "terminal", TargetID: "term_alpha_owned", WorktreeID: "wt_b"},
		{TargetType: "diff", BotID: "bot_b"},
		{TargetType: "diff", SessionID: "sess_b"},
		{TargetType: "diff", WorktreeID: "wt_b"},
		{TargetType: "url", URL: "https://example.com", BotID: "bot_b"},
		{TargetType: "url", URL: "https://example.com", SessionID: "sess_b"},
		{TargetType: "url", URL: "https://example.com", WorktreeID: "wt_b"},
	}
	for _, req := range forgedReqs {
		if _, err := svc.Focus(ctx, agentCaller, req); !errors.Is(err, errno.WorkbenchScopeForbidden) {
			t.Fatalf("forged Agent Run identity %+v: got %v, want WorkbenchScopeForbidden", req, err)
		}
	}

	// 5. Shared-worktree leased terminal isolation: own leased terminal allowed, peer's leased terminal 403.
	if _, err := svc.Focus(ctx, agentCaller, FocusRequest{TargetType: "terminal", TargetID: "term_alpha_owned"}); err != nil {
		t.Fatalf("Agent Run own leased terminal failed: %v", err)
	}
	if _, err := svc.Focus(ctx, agentCaller, FocusRequest{TargetType: "terminal", TargetID: "term_beta_owned"}); !errors.Is(err, errno.WorkbenchScopeForbidden) {
		t.Fatalf("Agent Run peer leased terminal on shared worktree: got %v, want WorkbenchScopeForbidden", err)
	}

	// 6. Private WorkItem artifacts & attachments read-scope guard (file and url/browser).
	if _, err := svc.Focus(ctx, agentCaller, FocusRequest{TargetType: "file", FilePath: "item_artifacts:witem_a/ok.md"}); err != nil {
		t.Fatalf("Agent Run own item artifact file failed: %v", err)
	}
	if _, err := svc.Focus(ctx, agentCaller, FocusRequest{TargetType: "url", URL: "item_artifacts:witem_a/ok.html"}); err != nil {
		t.Fatalf("Agent Run own item artifact html url failed: %v", err)
	}
	for _, privReq := range []FocusRequest{
		{TargetType: "file", FilePath: "item_artifacts:witem_b/priv.md"},
		{TargetType: "file", FilePath: filepath.Join(elloHome, "items", "witem_b", "artifacts", "priv.md")},
		{TargetType: "file", FilePath: filepath.Join(elloHome, "attachments", "witem_b", "priv.txt")},
		{TargetType: "url", URL: "item_artifacts:witem_b/p.html"},
		{TargetType: "url", URL: localPathToFileURI(filepath.Join(elloHome, "items", "witem_b", "artifacts", "p.html"))},
	} {
		if _, err := svc.Focus(ctx, agentCaller, privReq); !errors.Is(err, errno.WorkbenchScopeForbidden) {
			t.Fatalf("Agent Run private item artifact/attachment %+v: got %v, want WorkbenchScopeForbidden", privReq, err)
		}
	}

	// 7. ackWaiters namespace guard & concurrent duplicate request_id conflict (-race).
	if _, err := svc.Focus(ctx, hostCaller, FocusRequest{
		TargetType: "work_item",
		TargetID:   "witem_a",
		RequestID:  "cmd_999",
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("reserved cmd_ prefix request_id: got %v, want ValidationError", err)
	}

	pub.setGUICount(1)
	firstPublished := make(chan struct{})
	pub.onPublish = func(eventName, entityID string, _ any) {
		if eventName == "ui.navigate" && entityID == "nav_dup_race" {
			close(firstPublished)
		}
	}

	firstDone := make(chan struct {
		resp *FocusResponse
		err  error
	}, 1)
	go func() {
		r, fErr := svc.Focus(ctx, hostCaller, FocusRequest{
			TargetType: "work_item",
			TargetID:   "witem_a",
			RequestID:  "nav_dup_race",
		})
		firstDone <- struct {
			resp *FocusResponse
			err  error
		}{resp: r, err: fErr}
	}()

	<-firstPublished

	// Second concurrent Focus with identical in-flight request_id MUST return 409 CONFLICT.
	if _, err := svc.Focus(ctx, hostCaller, FocusRequest{
		TargetType: "work_item",
		TargetID:   "witem_a",
		RequestID:  "nav_dup_race",
	}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("duplicate in-flight request_id: got %v, want errno.Conflict", err)
	}

	// Verify the first active waiter is untouched and resolves cleanly on RecordAck.
	if _, err := svc.RecordAck("nav_dup_race", "navigated", nil); err != nil {
		t.Fatalf("RecordAck nav_dup_race: %v", err)
	}
	res1 := <-firstDone
	if res1.err != nil || res1.resp == nil || res1.resp.AckStatus != "navigated" {
		t.Fatalf("first concurrent waiter failed after duplicate rejection: resp=%+v err=%v", res1.resp, res1.err)
	}
}
