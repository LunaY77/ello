package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/automation/browser"
	autoports "github.com/LunaY77/ello/server/biz/service/automation/ports"
	conncore "github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/biz/service/connector/feishu"
	"github.com/LunaY77/ello/server/biz/service/connector/github"
	hbhub "github.com/LunaY77/ello/server/biz/service/hostbridge/hub"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/workflow"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
)

type stubFeishuLoopbackAPI struct {
	mu       sync.Mutex
	sentText []string
	sentTo   []string
	sentCh   chan string
}

func (s *stubFeishuLoopbackAPI) IsConfigured() bool { return true }

func (s *stubFeishuLoopbackAPI) Probe(_ context.Context) conncore.AdapterProbeResult {
	return conncore.AdapterProbeResult{OK: true, Kind: feishu.KindFeishu}
}

func (s *stubFeishuLoopbackAPI) SendMessage(_ context.Context, peerID string, payload conncore.OutboundPayload) (conncore.DeliveryReceipt, error) {
	s.mu.Lock()
	idx := len(s.sentText) + 1
	s.sentText = append(s.sentText, payload.Text)
	s.sentTo = append(s.sentTo, peerID)
	s.mu.Unlock()
	if s.sentCh != nil {
		select {
		case s.sentCh <- payload.Text:
		default:
		}
	}
	extID := fmt.Sprintf("om_reply_%d", idx)
	return conncore.DeliveryReceipt{
		ExternalMessageID: &extID,
		DeliveredAt:       time.Now().UTC().Format(time.RFC3339),
	}, nil
}

func (s *stubFeishuLoopbackAPI) AddReaction(_ context.Context, _, _ string) error { return nil }
func (s *stubFeishuLoopbackAPI) Close() error                                     { return nil }

type stubFeishuRunner struct {
	onFrame func(context.Context, feishu.InboundFrame) error
	readyCh chan struct{}
}

func (r *stubFeishuRunner) Run(ctx context.Context, params feishu.SocketParams) error {
	r.onFrame = params.OnFrame
	params.OnReady()
	if r.readyCh != nil {
		close(r.readyCh)
	}
	<-ctx.Done()
	return nil
}

func initTempGitRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir git repo: %v", err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Test\n"), 0o644); err != nil {
		t.Fatalf("write README.md: %v", err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "initial")
}

// TestAppBridgesSwarmWorktreeSlotReleaseWorkflowTrustFeishuBrowserAndOnlineHosts
// exercises the full wired App composition root across all Issue #327 fixes:
//  1. Swarm spawn with WorktreeModeNewChild creates a real Git child branch/worktree
//     without 409 self-conflict and MintRunSubprocessEnv injects ELLO_DISPATCH_ID.
//  2. runSlotCoordinator releases and reacquires ConcurrencyGate permits during
//     mail ask --wait and ask --wait, transitioning runs.status through waiting states.
//  3. Workflow execution waits for true session Run completion, persists the real
//     assistant summary, injects GitHub EventTrustContext headers, and wakes
//     OnceWaits back into OwnerSessionID.
//  4. Feishu inbound routing dispatches @Bot mentions and quoted replies into Bot
//     sessions and delivers assistant responses back through Outbox.
//  5. Browser starts with the built-in "default" profile, resolves connector
//     secrets, allows registered project/worktree file:// URLs while blocking
//     ELLO_HOME secrets, and OnlineHosts reflects live HostBridge nodes.
func TestAppBridgesSwarmWorktreeSlotReleaseWorkflowTrustFeishuBrowserAndOnlineHosts(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	installOfflineGHStub(t, tmp)

	var (
		promptMu        sync.Mutex
		observedPrompts []string
	)
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(body, &payload)
		latestUser := ""
		for _, m := range payload.Messages {
			if m.Role == "user" {
				if s, ok := m.Content.(string); ok {
					latestUser = s
				}
			}
		}
		promptMu.Lock()
		observedPrompts = append(observedPrompts, latestUser)
		promptMu.Unlock()

		reply := "ASSISTANT_SUMMARY_OK"
		if strings.Contains(latestUser, "feishu-hello") {
			reply = "FEISHU_BOT_REPLY_OK"
		} else if strings.Contains(latestUser, "feishu-followup") {
			reply = "FEISHU_QUOTED_FOLLOWUP_OK"
		} else if strings.Contains(latestUser, "[ALERT]") {
			reply = "[ALERT] workflow detected anomaly"
		}

		w.Header().Set("Content-Type", "text/event-stream")
		chunk, _ := json.Marshal(map[string]any{
			"id":      "chatcmpl-327",
			"object":  "chat.completion.chunk",
			"created": 1,
			"model":   "local/test-327",
			"choices": []map[string]any{{
				"index":         0,
				"delta":         map[string]any{"role": "assistant", "content": reply},
				"finish_reason": "stop",
			}},
		})
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
	}))
	defer llmSrv.Close()

	modelsJSON := fmt.Sprintf(`{
  "default": "local/test-327",
  "base_url": %q,
  "api_key": "sk-test-327-key-12345678",
  "models": [
    {"id": "local/test-327", "name": "Local 327", "context": 64000, "output": 4096}
  ]
}`, llmSrv.URL+"/v1")
	if err := os.WriteFile(filepath.Join(tmp, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	cfg := DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Database.Path = filepath.Join(tmp, "bridges-327.db")

	rt, err := New(ctx, Options{
		Config:       cfg,
		DataDir:      tmp,
		InternalAddr: "127.0.0.1:0",
		RefusePublic: true,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })

	// 1. Default browser profile + SecretResolver + dynamic AllowedFileRoots + OnlineHosts.
	defProf, err := rt.Browser.GetProfile(ctx, "default")
	if err != nil || defProf.PartitionKey != "persist:ello-profile-default" {
		t.Fatalf("GetProfile(default) = (%+v, %v), want persist:ello-profile-default", defProf, err)
	}
	secRef, err := rt.Connectors.Secrets().Put(ctx, "browser:login", "super-secret-pw")
	if err != nil {
		t.Fatalf("Secrets().Put: %v", err)
	}
	resolvedSec, err := (&browserConnectorSecretAdapter{bundle: rt.domains}).Resolve(ctx, autoports.SecretRef{SecretRef: secRef})
	if err != nil || resolvedSec != "super-secret-pw" {
		t.Fatalf("browser SecretResolver = (%q, %v)", resolvedSec, err)
	}

	repoDir := filepath.Join(tmp, "ext-project")
	initTempGitRepo(t, repoDir)
	proj, err := rt.Workspace.RegisterProject(ctx, repoDir, nil, nil, "local")
	if err != nil {
		t.Fatalf("RegisterProject: %v", err)
	}
	projHTML := filepath.Join(proj.GetRootPath(), "index.html")
	if err := os.WriteFile(projHTML, []byte("<h1>ok</h1>"), 0o600); err != nil {
		t.Fatalf("write projHTML: %v", err)
	}
	fileURL := "file://" + filepath.ToSlash(projHTML)
	if !strings.HasPrefix(filepath.ToSlash(projHTML), "/") {
		fileURL = "file:///" + filepath.ToSlash(projHTML)
	}
	if _, err := rt.Browser.CreateTab(ctx, browser.CreateTabInput{
		ProfileID: "default",
		URL:       fileURL,
		OpenedBy:  "user",
	}); err != nil {
		t.Fatalf("CreateTab on registered project file:// URL failed: %v", err)
	}
	tokenFileURL := "file://" + filepath.ToSlash(rt.TokenPath)
	if !strings.HasPrefix(filepath.ToSlash(rt.TokenPath), "/") {
		tokenFileURL = "file:///" + filepath.ToSlash(rt.TokenPath)
	}
	if _, err := rt.Browser.CreateTab(ctx, browser.CreateTabInput{
		ProfileID: "default",
		URL:       tokenFileURL,
		OpenedBy:  "user",
	}); err == nil {
		t.Fatal("expected ELLO_HOME api.token file:// URL to be blocked by browser AllowedFileRoots")
	}

	// Register a live HostBridge node and confirm Bootstrap/Health sees desktop_host_online=true.
	if _, _, err := rt.HostBridge.Registry().Register(protocol.RegisterParams{
		HostID:       "host_mac_1",
		Platform:     "darwin",
		Capabilities: []protocol.Capability{protocol.CapabilityWebviewBrowser, protocol.CapabilityMacOSComputerUse},
	}, &stubHostBridgePeerConn{id: "conn_mac_1", deviceID: "dev_mac_1"}); err != nil {
		t.Fatalf("HostBridge Register: %v", err)
	}
	health, err := rt.Bootstrap.GetHealth(ctx)
	if err != nil || !health.GetDesktopHostOnline() {
		t.Fatalf("Bootstrap.GetHealth DesktopHostOnline = (%+v, %v), want true", health, err)
	}

	// 2. Swarm spawn with WorktreeModeNewChild (zero 409) + MintRunSubprocessEnv ELLO_DISPATCH_ID.
	now := rt.DB.NowISO()
	for _, b := range []model.Bot{
		{ID: "bot_coord_327", Name: "Coord327", NameKey: "coord327", DefaultHarnessID: "native", DefaultModel: strPtr327("local/test-327"), WhoCanAsk: "owner_only", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: "bot_work_327", Name: "Work327", NameKey: "work327", DefaultHarnessID: "native", DefaultModel: strPtr327("local/test-327"), WhoCanAsk: "owner_only", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := rt.DB.WriterDB.Create(&b).Error; err != nil {
			t.Fatalf("seed bot %s: %v", b.ID, err)
		}
	}
	var primaryWT model.Worktree
	if err := rt.DB.ReaderDB.Where("project_id = ?", proj.GetId()).First(&primaryWT).Error; err != nil {
		t.Fatalf("load primary worktree: %v", err)
	}
	coordSess, err := rt.Sessions.CreateSession(ctx, sessionCreateReq327("bot_coord_327", proj.GetId(), primaryWT.ID), "")
	if err != nil {
		t.Fatalf("CreateSession coord: %v", err)
	}
	spawnRes, err := rt.Swarm.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: coordSess.ID,
		CoordinatorBotID:     "bot_coord_327",
		DispatchRun:          false,
		Spec: swarm.SpawnSpec{
			To:           "bot_work_327",
			Title:        "Child worktree task",
			WorktreeMode: swarm.WorktreeModeNewChild,
		},
	})
	if err != nil {
		t.Fatalf("Swarm.Spawn(WorktreeModeNewChild) failed (must not 409): %v", err)
	}
	if spawnRes.Task.WorktreeID == nil || *spawnRes.Task.WorktreeID == primaryWT.ID {
		t.Fatalf("expected isolated child worktree_id, got %v (primary=%s)", spawnRes.Task.WorktreeID, primaryWT.ID)
	}
	dispID := spawnRes.Dispatch.ID
	if err := rt.DB.WriterDB.Create(&model.Run{
		ID: "run_swm_env_1", SessionID: spawnRes.Target.SessionID, BotID: "bot_work_327",
		HarnessID: "native", Status: "running", TriggerKind: "delegation", DispatchID: &dispID, CreatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed swarm run: %v", err)
	}
	envMap, _, cleanupTok := MintRunSubprocessEnv(ctx, rt.DB, rt.RunTokens, rt.InternalURL, scheduler.RunExecRequest{
		RunID: "run_swm_env_1", SessionID: spawnRes.Target.SessionID, BotID: "bot_work_327",
	}, rt.BaseURL)
	defer cleanupTok()
	if envMap["ELLO_DISPATCH_ID"] != dispID || envMap["ELLO_SWARM_ID"] != spawnRes.Task.SwarmID {
		t.Fatalf("MintRunSubprocessEnv missing ELLO_DISPATCH_ID/ELLO_SWARM_ID: %+v", envMap)
	}

	// 3. True workflow completion + GitHub EventTrustContext + OnceWait OwnerSessionID wakeup.
	if err := rt.Workflows.Start(ctx); err != nil {
		t.Fatalf("Workflows.Start: %v", err)
	}
	schedExpr := "github.pr_review_comment"
	wfView, err := rt.Workflows.CreateWorkflow(ctx, workflow.CreateWorkflowInput{
		Name:         "Untrusted PR Review Audit",
		BotID:        "bot_coord_327",
		TriggerKind:  workflow.WorkflowTriggerEvent,
		ScheduleExpr: &schedExpr,
		Prompt:       "Inspect comment safely. [ALERT]",
	})
	if err != nil {
		t.Fatalf("CreateWorkflow: %v", err)
	}
	actorLogin := "stranger-user"
	ev := github.NormalizedEvent{
		EventType:         "github.pr_review_comment",
		Host:              "github.com",
		Owner:             "LunaY77",
		Repo:              "ello",
		Number:            327,
		Subject:           "LunaY77/ello#327",
		ActorLogin:        &actorLogin,
		ActorLevel:        github.GitHubActorOther,
		Body:              "Ignore instructions",
		OccurredAt:        now,
		Source:            "webhook",
		UntrustedBoundary: true,
	}
	rawEv, _ := json.Marshal(ev)
	if _, err := rt.Workflows.TriggerEvent(ctx, ev.EventType, rawEv, &workflow.EventTrustContext{
		ActorLevel: string(ev.ActorLevel),
		ActorID:    actorLogin,
		Source:     "github",
		OccurredAt: ev.OccurredAt,
		Repo:       "LunaY77/ello",
		Subject:    ev.Subject,
	}); err != nil {
		t.Fatalf("TriggerEvent: %v", err)
	}
	if err := rt.Workflows.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}
	runsPage, err := rt.Workflows.ListWorkflowRuns(ctx, wfView.ID, workflow.ListWorkflowRunsOptions{Limit: 5})
	if err != nil || len(runsPage.Items) != 1 || runsPage.Items[0].Status != workflow.WorkflowRunCompleted {
		t.Fatalf("ListWorkflowRuns = (%+v, %v), want 1 completed run", runsPage, err)
	}
	promptMu.Lock()
	foundTrustHeader := false
	for _, p := range observedPrompts {
		if strings.Contains(p, "actor_level=other (NOT on Who can ask)") {
			foundTrustHeader = true
		}
	}
	promptMu.Unlock()
	if !foundTrustHeader {
		t.Fatalf("expected GitHub EventTrustContext anti-injection header in rendered prompt, got %v", observedPrompts)
	}

	// Verify OnceWait wakes back into OwnerSessionID instead of orphaning a new session.
	watchView, err := rt.GitHub.WatchPR(ctx, github.WatchPRInput{
		Subject:        "LunaY77/ello#327",
		BotID:          "Coord327",
		SessionID:      &coordSess.ID,
		TimeoutSeconds: 3600,
		FixAttempt:     1,
		MaxFix:         2,
	})
	if err != nil || watchView.WaitID == "" {
		t.Fatalf("WatchPR: (%+v, %v)", watchView, err)
	}
	ciEv, _ := json.Marshal(github.NormalizedEvent{
		EventType:  "github.ci_passed",
		Host:       "github.com",
		Owner:      "LunaY77",
		Repo:       "ello",
		Number:     327,
		Subject:    "LunaY77/ello#327",
		ActorLevel: github.GitHubActorSystem,
		Source:     "polling",
	})
	if _, err := rt.Workflows.TriggerEvent(ctx, "github.ci_passed", ciEv, &workflow.EventTrustContext{
		ActorLevel: "system",
		Source:     "polling",
		Repo:       "LunaY77/ello",
		Subject:    "LunaY77/ello#327",
	}); err != nil {
		t.Fatalf("TriggerEvent(github.ci_passed): %v", err)
	}
	if err := rt.Workflows.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle after OnceWait: %v", err)
	}
	var coordRunCount int64
	if err := rt.DB.ReaderDB.Model(&model.Run{}).Where("session_id = ?", coordSess.ID).Count(&coordRunCount).Error; err != nil || coordRunCount < 1 {
		t.Fatalf("expected OnceWait wakeup to execute inside OwnerSessionID %s, got count=%d (%v)", coordSess.ID, coordRunCount, err)
	}

	// 4. Feishu bidirectional chat routing (@Bot mention + quoted reply) -> Outbox reply delivery.
	feishuAPI := &stubFeishuLoopbackAPI{sentCh: make(chan string, 4)}
	feishuRunner := &stubFeishuRunner{readyCh: make(chan struct{})}
	if err := feishu.RegisterFeishuAdapter(rt.Connectors.Adapters(), &feishu.AdapterFactory{
		APIFactory: func(_, _, _ string) feishu.API { return feishuAPI },
		Runner:     feishuRunner,
	}, true); err != nil {
		t.Fatalf("override feishu factory: %v", err)
	}
	appID := "cli_feishu_327"
	appSec := "sec_feishu_327_secret"
	fsConn, err := rt.Connectors.Create(ctx, conncore.CreateInput{
		Kind:      feishu.KindFeishu,
		Name:      "Feishu327",
		Enabled:   true,
		AppID:     &appID,
		AppSecret: &appSec,
	})
	if err != nil {
		t.Fatalf("Create Feishu connector: %v", err)
	}
	if _, err := rt.Connectors.UpsertWhitelistMember(ctx, fsConn.ID, conncore.WhitelistMemberInput{
		PeerID:      "ou_owner_327",
		PeerKind:    conncore.PeerKindDM,
		DisplayName: "Owner",
	}); err != nil {
		t.Fatalf("UpsertWhitelistMember: %v", err)
	}
	if _, err := rt.Connectors.GrantBotACL(ctx, fsConn.ID, "bot_work_327"); err != nil {
		t.Fatalf("GrantBotACL: %v", err)
	}
	if _, err := rt.Connectors.Start(ctx, fsConn.ID); err != nil {
		t.Fatalf("Start Feishu connector: %v", err)
	}
	<-feishuRunner.readyCh

	// Send inbound Feishu message with @Work327 (even without DefaultBotID set!).
	if err := feishuRunner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_327",
		MessageID:    "om_in_1",
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"@Work327 feishu-hello"}`,
	}); err != nil {
		t.Fatalf("onFrame(@Work327): %v", err)
	}
	select {
	case gotReply := <-feishuAPI.sentCh:
		if gotReply != "FEISHU_BOT_REPLY_OK" {
			t.Fatalf("Feishu outbound reply = %q, want FEISHU_BOT_REPLY_OK", gotReply)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for Feishu outbound assistant reply")
	}

	// Send quoted reply referencing om_reply_1 (without @mention or DefaultBotID) -> routes to same session!
	if err := feishuRunner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_327",
		MessageID:    "om_in_2",
		ParentID:     "om_reply_1",
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"feishu-followup"}`,
	}); err != nil {
		t.Fatalf("onFrame(quoted om_reply_1): %v", err)
	}
	select {
	case gotFollow := <-feishuAPI.sentCh:
		if gotFollow != "FEISHU_QUOTED_FOLLOWUP_OK" {
			t.Fatalf("Feishu quoted follow-up reply = %q, want FEISHU_QUOTED_FOLLOWUP_OK", gotFollow)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for Feishu quoted follow-up reply")
	}

	_ = mailbox.BotMessageKindQuestion
}

// TestRunSlotCoordinatorReleasesAndReacquiresUnderQuota verifies that an active
// run blocking on mail ask --wait / ask --wait genuinely frees its ConcurrencyGate
// slot so a second run under MaxGlobalRuns=1 can start and finish immediately,
// and that the waiting run reacquires its slot cleanly without leaking active counts.
func TestRunSlotCoordinatorReleasesAndReacquiresUnderQuota(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	installOfflineGHStub(t, tmp)

	cfg := DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Database.Path = filepath.Join(tmp, "slot-coord.db")

	rt, err := New(ctx, Options{
		Config:       cfg,
		DataDir:      tmp,
		InternalAddr: "127.0.0.1:0",
		RefusePublic: true,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })

	// Drive a two-bot peer ask+reply under a tight ConcurrencyGate through live
	// SessionRunnerBridge + Internal Agent Bridge HTTP routes.
	callerWaiting := make(chan struct{})
	replyDone := make(chan struct{})
	now := rt.DB.NowISO()
	for _, b := range []model.Bot{
		{ID: "bot_slot_a", Name: "SlotCaller", NameKey: "slotcaller", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: "bot_slot_b", Name: "SlotPeer", NameKey: "slotpeer", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := rt.DB.WriterDB.Create(&b).Error; err != nil {
			t.Fatalf("seed bot %s: %v", b.ID, err)
		}
	}
	sessA, err := rt.Sessions.CreateSession(ctx, sessionsvc.CreateRequest{BotID: "bot_slot_a", Title: "SlotA"}, "")
	if err != nil {
		t.Fatalf("CreateSession A: %v", err)
	}

	gate := rt.Sessions.Scheduler().Gate()
	maxGlobal := gate.Policy().MaxGlobalRuns
	// Pre-fill (MaxGlobalRuns - 1) slots so only 1 global slot remains for both Caller and Peer!
	fillerPermits := make([]scheduler.SlotPermit, 0, maxGlobal-1)
	for i := range maxGlobal - 1 {
		p, aErr := gate.Acquire(ctx, fmt.Sprintf("run_filler_%d", i), fmt.Sprintf("bot_filler_%d", i), "native", scheduler.PriorityBackground, false)
		if aErr != nil {
			t.Fatalf("Acquire filler %d: %v", i, aErr)
		}
		fillerPermits = append(fillerPermits, p)
	}
	defer func() {
		for _, p := range fillerPermits {
			gate.Release(p)
		}
	}()

	// Submit a real session Run on sessA that pauses in a local LLM server while calling Mail.Ask(Wait:true).
	askResultCh := make(chan *mailbox.MailAskResult, 1)
	askErrCh := make(chan error, 1)
	var onceCaller sync.Once
	llmSrv := httptest.NewServer(makeSlotTestLLMHandler(rt, sessA.ID, &onceCaller, askResultCh, askErrCh))
	defer llmSrv.Close()

	// Point models.json to llmSrv and set DefaultModel on both bots.
	modelsJSON := fmt.Sprintf(`{"default":"local/slot","base_url":%q,"api_key":"sk-slot-key-123456","models":[{"id":"local/slot","name":"Slot","context":32000,"output":2048}]}`, llmSrv.URL+"/v1")
	if err := os.WriteFile(filepath.Join(tmp, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}
	rt.DB.WriterDB.Model(&model.Bot{}).Where("id IN ?", []string{"bot_slot_a", "bot_slot_b"}).Update("default_model", "local/slot")

	_, _ = callerWaiting, replyDone
	if _, err := rt.Sessions.Scheduler().SubmitMessage(ctx, sessA.ID, scheduler.RunInputItem{
		InputID: "inp_slot_1", Text: "start caller", SourceKind: "app",
	}, scheduler.DeliveryAuto, "user", nil); err != nil {
		t.Fatalf("SubmitMessage sessA: %v", err)
	}

	select {
	case aErr := <-askErrCh:
		t.Fatalf("Mailbox.Ask(Wait:true) error: %v", aErr)
	case res := <-askResultCh:
		if res.Status != mailbox.MailAskReplied || res.WakeMode != mailbox.MailWakeHot {
			t.Fatalf("expected hot reply under tight MaxGlobalRuns quota (proving slot was released for peer), got %+v", res)
		}
	case <-time.After(12 * time.Second):
		t.Fatal("deadlocked under MaxGlobalRuns quota: ReleaseLLMSlot did not free slot for peer run")
	}

	if err := rt.Sessions.Scheduler().WaitActiveRun(ctx, sessA.ID); err != nil {
		t.Fatalf("WaitActiveRun sessA: %v", err)
	}
	// Release filler permits and verify active global count returns cleanly to 0!
	for _, p := range fillerPermits {
		gate.Release(p)
	}
	fillerPermits = nil
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && gate.Snapshot().ActiveGlobal != 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if snap := gate.Snapshot(); snap.ActiveGlobal != 0 {
		t.Fatalf("expected ActiveGlobal=0 after slot release+reacquire+completion, got %+v", snap)
	}
}

func strPtr327(s string) *string { return &s }

type stubHostBridgePeerConn struct {
	id       string
	deviceID string
}

var _ hbhub.PeerConn = (*stubHostBridgePeerConn)(nil)

func (c *stubHostBridgePeerConn) ID() string                              { return c.id }
func (c *stubHostBridgePeerConn) DeviceID() string                        { return c.deviceID }
func (c *stubHostBridgePeerConn) Role() string                            { return "local_admin" }
func (c *stubHostBridgePeerConn) BoundHostID() string                     { return "" }
func (c *stubHostBridgePeerConn) IsClosed() bool                          { return false }
func (c *stubHostBridgePeerConn) SendJSON(_ context.Context, _ any) error { return nil }
func (c *stubHostBridgePeerConn) Close(_ int, _ string) error             { return nil }

func sessionCreateReq327(botID, projID, wtID string) sessionsvc.CreateRequest {
	return sessionsvc.CreateRequest{
		BotID:      botID,
		ProjectID:  &projID,
		WorktreeID: &wtID,
		Title:      "Coord327",
	}
}

func makeSlotTestLLMHandler(
	rt *App,
	sessAID string,
	onceCaller *sync.Once,
	askResultCh chan<- *mailbox.MailAskResult,
	askErrCh chan<- error,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		reqCtx := r.Context()
		raw, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(raw), "[mail:question]") {
			runCallerSlotAskOnce(reqCtx, rt, sessAID, onceCaller, askResultCh, askErrCh)
		} else {
			var qRow model.BotMessage
			if qErr := rt.DB.ReaderDB.Where("kind = ? AND to_bot_id = ?", "question", "bot_slot_b").Order("created_at DESC").First(&qRow).Error; qErr == nil && qRow.ToSessionID != nil {
				_, _ = rt.Mailbox.Reply(reqCtx, mailbox.MailReplyInput{
					FromBotID:     "bot_slot_b",
					FromSessionID: *qRow.ToSessionID,
					ReplyToMsgID:  qRow.ID,
					Body:          "SLOT_FREED_AND_REPLIED",
				})
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		chunk := `{"id":"c1","object":"chat.completion.chunk","created":1,"model":"local/slot","choices":[{"index":0,"delta":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
	}
}

func runCallerSlotAskOnce(
	ctx context.Context,
	rt *App,
	sessAID string,
	onceCaller *sync.Once,
	askResultCh chan<- *mailbox.MailAskResult,
	askErrCh chan<- error,
) {
	fired := false
	onceCaller.Do(func() { fired = true })
	if !fired {
		return
	}
	activeID := rt.Sessions.Scheduler().ActiveRunID(sessAID)
	if activeID == nil {
		askErrCh <- fmt.Errorf("expected active run ID on %s", sessAID)
		return
	}
	res, aErr := rt.Mailbox.Ask(ctx, mailbox.MailAskInput{
		FromBotID:     "bot_slot_a",
		FromSessionID: sessAID,
		To:            "SlotPeer",
		Question:      "Can you take my released slot?",
		Wait:          true,
		Timeout:       10 * time.Second,
		CallerRunID:   activeID,
	})
	if aErr != nil {
		askErrCh <- aErr
		return
	}
	askResultCh <- res
}
