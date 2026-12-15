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

	bridgehandler "github.com/LunaY77/ello/server/biz/handler/agentbridge"
	bothandler "github.com/LunaY77/ello/server/biz/handler/bot"
	"github.com/LunaY77/ello/server/biz/mw"
	bridgerouter "github.com/LunaY77/ello/server/biz/router/agentbridge"
	botrouter "github.com/LunaY77/ello/server/biz/router/bot"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type mapRunVerifier struct {
	scopes map[string]*botsvc.InternalCallerScope
}

func (v mapRunVerifier) VerifyRunToken(_ context.Context, rawToken string) (*botsvc.InternalCallerScope, error) {
	if s, ok := v.scopes[rawToken]; ok {
		return s, nil
	}
	return nil, errno.Unauthorized
}

type staticAdminVerifier struct {
	token string
}

func (v staticAdminVerifier) VerifyBearerToken(_ context.Context, rawToken, _ string) (*mw.Principal, error) {
	if rawToken != v.token {
		return nil, errno.Unauthorized
	}
	return &mw.Principal{DeviceID: "local_admin", Role: mw.RoleLocalAdmin, Scopes: []string{"*"}}, nil
}

func (v staticAdminVerifier) VerifyStreamTicket(_ context.Context, _, _ string) (*mw.Principal, error) {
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

func (s *countingSlotReleaser) ReleaseSlot(_ context.Context, _ botsvc.InternalCallerScope, _ string) error {
	s.released.Add(1)
	return nil
}

func (s *countingSlotReleaser) ReacquireSlot(_ context.Context, _ botsvc.InternalCallerScope, _ string) error {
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
		server.WithExitWaitTime(500*time.Millisecond),
	)
	h.Use(mw.Recovery(), mw.RequestID())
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
// internal Agent Bridge routes (INTERNAL-001, INTERNAL-002, INTERNAL-008..013,
// INTERNAL-018..020) on an isolated Hertz server backed by real :memory: SQLite,
// verifying single-run auth (401), anti-spoofing headers (403), cross-bot item
// scope isolation (403 WORK_ITEM_SCOPE_FORBIDDEN), fail-closed memory scopes,
// inline Ask --wait wakeup via public Inbox resolve, and zero silent Bot creation.
func TestInternalAgentBridgeAll11RoutesAndScopeIsolationE2E(t *testing.T) {
	mw.RegisterGoPoolPanicHandler(nil)

	bundle, err := botsvc.OpenSQLiteBundle(context.Background(), botsvc.SQLiteBundleConfig{
		DBPath:  ":memory:",
		HomeDir: filepath.Join(t.TempDir(), "home"),
	})
	if err != nil {
		t.Fatalf("OpenSQLiteBundle: %v", err)
	}
	defer func() { _ = bundle.Close() }()

	if err := bundle.SeedProject(context.Background(), "proj_bridge", "ello", t.TempDir()); err != nil {
		t.Fatalf("SeedProject: %v", err)
	}
	botA, err := bundle.Bots.Create(context.Background(), botsvc.CreateBotInput{Name: "bridge_alpha", Role: "Alpha"})
	if err != nil {
		t.Fatalf("Create botA: %v", err)
	}
	botB, err := bundle.Bots.Create(context.Background(), botsvc.CreateBotInput{Name: "bridge_beta", Role: "Beta"})
	if err != nil {
		t.Fatalf("Create botB: %v", err)
	}
	if err := bundle.SeedRun(context.Background(), "run_a", *botA.HomeSessionID, botA.ID); err != nil {
		t.Fatalf("SeedRun run_a: %v", err)
	}
	if err := bundle.SeedRun(context.Background(), "run_b", *botB.HomeSessionID, botB.ID); err != nil {
		t.Fatalf("SeedRun run_b: %v", err)
	}

	projID := "proj_bridge"
	slots := &countingSlotReleaser{}
	verifier := mapRunVerifier{
		scopes: map[string]*botsvc.InternalCallerScope{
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

	bridgehandler.ConfigureDefault(bridgehandler.NewHandler(
		bundle.Bots, bundle.Memory, bundle.Items, bundle.Inbox, bundle.Waiters,
		bridgehandler.WithRedactor(stubRedactor{}),
		bridgehandler.WithSlotReleaser(slots),
	))
	bridgerouter.ConfigureMiddleware(bridgerouter.MiddlewareConfig{
		RunTokens:   verifier,
		Idempotency: mw.NewMemoryIdempotencyStore(),
	})
	bothandler.ConfigureDefault(bothandler.NewHandler(
		bundle.Bots, bundle.Folders, bundle.Memory, bundle.Items, bundle.Inbox, bundle.Waiters,
	))
	botrouter.ConfigureMiddleware(botrouter.MiddlewareConfig{
		Verifier:    staticAdminVerifier{token: "admin-tok"},
		Idempotency: mw.NewMemoryIdempotencyStore(),
	})

	bridgeBase, stopBridge := startHertz(t, bridgerouter.Register)
	defer func() {
		stopBridge()
		bridgehandler.ConfigureDefault(nil)
		bridgerouter.ConfigureMiddleware(bridgerouter.MiddlewareConfig{})
	}()
	pubBase, stopPub := startHertz(t, botrouter.Register)
	defer func() {
		stopPub()
		bothandler.ConfigureDefault(nil)
		botrouter.ConfigureMiddleware(botrouter.MiddlewareConfig{})
	}()

	// 1. Missing/invalid run token -> 401 INVALID_RUN_TOKEN.
	r, b := doReq(t, http.MethodPost, bridgeBase+"/internal/v1/memory/search", "", nil, map[string]any{"query": "x"})
	if r.StatusCode != http.StatusUnauthorized || !strings.Contains(string(b), "INVALID_RUN_TOKEN") {
		t.Fatalf("missing run token = %d, want 401 INVALID_RUN_TOKEN (%s)", r.StatusCode, string(b))
	}

	// 2. INTERNAL-018..020: Memory write / read / search (bot + project + fail-closed personal/missing project).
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

	// 3. INTERNAL-002: POST /internal/v1/bots/offer (anti-spoofing 403 + 201 pending offer without creating Bot).
	r, b = doReq(t, http.MethodPost, bridgeBase+"/internal/v1/bots/offer", "run-tok-a", map[string]string{
		"X-Ello-Bot-Id": botB.ID,
	}, map[string]any{"name": "qa_bot", "role": "QA"})
	if r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), "SWARM_SCOPE_FORBIDDEN") {
		t.Fatalf("forged X-Ello-Bot-Id = %d, want 403 SWARM_SCOPE_FORBIDDEN (%s)", r.StatusCode, string(b))
	}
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
	var offerResp botsvc.CreateOfferResult
	if err := json.Unmarshal(b, &offerResp); err != nil {
		t.Fatalf("unmarshal offerResp: %v", err)
	}
	if offerResp.Status != "pending" || len(offerResp.Proposal.ProjectIDs) != 1 || offerResp.Proposal.ProjectIDs[0] != "proj_bridge" {
		t.Fatalf("unexpected offerResp: %+v", offerResp)
	}
	// Confirm qa_bot was NOT silently created in DB.
	if _, err := bundle.Bots.GetByName(context.Background(), "qa_bot"); err == nil {
		t.Fatal("CreateBotOffer must never silently create a Bot row")
	}

	// 4. INTERNAL-001: POST /internal/v1/ask (wait=false and wait=true with inline resolve wakeup).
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
			var page botsvc.InboxPage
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

	// 5. INTERNAL-008..013: Scoped WorkItems CRUD + Comments + Links + 403 cross-bot isolation.
	r, b = doReq(t, http.MethodPost, bridgeBase+"/internal/v1/items", "run-tok-a", nil, map[string]any{
		"title": "Alpha private work item",
		"owner": "bridge_alpha",
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("POST /internal/v1/items = %d, want 201 (%s)", r.StatusCode, string(b))
	}
	var itemA botsvc.WorkItemView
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
