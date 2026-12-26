package workspace_test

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

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	wshandler "github.com/LunaY77/ello/server/biz/handler/workspace"
	"github.com/LunaY77/ello/server/biz/middleware"
	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/biz/pack"
	wsrouter "github.com/LunaY77/ello/server/biz/router/workspace"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/biz/service/workspace/git"
	"github.com/LunaY77/ello/server/biz/service/workspace/prs"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type staticAdminVerifier struct {
	token string
}

func (v staticAdminVerifier) VerifyBearerToken(_ context.Context, rawToken, _ string) (*middleware.Principal, error) {
	if rawToken != v.token {
		return nil, errno.AuthUnauthenticated
	}
	return &middleware.Principal{DeviceID: "local_admin", Role: middleware.RoleLocalAdmin, Scopes: []string{"*"}}, nil
}

func (v staticAdminVerifier) VerifyStreamTicket(_ context.Context, _, _ string) (*middleware.Principal, error) {
	return nil, errno.AuthUnauthenticated
}

func startFullWorkspaceHTTPServer(t *testing.T, rootReal string) (addr string, db *dal.DBPair, browser *wssvc.DirectoryBrowser, cleanup func()) {
	t.Helper()
	ensureWorkspaceGoPoolPanicHandler()

	pair := openTestDB(t)
	br, err := wssvc.NewDirectoryBrowser(wssvc.DirectoryBrowserConfig{AllowedBrowseRoots: []string{rootReal}})
	if err != nil {
		t.Fatalf("NewDirectoryBrowser: %v", err)
	}
	svc := wssvc.NewService(wssvc.ServiceConfig{
		DB:               pair,
		Browser:          br,
		WorktreesBaseDir: filepath.Join(rootReal, ".wt-e2e"),
	})
	prSvc := prs.NewService(prs.Config{Workspace: svc})

	t.Setenv("HOME", rootReal)
	t.Setenv("USERPROFILE", rootReal)
	handler := wshandler.NewHandler(br, svc, prSvc)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 127.0.0.1:0: %v", err)
	}
	srvAddr := ln.Addr().String()
	h := server.New(
		server.WithListener(ln),
		server.WithTransport(standard.NewTransporter),
		server.WithCustomBinder(pack.NewStrictBinder()),
		server.WithExitWaitTime(500*time.Millisecond),
	)
	h.Use(middleware.Recovery(), middleware.RequestID())
	wsrouter.RegisterWithMiddleware(
		h,
		handler,
		nil,
		middleware.Auth(staticAdminVerifier{token: "ws-admin-token"}),
		middleware.RequireRole(middleware.RoleLocalAdmin, middleware.RoleUIClient),
		middleware.Idempotency(middleware.NewMemoryIdempotencyStore()),
	)

	go func() { _ = h.Run() }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, dErr := net.DialTimeout("tcp", srvAddr, 100*time.Millisecond)
		if dErr == nil {
			_ = conn.Close()
			break
		}
		runtime.Gosched()
	}

	return srvAddr, pair, br, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = h.Shutdown(ctx)
		br.Close()
	}
}

func doHTTPJSON(t *testing.T, method, url string, body any, headers map[string]string) (*http.Response, []byte) {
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
	req.Header.Set("Authorization", "Bearer ws-admin-token")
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

// TestAll36WorkspaceGitRoutesEndToEnd exercises all 36 public HTTP routes from
// all 36 Workspace & Git routes over a live Hertz standard.NewTransporter server
// backed by real SQLite WAL (with FK enforcement) and real temporary Git repos.
func TestAll36WorkspaceGitRoutesEndToEnd(t *testing.T) {
	root := t.TempDir()
	rootReal, _ := git.CanonicalizePath(root)
	t.Setenv("HOME", rootReal)
	t.Setenv("USERPROFILE", rootReal)

	bareRemote := filepath.Join(rootReal, "origin.git")
	if err := os.MkdirAll(bareRemote, 0o755); err != nil {
		t.Fatalf("mkdir bare: %v", err)
	}
	runGitTest(t, bareRemote, "init", "--bare", "-b", "main")

	repoDir := filepath.Join(rootReal, "demo-repo")
	initTestRepo(t, repoDir)
	runGitTest(t, repoDir, "remote", "add", "origin", bareRemote)
	runGitTest(t, repoDir, "push", "-u", "origin", "main")

	addr, db, br, cleanup := startFullWorkspaceHTTPServer(t, rootReal)
	defer cleanup()
	base := "http://" + addr

	seedBot(t, db, "bot_01E2EBOT0000000000000001", "DevBot", "native", false)

	// 1. GET /v1/fs/dirs
	resp, raw := doHTTPJSON(t, http.MethodGet, base+"/v1/fs/dirs?path="+rootReal, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/fs/dirs = %d %s", resp.StatusCode, string(raw))
	}
	var dirListing wsmodel.DirectoryListing
	if err := json.Unmarshal(raw, &dirListing); err != nil || len(dirListing.Entries) == 0 {
		t.Fatalf("unexpected DirectoryListing: %s err=%v", string(raw), err)
	}

	// 2. POST /v1/projects (with Idempotency-Key replay & conflict)
	idemHdr := map[string]string{"Idempotency-Key": "idem-create-proj-1"}
	resp, raw = doHTTPJSON(t, http.MethodPost, base+"/v1/projects", map[string]any{"root_path": repoDir}, idemHdr)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/projects = %d %s", resp.StatusCode, string(raw))
	}
	var proj wsmodel.ProjectInfo
	_ = json.Unmarshal(raw, &proj)
	respReplay, rawReplay := doHTTPJSON(t, http.MethodPost, base+"/v1/projects", map[string]any{"root_path": repoDir}, idemHdr)
	if respReplay.StatusCode != http.StatusCreated || string(rawReplay) != string(raw) {
		t.Fatalf("expected idempotent replay, got %d %s", respReplay.StatusCode, string(rawReplay))
	}
	respConflict, _ := doHTTPJSON(t, http.MethodPost, base+"/v1/projects", map[string]any{"root_path": bareRemote}, idemHdr)
	if respConflict.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 IDEMPOTENCY_CONFLICT, got %d", respConflict.StatusCode)
	}

	// 3-7. list, get, patch, repos, rescan
	resp, raw = doHTTPJSON(t, http.MethodGet, base+"/v1/projects?limit=20", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), proj.Id) {
		t.Fatalf("GET /v1/projects = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodGet, base+"/v1/projects/"+proj.Id, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/projects/{pid} = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPatch, base+"/v1/projects/"+proj.Id, map[string]any{
		"expected_revision": 1,
		"name":              "Demo Renamed",
		"gh_account":        map[string]any{"host": "github.com", "user": "LunaY77"},
	}, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"Demo Renamed"`) {
		t.Fatalf("PATCH /v1/projects/{pid} = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPatch, base+"/v1/projects/"+proj.Id, map[string]any{
		"expected_revision": 2,
		"default_branch":    "--output=" + filepath.ToSlash(filepath.Join(rootReal, "pwn.txt")),
	}, nil)
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("PATCH /v1/projects/{pid} with --output default_branch unexpectedly succeeded: %s", string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodGet, base+"/v1/projects/"+proj.Id+"/repos", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/projects/{pid}/repos = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPost, base+"/v1/projects/"+proj.Id+"/repos/rescan", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/projects/{pid}/repos/rescan = %d %s", resp.StatusCode, string(raw))
	}

	// 8-9. init & delete project
	resp, raw = doHTTPJSON(t, http.MethodPost, base+"/v1/projects/init", map[string]any{
		"parent_dir":       rootReal,
		"name":             "inited-via-http",
		"default_branch":   "main",
		"create_gitignore": true,
		"create_readme":    true,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/projects/init = %d %s", resp.StatusCode, string(raw))
	}
	var initResp wsmodel.ProjectInitResponse
	_ = json.Unmarshal(raw, &initResp)
	resp, _ = doHTTPJSON(t, http.MethodDelete, base+"/v1/projects/"+initResp.Project.Id, nil, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /v1/projects/{pid} = %d, want 204", resp.StatusCode)
	}

	// 10-11. clone & poll clone job
	resp, raw = doHTTPJSON(t, http.MethodPost, base+"/v1/projects/clone", map[string]any{
		"git_url":    bareRemote,
		"parent_dir": rootReal,
		"name":       "cloned-via-http",
	}, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /v1/projects/clone = %d %s", resp.StatusCode, string(raw))
	}
	var cloneJob wsmodel.CloneJob
	_ = json.Unmarshal(raw, &cloneJob)
	_, _ = br.WaitCloneJob(context.Background(), cloneJob.JobId)
	resp, raw = doHTTPJSON(t, http.MethodGet, base+"/v1/projects/clone/"+cloneJob.JobId, nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"completed"`) {
		t.Fatalf("GET /v1/projects/clone/{job_id} = %d %s", resp.StatusCode, string(raw))
	}

	// 12-15. project worktrees create, list, git list, prune
	resp, raw = doHTTPJSON(t, http.MethodPost, base+"/v1/projects/"+proj.Id+"/worktrees", map[string]any{
		"branch":       "feat/e2e-wt",
		"display_name": "E2E WT",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/projects/{pid}/worktrees = %d %s", resp.StatusCode, string(raw))
	}
	var wtCreate wsmodel.WorktreeCreateResponse
	_ = json.Unmarshal(raw, &wtCreate)
	wid := wtCreate.Worktree.Id
	wtPath := wtCreate.Worktree.Path

	resp, raw = doHTTPJSON(t, http.MethodGet, base+"/v1/projects/"+proj.Id+"/worktrees", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), wid) {
		t.Fatalf("GET /v1/projects/{pid}/worktrees = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodGet, base+"/v1/projects/"+proj.Id+"/worktrees/git", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/projects/{pid}/worktrees/git = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPost, base+"/v1/projects/"+proj.Id+"/worktrees/prune", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/projects/{pid}/worktrees/prune = %d %s", resp.StatusCode, string(raw))
	}

	// 16-20. get, patch, sleep, wake, handover
	resp, raw = doHTTPJSON(t, http.MethodGet, base+"/v1/worktrees/"+wid, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/worktrees/{wid} = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPatch, base+"/v1/worktrees/"+wid, map[string]any{
		"expected_revision": 1,
		"display_name":      "E2E WT Updated",
		"kanban_status":     "in_review",
		"notes":             "some notes",
		"pr_url":            "https://github.com/LunaY77/ello/pull/180",
	}, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"in_review"`) {
		t.Fatalf("PATCH /v1/worktrees/{wid} = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPost, base+"/v1/worktrees/"+wid+"/sleep", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"sleeping"`) {
		t.Fatalf("POST /v1/worktrees/{wid}/sleep = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPost, base+"/v1/worktrees/"+wid+"/wake", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"active"`) {
		t.Fatalf("POST /v1/worktrees/{wid}/wake = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPost, base+"/v1/worktrees/"+wid+"/handover", map[string]any{
		"target_bot_id": "bot_01E2EBOT0000000000000001",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/worktrees/{wid}/handover = %d %s", resp.StatusCode, string(raw))
	}

	// 21-35. Git operations: status, diff, checkpoints, hunks, restore, stage, unstage, commit-message, commit, push, discard, merge, prs
	if err := os.WriteFile(filepath.Join(wtPath, "app.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"changed\")\n}\n"), 0o644); err != nil {
		t.Fatalf("modify app.go: %v", err)
	}
	resp, raw = doHTTPJSON(t, http.MethodGet, base+"/v1/worktrees/"+wid+"/git/status", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"is_clean":false`) {
		t.Fatalf("GET git/status = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodGet, base+"/v1/worktrees/"+wid+"/git/diff?scope=uncommitted&include_hunks=true", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"app.go"`) {
		t.Fatalf("GET git/diff = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPost, base+"/v1/worktrees/"+wid+"/git/checkpoints", map[string]any{"message": "e2e-cp"}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST git/checkpoints = %d %s", resp.StatusCode, string(raw))
	}
	var cp wsmodel.GitCheckpointResult
	_ = json.Unmarshal(raw, &cp)

	patch := runGitTest(t, wtPath, "diff", "--unified=3", "--", "app.go")
	resp, raw = doHTTPJSON(t, http.MethodPost, base+"/v1/worktrees/"+wid+"/git/hunks/stage", map[string]any{"patch": patch}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST git/hunks/stage = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPost, base+"/v1/worktrees/"+wid+"/git/hunks/unstage", map[string]any{"patch": patch}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST git/hunks/unstage = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPost, base+"/v1/worktrees/"+wid+"/git/hunks/discard", map[string]any{"patch": patch}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST git/hunks/discard = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPost, base+"/v1/worktrees/"+wid+"/git/restore", map[string]any{"checkpoint_ref": cp.CheckpointRef}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST git/restore = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPost, base+"/v1/worktrees/"+wid+"/git/stage", map[string]any{"paths": []string{"app.go"}}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST git/stage = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPost, base+"/v1/worktrees/"+wid+"/git/unstage", map[string]any{"all_files": true}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST git/unstage = %d %s", resp.StatusCode, string(raw))
	}
	resp, _ = doHTTPJSON(t, http.MethodPost, base+"/v1/worktrees/"+wid+"/git/stage", map[string]any{"all_files": true}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-stage failed: %d", resp.StatusCode)
	}
	resp, raw = doHTTPJSON(t, http.MethodPost, base+"/v1/worktrees/"+wid+"/git/commit-message", map[string]any{"hint": "update greeting"}, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "update greeting") {
		t.Fatalf("POST git/commit-message = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPost, base+"/v1/worktrees/"+wid+"/git/commit", map[string]any{
		"message": "feat: e2e commit\n\nCo-Authored-By: Claude <noreply@anthropic.com>",
	}, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"stripped_coauthors_count":1`) {
		t.Fatalf("POST git/commit = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPost, base+"/v1/worktrees/"+wid+"/git/push", map[string]any{
		"remote":       "origin",
		"set_upstream": true,
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST git/push = %d %s", resp.StatusCode, string(raw))
	}
	_ = os.WriteFile(filepath.Join(wtPath, "app.go"), []byte("package main\n\nfunc main() { println(\"temp\") }\n"), 0o644)
	resp, raw = doHTTPJSON(t, http.MethodPost, base+"/v1/worktrees/"+wid+"/git/discard", map[string]any{"paths": []string{"app.go"}}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST git/discard = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPost, base+"/v1/worktrees/"+wid+"/git/merge", map[string]any{
		"source_branch": "main",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST git/merge = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodGet, base+"/v1/worktrees/"+wid+"/prs", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"available":false`) {
		t.Fatalf("GET /v1/worktrees/{wid}/prs = %d %s", resp.StatusCode, string(raw))
	}

	// 36. DELETE /v1/worktrees/{wid} (204)
	resp, _ = doHTTPJSON(t, http.MethodDelete, base+"/v1/worktrees/"+wid+"?delete_branch=true", nil, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /v1/worktrees/{wid} = %d, want 204", resp.StatusCode)
	}

	// Verify real SQLite change_events Outbox captured mutations.
	var outboxCount int64
	if err := db.ReaderDB.Model(&model.ChangeEvent{}).Count(&outboxCount).Error; err != nil || outboxCount < 8 {
		t.Fatalf("expected >=8 outbox change_events, got %d err=%v", outboxCount, err)
	}
}
