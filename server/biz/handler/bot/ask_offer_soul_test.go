package bot_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/network/standard"

	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	bothandler "github.com/LunaY77/ello/server/biz/handler/bot"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	botrouter "github.com/LunaY77/ello/server/biz/router/bot"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type multiRoleTestVerifier struct {
	adminToken string
	agentRuns  map[string]*middleware.AgentScope
}

func (v multiRoleTestVerifier) VerifyBearerToken(_ context.Context, rawToken, _ string) (*middleware.Principal, error) {
	if rawToken == v.adminToken {
		return middleware.LocalAdminPrincipal(), nil
	}
	if sc, ok := v.agentRuns[rawToken]; ok && sc != nil {
		return &middleware.Principal{
			Kind:       "agent_run",
			Role:       middleware.RoleAgentRun,
			Scopes:     middleware.DefaultAgentRunScopes(),
			AgentScope: sc.Clone(),
		}, nil
	}
	return nil, errno.AuthUnauthenticated
}

func (v multiRoleTestVerifier) VerifyStreamTicket(_ context.Context, _, _ string) (*middleware.Principal, error) {
	return nil, errno.AuthUnauthenticated
}

type controlledSlotReleaser struct {
	released    atomic.Int32
	reacquired  atomic.Int32
	onRelease   func(inboxItemID string)
	onReacquire func(ctx context.Context, inboxItemID string) error
}

func (s *controlledSlotReleaser) ReleaseSlot(_ context.Context, _ workitem.InternalCallerScope, inboxItemID string) error {
	s.released.Add(1)
	if s.onRelease != nil {
		s.onRelease(inboxItemID)
	}
	return nil
}

func (s *controlledSlotReleaser) ReacquireSlot(ctx context.Context, _ workitem.InternalCallerScope, inboxItemID string) error {
	s.reacquired.Add(1)
	if s.onReacquire != nil {
		return s.onReacquire(ctx, inboxItemID)
	}
	return nil
}

type askTestWakeRecorder struct {
	ch chan workitem.CommentWakeRequest
}

func (w *askTestWakeRecorder) WakeSession(_ context.Context, req workitem.CommentWakeRequest) (workitem.CommentWakeResult, error) {
	w.ch <- req
	return workitem.CommentWakeResult{SessionID: req.SessionID}, nil
}

type unifiedApprovalEnv struct {
	baseURL  string
	adminTok string
	botATok  string
	botBTok  string
	bundle   *botsvc.SQLiteBundle
	sessSvc  *sessionsvc.Service
	botA     *botsvc.View
	botB     *botsvc.View
	slots    *controlledSlotReleaser
}

func startUnifiedApprovalServer(t *testing.T, slots *controlledSlotReleaser) *unifiedApprovalEnv {
	t.Helper()
	middleware.RegisterGoPoolPanicHandler(nil)
	ctx := context.Background()

	bundle, err := botsvc.OpenSQLiteBundle(ctx, botsvc.SQLiteBundleConfig{
		DBPath:         ":memory:",
		HomeDir:        filepath.Join(t.TempDir(), "home"),
		AttachmentsDir: filepath.Join(t.TempDir(), "attachments"),
	})
	if err != nil {
		t.Fatalf("OpenSQLiteBundle: %v", err)
	}

	now := bundle.DB().NowISO()
	if err := bundle.DB().WriterQuery.Project.WithContext(ctx).Create(&model.Project{
		ID:        "proj_approval_1",
		Name:      "ello-approval",
		RootPath:  t.TempDir(),
		HostID:    "local",
		Revision:  1,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}

	botA, err := bundle.Bots.Create(ctx, botsvc.CreateBotInput{Name: "alpha_v1", Role: "Primary"})
	if err != nil || botA.HomeSessionID == nil {
		t.Fatalf("Create botA: %v", err)
	}
	botB, err := bundle.Bots.Create(ctx, botsvc.CreateBotInput{Name: "beta_v1", Role: "Peer"})
	if err != nil || botB.HomeSessionID == nil {
		t.Fatalf("Create botB: %v", err)
	}
	seedRunRow(t, bundle, "run_v1_a", *botA.HomeSessionID, botA.ID)
	seedRunRow(t, bundle, "run_v1_b", *botB.HomeSessionID, botB.ID)

	sessBus := sse.NewEventBus(sse.BusOptions{})
	jStore, err := journal.NewStore(journal.Options{BaseDir: filepath.Join(t.TempDir(), "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	sessSvc, err := sessionsvc.NewService(sessionsvc.Options{
		DB:           bundle.DB(),
		JournalStore: jStore,
		Bus:          sessBus,
	})
	if err != nil {
		t.Fatalf("sessionsvc.NewService: %v", err)
	}

	if slots == nil {
		slots = &controlledSlotReleaser{}
	}
	botH := bothandler.NewHandler(
		bundle.Bots, bundle.Folders, bundle.Memory, bundle.Items, bundle.Inbox, bundle.Waiters,
		bothandler.WithBotOfferResolver(sessSvc),
		bothandler.WithSlotReleaser(slots),
	)

	projID := "proj_approval_1"
	const (
		adminTok = "admin-tok-v1"
		botATok  = "ert_v1_bot_a"
		botBTok  = "ert_v1_bot_b"
	)
	verifier := multiRoleTestVerifier{
		adminToken: adminTok,
		agentRuns: map[string]*middleware.AgentScope{
			botATok: {
				RunID:     "run_v1_a",
				SessionID: *botA.HomeSessionID,
				BotID:     botA.ID,
				ProjectID: &projID,
			},
			botBTok: {
				RunID:     "run_v1_b",
				SessionID: *botB.HomeSessionID,
				BotID:     botB.ID,
				ProjectID: &projID,
			},
		},
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 127.0.0.1:0: %v", err)
	}
	addr := ln.Addr().String()
	h := server.New(
		server.WithListener(ln),
		server.WithTransport(standard.NewTransporter),
		server.WithCustomBinder(pack.NewStrictBinder()),
		server.WithStreamBody(true),
		server.WithExitWaitTime(500*time.Millisecond),
	)
	h.Use(middleware.Recovery(), middleware.RequestID())
	mwCfg := middleware.NewRouteMiddlewareConfig(verifier, nil, middleware.NewMemoryIdempotencyStore())
	botrouter.RegisterProtected(h, botH, mwCfg)

	go func() { _ = h.Run() }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, dErr := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if dErr == nil {
			_ = conn.Close()
			break
		}
		runtime.Gosched()
	}

	t.Cleanup(func() {
		sCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = h.Shutdown(sCtx)
		sessBus.Close()
		_ = bundle.Close()
	})

	return &unifiedApprovalEnv{
		baseURL:  "http://" + addr,
		adminTok: adminTok,
		botATok:  botATok,
		botBTok:  botBTok,
		bundle:   bundle,
		sessSvc:  sessSvc,
		botA:     botA,
		botB:     botB,
		slots:    slots,
	}
}

func seedRunRow(t *testing.T, bundle *botsvc.SQLiteBundle, runID, sessionID, botID string) {
	t.Helper()
	now := bundle.DB().NowISO()
	if err := bundle.DB().WriterQuery.Run.WithContext(context.Background()).Create(&model.Run{
		ID:          runID,
		SessionID:   sessionID,
		BotID:       botID,
		Status:      "running",
		HarnessID:   "native",
		TriggerKind: "user",
		StartedAt:   &now,
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("seed run %s: %v", runID, err)
	}
}

func doUnifiedJSON(t *testing.T, method, url, token string, body any) (*http.Response, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, url, rdr)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return resp, raw
}

func TestUnifiedV1AskMultiSelectSlotReleaseAndCancelOnTimeout(t *testing.T) {
	env := startUnifiedApprovalServer(t, nil)

	// 1. Operator token is rejected on agent-only POST /v1/ask (403).
	resp, _ := doUnifiedJSON(t, http.MethodPost, env.baseURL+"/v1/ask", env.adminTok, map[string]any{
		"question": "Admin should not call /v1/ask",
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("admin on POST /v1/ask = %d, want 403", resp.StatusCode)
	}

	// 2. Empty GET /v1/ask returns explicit JSON `"items":[]`.
	emptyResp, emptyBody := doUnifiedJSON(t, http.MethodGet, env.baseURL+"/v1/ask?state=pending", env.botATok, nil)
	if emptyResp.StatusCode != http.StatusOK || !strings.Contains(string(emptyBody), `"items":[]`) {
		t.Fatalf("GET empty /v1/ask = %d (%s), want items:[]", emptyResp.StatusCode, string(emptyBody))
	}

	// 3. Open-ended ask without item_id auto-creates a work item and can be answered via /v1/items/:id/comments.
	openResp, openBody := doUnifiedJSON(t, http.MethodPost, env.baseURL+"/v1/ask", env.botATok, map[string]any{
		"question": "Which domain should we deploy to?",
		"wait":     false,
	})
	if openResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/ask = %d (%s)", openResp.StatusCode, string(openBody))
	}
	var openCreated struct {
		OK          bool   `json:"ok"`
		InboxItemID string `json:"inbox_item_id"`
		WorkItemID  string `json:"work_item_id"`
		CommentID   string `json:"comment_id"`
	}
	if err := json.Unmarshal(openBody, &openCreated); err != nil || !openCreated.OK || openCreated.WorkItemID == "" {
		t.Fatalf("unexpected openCreated: %+v err=%v (%s)", openCreated, err, string(openBody))
	}
	ansResp, ansBody := doUnifiedJSON(t, http.MethodPost, env.baseURL+"/v1/items/"+openCreated.WorkItemID+"/comments", env.adminTok, map[string]any{
		"reply_to_ask_id": openCreated.CommentID,
		"body":            "app.ello.local",
	})
	if ansResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST answer comment = %d (%s)", ansResp.StatusCode, string(ansBody))
	}

	// 4. Blocking ask with label|description options woken via /v1/items/:id/comments.
	type waitOut struct {
		status int
		body   []byte
	}
	resCh := make(chan waitOut, 1)
	go func() {
		r, b := doUnifiedJSON(t, http.MethodPost, env.baseURL+"/v1/ask", env.botATok, map[string]any{
			"item_id":         openCreated.WorkItemID,
			"question":        "Confirm TLS mode?",
			"options":         []string{"Strict mTLS | Mutual certificate auth", "Standard TLS | Public CA"},
			"recommended":     "1",
			"wait":            true,
			"timeout_seconds": 15,
		})
		resCh <- waitOut{status: r.StatusCode, body: b}
	}()

	var blockingCommentID string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r, b := doUnifiedJSON(t, http.MethodGet, env.baseURL+"/v1/items/"+openCreated.WorkItemID, env.adminTok, nil)
		if r.StatusCode == http.StatusOK {
			var d struct {
				Status    string `json:"status"`
				ActiveAsk *struct {
					CommentID string `json:"comment_id"`
				} `json:"active_ask"`
			}
			_ = json.Unmarshal(b, &d)
			if d.Status == "needs_you" && d.ActiveAsk != nil && d.ActiveAsk.CommentID != openCreated.CommentID {
				blockingCommentID = d.ActiveAsk.CommentID
				break
			}
		}
		runtime.Gosched()
	}
	if blockingCommentID == "" {
		t.Fatal("timed out waiting for blocking ask active_ask")
	}
	r2, b2 := doUnifiedJSON(t, http.MethodPost, env.baseURL+"/v1/items/"+openCreated.WorkItemID+"/comments", env.adminTok, map[string]any{
		"reply_to_ask_id":    blockingCommentID,
		"selected_option_id": "opt_1",
		"body":               "Use internal CA bundle",
	})
	if r2.StatusCode != http.StatusCreated {
		t.Fatalf("POST blocking answer = %d (%s)", r2.StatusCode, string(b2))
	}
	wr := <-resCh
	if wr.status != http.StatusOK || !strings.Contains(string(wr.body), `"Strict mTLS"`) {
		t.Fatalf("blocking ask response = %d (%s)", wr.status, string(wr.body))
	}

	// 5. Short wait (<5s) skips ReleaseSlot and cancel_on_timeout=true cancels card cleanly.
	prevRel := env.slots.released.Load()
	cancelResp, cancelBody := doUnifiedJSON(t, http.MethodPost, env.baseURL+"/v1/ask", env.botATok, map[string]any{
		"question":          "Auto-cancel on timeout?",
		"options":           []string{"Yes", "No"},
		"wait":              true,
		"timeout_seconds":   0.15,
		"cancel_on_timeout": true,
	})
	if cancelResp.StatusCode != http.StatusOK || !strings.Contains(string(cancelBody), `"cancelled":true`) {
		t.Fatalf("cancel_on_timeout ask = %d (%s)", cancelResp.StatusCode, string(cancelBody))
	}
	if env.slots.released.Load() != prevRel {
		t.Fatalf("short wait (<5s) unexpectedly released slot")
	}

	// 6. Explicit POST /v1/ask/:inbox_item_id/cancel sets state=cancelled.
	cResp, cBody := doUnifiedJSON(t, http.MethodPost, env.baseURL+"/v1/ask", env.botATok, map[string]any{
		"question": "Manual cancel check?",
		"options":  []string{"Yes", "No"},
	})
	var cItem struct {
		InboxItemID string `json:"inbox_item_id"`
	}
	_ = json.Unmarshal(cBody, &cItem)
	if cResp.StatusCode != http.StatusOK || cItem.InboxItemID == "" {
		t.Fatalf("create cancelable ask = %d (%s)", cResp.StatusCode, string(cBody))
	}
	canResp, canBody := doUnifiedJSON(t, http.MethodPost, env.baseURL+"/v1/ask/"+cItem.InboxItemID+"/cancel", env.botATok, map[string]any{
		"reason": "superseded by plan",
	})
	if canResp.StatusCode != http.StatusOK || !strings.Contains(string(canBody), `"cancelled"`) {
		t.Fatalf("POST /v1/ask/:id/cancel = %d (%s)", canResp.StatusCode, string(canBody))
	}
}

func TestUnifiedV1AskTimeoutConcurrentResolveZeroLostAnswer(t *testing.T) {
	enteredReacquire := make(chan string, 1)
	unblockReacquire := make(chan struct{})
	slots := &controlledSlotReleaser{
		onReacquire: func(ctx context.Context, inboxItemID string) error {
			enteredReacquire <- inboxItemID
			select {
			case <-unblockReacquire:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	}
	env := startUnifiedApprovalServer(t, slots)
	wakeRec := &askTestWakeRecorder{ch: make(chan workitem.CommentWakeRequest, 4)}
	env.bundle.Items.SetCommentWakePort(wakeRec)

	type askOutcome struct {
		status int
		body   []byte
	}
	askDone := make(chan askOutcome, 1)
	go func() {
		r, b := doUnifiedJSON(t, http.MethodPost, env.baseURL+"/v1/ask", env.botATok, map[string]any{
			"question":        "Race between timeout and human answer?",
			"options":         []string{"Proceed", "Hold"},
			"wait":            true,
			"timeout_seconds": 5,
		})
		askDone <- askOutcome{status: r.StatusCode, body: b}
	}()

	var inboxItemID string
	select {
	case inboxItemID = <-enteredReacquire:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for ask --wait to enter ReacquireSlot")
	}

	resResp, resBody := doUnifiedJSON(t, http.MethodPost, env.baseURL+"/v1/inbox/"+inboxItemID+"/resolve", env.adminTok, map[string]any{
		"kind":                "choice",
		"decision":            "selected",
		"selected_option_ids": []string{"opt_1"},
	})
	if resResp.StatusCode != http.StatusOK || !strings.Contains(string(resBody), `"durable_resume"`) {
		t.Fatalf("expected durable_resume on post-timeout concurrent resolve, got %d (%s)", resResp.StatusCode, string(resBody))
	}
	select {
	case wake := <-wakeRec.ch:
		if wake.SourceKind != "work_item_ask_answered" {
			t.Fatalf("unexpected wake source_kind: %+v", wake)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("expected durable_resume wake")
	}

	close(unblockReacquire)
	got := <-askDone
	if got.status != http.StatusOK || !strings.Contains(string(got.body), `"status":"timeout"`) {
		t.Fatalf("expected HTTP 200 status=timeout, got %d (%s)", got.status, string(got.body))
	}
}

func TestUnifiedV1SoulProposalLifecycleCancelIsolationAndBotOfferNormalization(t *testing.T) {
	env := startUnifiedApprovalServer(t, nil)
	ctx := context.Background()

	// 1. Seed SOUL.md and read via GET /v1/bots/:bot_id/soul as agent_run.
	initialSoul := "# Alpha\nLine 1\nLine 2\n"
	if _, err := env.bundle.Bots.PutSoul(ctx, env.botA.ID, initialSoul, "", true); err != nil {
		t.Fatalf("PutSoul seed: %v", err)
	}
	soulResp, soulBody := doUnifiedJSON(t, http.MethodGet, env.baseURL+"/v1/bots/"+env.botA.ID+"/soul", env.botATok, nil)
	if soulResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/bots/:id/soul = %d (%s)", soulResp.StatusCode, string(soulBody))
	}
	var soulSnap struct {
		Revision string `json:"revision"`
		SHA256   string `json:"sha256"`
	}
	_ = json.Unmarshal(soulBody, &soulSnap)

	// 2. Propose SOUL.md edit via POST /v1/bots/soul/propose, verify Bot B cannot cancel Bot A's proposal (403),
	// then Bot A cancels via POST /v1/bots/soul/proposals/:id/cancel -> terminal state "cancelled",
	// and subsequent admin approve fails with 409 leaving SOUL.md unchanged.
	propResp, propBody := doUnifiedJSON(t, http.MethodPost, env.baseURL+"/v1/bots/soul/propose", env.botATok, map[string]any{
		"proposed_content":  initialSoul + "Added line\n",
		"reason":            "Propose policy update",
		"expected_revision": soulSnap.Revision,
	})
	if propResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots/soul/propose = %d (%s)", propResp.StatusCode, string(propBody))
	}
	var prop struct {
		InboxItemID string `json:"inbox_item_id"`
	}
	_ = json.Unmarshal(propBody, &prop)
	if prop.InboxItemID == "" {
		t.Fatalf("missing inbox_item_id in %s", string(propBody))
	}

	// Cross-bot cancel MUST be denied (403).
	forbidResp, forbidBody := doUnifiedJSON(t, http.MethodPost, env.baseURL+"/v1/bots/soul/proposals/"+prop.InboxItemID+"/cancel", env.botBTok, map[string]any{
		"reason": "hijack attempt",
	})
	if forbidResp.StatusCode != http.StatusForbidden {
		t.Fatalf("Bot B cancelling Bot A soul proposal = %d (%s), want 403", forbidResp.StatusCode, string(forbidBody))
	}

	// Own-bot cancel succeeds with state="cancelled".
	canResp, canBody := doUnifiedJSON(t, http.MethodPost, env.baseURL+"/v1/bots/soul/proposals/"+prop.InboxItemID+"/cancel", env.botATok, map[string]any{
		"reason": "withdrawn",
	})
	if canResp.StatusCode != http.StatusOK || !strings.Contains(string(canBody), `"cancelled"`) {
		t.Fatalf("POST /v1/bots/soul/proposals/:id/cancel = %d (%s)", canResp.StatusCode, string(canBody))
	}

	// Approving cancelled proposal returns 409 and leaves SOUL.md untouched.
	resResp, resBody := doUnifiedJSON(t, http.MethodPost, env.baseURL+"/v1/inbox/"+prop.InboxItemID+"/resolve", env.adminTok, map[string]any{
		"kind":     "soul_edit",
		"decision": "approve",
	})
	if resResp.StatusCode != http.StatusConflict {
		t.Fatalf("approve cancelled soul proposal = %d (%s), want 409", resResp.StatusCode, string(resBody))
	}
	afterDoc, err := env.bundle.Bots.GetSoul(ctx, env.botA.ID)
	if err != nil || afterDoc.Content != initialSoul {
		t.Fatalf("SOUL.md mutated after cancelled approve: %q err=%v", afterDoc.Content, err)
	}

	// 3. Blocking SOUL.md proposal approved concurrently updates SOUL.md & wakes inline waiter.
	v2Soul := "# Alpha\nLine 1\nLine 2 updated\nLine 3\n"
	waitCh := make(chan struct {
		status int
		body   []byte
	}, 1)
	go func() {
		r, b := doUnifiedJSON(t, http.MethodPost, env.baseURL+"/v1/bots/soul/propose", env.botATok, map[string]any{
			"proposed_content": v2Soul,
			"reason":           "Blocking approve check",
			"wait":             true,
			"timeout_seconds":  10,
		})
		waitCh <- struct {
			status int
			body   []byte
		}{status: r.StatusCode, body: b}
	}()

	var pendingSoulID string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := inbox.StatePending
		kind := inbox.KindSoulEdit
		page, lErr := env.bundle.Inbox.ListItems(ctx, inbox.ListOptions{State: &st, Kind: &kind, Limit: 10})
		if lErr == nil && len(page.Items) > 0 && env.slots.released.Load() >= 1 {
			pendingSoulID = page.Items[0].ID
			break
		}
		runtime.Gosched()
	}
	if pendingSoulID == "" {
		t.Fatal("timed out waiting for pending soul_edit card")
	}
	appResp, appBody := doUnifiedJSON(t, http.MethodPost, env.baseURL+"/v1/inbox/"+pendingSoulID+"/resolve", env.adminTok, map[string]any{
		"kind":     "soul_edit",
		"decision": "approve",
	})
	if appResp.StatusCode != http.StatusOK {
		t.Fatalf("approve soul_edit = %d (%s)", appResp.StatusCode, string(appBody))
	}
	waitRes := <-waitCh
	if waitRes.status != http.StatusOK || !strings.Contains(string(waitRes.body), `"approved":true`) {
		t.Fatalf("blocking soul propose = %d (%s)", waitRes.status, string(waitRes.body))
	}

	// 4. Bot Offer create, GET /v1/bots/offers status normalization (resolved->created, ignored->dismissed),
	// GET /v1/bots/offers/:id, and POST /v1/bots/offers/:id/cancel.
	offer1Resp, offer1Body := doUnifiedJSON(t, http.MethodPost, env.baseURL+"/v1/bots/offer", env.botATok, map[string]any{
		"name": "gamma_v1",
		"role": "Specialist",
	})
	if offer1Resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots/offer = %d (%s)", offer1Resp.StatusCode, string(offer1Body))
	}
	var offer1 struct {
		OfferID string `json:"offer_id"`
	}
	_ = json.Unmarshal(offer1Body, &offer1)

	getResp, getBody := doUnifiedJSON(t, http.MethodGet, env.baseURL+"/v1/bots/offers/"+offer1.OfferID, env.botATok, nil)
	if getResp.StatusCode != http.StatusOK || !strings.Contains(string(getBody), `"gamma_v1"`) {
		t.Fatalf("GET /v1/bots/offers/:id = %d (%s)", getResp.StatusCode, string(getBody))
	}

	// Resolve offer1 as created via session service, create offer2 and dismiss, create offer3 and cancel via API.
	targetBot, err := env.bundle.Bots.Create(ctx, botsvc.CreateBotInput{Name: "gamma_created", Role: "Target"})
	if err != nil {
		t.Fatalf("Create targetBot: %v", err)
	}
	if _, err := env.sessSvc.ResolveBotOffer(ctx, *env.botA.HomeSessionID, offer1.OfferID, sessionsvc.ResolveBotOfferRequest{
		Status:         sessionsvc.BotOfferCreated,
		CreatedBotID:   &targetBot.ID,
		CreatedBotName: &targetBot.Name,
	}); err != nil {
		t.Fatalf("ResolveBotOffer created: %v", err)
	}

	offer2Resp, offer2Body := doUnifiedJSON(t, http.MethodPost, env.baseURL+"/v1/bots/offer", env.botATok, map[string]any{
		"name": "delta_v1",
		"role": "Dismissed",
	})
	if offer2Resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots/offer 2 = %d (%s)", offer2Resp.StatusCode, string(offer2Body))
	}
	var offer2 struct {
		OfferID string `json:"offer_id"`
	}
	_ = json.Unmarshal(offer2Body, &offer2)
	if _, err := env.sessSvc.ResolveBotOffer(ctx, *env.botA.HomeSessionID, offer2.OfferID, sessionsvc.ResolveBotOfferRequest{
		Action: "dismiss",
	}); err != nil {
		t.Fatalf("ResolveBotOffer dismiss: %v", err)
	}

	resListResp, resListBody := doUnifiedJSON(t, http.MethodGet, env.baseURL+"/v1/bots/offers?status=resolved", env.botATok, nil)
	if resListResp.StatusCode != http.StatusOK || !strings.Contains(string(resListBody), offer1.OfferID) || strings.Contains(string(resListBody), offer2.OfferID) {
		t.Fatalf("GET /v1/bots/offers?status=resolved = %d (%s)", resListResp.StatusCode, string(resListBody))
	}
	ignListResp, ignListBody := doUnifiedJSON(t, http.MethodGet, env.baseURL+"/v1/bots/offers?status=ignored", env.botATok, nil)
	if ignListResp.StatusCode != http.StatusOK || !strings.Contains(string(ignListBody), offer2.OfferID) || strings.Contains(string(ignListBody), offer1.OfferID) {
		t.Fatalf("GET /v1/bots/offers?status=ignored = %d (%s)", ignListResp.StatusCode, string(ignListBody))
	}

	offer3Resp, offer3Body := doUnifiedJSON(t, http.MethodPost, env.baseURL+"/v1/bots/offer", env.botATok, map[string]any{
		"name": "epsilon_v1",
		"role": "Cancelled",
	})
	var offer3 struct {
		OfferID string `json:"offer_id"`
	}
	_ = json.Unmarshal(offer3Body, &offer3)
	if offer3Resp.StatusCode != http.StatusCreated || offer3.OfferID == "" {
		t.Fatalf("POST /v1/bots/offer 3 = %d (%s)", offer3Resp.StatusCode, string(offer3Body))
	}
	canOfferResp, canOfferBody := doUnifiedJSON(t, http.MethodPost, env.baseURL+"/v1/bots/offers/"+offer3.OfferID+"/cancel", env.botATok, map[string]any{
		"reason": "no longer needed",
	})
	if canOfferResp.StatusCode != http.StatusOK || !strings.Contains(string(canOfferBody), `"cancelled"`) {
		t.Fatalf("POST /v1/bots/offers/:id/cancel = %d (%s)", canOfferResp.StatusCode, string(canOfferBody))
	}
}
