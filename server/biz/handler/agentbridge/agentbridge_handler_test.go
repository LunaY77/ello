package agentbridge_test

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
	bridgehandler "github.com/LunaY77/ello/server/biz/handler/agentbridge"
	bothandler "github.com/LunaY77/ello/server/biz/handler/bot"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	bridgerouter "github.com/LunaY77/ello/server/biz/router/agentbridge"
	botrouter "github.com/LunaY77/ello/server/biz/router/bot"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type mapRunVerifier struct {
	scopes map[string]*workitem.InternalCallerScope
}

func (v mapRunVerifier) VerifyRunToken(_ context.Context, rawToken string) (*workitem.InternalCallerScope, error) {
	if s, ok := v.scopes[rawToken]; ok {
		return s, nil
	}
	return nil, errno.Unauthorized
}

type staticAdminVerifier struct {
	token string
}

func (v staticAdminVerifier) VerifyBearerToken(_ context.Context, rawToken, _ string) (*middleware.Principal, error) {
	if rawToken != v.token {
		return nil, errno.Unauthorized
	}
	return &middleware.Principal{DeviceID: "local_admin", Role: middleware.RoleLocalAdmin, Scopes: []string{"*"}}, nil
}

func (v staticAdminVerifier) VerifyStreamTicket(_ context.Context, _, _ string) (*middleware.Principal, error) {
	return nil, errno.Unauthorized
}

type stubRedactor struct{}

func (stubRedactor) RedactText(text string) string {
	return strings.ReplaceAll(text, "sk-super-secret", "[REDACTED]")
}

type countingSlotReleaser struct {
	released   atomic.Int32
	reacquired atomic.Int32
}

func (s *countingSlotReleaser) ReleaseSlot(_ context.Context, _ workitem.InternalCallerScope, _ string) error {
	s.released.Add(1)
	return nil
}

func (s *countingSlotReleaser) ReacquireSlot(_ context.Context, _ workitem.InternalCallerScope, _ string) error {
	s.reacquired.Add(1)
	return nil
}

func startHertz(t *testing.T, registerFn func(*server.Hertz)) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 127.0.0.1:0: %v", err)
	}
	addr := ln.Addr().String()
	h := server.New(
		server.WithListener(ln),
		server.WithTransport(standard.NewTransporter),
		server.WithCustomBinder(pack.NewStrictBinder()),
		server.WithExitWaitTime(500*time.Millisecond),
	)
	h.Use(middleware.Recovery(), middleware.RequestID())
	registerFn(h)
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
	return "http://" + addr, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = h.Shutdown(ctx)
	}
}

func seedTestProject(t *testing.T, bundle *botsvc.SQLiteBundle, id, name, rootPath string) {
	t.Helper()
	now := bundle.DB().NowISO()
	if err := bundle.DB().WriterQuery.Project.WithContext(context.Background()).Create(&model.Project{
		ID:        id,
		Name:      name,
		RootPath:  rootPath,
		HostID:    "local",
		Revision:  1,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed project %s: %v", id, err)
	}
}

func seedTestRun(t *testing.T, bundle *botsvc.SQLiteBundle, id, sessionID, botID string) {
	t.Helper()
	now := bundle.DB().NowISO()
	if err := bundle.DB().WriterQuery.Run.WithContext(context.Background()).Create(&model.Run{
		ID:          id,
		SessionID:   sessionID,
		BotID:       botID,
		HarnessID:   "native",
		Status:      "running",
		TriggerKind: "user",
		Priority:    0,
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("seed run %s: %v", id, err)
	}
}

func doReq(t *testing.T, method, url, token string, headers map[string]string, body any) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, url, reader)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	rawResp, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read resp: %v", err)
	}
	return resp, rawResp
}

// TestInternalAgentBridgeAll11RoutesAndScopeIsolationE2E exercises all 11
// internal Agent Bridge routes (ask, bot offer, work items, and memory)
// on an isolated Hertz server backed by real :memory: SQLite,
// verifying single-run auth (401), anti-spoofing headers (403), cross-bot item
// scope isolation (403 WORK_ITEM_SCOPE_FORBIDDEN), fail-closed memory scopes,
// inline Ask --wait wakeup via public Inbox resolve, and zero silent Bot creation.
func TestInternalAgentBridgeAll11RoutesAndScopeIsolationE2E(t *testing.T) {
	middleware.RegisterGoPoolPanicHandler(nil)

	bundle, err := botsvc.OpenSQLiteBundle(context.Background(), botsvc.SQLiteBundleConfig{
		DBPath:  ":memory:",
		HomeDir: filepath.Join(t.TempDir(), "home"),
	})
	if err != nil {
		t.Fatalf("OpenSQLiteBundle: %v", err)
	}
	defer func() { _ = bundle.Close() }()

	seedTestProject(t, bundle, "proj_bridge", "ello", t.TempDir())
	botA, err := bundle.Bots.Create(context.Background(), botsvc.CreateBotInput{Name: "bridge_alpha", Role: "Alpha"})
	if err != nil {
		t.Fatalf("Create botA: %v", err)
	}
	botB, err := bundle.Bots.Create(context.Background(), botsvc.CreateBotInput{Name: "bridge_beta", Role: "Beta"})
	if err != nil {
		t.Fatalf("Create botB: %v", err)
	}
	seedTestRun(t, bundle, "run_a", *botA.HomeSessionID, botA.ID)
	seedTestRun(t, bundle, "run_b", *botB.HomeSessionID, botB.ID)

	projID := "proj_bridge"
	slots := &countingSlotReleaser{}
	verifier := mapRunVerifier{
		scopes: map[string]*workitem.InternalCallerScope{
			"run-tok-a": {
				RunID:     "run_a",
				SessionID: *botA.HomeSessionID,
				BotID:     botA.ID,
				ProjectID: &projID,
			},
			"run-tok-b": {
				RunID:     "run_b",
				SessionID: *botB.HomeSessionID,
				BotID:     botB.ID,
			},
		},
	}

	sessBus := sse.NewEventBus(sse.BusOptions{})
	t.Cleanup(sessBus.Close)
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

	bh := bridgehandler.NewHandler(
		sessSvc, bundle.Memory, bundle.Items, bundle.Inbox, bundle.Waiters,
		bridgehandler.WithRedactor(stubRedactor{}),
		bridgehandler.WithSlotReleaser(slots),
	)
	botH := bothandler.NewHandler(
		bundle.Bots, bundle.Folders, bundle.Memory, bundle.Items, bundle.Inbox, bundle.Waiters,
	)

	bridgeBase, stopBridge := startHertz(t, func(h *server.Hertz) {
		bridgerouter.RegisterProtected(h, bh, bridgerouter.MiddlewareConfig{
			RunTokens:   verifier,
			Idempotency: middleware.NewMemoryIdempotencyStore(),
		})
	})
	defer stopBridge()
	pubBase, stopPub := startHertz(t, func(h *server.Hertz) {
		botrouter.RegisterWithMiddleware(
			h,
			botH,
			nil,
			middleware.Auth(staticAdminVerifier{token: "admin-tok"}),
			middleware.RequireRole(middleware.RoleLocalAdmin, middleware.RoleUIClient),
			middleware.Idempotency(middleware.NewMemoryIdempotencyStore()),
		)
	})
	defer stopPub()

	// 1. Missing/invalid run token -> 401 INVALID_RUN_TOKEN.
	r, b := doReq(t, http.MethodPost, bridgeBase+"/internal/v1/memory/search", "", nil, map[string]any{"query": "x"})
	if r.StatusCode != http.StatusUnauthorized || !strings.Contains(string(b), "INVALID_RUN_TOKEN") {
		t.Fatalf("missing run token = %d, want 401 INVALID_RUN_TOKEN (%s)", r.StatusCode, string(b))
	}

	// 2. Memory write / read / search (bot + project + fail-closed personal/missing project).
	r, b = doReq(t, http.MethodPost, bridgeBase+"/internal/v1/memory/write", "run-tok-a", nil, map[string]any{
		"topic":   "notes",
		"content": "Token is sk-super-secret in bot memory.",
		"scope":   "bot",
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("memory/write bot = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodPost, bridgeBase+"/internal/v1/memory/read", "run-tok-a", nil, map[string]any{
		"topic": "notes",
		"scope": "bot",
	})
	if r.StatusCode != http.StatusOK || strings.Contains(string(b), "sk-super-secret") || !strings.Contains(string(b), "[REDACTED]") {
		t.Fatalf("memory/read bot redaction failed: status=%d body=%s", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodPost, bridgeBase+"/internal/v1/memory/search", "run-tok-a", nil, map[string]any{
		"query": "notes",
		"limit": 5,
		"scope": "bot",
	})
	if r.StatusCode != http.StatusOK || !strings.Contains(string(b), `"topic":"notes"`) {
		t.Fatalf("memory/search bot = %d, body=%s", r.StatusCode, string(b))
	}
	// Project scope write/read/search for run-tok-a (has project_id) vs run-tok-b (no project_id -> 400).
	r, b = doReq(t, http.MethodPost, bridgeBase+"/internal/v1/memory/write", "run-tok-a", nil, map[string]any{
		"topic":   "design",
		"content": "Shared project spec",
		"scope":   "project",
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("memory/write project = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodPost, bridgeBase+"/internal/v1/memory/search", "run-tok-a", nil, map[string]any{
		"query": "design",
		"scope": "project",
	})
	if r.StatusCode != http.StatusOK || !strings.Contains(string(b), `"scope":"project"`) {
		t.Fatalf("memory/search project = %d, body=%s", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodPost, bridgeBase+"/internal/v1/memory/search", "run-tok-b", nil, map[string]any{
		"query": "design",
		"scope": "project",
	})
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("project scope without project_id = %d, want 400 (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodPost, bridgeBase+"/internal/v1/memory/read", "run-tok-a", nil, map[string]any{
		"topic": "notes",
		"scope": "personal",
	})
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("personal scope must fail-closed 400, got %d (%s)", r.StatusCode, string(b))
	}

	// 3. POST /internal/v1/bots/offer (anti-spoofing 403 + 201 pending offer without creating Bot).
	r, b = doReq(t, http.MethodPost, bridgeBase+"/internal/v1/bots/offer", "run-tok-a", map[string]string{
		"X-Ello-Bot-Id": botB.ID,
	}, map[string]any{"name": "qa_bot", "role": "QA"})
	if r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), "SWARM_SCOPE_FORBIDDEN") {
		t.Fatalf("forged X-Ello-Bot-Id = %d, want 403 SWARM_SCOPE_FORBIDDEN (%s)", r.StatusCode, string(b))
	}
	sub, subErr := sessBus.Subscribe(*botA.HomeSessionID, "")
	if subErr != nil {
		t.Fatalf("sessBus.Subscribe: %v", subErr)
	}
	defer sub.Close()

	r, b = doReq(t, http.MethodPost, bridgeBase+"/internal/v1/bots/offer", "run-tok-a", map[string]string{
		"X-Ello-Bot-Id":     botA.ID,
		"X-Ello-Session-Id": *botA.HomeSessionID,
		"X-Ello-Run-Id":     "run_a",
	}, map[string]any{
		"name":        "qa_bot",
		"role":        "QA Reviewer",
		"project_ids": []string{"ello"},
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("POST /internal/v1/bots/offer = %d, want 201 (%s)", r.StatusCode, string(b))
	}
	var offerResp sessionsvc.BotCreateOfferResponse
	if err := json.Unmarshal(b, &offerResp); err != nil {
		t.Fatalf("unmarshal offerResp: %v", err)
	}
	if offerResp.Status != sessionsvc.BotOfferPending || len(offerResp.Proposal.ProjectIDs) != 1 || offerResp.Proposal.ProjectIDs[0] != "proj_bridge" {
		t.Fatalf("unexpected offerResp: %+v", offerResp)
	}
	// Confirm session SSE received system.notice for bot.create_offer.
	waitSSECtx, cancelSSE := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelSSE()
	sseItem, ok := sub.Next(waitSSECtx)
	if !ok || sseItem.Event == nil || sseItem.Event.Event != sse.EventSystemNotice || !strings.Contains(string(sseItem.Event.Payload), offerResp.OfferID) {
		t.Fatalf("unexpected SSE event for bot offer: ok=%v item=%+v", ok, sseItem)
	}
	// Confirm .v4.jsonl journal persisted bot.create_offer system.notice and is readable via ListRecords.
	recs, recErr := sessSvc.ListRecords(context.Background(), *botA.HomeSessionID, sessionsvc.RecordsRequest{Limit: 50})
	if recErr != nil {
		t.Fatalf("ListRecords: %v", recErr)
	}
	foundOfferRecord := false
	for _, rec := range recs.Items {
		if rec.Kind == journal.KindSystemNotice && strings.Contains(string(rec.Data), offerResp.OfferID) {
			foundOfferRecord = true
			break
		}
	}
	if !foundOfferRecord {
		t.Fatalf("expected bot.create_offer system.notice in .v4.jsonl records, got %+v", recs.Items)
	}
	// Confirm ResolveBotOffer persists bot.create_offer.resolved and broadcasts SSE.
	resolved, resErr := sessSvc.ResolveBotOffer(context.Background(), *botA.HomeSessionID, offerResp.OfferID, sessionsvc.ResolveBotOfferRequest{
		Status: sessionsvc.BotOfferDismissed,
	})
	if resErr != nil || resolved.Status != sessionsvc.BotOfferDismissed {
		t.Fatalf("ResolveBotOffer failed: resp=%+v err=%v", resolved, resErr)
	}
	waitResolveCtx, cancelResolve := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelResolve()
	resItem, ok := sub.Next(waitResolveCtx)
	if !ok || resItem.Event == nil || resItem.Event.Event != sse.EventSystemNotice || !strings.Contains(string(resItem.Event.Payload), sessionsvc.BotCreateOfferResolvedCode) {
		t.Fatalf("unexpected SSE event for ResolveBotOffer: ok=%v item=%+v", ok, resItem)
	}
	// Confirm qa_bot was NOT silently created in DB.
	if _, err := bundle.Bots.GetByName(context.Background(), "qa_bot"); err == nil {
		t.Fatal("CreateBotOffer must never silently create a Bot row")
	}

	// 4. POST /internal/v1/ask (wait=false and wait=true with inline resolve wakeup).
	r, b = doReq(t, http.MethodPost, bridgeBase+"/internal/v1/ask", "run-tok-a", nil, map[string]any{
		"question":    "Deploy now?",
		"options":     []string{"Yes", "No"},
		"recommended": "Yes",
		"wait":        false,
	})
	if r.StatusCode != http.StatusOK || !strings.Contains(string(b), `"status":"pending"`) {
		t.Fatalf("POST /internal/v1/ask wait=false = %d (%s)", r.StatusCode, string(b))
	}

	type askOutcome struct {
		status int
		body   []byte
	}
	waitCh := make(chan askOutcome, 1)
	go func() {
		wr, wb := doReq(t, http.MethodPost, bridgeBase+"/internal/v1/ask", "run-tok-a", nil, map[string]any{
			"question":        "Pick rollout strategy?",
			"options":         []string{"Canary", "BlueGreen"},
			"recommended":     "Canary",
			"wait":            true,
			"timeout_seconds": 10,
		})
		waitCh <- askOutcome{status: wr.StatusCode, body: wb}
	}()

	// Poll public /v1/inbox until the waiting choice card appears, then resolve it inline.
	var waitingInboxID string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		pr, pb := doReq(t, http.MethodGet, pubBase+"/v1/inbox?state=pending&kind=choice&bot_id="+botA.ID, "admin-tok", nil, nil)
		if pr.StatusCode == http.StatusOK {
			var page inbox.Page
			if json.Unmarshal(pb, &page) == nil {
				for _, it := range page.Items {
					if it.Title == "Pick rollout strategy?" {
						waitingInboxID = it.ID
						break
					}
				}
			}
		}
		if waitingInboxID != "" && slots.released.Load() >= 1 {
			break
		}
		runtime.Gosched()
	}
	if waitingInboxID == "" {
		t.Fatal("waiting choice inbox card did not appear")
	}

	rr, rb := doReq(t, http.MethodPost, pubBase+"/v1/inbox/"+waitingInboxID+"/resolve", "admin-tok", nil, map[string]any{
		"kind":                "choice",
		"decision":            "selected",
		"selected_option_ids": []string{"opt_1"},
		"note":                "ship sk-super-secret safely",
	})
	if rr.StatusCode != http.StatusOK || !strings.Contains(string(rb), `"resumed_via":"inline"`) {
		t.Fatalf("public resolve of waiting ask = %d (%s)", rr.StatusCode, string(rb))
	}

	out := <-waitCh
	if out.status != http.StatusOK || !strings.Contains(string(out.body), `"status":"resolved"`) ||
		!strings.Contains(string(out.body), `"choice":"Canary"`) || strings.Contains(string(out.body), "sk-super-secret") {
		t.Fatalf("wait=true ask outcome unexpected: status=%d body=%s", out.status, string(out.body))
	}
	if slots.released.Load() != 1 || slots.reacquired.Load() != 1 {
		t.Fatalf("expected slot release/reacquire = 1/1, got %d/%d", slots.released.Load(), slots.reacquired.Load())
	}

	// 5. Scoped WorkItems CRUD + Comments + Links + 403 cross-bot isolation.
	r, b = doReq(t, http.MethodPost, bridgeBase+"/internal/v1/items", "run-tok-a", nil, map[string]any{
		"title": "Alpha private work item",
		"owner": "bridge_alpha",
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("POST /internal/v1/items = %d, want 201 (%s)", r.StatusCode, string(b))
	}
	var itemA workitem.View
	if err := json.Unmarshal(b, &itemA); err != nil {
		t.Fatalf("unmarshal itemA: %v", err)
	}

	// Bot A can list, get, update, comment, and link its own item.
	r, b = doReq(t, http.MethodGet, bridgeBase+"/internal/v1/items", "run-tok-a", nil, nil)
	if r.StatusCode != http.StatusOK || !strings.Contains(string(b), itemA.ID) {
		t.Fatalf("GET /internal/v1/items (A) = %d (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodGet, bridgeBase+"/internal/v1/items/"+itemA.ID, "run-tok-a", nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET /internal/v1/items/:id (A) = %d (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodPatch, bridgeBase+"/internal/v1/items/"+itemA.ID, "run-tok-a", nil, map[string]any{
		"expected_revision": itemA.Revision,
		"status":            "in_progress",
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("PATCH /internal/v1/items/:id (A) = %d (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodPost, bridgeBase+"/internal/v1/items/"+itemA.ID+"/comments", "run-tok-a", nil, map[string]any{
		"body": "Working on it",
	})
	if r.StatusCode != http.StatusCreated || !strings.Contains(string(b), `"author_kind":"bot"`) {
		t.Fatalf("POST /internal/v1/items/:id/comments (A) = %d (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodPost, bridgeBase+"/internal/v1/items/"+itemA.ID+"/links", "run-tok-a", nil, map[string]any{
		"link_kind":  "url",
		"target_ref": "https://example.com/spec",
		"label":      "Spec",
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("POST /internal/v1/items/:id/links (A) = %d (%s)", r.StatusCode, string(b))
	}

	// Bot B is strictly isolated: list hides itemA; get/patch/comment/link all return 403 WORK_ITEM_SCOPE_FORBIDDEN.
	r, b = doReq(t, http.MethodGet, bridgeBase+"/internal/v1/items", "run-tok-b", nil, nil)
	if r.StatusCode != http.StatusOK || strings.Contains(string(b), itemA.ID) {
		t.Fatalf("GET /internal/v1/items (B) leaked itemA: %s", string(b))
	}
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/internal/v1/items/" + itemA.ID, nil},
		{http.MethodPatch, "/internal/v1/items/" + itemA.ID, map[string]any{"expected_revision": 2, "title": "hijack"}},
		{http.MethodPost, "/internal/v1/items/" + itemA.ID + "/comments", map[string]any{"body": "hijack"}},
		{http.MethodPost, "/internal/v1/items/" + itemA.ID + "/links", map[string]any{"link_kind": "url", "target_ref": "https://evil.test"}},
	} {
		r, b = doReq(t, tc.method, bridgeBase+tc.path, "run-tok-b", nil, tc.body)
		if r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), "WORK_ITEM_SCOPE_FORBIDDEN") {
			t.Fatalf("cross-bot %s %s = %d, want 403 WORK_ITEM_SCOPE_FORBIDDEN (%s)", tc.method, tc.path, r.StatusCode, string(b))
		}
	}
}

type hookSlotReleaser struct {
	onRelease func(inboxItemID string)
}

func (s *hookSlotReleaser) ReleaseSlot(_ context.Context, _ workitem.InternalCallerScope, inboxItemID string) error {
	if s.onRelease != nil {
		s.onRelease(inboxItemID)
	}
	return nil
}

func (s *hookSlotReleaser) ReacquireSlot(_ context.Context, _ workitem.InternalCallerScope, _ string) error {
	return nil
}

// TestInternalBridgeScopeHeaderAntiSpoofingAllRoutes verifies P1-1: forged
// X-Ello-Bot-Id and X-Ello-Swarm-Id headers are rejected with 403
// SWARM_SCOPE_FORBIDDEN by requireRunTokenMiddleware on all 11 /internal/v1/* routes.
func TestInternalBridgeScopeHeaderAntiSpoofingAllRoutes(t *testing.T) {
	middleware.RegisterGoPoolPanicHandler(nil)

	bundle, err := botsvc.OpenSQLiteBundle(context.Background(), botsvc.SQLiteBundleConfig{
		DBPath:  ":memory:",
		HomeDir: filepath.Join(t.TempDir(), "home"),
	})
	if err != nil {
		t.Fatalf("OpenSQLiteBundle: %v", err)
	}
	defer func() { _ = bundle.Close() }()

	botA, err := bundle.Bots.Create(context.Background(), botsvc.CreateBotInput{Name: "spoof_a"})
	if err != nil {
		t.Fatalf("Create botA: %v", err)
	}
	botB, err := bundle.Bots.Create(context.Background(), botsvc.CreateBotInput{Name: "spoof_b"})
	if err != nil {
		t.Fatalf("Create botB: %v", err)
	}
	seedTestRun(t, bundle, "run_spoof", *botA.HomeSessionID, botA.ID)
	swarmA := "swm_alpha"
	verifier := mapRunVerifier{
		scopes: map[string]*workitem.InternalCallerScope{
			"run-tok-spoof": {
				RunID:     "run_spoof",
				SessionID: *botA.HomeSessionID,
				BotID:     botA.ID,
				SwarmID:   &swarmA,
			},
		},
	}

	bh := bridgehandler.NewHandler(
		nil, bundle.Memory, bundle.Items, bundle.Inbox, bundle.Waiters,
	)
	bridgeBase, stopBridge := startHertz(t, func(h *server.Hertz) {
		bridgerouter.RegisterProtected(h, bh, bridgerouter.MiddlewareConfig{RunTokens: verifier})
	})
	defer stopBridge()

	routes := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/internal/v1/ask", map[string]any{"question": "ok?", "wait": false}},
		{http.MethodPost, "/internal/v1/bots/offer", map[string]any{"name": "offered_bot"}},
		{http.MethodPost, "/internal/v1/memory/search", map[string]any{"query": "x"}},
		{http.MethodPost, "/internal/v1/memory/read", map[string]any{"topic": "notes"}},
		{http.MethodPost, "/internal/v1/memory/write", map[string]any{"topic": "notes", "content": "hi"}},
		{http.MethodGet, "/internal/v1/items", nil},
		{http.MethodPost, "/internal/v1/items", map[string]any{"title": "task"}},
		{http.MethodGet, "/internal/v1/items/witem_any", nil},
		{http.MethodPatch, "/internal/v1/items/witem_any", map[string]any{"expected_revision": 1, "title": "x"}},
		{http.MethodPost, "/internal/v1/items/witem_any/comments", map[string]any{"body": "hi"}},
		{http.MethodPost, "/internal/v1/items/witem_any/links", map[string]any{"link_kind": "url", "target_ref": "https://example.com"}},
	}

	forgedHeaderSets := []map[string]string{
		{"X-Ello-Bot-Id": botB.ID},
		{"X-Ello-Swarm-Id": "swm_forged"},
	}
	for _, hdrs := range forgedHeaderSets {
		for _, rt := range routes {
			r, b := doReq(t, rt.method, bridgeBase+rt.path, "run-tok-spoof", hdrs, rt.body)
			if r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), "SWARM_SCOPE_FORBIDDEN") {
				t.Fatalf("forged %v on %s %s = %d, want 403 SWARM_SCOPE_FORBIDDEN (%s)", hdrs, rt.method, rt.path, r.StatusCode, string(b))
			}
		}
	}

	// Matching headers succeed normally.
	r, b := doReq(t, http.MethodGet, bridgeBase+"/internal/v1/items", "run-tok-spoof", map[string]string{
		"X-Ello-Bot-Id":   botA.ID,
		"X-Ello-Swarm-Id": swarmA,
	}, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("matching scope headers GET /internal/v1/items = %d, want 200 (%s)", r.StatusCode, string(b))
	}
}

// TestAskWaiterPreRegistrationAndResetHomeSessionWakeup verifies P0-2:
// (1) resolving immediately after CreateItem (before select enters wait) wakes
// the pre-registered waiter without lost-wakeup timeout;
// (2) ResetHomeSession(force_stop=true) writes resolution_json and immediately
// wakes a blocked ask --wait request as status="cancelled".
func TestAskWaiterPreRegistrationAndResetHomeSessionWakeup(t *testing.T) {
	middleware.RegisterGoPoolPanicHandler(nil)

	bundle, err := botsvc.OpenSQLiteBundle(context.Background(), botsvc.SQLiteBundleConfig{
		DBPath:  ":memory:",
		HomeDir: filepath.Join(t.TempDir(), "home"),
	})
	if err != nil {
		t.Fatalf("OpenSQLiteBundle: %v", err)
	}
	defer func() { _ = bundle.Close() }()

	botA, err := bundle.Bots.Create(context.Background(), botsvc.CreateBotInput{Name: "race_bot"})
	if err != nil {
		t.Fatalf("Create botA: %v", err)
	}
	seedTestRun(t, bundle, "run_race", *botA.HomeSessionID, botA.ID)

	botH := bothandler.NewHandler(
		bundle.Bots, bundle.Folders, bundle.Memory, bundle.Items, bundle.Inbox, bundle.Waiters,
	)
	pubBase, stopPub := startHertz(t, func(h *server.Hertz) {
		botrouter.RegisterWithMiddleware(
			h,
			botH,
			nil,
			middleware.Auth(staticAdminVerifier{token: "admin-tok"}),
			middleware.RequireRole(middleware.RoleLocalAdmin, middleware.RoleUIClient),
		)
	})
	defer stopPub()

	var (
		mode        atomic.Int32 // 1 = immediate resolve race, 2 = signal blocked for reset
		enteredWait = make(chan string, 1)
	)
	slots := &hookSlotReleaser{
		onRelease: func(inboxItemID string) {
			switch mode.Load() {
			case 1:
				// Simulate a resolve occurring immediately after CreateItem commits,
				// before waitForAskResolution reaches its select statement.
				rr, rb := doReq(t, http.MethodPost, pubBase+"/v1/inbox/"+inboxItemID+"/resolve", "admin-tok", nil, map[string]any{
					"kind":                "choice",
					"decision":            "selected",
					"selected_option_ids": []string{"opt_1"},
				})
				if rr.StatusCode != http.StatusOK || !strings.Contains(string(rb), `"resumed_via":"inline"`) {
					t.Errorf("early resolve failed: status=%d body=%s", rr.StatusCode, string(rb))
				}
			case 2:
				enteredWait <- inboxItemID
			}
		},
	}

	verifier := mapRunVerifier{
		scopes: map[string]*workitem.InternalCallerScope{
			"run-tok-race": {
				RunID:     "run_race",
				SessionID: *botA.HomeSessionID,
				BotID:     botA.ID,
			},
		},
	}
	bh := bridgehandler.NewHandler(
		nil, bundle.Memory, bundle.Items, bundle.Inbox, bundle.Waiters,
		bridgehandler.WithSlotReleaser(slots),
	)
	bridgeBase, stopBridge := startHertz(t, func(h *server.Hertz) {
		bridgerouter.RegisterProtected(h, bh, bridgerouter.MiddlewareConfig{RunTokens: verifier})
	})
	defer stopBridge()

	// Subcase 1: immediate resolve before select must NOT lose wakeup.
	mode.Store(1)
	r, b := doReq(t, http.MethodPost, bridgeBase+"/internal/v1/ask", "run-tok-race", nil, map[string]any{
		"question":        "Immediate resolve race?",
		"options":         []string{"Canary", "Abort"},
		"wait":            true,
		"timeout_seconds": 5,
	})
	if r.StatusCode != http.StatusOK || !strings.Contains(string(b), `"status":"resolved"`) ||
		strings.Contains(string(b), `"approved":true`) || !strings.Contains(string(b), `"choice":"Canary"`) {
		t.Fatalf("early resolve race lost wakeup or leaked misleading approved:true: status=%d body=%s", r.StatusCode, string(b))
	}

	// Subcase 2: ResetHomeSession(force_stop=true) wakes blocked ask immediately as cancelled.
	mode.Store(2)
	type askRes struct {
		status int
		body   []byte
	}
	askDone := make(chan askRes, 1)
	go func() {
		wr, wb := doReq(t, http.MethodPost, bridgeBase+"/internal/v1/ask", "run-tok-race", nil, map[string]any{
			"question":        "Wait until home reset?",
			"options":         []string{"Yes", "No"},
			"wait":            true,
			"timeout_seconds": 30,
		})
		askDone <- askRes{status: wr.StatusCode, body: wb}
	}()

	var blockedItemID string
	select {
	case blockedItemID = <-enteredWait:
	case <-time.After(5 * time.Second):
		t.Fatal("ask --wait did not reach waiting state")
	}

	rr, rb := doReq(t, http.MethodPost, pubBase+"/v1/bots/"+botA.ID+"/home-session/reset", "admin-tok", nil, map[string]any{
		"force_stop": true,
	})
	if rr.StatusCode != http.StatusOK {
		t.Fatalf("ResetHomeSession(force_stop=true) = %d (%s)", rr.StatusCode, string(rb))
	}

	select {
	case out := <-askDone:
		if out.status != http.StatusOK || !strings.Contains(string(out.body), `"status":"cancelled"`) ||
			!strings.Contains(string(out.body), `"approved":false`) {
			t.Fatalf("ask --wait after reset = status:%d body:%s, want cancelled/false", out.status, string(out.body))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ask --wait remained blocked after ResetHomeSession(force_stop=true)")
	}

	ir, ib := doReq(t, http.MethodGet, pubBase+"/v1/inbox/"+blockedItemID, "admin-tok", nil, nil)
	if ir.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/inbox/%s = %d (%s)", blockedItemID, ir.StatusCode, string(ib))
	}
	var itemView inbox.ItemView
	if err := json.Unmarshal(ib, &itemView); err != nil {
		t.Fatalf("unmarshal ignored inbox item: %v", err)
	}
	var resMeta struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(itemView.Resolution, &resMeta)
	if itemView.State != inbox.StateIgnored || itemView.Outcome == nil || *itemView.Outcome != inbox.OutcomeDismissed ||
		resMeta.Reason != "home_session_reset" {
		t.Fatalf("ignored inbox audit incomplete: state=%s outcome=%v resolution=%s", itemView.State, itemView.Outcome, string(itemView.Resolution))
	}
}

// TestCreateBotOfferValidation verifies P1-3: invalid default_harness_id,
// invalid default_effort, and oversized fields all return 422 VALIDATION_ERROR.
func TestCreateBotOfferValidation(t *testing.T) {
	middleware.RegisterGoPoolPanicHandler(nil)

	bundle, err := botsvc.OpenSQLiteBundle(context.Background(), botsvc.SQLiteBundleConfig{
		DBPath:  ":memory:",
		HomeDir: filepath.Join(t.TempDir(), "home"),
	})
	if err != nil {
		t.Fatalf("OpenSQLiteBundle: %v", err)
	}
	defer func() { _ = bundle.Close() }()

	botA, err := bundle.Bots.Create(context.Background(), botsvc.CreateBotInput{Name: "offer_val_bot"})
	if err != nil {
		t.Fatalf("Create botA: %v", err)
	}
	verifier := mapRunVerifier{
		scopes: map[string]*workitem.InternalCallerScope{
			"run-tok-offer": {
				RunID:     "run_offer",
				SessionID: *botA.HomeSessionID,
				BotID:     botA.ID,
			},
		},
	}
	jStore, err := journal.NewStore(journal.Options{BaseDir: filepath.Join(t.TempDir(), "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	sessSvc, err := sessionsvc.NewService(sessionsvc.Options{
		DB:           bundle.DB(),
		JournalStore: jStore,
	})
	if err != nil {
		t.Fatalf("sessionsvc.NewService: %v", err)
	}
	bh := bridgehandler.NewHandler(
		sessSvc, bundle.Memory, bundle.Items, bundle.Inbox, bundle.Waiters,
	)
	bridgeBase, stopBridge := startHertz(t, func(h *server.Hertz) {
		bridgerouter.RegisterProtected(h, bh, bridgerouter.MiddlewareConfig{RunTokens: verifier})
	})
	defer stopBridge()

	invalidCases := []struct {
		name string
		body map[string]any
	}{
		{"invalid_harness", map[string]any{"name": "bad_bot", "default_harness_id": "invalid_harness_xyz"}},
		{"empty_harness", map[string]any{"name": "bad_bot", "default_harness_id": "   "}},
		{"invalid_effort", map[string]any{"name": "bad_bot", "default_effort": "bogus_effort_xyz"}},
		{"role_too_long", map[string]any{"name": "bad_bot", "role": strings.Repeat("r", 501)}},
		{"avatar_too_long", map[string]any{"name": "bad_bot", "avatar_ref": strings.Repeat("a", 257)}},
		{"soul_too_long", map[string]any{"name": "bad_bot", "initial_soul": strings.Repeat("s", 8001)}},
		{"model_too_long", map[string]any{"name": "bad_bot", "default_model": strings.Repeat("m", 129)}},
	}
	for _, tc := range invalidCases {
		r, b := doReq(t, http.MethodPost, bridgeBase+"/internal/v1/bots/offer", "run-tok-offer", nil, tc.body)
		if r.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(b), "VALIDATION_ERROR") {
			t.Fatalf("case %s = %d, want 422 VALIDATION_ERROR (%s)", tc.name, r.StatusCode, string(b))
		}
	}

	r, b := doReq(t, http.MethodPost, bridgeBase+"/internal/v1/bots/offer", "run-tok-offer", nil, map[string]any{
		"name":                    "valid_claude_bot",
		"default_harness_id":      "claude",
		"default_effort":          "xhigh",
		"default_permission_mode": "inherit",
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("valid offer = %d, want 201 (%s)", r.StatusCode, string(b))
	}
	var got sessionsvc.BotCreateOfferResponse
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal valid offer: %v", err)
	}
	if got.Proposal.DefaultHarnessID != sse.HarnessClaude || got.Proposal.DefaultEffort != "xhigh" || got.Proposal.DefaultPermissionMode != "inherit" {
		t.Fatalf("unexpected valid offer proposal: %+v", got.Proposal)
	}

	r, b = doReq(t, http.MethodPost, bridgeBase+"/internal/v1/bots/offer", "run-tok-offer", nil, map[string]any{
		"name": "bad/slash",
	})
	if r.StatusCode != http.StatusBadRequest || !strings.Contains(string(b), "INVALID_BOT_NAME") {
		t.Fatalf("bad/slash offer = %d, want 400 INVALID_BOT_NAME (%s)", r.StatusCode, string(b))
	}
}

// TestInternalBridgeBotsIntrospectOffersAndSharingE2E exercises all 6 new
// internal bridge endpoints: GET /internal/v1/bots, GET /internal/v1/bots/offers/:offer_id,
// POST /internal/v1/items/:item_id/share, GET /internal/v1/whoami,
// GET /internal/v1/session, and GET /internal/v1/ask, including cross-bot
// isolation, read/write share enforcement, secret redaction, and anti-spoofing.
func TestInternalBridgeBotsIntrospectOffersAndSharingE2E(t *testing.T) {
	middleware.RegisterGoPoolPanicHandler(nil)

	bundle, err := botsvc.OpenSQLiteBundle(context.Background(), botsvc.SQLiteBundleConfig{
		DBPath:  ":memory:",
		HomeDir: filepath.Join(t.TempDir(), "home"),
	})
	if err != nil {
		t.Fatalf("OpenSQLiteBundle: %v", err)
	}
	defer func() { _ = bundle.Close() }()

	projRoot := t.TempDir()
	seedTestProject(t, bundle, "proj_intro", "ello", projRoot)
	now := bundle.DB().NowISO()
	if err := bundle.DB().WriterQuery.Worktree.WithContext(context.Background()).Create(&model.Worktree{
		ID:        "wt_intro_1",
		ProjectID: "proj_intro",
		Path:      projRoot,
		Branch:    "feat/introspect",
		IsPrimary: 1,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed worktree: %v", err)
	}

	botA, err := bundle.Bots.Create(context.Background(), botsvc.CreateBotInput{Name: "intro_alpha", Role: "Lead Engineer"})
	if err != nil {
		t.Fatalf("Create botA: %v", err)
	}
	botB, err := bundle.Bots.Create(context.Background(), botsvc.CreateBotInput{Name: "intro_beta", Role: "Reviewer"})
	if err != nil {
		t.Fatalf("Create botB: %v", err)
	}
	// Attach worktree to botA's home session to verify worktree_path + branch hydration.
	if _, err := bundle.DB().WriterQuery.Session.WithContext(context.Background()).
		Where(bundle.DB().WriterQuery.Session.ID.Eq(*botA.HomeSessionID)).
		UpdateSimple(
			bundle.DB().WriterQuery.Session.ProjectID.Value("proj_intro"),
			bundle.DB().WriterQuery.Session.WorktreeID.Value("wt_intro_1"),
		); err != nil {
		t.Fatalf("attach worktree to home session: %v", err)
	}
	seedTestRun(t, bundle, "run_intro_a", *botA.HomeSessionID, botA.ID)
	seedTestRun(t, bundle, "run_intro_b", *botB.HomeSessionID, botB.ID)

	projID := "proj_intro"
	swarmID := "swm_intro_1"
	dispID := "sdisp_intro_1"
	verifier := mapRunVerifier{
		scopes: map[string]*workitem.InternalCallerScope{
			"run-tok-a": {
				RunID:      "run_intro_a",
				SessionID:  *botA.HomeSessionID,
				BotID:      botA.ID,
				ProjectID:  &projID,
				SwarmID:    &swarmID,
				DispatchID: &dispID,
			},
			"run-tok-b": {
				RunID:     "run_intro_b",
				SessionID: *botB.HomeSessionID,
				BotID:     botB.ID,
			},
		},
	}

	sessBus := sse.NewEventBus(sse.BusOptions{})
	t.Cleanup(sessBus.Close)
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

	bh := bridgehandler.NewHandler(
		sessSvc, bundle.Memory, bundle.Items, bundle.Inbox, bundle.Waiters,
		bridgehandler.WithBots(bundle.Bots),
		bridgehandler.WithSessions(sessSvc),
		bridgehandler.WithWorktreePathResolver(func(_ context.Context, wtID string) (string, error) {
			if wtID == "wt_intro_1" {
				return projRoot, nil
			}
			return "", nil
		}),
		bridgehandler.WithPublicURLProvider(func() string { return "http://127.0.0.1:8765" }),
		bridgehandler.WithBundledSkillPath("/opt/ello/skills/ello/SKILL.md"),
		bridgehandler.WithRedactor(stubRedactor{}),
	)
	bridgeBase, stopBridge := startHertz(t, func(h *server.Hertz) {
		bridgerouter.RegisterProtected(h, bh, bridgerouter.MiddlewareConfig{RunTokens: verifier})
	})
	defer stopBridge()

	// 1. GET /internal/v1/bots returns read-only bot directory without secrets.
	r, b := doReq(t, http.MethodGet, bridgeBase+"/internal/v1/bots?limit=10", "run-tok-a", nil, nil)
	if r.StatusCode != http.StatusOK || !strings.Contains(string(b), "intro_alpha") || !strings.Contains(string(b), "intro_beta") {
		t.Fatalf("GET /internal/v1/bots = %d (%s)", r.StatusCode, string(b))
	}

	// 2. GET /internal/v1/whoami returns bot, session (with worktree_path + branch), run/swarm/dispatch, ello_url, bundled_skill_path.
	r, b = doReq(t, http.MethodGet, bridgeBase+"/internal/v1/whoami", "run-tok-a", nil, nil)
	if r.StatusCode != http.StatusOK ||
		!strings.Contains(string(b), `"name":"intro_alpha"`) ||
		!strings.Contains(string(b), `"branch":"feat/introspect"`) ||
		!strings.Contains(string(b), `"ello_url":"http://127.0.0.1:8765"`) ||
		!strings.Contains(string(b), `"bundled_skill_path":"/opt/ello/skills/ello/SKILL.md"`) ||
		!strings.Contains(string(b), `"swarm_id":"swm_intro_1"`) {
		t.Fatalf("GET /internal/v1/whoami = %d (%s)", r.StatusCode, string(b))
	}

	// 3. Create a pending ask and a resolved ask, then test GET /internal/v1/ask + GET /internal/v1/session.
	r, b = doReq(t, http.MethodPost, bridgeBase+"/internal/v1/ask", "run-tok-a", nil, map[string]any{
		"question":    "Ship sk-super-secret?",
		"options":     []string{"Yes", "No"},
		"recommended": "Yes",
		"wait":        false,
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("POST /internal/v1/ask #1 = %d (%s)", r.StatusCode, string(b))
	}
	var ask1 struct {
		InboxItemID string `json:"inbox_item_id"`
	}
	_ = json.Unmarshal(b, &ask1)

	r, b = doReq(t, http.MethodPost, bridgeBase+"/internal/v1/ask", "run-tok-a", nil, map[string]any{
		"question":    "Keep logs?",
		"options":     []string{"Keep", "Drop"},
		"recommended": "Keep",
		"wait":        false,
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("POST /internal/v1/ask #2 = %d (%s)", r.StatusCode, string(b))
	}
	var ask2 struct {
		InboxItemID string `json:"inbox_item_id"`
	}
	_ = json.Unmarshal(b, &ask2)
	if _, err := bundle.Inbox.Resolve(context.Background(), ask2.InboxItemID, inbox.ResolveInput{
		Decision: map[string]any{"decision": "selected", "selected_option_ids": []string{"opt_1"}},
	}); err != nil {
		t.Fatalf("resolve ask2: %v", err)
	}

	r, b = doReq(t, http.MethodGet, bridgeBase+"/internal/v1/ask?state=pending", "run-tok-a", nil, nil)
	if r.StatusCode != http.StatusOK || !strings.Contains(string(b), ask1.InboxItemID) || strings.Contains(string(b), ask2.InboxItemID) || strings.Contains(string(b), "sk-super-secret") {
		t.Fatalf("GET /internal/v1/ask?state=pending = %d (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodGet, bridgeBase+"/internal/v1/ask?state=all", "run-tok-a", nil, nil)
	if r.StatusCode != http.StatusOK || !strings.Contains(string(b), ask1.InboxItemID) || !strings.Contains(string(b), ask2.InboxItemID) || !strings.Contains(string(b), `"choice":"Keep"`) {
		t.Fatalf("GET /internal/v1/ask?state=all = %d (%s)", r.StatusCode, string(b))
	}

	// 4. Create a work item, verify GET /internal/v1/session counts, then share read -> verify read ok / write 403 -> share write -> verify write 200.
	r, b = doReq(t, http.MethodPost, bridgeBase+"/internal/v1/items", "run-tok-a", nil, map[string]any{
		"title": "Introspect item",
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("POST /internal/v1/items = %d (%s)", r.StatusCode, string(b))
	}
	var itemA workitem.View
	_ = json.Unmarshal(b, &itemA)

	r, b = doReq(t, http.MethodGet, bridgeBase+"/internal/v1/session", "run-tok-a", nil, nil)
	if r.StatusCode != http.StatusOK ||
		!strings.Contains(string(b), `"pending_ask_count":1`) ||
		!strings.Contains(string(b), `"work_item_count":3`) ||
		!strings.Contains(string(b), `"branch":"feat/introspect"`) {
		t.Fatalf("GET /internal/v1/session = %d (%s)", r.StatusCode, string(b))
	}

	r, b = doReq(t, http.MethodPost, bridgeBase+"/internal/v1/items/"+itemA.ID+"/share", "run-tok-a", nil, map[string]any{
		"with":   "intro_beta",
		"access": "read",
	})
	if r.StatusCode != http.StatusOK || !strings.Contains(string(b), `"access_level":"read"`) {
		t.Fatalf("POST /internal/v1/items/:id/share (read) = %d (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodGet, bridgeBase+"/internal/v1/items/"+itemA.ID, "run-tok-b", nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("Bot B read after share = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodPatch, bridgeBase+"/internal/v1/items/"+itemA.ID, "run-tok-b", nil, map[string]any{
		"expected_revision": itemA.Revision + 1,
		"title":             "Denied write",
	})
	if r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), "WORK_ITEM_SCOPE_FORBIDDEN") {
		t.Fatalf("Bot B write on read share = %d, want 403 (%s)", r.StatusCode, string(b))
	}
	// Orphan needs_you via PATCH returns 422 VALIDATION_ERROR.
	r, b = doReq(t, http.MethodPatch, bridgeBase+"/internal/v1/items/"+itemA.ID, "run-tok-a", nil, map[string]any{
		"expected_revision": itemA.Revision + 1,
		"status":            "needs_you",
	})
	if r.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(b), "VALIDATION_ERROR") {
		t.Fatalf("orphan PATCH needs_you = %d, want 422 VALIDATION_ERROR (%s)", r.StatusCode, string(b))
	}

	// 5. POST /internal/v1/bots/offer -> GET /internal/v1/bots/offers/:offer_id (pending -> created; Bot B gets 404).
	r, b = doReq(t, http.MethodPost, bridgeBase+"/internal/v1/bots/offer", "run-tok-a", nil, map[string]any{
		"name": "offered_helper",
		"role": "Helper",
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("POST /internal/v1/bots/offer = %d (%s)", r.StatusCode, string(b))
	}
	var offerResp sessionsvc.BotCreateOfferResponse
	_ = json.Unmarshal(b, &offerResp)

	r, b = doReq(t, http.MethodGet, bridgeBase+"/internal/v1/bots/offers/"+offerResp.OfferID, "run-tok-a", nil, nil)
	if r.StatusCode != http.StatusOK || !strings.Contains(string(b), `"status":"pending"`) || !strings.Contains(string(b), `"name":"offered_helper"`) {
		t.Fatalf("GET /internal/v1/bots/offers/:id (pending) = %d (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodGet, bridgeBase+"/internal/v1/bots/offers/"+offerResp.OfferID, "run-tok-b", nil, nil)
	if r.StatusCode != http.StatusNotFound {
		t.Fatalf("unrelated Bot B GET offer = %d, want 404 (%s)", r.StatusCode, string(b))
	}

	createdBotID := botB.ID
	createdBotName := "offered_helper"
	if _, err := sessSvc.ResolveBotOffer(context.Background(), *botA.HomeSessionID, offerResp.OfferID, sessionsvc.ResolveBotOfferRequest{
		Status:         sessionsvc.BotOfferCreated,
		CreatedBotID:   &createdBotID,
		CreatedBotName: &createdBotName,
	}); err != nil {
		t.Fatalf("ResolveBotOffer: %v", err)
	}
	r, b = doReq(t, http.MethodGet, bridgeBase+"/internal/v1/bots/offers/"+offerResp.OfferID, "run-tok-a", nil, nil)
	if r.StatusCode != http.StatusOK || !strings.Contains(string(b), `"status":"created"`) || !strings.Contains(string(b), createdBotID) || !strings.Contains(string(b), `"resolved_at"`) {
		t.Fatalf("GET /internal/v1/bots/offers/:id (created) = %d (%s)", r.StatusCode, string(b))
	}

	// 6. Anti-spoofing on all 6 new routes.
	for _, route := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/internal/v1/bots", nil},
		{http.MethodGet, "/internal/v1/bots/offers/" + offerResp.OfferID, nil},
		{http.MethodPost, "/internal/v1/items/" + itemA.ID + "/share", map[string]any{"with": "intro_beta"}},
		{http.MethodGet, "/internal/v1/whoami", nil},
		{http.MethodGet, "/internal/v1/session", nil},
		{http.MethodGet, "/internal/v1/ask", nil},
	} {
		r, b = doReq(t, route.method, bridgeBase+route.path, "run-tok-a", map[string]string{"X-Ello-Bot-Id": botB.ID}, route.body)
		if r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), "SWARM_SCOPE_FORBIDDEN") {
			t.Fatalf("forged X-Ello-Bot-Id on %s %s = %d, want 403 (%s)", route.method, route.path, r.StatusCode, string(b))
		}
	}
}
