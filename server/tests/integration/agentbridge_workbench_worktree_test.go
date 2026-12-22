package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"

	"github.com/LunaY77/ello/server/biz/app"
	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	bridgehandler "github.com/LunaY77/ello/server/biz/handler/agentbridge"
	"github.com/LunaY77/ello/server/biz/pack"
	agentbridgerouter "github.com/LunaY77/ello/server/biz/router/agentbridge"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/biz/service/workspace/git"
	wsrt "github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/biz/service/workspacert/terminal"
	"github.com/LunaY77/ello/server/biz/service/workspacert/workbench"
)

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

// TestInternalWorkbenchAndWorktree10RoutesEndToEnd exercises all 10 internal
// workbench and worktree routes behind requireRunTokenMiddleware (401 without
// token, 403 forged headers, 200/201 with valid ELLO_RUN_TOKEN).
func TestInternalWorkbenchAndWorktree10RoutesEndToEnd(t *testing.T) {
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

	h := bridgehandler.NewHandler(nil, nil, nil, nil, nil,
		bridgehandler.WithWorkbench(wbSvc),
		bridgehandler.WithWorktree(wtInternal),
	)
	srv := server.New(server.WithCustomBinder(pack.NewStrictBinder()))
	agentbridgerouter.RegisterProtected(srv, h, agentbridgerouter.MiddlewareConfig{RunTokens: tokens})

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
	if rec := doReq(http.MethodGet, "/internal/v1/workbench/list", "", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth workbench/list = %d, want 401", rec.Code)
	}
	if rec := doReq(http.MethodGet, "/internal/v1/workbench/list", runTok, map[string]string{"X-Ello-Bot-Id": b2}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("forged X-Ello-Bot-Id = %d, want 403", rec.Code)
	}

	// Workbench 6 internal routes.
	if rec := doReq(http.MethodPost, "/internal/v1/workbench/browser/open", runTok, nil, map[string]any{
		"url": "http://127.0.0.1:18080/demo",
	}); rec.Code != http.StatusOK {
		t.Fatalf("workbench/browser/open = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/internal/v1/workbench/file/open", runTok, nil, map[string]any{
		"path": "README.md",
	}); rec.Code != http.StatusOK {
		t.Fatalf("workbench/file/open = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/internal/v1/workbench/terminal/run", runTok, nil, map[string]any{
		"cmd": "echo hello", "name": "t1",
	}); rec.Code != http.StatusOK {
		t.Fatalf("workbench/terminal/run = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/internal/v1/workbench/stage", runTok, nil, map[string]any{
		"cmd": "echo stage", "name": "st1", "url": "http://127.0.0.1:18081/app",
	}); rec.Code != http.StatusOK {
		t.Fatalf("workbench/stage = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/internal/v1/workbench/list", runTok, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("workbench/list = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/internal/v1/workbench/cleanup", runTok, nil, map[string]any{
		"all_owned": true,
	}); rec.Code != http.StatusOK {
		t.Fatalf("workbench/cleanup = %d %s", rec.Code, rec.Body.String())
	}

	// Worktree 4 internal routes.
	if rec := doReq(http.MethodGet, "/internal/v1/worktree", runTok, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("GET /internal/v1/worktree = %d %s", rec.Code, rec.Body.String())
	}
	rec := doReq(http.MethodPost, "/internal/v1/worktree/create", runTok, nil, map[string]any{
		"branch": "feat/internal-test", "create_branch": true, "acquire_lease": true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /internal/v1/worktree/create = %d %s", rec.Code, rec.Body.String())
	}
	var createResp struct {
		OK   bool `json:"ok"`
		Data struct {
			Worktrees []struct {
				ID string `json:"id"`
			} `json:"worktrees"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createResp); err != nil || !createResp.OK || len(createResp.Data.Worktrees) == 0 {
		t.Fatalf("unexpected worktree/create response: %s (err=%v)", rec.Body.String(), err)
	}
	newWTID := createResp.Data.Worktrees[0].ID

	if rec = doReq(http.MethodPost, "/internal/v1/worktree/handover", runTok, nil, map[string]any{
		"worktree_id": newWTID, "target_bot_id": b2,
	}); rec.Code != http.StatusOK {
		t.Fatalf("POST /internal/v1/worktree/handover = %d %s", rec.Code, rec.Body.String())
	}
	// After handover, previous owner b1 no longer owns or holds a lease -> 403 FORBIDDEN.
	if rec = doReq(http.MethodPost, "/internal/v1/worktree/release", runTok, nil, map[string]any{
		"worktree_id": newWTID, "delete_worktree": true, "delete_branch": true,
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("previous owner POST /internal/v1/worktree/release = %d %s, want 403", rec.Code, rec.Body.String())
	}
	// New owner b2 holds the handed-over worktree and can release and delete it cleanly.
	if rec = doReq(http.MethodPost, "/internal/v1/worktree/release", runTok2, nil, map[string]any{
		"worktree_id": newWTID, "delete_worktree": true, "delete_branch": true,
	}); rec.Code != http.StatusOK {
		t.Fatalf("new owner POST /internal/v1/worktree/release = %d %s", rec.Code, rec.Body.String())
	}
}
