package session_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/network/standard"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	sessionhandler "github.com/LunaY77/ello/server/biz/handler/session"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	sessionrouter "github.com/LunaY77/ello/server/biz/router/session"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
)

type httpPromoteFakeHandle struct {
	runID     string
	releaseCh chan scheduler.RunOutcome
	cancelCh  chan struct{}
	once      sync.Once
}

func (h *httpPromoteFakeHandle) RunID() string { return h.runID }
func (h *httpPromoteFakeHandle) PID() int      { return 5151 }
func (h *httpPromoteFakeHandle) Steer(_ context.Context, _ scheduler.RunInputItem) (bool, error) {
	return false, nil
}

func (h *httpPromoteFakeHandle) Cancel(_ context.Context) error {
	h.once.Do(func() { close(h.cancelCh) })
	return nil
}

func (h *httpPromoteFakeHandle) ForceKill(_ context.Context) error {
	h.once.Do(func() { close(h.cancelCh) })
	return nil
}

func (h *httpPromoteFakeHandle) Wait(ctx context.Context) (scheduler.RunOutcome, error) {
	select {
	case out := <-h.releaseCh:
		return out, nil
	case <-h.cancelCh:
		return scheduler.RunOutcome{Status: scheduler.RunStatusCancelled}, nil
	case <-ctx.Done():
		return scheduler.RunOutcome{Status: scheduler.RunStatusCancelled}, ctx.Err()
	}
}

type httpPromoteFakeRunner struct {
	startedCh chan *httpPromoteFakeHandle
	mu        sync.Mutex
	inputs    []string
}

func (r *httpPromoteFakeRunner) Capabilities(_ sse.HarnessID) scheduler.RunnerCapabilities {
	return scheduler.RunnerCapabilities{LiveSteer: false}
}

func (r *httpPromoteFakeRunner) StartRun(_ context.Context, req scheduler.RunExecRequest) (scheduler.RunHandle, error) {
	r.mu.Lock()
	if len(req.Inputs) > 0 {
		r.inputs = append(r.inputs, req.Inputs[0].Text)
	}
	r.mu.Unlock()
	h := &httpPromoteFakeHandle{
		runID:     req.RunID,
		releaseCh: make(chan scheduler.RunOutcome, 1),
		cancelCh:  make(chan struct{}),
	}
	r.startedCh <- h
	return h, nil
}

var registerSessionGoPoolOnce sync.Once

func ensureSessionGoPoolPanicHandler() {
	registerSessionGoPoolOnce.Do(func() {
		middleware.RegisterGoPoolPanicHandler(nil)
	})
}

func TestHTTPPromoteSessionQueueItemInterruptAndQueryValidation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ensureSessionGoPoolPanicHandler()

	tmpDir := t.TempDir()
	db := dal.OpenMigratedMemoryDB(t)

	noSync := false
	store, err := journal.NewStore(journal.Options{
		BaseDir:     filepath.Join(tmpDir, "sessions"),
		SyncOnWrite: &noSync,
	})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}

	now := db.NowISO()
	botID := "bot_promote_http"
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID:                    botID,
			Name:                  "PromoteBot",
			NameKey:               "promotebot",
			Enabled:               1,
			DefaultHarnessID:      string(sse.HarnessAgy),
			DefaultPermissionMode: "accept_edits",
			DefaultEffort:         "medium",
			ComputerTarget:        "local",
			WhoCanAsk:             "owner_only",
			AllowedSkillsJSON:     "[]",
			PatrolConfigJSON:      "{}",
			MemTidyConfigJSON:     "{}",
			NotifyPrefsJSON:       "{}",
			Revision:              1,
			CreatedAt:             now,
			UpdatedAt:             now,
		})
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}

	gatePolicy := scheduler.DefaultConcurrencyPolicy()
	gatePolicy.LaunchStagger = 0
	runner := &httpPromoteFakeRunner{startedCh: make(chan *httpPromoteFakeHandle, 8)}
	svc, err := sessionsvc.NewService(sessionsvc.Options{
		DB:           db,
		JournalStore: store,
		Runner:       runner,
		Gate:         scheduler.NewConcurrencyGate(&gatePolicy, nil),
		ElloHome:     tmpDir,
	})
	if err != nil {
		t.Fatalf("session.NewService: %v", err)
	}
	t.Cleanup(func() {
		svc.Close()
		svc.Bus().Close()
	})

	agyID := sse.HarnessAgy
	sess, err := svc.CreateSession(ctx, sessionsvc.CreateRequest{
		BotID:     botID,
		HarnessID: &agyID,
		Title:     "Promote HTTP Test",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()

	h := server.New(
		server.WithListener(ln),
		server.WithTransport(standard.NewTransporter),
		server.WithCustomBinder(pack.NewStrictBinder()),
		server.WithExitWaitTime(500*time.Millisecond),
	)
	h.Use(middleware.Recovery(), middleware.RequestID())
	sessionrouter.Register(h, sessionhandler.NewHandler(svc))
	go func() { _ = h.Run() }()
	t.Cleanup(func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shutCancel()
		_ = h.Shutdown(shutCtx)
	})

	// Start active run #1 and queue Q1 & Q2.
	queueMode := scheduler.DeliveryQueue
	if _, err := svc.SendMessage(ctx, sess.ID, sessionsvc.MessageIngressRequest{
		Segments: []sessionsvc.MessageSegment{{Type: "text", Text: "run-1"}},
	}, "hp-1"); err != nil {
		t.Fatalf("SendMessage #1: %v", err)
	}
	h1 := <-runner.startedCh
	q1, err := svc.SendMessage(ctx, sess.ID, sessionsvc.MessageIngressRequest{
		Segments: []sessionsvc.MessageSegment{{Type: "text", Text: "queued-1"}}, DeliveryMode: queueMode,
	}, "hp-q1")
	if err != nil || q1.QueueItemID == nil {
		t.Fatalf("SendMessage Q1: %+v %v", q1, err)
	}
	q2, err := svc.SendMessage(ctx, sess.ID, sessionsvc.MessageIngressRequest{
		Segments: []sessionsvc.MessageSegment{{Type: "text", Text: "queued-2-urgent"}}, DeliveryMode: queueMode,
	}, "hp-q2")
	if err != nil || q2.QueueItemID == nil {
		t.Fatalf("SendMessage Q2: %+v %v", q2, err)
	}

	client := &http.Client{Timeout: 5 * time.Second}
	postEmpty := func(url string) (int, []byte) {
		t.Helper()
		req, rErr := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
		if rErr != nil {
			t.Fatalf("NewRequest: %v", rErr)
		}
		resp, doErr := client.Do(req)
		if doErr != nil {
			t.Fatalf("POST %s: %v", url, doErr)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, body
	}

	// 1. Invalid ?interrupt query param -> 422.
	badStatus, _ := postEmpty("http://" + addr + "/v1/sessions/" + sess.ID + "/queue/" + *q2.QueueItemID + "/promote?interrupt=maybe")
	if badStatus != http.StatusUnprocessableEntity {
		t.Fatalf("invalid interrupt query status = %d, want 422", badStatus)
	}

	// 2. Default bodyless POST (no ?interrupt) -> promoted_to_front, live_steer_supported=false.
	stDefault, bodyDefault := postEmpty("http://" + addr + "/v1/sessions/" + sess.ID + "/queue/" + *q2.QueueItemID + "/promote")
	if stDefault != http.StatusOK {
		t.Fatalf("default promote status = %d body=%s", stDefault, string(bodyDefault))
	}
	var respDefault struct {
		ID                   string `json:"id"`
		PromoteOutcome       string `json:"promote_outcome"`
		LiveSteerSupported   *bool  `json:"live_steer_supported"`
		ActiveRunInterrupted bool   `json:"active_run_interrupted"`
	}
	if err := json.Unmarshal(bodyDefault, &respDefault); err != nil {
		t.Fatalf("unmarshal default promote: %v", err)
	}
	if respDefault.PromoteOutcome != "promoted_to_front" ||
		respDefault.LiveSteerSupported == nil || *respDefault.LiveSteerSupported ||
		respDefault.ActiveRunInterrupted {
		t.Fatalf("unexpected default promote payload: %+v raw=%s", respDefault, string(bodyDefault))
	}

	// 3. Bodyless POST with ?interrupt=true -> interrupted_and_dispatched, active_run_interrupted=true, and Q2 dispatches next!
	stInt, bodyInt := postEmpty("http://" + addr + "/v1/sessions/" + sess.ID + "/queue/" + *q2.QueueItemID + "/promote?interrupt=true")
	if stInt != http.StatusOK {
		t.Fatalf("interrupt promote status = %d body=%s", stInt, string(bodyInt))
	}
	var respInt struct {
		ID                   string `json:"id"`
		PromoteOutcome       string `json:"promote_outcome"`
		LiveSteerSupported   *bool  `json:"live_steer_supported"`
		ActiveRunInterrupted bool   `json:"active_run_interrupted"`
	}
	if err := json.Unmarshal(bodyInt, &respInt); err != nil {
		t.Fatalf("unmarshal interrupt promote: %v", err)
	}
	if respInt.PromoteOutcome != "interrupted_and_dispatched" || !respInt.ActiveRunInterrupted {
		t.Fatalf("unexpected interrupt promote payload: %+v raw=%s", respInt, string(bodyInt))
	}

	select {
	case <-h1.cancelCh:
	case <-time.After(10 * time.Second):
		t.Fatal("expected run #1 cancelled after ?interrupt=true")
	}

	select {
	case h2 := <-runner.startedCh:
		runner.mu.Lock()
		gotInput := runner.inputs[len(runner.inputs)-1]
		runner.mu.Unlock()
		if gotInput != "queued-2-urgent" {
			t.Fatalf("expected run #2 input queued-2-urgent, got %q", gotInput)
		}
		h2.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted, AssistantText: "done-2"}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for Q2 run after ?interrupt=true")
	}
	select {
	case h3 := <-runner.startedCh:
		drainChecked := make(chan struct{}, 1)
		if err := db.ReaderDB.Callback().Query().After("gorm:query").Register("test:observe_promote_drain", func(gdb *gorm.DB) {
			if gdb != nil && gdb.Statement != nil && gdb.Statement.Table == "run_queue_items" {
				select {
				case drainChecked <- struct{}{}:
				default:
				}
			}
		}); err != nil {
			t.Fatalf("register drain observer: %v", err)
		}
		h3.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted, AssistantText: "done-1"}
		if err := svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
			t.Fatalf("WaitActiveRun after Q1 drain: %v", err)
		}
		select {
		case <-drainChecked:
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for post-run empty queue drain check")
		}
		unlock := svc.Scheduler().LockSession(sess.ID)
		unlock()
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for Q1 drain")
	}
}
