package parity_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	sessionhandler "github.com/LunaY77/ello/server/biz/handler/session"
	sessionrouter "github.com/LunaY77/ello/server/biz/router/session"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
)

type noopRunnerPort struct{}

func (noopRunnerPort) Capabilities(sessionsvc.HarnessID) sessionsvc.RunnerCapabilities {
	return sessionsvc.RunnerCapabilities{LiveSteer: true, NativeForkAtHead: true, NativeCompact: true}
}

func (noopRunnerPort) StartRun(_ context.Context, req sessionsvc.RunExecRequest) (sessionsvc.RunHandle, error) {
	return &fakeRunHandle{runID: req.RunID}, nil
}

type fakeRunHandle struct{ runID string }

func (f *fakeRunHandle) RunID() string { return f.runID }
func (f *fakeRunHandle) PID() int      { return 0 }
func (f *fakeRunHandle) Steer(context.Context, sessionsvc.RunInputItem) (bool, error) {
	return true, nil
}
func (f *fakeRunHandle) Cancel(context.Context) error    { return nil }
func (f *fakeRunHandle) ForceKill(context.Context) error { return nil }
func (f *fakeRunHandle) Wait(context.Context) (sessionsvc.RunOutcome, error) {
	return sessionsvc.RunOutcome{
		Status:        sessionsvc.RunStatusCompleted,
		AssistantText: "hello from fake runner",
		Usage:         &sessionsvc.RunUsage{InputTokens: 10, OutputTokens: 5},
	}, nil
}

func setupSessionHandlerEnv(t *testing.T) (*server.Hertz, *sessionsvc.Service, string, string, string) {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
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
	bus := sessionsvc.NewEventBus(sessionsvc.BusOptions{HeartbeatInterval: 20 * time.Millisecond})
	t.Cleanup(bus.Close)
	svc, err := sessionsvc.NewService(sessionsvc.Options{
		DB:           db,
		JournalStore: js,
		Runner:       noopRunnerPort{},
		Bus:          bus,
		ElloHome:     tmp,
	})
	if err != nil {
		t.Fatalf("session.NewService: %v", err)
	}

	sh := sessionhandler.NewHandler(svc)
	sessionhandler.ConfigureDefault(sh)
	sessionrouter.ConfigureMiddleware(sessionrouter.MiddlewareConfig{})
	h := server.New()
	sessionrouter.Register(h)
	return h, svc, b1, b2, tmp
}

func performSess(h *server.Hertz, method, path string, body any) *ut.ResponseRecorder {
	var bodyOpt *ut.Body
	if body != nil {
		raw, _ := json.Marshal(body)
		bodyOpt = &ut.Body{Body: bytes.NewReader(raw), Len: len(raw)}
	}
	return ut.PerformRequest(h.Engine, method, path, bodyOpt, ut.Header{Key: "Content-Type", Value: "application/json"})
}

// TestAll27SessionAndUsageRoutesEndToEnd exercises HTTP-124..149 and HTTP-158,
// including visual security headers (PNG allowed, SVG rejected with 415).
func TestAll27SessionAndUsageRoutesEndToEnd(t *testing.T) {
	h, svc, bot1, bot2, elloHome := setupSessionHandlerEnv(t)
	ctx := context.Background()

	// HTTP-125 Create, HTTP-124 List, HTTP-127 Get, HTTP-128 Patch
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

	// HTTP-135 SendMessage + HTTP-141 ListRecords
	rec = performSess(h, http.MethodPost, "/v1/sessions/"+created.ID+"/messages", map[string]any{
		"segments": []map[string]any{{"type": "text", "text": "hello world"}},
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST messages = %d %s", rec.Code, rec.Body.String())
	}
	_ = svc.Scheduler().WaitActiveRun(ctx, created.ID)

	rec = performSess(h, http.MethodGet, "/v1/sessions/"+created.ID+"/records", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET records = %d %s", rec.Code, rec.Body.String())
	}
	var recs sessionsvc.RecordsResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &recs)
	if len(recs.Items) == 0 {
		t.Fatal("expected at least 1 record after message")
	}

	// HTTP-137 Queue, HTTP-146 Stop, HTTP-131 Cancel, HTTP-132 Compact
	if rec = performSess(h, http.MethodGet, "/v1/sessions/"+created.ID+"/queue", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET queue = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performSess(h, http.MethodPost, "/v1/sessions/"+created.ID+"/stop", nil); rec.Code != http.StatusOK {
		t.Fatalf("POST stop = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performSess(h, http.MethodPost, "/v1/sessions/"+created.ID+"/cancel", nil); rec.Code != http.StatusOK {
		t.Fatalf("POST cancel = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performSess(h, http.MethodPost, "/v1/sessions/"+created.ID+"/compact", map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("POST compact = %d %s", rec.Code, rec.Body.String())
	}

	// HTTP-144 Rewind + HTTP-142 Restore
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

	// HTTP-133 Fork (btw) + HTTP-130 Branches + HTTP-145 MergeSideChat + HTTP-136 Promote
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

	// HTTP-129 Bot offer create + resolve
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

	// HTTP-134 Handover
	if rec = performSess(h, http.MethodPost, "/v1/sessions/"+created.ID+"/handover", map[string]any{
		"target_bot_id": bot2,
		"auto_start_run": false,
	}); rec.Code != http.StatusOK {
		t.Fatalf("POST handover = %d %s", rec.Code, rec.Body.String())
	}

	// HTTP-148 & HTTP-149 Visual HTML + Image (PNG allowed, SVG forbidden 415!)
	vs := sessionsvc.NewVisualScratchService(elloHome)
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

	// HTTP-158 GET /v1/usage
	if rec = performSess(h, http.MethodGet, "/v1/usage?window=7d", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/usage = %d %s", rec.Code, rec.Body.String())
	}

	// HTTP-126 Delete
	if rec = performSess(h, http.MethodDelete, "/v1/sessions/"+forked.Session.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /v1/sessions/{sid} = %d %s", rec.Code, rec.Body.String())
	}
}
