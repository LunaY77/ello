package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	conncore "github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/biz/service/connector/feishu"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
)

type recordedFeishuOutbound struct {
	peerID    string
	messageID string
	payload   conncore.OutboundPayload
}

type recordingFeishuNeedsYouAPI struct {
	mu      sync.Mutex
	records []recordedFeishuOutbound
	notify  chan recordedFeishuOutbound
}

func newRecordingFeishuNeedsYouAPI() *recordingFeishuNeedsYouAPI {
	return &recordingFeishuNeedsYouAPI{
		notify: make(chan recordedFeishuOutbound, 64),
	}
}

func (a *recordingFeishuNeedsYouAPI) IsConfigured() bool { return true }

func (a *recordingFeishuNeedsYouAPI) Probe(_ context.Context) conncore.AdapterProbeResult {
	return conncore.AdapterProbeResult{OK: true, Kind: feishu.KindFeishu}
}

func (a *recordingFeishuNeedsYouAPI) SendMessage(_ context.Context, peerID string, payload conncore.OutboundPayload) (conncore.DeliveryReceipt, error) {
	a.mu.Lock()
	msgID := fmt.Sprintf("om_ny_out_%d", len(a.records)+1)
	rec := recordedFeishuOutbound{
		peerID:    peerID,
		messageID: msgID,
		payload:   payload,
	}
	a.records = append(a.records, rec)
	a.mu.Unlock()
	select {
	case a.notify <- rec:
	default:
	}
	return conncore.DeliveryReceipt{
		ExternalMessageID: &msgID,
		DeliveredAt:       time.Now().UTC().Format(time.RFC3339),
	}, nil
}

func (a *recordingFeishuNeedsYouAPI) AddReaction(_ context.Context, _, _ string) error { return nil }

func (a *recordingFeishuNeedsYouAPI) Close() error { return nil }

func (a *recordingFeishuNeedsYouAPI) waitForMatch(t *testing.T, pred func(recordedFeishuOutbound) bool) recordedFeishuOutbound {
	t.Helper()
	a.mu.Lock()
	for _, r := range a.records {
		if pred(r) {
			a.mu.Unlock()
			return r
		}
	}
	a.mu.Unlock()

	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	for {
		select {
		case rec := <-a.notify:
			if pred(rec) {
				return rec
			}
		case <-timer.C:
			a.mu.Lock()
			snapshot := append([]recordedFeishuOutbound(nil), a.records...)
			a.mu.Unlock()
			t.Fatalf("timed out waiting for matching Feishu outbound message; observed %d messages: %+v", len(snapshot), snapshot)
		}
	}
}

func (a *recordingFeishuNeedsYouAPI) countMatching(pred func(recordedFeishuOutbound) bool) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, r := range a.records {
		if pred(r) {
			n++
		}
	}
	return n
}

type needsYouTestHarness struct {
	rt         *App
	coord      *connectorNeedsYouCoordinator
	feishuAPI  *recordingFeishuNeedsYouAPI
	runner     *stubFeishuNeedsYouRunner
	connID     string
	botID      string
	feishuSID  string
	desktopSID string
}

type stubFeishuNeedsYouRunner struct {
	onFrame func(context.Context, feishu.InboundFrame) error
	readyCh chan struct{}
}

func (r *stubFeishuNeedsYouRunner) Run(ctx context.Context, params feishu.SocketParams) error {
	r.onFrame = params.OnFrame
	params.OnReady()
	if r.readyCh != nil {
		close(r.readyCh)
	}
	<-ctx.Done()
	return nil
}

func setupFeishuNeedsYouHarness(t *testing.T) *needsYouTestHarness {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	writeOfflineGHStubForWakeTest(t, tmp)

	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		probeText := extractLatestUserPromptFromOpenAIBody(body)

		reply := "FEISHU_DEFAULT_REPLY"
		switch {
		case strings.Contains(probeText, "[work_item_ask_answered]"):
			reply = "CHOICE_WAKE_CONTINUED_OK"
		case strings.Contains(probeText, "[System Receipt: Bot Offer Accepted]"):
			reply = "BOT_OFFER_WAKE_CONTINUED_OK"
		case strings.Contains(probeText, "[System Receipt: Bot Offer Declined]"):
			reply = "BOT_OFFER_DECLINED_CONTINUED_OK"
		case strings.Contains(probeText, "normal-chat-after-approvals"):
			reply = "NORMAL_CHAT_PASSTHROUGH_OK"
		case strings.Contains(probeText, "init-feishu-chat"):
			reply = "FEISHU_SESSION_READY"
		}

		w.Header().Set("Content-Type", "text/event-stream")
		chunk, _ := json.Marshal(map[string]any{
			"id":      "c-ny",
			"object":  "chat.completion.chunk",
			"created": 1,
			"model":   "local/ny-model",
			"choices": []map[string]any{{
				"index":         0,
				"delta":         map[string]any{"role": "assistant", "content": reply},
				"finish_reason": "stop",
			}},
		})
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
	}))
	t.Cleanup(llmSrv.Close)

	modelsJSON := fmt.Sprintf(`{
  "default": "local/ny-model",
  "base_url": %q,
  "api_key": "sk-ny-test-key-123456",
  "models": [{"id": "local/ny-model", "name": "Local NY", "context": 64000, "output": 4096}]
}`, llmSrv.URL+"/v1")
	if err := os.WriteFile(filepath.Join(tmp, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	cfg := DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Database.Path = filepath.Join(tmp, "feishu-needs-you.db")

	rt, err := New(ctx, Options{
		Config:       cfg,
		DataDir:      tmp,
		RefusePublic: true,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}

	bgCtx, cancelBG := context.WithCancel(ctx)
	var bgWG sync.WaitGroup
	t.Cleanup(func() {
		cancelBG()
		if rt.domains != nil && rt.domains.inboundBridge != nil {
			rt.domains.inboundBridge.Close()
		}
		bgWG.Wait()
		_ = rt.Shutdown(context.Background())
	})

	feishuAPI := newRecordingFeishuNeedsYouAPI()
	runner := &stubFeishuNeedsYouRunner{readyCh: make(chan struct{})}
	if err := feishu.RegisterFeishuAdapter(rt.Connectors.Adapters(), &feishu.AdapterFactory{
		APIFactory: func(_, _, _ string) feishu.API { return feishuAPI },
		Runner:     runner,
	}, true); err != nil {
		t.Fatalf("RegisterFeishuAdapter: %v", err)
	}

	now := rt.DB.NowISO()
	modelName := "local/ny-model"
	botID := "bot_ny_main"
	if err := rt.DB.WriterDB.Create(&model.Bot{
		ID:               botID,
		Name:             "DeployBot",
		NameKey:          "deploybot",
		DefaultHarnessID: "native",
		DefaultModel:     &modelName,
		WhoCanAsk:        "any_connector_peer",
		Enabled:          1,
		Revision:         1,
		CreatedAt:        now,
		UpdatedAt:        now,
	}).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}

	appID := "cli_ny_app"
	appSec := "sec_ny_secret"
	connView, err := rt.Connectors.Create(ctx, conncore.CreateInput{
		Kind:         feishu.KindFeishu,
		Name:         "FeishuOps",
		Enabled:      true,
		AppID:        &appID,
		AppSecret:    &appSec,
		DefaultBotID: &botID,
	})
	if err != nil {
		t.Fatalf("Connectors.Create: %v", err)
	}
	// Whitelist 1 DM owner + 1 group chat (to verify Tier-2 never broadcasts blindly to group,
	// and non-whitelisted group senders cannot hijack approvals).
	if _, err := rt.Connectors.UpsertWhitelistMember(ctx, connView.ID, conncore.WhitelistMemberInput{
		PeerID:      "ou_owner_ny",
		PeerKind:    conncore.PeerKindDM,
		DisplayName: "Owner",
	}); err != nil {
		t.Fatalf("UpsertWhitelistMember DM: %v", err)
	}
	if _, err := rt.Connectors.UpsertWhitelistMember(ctx, connView.ID, conncore.WhitelistMemberInput{
		PeerID:      "oc_team_group",
		PeerKind:    conncore.PeerKindGroup,
		DisplayName: "Team Group",
	}); err != nil {
		t.Fatalf("UpsertWhitelistMember Group: %v", err)
	}
	if _, err := rt.Connectors.Start(ctx, connView.ID); err != nil {
		t.Fatalf("Connectors.Start: %v", err)
	}
	<-runner.readyCh

	coord := rt.wireConnectorNeedsYou()
	coord.Start(bgCtx, &bgWG)

	// Establish a Feishu-bound conversation session via initial inbound DM.
	if err := runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		MessageID:    "om_init_1",
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"init-feishu-chat"}`,
	}); err != nil {
		t.Fatalf("onFrame init: %v", err)
	}
	feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return strings.Contains(r.payload.Text, "FEISHU_SESSION_READY")
	})

	var route model.ConnectorRoute
	if err := rt.DB.ReaderDB.Where("connector_id = ? AND peer_id = ?", connView.ID, "ou_owner_ny").First(&route).Error; err != nil {
		t.Fatalf("load connector_route: %v", err)
	}

	desktopSess, err := rt.Sessions.CreateSession(ctx, sessionsvc.CreateRequest{
		BotID: botID,
		Title: "Desktop Release Session",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession desktop: %v", err)
	}

	return &needsYouTestHarness{
		rt:         rt,
		coord:      coord,
		feishuAPI:  feishuAPI,
		runner:     runner,
		connID:     connView.ID,
		botID:      botID,
		feishuSID:  route.ActiveSessionID,
		desktopSID: desktopSess.ID,
	}
}

func TestFeishuNeedsYouChoiceSingleMultiQuestionInvalidIndexWakeAndRestartRecovery(t *testing.T) {
	ctx := context.Background()
	h := setupFeishuNeedsYouHarness(t)

	// 1. Create a single-select choice ask on the Feishu-bound session -> auto-pushes to Feishu DM!
	descCanary := "10% traffic canary"
	descFull := "100% immediate rollout"
	ask1, err := h.rt.domains.workItemSvc.AskOnWorkItem(ctx, workitem.InternalCallerScope{
		BotID:     h.botID,
		SessionID: h.feishuSID,
	}, workitem.AskOnWorkItemInput{
		Question: "选择发布策略？",
		Options: []workitem.AskOption{
			{ID: "opt_canary", Label: "灰度发布", Description: &descCanary, Recommended: true},
			{ID: "opt_full", Label: "全量发布", Description: &descFull},
		},
	}, h.rt.domains.askWaiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem #1: %v", err)
	}

	prompt1 := h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.payload.Kind == conncore.OutboxKindInboxPrompt && strings.Contains(r.payload.Text, "选择发布策略？")
	})
	if prompt1.peerID != "ou_owner_ny" ||
		!strings.Contains(prompt1.payload.Text, "1. 灰度发布（推荐）") ||
		!strings.Contains(prompt1.payload.Text, "2. 全量发布") {
		t.Fatalf("unexpected structured choice notification:\n%s", prompt1.payload.Text)
	}

	// Idempotency check: redundant SweepPending / DispatchInboxItem MUST NOT re-send!
	h.coord.SweepPending(ctx)
	h.coord.DispatchInboxItem(ctx, ask1.InboxItem.ID)
	if cnt := h.feishuAPI.countMatching(func(r recordedFeishuOutbound) bool {
		return r.payload.Kind == conncore.OutboxKindInboxPrompt && strings.Contains(r.payload.Text, "选择发布策略？")
	}); cnt != 1 {
		t.Fatalf("expected deterministic idempotency to deliver prompt once, got %d", cnt)
	}

	// 2. Non-whitelisted sender in DM AND non-whitelisted sender in whitelisted group
	// MUST be strictly blocked from altering approval state.
	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_stranger_dm",
		MessageID:    "om_unauth_dm",
		ParentID:     prompt1.messageID,
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"1"}`,
	}); err != nil {
		t.Fatalf("onFrame unauthorized DM: %v", err)
	}
	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_stranger_in_group",
		ChatID:       "oc_team_group",
		MessageID:    "om_unauth_grp",
		ParentID:     prompt1.messageID,
		MessageType:  "text",
		ChatType:     "group",
		Content:      `{"text":"1"}`,
	}); err != nil {
		t.Fatalf("onFrame unauthorized group sender: %v", err)
	}
	stillPending, err := h.rt.domains.inboxSvc.GetItem(ctx, ask1.InboxItem.ID)
	if err != nil || stillPending.State != inbox.StatePending {
		t.Fatalf("unauthorized senders must never mutate pending inbox item, got state=%v err=%v", stillPending, err)
	}

	// 3. Out-of-range option number ("9") sends 1-line friendly correction hint without
	// interrupting the session or resolving the item.
	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		MessageID:    "om_bad_idx_9",
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"9"}`,
	}); err != nil {
		t.Fatalf("onFrame out-of-range 9: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return strings.Contains(r.payload.Text, "超出有效范围（1-2）")
	})
	stillPending, _ = h.rt.domains.inboxSvc.GetItem(ctx, ask1.InboxItem.ID)
	if stillPending.State != inbox.StatePending {
		t.Fatalf("out-of-range reply must keep item pending, got %s", stillPending.State)
	}

	// 4. Simulate server restart by clearing in-memory LRU caches, then send a
	// quoted reply with "1：先观察 15 分钟" -> recovers mapping from SQLite outbox_items,
	// resolves via workItemSvc.ResolveChoiceInbox, wakes session, and streams assistant
	// reply back to Feishu!
	h.coord.mu.Lock()
	h.coord.extMsgToInboxID.Purge()
	h.coord.mu.Unlock()
	h.rt.domains.inboundBridge.mu.Lock()
	h.rt.domains.inboundBridge.inboundMsgToSession.Purge()
	h.rt.domains.inboundBridge.peerBotToSession.Purge()
	h.rt.domains.inboundBridge.mu.Unlock()

	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		MessageID:    "om_valid_quote_1",
		ParentID:     prompt1.messageID,
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"1：先观察 15 分钟"}`,
	}); err != nil {
		t.Fatalf("onFrame valid quoted 1+note: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return strings.Contains(r.payload.Text, "✓ 已确认：灰度发布（备注：先观察 15 分钟），会话继续执行。")
	})
	// Woken Feishu-bound session must also deliver its subsequent assistant reply!
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return strings.Contains(r.payload.Text, "CHOICE_WAKE_CONTINUED_OK")
	})

	resolved1, err := h.rt.domains.inboxSvc.GetItem(ctx, ask1.InboxItem.ID)
	if err != nil || resolved1.State != inbox.StateResolved || resolved1.DecidedVia == nil || *resolved1.DecidedVia != "feishu" {
		t.Fatalf("expected resolved choice item decided_via=feishu, got %+v err=%v", resolved1, err)
	}
	wiView1, err := h.rt.domains.workItemSvc.GetItem(ctx, ask1.Item.ID)
	if err != nil || wiView1.Status != workitem.StatusInProgress {
		t.Fatalf("expected work item transitioned back to in_progress, got %+v err=%v", wiView1, err)
	}

	// 5. Multi-select ("1,3 优先核心区") AND multi-question ("1:1,3 2:2") direct reply!
	msAsk, err := h.rt.domains.workItemSvc.AskOnWorkItem(ctx, workitem.InternalCallerScope{
		BotID:     h.botID,
		SessionID: h.desktopSID,
	}, workitem.AskOnWorkItemInput{
		Question:    "勾选需要同步的目标区域？",
		MultiSelect: true,
		Options: []workitem.AskOption{
			{ID: "reg_cn", Label: "华东"},
			{ID: "reg_us", Label: "北美"},
			{ID: "reg_sg", Label: "新加坡"},
		},
	}, h.rt.domains.askWaiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem multi-select: %v", err)
	}
	msPrompt := h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.payload.Kind == conncore.OutboxKindInboxPrompt && strings.Contains(r.payload.Text, "问题 [可多选]：勾选需要同步的目标区域？")
	})
	// Verify Tier-2 routed strictly to unique whitelisted DM ("ou_owner_ny") and NEVER to group ("oc_team_group").
	if msPrompt.peerID != "ou_owner_ny" {
		t.Fatalf("Tier-2 desktop notification routed to %q, want ou_owner_ny", msPrompt.peerID)
	}
	if grpPushes := h.feishuAPI.countMatching(func(r recordedFeishuOutbound) bool {
		return r.peerID == "oc_team_group"
	}); grpPushes != 0 {
		t.Fatalf("expected 0 blind broadcasts to unconfigured group chat, got %d", grpPushes)
	}

	// Add a second simultaneous pending question on desktopSID so 2 questions are active together.
	q2Ask, err := h.rt.domains.workItemSvc.AskOnWorkItem(ctx, workitem.InternalCallerScope{
		BotID:     h.botID,
		SessionID: h.desktopSID,
	}, workitem.AskOnWorkItemInput{
		Question: "失败后是否自动回滚？",
		Options: []workitem.AskOption{
			{ID: "rb_yes", Label: "自动回滚"},
			{ID: "rb_manual", Label: "人工确认"},
		},
	}, h.rt.domains.askWaiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem #2: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.payload.Kind == conncore.OutboxKindInboxPrompt && strings.Contains(r.payload.Text, "失败后是否自动回滚？")
	})

	// Out-of-range multi-question ("1:1,9 2:2") sends correction hint without mutating either item.
	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		MessageID:    "om_multi_bad",
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"1:1,9 2:2"}`,
	}); err != nil {
		t.Fatalf("onFrame multi bad: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return strings.Contains(r.payload.Text, "第 1 题：") && strings.Contains(r.payload.Text, "超出有效范围（1-3）")
	})

	// Valid multi-question direct reply ("1:1,3 2:1 保持告警开启") resolves both atomically!
	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		MessageID:    "om_multi_ok",
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"1:1,3 2:1 保持告警开启"}`,
	}); err != nil {
		t.Fatalf("onFrame multi ok: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return strings.Contains(r.payload.Text, "✓ 已确认：问题1=华东、新加坡；问题2=自动回滚（备注：保持告警开启），会话继续执行。")
	})

	msResolved, _ := h.rt.domains.inboxSvc.GetItem(ctx, msAsk.InboxItem.ID)
	q2Resolved, _ := h.rt.domains.inboxSvc.GetItem(ctx, q2Ask.InboxItem.ID)
	if msResolved.State != inbox.StateResolved || q2Resolved.State != inbox.StateResolved {
		t.Fatalf("expected both multi-question items resolved, got ms=%s q2=%s", msResolved.State, q2Resolved.State)
	}

	// 6. Group-bound session authorization: when a session originates in oc_team_group,
	// its Needs you prompt routes to oc_team_group, unwhitelisted group participants
	// ("ou_stranger_in_group") are strictly blocked on both direct and quoted replies,
	// while whitelisted owner ("ou_owner_ny") resolves it cleanly.
	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		ChatID:       "oc_team_group",
		MessageID:    "om_grp_init_1",
		MessageType:  "text",
		ChatType:     "group",
		Content:      `{"text":"init-feishu-chat"}`,
	}); err != nil {
		t.Fatalf("onFrame group init: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.peerID == "oc_team_group" && strings.Contains(r.payload.Text, "FEISHU_SESSION_READY")
	})
	var grpRoute model.ConnectorRoute
	if err := h.rt.DB.ReaderDB.Where("connector_id = ? AND peer_id = ?", h.connID, "oc_team_group").First(&grpRoute).Error; err != nil {
		t.Fatalf("load group connector_route: %v", err)
	}
	grpAsk, err := h.rt.domains.workItemSvc.AskOnWorkItem(ctx, workitem.InternalCallerScope{
		BotID:     h.botID,
		SessionID: grpRoute.ActiveSessionID,
	}, workitem.AskOnWorkItemInput{
		Question: "群内确认回滚预案？",
		Options: []workitem.AskOption{
			{ID: "grp_ok", Label: "确认预案"},
			{ID: "grp_hold", Label: "暂停"},
		},
	}, h.rt.domains.askWaiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem group: %v", err)
	}
	grpPrompt := h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.peerID == "oc_team_group" &&
			r.payload.Kind == conncore.OutboxKindInboxPrompt &&
			strings.Contains(r.payload.Text, "群内确认回滚预案？")
	})

	// Unauthorized group sender attempts both direct "1" and quoted "1".
	_ = h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_stranger_in_group",
		ChatID:       "oc_team_group",
		MessageID:    "om_grp_unauth_direct",
		MessageType:  "text",
		ChatType:     "group",
		Content:      `{"text":"1"}`,
	})
	_ = h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_stranger_in_group",
		ChatID:       "oc_team_group",
		MessageID:    "om_grp_unauth_quoted",
		ParentID:     grpPrompt.messageID,
		MessageType:  "text",
		ChatType:     "group",
		Content:      `{"text":"1"}`,
	})
	grpStillPending, err := h.rt.domains.inboxSvc.GetItem(ctx, grpAsk.InboxItem.ID)
	if err != nil || grpStillPending.State != inbox.StatePending {
		t.Fatalf("unwhitelisted group sender must never resolve group prompt, got %+v err=%v", grpStillPending, err)
	}

	// Whitelisted owner approves in group.
	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		ChatID:       "oc_team_group",
		MessageID:    "om_grp_owner_ok",
		ParentID:     grpPrompt.messageID,
		MessageType:  "text",
		ChatType:     "group",
		Content:      `{"text":"1"}`,
	}); err != nil {
		t.Fatalf("onFrame group owner approve: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.peerID == "oc_team_group" && strings.Contains(r.payload.Text, "✓ 已确认：确认预案，会话继续执行。")
	})
	_ = h.rt.Sessions.Scheduler().WaitActiveRun(ctx, grpRoute.ActiveSessionID)
	_ = h.rt.Sessions.Scheduler().WaitActiveRun(ctx, h.feishuSID)
	_ = h.rt.Sessions.Scheduler().WaitActiveRun(ctx, h.desktopSID)
}

func TestFeishuNeedsYouBotOfferApproveRejectAndDesktopAlreadyResolvedRace(t *testing.T) {
	ctx := context.Background()
	h := setupFeishuNeedsYouHarness(t)

	// Wait for initial Feishu session run to be completely idle before testing idle session wakeup.
	if err := h.rt.Sessions.Scheduler().WaitActiveRun(ctx, h.feishuSID); err != nil {
		t.Fatalf("WaitActiveRun: %v", err)
	}

	// 1. Create bot_offer #1 on Feishu-bound session -> pushes structured card -> reply "1" approves,
	// atomically creates the new Bot, wakes the idle session, and forwards assistant reply!
	nativeHarness := sse.HarnessNative
	modelName := "local/ny-model"
	offer1, err := h.rt.Sessions.CreateBotOffer(ctx, h.feishuSID, h.botID, nil, sessionsvc.BotCreateOfferRequest{
		Name:             "audit_helper",
		Role:             "负责安全审计与归档",
		DefaultHarnessID: &nativeHarness,
		DefaultModel:     &modelName,
		ConnectorIDs:     []string{h.connID},
	})
	if err != nil {
		t.Fatalf("CreateBotOffer #1: %v", err)
	}

	offerPrompt1 := h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.payload.Kind == conncore.OutboxKindInboxPrompt && strings.Contains(r.payload.Text, "audit_helper")
	})
	if !strings.Contains(offerPrompt1.payload.Text, "1. 批准创建并继续") ||
		!strings.Contains(offerPrompt1.payload.Text, "2. 拒绝提案") ||
		!strings.Contains(offerPrompt1.payload.Text, "负责安全审计与归档") {
		t.Fatalf("unexpected bot_offer notification:\n%s", offerPrompt1.payload.Text)
	}

	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		MessageID:    "om_offer_approve_1",
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"1"}`,
	}); err != nil {
		t.Fatalf("onFrame approve offer1: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return strings.Contains(r.payload.Text, "✓ 已确认：批准创建 Bot audit_helper，会话继续执行。")
	})
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return strings.Contains(r.payload.Text, "BOT_OFFER_WAKE_CONTINUED_OK")
	})

	var createdBot model.Bot
	if err := h.rt.DB.ReaderDB.Where("name_key = ?", "audit_helper").First(&createdBot).Error; err != nil {
		t.Fatalf("expected atomic Bot creation in SQLite for audit_helper: %v", err)
	}
	offerView1, err := h.rt.domains.inboxSvc.GetItem(ctx, offer1.InboxItemID)
	if err != nil || offerView1.State != inbox.StateApproved {
		t.Fatalf("expected offer1 state=approved, got %+v err=%v", offerView1, err)
	}

	if err := h.rt.Sessions.Scheduler().WaitActiveRun(ctx, h.feishuSID); err != nil {
		t.Fatalf("WaitActiveRun after offer1 wake: %v", err)
	}

	// 2. Create bot_offer #2 -> reply "拒绝 暂不需要新增角色" -> atomically marks rejected!
	offer2, err := h.rt.Sessions.CreateBotOffer(ctx, h.feishuSID, h.botID, nil, sessionsvc.BotCreateOfferRequest{
		Name: "temp_helper",
		Role: "临时巡检",
	})
	if err != nil {
		t.Fatalf("CreateBotOffer #2: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.payload.Kind == conncore.OutboxKindInboxPrompt && strings.Contains(r.payload.Text, "temp_helper")
	})
	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		MessageID:    "om_offer_reject_2",
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"拒绝 暂不需要新增角色"}`,
	}); err != nil {
		t.Fatalf("onFrame reject offer2: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return strings.Contains(r.payload.Text, "✓ 已拒绝该提案（拒绝创建 Bot temp_helper（备注：暂不需要新增角色））。") &&
			!strings.Contains(r.payload.Text, "会话继续执行")
	})
	offerView2, err := h.rt.domains.inboxSvc.GetItem(ctx, offer2.InboxItemID)
	if err != nil || offerView2.State != inbox.StateRejected {
		t.Fatalf("expected offer2 state=rejected, got %+v err=%v", offerView2, err)
	}
	if err := h.rt.Sessions.Scheduler().WaitActiveRun(ctx, h.feishuSID); err != nil {
		t.Fatalf("WaitActiveRun after offer2 reject: %v", err)
	}

	// 3. Desktop-first race (collab.already_resolved): Desktop resolves choice card first,
	// then user replies on Feishu (both unquoted direct "1" and quoted reply) -> receives
	// 1-line idempotent already-resolved notice without injecting normal chat turns!
	raceAsk, err := h.rt.domains.workItemSvc.AskOnWorkItem(ctx, workitem.InternalCallerScope{
		BotID:     h.botID,
		SessionID: h.desktopSID,
	}, workitem.AskOnWorkItemInput{
		Question: "确认清理旧缓存？",
		Options: []workitem.AskOption{
			{ID: "opt_clean", Label: "立即清理"},
			{ID: "opt_keep", Label: "保留一天"},
		},
	}, h.rt.domains.askWaiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem raceAsk: %v", err)
	}
	racePrompt := h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.payload.Kind == conncore.OutboxKindInboxPrompt && strings.Contains(r.payload.Text, "确认清理旧缓存？")
	})

	// Resolve on Desktop first.
	dec := "selected"
	if _, err := h.rt.domains.workItemSvc.ResolveChoiceInbox(ctx, h.rt.domains.inboxSvc, raceAsk.InboxItem.ID, inbox.ResolveInput{
		Decision: inbox.ChoiceResolutionDecision{
			Kind:              string(inbox.KindChoice),
			Decision:          &dec,
			SelectedOptionIDs: []string{"opt_clean"},
		},
		DecidedVia: "app",
	}, h.rt.domains.askWaiters); err != nil {
		t.Fatalf("Desktop ResolveChoiceInbox: %v", err)
	}

	var feishuRunsBefore int64
	h.rt.DB.ReaderDB.Model(&model.Run{}).Where("session_id = ?", h.feishuSID).Count(&feishuRunsBefore)

	// User sends unquoted "1" in Feishu DM right after Desktop already resolved it.
	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		MessageID:    "om_race_direct_1",
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"1"}`,
	}); err != nil {
		t.Fatalf("onFrame race direct 1: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.payload.Text == needsYouAlreadyDoneText && r.payload.Metadata["inbound_message_id"] == "om_race_direct_1"
	})

	// User also quote-replies the resolved notification card.
	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		MessageID:    "om_race_quoted_1",
		ParentID:     racePrompt.messageID,
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"2"}`,
	}); err != nil {
		t.Fatalf("onFrame race quoted 1: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.payload.Text == needsYouAlreadyDoneText && r.payload.Metadata["inbound_message_id"] == "om_race_quoted_1"
	})

	var feishuRunsAfter int64
	h.rt.DB.ReaderDB.Model(&model.Run{}).Where("session_id = ?", h.feishuSID).Count(&feishuRunsAfter)
	if feishuRunsAfter != feishuRunsBefore {
		t.Fatalf("already-resolved Needs you replies must never inject normal chat runs (before=%d after=%d)", feishuRunsBefore, feishuRunsAfter)
	}

	// 4. When no pending Needs you items exist, ordinary Feishu conversation messages
	// route 100% unchanged to the bound session and return the assistant response.
	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		MessageID:    "om_normal_chat_after",
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"normal-chat-after-approvals"}`,
	}); err != nil {
		t.Fatalf("onFrame normal chat: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return strings.Contains(r.payload.Text, "NORMAL_CHAT_PASSTHROUGH_OK")
	})
	_ = h.rt.Sessions.Scheduler().WaitActiveRun(ctx, h.feishuSID)
	_ = h.rt.Sessions.Scheduler().WaitActiveRun(ctx, h.desktopSID)
}

func TestFeishuNeedsYouSecurityAndEdgeCaseRegressions(t *testing.T) {
	ctx := context.Background()
	h := setupFeishuNeedsYouHarness(t)

	// 1. P1 #6: stripLeadingMentionedBot with Unicode case-folding length changes
	// ('Ⱥ' 2->3 bytes, 'K' 3->1 byte) must never panic and must keep valid UTF-8.
	unicodeBots := []*model.Bot{
		{ID: "bot_u1", Name: "ȺBot", NameKey: "ⱥbot"},
		{ID: "bot_u2", Name: "KBot", NameKey: "kbot"},
	}
	if gotBot, rest := stripLeadingMentionedBot("@ȺBot 1", unicodeBots); gotBot == nil || gotBot.ID != "bot_u1" || rest != "1" || !utf8.ValidString(rest) {
		t.Fatalf("unexpected @ȺBot strip result: bot=%v rest=%q", gotBot, rest)
	}
	if _, rest := stripLeadingMentionedBot("@Ⱥ", unicodeBots); !utf8.ValidString(rest) {
		t.Fatalf("unexpected invalid UTF-8 from @Ⱥ strip: %q", rest)
	}
	if gotBot, rest := stripLeadingMentionedBot("@KBot：1", unicodeBots); gotBot == nil || gotBot.ID != "bot_u2" || rest != "1" {
		t.Fatalf("unexpected @KBot strip result: bot=%v rest=%q", gotBot, rest)
	}

	// 2. P1 #5: Single pending choice reply "1：15 分钟后执行" parses as option 1 + note
	// "15 分钟后执行" (never misclassified as multi-question syntax with option 15 out-of-range).
	colonAsk, err := h.rt.domains.workItemSvc.AskOnWorkItem(ctx, workitem.InternalCallerScope{
		BotID:     h.botID,
		SessionID: h.desktopSID,
	}, workitem.AskOnWorkItemInput{
		Question: "选择定时任务策略？",
		Options: []workitem.AskOption{
			{ID: "opt_delay", Label: "延迟执行"},
			{ID: "opt_now", Label: "立即执行"},
		},
	}, h.rt.domains.askWaiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem colonAsk: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.payload.Kind == conncore.OutboxKindInboxPrompt && strings.Contains(r.payload.Text, "选择定时任务策略？")
	})

	// 3. P1 #3: While desktopSID has a pending choice (Tier-2 pushed to Feishu DM),
	// normal Feishu DM chat must NOT hijack or free-text resolve desktopSID's choice!
	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		MessageID:    "om_normal_chat_with_desktop_pending",
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"normal-chat-after-approvals"}`,
	}); err != nil {
		t.Fatalf("onFrame normal chat while desktop choice pending: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return strings.Contains(r.payload.Text, "NORMAL_CHAT_PASSTHROUGH_OK")
	})
	colonStillPending, err := h.rt.domains.inboxSvc.GetItem(ctx, colonAsk.InboxItem.ID)
	if err != nil || colonStillPending.State != inbox.StatePending {
		t.Fatalf("normal Feishu DM chat must never resolve Tier-2 desktop pending choice, got %+v err=%v", colonStillPending, err)
	}

	// Now resolve colonAsk with "1：15 分钟后执行".
	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		MessageID:    "om_single_colon_note",
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"1：15 分钟后执行"}`,
	}); err != nil {
		t.Fatalf("onFrame 1：15 分钟后执行: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return strings.Contains(r.payload.Text, "延迟执行（备注：15 分钟后执行）")
	})
	colonResolved, err := h.rt.domains.inboxSvc.GetItem(ctx, colonAsk.InboxItem.ID)
	if err != nil || colonResolved.State != inbox.StateResolved {
		t.Fatalf("expected colonAsk resolved via option 1 + note, got %+v err=%v", colonResolved, err)
	}

	// 4. P1 #4: Narrow isStrictQuickReplyAttempt & 5-minute window on findJustResolvedPromptItem.
	// Natural sentences right after resolution must NOT trigger needsYouAlreadyDoneText!
	for _, phrase := range []string{"1 月份的报表帮我拉一下", "2 点开会", "OK 帮我查日志"} {
		if isStrictQuickReplyAttempt(colonResolved, phrase) {
			t.Fatalf("natural sentence %q must NOT match isStrictQuickReplyAttempt", phrase)
		}
	}
	if !isStrictQuickReplyAttempt(colonResolved, "1") || !isStrictQuickReplyAttempt(colonResolved, "1,2") || !isStrictQuickReplyAttempt(colonResolved, "批准") {
		t.Fatalf("expected strict bare approval inputs to match isStrictQuickReplyAttempt")
	}

	// Backdate resolved_at beyond 5 minutes -> bare "1" is no longer intercepted by findJustResolvedPromptItem.
	staleTime := dal.FormatISO(h.rt.DB.Now().Add(-10 * time.Minute))
	if err := h.rt.DB.WriterDB.Model(&model.InboxItem{}).
		Where("id = ?", colonAsk.InboxItem.ID).
		Update("resolved_at", staleTime).Error; err != nil {
		t.Fatalf("backdate resolved_at: %v", err)
	}
	var botRow model.Bot
	if err := h.rt.DB.ReaderDB.Where("id = ?", h.botID).First(&botRow).Error; err != nil {
		t.Fatalf("load bot: %v", err)
	}
	if stale := h.coord.findJustResolvedPromptItem(ctx, h.connID, "ou_owner_ny", map[string]*model.Bot{h.botID: &botRow}); stale != nil {
		t.Fatalf("expected resolved item older than 5m to return nil from findJustResolvedPromptItem, got %+v", stale)
	}

	// 5. P1 #2: Quoted non-command text on KindBotOffer sends friendly format hint (err==nil, item stays pending),
	// and non-retryable conflict error (duplicate bot name) sends concise failure notice with err==nil (no WS retry storm).
	offerDup, err := h.rt.Sessions.CreateBotOffer(ctx, h.feishuSID, h.botID, nil, sessionsvc.BotCreateOfferRequest{
		Name: "dup_conflict_bot",
		Role: "冲突回归测试",
	})
	if err != nil {
		t.Fatalf("CreateBotOffer dup_conflict_bot: %v", err)
	}
	offerDupPrompt := h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.payload.Kind == conncore.OutboxKindInboxPrompt && strings.Contains(r.payload.Text, "dup_conflict_bot")
	})

	// 5a. Quoted non-command question -> format hint, no error, stays pending.
	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		MessageID:    "om_quote_offer_question",
		ParentID:     offerDupPrompt.messageID,
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"这个 Bot 需要什么权限？"}`,
	}); err != nil {
		t.Fatalf("quoted non-command on bot_offer must return nil err: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return strings.Contains(r.payload.Text, "请回复 1（批准创建）或 2（拒绝提案）") &&
			r.payload.Metadata["inbound_message_id"] == "om_quote_offer_question"
	})
	dupStillPending, _ := h.rt.domains.inboxSvc.GetItem(ctx, offerDup.InboxItemID)
	if dupStillPending == nil || dupStillPending.State != inbox.StatePending {
		t.Fatalf("quoted question on bot_offer must leave item pending, got %+v", dupStillPending)
	}

	// 5b. Pre-create a Bot with identical name_key so ResolveBotOfferByID fails with non-retryable conflict.
	now := h.rt.DB.NowISO()
	if err := h.rt.DB.WriterDB.Create(&model.Bot{
		ID:               "bot_preexisting_dup",
		Name:             "dup_conflict_bot",
		NameKey:          "dup_conflict_bot",
		DefaultHarnessID: "native",
		WhoCanAsk:        "owner_only",
		Enabled:          1,
		Revision:         1,
		CreatedAt:        now,
		UpdatedAt:        now,
	}).Error; err != nil {
		t.Fatalf("seed conflicting bot: %v", err)
	}
	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		MessageID:    "om_quote_offer_conflict",
		ParentID:     offerDupPrompt.messageID,
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"1"}`,
	}); err != nil {
		t.Fatalf("non-retryable conflict error must be ACKed with nil err (no WS retry storm), got %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return strings.Contains(r.payload.Text, "操作未完成：") &&
			r.payload.Metadata["inbound_message_id"] == "om_quote_offer_conflict"
	})

	// 6. P1 #7: locateChoiceWakeSubmission never replays a historical completed Run when no new Run exists.
	if err := h.rt.Sessions.Scheduler().WaitActiveRun(ctx, h.feishuSID); err != nil {
		t.Fatalf("WaitActiveRun: %v", err)
	}
	latestRunID := h.coord.lookupLatestRunIDForSession(ctx, h.feishuSID)
	if latestRunID == "" {
		t.Fatalf("expected existing completed run on feishuSID")
	}
	if subRes, ok := h.coord.locateChoiceWakeSubmission(
		ctx, h.feishuSID, "", latestRunID, "wicmt_none", h.rt.DB.NowISO(), "durable_resume", nil,
	); ok {
		t.Fatalf("locateChoiceWakeSubmission must never return historical run %q, got %+v", latestRunID, subRes)
	}

	// 7. P2 #8: DispatchInboxItem respects Outbox exponential backoff (Attempts > 0, NextRetryAt != nil).
	backoffAsk, err := h.rt.domains.workItemSvc.AskOnWorkItem(ctx, workitem.InternalCallerScope{
		BotID:     h.botID,
		SessionID: h.desktopSID,
	}, workitem.AskOnWorkItemInput{
		Question: "验证退避保护？",
		Options:  []workitem.AskOption{{ID: "b1", Label: "是"}, {ID: "b2", Label: "否"}},
	}, h.rt.domains.askWaiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem backoffAsk: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.payload.Kind == conncore.OutboxKindInboxPrompt && strings.Contains(r.payload.Text, "验证退避保护？")
	})
	idemKey := fmt.Sprintf("needs_you:%s:%s:rev1", h.connID, backoffAsk.InboxItem.ID)
	futureRetry := dal.FormatISO(h.rt.DB.Now().Add(2 * time.Minute))
	if err := h.rt.DB.WriterDB.Model(&model.OutboxItem{}).
		Where("idem_key = ?", idemKey).
		Updates(map[string]any{
			"status":        string(conncore.OutboxStatusPending),
			"attempts":      1,
			"next_retry_at": futureRetry,
		}).Error; err != nil {
		t.Fatalf("simulate backoff outbox row: %v", err)
	}
	beforeCount := h.feishuAPI.countMatching(func(r recordedFeishuOutbound) bool {
		return r.payload.Kind == conncore.OutboxKindInboxPrompt && strings.Contains(r.payload.Text, "验证退避保护？")
	})
	h.coord.DispatchInboxItem(ctx, backoffAsk.InboxItem.ID)
	afterCount := h.feishuAPI.countMatching(func(r recordedFeishuOutbound) bool {
		return r.payload.Kind == conncore.OutboxKindInboxPrompt && strings.Contains(r.payload.Text, "验证退避保护？")
	})
	if afterCount != beforeCount {
		t.Fatalf("DispatchInboxItem must not bypass exponential backoff (before=%d after=%d)", beforeCount, afterCount)
	}

	// 8. P2 #12b: Quoted reply targeting a Bot revoked from ConnectorBotACL is silently consumed
	// and never leaks "1" into normal chat on default_bot_id.
	var runsBeforeACL int64
	h.rt.DB.ReaderDB.Model(&model.Run{}).Where("session_id = ?", h.feishuSID).Count(&runsBeforeACL)
	if err := h.rt.DB.WriterDB.Where("connector_id = ? AND bot_id = ?", h.connID, h.botID).
		Delete(&model.ConnectorBotACL{}).Error; err != nil {
		t.Fatalf("revoke bot ACL: %v", err)
	}
	if _, _, action, handled, err := h.coord.handleQuotedInboxReply(
		ctx,
		&model.Connector{ID: h.connID, Kind: feishu.KindFeishu},
		conncore.InboundMessage{
			ConnectorID: h.connID,
			PeerID:      "ou_owner_ny",
			MessageID:   "om_revoked_acl",
			ReplyToID:   &offerDupPrompt.messageID,
			Text:        "1",
		},
		conncore.PeerKindDM,
		nil,
		map[string]*model.Bot{},
		offerDup.InboxItemID,
		"1",
	); err != nil || !handled || action != needsYouActionIgnoredUnauthorized {
		t.Fatalf("expected quoted reply for ACL-revoked bot to return handled=true action=%q err=nil; got handled=%v action=%q err=%v",
			needsYouActionIgnoredUnauthorized, handled, action, err)
	}
	var runsAfterACL int64
	h.rt.DB.ReaderDB.Model(&model.Run{}).Where("session_id = ?", h.feishuSID).Count(&runsAfterACL)
	if runsAfterACL != runsBeforeACL {
		t.Fatalf("revoked-ACL quoted reply must not spawn normal chat run (before=%d after=%d)", runsBeforeACL, runsAfterACL)
	}

	_ = h.rt.Sessions.Scheduler().WaitActiveRun(ctx, h.feishuSID)
	_ = h.rt.Sessions.Scheduler().WaitActiveRun(ctx, h.desktopSID)
}

func TestFeishuNeedsYouDeepAuditProtocolRaceReplayAndAuthRegressions(t *testing.T) {
	ctx := context.Background()
	h := setupFeishuNeedsYouHarness(t)

	// --- 1. P0-1: Real Feishu im.message.receive_v1 raw JSON with @_user_1 placeholder ---
	// First bind a group session in oc_team_group, push a choice card, then deliver a
	// real Feishu Open Platform JSON event with content="{\"text\":\"@_user_1 1\"}" and
	// mentions=[{key:"@_user_1", name:"DeployBot"}] (+ @_user_10 boundary)!
	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		ChatID:       "oc_team_group",
		MessageID:    "om_p01_grp_init",
		MessageType:  "text",
		ChatType:     "group",
		Content:      `{"text":"init-feishu-chat"}`,
	}); err != nil {
		t.Fatalf("group init: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.peerID == "oc_team_group" && strings.Contains(r.payload.Text, "FEISHU_SESSION_READY")
	})
	var grpRoute model.ConnectorRoute
	if err := h.rt.DB.ReaderDB.Where("connector_id = ? AND peer_id = ?", h.connID, "oc_team_group").First(&grpRoute).Error; err != nil {
		t.Fatalf("load group route: %v", err)
	}
	p01Ask, err := h.rt.domains.workItemSvc.AskOnWorkItem(ctx, workitem.InternalCallerScope{
		BotID:     h.botID,
		SessionID: grpRoute.ActiveSessionID,
	}, workitem.AskOnWorkItemInput{
		Question: "真实飞书群聊 @提及 审批测试？",
		Options: []workitem.AskOption{
			{ID: "p01_yes", Label: "同意上线"},
			{ID: "p01_no", Label: "暂缓"},
		},
	}, h.rt.domains.askWaiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem p01Ask: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.peerID == "oc_team_group" && r.payload.Kind == conncore.OutboxKindInboxPrompt &&
			strings.Contains(r.payload.Text, "真实飞书群聊 @提及 审批测试？")
	})

	realFeishuJSON := []byte(`{
		"schema": "2.0",
		"header": {"event_id": "ev_p01_1", "event_type": "im.message.receive_v1"},
		"event": {
			"sender": {"sender_id": {"open_id": "ou_owner_ny"}},
			"message": {
				"message_id": "om_p01_real_mention_1",
				"chat_id": "oc_team_group",
				"chat_type": "group",
				"message_type": "text",
				"content": "{\"text\":\"@_user_1 1\"}",
				"mentions": [
					{"key": "@_user_1", "id": {"open_id": "ou_bot_deploy"}, "name": "DeployBot"},
					{"key": "@_user_10", "id": {"open_id": "ou_bot_other"}, "name": "OtherBot"}
				]
			}
		}
	}`)
	realFrame, ok := feishu.ParseFeishuReceiveEventJSON(realFeishuJSON)
	if !ok {
		t.Fatalf("ParseFeishuReceiveEventJSON failed")
	}
	if err := h.runner.onFrame(ctx, realFrame); err != nil {
		t.Fatalf("onFrame realFrame: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.peerID == "oc_team_group" && strings.Contains(r.payload.Text, "同意上线")
	})
	p01View, err := h.rt.domains.inboxSvc.GetItem(ctx, p01Ask.InboxItem.ID)
	if err != nil || p01View.State != inbox.StateResolved {
		t.Fatalf("expected P0-1 real @_user_1 mention to resolve card, got %+v err=%v", p01View, err)
	}

	// --- 2. P0-2: Multi-question race when Desktop resolves Q1 before Feishu sends "1:1 2:2" or "2:1" ---
	// Q2 has option 1="批准删除生产库", option 2="拒绝删除生产库". Neither "1:1 2:2" nor "2:1"
	// may EVER fall through to single-question scanning and mis-approve Q2!
	q1Ask, err := h.rt.domains.workItemSvc.AskOnWorkItem(ctx, workitem.InternalCallerScope{
		BotID:     h.botID,
		SessionID: h.desktopSID,
	}, workitem.AskOnWorkItemInput{
		Question: "Q1：常规检查？",
		Options:  []workitem.AskOption{{ID: "q1_ok", Label: "通过"}, {ID: "q1_no", Label: "跳过"}},
	}, h.rt.domains.askWaiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem q1: %v", err)
	}
	q2Ask, err := h.rt.domains.workItemSvc.AskOnWorkItem(ctx, workitem.InternalCallerScope{
		BotID:     h.botID,
		SessionID: h.desktopSID,
	}, workitem.AskOnWorkItemInput{
		Question: "Q2：是否删除生产库？",
		Options:  []workitem.AskOption{{ID: "q2_drop", Label: "批准删除生产库"}, {ID: "q2_keep", Label: "拒绝删除生产库"}},
	}, h.rt.domains.askWaiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem q2: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.payload.Kind == conncore.OutboxKindInboxPrompt && strings.Contains(r.payload.Text, "Q2：是否删除生产库？")
	})

	// P1-8 check while BOTH Q1 and Q2 are pending: unquoted "1 先灰度" and "批准 没问题"
	// MUST be intercepted for disambiguation without creating new chat runs!
	_ = h.rt.Sessions.Scheduler().WaitActiveRun(ctx, h.feishuSID)
	var runsBeforeP18 int64
	h.rt.DB.ReaderDB.Model(&model.Run{}).Where("session_id = ?", h.feishuSID).Count(&runsBeforeP18)
	for _, tc := range []struct {
		id   string
		text string
	}{
		{id: "om_p18_num_note", text: "1 先灰度"},
		{id: "om_p18_kw_note", text: "批准 没问题"},
	} {
		if err := h.runner.onFrame(ctx, feishu.InboundFrame{
			SenderOpenID: "ou_owner_ny",
			MessageID:    tc.id,
			MessageType:  "text",
			ChatType:     "p2p",
			Content:      fmt.Sprintf(`{"text":%q}`, tc.text),
		}); err != nil {
			t.Fatalf("onFrame P1-8 %q: %v", tc.text, err)
		}
		h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
			return strings.Contains(r.payload.Text, "当前有 2 项待拍板待办") &&
				r.payload.Metadata["inbound_message_id"] == tc.id
		})
	}
	var runsAfterP18 int64
	h.rt.DB.ReaderDB.Model(&model.Run{}).Where("session_id = ?", h.feishuSID).Count(&runsAfterP18)
	if runsAfterP18 != runsBeforeP18 {
		t.Fatalf("P1-8 multi-pending note replies leaked into normal chat runs (before=%d after=%d)", runsBeforeP18, runsAfterP18)
	}

	// Desktop resolves Q1 right before user's multi-question reply arrives.
	decSel := "selected"
	if _, err := h.rt.domains.workItemSvc.ResolveChoiceInbox(ctx, h.rt.domains.inboxSvc, q1Ask.InboxItem.ID, inbox.ResolveInput{
		Decision: inbox.ChoiceResolutionDecision{
			Kind:              string(inbox.KindChoice),
			Decision:          &decSel,
			SelectedOptionIDs: []string{"q1_ok"},
		},
		DecidedVia: "app",
	}, h.rt.domains.askWaiters); err != nil {
		t.Fatalf("Desktop resolve Q1: %v", err)
	}

	for _, tc := range []struct {
		id   string
		text string
	}{
		{id: "om_p02_race_1122", text: "1:1 2:2"},
		{id: "om_p02_race_21", text: "2:1"},
		{id: "om_p02_race_ascii_comma", text: "1:1,2:2"},
		{id: "om_p02_race_cjk_comma", text: "1:1，2:2"},
		{id: "om_p02_race_cjk_colon_comma", text: "1：1，2：2"},
		{id: "om_p02_race_cjk_enum_comma", text: "1:1、2:2"},
		{id: "om_p02_race_colon_space", text: "1: 1 2: 2"},
		{id: "om_p02_race_colon_space_cjk", text: "1： 1，2： 2"},
		{id: "om_p02_race_single_colon_space", text: "2: 1"},
		{id: "om_p02_race_q1_note", text: "1:2 先灰度"},
		{id: "om_p02_race_q1_space_note", text: "1: 2 先灰度"},
		{id: "om_p02_race_q1_multi_note", text: "1:1,3 先灰度"},
		{id: "om_p02_race_q1_kw_note", text: "1:批准 先灰度"},
	} {
		if err := h.runner.onFrame(ctx, feishu.InboundFrame{
			SenderOpenID: "ou_owner_ny",
			MessageID:    tc.id,
			MessageType:  "text",
			ChatType:     "p2p",
			Content:      fmt.Sprintf(`{"text":%q}`, tc.text),
		}); err != nil {
			t.Fatalf("onFrame P0-2 %q: %v", tc.text, err)
		}
		h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
			return strings.Contains(r.payload.Text, "待办列表刚发生变化") &&
				r.payload.Metadata["inbound_message_id"] == tc.id
		})
		q2Still, err := h.rt.domains.inboxSvc.GetItem(ctx, q2Ask.InboxItem.ID)
		if err != nil || q2Still.State != inbox.StatePending {
			t.Fatalf("P0-2 race %q MUST NOT resolve Q2! got %+v err=%v", tc.text, q2Still, err)
		}
	}

	// --- 3. P1-5: Single/multi-select number boundaries & arbitrary-length OOB rejection ---
	// 3a. Single-select Q2 with "100", "0", "-1", "1,100" (direct & quoted) -> all rejected OOB, Q2 stays pending!
	q2Prompt := h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.payload.Kind == conncore.OutboxKindInboxPrompt && strings.Contains(r.payload.Text, "Q2：是否删除生产库？")
	})
	for _, tc := range []struct {
		id     string
		parent string
		text   string
	}{
		{id: "om_p15_oob_100_direct", text: "100"},
		{id: "om_p15_oob_100_quoted", parent: q2Prompt.messageID, text: "100"},
		{id: "om_p15_oob_neg1", text: "-1"},
		{id: "om_p15_oob_zero", text: "0"},
		{id: "om_p15_oob_1_100", text: "1,100"},
	} {
		if err := h.runner.onFrame(ctx, feishu.InboundFrame{
			SenderOpenID: "ou_owner_ny",
			MessageID:    tc.id,
			ParentID:     tc.parent,
			MessageType:  "text",
			ChatType:     "p2p",
			Content:      fmt.Sprintf(`{"text":%q}`, tc.text),
		}); err != nil {
			t.Fatalf("onFrame P1-5 OOB %q: %v", tc.text, err)
		}
		h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
			return strings.Contains(r.payload.Text, "超出有效范围") &&
				r.payload.Metadata["inbound_message_id"] == tc.id
		})
		q2Check, _ := h.rt.domains.inboxSvc.GetItem(ctx, q2Ask.InboxItem.ID)
		if q2Check == nil || q2Check.State != inbox.StatePending {
			t.Fatalf("OOB input %q must never resolve card, got %+v", tc.text, q2Check)
		}
	}

	// 3b. Single-select Q2 with "2 15 分钟后复查" -> selects ONLY option 2 + note "15 分钟后复查"!
	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		MessageID:    "om_p15_single_space_num_note",
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"2 15 分钟后复查"}`,
	}); err != nil {
		t.Fatalf("onFrame single space num note: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return strings.Contains(r.payload.Text, "拒绝删除生产库（备注：15 分钟后复查）")
	})

	// 3c. Multi-select card with "1 2 小时后执行" -> selects ONLY [opt1] + note "2 小时后执行" (NOT [opt1, opt2])!
	msCard, err := h.rt.domains.workItemSvc.AskOnWorkItem(ctx, workitem.InternalCallerScope{
		BotID:     h.botID,
		SessionID: h.desktopSID,
	}, workitem.AskOnWorkItemInput{
		Question:    "多选边界测试？",
		MultiSelect: true,
		Options: []workitem.AskOption{
			{ID: "ms_a", Label: "区域A"},
			{ID: "ms_b", Label: "区域B"},
			{ID: "ms_c", Label: "区域C"},
		},
	}, h.rt.domains.askWaiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem msCard: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.payload.Kind == conncore.OutboxKindInboxPrompt && strings.Contains(r.payload.Text, "多选边界测试？")
	})
	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		MessageID:    "om_p15_multi_1_2_hours",
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"1 2 小时后执行"}`,
	}); err != nil {
		t.Fatalf("onFrame multi 1 2 hours: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return strings.Contains(r.payload.Text, "区域A（备注：2 小时后执行）")
	})
	msResolved, err := h.rt.domains.inboxSvc.GetItem(ctx, msCard.InboxItem.ID)
	if err != nil || msResolved.State != inbox.StateResolved {
		t.Fatalf("expected msCard resolved, got %+v err=%v", msResolved, err)
	}
	var msDec struct {
		SelectedOptionIDs []string `json:"selected_option_ids"`
		Note              *string  `json:"note"`
	}
	if err := json.Unmarshal(msResolved.Resolution, &msDec); err != nil {
		t.Fatalf("unmarshal ms resolution: %v", err)
	}
	if len(msDec.SelectedOptionIDs) != 1 || msDec.SelectedOptionIDs[0] != "ms_a" || msDec.Note == nil || *msDec.Note != "2 小时后执行" {
		t.Fatalf("expected ONLY [ms_a] with note '2 小时后执行', got ids=%v note=%v", msDec.SelectedOptionIDs, msDec.Note)
	}

	// --- 4. P0-3: SQLite persistent inbound dedupe across simulated server/adapter restart ---
	cardA, err := h.rt.domains.workItemSvc.AskOnWorkItem(ctx, workitem.InternalCallerScope{
		BotID:     h.botID,
		SessionID: h.desktopSID,
	}, workitem.AskOnWorkItemInput{
		Question: "持久幂等卡 A？",
		Options:  []workitem.AskOption{{ID: "a1", Label: "执行A"}, {ID: "a2", Label: "跳过A"}},
	}, h.rt.domains.askWaiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem cardA: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.payload.Kind == conncore.OutboxKindInboxPrompt && strings.Contains(r.payload.Text, "持久幂等卡 A？")
	})

	// Approve Card A with om_p03_replay_1.
	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		MessageID:    "om_p03_replay_1",
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"1"}`,
	}); err != nil {
		t.Fatalf("approve cardA: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return strings.Contains(r.payload.Text, "执行A")
	})
	cardAView, _ := h.rt.domains.inboxSvc.GetItem(ctx, cardA.InboxItem.ID)
	if cardAView == nil || cardAView.State != inbox.StateResolved {
		t.Fatalf("expected cardA resolved, got %+v", cardAView)
	}

	// Simulate full process restart: stop & restart Feishu connector (fresh Adapter + fresh LRU dedupe)
	// and purge all in-memory coordinator/bridge caches.
	if _, err := h.rt.Connectors.Stop(ctx, h.connID); err != nil {
		t.Fatalf("Connectors.Stop: %v", err)
	}
	h.runner.readyCh = make(chan struct{})
	if _, err := h.rt.Connectors.Start(ctx, h.connID); err != nil {
		t.Fatalf("Connectors.Start after restart: %v", err)
	}
	<-h.runner.readyCh
	h.coord.mu.Lock()
	h.coord.extMsgToInboxID.Purge()
	h.coord.mu.Unlock()
	h.rt.domains.inboundBridge.mu.Lock()
	h.rt.domains.inboundBridge.inboundMsgToSession.Purge()
	h.rt.domains.inboundBridge.peerBotToSession.Purge()
	h.rt.domains.inboundBridge.mu.Unlock()

	// Create brand-new Card B, then replay identical om_p03_replay_1 ("1")!
	cardB, err := h.rt.domains.workItemSvc.AskOnWorkItem(ctx, workitem.InternalCallerScope{
		BotID:     h.botID,
		SessionID: h.desktopSID,
	}, workitem.AskOnWorkItemInput{
		Question: "持久幂等卡 B（绝不可被重放误批）？",
		Options:  []workitem.AskOption{{ID: "b1", Label: "危险操作B"}, {ID: "b2", Label: "取消B"}},
	}, h.rt.domains.askWaiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem cardB: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.payload.Kind == conncore.OutboxKindInboxPrompt && strings.Contains(r.payload.Text, "持久幂等卡 B")
	})

	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		MessageID:    "om_p03_replay_1",
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"1"}`,
	}); err != nil {
		t.Fatalf("replay om_p03_replay_1: %v", err)
	}
	cardBView, err := h.rt.domains.inboxSvc.GetItem(ctx, cardB.InboxItem.ID)
	if err != nil || cardBView.State != inbox.StatePending {
		t.Fatalf("P0-3 replayed message_id MUST NOT approve new Card B! got %+v err=%v", cardBView, err)
	}
	// Resolve Card B cleanly with a fresh message_id so subsequent checks have a clean slate.
	if err := h.runner.onFrame(ctx, feishu.InboundFrame{
		SenderOpenID: "ou_owner_ny",
		MessageID:    "om_p03_fresh_2",
		MessageType:  "text",
		ChatType:     "p2p",
		Content:      `{"text":"2"}`,
	}); err != nil {
		t.Fatalf("resolve cardB fresh: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return strings.Contains(r.payload.Text, "取消B")
	})

	// --- 5. P1-9: owner_peer_id & who_can_ask=owner_only strict boundary + audit action ---
	// Configure explicit owner_peer_id="ou_owner_ny" and add a second whitelisted DM peer "ou_other_dm".
	if err := h.rt.DB.WriterDB.Model(&model.Connector{}).
		Where("id = ?", h.connID).
		Update("config_json", `{"owner_peer_id":"ou_owner_ny"}`).Error; err != nil {
		t.Fatalf("set owner_peer_id: %v", err)
	}
	if _, err := h.rt.Connectors.UpsertWhitelistMember(ctx, h.connID, conncore.WhitelistMemberInput{
		PeerID:      "ou_other_dm",
		PeerKind:    conncore.PeerKindDM,
		DisplayName: "Other Teammate",
	}); err != nil {
		t.Fatalf("add ou_other_dm to whitelist: %v", err)
	}

	// Bind a DM session for ou_other_dm and create a bot_offer + choice on it, PLUS a group choice.
	otherSess, err := h.rt.Sessions.CreateSession(ctx, sessionsvc.CreateRequest{
		BotID: h.botID,
		Title: "Teammate DM Session",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession otherSess: %v", err)
	}
	nowISO := h.rt.DB.NowISO()
	if err := h.rt.DB.WriterDB.Create(&model.ConnectorRoute{
		ConnectorID:     h.connID,
		PeerID:          "ou_other_dm",
		BotID:           h.botID,
		ActiveSessionID: otherSess.ID,
		UpdatedAt:       nowISO,
	}).Error; err != nil {
		t.Fatalf("seed otherSess connector_route: %v", err)
	}

	p19Offer, err := h.rt.Sessions.CreateBotOffer(ctx, otherSess.ID, h.botID, nil, sessionsvc.BotCreateOfferRequest{
		Name: "unauth_offer_bot",
		Role: "越权测试提案",
	})
	if err != nil {
		t.Fatalf("CreateBotOffer p19Offer: %v", err)
	}
	p19GroupChoice, err := h.rt.domains.workItemSvc.AskOnWorkItem(ctx, workitem.InternalCallerScope{
		BotID:     h.botID,
		SessionID: grpRoute.ActiveSessionID,
	}, workitem.AskOnWorkItemInput{
		Question: "仅 Owner 可审批的群内选择？",
		Options:  []workitem.AskOption{{ID: "o1", Label: "执行"}, {ID: "o2", Label: "放弃"}},
	}, h.rt.domains.askWaiters)
	if err != nil {
		t.Fatalf("AskOnWorkItem p19GroupChoice: %v", err)
	}
	h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
		return r.peerID == "oc_team_group" && r.payload.Kind == conncore.OutboxKindInboxPrompt &&
			strings.Contains(r.payload.Text, "仅 Owner 可审批的群内选择？")
	})

	// 5a. Non-owner whitelisted DM user tries to approve bot_offer in DM -> blocked + Action="ignored_needs_you_unauthorized"!
	dmRes, err := h.rt.domains.inboundBridge.HandleInbound(ctx, conncore.InboundMessage{
		ConnectorID: h.connID,
		PeerID:      "ou_other_dm",
		PeerKind:    conncore.PeerKindDM,
		MessageID:   "om_p19_other_dm_offer",
		Text:        "1",
		ReceivedAt:  nowISO,
		Metadata:    map[string]string{"peer_kind": "dm", "sender_open_id": "ou_other_dm"},
	})
	if err != nil {
		t.Fatalf("HandleInbound non-owner DM: %v", err)
	}
	if dmRes.Action != needsYouActionIgnoredUnauthorized {
		t.Fatalf("non-owner DM bot_offer approval action = %q, want %q", dmRes.Action, needsYouActionIgnoredUnauthorized)
	}
	offerCheck, _ := h.rt.domains.inboxSvc.GetItem(ctx, p19Offer.InboxItemID)
	if offerCheck == nil || offerCheck.State != inbox.StatePending {
		t.Fatalf("non-owner DM member MUST NOT approve bot_offer when owner_peer_id is set, got %+v", offerCheck)
	}

	// 5b. Non-owner whitelisted DM user tries to approve group choice in oc_team_group -> blocked + Action="ignored_needs_you_unauthorized"!
	grpRes, err := h.rt.domains.inboundBridge.HandleInbound(ctx, conncore.InboundMessage{
		ConnectorID: h.connID,
		PeerID:      "oc_team_group",
		PeerKind:    conncore.PeerKindGroup,
		MessageID:   "om_p19_other_grp_choice",
		Text:        "1",
		ReceivedAt:  nowISO,
		Metadata:    map[string]string{"peer_kind": "group", "sender_open_id": "ou_other_dm"},
	})
	if err != nil {
		t.Fatalf("HandleInbound non-owner group: %v", err)
	}
	if grpRes.Action != needsYouActionIgnoredUnauthorized {
		t.Fatalf("non-owner group choice approval action = %q, want %q", grpRes.Action, needsYouActionIgnoredUnauthorized)
	}
	grpCheck, _ := h.rt.domains.inboxSvc.GetItem(ctx, p19GroupChoice.InboxItem.ID)
	if grpCheck == nil || grpCheck.State != inbox.StatePending {
		t.Fatalf("non-owner DM member MUST NOT approve group choice when owner_peer_id is set, got %+v", grpCheck)
	}

	// 5c. Actual owner approves group choice -> succeeds with Action="resolved_needs_you"!
	ownerRes, err := h.rt.domains.inboundBridge.HandleInbound(ctx, conncore.InboundMessage{
		ConnectorID: h.connID,
		PeerID:      "oc_team_group",
		PeerKind:    conncore.PeerKindGroup,
		MessageID:   "om_p19_owner_grp_ok",
		Text:        "1",
		ReceivedAt:  nowISO,
		Metadata:    map[string]string{"peer_kind": "group", "sender_open_id": "ou_owner_ny"},
	})
	if err != nil || ownerRes.Action != needsYouActionResolved {
		t.Fatalf("owner approval expected action=%q err=nil, got action=%q err=%v", needsYouActionResolved, ownerRes.Action, err)
	}
	grpCheckAfter, _ := h.rt.domains.inboxSvc.GetItem(ctx, p19GroupChoice.InboxItem.ID)
	if grpCheckAfter == nil || grpCheckAfter.State != inbox.StateResolved {
		t.Fatalf("expected owner to resolve group choice, got %+v", grpCheckAfter)
	}

	_ = h.rt.Sessions.Scheduler().WaitActiveRun(ctx, grpRoute.ActiveSessionID)
	_ = h.rt.Sessions.Scheduler().WaitActiveRun(ctx, h.feishuSID)
	_ = h.rt.Sessions.Scheduler().WaitActiveRun(ctx, h.desktopSID)
}

func TestFeishuNeedsYouMultiQuestionNormalizationAndSingleColonNotes(t *testing.T) {
	ctx := context.Background()
	h := setupFeishuNeedsYouHarness(t)

	// 1. Dual-pending batch resolution across Feishu punctuation & spacing variants:
	//    "1:1，2:2", "1:1,2:2", "1: 1 2: 2", "1:1,2，2:1".
	dualCases := []struct {
		name      string
		msgID     string
		replyText string
		wantQ1IDs []string
		wantQ2IDs []string
	}{
		{
			name:      "cjk_comma_no_space",
			msgID:     "om_norm_dual_1",
			replyText: "1:1，2:2",
			wantQ1IDs: []string{"dq1_a"},
			wantQ2IDs: []string{"dq2_b"},
		},
		{
			name:      "ascii_comma_no_space",
			msgID:     "om_norm_dual_2",
			replyText: "1:1,2:2",
			wantQ1IDs: []string{"dq1_a"},
			wantQ2IDs: []string{"dq2_b"},
		},
		{
			name:      "space_after_colon",
			msgID:     "om_norm_dual_3",
			replyText: "1: 1 2: 2",
			wantQ1IDs: []string{"dq1_a"},
			wantQ2IDs: []string{"dq2_b"},
		},
		{
			name:      "multi_select_q1_cjk_comma_q2",
			msgID:     "om_norm_dual_4",
			replyText: "1:1,2，2:1",
			wantQ1IDs: []string{"dq1_a", "dq1_b"},
			wantQ2IDs: []string{"dq2_a"},
		},
		{
			name:      "multi_select_q1_ascii_comma_q2",
			msgID:     "om_norm_dual_5",
			replyText: "1:1,2,2:1",
			wantQ1IDs: []string{"dq1_a", "dq1_b"},
			wantQ2IDs: []string{"dq2_a"},
		},
		{
			name:      "cjk_enum_comma_separator",
			msgID:     "om_norm_dual_6",
			replyText: "1:1、2:2",
			wantQ1IDs: []string{"dq1_a"},
			wantQ2IDs: []string{"dq2_b"},
		},
	}

	for _, tc := range dualCases {
		q1, err := h.rt.domains.workItemSvc.AskOnWorkItem(ctx, workitem.InternalCallerScope{
			BotID:     h.botID,
			SessionID: h.desktopSID,
		}, workitem.AskOnWorkItemInput{
			Question:    "批量题1-" + tc.name,
			MultiSelect: true,
			Options: []workitem.AskOption{
				{ID: "dq1_a", Label: "甲"},
				{ID: "dq1_b", Label: "乙"},
			},
		}, h.rt.domains.askWaiters)
		if err != nil {
			t.Fatalf("%s AskOnWorkItem q1: %v", tc.name, err)
		}
		q2, err := h.rt.domains.workItemSvc.AskOnWorkItem(ctx, workitem.InternalCallerScope{
			BotID:     h.botID,
			SessionID: h.desktopSID,
		}, workitem.AskOnWorkItemInput{
			Question: "批量题2-" + tc.name,
			Options: []workitem.AskOption{
				{ID: "dq2_a", Label: "一"},
				{ID: "dq2_b", Label: "二"},
			},
		}, h.rt.domains.askWaiters)
		if err != nil {
			t.Fatalf("%s AskOnWorkItem q2: %v", tc.name, err)
		}
		h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
			return r.payload.Kind == conncore.OutboxKindInboxPrompt && strings.Contains(r.payload.Text, "批量题2-"+tc.name)
		})

		if err := h.runner.onFrame(ctx, feishu.InboundFrame{
			SenderOpenID: "ou_owner_ny",
			MessageID:    tc.msgID,
			MessageType:  "text",
			ChatType:     "p2p",
			Content:      fmt.Sprintf(`{"text":%q}`, tc.replyText),
		}); err != nil {
			t.Fatalf("%s onFrame(%q): %v", tc.name, tc.replyText, err)
		}
		h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
			return r.payload.Metadata["inbound_message_id"] == tc.msgID &&
				strings.Contains(r.payload.Text, "问题1=") && strings.Contains(r.payload.Text, "问题2=")
		})

		v1, _ := h.rt.domains.inboxSvc.GetItem(ctx, q1.InboxItem.ID)
		v2, _ := h.rt.domains.inboxSvc.GetItem(ctx, q2.InboxItem.ID)
		if v1 == nil || v1.State != inbox.StateResolved || v2 == nil || v2.State != inbox.StateResolved {
			t.Fatalf("%s expected both resolved, got q1=%+v q2=%+v", tc.name, v1, v2)
		}
		var d1, d2 struct {
			SelectedOptionIDs []string `json:"selected_option_ids"`
		}
		_ = json.Unmarshal(v1.Resolution, &d1)
		_ = json.Unmarshal(v2.Resolution, &d2)
		if strings.Join(d1.SelectedOptionIDs, ",") != strings.Join(tc.wantQ1IDs, ",") ||
			strings.Join(d2.SelectedOptionIDs, ",") != strings.Join(tc.wantQ2IDs, ",") {
			t.Fatalf("%s selections mismatch: got q1=%v q2=%v, want q1=%v q2=%v",
				tc.name, d1.SelectedOptionIDs, d2.SelectedOptionIDs, tc.wantQ1IDs, tc.wantQ2IDs)
		}
	}

	// 2. Single-pending valid colon notes must still resolve cleanly as option 1 + note:
	//    "1：15 分钟后执行", "1：先灰度观察", "1: 先灰度观察".
	singleCases := []struct {
		name      string
		msgID     string
		replyText string
		wantNote  string
	}{
		{name: "cjk_colon_time_unit", msgID: "om_norm_single_1", replyText: "1：15 分钟后执行", wantNote: "15 分钟后执行"},
		{name: "ascii_colon_space_time_unit", msgID: "om_norm_single_2", replyText: "1: 15 分钟后执行", wantNote: "15 分钟后执行"},
		{name: "cjk_colon_prose", msgID: "om_norm_single_3", replyText: "1：先灰度观察", wantNote: "先灰度观察"},
		{name: "ascii_colon_space_prose", msgID: "om_norm_single_4", replyText: "1: 先灰度观察", wantNote: "先灰度观察"},
	}

	for _, tc := range singleCases {
		ask, err := h.rt.domains.workItemSvc.AskOnWorkItem(ctx, workitem.InternalCallerScope{
			BotID:     h.botID,
			SessionID: h.desktopSID,
		}, workitem.AskOnWorkItemInput{
			Question: "单题备注-" + tc.name,
			Options: []workitem.AskOption{
				{ID: "sq_1", Label: "灰度"},
				{ID: "sq_2", Label: "全量"},
			},
		}, h.rt.domains.askWaiters)
		if err != nil {
			t.Fatalf("%s AskOnWorkItem: %v", tc.name, err)
		}
		h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
			return r.payload.Kind == conncore.OutboxKindInboxPrompt && strings.Contains(r.payload.Text, "单题备注-"+tc.name)
		})
		if err := h.runner.onFrame(ctx, feishu.InboundFrame{
			SenderOpenID: "ou_owner_ny",
			MessageID:    tc.msgID,
			MessageType:  "text",
			ChatType:     "p2p",
			Content:      fmt.Sprintf(`{"text":%q}`, tc.replyText),
		}); err != nil {
			t.Fatalf("%s onFrame(%q): %v", tc.name, tc.replyText, err)
		}
		h.feishuAPI.waitForMatch(t, func(r recordedFeishuOutbound) bool {
			return r.payload.Metadata["inbound_message_id"] == tc.msgID &&
				strings.Contains(r.payload.Text, "灰度（备注："+tc.wantNote+"）")
		})
		view, _ := h.rt.domains.inboxSvc.GetItem(ctx, ask.InboxItem.ID)
		if view == nil || view.State != inbox.StateResolved {
			t.Fatalf("%s expected single-question resolved, got %+v", tc.name, view)
		}
		var dec struct {
			SelectedOptionIDs []string `json:"selected_option_ids"`
			Note              *string  `json:"note"`
		}
		_ = json.Unmarshal(view.Resolution, &dec)
		if len(dec.SelectedOptionIDs) != 1 || dec.SelectedOptionIDs[0] != "sq_1" || dec.Note == nil || *dec.Note != tc.wantNote {
			t.Fatalf("%s expected [sq_1] + note %q, got ids=%v note=%v", tc.name, tc.wantNote, dec.SelectedOptionIDs, dec.Note)
		}
	}

	_ = h.rt.Sessions.Scheduler().WaitActiveRun(ctx, h.feishuSID)
	_ = h.rt.Sessions.Scheduler().WaitActiveRun(ctx, h.desktopSID)
}

func extractLatestUserPromptFromOpenAIBody(body []byte) string {
	var chatReq struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &chatReq); err == nil {
		for i := len(chatReq.Messages) - 1; i >= 0; i-- {
			if chatReq.Messages[i].Role == "user" {
				var content string
				if err := json.Unmarshal(chatReq.Messages[i].Content, &content); err == nil {
					return stripRecentActiveChatsDigestForTest(content)
				}
				return stripRecentActiveChatsDigestForTest(string(chatReq.Messages[i].Content))
			}
		}
	}
	return string(body)
}

// stripRecentActiveChatsDigestForTest removes the ride-along 48h peer-session
// digest block so mock LLM prompt matchers inspect only the current turn input
// rather than quoted previews from sibling sessions.
func stripRecentActiveChatsDigestForTest(text string) string {
	const headerPrefix = "[Ello recent active chats (last 48h)"
	idx := strings.Index(text, headerPrefix)
	if idx < 0 {
		return text
	}
	rest := text[idx:]
	nl := strings.IndexByte(rest, '\n')
	if nl < 0 {
		return text
	}
	afterHeader := rest[nl+1:]
	openEnd := strings.IndexByte(afterHeader, '\n')
	if openEnd < 0 {
		return text
	}
	openFence := strings.TrimSpace(afterHeader[:openEnd])
	if len(openFence) < 3 || strings.Trim(openFence, "<") != "" {
		return text
	}
	closeFence := strings.Repeat(">", len(openFence))
	closeMarker := "\n" + closeFence
	closeIdx := strings.Index(afterHeader[openEnd+1:], closeMarker)
	if closeIdx < 0 {
		return text
	}
	blockEnd := idx + nl + 1 + openEnd + 1 + closeIdx + len(closeMarker)
	return strings.TrimSpace(text[:idx] + "\n" + text[blockEnd:])
}
