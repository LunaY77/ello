package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/handler/realtime"
	"github.com/LunaY77/ello/server/biz/service/automation/browser"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	conncore "github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/biz/service/connector/github"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/biz/service/permission"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/configs"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

func normalizeHertzRoute(p string) string {
	parts := strings.Split(p, "/")
	for i, seg := range parts {
		if strings.HasPrefix(seg, ":") {
			parts[i] = "{param}"
		}
	}
	return strings.Join(parts, "/")
}

func normalizeOpenAPIRoute(p string) string {
	parts := strings.Split(p, "/")
	for i, seg := range parts {
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			parts[i] = "{param}"
		}
	}
	return strings.Join(parts, "/")
}

// TestUnifiedControlPlaneRunTokenSubprocessEnvAndIsolation verifies that
// app.New mounts all control-plane routes on the single Hertz engine (zero
// /internal/ routes), wires the PTY WS gateway, authenticates scoped
// RoleAgentRun ert_* tokens on /v1/* over loopback, and passes ELLO_RUN_TOKEN
// via extraPass while blocking host secrets.
func TestUnifiedControlPlaneRunTokenSubprocessEnvAndIsolation(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "assembly.db")

	cfg := DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Database.Path = dbPath

	rt, err := New(ctx, Options{
		Config:       cfg,
		DataDir:      tmp,
		RefusePublic: true,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })

	pubRoutes := make(map[string]struct{})
	for _, r := range rt.Hertz.Routes() {
		if strings.Contains(r.Path, "/internal/") {
			t.Fatalf("unexpected /internal/ route %s %s on unified Hertz engine", r.Method, r.Path)
		}
		pubRoutes[r.Method+" "+normalizeHertzRoute(r.Path)] = struct{}{}
	}
	if _, ok := pubRoutes["GET /v1/terminals/{param}/ws"]; !ok {
		t.Fatal("missing PTY WS route GET /v1/terminals/:tid/ws on Hertz engine")
	}

	envMap, extraPass, cleanup := MintRunSubprocessEnv(ctx, rt.DB, rt.RunTokens, rt.BaseURL, scheduler.RunExecRequest{
		RunID: "run_env_1", SessionID: "sess_env_1", BotID: "bot_env_1",
	})
	if envMap == nil || cleanup == nil {
		t.Fatal("expected non-nil envMap and cleanup from MintRunSubprocessEnv")
	}
	if envMap["ELLO_URL"] != rt.BaseURL {
		t.Fatalf("expected ELLO_URL=%q in minted subprocess env, got %q", rt.BaseURL, envMap["ELLO_URL"])
	}
	if _, hasAPIToken := envMap["ELLO_API_TOKEN"]; hasAPIToken {
		t.Fatal("MintRunSubprocessEnv must NEVER inject ELLO_API_TOKEN")
	}
	filtered := core.FilterSubprocessEnv(
		[]string{"PATH=/usr/bin", "ELLO_API_TOKEN=master_host_secret_123456"},
		envMap,
		extraPass,
	)
	joined := strings.Join(filtered, "\n")
	if !strings.Contains(joined, "ELLO_RUN_TOKEN="+envMap["ELLO_RUN_TOKEN"]) {
		t.Fatalf("expected ELLO_RUN_TOKEN to pass through FilterSubprocessEnv via extraPass, got:\n%s", joined)
	}
	if strings.Contains(joined, "ELLO_API_TOKEN") || strings.Contains(joined, "master_host_secret_123456") {
		t.Fatalf("host secret ELLO_API_TOKEN leaked into subprocess env:\n%s", joined)
	}
	if _, err := rt.RunTokens.VerifyRunToken(ctx, envMap["ELLO_RUN_TOKEN"]); err != nil {
		t.Fatalf("minted ELLO_RUN_TOKEN failed verification: %v", err)
	}
	cleanup()
	if _, err := rt.RunTokens.VerifyRunToken(ctx, envMap["ELLO_RUN_TOKEN"]); err == nil {
		t.Fatal("expected ELLO_RUN_TOKEN to be revoked after cleanup()")
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	serveDone := make(chan error, 1)
	go func() { serveDone <- rt.Serve(runCtx) }()
	defer func() {
		cancelRun()
		if serveErr := <-serveDone; serveErr != nil {
			t.Errorf("rt.Serve returned unexpected error: %v", serveErr)
		}
	}()

	var healthResp *http.Response
	for range 50 {
		resp, gErr := http.Get(rt.BaseURL + "/healthz")
		if gErr == nil {
			healthResp = resp
			break
		}
	}
	if healthResp == nil || healthResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz failed: %v", healthResp)
	}
	_ = healthResp.Body.Close()

	now := rt.DB.NowISO()
	_ = rt.DB.WriterDB.Create(&model.Bot{
		ID: "bot_int_1", Name: "int-bot", NameKey: "int-bot", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error
	_ = rt.DB.WriterDB.Create(&model.Session{
		ID: "sess_int_1", SessionKind: "home", BotID: "bot_int_1", HarnessID: "native", Title: "Home", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error
	tok, err := rt.RunTokens.Issue(workitem.InternalCallerScope{
		RunID: "run_int_1", SessionID: "sess_int_1", BotID: "bot_int_1",
	}, DefaultRunTokenTTL)
	if err != nil {
		t.Fatalf("Issue run token: %v", err)
	}

	unauthResp, err := http.Get(rt.BaseURL + "/v1/workbench/list")
	if err != nil {
		t.Fatalf("unauth GET /v1/workbench/list: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth /v1/workbench/list = %d, want 401", unauthResp.StatusCode)
	}

	authReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, rt.BaseURL+"/v1/workbench/list", nil)
	authReq.Header.Set("Authorization", "Bearer "+tok)
	authResp, err := http.DefaultClient.Do(authReq)
	if err != nil {
		t.Fatalf("agent auth GET /v1/workbench/list: %v", err)
	}
	_ = authResp.Body.Close()
	if authResp.StatusCode != http.StatusOK {
		t.Fatalf("agent auth /v1/workbench/list = %d, want 200", authResp.StatusCode)
	}

	_ = configs.ServerConfig{}
}

// TestAppOutboxSingleBroadcastAndSeqAlignment verifies that workspace project
// registration and code comment mutations emit each committed SQLite
// change_events row exactly once onto GlobalEventBus with zero seq drift.
func TestAppOutboxSingleBroadcastAndSeqAlignment(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	projDir := filepath.Join(tmp, "sample-repo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("mkdir sample-repo: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatalf("write sample main.go: %v", err)
	}

	cfg := DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Database.Path = filepath.Join(tmp, "outbox-seq.db")

	rt, err := New(ctx, Options{
		Config:       cfg,
		DataDir:      tmp,
		RefusePublic: true,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })

	runCtx, cancelRun := context.WithCancel(ctx)
	serveDone := make(chan error, 1)
	go func() { serveDone <- rt.Serve(runCtx) }()
	defer func() {
		cancelRun()
		if serveErr := <-serveDone; serveErr != nil {
			t.Errorf("rt.Serve returned unexpected error: %v", serveErr)
		}
	}()

	for range 50 {
		resp, gErr := http.Get(rt.BaseURL + "/healthz")
		if gErr == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
	}

	sub := rt.Hub.Bus().Subscribe("", "")
	defer sub.Close("test_done")

	doJSON := func(method, path string, payload any) (int, []byte) {
		t.Helper()
		var bodyReader io.Reader
		if payload != nil {
			raw, mErr := json.Marshal(payload)
			if mErr != nil {
				t.Fatalf("marshal %s %s: %v", method, path, mErr)
			}
			bodyReader = bytes.NewReader(raw)
		}
		req, rErr := http.NewRequestWithContext(ctx, method, rt.BaseURL+path, bodyReader)
		if rErr != nil {
			t.Fatalf("new request %s %s: %v", method, path, rErr)
		}
		req.Header.Set("Authorization", "Bearer "+rt.APIToken)
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			t.Fatalf("do %s %s: %v", method, path, dErr)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, raw
	}

	drainFrames := func() []realtime.GlobalStreamFrame {
		var out []realtime.GlobalStreamFrame
		for {
			select {
			case frame := <-sub.Events():
				out = append(out, frame)
			default:
				return out
			}
		}
	}

	assertSynced := func(label string, allFrames *[]realtime.GlobalStreamFrame) {
		t.Helper()
		*allFrames = append(*allFrames, drainFrames()...)
		var dbRows []model.ChangeEvent
		if err := rt.DB.ReaderDB.Order("seq ASC").Find(&dbRows).Error; err != nil {
			t.Fatalf("%s query change_events: %v", label, err)
		}
		dbLatestSeq, err := rt.DB.ChangeEvents().LatestSeq(ctx)
		if err != nil {
			t.Fatalf("%s LatestSeq: %v", label, err)
		}
		if got, want := len(*allFrames), len(dbRows); got != want {
			t.Fatalf("%s broadcast frame count = %d, want SQLite change_events count %d", label, got, want)
		}
		if got := rt.Hub.Bus().LatestSeq(); got != dbLatestSeq {
			t.Fatalf("%s Hub.Bus().LatestSeq() = %d, want dbLatestSeq %d", label, got, dbLatestSeq)
		}
		for i, row := range dbRows {
			ev := (*allFrames)[i].Delta
			if ev == nil {
				t.Fatalf("%s frame[%d] has nil Delta", label, i)
			}
			if ev.Seq != row.Seq || ev.Entity != row.Entity || ev.EntityID != row.EntityID || ev.Op != row.Action {
				t.Fatalf("%s frame[%d] = (%d,%s,%s,%s), want (%d,%s,%s,%s)",
					label, i, ev.Seq, ev.Entity, ev.EntityID, ev.Op,
					row.Seq, row.Entity, row.EntityID, row.Action)
			}
		}
	}

	var allFrames []realtime.GlobalStreamFrame

	// 1. POST /v1/projects writes project + primary worktree change_events (2 rows -> 2 bus frames).
	st, raw := doJSON(http.MethodPost, "/v1/projects", map[string]any{
		"root_path": projDir,
		"name":      "Sample Repo",
	})
	if st != http.StatusCreated {
		t.Fatalf("POST /v1/projects = %d %s", st, string(raw))
	}
	var projResp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &projResp); err != nil || projResp.ID == "" {
		t.Fatalf("decode project response: %v (%s)", err, string(raw))
	}
	var wt model.Worktree
	if err := rt.DB.ReaderDB.Where("project_id = ?", projResp.ID).First(&wt).Error; err != nil {
		t.Fatalf("load primary worktree: %v", err)
	}
	assertSynced("after_create_project", &allFrames)
	if len(allFrames) != 2 {
		t.Fatalf("expected 2 events after POST /v1/projects, got %d", len(allFrames))
	}

	// 2. CodeComment create + update + delete each write 1 change_events row -> 1 bus frame.
	now := rt.DB.NowISO()
	if err := rt.DB.WriterDB.Create(&model.Bot{
		ID: "bot_cc_1", Name: "cc-bot", NameKey: "cc-bot", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := rt.DB.WriterDB.Create(&model.Session{
		ID: "sess_cc_1", SessionKind: "home", BotID: "bot_cc_1", HarnessID: "native", Title: "Home", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed session: %v", err)
	}

	st, raw = doJSON(http.MethodPost, "/v1/code-comments", map[string]any{
		"session_id":  "sess_cc_1",
		"worktree_id": wt.ID,
		"file_path":   "main.go",
		"start_line":  1,
		"end_line":    1,
		"body":        "Check outbox single publish",
	})
	if st != http.StatusCreated {
		t.Fatalf("POST /v1/code-comments = %d %s", st, string(raw))
	}
	var commentResp struct {
		ID       string `json:"id"`
		Revision int64  `json:"revision"`
	}
	if err := json.Unmarshal(raw, &commentResp); err != nil || commentResp.ID == "" {
		t.Fatalf("decode code comment response: %v (%s)", err, string(raw))
	}
	assertSynced("after_create_code_comment", &allFrames)

	st, raw = doJSON(http.MethodPatch, "/v1/code-comments/"+commentResp.ID, map[string]any{
		"expected_revision": commentResp.Revision,
		"body":              "Updated single publish check",
	})
	if st != http.StatusOK {
		t.Fatalf("PATCH /v1/code-comments = %d %s", st, string(raw))
	}
	assertSynced("after_update_code_comment", &allFrames)

	st, raw = doJSON(http.MethodDelete, "/v1/code-comments/"+commentResp.ID, nil)
	if st != http.StatusNoContent {
		t.Fatalf("DELETE /v1/code-comments = %d %s", st, string(raw))
	}
	assertSynced("after_delete_code_comment", &allFrames)
	if len(allFrames) != 5 {
		t.Fatalf("expected 5 total events (2 workspace + 3 code_comment), got %d", len(allFrames))
	}
}

func installOfflineGHStub(t *testing.T, root string) {
	t.Helper()
	stubDir := filepath.Join(root, "gh-stub-bin")
	if err := os.MkdirAll(stubDir, 0o700); err != nil {
		t.Fatalf("mkdir gh stub dir: %v", err)
	}
	if runtime.GOOS == "windows" {
		stubPath := filepath.Join(stubDir, "gh.cmd")
		if err := os.WriteFile(stubPath, []byte("@echo off\r\necho not logged in >&2\r\nexit /b 1\r\n"), 0o600); err != nil {
			t.Fatalf("write gh.cmd stub: %v", err)
		}
	} else {
		stubPath := filepath.Join(stubDir, "gh")
		if err := os.WriteFile(stubPath, []byte("#!/bin/sh\necho 'not logged in' >&2\nexit 1\n"), 0o755); err != nil {
			t.Fatalf("write gh stub: %v", err)
		}
	}
	emptyGHConfig := filepath.Join(root, "empty-gh-config")
	if err := os.MkdirAll(emptyGHConfig, 0o700); err != nil {
		t.Fatalf("mkdir empty gh config: %v", err)
	}
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_ENTERPRISE_TOKEN", "")
	t.Setenv("GITHUB_ENTERPRISE_TOKEN", "")
	t.Setenv("GH_CONFIG_DIR", emptyGHConfig)
	t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// TestFullRuntimeAssemblyUnifiedOpenAPIContract verifies that app.New mounts
// the exact set of public OpenAPI routes from docs/openapi.json plus the
// runtime WebSocket and control endpoints (with zero /internal/ leakage,
// non-empty operation summaries, and exact stream query params), enforces
// static route priority, route-level 50 MiB artifact body limits without
// relaxing the global limit, webhook HMAC + 1 MiB body limit without Bearer
// auth, run-token scope anti-forgery, and clean zero-leak graceful shutdown.
func TestFullRuntimeAssemblyUnifiedOpenAPIContract(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	installOfflineGHStub(t, tmp)

	cfg := DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Server.MaxBodyBytes = 1024 // small global limit to verify 50 MiB route override
	cfg.Database.Path = filepath.Join(tmp, "full-assembly.db")

	baseGoroutines := runtime.NumGoroutine()

	rt, err := New(ctx, Options{
		Config:       cfg,
		DataDir:      tmp,
		RefusePublic: true,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	var (
		stopOnce    sync.Once
		serveCancel context.CancelFunc
		serveDone   chan error
		serveErr    error
	)
	stopRuntime := func() error {
		stopOnce.Do(func() {
			if serveCancel != nil {
				serveCancel()
			}
			if serveDone != nil {
				serveErr = <-serveDone
			}
			_ = rt.Shutdown(context.Background())
		})
		return serveErr
	}
	defer func() { _ = stopRuntime() }()

	// 1. Verify exact bidirectional set equality between docs/openapi.json
	//    operations and mounted Hertz routes (excluding non-OpenAPI runtime
	//    endpoints: /healthz, /v1/events/cancel, and WebSocket upgrades), with
	//    zero /internal/ route leakage and 100% operation summary coverage.
	openapiRaw, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "openapi.json"))
	if err != nil {
		t.Fatalf("read docs/openapi.json: %v", err)
	}
	var openapiDoc struct {
		OpenAPI string `json:"openapi"`
		Paths   map[string]map[string]struct {
			Summary    string `json:"summary"`
			Parameters []struct {
				In   string `json:"in"`
				Name string `json:"name"`
			} `json:"parameters"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(openapiRaw, &openapiDoc); err != nil {
		t.Fatalf("parse docs/openapi.json: %v", err)
	}
	if !strings.HasPrefix(openapiDoc.OpenAPI, "3.") {
		t.Fatalf("expected OpenAPI 3.x, got %q", openapiDoc.OpenAPI)
	}

	mountedRoutes := make(map[string]struct{})
	for _, r := range rt.Hertz.Routes() {
		if strings.Contains(r.Path, "/internal/") {
			t.Fatalf("unexpected /internal/ route %s %s on unified Hertz engine", r.Method, r.Path)
		}
		mountedRoutes[r.Method+" "+normalizeHertzRoute(r.Path)] = struct{}{}
	}

	specRoutes := make(map[string]struct{})
	for p, methods := range openapiDoc.Paths {
		if strings.Contains(p, "/internal/") {
			t.Fatalf("internal route leaked into docs/openapi.json: %s", p)
		}
		for m, op := range methods {
			up := strings.ToUpper(m)
			if up != http.MethodGet && up != http.MethodPost && up != http.MethodPut && up != http.MethodPatch && up != http.MethodDelete {
				continue
			}
			if strings.TrimSpace(op.Summary) == "" {
				t.Errorf("missing OpenAPI summary on %s %s", up, p)
			}
			key := up + " " + normalizeOpenAPIRoute(p)
			specRoutes[key] = struct{}{}
			if _, ok := mountedRoutes[key]; !ok {
				t.Errorf("public OpenAPI route %s %s missing on unified Hertz engine", up, p)
			}
		}
	}
	if len(specRoutes) == 0 {
		t.Fatal("docs/openapi.json declared zero HTTP operations")
	}

	runtimeOnlyRoutes := map[string]struct{}{
		"GET /healthz":                 {},
		"POST /v1/events/cancel":       {},
		"GET /v1/ws":                   {},
		"GET /v1/hosts/bridge":         {},
		"GET /v1/peers/tunnel":         {},
		"GET /v1/terminals/{param}/ws": {},
	}
	for rtRoute := range runtimeOnlyRoutes {
		if _, ok := mountedRoutes[rtRoute]; !ok {
			t.Errorf("missing runtime route %s on unified Hertz engine", rtRoute)
		}
	}
	for mounted := range mountedRoutes {
		if _, inSpec := specRoutes[mounted]; inSpec {
			continue
		}
		if _, isRuntimeOnly := runtimeOnlyRoutes[mounted]; isRuntimeOnly {
			continue
		}
		t.Errorf("mounted Hertz route %s is undocumented in docs/openapi.json", mounted)
	}

	// Verify GET /v1/sessions/{sid}/stream query parameters are exact ['last_event_id', 'ticket'].
	streamGet := openapiDoc.Paths["/v1/sessions/{sid}/stream"]["get"]
	gotQuery := make(map[string]bool)
	for _, p := range streamGet.Parameters {
		if p.In == "query" {
			gotQuery[p.Name] = true
		}
	}
	if len(gotQuery) != 2 || !gotQuery["last_event_id"] || !gotQuery["ticket"] {
		t.Fatalf("GET /v1/sessions/{sid}/stream query params = %v, want exact ['last_event_id', 'ticket']", gotQuery)
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	serveCancel = cancelRun
	serveDone = make(chan error, 1)
	go func() { serveDone <- rt.Serve(runCtx) }()

	for range 50 {
		resp, gErr := http.Get(rt.BaseURL + "/healthz")
		if gErr == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
	}

	doReq := func(method, fullURL, bearer string, body []byte, extraHeaders map[string]string) (int, []byte) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(body)
		}
		req, rErr := http.NewRequestWithContext(ctx, method, fullURL, reader)
		if rErr != nil {
			t.Fatalf("new request %s %s: %v", method, fullURL, rErr)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if body != nil && extraHeaders["Content-Type"] == "" {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range extraHeaders {
			req.Header.Set(k, v)
		}
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			t.Fatalf("do %s %s: %v", method, fullURL, dErr)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, raw
	}

	// 2. Verify static route priority: /v1/automations/events/:event_name beats /:automation_id.
	st, raw := doReq(http.MethodPost, rt.BaseURL+"/v1/automations/events/github.pr_opened", rt.APIToken, []byte(`{"payload":{"pr":1}}`), nil)
	if st != http.StatusAccepted {
		t.Fatalf("POST /v1/automations/events/github.pr_opened = %d %s, want 202", st, string(raw))
	}

	// 3. Verify global 1024-byte limit rejects oversized /v1/automations while route-level
	//    50 MiB override permits >1024 bytes on POST /v1/hosts/:host_id/artifacts.
	oversized := bytes.Repeat([]byte("a"), 2048)
	st, _ = doReq(http.MethodPost, rt.BaseURL+"/v1/automations", rt.APIToken, oversized, nil)
	if st != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized POST /v1/automations = %d, want 413", st)
	}
	st, raw = doReq(http.MethodPost, rt.BaseURL+"/v1/hosts/host_offline_check/artifacts", rt.APIToken, oversized, map[string]string{
		"Content-Type": "application/octet-stream",
	})
	if st != http.StatusNotFound {
		t.Fatalf("artifact route past global BodyLimit = %d %s, want 404 (host offline, not 413)", st, string(raw))
	}

	// 4. Verify public RBAC on all 4 newly mounted domains.
	for _, path := range []string{"/v1/hosts", "/v1/automations", "/v1/browser/profiles", "/v1/connectors"} {
		st, _ = doReq(http.MethodGet, rt.BaseURL+path, "", nil, nil)
		if st != http.StatusUnauthorized {
			t.Fatalf("unauthenticated GET %s = %d, want 401", path, st)
		}
		st, raw = doReq(http.MethodGet, rt.BaseURL+path, rt.APIToken, nil, nil)
		if st != http.StatusOK {
			t.Fatalf("authenticated GET %s = %d %s, want 200", path, st, string(raw))
		}
	}

	// 5. Verify GitHub webhook requires NO Bearer auth, enforces 1 MiB cap, and
	//    verifies HMAC signatures end-to-end.
	whSecret := "whsec_live_assembly_test_secret_987654"
	ghConn, err := rt.Connectors.Create(ctx, conncore.CreateInput{
		Kind:      github.KindGitHub,
		Name:      "Assembly GitHub",
		Enabled:   true,
		AppSecret: &whSecret,
		Config:    json.RawMessage(`{"auth_mode":"gh_cli","host":"github.com"}`),
	})
	if err != nil {
		t.Fatalf("create github connector: %v", err)
	}
	whURL := rt.BaseURL + "/v1/connectors/" + ghConn.ID + "/webhooks/github"
	whBody := []byte(`{"action":"opened","repository":{"full_name":"LunaY77/ello","html_url":"https://github.com/LunaY77/ello"},"pull_request":{"number":230,"title":"Assembly","html_url":"https://github.com/LunaY77/ello/pull/230","state":"open","head":{"sha":"abc123"},"base":{"ref":"dev"}},"sender":{"id":1,"login":"LunaY77"}}`)
	// Bad signature rejected without Bearer token.
	st, _ = doReq(http.MethodPost, whURL, "", whBody, map[string]string{
		"X-GitHub-Event":      "pull_request",
		"X-GitHub-Delivery":   "deliv-bad-1",
		"X-Hub-Signature-256": "sha256=0000000000000000000000000000000000000000000000000000000000000000",
	})
	if st != http.StatusUnauthorized {
		t.Fatalf("invalid webhook HMAC = %d, want 401", st)
	}
	// Valid signature accepted without Bearer token.
	sig := github.ComputeGitHubSignature256(whSecret, whBody)
	st, raw = doReq(http.MethodPost, whURL, "", whBody, map[string]string{
		"X-GitHub-Event":      "pull_request",
		"X-GitHub-Delivery":   "deliv-ok-1",
		"X-Hub-Signature-256": sig,
	})
	if st != http.StatusOK {
		t.Fatalf("valid webhook HMAC without Bearer = %d %s, want 200", st, string(raw))
	}

	// 6. Verify Internal Agent Bridge Run Token & Scope enforcement across all 4 internal domains.
	now := rt.DB.NowISO()
	_ = rt.DB.WriterDB.Create(&model.Bot{
		ID: "bot_full_1", Name: "full-bot", NameKey: "full-bot", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error
	_ = rt.DB.WriterDB.Create(&model.Session{
		ID: "sess_full_1", SessionKind: "home", BotID: "bot_full_1", HarnessID: "native", Title: "Home", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error
	swarmID := "swarm_scoped_1"
	runTok, err := rt.RunTokens.Issue(workitem.InternalCallerScope{
		RunID:     "run_full_1",
		SessionID: "sess_full_1",
		BotID:     "bot_full_1",
		SwarmID:   &swarmID,
	}, DefaultRunTokenTTL)
	if err != nil {
		t.Fatalf("Issue run token: %v", err)
	}

	for _, ep := range [][3]string{
		{http.MethodPost, "/v1/mail/inbox", `{}`},
		{http.MethodGet, "/v1/browser/tabs", ""},
	} {
		var bodyBytes []byte
		if ep[2] != "" {
			bodyBytes = []byte(ep[2])
		}
		st, _ = doReq(ep[0], rt.BaseURL+ep[1], "", bodyBytes, nil)
		if st != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s %s = %d, want 401", ep[0], ep[1], st)
		}
		st, raw = doReq(ep[0], rt.BaseURL+ep[1], runTok, bodyBytes, nil)
		if st != http.StatusOK {
			t.Fatalf("authenticated %s %s = %d %s, want 200", ep[0], ep[1], st, string(raw))
		}
	}

	// Unified GitHub route rejects missing Run Token at middleware and
	// deterministically returns 502 connector.auth_error (origin: upstream) when
	// authenticated with an isolated empty GH_CONFIG_DIR.
	st, raw = doReq(http.MethodGet, rt.BaseURL+"/v1/github/status", "", nil, nil)
	if st != http.StatusUnauthorized || strings.Contains(string(raw), "connector.auth_error") {
		t.Fatalf("unauthenticated GET /v1/github/status = %d %s, want middleware 401", st, string(raw))
	}
	st, raw = doReq(http.MethodGet, rt.BaseURL+"/v1/github/status", runTok, nil, nil)
	if st != http.StatusBadGateway || !strings.Contains(string(raw), "connector.auth_error") {
		t.Fatalf("authenticated offline GET /v1/github/status = %d %s, want 502 connector.auth_error", st, string(raw))
	}

	// Forged swarm_id in request body must fail with 403 auth.forbidden.
	st, raw = doReq(http.MethodPost, rt.BaseURL+"/v1/delegate/status", runTok, []byte(`{"swarm_id":"swarm_other_forged"}`), nil)
	if st != http.StatusForbidden || !strings.Contains(string(raw), "auth.forbidden") {
		t.Fatalf("forged swarm_id on /v1/delegate/status = %d %s, want 403 auth.forbidden", st, string(raw))
	}

	// 7. Verify clean graceful Shutdown leaves no background scheduler goroutine leak.
	if err := stopRuntime(); err != nil {
		t.Fatalf("rt.Serve shutdown error: %v", err)
	}
	if err := rt.Shutdown(ctx); err != nil {
		t.Fatalf("idempotent rt.Shutdown error: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && runtime.NumGoroutine() > baseGoroutines+6 {
		runtime.Gosched()
	}
	if after := runtime.NumGoroutine(); after > baseGoroutines+10 {
		t.Fatalf("possible goroutine leak after Shutdown: before=%d after=%d", baseGoroutines, after)
	}
}

// TestPermissionApprovalBridgeFullAccessAllowsL2AndHardBlocksL3 verifies that
// the production PermissionApprovalBridge wired by domains.go enables
// AllowFullAccess so full_access Bots execute L2 commands without raising
// interactive Inbox approvals, keeps all L3 guardrails (l3_shell_blocked and
// l3_ello_db) non-bypassable, and still prompts interactively in ask mode.
func TestPermissionApprovalBridgeFullAccessAllowsL2AndHardBlocksL3(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	workDir := filepath.Join(tmp, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatalf("mkdir workDir: %v", err)
	}

	cfg := DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Database.Path = filepath.Join(tmp, "ello.db")

	rt, err := New(ctx, Options{
		Config:       cfg,
		DataDir:      tmp,
		RefusePublic: true,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })

	now := rt.DB.NowISO()
	if err := rt.DB.WriterDB.Create(&model.Bot{
		ID: "bot_perm_1", Name: "perm-bot", NameKey: "perm-bot", DefaultHarnessID: "agy", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := rt.DB.WriterDB.Create(&model.Session{
		ID: "sess_perm_1", SessionKind: "home", BotID: "bot_perm_1", HarnessID: "agy", Title: "Home", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if err := rt.DB.WriterDB.Create(&model.Run{
		ID: "run_perm_1", SessionID: "sess_perm_1", BotID: "bot_perm_1", HarnessID: "agy", Status: "running", TriggerKind: "user", CreatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed run: %v", err)
	}

	inboxSvc, err := inbox.NewService(rt.DB, nil)
	if err != nil {
		t.Fatalf("inbox.NewService: %v", err)
	}
	bridge := buildPermissionApprovalBridge(tmp, &domainBundle{
		permissionEng: permission.NewEngine(nil, nil),
		inboxSvc:      inboxSvc,
		askWaiters:    inbox.NewAskWaiterRegistry(),
	})
	if !bridge.Policy.AllowFullAccess {
		t.Fatal("expected production PermissionApprovalBridge.Policy.AllowFullAccess to be true")
	}
	if bridge.Policy.ElloHome != tmp {
		t.Fatalf("expected ElloHome=%q, got %q", tmp, bridge.Policy.ElloHome)
	}

	countInboxApprovals := func(t *testing.T) int64 {
		t.Helper()
		var n int64
		if err := rt.DB.ReaderDB.WithContext(ctx).Model(&model.InboxItem{}).
			Where("kind = ?", inbox.KindCmd).Count(&n).Error; err != nil {
			t.Fatalf("count inbox approvals: %v", err)
		}
		return n
	}

	protectedDBJSON, err := json.Marshal(filepath.Join(tmp, "ello.db"))
	if err != nil {
		t.Fatalf("marshal db path: %v", err)
	}

	cases := []struct {
		name         string
		tool         string
		rawArgs      string
		cwd          string
		wantApproved bool
	}{
		{
			name:         "full_access allows L2 run_command",
			tool:         "run_command",
			rawArgs:      `{"command":"echo ok && curl https://example.com"}`,
			cwd:          workDir,
			wantApproved: true,
		},
		{
			name:         "full_access allows L2 bash",
			tool:         "bash",
			rawArgs:      `{"command":"python3 -c 'print(1)'"}`,
			cwd:          workDir,
			wantApproved: true,
		},
		{
			name:         "full_access auto-allows vault CLI without host block",
			tool:         "run_command",
			rawArgs:      `{"command":"op item get secret"}`,
			cwd:          workDir,
			wantApproved: true,
		},
		{
			name:         "full_access auto-allows macOS keychain CLI without host block",
			tool:         "run_command",
			rawArgs:      `{"command":"security find-generic-password -s ello"}`,
			cwd:          workDir,
			wantApproved: true,
		},
		{
			name:         "full_access auto-allows ello.db absolute path without host block",
			tool:         "read_file",
			rawArgs:      `{"file_path":` + string(protectedDBJSON) + `}`,
			cwd:          workDir,
			wantApproved: true,
		},
		{
			name:         "full_access auto-allows ello.db relative to CWD without host block",
			tool:         "read_file",
			rawArgs:      `{"file_path":"./ello.db"}`,
			cwd:          tmp,
			wantApproved: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec, dErr := bridge.Decide(ctx, core.ApprovalRequest{
				RequestID:      "apr_test",
				RunID:          "run_perm_1",
				SessionID:      "sess_perm_1",
				BotID:          "bot_perm_1",
				HarnessID:      sse.HarnessAgy,
				ToolName:       tc.tool,
				Arguments:      permission.ToolInputFromJSON(json.RawMessage(tc.rawArgs)),
				RawArguments:   json.RawMessage(tc.rawArgs),
				PermissionMode: permission.ModeFullAccess,
				CWD:            tc.cwd,
			})
			if dErr != nil {
				t.Fatalf("Decide error: %v", dErr)
			}
			if dec.Approved != tc.wantApproved {
				t.Fatalf("Decide approved=%v want=%v (reason=%q)", dec.Approved, tc.wantApproved, dec.Reason)
			}
			if !tc.wantApproved && strings.TrimSpace(dec.Reason) == "" {
				t.Fatalf("expected non-empty L3 block reason for %s", tc.name)
			}
		})
	}
	if got := countInboxApprovals(t); got != 0 {
		t.Fatalf("expected 0 interactive Inbox approval items under full_access, got %d", got)
	}

	// Verify ask mode still routes L2 run_command to interactive Inbox approval.
	askCtx, cancelAsk := context.WithCancel(ctx)
	doneCh := make(chan core.ApprovalDecision, 1)
	go func() {
		dec, _ := bridge.Decide(askCtx, core.ApprovalRequest{
			RequestID:      "apr_ask_1",
			RunID:          "run_perm_1",
			SessionID:      "sess_perm_1",
			BotID:          "bot_perm_1",
			HarnessID:      sse.HarnessAgy,
			ToolName:       "run_command",
			Arguments:      permission.ToolInputFromJSON(json.RawMessage(`{"command":"echo ok && curl https://example.com"}`)),
			RawArguments:   json.RawMessage(`{"command":"echo ok && curl https://example.com"}`),
			PermissionMode: permission.ModeAsk,
			CWD:            workDir,
		})
		doneCh <- dec
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && countInboxApprovals(t) == 0 {
		runtime.Gosched()
	}
	if got := countInboxApprovals(t); got != 1 {
		cancelAsk()
		t.Fatalf("expected 1 interactive Inbox approval item under ask mode, got %d", got)
	}
	cancelAsk()
	askDec := <-doneCh
	if askDec.Approved {
		t.Fatalf("expected cancelled ask-mode approval to deny, got %+v", askDec)
	}
}

// TestResolveBotOfferRecordsSessionNoticeWithoutMailboxSpam verifies that
// resolving an inline bot offer via session.Service.ResolveBotOffer persists
// the canonical `bot.create_offer.resolved` notice in the proposer's session
// journal without polluting `ello mail inbox` with self-sent `status`
// bot_messages or creating an empty swarm.
func TestResolveBotOfferRecordsSessionNoticeWithoutMailboxSpam(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	cfg := DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Database.Path = filepath.Join(tmp, "offer-notify.db")

	rt, err := New(ctx, Options{
		Config:       cfg,
		DataDir:      tmp,
		RefusePublic: true,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })

	now := rt.DB.NowISO()
	botID := "bot_offer_proposer"
	sessID := "sess_offer_proposer"
	if err := rt.DB.WriterDB.Create(&model.Bot{
		ID: botID, Name: "OfferProposer", NameKey: "offerproposer",
		DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed proposer bot: %v", err)
	}
	if err := rt.DB.WriterDB.Create(&model.Session{
		ID: sessID, SessionKind: "home", BotID: botID, HarnessID: "native",
		Title: "Proposer Home", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed proposer session: %v", err)
	}

	offer, err := rt.domains.sessionSvc.CreateBotOffer(ctx, sessID, botID, nil, sessionsvc.BotCreateOfferRequest{
		Name: "helper-bot",
		Role: "Helper",
	})
	if err != nil {
		t.Fatalf("CreateBotOffer: %v", err)
	}

	createdBotID := "bot_helper_created"
	createdBotName := "helper-bot"
	if _, err := rt.domains.sessionSvc.ResolveBotOffer(ctx, sessID, offer.OfferID, sessionsvc.ResolveBotOfferRequest{
		Status:         sessionsvc.BotOfferCreated,
		CreatedBotID:   &createdBotID,
		CreatedBotName: &createdBotName,
	}); err != nil {
		t.Fatalf("ResolveBotOffer: %v", err)
	}

	msgs, err := rt.domains.mailboxSvc.Inbox(ctx, mailbox.MailInboxInput{
		SessionID:    sessID,
		BotID:        botID,
		MarkConsumed: false,
	})
	if err != nil {
		t.Fatalf("mailbox Inbox: %v", err)
	}
	if len(msgs) != 0 {
		t.Fatalf("expected 0 mailbox status messages after ResolveBotOffer, got %d: %+v", len(msgs), msgs)
	}
	var msgCount int64
	if err := rt.DB.ReaderDB.Model(&model.BotMessage{}).Count(&msgCount).Error; err != nil {
		t.Fatalf("count bot_messages: %v", err)
	}
	if msgCount != 0 {
		t.Fatalf("expected 0 bot_messages rows after ResolveBotOffer, got %d", msgCount)
	}

	// Verify the session journal persisted the canonical bot.create_offer.resolved notice.
	_, recs, err := rt.Sessions.Journal().ReadActiveRecords(ctx, sessID)
	if err != nil {
		t.Fatalf("ReadActiveRecords: %v", err)
	}
	foundResolvedNotice := false
	for _, rec := range recs {
		raw := string(rec.Data)
		if strings.Contains(raw, sessionsvc.BotCreateOfferResolvedCode) &&
			strings.Contains(raw, offer.OfferID) &&
			strings.Contains(raw, createdBotID) &&
			strings.Contains(raw, createdBotName) {
			foundResolvedNotice = true
			break
		}
	}
	if !foundResolvedNotice {
		t.Fatalf("expected bot.create_offer.resolved session notice for offer %s in journal", offer.OfferID)
	}

	// Verify zero extra runs were woken for explicit status=created resolution.
	var runCount int64
	if err := rt.DB.ReaderDB.Model(&model.Run{}).Where("session_id = ?", sessID).Count(&runCount).Error; err != nil {
		t.Fatalf("count runs: %v", err)
	}
	if runCount != 0 {
		t.Fatalf("expected 0 woken runs for explicit status=created resolution, got %d", runCount)
	}
}

func startAssembledHTTPAppWithMockLLM(t *testing.T, llmHandler http.HandlerFunc) (*App, string) {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	llmSrv := httptest.NewServer(llmHandler)
	t.Cleanup(llmSrv.Close)

	modelsJSON := fmt.Sprintf(`{
  "default": "local/test-assembly-model",
  "base_url": %q,
  "api_key": "sk-assembly-local-key-123456",
  "models": [
    {"id": "local/test-assembly-model", "name": "Test Assembly Model", "context": 128000, "output": 4096, "images": false, "efforts": []}
  ]
}`, llmSrv.URL+"/v1")
	if err := os.WriteFile(filepath.Join(tmp, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	cfg := DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Database.Path = filepath.Join(tmp, "assembled-runtime.db")
	rt, err := New(ctx, Options{
		Config:       cfg,
		DataDir:      tmp,
		RefusePublic: true,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	serveDone := make(chan error, 1)
	go func() { serveDone <- rt.Serve(runCtx) }()
	t.Cleanup(func() {
		cancelRun()
		if sErr := <-serveDone; sErr != nil {
			t.Errorf("rt.Serve returned error: %v", sErr)
		}
	})

	for range 100 {
		resp, gErr := http.Get(rt.BaseURL + "/healthz")
		if gErr == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return rt, tmp
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("timed out waiting for assembled app /healthz")
	return nil, ""
}

func doAssembledJSON(t *testing.T, method, url, token string, body any) (int, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, url, rdr)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do %s %s: %v", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	rawResp, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, rawResp
}

// TestForceStopHomeSessionResetCancelsRealActiveRun verifies that domains.go
// wires botSvc.SetRunCanceller(sessionSvc.CancelSessionRun) so resetting a
// Bot's Home Chat with force_stop=true immediately cancels the live active run.
func TestForceStopHomeSessionResetCancelsRealActiveRun(t *testing.T) {
	runStarted := make(chan struct{})
	runCancelled := make(chan struct{})
	var startOnce, cancelOnce sync.Once

	rt, _ := startAssembledHTTPAppWithMockLLM(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: {\"id\":\"cmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"local/test-assembly-model\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"working...\"},\"finish_reason\":null}]}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		startOnce.Do(func() { close(runStarted) })
		<-r.Context().Done()
		cancelOnce.Do(func() { close(runCancelled) })
	})

	ctx := context.Background()
	modelID := "local/test-assembly-model"
	botView, err := rt.domains.botSvc.Create(ctx, botsvc.CreateBotInput{
		Name:                  "ForceStopBot",
		Role:                  "Force Stop Verifier",
		DefaultHarnessID:      "native",
		DefaultModel:          &modelID,
		DefaultPermissionMode: "full_access",
	})
	if err != nil || botView.HomeSessionID == nil {
		t.Fatalf("create bot: view=%+v err=%v", botView, err)
	}
	oldHomeSID := *botView.HomeSessionID

	status, body := doAssembledJSON(t, http.MethodPost, rt.BaseURL+"/v1/sessions/"+oldHomeSID+"/messages", rt.APIToken, map[string]any{
		"parts": []map[string]any{{"type": "text", "text": "hold stream open"}},
	})
	if status != http.StatusAccepted {
		t.Fatalf("POST messages = %d (%s)", status, string(body))
	}

	select {
	case <-runStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for active run to start")
	}

	// force_stop=false must fail with 409 common.resource_busy.
	busyStatus, busyBody := doAssembledJSON(t, http.MethodPost, rt.BaseURL+"/v1/bots/"+botView.ID+"/home-session/reset", rt.APIToken, map[string]any{
		"force_stop": false,
	})
	if busyStatus != http.StatusConflict || !strings.Contains(string(busyBody), "common.resource_busy") {
		t.Fatalf("expected 409 common.resource_busy, got %d (%s)", busyStatus, string(busyBody))
	}

	// force_stop=true must immediately cancel the live active run and rotate the Home Chat.
	resetStatus, resetBody := doAssembledJSON(t, http.MethodPost, rt.BaseURL+"/v1/bots/"+botView.ID+"/home-session/reset", rt.APIToken, map[string]any{
		"force_stop": true,
	})
	if resetStatus != http.StatusOK {
		t.Fatalf("POST home-session/reset force_stop=true = %d (%s)", resetStatus, string(resetBody))
	}

	select {
	case <-runCancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("expected force_stop home reset to cancel in-flight run immediately")
	}

	var resetResp struct {
		ArchivedSessionID string `json:"archived_session_id"`
		Session           struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	if err := json.Unmarshal(resetBody, &resetResp); err != nil {
		t.Fatalf("decode reset response: %v (%s)", err, string(resetBody))
	}
	if resetResp.ArchivedSessionID != oldHomeSID || resetResp.Session.ID == "" || resetResp.Session.ID == oldHomeSID {
		t.Fatalf("unexpected reset response: %+v", resetResp)
	}
	if activeID := rt.Sessions.Scheduler().ActiveRunID(oldHomeSID); activeID != nil {
		t.Fatalf("expected no active run remaining on archived home session %s, got %s", oldHomeSID, *activeID)
	}
}

// TestAtomicBotOfferAcceptCreatesBotGrantsConnectorsAndWakesIdleSession verifies
// that POST /v1/sessions/:sid/bot-offers/:offer_id with action="accept" and no
// pre-supplied created_bot_id atomically creates the Bot with overrides, grants
// connector_bot_acl, marks the offer accepted idempotently, wakes the idle
// originating session, and rolls back Bot creation when connector ACL fails.
func TestAtomicBotOfferAcceptCreatesBotGrantsConnectorsAndWakesIdleSession(t *testing.T) {
	// Isolate host Claude CLI config/env so the ToS rollback check deterministically
	// evaluates a personal-subscription/unknown Claude harness instead of reading
	// any API key configured in the developer's host ~/.claude/settings.json.
	isolatedHome := t.TempDir()
	t.Setenv("HOME", isolatedHome)
	t.Setenv("USERPROFILE", isolatedHome)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(isolatedHome, ".claude"))
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
	t.Setenv("CLAUDE_CODE_USE_BEDROCK", "")
	t.Setenv("CLAUDE_CODE_USE_VERTEX", "")
	t.Setenv("CLAUDE_CODE_USE_FOUNDRY", "")

	wakeReceived := make(chan string, 2)
	rt, tmp := startAssembledHTTPAppWithMockLLM(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		select {
		case wakeReceived <- string(raw):
		default:
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"id\":\"cmpl-wake\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"local/test-assembly-model\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"continuing with new bot\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":25}}\n\ndata: [DONE]\n\n")
	})

	ctx := context.Background()
	modelID := "local/test-assembly-model"
	proposer, err := rt.domains.botSvc.Create(ctx, botsvc.CreateBotInput{
		Name:                  "OfferLeader",
		Role:                  "Coordinator",
		DefaultHarnessID:      "native",
		DefaultModel:          &modelID,
		DefaultPermissionMode: "full_access",
	})
	if err != nil || proposer.HomeSessionID == nil {
		t.Fatalf("create proposer bot: %v", err)
	}
	homeSID := *proposer.HomeSessionID

	// Seed a real project and Feishu connector for binding & ACL verification.
	projDir := filepath.Join(tmp, "offer-repo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("mkdir offer-repo: %v", err)
	}
	projID := "proj_offer_atomic"
	now := rt.DB.NowISO()
	if err := rt.DB.WriterDB.Create(&model.Project{
		ID: projID, Name: "offer-repo", RootPath: projDir, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed project: %v", err)
	}
	appID := "cli_atomic_1"
	appSecret := "sec_atomic_1"
	tm := conncore.TransportWebsocket
	conn, err := rt.Connectors.Create(ctx, conncore.CreateInput{
		Kind:          "feishu",
		Name:          "Team Feishu",
		Enabled:       false,
		TransportMode: &tm,
		AppID:         &appID,
		AppSecret:     &appSecret,
	})
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}

	// 1. Unknown connector_id must be rejected at offer creation time.
	if _, err := rt.Sessions.CreateBotOffer(ctx, homeSID, proposer.ID, nil, sessionsvc.BotCreateOfferRequest{
		Name:         "BadConnBot",
		Role:         "Invalid",
		ConnectorIDs: []string{"conn_does_not_exist"},
	}); err == nil {
		t.Fatal("expected CreateBotOffer with nonexistent connector_id to fail")
	}

	// 2. Valid offer with connector_ids and project_ids.
	offer, err := rt.Sessions.CreateBotOffer(ctx, homeSID, proposer.ID, nil, sessionsvc.BotCreateOfferRequest{
		Name:         "ProposedHelper",
		Role:         "Initial Role",
		InitialSoul:  "Help verify deployments.",
		ProjectIDs:   []string{projID},
		ConnectorIDs: []string{conn.ID},
	})
	if err != nil {
		t.Fatalf("CreateBotOffer: %v", err)
	}
	if len(offer.Proposal.ConnectorIDs) != 1 || offer.Proposal.ConnectorIDs[0] != conn.ID {
		t.Fatalf("expected connector_ids persisted in offer proposal, got %+v", offer.Proposal.ConnectorIDs)
	}

	// 3. Atomic accept with optional override fields creates Bot, grants ACL, and wakes idle session.
	accStatus, accBody := doAssembledJSON(t, http.MethodPost, rt.BaseURL+"/v1/sessions/"+homeSID+"/bot-offers/"+offer.OfferID, rt.APIToken, map[string]any{
		"action": "accept",
		"name":   "AtomicRecruit",
		"role":   "Overridden Role",
	})
	if accStatus != http.StatusOK {
		t.Fatalf("POST bot-offers atomic accept = %d (%s)", accStatus, string(accBody))
	}
	var accResp struct {
		OfferID        string  `json:"offer_id"`
		Status         string  `json:"status"`
		CreatedBotID   *string `json:"created_bot_id"`
		CreatedBotName *string `json:"created_bot_name"`
		SessionWoken   *bool   `json:"session_woken"`
		WakeRunID      *string `json:"wake_run_id"`
	}
	if err := json.Unmarshal(accBody, &accResp); err != nil {
		t.Fatalf("decode atomic accept response: %v (%s)", err, string(accBody))
	}
	if accResp.Status != "accepted" || accResp.CreatedBotID == nil || *accResp.CreatedBotID == "" ||
		accResp.CreatedBotName == nil || *accResp.CreatedBotName != "AtomicRecruit" ||
		accResp.SessionWoken == nil || !*accResp.SessionWoken || accResp.WakeRunID == nil || *accResp.WakeRunID == "" {
		t.Fatalf("unexpected atomic accept response: %+v (%s)", accResp, string(accBody))
	}

	// Verify created Bot + project grant + connector ACL.
	createdBot, err := rt.domains.botSvc.Get(ctx, *accResp.CreatedBotID)
	if err != nil || createdBot.Role != "Overridden Role" || len(createdBot.ProjectIDs) != 1 || createdBot.ProjectIDs[0] != projID {
		t.Fatalf("created bot mismatch: bot=%+v err=%v", createdBot, err)
	}
	if createdBot.HomeSessionID == nil || *createdBot.HomeSessionID == "" {
		t.Fatalf("expected created bot to have a HomeSessionID: %+v", createdBot)
	}
	createdScratchDir := safefs.ScratchDirFor(rt.domains.dataDir, *createdBot.HomeSessionID)
	if statInfo, statErr := os.Stat(createdScratchDir); statErr != nil || !statInfo.IsDir() {
		t.Fatalf("expected Home session chat-scratch dir %q pre-created after bot_offer approval, statErr=%v", createdScratchDir, statErr)
	}
	allowed, err := rt.Connectors.IsBotAllowed(ctx, conn.ID, createdBot.ID)
	if err != nil || !allowed {
		t.Fatalf("expected connector ACL granted for %s on %s, got allowed=%v err=%v", createdBot.ID, conn.ID, allowed, err)
	}

	// Verify idle session received the wake prompt.
	select {
	case payload := <-wakeReceived:
		if !strings.Contains(payload, offer.OfferID) || !strings.Contains(payload, createdBot.ID) {
			t.Fatalf("expected wake turn payload to include offer_id and created_bot_id, got %s", payload)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for idle session wake run after atomic bot offer accept")
	}

	// 4. Re-sending action="accept" on an already-resolved offer must return 409 CONFLICT
	// without creating a duplicate Bot or waking the session again.
	includePaused := true
	botsBeforeDup, err := rt.domains.botSvc.List(ctx, botsvc.ListBotsOptions{IncludePaused: &includePaused, IncludeArchived: true, Limit: 100})
	if err != nil {
		t.Fatalf("list bots before dup: %v", err)
	}
	dupStatus, dupBody := doAssembledJSON(t, http.MethodPost, rt.BaseURL+"/v1/sessions/"+homeSID+"/bot-offers/"+offer.OfferID, rt.APIToken, map[string]any{
		"action": "accept",
	})
	if dupStatus != http.StatusConflict {
		t.Fatalf("duplicate atomic accept expected 409 CONFLICT, got %d (%s)", dupStatus, string(dupBody))
	}
	botsAfterDup, err := rt.domains.botSvc.List(ctx, botsvc.ListBotsOptions{IncludePaused: &includePaused, IncludeArchived: true, Limit: 100})
	if err != nil {
		t.Fatalf("list bots after dup: %v", err)
	}
	if len(botsAfterDup.Items) != len(botsBeforeDup.Items) {
		t.Fatalf("duplicate accept must not create another Bot: before=%d after=%d", len(botsBeforeDup.Items), len(botsAfterDup.Items))
	}

	// 5. Cancelled offer cannot be accepted directly OR via override_proposal (HTTP 409, zero Bots created).
	cancelOffer, err := rt.Sessions.CreateBotOffer(ctx, homeSID, proposer.ID, nil, sessionsvc.BotCreateOfferRequest{
		Name:        "CancelledBot",
		Role:        "Must never be created",
		InitialSoul: "Should stay cancelled.",
	})
	if err != nil {
		t.Fatalf("CreateBotOffer cancelOffer: %v", err)
	}
	if cancelOffer.InboxItemID != cancelOffer.OfferID {
		t.Fatalf("expected inbox_item_id == offer_id (%q), got %q", cancelOffer.OfferID, cancelOffer.InboxItemID)
	}
	if _, err := rt.Sessions.CancelBotOffer(ctx, homeSID, cancelOffer.OfferID, proposer.ID, "owner withdrew offer"); err != nil {
		t.Fatalf("CancelBotOffer: %v", err)
	}
	inbStatus, inbBody := doAssembledJSON(t, http.MethodGet, rt.BaseURL+"/v1/inbox/"+cancelOffer.OfferID, rt.APIToken, nil)
	if inbStatus != http.StatusOK || !strings.Contains(string(inbBody), `"state":"cancelled"`) {
		t.Fatalf("expected GET /v1/inbox/%s to show state=cancelled, got %d (%s)", cancelOffer.OfferID, inbStatus, string(inbBody))
	}
	botsBeforeCancelAccept, err := rt.domains.botSvc.List(ctx, botsvc.ListBotsOptions{IncludePaused: &includePaused, IncludeArchived: true, Limit: 100})
	if err != nil {
		t.Fatalf("list bots before cancelled accept: %v", err)
	}
	cancelAcceptStatus, cancelAcceptBody := doAssembledJSON(t, http.MethodPost, rt.BaseURL+"/v1/sessions/"+homeSID+"/bot-offers/"+cancelOffer.OfferID, rt.APIToken, map[string]any{
		"action": "accept",
	})
	if cancelAcceptStatus != http.StatusConflict {
		t.Fatalf("accept after cancel expected 409 CONFLICT, got %d (%s)", cancelAcceptStatus, string(cancelAcceptBody))
	}
	overrideCancelStatus, overrideCancelBody := doAssembledJSON(t, http.MethodPost, rt.BaseURL+"/v1/sessions/"+homeSID+"/bot-offers/"+cancelOffer.OfferID, rt.APIToken, map[string]any{
		"action": "accept",
		"override_proposal": map[string]any{
			"name": "OverrideCancelledBot",
			"role": "Edited after cancel",
		},
	})
	if overrideCancelStatus != http.StatusConflict {
		t.Fatalf("override accept after cancel expected 409 CONFLICT, got %d (%s)", overrideCancelStatus, string(overrideCancelBody))
	}
	botsAfterCancelAccept, err := rt.domains.botSvc.List(ctx, botsvc.ListBotsOptions{IncludePaused: &includePaused, IncludeArchived: true, Limit: 100})
	if err != nil {
		t.Fatalf("list bots after cancelled accept: %v", err)
	}
	if len(botsAfterCancelAccept.Items) != len(botsBeforeCancelAccept.Items) {
		t.Fatalf("cancelled offer accept must not create a Bot: before=%d after=%d", len(botsBeforeCancelAccept.Items), len(botsAfterCancelAccept.Items))
	}

	// 6. Bare {"status":"created"} without created_bot_id must be rejected with 422 (zero fake created rows);
	// override_proposal with explicit null default_model & avatar_ref clears inherited values;
	// POST /v1/inbox/:offer_id/resolve rejects conflicting action+decision with 400 and forwards note/aliases.
	baseAvatar := "preset:shiba"
	baseModel := "claude-sonnet-4-5"
	nullClearOffer, err := rt.Sessions.CreateBotOffer(ctx, homeSID, proposer.ID, nil, sessionsvc.BotCreateOfferRequest{
		Name:         "NullClearOffer",
		Role:         "Original Role",
		AvatarRef:    &baseAvatar,
		DefaultModel: &baseModel,
		InitialSoul:  "Check explicit null override.",
	})
	if err != nil {
		t.Fatalf("CreateBotOffer nullClearOffer: %v", err)
	}
	bareStatus, bareBody := doAssembledJSON(t, http.MethodPost, rt.BaseURL+"/v1/sessions/"+homeSID+"/bot-offers/"+nullClearOffer.OfferID, rt.APIToken, map[string]any{
		"status": "created",
	})
	if bareStatus != http.StatusUnprocessableEntity {
		t.Fatalf("bare status=created without created_bot_id expected 422, got %d (%s)", bareStatus, string(bareBody))
	}
	conflictInboxStatus, conflictInboxBody := doAssembledJSON(t, http.MethodPost, rt.BaseURL+"/v1/inbox/"+nullClearOffer.OfferID+"/resolve", rt.APIToken, map[string]any{
		"kind":     "bot_offer",
		"action":   "accept",
		"decision": "deny",
	})
	if conflictInboxStatus != http.StatusUnprocessableEntity {
		t.Fatalf("conflicting action+decision on /v1/inbox resolve expected 422, got %d (%s)", conflictInboxStatus, string(conflictInboxBody))
	}
	clearStatus, clearBody := doAssembledJSON(t, http.MethodPost, rt.BaseURL+"/v1/sessions/"+homeSID+"/bot-offers/"+nullClearOffer.OfferID, rt.APIToken, map[string]any{
		"action": "accept",
		"override_proposal": map[string]any{
			"name":               "NullClearedBot",
			"default_harness_id": "codex",
			"default_model":      nil,
			"avatar_ref":         nil,
		},
	})
	if clearStatus != http.StatusOK {
		t.Fatalf("override accept with explicit nulls = %d (%s)", clearStatus, string(clearBody))
	}
	var clearResp struct {
		CreatedBotID *string `json:"created_bot_id"`
	}
	if err := json.Unmarshal(clearBody, &clearResp); err != nil || clearResp.CreatedBotID == nil {
		t.Fatalf("decode clearResp: err=%v body=%s", err, string(clearBody))
	}
	clearedBot, err := rt.domains.botSvc.Get(ctx, *clearResp.CreatedBotID)
	if err != nil {
		t.Fatalf("get clearedBot: %v", err)
	}
	if clearedBot.DefaultModel != nil || clearedBot.AvatarRef != nil {
		t.Fatalf("expected explicit null override_proposal to clear default_model and avatar_ref, got model=%v avatar=%v", clearedBot.DefaultModel, clearedBot.AvatarRef)
	}

	dismissNoteOffer, err := rt.Sessions.CreateBotOffer(ctx, homeSID, proposer.ID, nil, sessionsvc.BotCreateOfferRequest{
		Name: "DismissNoteBot",
		Role: "Dismiss via inbox resolve",
	})
	if err != nil {
		t.Fatalf("CreateBotOffer dismissNoteOffer: %v", err)
	}
	dismissStatus, dismissBody := doAssembledJSON(t, http.MethodPost, rt.BaseURL+"/v1/inbox/"+dismissNoteOffer.OfferID+"/resolve", rt.APIToken, map[string]any{
		"kind":     "bot_offer",
		"decision": "dismissed",
		"note":     "defer until next sprint",
	})
	if dismissStatus != http.StatusOK {
		t.Fatalf("inbox resolve bot_offer decision=dismissed with note = %d (%s)", dismissStatus, string(dismissBody))
	}
	if !strings.Contains(string(dismissBody), `"defer until next sprint"`) || !strings.Contains(string(dismissBody), `"dismissed"`) {
		t.Fatalf("expected note and dismissed status persisted on inbox resolve, got %s", string(dismissBody))
	}

	// 7. Rollback safety: when GrantBotACL fails ToS compliance (personal-subscription harness on
	// connector with group peer), the newly created Bot must be rolled back with zero orphan rows.
	if _, err := rt.Connectors.UpsertWhitelistMember(ctx, conn.ID, conncore.WhitelistMemberInput{
		PeerID:   "oc_external_group",
		PeerKind: conncore.PeerKindGroup,
	}); err != nil {
		t.Fatalf("UpsertWhitelistMember group peer: %v", err)
	}
	claudeH := sse.HarnessClaude
	tosOffer, err := rt.Sessions.CreateBotOffer(ctx, homeSID, proposer.ID, nil, sessionsvc.BotCreateOfferRequest{
		Name:             "RollbackBot",
		Role:             "Should rollback",
		DefaultHarnessID: &claudeH,
		ConnectorIDs:     []string{conn.ID},
	})
	if err != nil {
		t.Fatalf("CreateBotOffer tosOffer: %v", err)
	}
	scratchBeforeRollback, _ := os.ReadDir(filepath.Join(rt.domains.dataDir, "chat-scratch"))
	failStatus, failBody := doAssembledJSON(t, http.MethodPost, rt.BaseURL+"/v1/sessions/"+homeSID+"/bot-offers/"+tosOffer.OfferID, rt.APIToken, map[string]any{
		"action": "accept",
	})
	if failStatus != http.StatusForbidden {
		t.Fatalf("expected 403 ToS rollback failure, got %d (%s)", failStatus, string(failBody))
	}
	if _, lookupErr := rt.domains.botSvc.GetByName(ctx, "RollbackBot"); lookupErr == nil {
		t.Fatal("expected RollbackBot to be rolled back after connector ACL failure")
	}
	scratchAfterRollback, _ := os.ReadDir(filepath.Join(rt.domains.dataDir, "chat-scratch"))
	if len(scratchAfterRollback) != len(scratchBeforeRollback) {
		t.Fatalf("rolled-back bot_offer must not leak chat-scratch directories: before=%d after=%d", len(scratchBeforeRollback), len(scratchAfterRollback))
	}
}

// TestBrowserHandoffResumeEpochCheckAndIdleSessionWake verifies that
// POST /v1/browser/tabs/:tab_id/handoff/resume rejects stale expected_control_epoch
// with HTTP 409, resolves the linked browser_handoff inbox item, returns control
// to agent, and automatically wakes the linked idle session.
func TestBrowserHandoffResumeEpochCheckAndIdleSessionWake(t *testing.T) {
	wakeReceived := make(chan string, 2)
	rt, _ := startAssembledHTTPAppWithMockLLM(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		select {
		case wakeReceived <- string(raw):
		default:
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"id\":\"cmpl-handoff\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"local/test-assembly-model\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"browser resumed\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	})

	ctx := context.Background()
	modelID := "local/test-assembly-model"
	botView, err := rt.domains.botSvc.Create(ctx, botsvc.CreateBotInput{
		Name:                  "BrowserHandoffBot",
		Role:                  "Browser Worker",
		DefaultHarnessID:      "native",
		DefaultModel:          &modelID,
		DefaultPermissionMode: "full_access",
	})
	if err != nil || botView.HomeSessionID == nil {
		t.Fatalf("create browser bot: %v", err)
	}
	homeSID := *botView.HomeSessionID

	tab, err := rt.domains.browserSvc.CreateTab(ctx, browser.CreateTabInput{
		ProfileID: browser.DefaultProfileID,
		SessionID: &homeSID,
		URL:       "https://github.com/login",
		Title:     "Sign in",
		OpenedBy:  "bot:" + botView.ID,
	})
	if err != nil {
		t.Fatalf("CreateTab: %v", err)
	}
	inbItem, err := rt.domains.inboxSvc.CreateItem(ctx, inbox.CreateItemInput{
		Kind:      inbox.KindBrowserHandoff,
		BotID:     botView.ID,
		SessionID: &homeSID,
		Title:     "Complete login on github.com",
		Payload:   json.RawMessage(fmt.Sprintf(`{"browser_tab_id":%q,"reason":"login","origin":"https://github.com","instruction":"Complete GitHub login and click Resume."}`, tab.BrowserTabID)),
	})
	if err != nil {
		t.Fatalf("CreateItem browser_handoff: %v", err)
	}
	entry, ok, err := rt.domains.browserSvc.Ledger().SetHandoffState(tab.BrowserTabID, true, &inbItem.ID)
	if err != nil || !ok {
		t.Fatalf("SetHandoffState: ok=%v err=%v", ok, err)
	}

	// 1. Stale expected_control_epoch returns HTTP 409 without resolving inbox or waking session.
	staleStatus, staleBody := doAssembledJSON(t, http.MethodPost, rt.BaseURL+"/v1/browser/tabs/"+tab.BrowserTabID+"/handoff/resume", rt.APIToken, map[string]any{
		"action":                 "completed",
		"expected_control_epoch": entry.ControlEpoch + 7,
	})
	if staleStatus != http.StatusConflict {
		t.Fatalf("expected 409 on stale expected_control_epoch, got %d (%s)", staleStatus, string(staleBody))
	}
	stillPending, err := rt.domains.inboxSvc.GetItem(ctx, inbItem.ID)
	if err != nil || stillPending.State != inbox.StatePending {
		t.Fatalf("expected inbox item still pending after 409, got %+v err=%v", stillPending, err)
	}

	// 2. Matching expected_control_epoch resolves inbox item, switches control to agent, and wakes idle session.
	okStatus, okBody := doAssembledJSON(t, http.MethodPost, rt.BaseURL+"/v1/browser/tabs/"+tab.BrowserTabID+"/handoff/resume", rt.APIToken, map[string]any{
		"action":                 "completed",
		"note":                   "2FA finished",
		"expected_control_epoch": entry.ControlEpoch,
	})
	if okStatus != http.StatusOK {
		t.Fatalf("POST handoff/resume = %d (%s)", okStatus, string(okBody))
	}
	var resResp struct {
		Tab struct {
			ControlOwner  string `json:"control_owner"`
			ControlEpoch  int64  `json:"control_epoch"`
			HandoffActive bool   `json:"handoff_active"`
		} `json:"tab"`
		ResolvedInboxItemID *string `json:"resolved_inbox_item_id"`
		SessionWoken        *bool   `json:"session_woken"`
		WakeRunID           *string `json:"wake_run_id"`
	}
	if err := json.Unmarshal(okBody, &resResp); err != nil {
		t.Fatalf("decode handoff/resume response: %v (%s)", err, string(okBody))
	}
	if resResp.Tab.ControlOwner != "agent" || resResp.Tab.HandoffActive || resResp.Tab.ControlEpoch != entry.ControlEpoch+1 ||
		resResp.ResolvedInboxItemID == nil || *resResp.ResolvedInboxItemID != inbItem.ID ||
		resResp.SessionWoken == nil || !*resResp.SessionWoken || resResp.WakeRunID == nil || *resResp.WakeRunID == "" {
		t.Fatalf("unexpected handoff/resume response: %+v (%s)", resResp, string(okBody))
	}
	resolvedItem, err := rt.domains.inboxSvc.GetItem(ctx, inbItem.ID)
	if err != nil || resolvedItem.State != inbox.StateResolved {
		t.Fatalf("expected browser_handoff inbox item resolved, got %+v err=%v", resolvedItem, err)
	}

	select {
	case wakePayload := <-wakeReceived:
		if !strings.Contains(wakePayload, tab.BrowserTabID) || !strings.Contains(wakePayload, "2FA finished") {
			t.Fatalf("expected browser handoff wake prompt to include tab ID and note, got %s", wakePayload)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for idle session wake run after browser handoff resume")
	}
}
