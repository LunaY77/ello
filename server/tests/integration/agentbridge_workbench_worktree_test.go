package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	hertzapp "github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/hertz/pkg/network"

	"github.com/LunaY77/ello/server/biz/app"
	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	wshandler "github.com/LunaY77/ello/server/biz/handler/workspace"
	wsrthandler "github.com/LunaY77/ello/server/biz/handler/workspacert"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	wsrouter "github.com/LunaY77/ello/server/biz/router/workspace"
	wsrtrouter "github.com/LunaY77/ello/server/biz/router/workspacert"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/biz/service/workspace/git"
	wsrt "github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/biz/service/workspacert/terminal"
	"github.com/LunaY77/ello/server/biz/service/workspacert/workbench"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type testLoopbackConn struct {
	network.Conn
}

func (testLoopbackConn) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 49999}
}

func (testLoopbackConn) LocalAddr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8080}
}

func (testLoopbackConn) SetReadDeadline(time.Time) error  { return nil }
func (testLoopbackConn) SetWriteDeadline(time.Time) error { return nil }
func (testLoopbackConn) SetDeadline(time.Time) error      { return nil }

type runStoreTokenVerifier struct {
	store *app.RunTokenStore
}

func (v runStoreTokenVerifier) VerifyBearerToken(ctx context.Context, rawToken, _ string) (*middleware.Principal, error) {
	scope, err := v.store.VerifyRunToken(ctx, rawToken)
	if err != nil {
		return nil, err
	}
	return &middleware.Principal{
		Kind:   string(middleware.RoleAgentRun),
		Role:   middleware.RoleAgentRun,
		Scopes: middleware.DefaultAgentRunScopes(),
		AgentScope: &middleware.AgentScope{
			RunID:      scope.RunID,
			SessionID:  scope.SessionID,
			BotID:      scope.BotID,
			ProjectID:  scope.ProjectID,
			WorktreeID: scope.WorktreeID,
			SwarmID:    scope.SwarmID,
			DispatchID: scope.DispatchID,
		},
	}, nil
}

func (runStoreTokenVerifier) VerifyStreamTicket(_ context.Context, _, _ string) (*middleware.Principal, error) {
	return nil, errno.AuthUnauthenticated
}

func initBridgeTestGitRepo(t *testing.T, dir string) {
	t.Helper()
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.email", "test@ello.local")
	runGit("config", "user.name", "Ello Test")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# repo\n"), 0o644); err != nil {
		t.Fatalf("write README: %v", err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "initial")
}

// TestUnifiedWorkbenchAndWorktreeAgentRoutesEndToEnd exercises all unified
// /v1/workbench/* and /v1/worktrees/* Agent Run routes behind RouteAuth
// (401 without token, 403 forged headers, 200/201 with valid ELLO_RUN_TOKEN).
func TestUnifiedWorkbenchAndWorktreeAgentRoutesEndToEnd(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	db, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "bridge10.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	initBridgeTestGitRepo(t, repoDir)
	repoReal, _ := git.CanonicalizePath(repoDir)

	browser, err := wssvc.NewDirectoryBrowser(wssvc.DirectoryBrowserConfig{
		AllowedBrowseRoots: []string{tmp},
	})
	if err != nil {
		t.Fatalf("NewDirectoryBrowser: %v", err)
	}
	wsSvc := wssvc.NewService(wssvc.ServiceConfig{
		DB:               db,
		Browser:          browser,
		GitRunner:        git.NewRunner(nil),
		WorktreesBaseDir: filepath.Join(tmp, "worktrees"),
	})
	demoName := "demo"
	proj, err := wsSvc.RegisterProject(ctx, repoReal, &demoName, nil, "")
	if err != nil {
		t.Fatalf("RegisterProject: %v", err)
	}
	wts, err := wsSvc.ListWorktrees(ctx, proj.GetId(), false, "", 10)
	if err != nil || len(wts.GetItems()) == 0 {
		t.Fatalf("ListWorktrees: %v len=%d", err, len(wts.GetItems()))
	}
	primaryWT := wts.GetItems()[0].GetId()

	now := db.NowISO()
	b1, b2, sid, sid2 := "bot_wb1", "bot_wb2", "sess_wb1", "sess_wb2"
	for _, b := range []*model.Bot{
		{ID: b1, Name: "wb-owner", NameKey: "wb-owner", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: b2, Name: "wb-target", NameKey: "wb-target", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterDB.Create(b).Error; err != nil {
			t.Fatalf("seed bot: %v", err)
		}
	}
	pid := proj.GetId()
	for _, sess := range []*model.Session{
		{ID: sid, SessionKind: "project", BotID: b1, ProjectID: &pid, WorktreeID: &primaryWT, HarnessID: "native", Title: "wb", Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: sid2, SessionKind: "project", BotID: b2, ProjectID: &pid, WorktreeID: &primaryWT, HarnessID: "native", Title: "wb2", Revision: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterDB.Create(sess).Error; err != nil {
			t.Fatalf("seed session: %v", err)
		}
	}

	terms := terminal.NewService(terminal.ServiceConfig{DB: db})
	t.Cleanup(func() { _ = terms.Close() })
	wbSvc := workbench.NewService(workbench.ServiceConfig{DB: db, ElloHome: tmp, Terminals: terms})
	wtInternal := wsrt.NewInternalWorktreeService(db, wsSvc)

	tokens := app.NewRunTokenStore()
	runTok, err := tokens.Issue(workitem.InternalCallerScope{
		RunID: "run_wb1", SessionID: sid, BotID: b1, ProjectID: &pid,
	}, app.DefaultRunTokenTTL)
	if err != nil {
		t.Fatalf("Issue token b1: %v", err)
	}
	runTok2, err := tokens.Issue(workitem.InternalCallerScope{
		RunID: "run_wb2", SessionID: sid2, BotID: b2, ProjectID: &pid,
	}, app.DefaultRunTokenTTL)
	if err != nil {
		t.Fatalf("Issue token b2: %v", err)
	}

	wsH := wshandler.NewHandler(browser, wsSvc, nil, wshandler.WithInternalWorktrees(wtInternal))
	wsrtH := wsrthandler.NewHandler(nil, nil, nil, terms, nil, wbSvc)
	srv := server.New(server.WithCustomBinder(pack.NewStrictBinder()))
	srv.Use(func(reqCtx context.Context, c *hertzapp.RequestContext) {
		c.SetConn(testLoopbackConn{})
		c.Next(reqCtx)
	})
	routeCfg := middleware.RouteMiddlewareConfig{
		Verifier: runStoreTokenVerifier{store: tokens},
	}
	wsrouter.RegisterProtected(srv, wsH, routeCfg)
	wsrtrouter.RegisterProtected(srv, wsrtH, routeCfg)

	doReq := func(method, path, tok string, extraHeaders map[string]string, body any) *ut.ResponseRecorder {
		var bodyOpt *ut.Body
		if body != nil {
			raw, _ := json.Marshal(body)
			bodyOpt = &ut.Body{Body: bytes.NewReader(raw), Len: len(raw)}
		}
		hdrs := []ut.Header{{Key: "Content-Type", Value: "application/json"}}
		if tok != "" {
			hdrs = append(hdrs, ut.Header{Key: "Authorization", Value: "Bearer " + tok})
		}
		for k, v := range extraHeaders {
			hdrs = append(hdrs, ut.Header{Key: k, Value: v})
		}
		return ut.PerformRequest(srv.Engine, method, path, bodyOpt, hdrs...)
	}

	// Missing token -> 401; forged header -> 403 SWARM_SCOPE_FORBIDDEN.
	if rec := doReq(http.MethodGet, "/v1/workbench/list", "", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth workbench/list = %d, want 401", rec.Code)
	}
	if rec := doReq(http.MethodGet, "/v1/workbench/list", runTok, map[string]string{"X-Ello-Bot-Id": b2}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("forged X-Ello-Bot-Id = %d, want 403", rec.Code)
	}

	// Workbench 6 unified /v1/ routes.
	if rec := doReq(http.MethodPost, "/v1/workbench/browser/open", runTok, nil, map[string]any{
		"url": "http://127.0.0.1:18080/demo",
	}); rec.Code != http.StatusOK {
		t.Fatalf("workbench/browser/open = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/v1/workbench/file/open", runTok, nil, map[string]any{
		"path": "README.md",
	}); rec.Code != http.StatusOK {
		t.Fatalf("workbench/file/open = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/v1/workbench/terminals/run", runTok, nil, map[string]any{
		"cmd": "echo hello", "name": "t1",
	}); rec.Code != http.StatusOK {
		t.Fatalf("workbench/terminals/run = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/v1/workbench/stage", runTok, nil, map[string]any{
		"cmd": "echo stage", "name": "st1", "url": "http://127.0.0.1:18081/app",
	}); rec.Code != http.StatusOK {
		t.Fatalf("workbench/stage = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/v1/workbench/list", runTok, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("workbench/list = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/v1/workbench/cleanup", runTok, nil, map[string]any{
		"all_owned": true,
	}); rec.Code != http.StatusOK {
		t.Fatalf("workbench/cleanup = %d %s", rec.Code, rec.Body.String())
	}

	// Worktree 4 unified /v1/ routes.
	if rec := doReq(http.MethodGet, "/v1/worktrees/ps", runTok, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/worktrees/ps = %d %s", rec.Code, rec.Body.String())
	}
	rec := doReq(http.MethodPost, "/v1/projects/"+pid+"/worktrees", runTok, nil, map[string]any{
		"branch": "feat/unified-wt-test", "create_branch": true, "acquire_lease": true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/projects/%s/worktrees = %d %s", pid, rec.Code, rec.Body.String())
	}
	var createResp struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createResp); err != nil || len(createResp.Items) == 0 {
		t.Fatalf("unexpected create worktree response: %s (err=%v)", rec.Body.String(), err)
	}
	newWTID := createResp.Items[0].ID

	if rec = doReq(http.MethodPost, "/v1/worktrees/"+newWTID+"/handover", runTok, nil, map[string]any{
		"target_bot_id": b2,
	}); rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/worktrees/%s/handover = %d %s", newWTID, rec.Code, rec.Body.String())
	}
	// After handover, previous owner b1 no longer owns or holds a lease -> 403 FORBIDDEN.
	if rec = doReq(http.MethodPost, "/v1/worktrees/"+newWTID+"/release", runTok, nil, map[string]any{
		"delete_worktree": true, "delete_branch": true,
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("previous owner POST /v1/worktrees/%s/release = %d %s, want 403", newWTID, rec.Code, rec.Body.String())
	}
	// New owner b2 holds the handed-over worktree and can release and delete it cleanly.
	if rec = doReq(http.MethodPost, "/v1/worktrees/"+newWTID+"/release", runTok2, nil, map[string]any{
		"delete_worktree": true, "delete_branch": true,
	}); rec.Code != http.StatusOK {
		t.Fatalf("new owner POST /v1/worktrees/%s/release = %d %s", newWTID, rec.Code, rec.Body.String())
	}
}
