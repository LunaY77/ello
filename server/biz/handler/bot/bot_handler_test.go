package bot_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/network/standard"

	"github.com/LunaY77/ello/server/biz/dal/model"
	authhandler "github.com/LunaY77/ello/server/biz/handler/auth"
	bothandler "github.com/LunaY77/ello/server/biz/handler/bot"
	wshandler "github.com/LunaY77/ello/server/biz/handler/workspace"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	authrouter "github.com/LunaY77/ello/server/biz/router/auth"
	botrouter "github.com/LunaY77/ello/server/biz/router/bot"
	wsrouter "github.com/LunaY77/ello/server/biz/router/workspace"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type staticVerifier struct {
	token string
}

func (v staticVerifier) VerifyBearerToken(_ context.Context, rawToken, _ string) (*middleware.Principal, error) {
	if rawToken != v.token {
		return nil, errno.AuthUnauthenticated
	}
	return &middleware.Principal{DeviceID: "local_admin", Role: middleware.RoleLocalAdmin, Scopes: []string{"*"}}, nil
}

func (v staticVerifier) VerifyStreamTicket(_ context.Context, _, _ string) (*middleware.Principal, error) {
	return nil, errno.AuthUnauthenticated
}

type botTestEnv struct {
	baseURL        string
	token          string
	bundle         *botsvc.SQLiteBundle
	attachmentsDir string
	cleanup        func()
}

func startBotTestServer(t *testing.T) *botTestEnv {
	t.Helper()
	homeDir := filepath.Join(t.TempDir(), "home")
	attDir := filepath.Join(t.TempDir(), "attachments")
	bundle, err := botsvc.OpenSQLiteBundle(context.Background(), botsvc.SQLiteBundleConfig{
		DBPath:         ":memory:",
		HomeDir:        homeDir,
		AttachmentsDir: attDir,
	})
	if err != nil {
		t.Fatalf("OpenSQLiteBundle: %v", err)
	}
	return startBotTestServerWithBundle(t, bundle, attDir)
}

func startBotTestServerWithBundle(t *testing.T, bundle *botsvc.SQLiteBundle, attDir string) *botTestEnv {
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
		baseURL:        "http://" + addr,
		token:          "bot-admin-token",
		bundle:         bundle,
		attachmentsDir: attDir,
		cleanup: func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = h.Shutdown(ctx)
			_ = bundle.Close()
		},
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

func mustUnmarshal(t *testing.T, raw []byte, dst any) {
	t.Helper()
	if err := json.Unmarshal(raw, dst); err != nil {
		t.Fatalf("unmarshal %s: %v", string(raw), err)
	}
}

// TestBotFoldersAndBotsLifecycleRoutesE2E exercises all 6 bot-folder routes
// bot-folder routes and all 13 bot/lifecycle/home-reset/project-grant routes
// over real :memory: SQLite DBPair.
func TestBotFoldersAndBotsLifecycleRoutesE2E(t *testing.T) {
	env := startBotTestServer(t)
	defer env.cleanup()

	// Auth enforcement: unauthenticated returns 401.
	r, _ := doReq(t, http.MethodGet, env.baseURL+"/v1/bots", "", nil, nil)
	if r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /v1/bots = %d, want 401", r.StatusCode)
	}

	// Seed a project for grant/revoke routes.
	seedTestProject(t, env.bundle, "proj_01", "ello", t.TempDir())

	// 1. Create two Bots + duplicate name conflict (409) + unknown field (422).
	r, b := doReq(t, http.MethodPost, env.baseURL+"/v1/bots", env.token, nil, map[string]any{
		"name": "alpha",
		"role": "Primary engineer",
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots = %d, want 201 (%s)", r.StatusCode, string(b))
	}
	var botA botsvc.View
	mustUnmarshal(t, b, &botA)
	if botA.HomeSessionID == nil || *botA.HomeSessionID == "" {
		t.Fatalf("expected HomeSessionID on created bot: %+v", botA)
	}

	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/bots", env.token, nil, map[string]any{"name": "ALPHA"})
	if r.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate bot name = %d, want 409 (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/bots", env.token, nil, map[string]any{"name": "beta", "unknown_x": 1})
	if r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("unknown field POST /v1/bots = %d, want 422 (%s)", r.StatusCode, string(b))
	}

	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/bots", env.token, nil, map[string]any{"name": "beta", "role": "Backup"})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create beta = %d, want 201 (%s)", r.StatusCode, string(b))
	}
	var botB botsvc.View
	mustUnmarshal(t, b, &botB)

	// 2. Bot Folders CRUD + reorder + mark-read + dissolve.
	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/bot-folders", env.token, nil, map[string]any{
		"name":    "Core Team",
		"bot_ids": []string{botA.ID},
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bot-folders = %d, want 201 (%s)", r.StatusCode, string(b))
	}
	var folder1 botsvc.FolderView
	mustUnmarshal(t, b, &folder1)

	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/bot-folders", env.token, nil, map[string]any{"name": "Ops"})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bot-folders #2 = %d, want 201 (%s)", r.StatusCode, string(b))
	}
	var folder2 botsvc.FolderView
	mustUnmarshal(t, b, &folder2)

	r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/bot-folders", env.token, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/bot-folders = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	var folderList struct {
		Items []botsvc.FolderView `json:"items"`
	}
	mustUnmarshal(t, b, &folderList)
	if len(folderList.Items) != 2 {
		t.Fatalf("folder count = %d, want 2", len(folderList.Items))
	}

	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/bot-folders/reorder", env.token, nil, map[string]any{
		"ordered_ids": []string{folder2.ID, folder1.ID},
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/bot-folders/reorder = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	mustUnmarshal(t, b, &folderList)
	if folderList.Items[0].ID != folder2.ID {
		t.Fatalf("expected folder2 first after reorder, got %+v", folderList.Items)
	}

	r, b = doReq(t, http.MethodPatch, env.baseURL+"/v1/bot-folders/"+folder1.ID, env.token, nil, map[string]any{
		"name":              "Engineering",
		"expected_revision": folder1.Revision + 1,
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("PATCH /v1/bot-folders/:id = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodPatch, env.baseURL+"/v1/bot-folders/"+folder1.ID, env.token, nil, map[string]any{
		"name":              "Stale",
		"expected_revision": 1,
	})
	if r.StatusCode != http.StatusConflict {
		t.Fatalf("stale PATCH folder = %d, want 409 (%s)", r.StatusCode, string(b))
	}

	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/bot-folders/"+folder1.ID+"/mark-read", env.token, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("POST mark-read = %d, want 200 (%s)", r.StatusCode, string(b))
	}

	// List bots filtered by folder_id.
	r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/bots?folder_id="+folder1.ID+"&limit=10", env.token, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/bots = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	var botPage botsvc.Page
	mustUnmarshal(t, b, &botPage)
	if len(botPage.Items) != 1 || botPage.Items[0].ID != botA.ID {
		t.Fatalf("expected only botA in folder1, got %+v", botPage.Items)
	}

	// Delete folder dissolves without deleting botA.
	r, b = doReq(t, http.MethodDelete, env.baseURL+"/v1/bot-folders/"+folder1.ID, env.token, nil, nil)
	if r.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE folder = %d, want 204 (%s)", r.StatusCode, string(b))
	}

	// 3. GetBot Detail + UpdateBot + Pause/Resume/Mute/Unmute.
	r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/bots/"+botA.ID, env.token, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/bots/:id = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	var detail botsvc.DetailView
	mustUnmarshal(t, b, &detail)
	if detail.FolderID != nil {
		t.Fatalf("expected botA folder_id nil after dissolve, got %v", *detail.FolderID)
	}

	r, b = doReq(t, http.MethodPatch, env.baseURL+"/v1/bots/"+botA.ID, env.token, nil, map[string]any{
		"expected_revision": detail.Revision,
		"role":              "Staff engineer",
		"folder_id":         nil,
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("PATCH /v1/bots/:id = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	mustUnmarshal(t, b, &botA)
	if botA.Role != "Staff engineer" {
		t.Fatalf("updated role = %q", botA.Role)
	}

	for _, action := range []string{"pause", "resume", "mute", "unmute"} {
		r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/bots/"+botA.ID+"/"+action, env.token, nil, map[string]any{
			"expected_revision": botA.Revision,
		})
		if r.StatusCode != http.StatusOK {
			t.Fatalf("POST /v1/bots/:id/%s = %d, want 200 (%s)", action, r.StatusCode, string(b))
		}
		mustUnmarshal(t, b, &botA)
	}

	// 4. Bot Project Grants: PUT / GET / DELETE.
	r, b = doReq(t, http.MethodPut, env.baseURL+"/v1/bots/"+botA.ID+"/projects/proj_01", env.token, nil, map[string]any{
		"access_role": "readonly",
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("PUT bot project = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/bots/"+botA.ID+"/projects", env.token, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET bot projects = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	var projList struct {
		Items []botsvc.ProjectGrant `json:"items"`
	}
	mustUnmarshal(t, b, &projList)
	if len(projList.Items) != 1 || projList.Items[0].AccessRole != botsvc.ProjectAccessReadOnly {
		t.Fatalf("unexpected bot projects: %+v", projList.Items)
	}
	r, b = doReq(t, http.MethodDelete, env.baseURL+"/v1/bots/"+botA.ID+"/projects/proj_01", env.token, nil, nil)
	if r.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE bot project = %d, want 204 (%s)", r.StatusCode, string(b))
	}

	// 5. Home Session Reset including HOME_SESSION_BUSY (409) & force_stop=true.
	oldHomeID := *botA.HomeSessionID
	if _, err := env.bundle.Inbox.CreateItem(context.Background(), inbox.CreateItemInput{
		Kind:      inbox.KindFail,
		BotID:     botA.ID,
		SessionID: &oldHomeID,
		Title:     "Pending alert",
		Summary:   "Blocks reset without force_stop",
		Payload:   json.RawMessage(`{"failure_source":"run","ref_id":"run_01","error_code":"RUN_FAILED","error_message":"boom"}`),
	}); err != nil {
		t.Fatalf("CreateItem pending inbox: %v", err)
	}
	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/bots/"+botA.ID+"/home-session/reset", env.token, nil, map[string]any{
		"force_stop": false,
	})
	if r.StatusCode != http.StatusConflict || !strings.Contains(string(b), errno.ResourceBusy.Code) {
		t.Fatalf("expected 409 common.resource_busy, got %d (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/bots/"+botA.ID+"/home-session/reset", env.token, map[string]string{
		"Idempotency-Key": "reset-home-1",
	}, map[string]any{"force_stop": true})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("POST home-session/reset force_stop=true = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	var resetResp botsvc.HomeSessionResetResult
	mustUnmarshal(t, b, &resetResp)
	if resetResp.ArchivedSessionID != oldHomeID || resetResp.Session.ID == "" || resetResp.Session.ID == oldHomeID {
		t.Fatalf("unexpected home session reset result: %+v", resetResp)
	}

	// 6. DeleteBot policy: hard without policy -> 422; hard with reassign -> 200.
	r, b = doReq(t, http.MethodDelete, env.baseURL+"/v1/bots/"+botA.ID+"?mode=hard", env.token, nil, nil)
	if r.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(b), errno.ValidationError.Code) {
		t.Fatalf("hard delete without policy = %d, want 422 (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodDelete, env.baseURL+"/v1/bots/"+botA.ID+"?mode=hard&reassign_to_bot_id="+botB.ID, env.token, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("hard delete with reassign = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	var delRes botsvc.DeleteBotResult
	mustUnmarshal(t, b, &delRes)
	if !delRes.HardDeleted {
		t.Fatalf("expected hard_deleted=true, got %+v", delRes)
	}
}

// TestSoulMemoryTidyAndProjectMemoryRoutesE2E exercises all 14 SOUL, Bot Memory,
// Memory Tidy (202 async + list + get + undo), and Project Memory routes
// SOUL.md, bot memory, tidy, and shared project memory routes.
func TestSoulMemoryTidyAndProjectMemoryRoutesE2E(t *testing.T) {
	env := startBotTestServer(t)
	defer env.cleanup()

	seedTestProject(t, env.bundle, "proj_mem", "memproj", t.TempDir())
	botView, err := env.bundle.Bots.Create(context.Background(), botsvc.CreateBotInput{Name: "membot", Role: "Memory tester"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}

	// 1. SOUL.md GET / PUT + ETAG_CONFLICT 409.
	r, b := doReq(t, http.MethodGet, env.baseURL+"/v1/bots/"+botView.ID+"/soul", env.token, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET soul = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	var soul memory.SoulDocument
	mustUnmarshal(t, b, &soul)

	r, b = doReq(t, http.MethodPut, env.baseURL+"/v1/bots/"+botView.ID+"/soul", env.token, nil, map[string]any{
		"content":       "# Updated Soul\n",
		"expected_etag": "wrong-etag",
	})
	if r.StatusCode != http.StatusConflict || !strings.Contains(string(b), errno.RevisionConflict.Code) {
		t.Fatalf("stale PUT soul = %d, want 409 common.revision_conflict (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodPut, env.baseURL+"/v1/bots/"+botView.ID+"/soul", env.token, nil, map[string]any{
		"content":       "# Updated Soul\n",
		"expected_etag": soul.ETag,
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("PUT soul = %d, want 200 (%s)", r.StatusCode, string(b))
	}

	// 2. Bot Memory Topic PUT / LIST / GET / DELETE.
	r, b = doReq(t, http.MethodPut, env.baseURL+"/v1/bots/"+botView.ID+"/memory/go-conventions", env.token, nil, map[string]any{
		"description": "Go conventions",
		"type":        "reference",
		"body":        "Always use standard.NewTransporter.",
		"maintenance": "auto",
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("PUT bot topic = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	var topic memory.TopicDetail
	mustUnmarshal(t, b, &topic)

	r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/bots/"+botView.ID+"/memory", env.token, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET bot memory = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/bots/"+botView.ID+"/memory/go-conventions", env.token, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET bot topic = %d, want 200 (%s)", r.StatusCode, string(b))
	}

	// 3. Memory Tidy Trigger (202), List, Get, Undo.
	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/bots/"+botView.ID+"/memory/tidy", env.token, nil, nil)
	if r.StatusCode != http.StatusAccepted {
		t.Fatalf("POST memory/tidy = %d, want 202 (%s)", r.StatusCode, string(b))
	}
	var trig struct {
		TidyRunID string `json:"tidy_run_id"`
		BotID     string `json:"bot_id"`
		Status    string `json:"status"`
	}
	mustUnmarshal(t, b, &trig)
	if trig.TidyRunID == "" {
		t.Fatalf("missing tidy_run_id: %s", string(b))
	}

	// Condition-wait until async gopool tidy completes (zero fixed sleep).
	var runView memory.TidyRunView
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/bots/"+botView.ID+"/memory/tidy-runs/"+trig.TidyRunID, env.token, nil, nil)
		if r.StatusCode == http.StatusOK {
			mustUnmarshal(t, b, &runView)
			if runView.Status == memory.TidyStatusCompleted {
				break
			}
		}
		runtime.Gosched()
	}
	if runView.Status != memory.TidyStatusCompleted {
		t.Fatalf("tidy run did not complete in time: %+v", runView)
	}

	r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/bots/"+botView.ID+"/memory/tidy-runs", env.token, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET tidy-runs = %d, want 200 (%s)", r.StatusCode, string(b))
	}

	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/bots/"+botView.ID+"/memory/tidy-runs/"+trig.TidyRunID+"/undo", env.token, nil, map[string]any{
		"scope": "index_only",
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("POST undo tidy = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	// Second undo returns 409 TIDY_RUN_STATE_CONFLICT.
	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/bots/"+botView.ID+"/memory/tidy-runs/"+trig.TidyRunID+"/undo", env.token, nil, nil)
	if r.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate undo tidy = %d, want 409 (%s)", r.StatusCode, string(b))
	}

	// Delete Bot topic (422 without expected_revision, 204 with expected_revision).
	r, b = doReq(t, http.MethodDelete, env.baseURL+"/v1/bots/"+botView.ID+"/memory/go-conventions", env.token, nil, nil)
	if r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("DELETE bot topic without expected_revision = %d, want 422 (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodDelete, env.baseURL+"/v1/bots/"+botView.ID+"/memory/go-conventions?expected_revision="+topic.Revision, env.token, nil, nil)
	if r.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE bot topic = %d, want 204 (%s)", r.StatusCode, string(b))
	}

	// 4. Shared Project Memory PUT / LIST / GET / DELETE.
	r, b = doReq(t, http.MethodPut, env.baseURL+"/v1/projects/proj_mem/memory/arch", env.token, nil, map[string]any{
		"description": "Architecture notes",
		"type":        "project",
		"body":        "Explicit WriterDB and ReaderDB.",
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("PUT project topic = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	var projTopic memory.TopicDetail
	mustUnmarshal(t, b, &projTopic)

	r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/projects/proj_mem/memory", env.token, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET project memory = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/projects/proj_mem/memory/arch", env.token, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET project topic = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodDelete, env.baseURL+"/v1/projects/proj_mem/memory/arch?expected_revision="+projTopic.Revision, env.token, nil, nil)
	if r.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE project topic = %d, want 204 (%s)", r.StatusCode, string(b))
	}
}

// TestWorkItemsAttachmentsRangeAndInboxRoutesE2E exercises all 11 WorkItem routes
// work-item routes, .mp4 HTTP Range streaming (200/206/416), and all 3 Inbox routes
// including high-risk Idempotency-Key & args_hash enforcement.
func TestWorkItemsAttachmentsRangeAndInboxRoutesE2E(t *testing.T) {
	env := startBotTestServer(t)
	defer env.cleanup()

	botView, err := env.bundle.Bots.Create(context.Background(), botsvc.CreateBotInput{Name: "itembot", Role: "Worker"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}

	// 1. Flat WorkItem CRUD, Shared Artifacts, Comments, Links.
	// Empty list MUST serialize `"items":[]` (never omitting the key).
	r, b := doReq(t, http.MethodGet, env.baseURL+"/v1/items", env.token, nil, nil)
	if r.StatusCode != http.StatusOK || !strings.Contains(string(b), `"items":[]`) {
		t.Fatalf("GET empty /v1/items = %d (%s), want 200 with \"items\":[]", r.StatusCode, string(b))
	}

	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/items", env.token, map[string]string{
		"Idempotency-Key": "create-wi-1",
	}, map[string]any{
		"owner_bot_id": botView.ID,
		"title":        "Parent task",
		"done_means":   "All tests green",
		"priority":     "p1",
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/items = %d, want 201 (%s)", r.StatusCode, string(b))
	}
	var parent workitem.View
	mustUnmarshal(t, b, &parent)

	// Hierarchical child creation is rejected on flat work items (422).
	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/items", env.token, nil, map[string]any{
		"owner_bot_id":   botView.ID,
		"parent_item_id": parent.ID,
		"title":          "Child task",
	})
	if r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("POST child item = %d, want 422 (%s)", r.StatusCode, string(b))
	}

	// Peer flat work item succeeds.
	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/items", env.token, nil, map[string]any{
		"owner_bot_id": botView.ID,
		"title":        "Peer task",
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("POST peer item = %d, want 201 (%s)", r.StatusCode, string(b))
	}
	var child workitem.View
	mustUnmarshal(t, b, &child)

	r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/items?root_only=true&q=Parent", env.token, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/items = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/items/"+parent.ID, env.token, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/items/:id = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodPatch, env.baseURL+"/v1/items/"+parent.ID, env.token, nil, map[string]any{
		"expected_revision": parent.Revision,
		"status":            "in_progress",
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("PATCH /v1/items/:id = %d, want 200 (%s)", r.StatusCode, string(b))
	}

	// Comments.
	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/items/"+parent.ID+"/comments", env.token, map[string]string{
		"Idempotency-Key": "comment-1",
	}, map[string]any{
		"author_kind": "user",
		"body":        "Ship it",
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("POST comment = %d, want 201 (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/items/"+parent.ID+"/comments", env.token, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET comments = %d, want 200 (%s)", r.StatusCode, string(b))
	}

	// Blocking dependencies are rejected on flat work items (422).
	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/items/"+parent.ID+"/dependencies", env.token, nil, map[string]any{
		"depends_on_item_id": child.ID,
	})
	if r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("POST dependency = %d, want 422 (%s)", r.StatusCode, string(b))
	}

	// Shared artifacts store: register, list, metadata.
	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/items/"+parent.ID+"/artifacts", env.token, nil, map[string]any{
		"rel_path":     "notes/summary.md",
		"content_type": "text/markdown",
		"data_base64":  "IyBTdW1tYXJ5CkFsbCBncmVlbi4K",
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("POST artifact = %d, want 201 (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/items/"+parent.ID+"/artifacts", env.token, nil, nil)
	if r.StatusCode != http.StatusOK || !strings.Contains(string(b), "notes/summary.md") {
		t.Fatalf("GET artifacts = %d (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/items/"+parent.ID+"/artifacts/metadata?path=notes/summary.md", env.token, nil, nil)
	if r.StatusCode != http.StatusOK || !strings.Contains(string(b), "notes/summary.md") {
		t.Fatalf("GET artifact metadata = %d (%s)", r.StatusCode, string(b))
	}

	// Links.
	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/items/"+parent.ID+"/links", env.token, nil, map[string]any{
		"link_kind":  "github_pr",
		"target_ref": "https://github.com/LunaY77/ello/pull/188",
		"label":      "PR #188",
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("POST link = %d, want 201 (%s)", r.StatusCode, string(b))
	}
	var link workitem.LinkView
	mustUnmarshal(t, b, &link)
	r, b = doReq(t, http.MethodDelete, env.baseURL+"/v1/items/"+parent.ID+"/links/"+link.ID, env.token, nil, nil)
	if r.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE link = %d, want 204 (%s)", r.StatusCode, string(b))
	}

	// 2. WorkItem Attachment Streaming Range Endpoint (.mp4 200 / 206 / 416).
	mp4Payload := []byte("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz")
	itemAttDir := filepath.Join(env.attachmentsDir, parent.ID)
	if err := os.MkdirAll(itemAttDir, 0o755); err != nil {
		t.Fatalf("mkdir attachment dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(itemAttDir, "demo.mp4"), mp4Payload, 0o644); err != nil {
		t.Fatalf("write demo.mp4: %v", err)
	}

	attURL := env.baseURL + "/v1/items/" + parent.ID + "/attachments/demo.mp4"
	r, b = doReq(t, http.MethodGet, attURL, env.token, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET attachment full = %d, want 200", r.StatusCode)
	}
	if !bytes.Equal(b, mp4Payload) {
		t.Fatalf("full attachment body mismatch: got %q", string(b))
	}
	if r.Header.Get("Accept-Ranges") != "bytes" || r.Header.Get("Content-Type") != "video/mp4" || r.Header.Get("ETag") == "" {
		t.Fatalf("unexpected full attachment headers: %+v", r.Header)
	}
	if !strings.Contains(r.Header.Get("Content-Disposition"), `inline; filename="demo.mp4"`) {
		t.Fatalf("unexpected Content-Disposition: %q", r.Header.Get("Content-Disposition"))
	}

	r, b = doReq(t, http.MethodGet, attURL, env.token, map[string]string{"Range": "bytes=4-15"}, nil)
	if r.StatusCode != http.StatusPartialContent {
		t.Fatalf("GET attachment 206 = %d, want 206", r.StatusCode)
	}
	if r.Header.Get("Content-Range") != "bytes 4-15/62" || !bytes.Equal(b, mp4Payload[4:16]) {
		t.Fatalf("unexpected 206 response: range=%q body=%q", r.Header.Get("Content-Range"), string(b))
	}

	r, b = doReq(t, http.MethodGet, attURL, env.token, map[string]string{"Range": "bytes=9999-10000"}, nil)
	if r.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("GET attachment 416 = %d, want 416", r.StatusCode)
	}
	if r.Header.Get("Content-Range") != "bytes */62" || len(b) != 0 {
		t.Fatalf("unexpected 416 response: range=%q bodyLen=%d", r.Header.Get("Content-Range"), len(b))
	}

	// Delete flat work item cleanly -> 204.
	r, b = doReq(t, http.MethodDelete, env.baseURL+"/v1/items/"+parent.ID, env.token, nil, nil)
	if r.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE flat work item = %d, want 204 (%s)", r.StatusCode, string(b))
	}

	// 3. Unified Inbox Routes: LIST / GET / RESOLVE.
	cmdItem, err := env.bundle.Inbox.CreateItem(context.Background(), inbox.CreateItemInput{
		Kind:    inbox.KindCmd,
		BotID:   botView.ID,
		Title:   "Run git push",
		Summary: "Push branch to origin",
		Payload: json.RawMessage(`{"tool":"bash","command_or_args":"git push origin feat","risk_level":"L2"}`),
	})
	if err != nil {
		t.Fatalf("CreateItem cmd: %v", err)
	}

	r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/inbox?state=pending&kind=cmd&bot_id="+botView.ID, env.token, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/inbox = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/inbox/"+cmdItem.ID, env.token, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/inbox/:id = %d, want 200 (%s)", r.StatusCode, string(b))
	}

	// High-risk cmd without Idempotency-Key -> 400 IDEMPOTENCY_KEY_REQUIRED.
	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/inbox/"+cmdItem.ID+"/resolve", env.token, nil, map[string]any{
		"kind":               "cmd",
		"decision":           "allow",
		"expected_args_hash": *cmdItem.ArgsHash,
	})
	if r.StatusCode != http.StatusBadRequest || !strings.Contains(string(b), errno.InvalidRequest.Code) {
		t.Fatalf("high-risk resolve without Idempotency-Key = %d, want 400 common.invalid_request (%s)", r.StatusCode, string(b))
	}

	// Wrong args_hash -> 409 common.revision_conflict.
	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/inbox/"+cmdItem.ID+"/resolve", env.token, map[string]string{
		"Idempotency-Key": "resolve-bad-hash",
	}, map[string]any{
		"kind":               "cmd",
		"decision":           "allow",
		"expected_args_hash": "deadbeef",
	})
	if r.StatusCode != http.StatusConflict || !strings.Contains(string(b), errno.Conflict.Code) {
		t.Fatalf("wrong args_hash = %d, want 409 common.conflict (%s)", r.StatusCode, string(b))
	}

	// Valid high-risk resolution -> 200 with resumed_via="none".
	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/inbox/"+cmdItem.ID+"/resolve", env.token, map[string]string{
		"Idempotency-Key": "resolve-ok-1",
	}, map[string]any{
		"kind":               "cmd",
		"decision":           "allow",
		"remember_scope":     "once",
		"expected_args_hash": *cmdItem.ArgsHash,
		"expected_revision":  cmdItem.Revision,
		"decided_via":        "app",
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("valid resolve = %d, want 200 (%s)", r.StatusCode, string(b))
	}
	var resolved struct {
		Outcome    string `json:"outcome"`
		ResumedVia string `json:"resumed_via"`
	}
	mustUnmarshal(t, b, &resolved)
	if resolved.Outcome != "approved" || resolved.ResumedVia != "none" {
		t.Fatalf("unexpected resolve payload: %+v", resolved)
	}

	// Already resolved -> 409 collab.already_resolved.
	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/inbox/"+cmdItem.ID+"/resolve", env.token, map[string]string{
		"Idempotency-Key": "resolve-again-2",
	}, map[string]any{
		"kind":               "cmd",
		"decision":           "deny",
		"expected_args_hash": *cmdItem.ArgsHash,
	})
	if r.StatusCode != http.StatusConflict || !strings.Contains(string(b), errno.CollabAlreadyResolved.Code) {
		t.Fatalf("double resolve = %d, want 409 %s (%s)", r.StatusCode, errno.CollabAlreadyResolved.Code, string(b))
	}
}

// TestPublicRoutesOpenAPIContractAndIsolation verifies bot/folder/memory/
// work-item/inbox/ask/offer/soul public routes in canonical docs/openapi.json
// (methods, paths, path-param exclusion from requestBody, attachment Range route),
// zero /internal/ leakage, and clean multi-router coexistence.
func TestPublicRoutesOpenAPIContractAndIsolation(t *testing.T) {
	genDoc := loadOpenAPIDoc(t, filepath.Join("..", "..", "..", "..", "docs", "openapi.json"))

	// 1. Zero /internal/ leakage in docs/openapi.json.
	for p := range genDoc.Paths {
		if strings.Contains(p, "/internal/") {
			t.Fatalf("docs/openapi.json leaked internal route: %s", p)
		}
	}

	// 2. Verify all bot/folder/memory/work-item/inbox public routes exist and
	// never leak path parameters into requestBody schemas.
	matchedCount := 0
	for routePath, genOps := range genDoc.Paths {
		if !isBotDomainPublicPath(routePath) {
			continue
		}
		for method, genOp := range genOps {
			if !isHTTPMethod(method) {
				continue
			}
			matchedCount++
			assertOpenAPINoPathParamLeak(t, method, routePath, genDoc.Components.Schemas, genOp)
		}
	}
	if matchedCount == 0 {
		t.Fatal("expected public bot/work-item routes in docs/openapi.json, got 0")
	}
	for _, requiredPath := range []string{
		"/v1/bots",
		"/v1/bots/{bot_id}",
		"/v1/bot-folders",
		"/v1/inbox",
		"/v1/inbox/{item_id}/resolve",
		"/v1/items",
		"/v1/items/{item_id}",
		"/v1/items/{item_id}/attachments/{filename}",
	} {
		if _, ok := genDoc.Paths[requiredPath]; !ok {
			t.Fatalf("docs/openapi.json missing required bot domain route %s", requiredPath)
		}
	}

	// 3. Verify attachment Range endpoint is also present in docs/openapi.json.
	if ops, ok := genDoc.Paths["/v1/items/{item_id}/attachments/{filename}"]; !ok || ops["get"].OperationID == "" {
		t.Fatalf("docs/openapi.json missing GET /v1/items/{item_id}/attachments/{filename}")
	}

	// 4. Verify public routers (auth + workspace + bot) mount together cleanly
	// without route-tree conflicts and return 404 on unknown /internal/* paths.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	h := server.New(
		server.WithListener(ln),
		server.WithTransport(standard.NewTransporter),
		server.WithExitWaitTime(300*time.Millisecond),
	)
	authrouter.Register(h, &authhandler.Handler{})
	wsrouter.Register(h, &wshandler.Handler{})
	botrouter.Register(h, &bothandler.Handler{})
	go func() { _ = h.Run() }()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = h.Shutdown(ctx)
	}()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		conn, dErr := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if dErr == nil {
			_ = conn.Close()
			break
		}
		runtime.Gosched()
	}
	for _, unknownPath := range []string{"/internal/ask", "/internal/items", "/internal/memory/search", "/internal/bots/offer"} {
		resp, _ := doReq(t, http.MethodPost, "http://"+addr+unknownPath, "", nil, map[string]any{})
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("control-plane listener exposed unexpected path %s (status=%d, want 404)", unknownPath, resp.StatusCode)
		}
	}
}

type openAPIParam struct {
	In   string `json:"in"`
	Name string `json:"name"`
}

type openAPISchema struct {
	Ref        string                   `json:"$ref"`
	Properties map[string]openAPISchema `json:"properties"`
	AnyOf      []openAPISchema          `json:"anyOf"`
	OneOf      []openAPISchema          `json:"oneOf"`
}

type openAPIOperation struct {
	OperationID string         `json:"operationId"`
	Parameters  []openAPIParam `json:"parameters"`
	RequestBody *struct {
		Content map[string]struct {
			Schema openAPISchema `json:"schema"`
		} `json:"content"`
	} `json:"requestBody"`
	Responses map[string]struct {
		Content map[string]struct {
			Schema openAPISchema `json:"schema"`
		} `json:"content"`
	} `json:"responses"`
}

type openAPIDocument struct {
	Paths      map[string]map[string]openAPIOperation `json:"paths"`
	Components struct {
		Schemas map[string]openAPISchema `json:"schemas"`
	} `json:"components"`
}

func loadOpenAPIDoc(t *testing.T, path string) openAPIDocument {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var doc openAPIDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal %s: %v", path, err)
	}
	return doc
}

func isBotDomainPublicPath(p string) bool {
	return strings.HasPrefix(p, "/v1/bot-folders") ||
		strings.HasPrefix(p, "/v1/bots") ||
		strings.HasPrefix(p, "/v1/inbox") ||
		strings.HasPrefix(p, "/v1/items") ||
		(strings.HasPrefix(p, "/v1/projects/") && strings.Contains(p, "/memory"))
}

func isHTTPMethod(m string) bool {
	switch strings.ToLower(m) {
	case "get", "post", "put", "patch", "delete":
		return true
	default:
		return false
	}
}

func collectSchemaProps(schemas map[string]openAPISchema, s openAPISchema, out map[string]struct{}) {
	if s.Ref != "" {
		parts := strings.Split(s.Ref, "/")
		if target, ok := schemas[parts[len(parts)-1]]; ok {
			collectSchemaProps(schemas, target, out)
		}
	}
	for k := range s.Properties {
		out[k] = struct{}{}
	}
	for _, sub := range s.AnyOf {
		collectSchemaProps(schemas, sub, out)
	}
	for _, sub := range s.OneOf {
		collectSchemaProps(schemas, sub, out)
	}
}

func assertOpenAPINoPathParamLeak(
	t *testing.T,
	method, routePath string,
	schemas map[string]openAPISchema,
	op openAPIOperation,
) {
	t.Helper()
	if op.RequestBody == nil {
		return
	}
	bodyProps := make(map[string]struct{})
	for _, media := range op.RequestBody.Content {
		collectSchemaProps(schemas, media.Schema, bodyProps)
	}
	for _, p := range op.Parameters {
		if p.In == "path" {
			if _, leaked := bodyProps[p.Name]; leaked {
				t.Errorf("%s %s requestBody leaked path param %q in docs/openapi.json", strings.ToUpper(method), routePath, p.Name)
			}
		}
	}
}

// TestAttachmentSafeDispositionAndSVGHTMLDowngrade verifies security hardening:
// active/scriptable MIME types (.svg, .html, .xml, .js) are downgraded to
// application/octet-stream + Content-Disposition: attachment + nosniff, while
// explicitly allowlisted static media (.png, .txt) render inline safely.
func TestAttachmentSafeDispositionAndSVGHTMLDowngrade(t *testing.T) {
	env := startBotTestServer(t)
	defer env.cleanup()

	botView, err := env.bundle.Bots.Create(context.Background(), botsvc.CreateBotInput{Name: "att_xss_bot"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}
	itemView, err := env.bundle.Items.CreateItem(context.Background(), workitem.CreateInput{
		OwnerBotID: botView.ID,
		Title:      "XSS Guard Attachment Item",
	})
	if err != nil {
		t.Fatalf("CreateItem: %v", err)
	}
	itemID := itemView.ID
	itemDir := filepath.Join(env.attachmentsDir, itemID)
	if err := os.MkdirAll(itemDir, 0o750); err != nil {
		t.Fatalf("mkdir attachment dir: %v", err)
	}
	fixtures := map[string][]byte{
		"evil.svg":  []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
		"evil.html": []byte(`<!doctype html><script>alert(1)</script>`),
		"evil.xml":  []byte(`<?xml version="1.0"?><root/>`),
		"evil.js":   []byte(`alert("xss");`),
		"photo.png": {0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00},
		"notes.txt": []byte("plain text note"),
	}
	for name, content := range fixtures {
		if err := os.WriteFile(filepath.Join(itemDir, name), content, 0o600); err != nil {
			t.Fatalf("write fixture %s: %v", name, err)
		}
	}

	cases := []struct {
		name     string
		wantCT   string
		wantDisp string
	}{
		{name: "evil.svg", wantCT: "application/octet-stream", wantDisp: `attachment; filename="evil.svg"`},
		{name: "evil.html", wantCT: "application/octet-stream", wantDisp: `attachment; filename="evil.html"`},
		{name: "evil.xml", wantCT: "application/octet-stream", wantDisp: `attachment; filename="evil.xml"`},
		{name: "evil.js", wantCT: "application/octet-stream", wantDisp: `attachment; filename="evil.js"`},
		{name: "photo.png", wantCT: "image/png", wantDisp: `inline; filename="photo.png"`},
		{name: "notes.txt", wantCT: "text/plain; charset=utf-8", wantDisp: `inline; filename="notes.txt"`},
	}
	for _, tc := range cases {
		r, _ := doReq(t, http.MethodGet, env.baseURL+"/v1/items/"+itemID+"/attachments/"+tc.name, env.token, nil, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", tc.name, r.StatusCode)
		}
		if gotCT := r.Header.Get("Content-Type"); gotCT != tc.wantCT {
			t.Fatalf("%s Content-Type = %q, want %q", tc.name, gotCT, tc.wantCT)
		}
		if gotDisp := r.Header.Get("Content-Disposition"); gotDisp != tc.wantDisp {
			t.Fatalf("%s Content-Disposition = %q, want %q", tc.name, gotDisp, tc.wantDisp)
		}
		if gotNoSniff := r.Header.Get("X-Content-Type-Options"); gotNoSniff != "nosniff" {
			t.Fatalf("%s X-Content-Type-Options = %q, want nosniff", tc.name, gotNoSniff)
		}
	}
}

// TestCreateBotPreservesEnabledPausedMuted verifies that POST /v1/bots
// persists explicit enabled/paused/muted booleans while preserving defaults
// (enabled=true, paused=false, muted=false) when omitted.
func TestCreateBotPreservesEnabledPausedMuted(t *testing.T) {
	env := startBotTestServer(t)
	defer env.cleanup()

	r, b := doReq(t, http.MethodPost, env.baseURL+"/v1/bots", env.token, nil, map[string]any{
		"name":    "quiet_bot",
		"enabled": false,
		"paused":  true,
		"muted":   true,
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots quiet_bot = %d, want 201 (%s)", r.StatusCode, string(b))
	}
	var created botsvc.View
	mustUnmarshal(t, b, &created)
	if created.Enabled || !created.Paused || !created.Muted {
		t.Fatalf("quiet_bot flags = enabled:%v paused:%v muted:%v, want false/true/true", created.Enabled, created.Paused, created.Muted)
	}

	r, b = doReq(t, http.MethodGet, env.baseURL+"/v1/bots/"+created.ID, env.token, nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/bots/%s = %d (%s)", created.ID, r.StatusCode, string(b))
	}
	var fetched botsvc.DetailView
	mustUnmarshal(t, b, &fetched)
	if fetched.Enabled || !fetched.Paused || !fetched.Muted {
		t.Fatalf("persisted quiet_bot flags = enabled:%v paused:%v muted:%v, want false/true/true", fetched.Enabled, fetched.Paused, fetched.Muted)
	}

	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/bots", env.token, nil, map[string]any{
		"name": "default_bot",
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots default_bot = %d, want 201 (%s)", r.StatusCode, string(b))
	}
	var def botsvc.View
	mustUnmarshal(t, b, &def)
	if !def.Enabled || def.Paused || def.Muted {
		t.Fatalf("default_bot flags = enabled:%v paused:%v muted:%v, want true/false/false", def.Enabled, def.Paused, def.Muted)
	}

	// Strongly typed config structs bind cleanly via IDL DTOs without map[string]any.
	r, b = doReq(t, http.MethodPost, env.baseURL+"/v1/bots", env.token, nil, map[string]any{
		"name": "typed_cfg_bot",
		"patrol_config": map[string]any{
			"enabled": true, "every_sec": 300, "precheck_cmd": "git status -s",
		},
		"mem_tidy_config": map[string]any{
			"enabled": true, "cron": "0 3 * * *", "stale_days": 14,
		},
		"notify_prefs": map[string]any{
			"ask": true, "done": false, "fail": true,
		},
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots typed_cfg_bot = %d, want 201 (%s)", r.StatusCode, string(b))
	}
	var typed botsvc.View
	mustUnmarshal(t, b, &typed)
	if typed.PatrolConfig != botsvc.DefaultPatrolConfig() ||
		typed.MemTidyConfig.Cron != "0 3 * * *" ||
		typed.NotifyPrefs.Done ||
		!typed.NotifyPrefs.Fail {
		t.Fatalf("typed config roundtrip mismatch: patrol=%+v tidy=%+v notify=%+v",
			typed.PatrolConfig, typed.MemTidyConfig, typed.NotifyPrefs)
	}
}

// TestPutMemoryTopicLengthValidation verifies P2: PUT bot/project memory topic
// enforces description (1..120 runes) and body (1..8000 runes) bounds.
func TestPutMemoryTopicLengthValidation(t *testing.T) {
	env := startBotTestServer(t)
	defer env.cleanup()

	seedTestProject(t, env.bundle, "proj_memlen", "memlen", t.TempDir())
	botView, err := env.bundle.Bots.Create(context.Background(), botsvc.CreateBotInput{Name: "memlen_bot"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}

	targets := []string{
		env.baseURL + "/v1/bots/" + botView.ID + "/memory/limits",
		env.baseURL + "/v1/projects/proj_memlen/memory/limits",
	}
	invalidPayloads := []map[string]any{
		{"description": "", "type": "reference", "body": "valid"},
		{"description": strings.Repeat("d", 121), "type": "reference", "body": "valid"},
		{"description": "valid", "type": "reference", "body": "   "},
		{"description": "valid", "type": "reference", "body": strings.Repeat("b", 8001)},
	}
	for _, url := range targets {
		for _, payload := range invalidPayloads {
			r, b := doReq(t, http.MethodPut, url, env.token, nil, payload)
			if r.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("PUT %s invalid payload got %d, want 422 (%s)", url, r.StatusCode, string(b))
			}
		}
		r, b := doReq(t, http.MethodPut, url, env.token, nil, map[string]any{
			"description": strings.Repeat("d", 120),
			"type":        "reference",
			"body":        strings.Repeat("b", 8000),
		})
		if r.StatusCode != http.StatusOK {
			t.Fatalf("PUT %s boundary valid payload got %d, want 200 (%s)", url, r.StatusCode, string(b))
		}
	}
}

// TestInboxHighRiskBrowserWriteAndComputerForegroundRememberScope verifies that
// browser_write and computer_foreground approvals accept omitted, empty, or
// "once" remember_scope while strictly rejecting persistent scopes ("session",
// "project", "always") and explicit null with 422 VALIDATION_ERROR.
func TestInboxHighRiskBrowserWriteAndComputerForegroundRememberScope(t *testing.T) {
	env := startBotTestServer(t)
	defer env.cleanup()

	botView, err := env.bundle.Bots.Create(context.Background(), botsvc.CreateBotInput{Name: "risk_scope_bot"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}

	kinds := []struct {
		kind    inbox.Kind
		payload json.RawMessage
	}{
		{
			kind:    inbox.KindBrowserWrite,
			payload: json.RawMessage(`{"browser_tab_id":"btab_1","origin":"https://example.com","action_summary":"Click submit","action_args":{"selector":"#submit"}}`),
		},
		{
			kind:    inbox.KindComputerForeground,
			payload: json.RawMessage(`{"app_name":"Safari","bundle_id":"com.apple.Safari","action_summary":"Bring window to front","action_args":{}}`),
		},
	}

	newItem := func(k inbox.Kind, payload json.RawMessage) *inbox.ItemView {
		t.Helper()
		item, cErr := env.bundle.Inbox.CreateItem(context.Background(), inbox.CreateItemInput{
			Kind:    k,
			BotID:   botView.ID,
			Title:   "High-risk approval " + string(k),
			Summary: "Needs confirmation",
			Payload: payload,
		})
		if cErr != nil {
			t.Fatalf("CreateItem(%s): %v", k, cErr)
		}
		return item
	}

	for _, entry := range kinds {
		// 1. Reject persistent scopes and explicit null with 422 VALIDATION_ERROR.
		item := newItem(entry.kind, entry.payload)
		for idx, badScope := range []any{"session", "always", "project", nil} {
			body := map[string]any{
				"kind":               string(entry.kind),
				"decision":           "allow",
				"remember_scope":     badScope,
				"expected_args_hash": *item.ArgsHash,
				"expected_revision":  item.Revision,
				"decided_via":        "app",
			}
			r, b := doReq(t, http.MethodPost, env.baseURL+"/v1/inbox/"+item.ID+"/resolve", env.token, map[string]string{
				"Idempotency-Key": "reject-" + string(entry.kind) + "-" + string(rune('a'+idx)),
			}, body)
			if r.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("%s remember_scope=%v: got %d, want 422 (%s)", entry.kind, badScope, r.StatusCode, string(b))
			}
		}

		// 2. Accept omitted remember_scope (allow & deny), empty "", and "once".
		validCases := []struct {
			name     string
			decision string
			wantOut  string
			hasScope bool
			scope    string
		}{
			{name: "omitted_allow", decision: "allow", wantOut: "approved", hasScope: false},
			{name: "omitted_deny", decision: "deny", wantOut: "denied", hasScope: false},
			{name: "empty_scope_allow", decision: "allow", wantOut: "approved", hasScope: true, scope: ""},
			{name: "once_scope_allow", decision: "allow", wantOut: "approved", hasScope: true, scope: "once"},
			{name: "once_scope_deny", decision: "deny", wantOut: "denied", hasScope: true, scope: "once"},
		}
		for _, tc := range validCases {
			it := newItem(entry.kind, entry.payload)
			body := map[string]any{
				"kind":               string(entry.kind),
				"decision":           tc.decision,
				"expected_args_hash": *it.ArgsHash,
				"expected_revision":  it.Revision,
				"decided_via":        "app",
			}
			if tc.hasScope {
				body["remember_scope"] = tc.scope
			}
			r, b := doReq(t, http.MethodPost, env.baseURL+"/v1/inbox/"+it.ID+"/resolve", env.token, map[string]string{
				"Idempotency-Key": "ok-" + string(entry.kind) + "-" + tc.name,
			}, body)
			if r.StatusCode != http.StatusOK {
				t.Fatalf("%s/%s: got %d, want 200 (%s)", entry.kind, tc.name, r.StatusCode, string(b))
			}
			var resolved struct {
				Outcome string `json:"outcome"`
			}
			mustUnmarshal(t, b, &resolved)
			if resolved.Outcome != tc.wantOut {
				t.Fatalf("%s/%s: outcome=%q want %q", entry.kind, tc.name, resolved.Outcome, tc.wantOut)
			}
		}
	}
}

func TestResolveInboxBotOfferFailsClosedWithoutResolver(t *testing.T) {
	env := startBotTestServer(t)
	ctx := context.Background()

	b, err := env.bundle.Bots.Create(ctx, botsvc.CreateBotInput{Name: "OfferFailClosedBot"})
	if err != nil {
		t.Fatalf("create bot: %v", err)
	}
	payload := json.RawMessage(`{"offer_id":"offer_failclosed_1","proposer_bot_id":"` + b.ID + `","proposer_bot_name":"OfferFailClosedBot","proposal":{"name":"GhostBot","role":"Must not approve without resolver"}}`)
	item, err := env.bundle.Inbox.CreateItem(ctx, inbox.CreateItemInput{
		ID:        "offer_failclosed_1",
		Kind:      inbox.KindBotOffer,
		BotID:     b.ID,
		SessionID: b.HomeSessionID,
		Title:     "Create Bot GhostBot",
		Payload:   payload,
	})
	if err != nil {
		t.Fatalf("CreateItem bot_offer: %v", err)
	}

	// Handler without OfferResolver attached MUST fail closed with 503 ServiceUnavailable
	// rather than falling through to generic h.inbox.Resolve.
	r, body := doReq(t, http.MethodPost, env.baseURL+"/v1/inbox/"+item.ID+"/resolve", env.token, nil, map[string]any{
		"kind":   "bot_offer",
		"action": "accept",
	})
	if r.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 ServiceUnavailable when botOffers resolver is nil, got %d (%s)", r.StatusCode, string(body))
	}
	after, err := env.bundle.Inbox.GetItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetItem after fail-closed: %v", err)
	}
	if after.State != inbox.StatePending {
		t.Fatalf("expected bot_offer item to remain pending after 503, got %q", after.State)
	}
}
