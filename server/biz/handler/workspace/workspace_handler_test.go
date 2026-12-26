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

	wshandler "github.com/LunaY77/ello/server/biz/handler/workspace"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	wsrouter "github.com/LunaY77/ello/server/biz/router/workspace"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/biz/service/workspace/git"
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

func startHandlerTestServer(t *testing.T, rootReal string) (string, func()) {
	t.Helper()
	middleware.RegisterGoPoolPanicHandler(nil)

	bundle, err := wssvc.OpenSQLiteBundle(context.Background(), wssvc.SQLiteBundleConfig{
		DBPath:             filepath.Join(t.TempDir(), "ws-handler.db"),
		AllowedBrowseRoots: []string{rootReal},
		WorktreesBaseDir:   filepath.Join(rootReal, ".wt-hdl"),
	})
	if err != nil {
		t.Fatalf("OpenSQLiteBundle: %v", err)
	}

	handler := wshandler.NewHandler(bundle.Browser, bundle.Service, bundle.PRs)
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
		middleware.Auth(staticVerifier{token: "ws-admin-token"}),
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

	return srvAddr, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = h.Shutdown(ctx)
		_ = bundle.Close()
	}
}

func doReq(t *testing.T, method, url, token string, body any) (*http.Response, []byte) {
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

// TestWorkspaceHandlerValidationAndOpenAPIContract verifies strict JSON field
// validation (422), auth enforcement (401), unknown field rejection, and
// docs/openapi.json 36-route & non-body path-param stripping contract.
func TestWorkspaceHandlerValidationAndOpenAPIContract(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	rootReal, _ := git.CanonicalizePath(root)
	addr, cleanup := startHandlerTestServer(t, rootReal)
	defer cleanup()

	base := "http://" + addr
	tok := "ws-admin-token"

	// 1. Unauthenticated request must return 401.
	resp, _ := doReq(t, http.MethodGet, base+"/v1/projects", "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /v1/projects = %d, want 401", resp.StatusCode)
	}

	// 2. Query validation -> 422 VALIDATION_ERROR.
	badQueries := []string{
		"/v1/fs/dirs?limit=0",
		"/v1/fs/dirs?limit=501",
		"/v1/fs/dirs?include_hidden=notabool",
		"/v1/projects?limit=0",
		"/v1/projects?limit=201",
	}
	for _, q := range badQueries {
		r, b := doReq(t, http.MethodGet, base+q, tok, nil)
		if r.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("GET %s = %d, want 422 (%s)", q, r.StatusCode, string(b))
		}
	}

	// 3. Unknown body field / blank required fields / conflicting notes alias -> 422.
	badBodies := []struct {
		method string
		path   string
		body   map[string]any
	}{
		{http.MethodPost, "/v1/projects", map[string]any{"root_path": "   "}},
		{http.MethodPost, "/v1/projects", map[string]any{"root_path": rootReal, "extra_field": true}},
		{http.MethodPatch, "/v1/projects/proj_missing", map[string]any{"pid": "leaked", "expected_revision": 1}},
		{http.MethodPatch, "/v1/worktrees/wt_missing", map[string]any{"expected_revision": 1, "notes": "a", "notes_md": "b"}},
		{http.MethodPatch, "/v1/worktrees/wt_missing", map[string]any{"expected_revision": 1, "pr_url": "ftp://invalid"}},
		{http.MethodPatch, "/v1/worktrees/wt_missing", map[string]any{
			"expected_revision": 1,
			"linked_refs":       []map[string]any{{"kind": "bogus", "url": "javascript:alert(1)"}},
		}},
		{http.MethodPatch, "/v1/worktrees/wt_missing", map[string]any{
			"expected_revision": 1,
			"linked_refs":       []map[string]any{{"kind": "pr", "url": "javascript:alert(2)"}},
		}},
		{http.MethodPatch, "/v1/worktrees/wt_missing", map[string]any{
			"expected_revision": 1,
			"linked_refs":       []map[string]any{{"kind": "issue", "url": "file:///etc/passwd"}},
		}},
		{http.MethodPost, "/v1/worktrees/wt_missing/git/stage", map[string]any{"all_files": false}},
		{http.MethodPost, "/v1/worktrees/wt_missing/git/discard", map[string]any{"all_files": false}},
		{http.MethodPost, "/v1/worktrees/wt_missing/git/commit", map[string]any{"message": "   "}},
		{http.MethodPost, "/v1/worktrees/wt_missing/handover", map[string]any{"target_bot_id": "   "}},
	}
	for _, tc := range badBodies {
		r, b := doReq(t, tc.method, base+tc.path, tok, tc.body)
		if r.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("%s %s = %d, want 422 (%s)", tc.method, tc.path, r.StatusCode, string(b))
		}
	}

	// 4. Not-found routes return 404 RESOURCE_NOT_FOUND.
	r404, b404 := doReq(t, http.MethodGet, base+"/v1/projects/clone/clone_missing", tok, nil)
	if r404.StatusCode != http.StatusNotFound {
		t.Fatalf("GET missing clone job = %d, want 404 (%s)", r404.StatusCode, string(b404))
	}

	// 5. Verify docs/openapi.json exposes all 36 routes and strips non-body path params.
	verifyPublicOpenAPIContract(t)
}

func verifyPublicOpenAPIContract(t *testing.T) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "docs", "openapi.json"))
	if err != nil {
		t.Fatalf("read docs/openapi.json: %v", err)
	}
	var doc struct {
		Paths      map[string]map[string]any `json:"paths"`
		Components struct {
			Schemas map[string]struct {
				Properties map[string]any `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal docs/openapi.json: %v", err)
	}
	requiredRoutes := [][2]string{
		{"get", "/v1/fs/dirs"},
		{"get", "/v1/projects"},
		{"post", "/v1/projects"},
		{"post", "/v1/projects/clone"},
		{"get", "/v1/projects/clone/{job_id}"},
		{"post", "/v1/projects/init"},
		{"get", "/v1/projects/{pid}"},
		{"patch", "/v1/projects/{pid}"},
		{"delete", "/v1/projects/{pid}"},
		{"get", "/v1/projects/{pid}/repos"},
		{"post", "/v1/projects/{pid}/repos/rescan"},
		{"get", "/v1/projects/{pid}/worktrees"},
		{"post", "/v1/projects/{pid}/worktrees"},
		{"get", "/v1/projects/{pid}/worktrees/git"},
		{"post", "/v1/projects/{pid}/worktrees/prune"},
		{"get", "/v1/worktrees/{wid}"},
		{"patch", "/v1/worktrees/{wid}"},
		{"delete", "/v1/worktrees/{wid}"},
		{"post", "/v1/worktrees/{wid}/sleep"},
		{"post", "/v1/worktrees/{wid}/wake"},
		{"post", "/v1/worktrees/{wid}/handover"},
		{"get", "/v1/worktrees/{wid}/git/status"},
		{"get", "/v1/worktrees/{wid}/git/diff"},
		{"post", "/v1/worktrees/{wid}/git/stage"},
		{"post", "/v1/worktrees/{wid}/git/unstage"},
		{"post", "/v1/worktrees/{wid}/git/commit"},
		{"post", "/v1/worktrees/{wid}/git/merge"},
		{"post", "/v1/worktrees/{wid}/git/push"},
		{"post", "/v1/worktrees/{wid}/git/checkpoints"},
		{"post", "/v1/worktrees/{wid}/git/restore"},
		{"post", "/v1/worktrees/{wid}/git/hunks/stage"},
		{"post", "/v1/worktrees/{wid}/git/hunks/unstage"},
		{"post", "/v1/worktrees/{wid}/git/hunks/discard"},
		{"post", "/v1/worktrees/{wid}/git/discard"},
		{"post", "/v1/worktrees/{wid}/git/commit-message"},
		{"get", "/v1/worktrees/{wid}/prs"},
	}
	for _, r := range requiredRoutes {
		ops, ok := doc.Paths[r[1]]
		if !ok {
			t.Fatalf("docs/openapi.json missing path %s", r[1])
		}
		if _, hasMethod := ops[r[0]]; !hasMethod {
			t.Fatalf("docs/openapi.json missing %s %s", strings.ToUpper(r[0]), r[1])
		}
	}
	for p := range doc.Paths {
		if strings.Contains(p, "/internal/") {
			t.Fatalf("docs/openapi.json leaked internal path: %s", p)
		}
	}
	if s, ok := doc.Components.Schemas["ProjectPatchRequest"]; ok {
		if _, leaked := s.Properties["pid"]; leaked {
			t.Fatalf("ProjectPatchRequest leaked path param pid: %+v", s.Properties)
		}
	}
	if s, ok := doc.Components.Schemas["WorktreePatchRequest"]; ok {
		if _, leaked := s.Properties["wid"]; leaked {
			t.Fatalf("WorktreePatchRequest leaked path param wid: %+v", s.Properties)
		}
	}
}
