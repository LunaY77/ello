package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	bothandler "github.com/LunaY77/ello/server/biz/handler/bot"
	sessionhandler "github.com/LunaY77/ello/server/biz/handler/session"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	botrouter "github.com/LunaY77/ello/server/biz/router/bot"
	sessionrouter "github.com/LunaY77/ello/server/biz/router/session"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/biz/service/session/visuals"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type controllableRunnerPort struct {
	mu           sync.Mutex
	autoComplete bool
	startedCh    chan *controllableRunHandle
}

func newControllableRunnerPort() *controllableRunnerPort {
	return &controllableRunnerPort{
		autoComplete: true,
		startedCh:    make(chan *controllableRunHandle, 16),
	}
}

func (r *controllableRunnerPort) setAutoComplete(v bool) {
	r.mu.Lock()
	r.autoComplete = v
	r.mu.Unlock()
}

func (r *controllableRunnerPort) Capabilities(sse.HarnessID) scheduler.RunnerCapabilities {
	return scheduler.RunnerCapabilities{LiveSteer: true, NativeForkAtHead: true, NativeCompact: true}
}

func (r *controllableRunnerPort) StartRun(_ context.Context, req scheduler.RunExecRequest) (scheduler.RunHandle, error) {
	r.mu.Lock()
	auto := r.autoComplete
	r.mu.Unlock()
	h := &controllableRunHandle{
		runID:     req.RunID,
		releaseCh: make(chan scheduler.RunOutcome, 1),
		steerCh:   make(chan scheduler.RunInputItem, 8),
		cancelCh:  make(chan struct{}),
	}
	if auto {
		h.releaseCh <- scheduler.RunOutcome{
			Status:        scheduler.RunStatusCompleted,
			AssistantText: "hello from fake runner",
			Usage:         &scheduler.RunUsage{InputTokens: 10, OutputTokens: 5},
		}
	}
	r.startedCh <- h
	return h, nil
}

type controllableRunHandle struct {
	runID     string
	releaseCh chan scheduler.RunOutcome
	steerCh   chan scheduler.RunInputItem
	cancelCh  chan struct{}
	once      sync.Once
}

func (f *controllableRunHandle) RunID() string { return f.runID }
func (f *controllableRunHandle) PID() int      { return 0 }
func (f *controllableRunHandle) Steer(_ context.Context, item scheduler.RunInputItem) (bool, error) {
	f.steerCh <- item
	return true, nil
}

func (f *controllableRunHandle) Cancel(context.Context) error {
	f.once.Do(func() { close(f.cancelCh) })
	return nil
}

func (f *controllableRunHandle) ForceKill(context.Context) error {
	f.once.Do(func() { close(f.cancelCh) })
	return nil
}

func (f *controllableRunHandle) Wait(ctx context.Context) (scheduler.RunOutcome, error) {
	select {
	case out := <-f.releaseCh:
		return out, nil
	case <-f.cancelCh:
		return scheduler.RunOutcome{Status: scheduler.RunStatusCancelled}, nil
	case <-ctx.Done():
		return scheduler.RunOutcome{Status: scheduler.RunStatusCancelled}, ctx.Err()
	}
}

func setupSessionHandlerEnv(t *testing.T) (*server.Hertz, *sessionsvc.Service, *controllableRunnerPort, string, string, string) {
	h, svc, _, runner, b1, b2, tmp := setupSessionHandlerEnvWithDB(t)
	return h, svc, runner, b1, b2, tmp
}

func setupSessionHandlerEnvWithDB(t *testing.T) (*server.Hertz, *sessionsvc.Service, *dal.DBPair, *controllableRunnerPort, string, string, string) {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	db, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "sess.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	b1, b2 := "bot_s1", "bot_s2"
	for _, b := range []*model.Bot{
		{ID: b1, Name: "alpha", NameKey: "alpha", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: b2, Name: "beta", NameKey: "beta", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterDB.Create(b).Error; err != nil {
			t.Fatalf("seed bot %s: %v", b.ID, err)
		}
	}

	js, err := journal.NewStore(journal.Options{BaseDir: filepath.Join(tmp, "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	bus := sse.NewEventBus(sse.BusOptions{HeartbeatInterval: 20 * time.Millisecond})
	t.Cleanup(bus.Close)
	runner := newControllableRunnerPort()
	svc, err := sessionsvc.NewService(sessionsvc.Options{
		DB:           db,
		JournalStore: js,
		Runner:       runner,
		Bus:          bus,
		ElloHome:     tmp,
	})
	if err != nil {
		t.Fatalf("session.NewService: %v", err)
	}

	sh := sessionhandler.NewHandler(svc)
	h := server.New(server.WithCustomBinder(pack.NewStrictBinder()))
	sessionrouter.Register(h, sh)
	return h, svc, db, runner, b1, b2, tmp
}

func performSess(h *server.Hertz, method, path string, body any) *ut.ResponseRecorder {
	var bodyOpt *ut.Body
	if body != nil {
		raw, _ := json.Marshal(body)
		bodyOpt = &ut.Body{Body: bytes.NewReader(raw), Len: len(raw)}
	}
	return ut.PerformRequest(h.Engine, method, path, bodyOpt, ut.Header{Key: "Content-Type", Value: "application/json"})
}

// TestAll27SessionAndUsageRoutesEndToEnd exercises all 27 session and usage
// HTTP endpoints, including queue edit/promote/delete, stop/resume, and visual
// security headers (PNG allowed, SVG rejected with 415).
func TestAll27SessionAndUsageRoutesEndToEnd(t *testing.T) {
	h, svc, runner, bot1, bot2, elloHome := setupSessionHandlerEnv(t)
	ctx := context.Background()

	// Create, List, Get, and Patch session.
	rec := performSess(h, http.MethodPost, "/v1/sessions", map[string]any{
		"bot_id": bot1, "title": "Main Chat",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/sessions = %d %s", rec.Code, rec.Body.String())
	}
	var created sessionsvc.Response
	_ = json.Unmarshal(rec.Body.Bytes(), &created)

	if rec = performSess(h, http.MethodGet, "/v1/sessions?bot_id="+bot1, nil); rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/sessions = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performSess(h, http.MethodGet, "/v1/sessions/"+created.ID, nil); rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/sessions/{sid} = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performSess(h, http.MethodPatch, "/v1/sessions/"+created.ID, map[string]any{
		"expected_revision": created.Revision,
		"title":             "Renamed Chat",
		"pinned":            true,
	}); rec.Code != http.StatusOK {
		t.Fatalf("PATCH /v1/sessions/{sid} = %d %s", rec.Code, rec.Body.String())
	}

	// SendMessage, Queue (list, patch, promote, delete), Stop, and Resume.
	runner.setAutoComplete(false)
	rec = performSess(h, http.MethodPost, "/v1/sessions/"+created.ID+"/messages", map[string]any{
		"segments": []map[string]any{{"type": "text", "text": "hello world"}},
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST messages = %d %s", rec.Code, rec.Body.String())
	}
	activeHandle := <-runner.startedCh

	// Enqueue two follow-up items while run #1 is active.
	rec = performSess(h, http.MethodPost, "/v1/sessions/"+created.ID+"/messages", map[string]any{
		"segments":      []map[string]any{{"type": "text", "text": "queued task one"}},
		"delivery_mode": "queue",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST queued message #1 = %d %s", rec.Code, rec.Body.String())
	}
	var qMsg1 sessionsvc.MessageIngressResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &qMsg1); err != nil || qMsg1.QueueItemID == nil {
		t.Fatalf("expected queue_item_id for qMsg1, got %s (err=%v)", rec.Body.String(), err)
	}

	rec = performSess(h, http.MethodPost, "/v1/sessions/"+created.ID+"/messages", map[string]any{
		"segments":      []map[string]any{{"type": "text", "text": "queued task two"}},
		"delivery_mode": "queue",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST queued message #2 = %d %s", rec.Code, rec.Body.String())
	}
	var qMsg2 sessionsvc.MessageIngressResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &qMsg2); err != nil || qMsg2.QueueItemID == nil {
		t.Fatalf("expected queue_item_id for qMsg2, got %s (err=%v)", rec.Body.String(), err)
	}

	// GET /v1/sessions/{sid}/queue
	rec = performSess(h, http.MethodGet, "/v1/sessions/"+created.ID+"/queue", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET queue = %d %s", rec.Code, rec.Body.String())
	}
	var qList sessionsvc.QueueListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &qList); err != nil || len(qList.Items) != 2 {
		t.Fatalf("expected 2 queued items, got %s (err=%v)", rec.Body.String(), err)
	}

	// PATCH /v1/sessions/{sid}/queue/{qid}
	rec = performSess(h, http.MethodPatch, "/v1/sessions/"+created.ID+"/queue/"+*qMsg2.QueueItemID, map[string]any{
		"segments": []map[string]any{{"type": "text", "text": "urgent edited task"}},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH queue/{qid} = %d %s", rec.Code, rec.Body.String())
	}
	var patchedQ scheduler.QueueItemResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &patchedQ); err != nil || patchedQ.ID != *qMsg2.QueueItemID || patchedQ.Text != "urgent edited task" {
		t.Fatalf("unexpected patched queue item: %s (err=%v)", rec.Body.String(), err)
	}

	// POST /v1/sessions/{sid}/queue/{qid}/promote
	rec = performSess(h, http.MethodPost, "/v1/sessions/"+created.ID+"/queue/"+*qMsg2.QueueItemID+"/promote", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST queue/{qid}/promote = %d %s", rec.Code, rec.Body.String())
	}
	var promotedQ scheduler.QueueItemResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &promotedQ); err != nil || promotedQ.ID != *qMsg2.QueueItemID || promotedQ.Status != scheduler.QueueStatusInjected {
		t.Fatalf("unexpected promoted queue item: %s (err=%v)", rec.Body.String(), err)
	}
	steered := <-activeHandle.steerCh
	if steered.Text != "urgent edited task" {
		t.Fatalf("expected promoted item steered into active run, got %q", steered.Text)
	}

	// DELETE /v1/sessions/{sid}/queue/{qid}
	rec = performSess(h, http.MethodDelete, "/v1/sessions/"+created.ID+"/queue/"+*qMsg1.QueueItemID, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE queue/{qid} = %d %s", rec.Code, rec.Body.String())
	}
	rec = performSess(h, http.MethodGet, "/v1/sessions/"+created.ID+"/queue", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET queue after delete = %d %s", rec.Code, rec.Body.String())
	}
	var afterDelQ sessionsvc.QueueListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &afterDelQ); err != nil || len(afterDelQ.Items) != 0 {
		t.Fatalf("expected empty pending queue after promote+delete, got %s (err=%v)", rec.Body.String(), err)
	}

	// POST /v1/sessions/{sid}/stop cancels active run cleanly.
	rec = performSess(h, http.MethodPost, "/v1/sessions/"+created.ID+"/stop", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST stop = %d %s", rec.Code, rec.Body.String())
	}
	var stopResp sessionsvc.StopSessionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &stopResp); err != nil || !stopResp.Stopped {
		t.Fatalf("expected stopped=true, got %s (err=%v)", rec.Body.String(), err)
	}
	if err := svc.Scheduler().WaitActiveRun(ctx, created.ID); err != nil {
		t.Fatalf("WaitActiveRun after stop: %v", err)
	}

	// POST /v1/sessions/{sid}/resume starts a fresh resumed run with fallback_model.
	runner.setAutoComplete(true)
	rec = performSess(h, http.MethodPost, "/v1/sessions/"+created.ID+"/resume", map[string]any{
		"fallback_model":         "claude-opus-4-6",
		"allow_in_place_handoff": true,
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST resume = %d %s", rec.Code, rec.Body.String())
	}
	var resumeResp sessionsvc.ResumeSessionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resumeResp); err != nil || resumeResp.RunID == "" || resumeResp.SessionID != created.ID || resumeResp.ModelOverride == nil || *resumeResp.ModelOverride != "claude-opus-4-6" {
		t.Fatalf("unexpected resume response: %s (err=%v)", rec.Body.String(), err)
	}
	<-runner.startedCh
	if err := svc.Scheduler().WaitActiveRun(ctx, created.ID); err != nil {
		t.Fatalf("WaitActiveRun after resume: %v", err)
	}

	// ListRecords
	rec = performSess(h, http.MethodGet, "/v1/sessions/"+created.ID+"/records", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET records = %d %s", rec.Code, rec.Body.String())
	}
	var recs sessionsvc.RecordsResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &recs)
	if len(recs.Items) == 0 {
		t.Fatal("expected at least 1 record after message")
	}

	// Cancel + Compact
	if rec = performSess(h, http.MethodPost, "/v1/sessions/"+created.ID+"/cancel", nil); rec.Code != http.StatusOK {
		t.Fatalf("POST cancel = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performSess(h, http.MethodPost, "/v1/sessions/"+created.ID+"/compact", map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("POST compact = %d %s", rec.Code, rec.Body.String())
	}

	// Rewind + Restore
	rec = performSess(h, http.MethodPost, "/v1/sessions/"+created.ID+"/rewind", map[string]any{
		"before_node_id": recs.Items[0].NodeID,
		"revert_files":   false,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST rewind = %d %s", rec.Code, rec.Body.String())
	}
	var rw sessionsvc.RewindResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &rw)
	if rec = performSess(h, http.MethodPost, "/v1/sessions/"+created.ID+"/restore", map[string]any{
		"rewind_id": rw.RewindID,
	}); rec.Code != http.StatusOK {
		t.Fatalf("POST restore = %d %s", rec.Code, rec.Body.String())
	}

	// Fork (btw) + Branches + MergeSideChat + Promote
	rec = performSess(h, http.MethodPost, "/v1/sessions/"+created.ID+"/fork", map[string]any{
		"mode": "btw", "title": "Side Q",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST fork = %d %s", rec.Code, rec.Body.String())
	}
	var forked sessionsvc.ForkResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &forked)
	if rec = performSess(h, http.MethodGet, "/v1/sessions/"+created.ID+"/branches", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET branches = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performSess(h, http.MethodPost, "/v1/sessions/"+created.ID+"/side-chats/"+forked.Session.ID+"/merge", map[string]any{
		"mode": "summary", "conclusion": "Done",
	}); rec.Code != http.StatusOK {
		t.Fatalf("POST side-chat merge = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performSess(h, http.MethodPost, "/v1/sessions/"+forked.Session.ID+"/promote", map[string]any{
		"title": "Promoted",
	}); rec.Code != http.StatusOK {
		t.Fatalf("POST promote = %d %s", rec.Code, rec.Body.String())
	}

	// Bot offer create + resolve
	offer, err := svc.CreateBotOffer(ctx, created.ID, bot1, nil, sessionsvc.BotCreateOfferRequest{
		Name: "helper-bot", Role: "helper", InitialSoul: "help",
	})
	if err != nil {
		t.Fatalf("CreateBotOffer: %v", err)
	}
	if rec = performSess(h, http.MethodPost, "/v1/sessions/"+created.ID+"/bot-offers/"+offer.OfferID, map[string]any{
		"status": "dismissed",
	}); rec.Code != http.StatusOK {
		t.Fatalf("POST bot-offers resolve = %d %s", rec.Code, rec.Body.String())
	}

	// Handover
	if rec = performSess(h, http.MethodPost, "/v1/sessions/"+created.ID+"/handover", map[string]any{
		"target_bot_id":  bot2,
		"auto_start_run": false,
	}); rec.Code != http.StatusOK {
		t.Fatalf("POST handover = %d %s", rec.Code, rec.Body.String())
	}

	// Visual HTML + Image (PNG allowed, SVG forbidden 415).
	vs := visuals.NewVisualScratchService(elloHome)
	scratchDir, err := vs.EnsureScratchDir(created.ID)
	if err != nil {
		t.Fatalf("EnsureScratchDir: %v", err)
	}
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 13}
	if err := os.WriteFile(filepath.Join(scratchDir, "chart.png"), pngBytes, 0o600); err != nil {
		t.Fatalf("write chart.png: %v", err)
	}
	if err := os.WriteFile(filepath.Join(scratchDir, "xss.svg"), []byte(`<svg onload="alert(1)"></svg>`), 0o600); err != nil {
		t.Fatalf("write xss.svg: %v", err)
	}
	if err := os.WriteFile(filepath.Join(scratchDir, "card.html"), []byte(`<html><body><img src="chart.png"></body></html>`), 0o600); err != nil {
		t.Fatalf("write card.html: %v", err)
	}

	rec = performSess(h, http.MethodGet, "/v1/sessions/"+created.ID+"/visuals/card.html", nil)
	if rec.Code != http.StatusOK || rec.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("GET visuals/card.html = %d headers=%v body=%s", rec.Code, rec.Header(), rec.Body.String())
	}
	rec = performSess(h, http.MethodGet, "/v1/sessions/"+created.ID+"/visuals/image?path=chart.png", nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("GET visuals/image png = %d ct=%q body=%s", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
	rec = performSess(h, http.MethodGet, "/v1/sessions/"+created.ID+"/visuals/image?path=xss.svg", nil)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("GET visuals/image svg = %d, want 415 (%s)", rec.Code, rec.Body.String())
	}

	// GET /v1/usage
	if rec = performSess(h, http.MethodGet, "/v1/usage?window=7d", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/usage = %d %s", rec.Code, rec.Body.String())
	}

	// Delete session
	if rec = performSess(h, http.MethodDelete, "/v1/sessions/"+forked.Session.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /v1/sessions/{sid} = %d %s", rec.Code, rec.Body.String())
	}
}

type staticAgentRunVerifier struct {
	token string
	scope *workitem.InternalCallerScope
}

func (v staticAgentRunVerifier) VerifyBearerToken(_ context.Context, rawToken, _ string) (*middleware.Principal, error) {
	if rawToken == v.token && v.scope != nil {
		return &middleware.Principal{
			Kind:   string(middleware.RoleAgentRun),
			Role:   middleware.RoleAgentRun,
			Scopes: middleware.DefaultAgentRunScopes(),
			AgentScope: &middleware.AgentScope{
				RunID:      v.scope.RunID,
				SessionID:  v.scope.SessionID,
				BotID:      v.scope.BotID,
				ProjectID:  v.scope.ProjectID,
				WorktreeID: v.scope.WorktreeID,
				SwarmID:    v.scope.SwarmID,
				DispatchID: v.scope.DispatchID,
			},
		}, nil
	}
	return nil, errno.AuthUnauthenticated
}

func (staticAgentRunVerifier) VerifyStreamTicket(_ context.Context, _, _ string) (*middleware.Principal, error) {
	return nil, errno.AuthUnauthenticated
}

func TestUnifiedV1BotOfferEndToEndJournalSSEAndResolve(t *testing.T) {
	ctx := context.Background()
	h, svc, db, _, bot1, _, _ := setupSessionHandlerEnvWithDB(t)

	rec := performSess(h, http.MethodPost, "/v1/sessions", map[string]any{
		"bot_id":     bot1,
		"harness_id": "agy",
		"title":      "Bot Offer E2E",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/sessions = %d %s", rec.Code, rec.Body.String())
	}
	var created sessionsvc.Response
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal session: %v", err)
	}
	if err := db.WriterQuery.Run.WithContext(ctx).Create(&model.Run{
		ID: "run_offer_e2e", SessionID: created.ID, BotID: bot1, HarnessID: "agy",
		Status: "running", TriggerKind: "user", CreatedAt: db.NowISO(),
	}); err != nil {
		t.Fatalf("seed run_offer_e2e: %v", err)
	}

	// Mount unified /v1/bots/offer protected by RoleAgentRun loopback auth backed by session.Service.
	botH := bothandler.NewHandler(nil, nil, nil, nil, nil, nil, bothandler.WithBotOfferLifecycle(svc))
	apiServer := server.New(server.WithCustomBinder(pack.NewStrictBinder()))
	apiServer.Use(func(reqCtx context.Context, c *app.RequestContext) {
		c.SetConn(testLoopbackConn{})
		c.Next(reqCtx)
	})
	botrouter.RegisterProtected(apiServer, botH, middleware.RouteMiddlewareConfig{
		Verifier: staticAgentRunVerifier{
			token: "ert_offer_e2e_tok",
			scope: &workitem.InternalCallerScope{
				RunID:     "run_offer_e2e",
				SessionID: created.ID,
				BotID:     bot1,
			},
		},
	})

	sub, err := svc.Bus().Subscribe(created.ID, "")
	if err != nil {
		t.Fatalf("Bus.Subscribe: %v", err)
	}
	defer sub.Close()

	offerBody, _ := json.Marshal(map[string]any{
		"name":               "research-helper",
		"role":               "Research specialist",
		"default_harness_id": "agy",
		"default_effort":     "low",
	})
	offerRec := ut.PerformRequest(
		apiServer.Engine,
		http.MethodPost,
		"/v1/bots/offer",
		&ut.Body{Body: bytes.NewReader(offerBody), Len: len(offerBody)},
		ut.Header{Key: "Content-Type", Value: "application/json"},
		ut.Header{Key: "Authorization", Value: "Bearer ert_offer_e2e_tok"},
	)
	if offerRec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/bots/offer = %d %s", offerRec.Code, offerRec.Body.String())
	}
	var offerResp sessionsvc.BotCreateOfferResponse
	if err := json.Unmarshal(offerRec.Body.Bytes(), &offerResp); err != nil {
		t.Fatalf("unmarshal offerResp: %v", err)
	}
	if offerResp.OfferID == "" || offerResp.NodeID == "" || offerResp.Seq <= 0 || offerResp.Status != sessionsvc.BotOfferPending {
		t.Fatalf("unexpected offerResp: %+v", offerResp)
	}

	// 1. Verify Session SSE emitted system.notice for bot.create_offer.
	sseCtx, sseCancel := context.WithTimeout(ctx, 2*time.Second)
	defer sseCancel()
	item, ok := sub.Next(sseCtx)
	if !ok || item.Event == nil || item.Event.Event != sse.EventSystemNotice || !strings.Contains(string(item.Event.Payload), offerResp.OfferID) {
		t.Fatalf("expected system.notice SSE event containing %s, got ok=%v item=%+v", offerResp.OfferID, ok, item)
	}

	// 2. Verify GET /v1/sessions/{sid}/records returns the persisted bot.create_offer node from .v4.jsonl.
	rec = performSess(h, http.MethodGet, "/v1/sessions/"+created.ID+"/records?limit=50", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/sessions/{sid}/records = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"bot.create_offer"`) || !strings.Contains(rec.Body.String(), offerResp.OfferID) {
		t.Fatalf("expected bot.create_offer in GET records response, got %s", rec.Body.String())
	}

	// 3. Verify POST /v1/sessions/{sid}/bot-offers/{offer_id} persists bot.create_offer.resolved and broadcasts SSE.
	rec = performSess(h, http.MethodPost, "/v1/sessions/"+created.ID+"/bot-offers/"+offerResp.OfferID, map[string]any{
		"status":           "created",
		"created_bot_id":   "bot_new_123",
		"created_bot_name": "research-helper",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/sessions/{sid}/bot-offers/{offer_id} = %d %s", rec.Code, rec.Body.String())
	}
	resCtx, resCancel := context.WithTimeout(ctx, 2*time.Second)
	defer resCancel()
	resItem, ok := sub.Next(resCtx)
	if !ok || resItem.Event == nil || resItem.Event.Event != sse.EventSystemNotice || !strings.Contains(string(resItem.Event.Payload), "bot.create_offer.resolved") {
		t.Fatalf("expected bot.create_offer.resolved SSE event, got ok=%v item=%+v", ok, resItem)
	}

	rec = performSess(h, http.MethodGet, "/v1/sessions/"+created.ID+"/records?limit=50", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"bot.create_offer.resolved"`) || !strings.Contains(rec.Body.String(), "bot_new_123") {
		t.Fatalf("expected bot.create_offer.resolved persisted in GET records, got %d %s", rec.Code, rec.Body.String())
	}
}
