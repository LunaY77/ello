package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	wsrthandler "github.com/LunaY77/ello/server/biz/handler/workspacert"
	"github.com/LunaY77/ello/server/biz/pack"
	wsrtrouter "github.com/LunaY77/ello/server/biz/router/workspacert"
	wsfiles "github.com/LunaY77/ello/server/biz/service/workspacert/files"
	wsports "github.com/LunaY77/ello/server/biz/service/workspacert/ports"
	"github.com/LunaY77/ello/server/biz/service/workspacert/terminal"
	"github.com/LunaY77/ello/server/biz/service/workspacert/workbench"
)

type testWorkspaceRTEnv struct {
	engine     *server.Hertz
	db         *dal.DBPair
	projectID  string
	worktreeID string
	sessionID  string
	wtRoot     string
	terminals  *terminal.Service
}

func setupWorkspaceRTEnv(t *testing.T) *testWorkspaceRTEnv {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	db, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "wsrt.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	wtRoot := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(wtRoot, 0o755); err != nil {
		t.Fatalf("mkdir wtRoot: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtRoot, "hello.go"), []byte("package main\n// needle line\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatalf("seed hello.go: %v", err)
	}

	now := db.NowISO()
	pid, wid, bid, sid := "proj_wsrt_1", "wt_wsrt_1", "bot_wsrt_1", "sess_wsrt_1"
	if err := db.WriterDB.Create(&model.Project{
		ID: pid, Name: "wsrt", RootPath: wtRoot, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := db.WriterDB.Create(&model.Worktree{
		ID: wid, ProjectID: pid, Path: wtRoot, Branch: "main", SleepState: "active", IsPrimary: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed worktree: %v", err)
	}
	if err := db.WriterDB.Create(&model.Bot{
		ID: bid, Name: "wsrt-bot", NameKey: "wsrt-bot", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := db.WriterDB.Create(&model.Session{
		ID: sid, SessionKind: "project", BotID: bid, ProjectID: &pid, WorktreeID: &wid, HarnessID: "native",
		Title: "wsrt", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed session: %v", err)
	}

	comments := wsfiles.NewCodeCommentService(wsfiles.CodeCommentServiceConfig{DB: db})
	files := wsfiles.NewFileService(db, wsfiles.FileServiceConfig{})
	search := wsfiles.NewSearchService(db, wsfiles.SearchServiceConfig{})
	ports := wsports.NewScanner(wsports.Config{
		DB: db,
		SocketScanner: func(_ context.Context, _ map[int]*string) []wsports.RawListeningSocket {
			return nil
		},
	})
	terms := terminal.NewService(terminal.ServiceConfig{DB: db, PortInvalidator: ports.Invalidate})
	t.Cleanup(func() { _ = terms.Close() })
	ports.AddPIDProvider(terms)
	wb := workbench.NewService(workbench.ServiceConfig{DB: db, ElloHome: tmp, Terminals: terms})

	h := server.New(server.WithCustomBinder(pack.NewStrictBinder()))
	wsrtrouter.Register(h, wsrthandler.NewHandler(comments, files, search, terms, ports, wb))

	return &testWorkspaceRTEnv{
		engine:     h,
		db:         db,
		projectID:  pid,
		worktreeID: wid,
		sessionID:  sid,
		wtRoot:     wtRoot,
		terminals:  terms,
	}
}

func performWSRT(h *server.Hertz, method, path string, body any) *ut.ResponseRecorder {
	var bodyOpt *ut.Body
	if body != nil {
		raw, _ := json.Marshal(body)
		bodyOpt = &ut.Body{Body: bytes.NewReader(raw), Len: len(raw)}
	}
	return ut.PerformRequest(h.Engine, method, path, bodyOpt, ut.Header{Key: "Content-Type", Value: "application/json"})
}

// TestWorkspaceRuntime21PublicRoutesEndToEnd exercises all 21 Workspace Runtime
// HTTP routes: Code Comments (6), Worktree Files/Tree/Search (8), Terminals &
// Ports (6), and Workbench Ack (1).
func TestWorkspaceRuntime21PublicRoutesEndToEnd(t *testing.T) {
	env := setupWorkspaceRTEnv(t)

	// 1. Code Comments CRUD + batch-send.
	rec := performWSRT(env.engine, http.MethodPost, "/v1/code-comments", map[string]any{
		"session_id":  env.sessionID,
		"worktree_id": env.worktreeID,
		"file_path":   "hello.go",
		"start_line":  2,
		"end_line":    2,
		"side":        "new",
		"body":        "Check this comment",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/code-comments = %d %s", rec.Code, rec.Body.String())
	}
	var created wsfiles.CodeCommentView
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal comment: %v", err)
	}

	if rec = performWSRT(env.engine, http.MethodGet, "/v1/code-comments?worktree_id="+env.worktreeID, nil); rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/code-comments = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performWSRT(env.engine, http.MethodGet, "/v1/code-comments/"+created.ID, nil); rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/code-comments/{id} = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performWSRT(env.engine, http.MethodPatch, "/v1/code-comments/"+created.ID, map[string]any{
		"expected_revision": created.Revision,
		"body":              "Updated comment",
	}); rec.Code != http.StatusOK {
		t.Fatalf("PATCH /v1/code-comments/{id} = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performWSRT(env.engine, http.MethodPost, "/v1/code-comments/batch-send", map[string]any{
		"comment_ids": []string{created.ID},
	}); rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/code-comments/batch-send = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performWSRT(env.engine, http.MethodDelete, "/v1/code-comments/"+created.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /v1/code-comments/{id} = %d %s", rec.Code, rec.Body.String())
	}

	// 2. Worktree tree, search, files CRUD & rename.
	if rec = performWSRT(env.engine, http.MethodGet, "/v1/worktrees/"+env.worktreeID+"/tree", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET tree = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performWSRT(env.engine, http.MethodGet, "/v1/worktrees/"+env.worktreeID+"/search?mode=contents&q=needle", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET search = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performWSRT(env.engine, http.MethodPost, "/v1/worktrees/"+env.worktreeID+"/dirs", map[string]any{
		"path": "sub/dir",
	}); rec.Code != http.StatusCreated {
		t.Fatalf("POST dirs = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performWSRT(env.engine, http.MethodPost, "/v1/worktrees/"+env.worktreeID+"/files", map[string]any{
		"path":    "sub/dir/note.txt",
		"content": "v1",
	}); rec.Code != http.StatusCreated {
		t.Fatalf("POST files = %d %s", rec.Code, rec.Body.String())
	}
	var fileRes wsfiles.FileContentResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &fileRes)
	if rec = performWSRT(env.engine, http.MethodGet, "/v1/worktrees/"+env.worktreeID+"/files/content?path=sub/dir/note.txt", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET files/content = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performWSRT(env.engine, http.MethodPut, "/v1/worktrees/"+env.worktreeID+"/files/content", map[string]any{
		"path":          "sub/dir/note.txt",
		"content":       nil,
		"expected_etag": fileRes.ETag,
	}); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "common.validation_error") {
		t.Fatalf("PUT files/content with content=null = %d %s, want 422 common.validation_error", rec.Code, rec.Body.String())
	}
	if rec = performWSRT(env.engine, http.MethodPut, "/v1/worktrees/"+env.worktreeID+"/files/content", map[string]any{
		"path":          "sub/dir/note.txt",
		"content":       "v2",
		"expected_etag": fileRes.ETag,
	}); rec.Code != http.StatusOK {
		t.Fatalf("PUT files/content = %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &fileRes)
	if rec = performWSRT(env.engine, http.MethodPost, "/v1/worktrees/"+env.worktreeID+"/files/rename", map[string]any{
		"src_path": "sub/dir/note.txt",
		"dst_path": "sub/dir/renamed.txt",
	}); rec.Code != http.StatusOK {
		t.Fatalf("POST files/rename = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performWSRT(env.engine, http.MethodDelete, "/v1/worktrees/"+env.worktreeID+"/files?path=sub/dir/renamed.txt&expected_etag="+fileRes.ETag, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE files = %d %s", rec.Code, rec.Body.String())
	}

	// 3. Terminals, Ports, and Workbench Ack.
	rec = performWSRT(env.engine, http.MethodPost, "/v1/worktrees/"+env.worktreeID+"/terminals", map[string]any{
		"cols": 80, "rows": 24, "title": "test-term",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST terminals = %d %s", rec.Code, rec.Body.String())
	}
	var termSnap terminal.Snapshot
	_ = json.Unmarshal(rec.Body.Bytes(), &termSnap)

	if rec = performWSRT(env.engine, http.MethodGet, "/v1/worktrees/"+env.worktreeID+"/terminals", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET terminals = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performWSRT(env.engine, http.MethodPost, "/v1/terminals/"+termSnap.ID+"/resize", map[string]any{
		"cols": 100, "rows": 30,
	}); rec.Code != http.StatusOK {
		t.Fatalf("POST resize = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performWSRT(env.engine, http.MethodPost, "/v1/terminals/"+termSnap.ID+"/signal", map[string]any{
		"signal": "SIGINT",
	}); rec.Code != http.StatusOK {
		t.Fatalf("POST signal = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performWSRT(env.engine, http.MethodGet, "/v1/worktrees/"+env.worktreeID+"/ports", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET ports = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performWSRT(env.engine, http.MethodDelete, "/v1/terminals/"+termSnap.ID, nil); rec.Code != http.StatusOK {
		t.Fatalf("DELETE terminal = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performWSRT(env.engine, http.MethodPost, "/v1/workbench/ack", map[string]any{
		"command_id": "cmd_1",
		"status":     "layout_applied",
	}); rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/workbench/ack = %d %s", rec.Code, rec.Body.String())
	}
}

// TestWorktreeTreeWireJSONChildrenNeverNull ensures GET /v1/worktrees/{id}/tree
// always serializes "children":[] (never null) for both file nodes and
// lazy-loaded directory nodes at depth=1.
func TestWorktreeTreeWireJSONChildrenNeverNull(t *testing.T) {
	env := setupWorkspaceRTEnv(t)

	nestedDir := filepath.Join(env.wtRoot, "nested")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	if err := os.WriteFile(filepath.Join(nestedDir, "deep.txt"), []byte("deep"), 0o644); err != nil {
		t.Fatalf("seed deep.txt: %v", err)
	}

	rec := performWSRT(env.engine, http.MethodGet, "/v1/worktrees/"+env.worktreeID+"/tree?depth=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET tree?depth=1 = %d %s", rec.Code, rec.Body.String())
	}

	var payload struct {
		Entries []map[string]json.RawMessage `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal raw tree JSON: %v (%s)", err, rec.Body.String())
	}

	seenFile := false
	seenLazyDir := false
	for _, node := range payload.Entries {
		var name, kind string
		_ = json.Unmarshal(node["name"], &name)
		_ = json.Unmarshal(node["kind"], &kind)

		childrenRaw, ok := node["children"]
		if !ok {
			t.Fatalf("node %q missing children field: %s", name, rec.Body.String())
		}
		if got := strings.TrimSpace(string(childrenRaw)); got != "[]" {
			t.Fatalf("node %q children = %s, want [] (full payload: %s)", name, got, rec.Body.String())
		}

		switch {
		case name == "hello.go" && kind == "file":
			seenFile = true
		case name == "nested" && kind == "dir":
			var hasChildren bool
			_ = json.Unmarshal(node["has_children"], &hasChildren)
			if !hasChildren {
				t.Fatalf("lazy dir node %q has_children = false, want true", name)
			}
			seenLazyDir = true
		}
	}
	if !seenFile || !seenLazyDir {
		t.Fatalf("expected both file and lazy dir nodes (seenFile=%v seenLazyDir=%v): %s", seenFile, seenLazyDir, rec.Body.String())
	}
}
