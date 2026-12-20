package bot_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/network/standard"

	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	bothandler "github.com/LunaY77/ello/server/biz/handler/bot"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	botrouter "github.com/LunaY77/ello/server/biz/router/bot"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
)

func startMemoryTidyTestServer(t *testing.T, bundle *botsvc.SQLiteBundle) *botTestEnv {
	t.Helper()
	middleware.RegisterGoPoolPanicHandler(nil)

	botHandler := bothandler.NewHandler(
		bundle.Bots, bundle.Folders, bundle.Memory, bundle.Items, bundle.Inbox, bundle.Waiters,
	)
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
	botrouter.RegisterWithMiddleware(
		h,
		botHandler,
		nil,
		middleware.Auth(staticVerifier{token: "bot-admin-token"}),
		middleware.RequireRole(middleware.RoleLocalAdmin, middleware.RoleUIClient),
		middleware.Idempotency(middleware.NewMemoryIdempotencyStore()),
	)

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

	return &botTestEnv{
		baseURL: "http://" + addr,
		token:   "bot-admin-token",
		bundle:  bundle,
		cleanup: func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = h.Shutdown(ctx)
			_ = bundle.Close()
		},
	}
}

func TestTriggerBotMemoryTidyHTTPScansSessionsAndSupportsUndo(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	homeDir := filepath.Join(tmp, "ello-home")
	attDir := filepath.Join(tmp, "attachments")
	bundle, err := botsvc.OpenSQLiteBundle(context.Background(), botsvc.SQLiteBundleConfig{
		DBPath:         ":memory:",
		HomeDir:        homeDir,
		AttachmentsDir: attDir,
	})
	if err != nil {
		t.Fatalf("OpenSQLiteBundle: %v", err)
	}
	env := startMemoryTidyTestServer(t, bundle)
	defer env.cleanup()

	// 1. Create Bot via HTTP.
	r, b := doReq(t, http.MethodPost, env.baseURL+"/v1/bots", env.token, nil, map[string]any{
		"name": "http-tidy-bot",
		"role": "Memory inspector test",
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots = %d (%s)", r.StatusCode, string(b))
	}
	var created botsvc.View
	mustUnmarshal(t, b, &created)
	homeSessID := *created.HomeSessionID

	// 2. Create a manual topic to verify "manual_maintenance" skip reason over HTTP.
	r, b = doReq(t, http.MethodPut, env.baseURL+"/v1/bots/"+created.ID+"/memory/manual-protected", env.token, nil, map[string]any{
		"description": "Hand-curated architecture note",
		"type":        "project",
		"body":        "Never overwrite manual topic.",
		"maintenance": "manual",
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("PUT manual topic = %d (%s)", r.StatusCode, string(b))
	}

	// 3. Append a user dialogue item into $ELLO_HOME/sessions/<sid>.v4.jsonl and advance latest_seq.
	now := bundle.DB().NowISO()
	jStore, err := daljournal.NewStore(daljournal.Options{BaseDir: filepath.Join(homeDir, "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	itemData, _ := json.Marshal(map[string]any{
		"item": map[string]any{
			"type":    "message",
			"role":    "user",
			"content": "请记住：提交代码严禁加 Co-Authored-By\n我平时习惯用简洁中文汇报",
		},
		"meta": map[string]any{"at": now},
	})
	loc, err := jStore.Append(context.Background(), homeSessID, daljournal.Record{
		V:         daljournal.FormatVersionV4,
		NodeID:    "node_http_1",
		Seq:       1,
		Kind:      daljournal.KindItem,
		CreatedAt: now,
		Data:      itemData,
	})
	if err != nil {
		t.Fatalf("jStore.Append: %v", err)
	}
	roleUser := "user"
	if err := bundle.DB().WriterQuery.SessionNode.WithContext(context.Background()).Create(&model.SessionNode{
		NodeID:           "node_http_1",
		SessionID:        homeSessID,
		Seq:              1,
		Kind:             daljournal.KindItem,
		Role:             &roleUser,
		ByteOffset:       loc.ByteOffset,
		ByteLength:       loc.ByteLength,
		IsOnActiveBranch: 1,
		CreatedAt:        now,
	}); err != nil {
		t.Fatalf("seed session_node: %v", err)
	}
	if _, err := bundle.DB().WriterQuery.Session.WithContext(context.Background()).
		Where(bundle.DB().WriterQuery.Session.ID.Eq(homeSessID)).
		UpdateSimple(
			bundle.DB().WriterQuery.Session.LatestSeq.Value(1),
			bundle.DB().WriterQuery.Session.UpdatedAt.Value(now),
		); err != nil {
		t.Fatalf("update session latest_seq: %v", err)
	}

	// 4. Trigger POST /v1/bots/:bot_id/memory/tidy (HTTP 202) and poll until completed.
	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/bots/"+created.ID+"/memory/tidy", env.token, nil, map[string]any{})
	if r.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /memory/tidy = %d, want 202 (%s)", r.StatusCode, string(b))
	}
	var trig memory.TidyTriggerView
	mustUnmarshal(t, b, &trig)

	var tidyRun memory.TidyRunView
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/bots/"+created.ID+"/memory/tidy-runs/"+trig.TidyRunID, env.token, nil, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET tidy run = %d (%s)", r.StatusCode, string(b))
		}
		mustUnmarshal(t, b, &tidyRun)
		if tidyRun.Status != memory.TidyStatusRunning {
			break
		}
		runtime.Gosched()
	}
	if tidyRun.Status != memory.TidyStatusCompleted || tidyRun.SessionsScanned != 1 || tidyRun.ChangesCount != 1 {
		t.Fatalf("expected completed tidy run with 1 session scanned and 1 change, got %+v", tidyRun)
	}
	if len(tidyRun.DiffSummary.Skipped) != 1 || tidyRun.DiffSummary.Skipped[0].ReasonCode != "manual_maintenance" {
		t.Fatalf("expected skipped manual_maintenance reason code, got %+v", tidyRun.DiffSummary.Skipped)
	}

	// Verify inferred memory_candidate Inbox item was published.
	r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/inbox?state=pending&kind=memory_candidate&bot_id="+created.ID, env.token, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/inbox = %d (%s)", r.StatusCode, string(b))
	}
	var inbPage inbox.Page
	mustUnmarshal(t, b, &inbPage)
	if len(inbPage.Items) != 1 {
		t.Fatalf("expected 1 pending memory_candidate inbox item, got %+v", inbPage.Items)
	}

	// 5. Undo tidy run with scope="full" and verify rollback.
	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/bots/"+created.ID+"/memory/tidy-runs/"+trig.TidyRunID+"/undo", env.token, nil, map[string]any{
		"scope": "full",
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("POST undo = %d (%s)", r.StatusCode, string(b))
	}
	var undoRes memory.UndoTidyResult
	mustUnmarshal(t, b, &undoRes)
	if undoRes.Status != memory.TidyStatusUndone || len(undoRes.DeletedTopics) != 1 {
		t.Fatalf("expected undone with 1 deleted topic, got %+v", undoRes)
	}

	r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/bots/"+created.ID+"/memory", env.token, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET /memory = %d (%s)", r.StatusCode, string(b))
	}
	var memList memory.ListView
	mustUnmarshal(t, b, &memList)
	if len(memList.Items) != 1 || memList.Items[0].Name != "manual-protected" {
		t.Fatalf("expected only manual-protected after undo, got %+v", memList.Items)
	}
}
