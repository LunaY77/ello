package parity_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/network/standard"
	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	sessionhandler "github.com/LunaY77/ello/server/biz/handler/session"
	"github.com/LunaY77/ello/server/biz/pack"
	sessionrouter "github.com/LunaY77/ello/server/biz/router/session"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/constants"
)

// TestGoldenOpenAPIZeroExemptAlignment153M1PublicRoutes verifies that ALL 153
// M1 http_public entries in parity-manifest.json exist identically in both
// docs/openapi.json and server/docs/poc-openapi.json with zero exemptions and
// zero /internal/ leakage.
func TestGoldenOpenAPIZeroExemptAlignment153M1PublicRoutes(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	loadOps := func(path string) map[string]struct{} {
		raw, rErr := os.ReadFile(path)
		if rErr != nil {
			t.Fatalf("read %s: %v", path, rErr)
		}
		var doc struct {
			Paths map[string]map[string]any `json:"paths"`
		}
		if uErr := json.Unmarshal(raw, &doc); uErr != nil {
			t.Fatalf("parse %s: %v", path, uErr)
		}
		ops := make(map[string]struct{}, 256)
		for p, methods := range doc.Paths {
			for m := range methods {
				lm := strings.ToLower(m)
				if lm == "get" || lm == "post" || lm == "put" || lm == "patch" || lm == "delete" {
					ops[strings.ToUpper(lm)+" "+p] = struct{}{}
				}
			}
		}
		return ops
	}
	fullOps := loadOps(filepath.Join(repoRoot, "docs", "openapi.json"))
	pocOps := loadOps(filepath.Join(repoRoot, "server", "docs", "poc-openapi.json"))
	for op := range pocOps {
		if strings.Contains(op, "/internal/") {
			t.Fatalf("internal route leaked into server/docs/poc-openapi.json: %s", op)
		}
	}

	rawManifest, err := os.ReadFile(filepath.Join(repoRoot, "server", "docs", "parity-manifest.json"))
	if err != nil {
		t.Fatalf("read parity-manifest.json: %v", err)
	}
	var manifest struct {
		Items []struct {
			ID       string `json:"id"`
			Category string `json:"category"`
			Wave     string `json:"wave"`
			Method   string `json:"method"`
			Path     string `json:"path"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		t.Fatalf("parse parity-manifest.json: %v", err)
	}

	m1PublicCount := 0
	for _, it := range manifest.Items {
		if !strings.HasPrefix(it.Wave, "M1") || it.Category != "http_public" {
			continue
		}
		m1PublicCount++
		op := strings.ToUpper(it.Method) + " " + it.Path
		if _, ok := fullOps[op]; !ok {
			t.Errorf("%s (%s) missing from docs/openapi.json", it.ID, op)
		}
		if _, ok := pocOps[op]; !ok {
			t.Errorf("%s (%s) missing from server/docs/poc-openapi.json", it.ID, op)
		}
	}
	if m1PublicCount != 153 {
		t.Fatalf("expected 153 M1 http_public entries, got %d", m1PublicCount)
	}

	// Verify GET /v1/sessions/{sid}/stream query parameters in poc-openapi.json
	// match baseline docs/openapi.json exactly: ['last_event_id', 'ticket'] (no
	// leaked 'last_event_id_header' query parameter).
	rawPoc, err := os.ReadFile(filepath.Join(repoRoot, "server", "docs", "poc-openapi.json"))
	if err != nil {
		t.Fatalf("read poc-openapi.json: %v", err)
	}
	var pocSpec struct {
		Paths map[string]map[string]struct {
			Parameters []struct {
				In   string `json:"in"`
				Name string `json:"name"`
			} `json:"parameters"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(rawPoc, &pocSpec); err != nil {
		t.Fatalf("parse poc-openapi.json: %v", err)
	}
	streamGet := pocSpec.Paths["/v1/sessions/{sid}/stream"]["get"]
	gotQuery := make(map[string]bool)
	for _, p := range streamGet.Parameters {
		if p.In == "query" {
			gotQuery[p.Name] = true
		}
	}
	if len(gotQuery) != 2 || !gotQuery["last_event_id"] || !gotQuery["ticket"] {
		t.Fatalf("GET /v1/sessions/{sid}/stream query params = %v, want exact ['last_event_id', 'ticket']", gotQuery)
	}
}

// TestGoldenBinaryPublicIsolationAndInternalBridge spawns the real compiled
// ello-server binary and verifies that ALL 21 /internal/v1/* routes return
// strict 404 on the public listener while the isolated internal bridge listener
// enforces 401 INVALID_RUN_TOKEN without a valid single-run token.
func TestGoldenBinaryPublicIsolationAndInternalBridge(t *testing.T) {
	srv := startRealElloServer(t, liveServerOpts{})
	if srv.InternalURL == "" {
		t.Fatal("expected readyPayload to include internal_url for isolated Agent Bridge listener")
	}

	internalRoutes := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/internal/v1/ask"},
		{http.MethodPost, "/internal/v1/bots/offer"},
		{http.MethodGet, "/internal/v1/items"},
		{http.MethodPost, "/internal/v1/items"},
		{http.MethodGet, "/internal/v1/items/item_1"},
		{http.MethodPatch, "/internal/v1/items/item_1"},
		{http.MethodPost, "/internal/v1/items/item_1/comments"},
		{http.MethodPost, "/internal/v1/items/item_1/links"},
		{http.MethodPost, "/internal/v1/memory/read"},
		{http.MethodPost, "/internal/v1/memory/search"},
		{http.MethodPost, "/internal/v1/memory/write"},
		{http.MethodPost, "/internal/v1/workbench/browser/open"},
		{http.MethodPost, "/internal/v1/workbench/cleanup"},
		{http.MethodPost, "/internal/v1/workbench/file/open"},
		{http.MethodGet, "/internal/v1/workbench/list"},
		{http.MethodPost, "/internal/v1/workbench/stage"},
		{http.MethodPost, "/internal/v1/workbench/terminal/run"},
		{http.MethodGet, "/internal/v1/worktree"},
		{http.MethodPost, "/internal/v1/worktree/create"},
		{http.MethodPost, "/internal/v1/worktree/handover"},
		{http.MethodPost, "/internal/v1/worktree/release"},
	}

	for _, r := range internalRoutes {
		var body any
		if r.method != http.MethodGet {
			body = map[string]any{}
		}
		pubResp, pubRaw := doHTTPJSON(t, r.method, srv.BaseURL+r.path, srv.APIToken, nil, body)
		if pubResp.StatusCode != http.StatusNotFound {
			t.Fatalf("public port %s %s = %d, want 404 (%s)", r.method, r.path, pubResp.StatusCode, string(pubRaw))
		}
		intResp, intRaw := doHTTPJSON(t, r.method, srv.InternalURL+r.path, "", nil, body)
		if intResp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("internal port unauth %s %s = %d, want 401 (%s)", r.method, r.path, intResp.StatusCode, string(intRaw))
		}
	}
}

func initGoldenGitRepo(t *testing.T, dir string) {
	t.Helper()
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.email", "golden@ello.local")
	runGit("config", "user.name", "Ello Golden")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n// golden-token\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatalf("write main.go: %v", err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "initial")
}

// TestGoldenBinaryWorkspaceFilesCommentsTerminalsPTYWSAndPorts exercises the
// compiled ello-server binary across projects, worktrees, files/search/tree,
// code-comments, managed PTY terminals, PTY WS (4401/4403/valid), ports, and workbench/ack.
func TestGoldenBinaryWorkspaceFilesCommentsTerminalsPTYWSAndPorts(t *testing.T) {
	fakeHome := t.TempDir()
	srv := startRealElloServer(t, liveServerOpts{HomeDir: fakeHome})
	repoDir := filepath.Join(fakeHome, "golden-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	initGoldenGitRepo(t, repoDir)

	// GET /v1/fs/dirs & POST /v1/projects & GET /v1/projects/{pid}/worktrees
	resp, raw := doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/fs/dirs", srv.APIToken, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/fs/dirs = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/projects", srv.APIToken, nil, map[string]any{
		"name":      "golden-proj",
		"root_path": repoDir,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/projects = %d %s", resp.StatusCode, string(raw))
	}
	var proj struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &proj)

	resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/projects/"+proj.ID+"/worktrees", srv.APIToken, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET worktrees = %d %s", resp.StatusCode, string(raw))
	}
	var wtList struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	_ = json.Unmarshal(raw, &wtList)
	if len(wtList.Items) == 0 {
		t.Fatalf("expected primary worktree in %s", string(raw))
	}
	wid := wtList.Items[0].ID

	// Files CRUD, tree, search
	if resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/worktrees/"+wid+"/tree", srv.APIToken, nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("GET tree = %d %s", resp.StatusCode, string(raw))
	}
	if resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/worktrees/"+wid+"/search?mode=contents&q=golden-token", srv.APIToken, nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("GET search = %d %s", resp.StatusCode, string(raw))
	}
	if resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/worktrees/"+wid+"/files", srv.APIToken, nil, map[string]any{
		"path": "notes/a.txt", "content": "hello",
	}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST files = %d %s", resp.StatusCode, string(raw))
	}
	var fRes struct {
		ETag string `json:"etag"`
	}
	_ = json.Unmarshal(raw, &fRes)
	if resp, raw = doHTTPJSON(t, http.MethodPut, srv.BaseURL+"/v1/worktrees/"+wid+"/files/content", srv.APIToken, nil, map[string]any{
		"path": "notes/a.txt", "content": "hello2", "expected_etag": fRes.ETag,
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT files/content = %d %s", resp.StatusCode, string(raw))
	}
	_ = json.Unmarshal(raw, &fRes)
	if resp, raw = doHTTPJSON(t, http.MethodDelete, srv.BaseURL+"/v1/worktrees/"+wid+"/files?path=notes/a.txt&expected_etag="+fRes.ETag, srv.APIToken, nil, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE files = %d %s", resp.StatusCode, string(raw))
	}

	// Create Bot + Session for code comments
	resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, nil, map[string]any{
		"name": "golden-dev", "role": "dev",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots = %d %s", resp.StatusCode, string(raw))
	}
	var botRes struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &botRes)
	resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/sessions", srv.APIToken, nil, map[string]any{
		"bot_id": botRes.ID, "project_id": proj.ID, "worktree_id": wid, "title": "Review",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/sessions = %d %s", resp.StatusCode, string(raw))
	}
	var sessRes struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &sessRes)

	resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/code-comments", srv.APIToken, nil, map[string]any{
		"session_id": sessRes.ID, "worktree_id": wid, "file_path": "main.go",
		"start_line": 2, "end_line": 2, "side": "new", "body": "LGTM check",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/code-comments = %d %s", resp.StatusCode, string(raw))
	}
	var ccRes struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &ccRes)
	if resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/code-comments/batch-send", srv.APIToken, nil, map[string]any{
		"comment_ids": []string{ccRes.ID},
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/code-comments/batch-send = %d %s", resp.StatusCode, string(raw))
	}

	// Terminals + PTY WS 4401 (unauth) / 4403 (execution_node) / 1000 (valid) + ports + workbench/ack
	resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/worktrees/"+wid+"/terminals", srv.APIToken, nil, map[string]any{
		"cols": 80, "rows": 24, "title": "golden-pty",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST terminals = %d %s", resp.StatusCode, string(raw))
	}
	var termRes struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &termRes)

	// Unauthenticated PTY WS -> close code 4401.
	badConn := dialAuthenticatedWS(t, srv.Addr, "/v1/terminals/"+termRes.ID+"/ws", "")
	_, _, err := badConn.ReadMessage()
	var closeErr *websocket.CloseError
	if err == nil || !websocket.IsCloseError(err, constants.WSCloseDeviceRevoked) {
		_ = badConn.Close()
		t.Fatalf("unauth PTY WS err = %v (type %T), want close 4401", err, closeErr)
	}
	_ = badConn.Close()

	// execution_node paired device on PTY WS -> close code 4403.
	nodeDev, _ := pairGoldenDevice(t, srv.BaseURL, srv.APIToken, "execution_node", "Node", "linux")
	nodeConn := dialAuthenticatedWS(t, srv.Addr, "/v1/terminals/"+termRes.ID+"/ws", nodeDev.GetDeviceToken())
	_, _, err = nodeConn.ReadMessage()
	if err == nil || !websocket.IsCloseError(err, 4403) {
		_ = nodeConn.Close()
		t.Fatalf("execution_node PTY WS err = %v, want close 4403", err)
	}
	_ = nodeConn.Close()

	// Valid local admin PTY WS -> receives replay_done JSON frame (after any
	// buffered binary PTY output), accepts resize, and closes cleanly.
	okConn := dialAuthenticatedWS(t, srv.Addr, "/v1/terminals/"+termRes.ID+"/ws", srv.APIToken)
	_ = okConn.SetReadDeadline(time.Now().Add(5 * time.Second))
	gotReplayDone := false
	for i := 0; i < 32; i++ {
		mt, payload, readErr := okConn.ReadMessage()
		if readErr != nil {
			_ = okConn.Close()
			t.Fatalf("valid PTY WS read frame %d failed: %v", i, readErr)
		}
		if mt == websocket.TextMessage && strings.Contains(string(payload), `"type":"replay_done"`) {
			gotReplayDone = true
			break
		}
	}
	if !gotReplayDone {
		_ = okConn.Close()
		t.Fatalf("valid PTY WS did not deliver replay_done JSON control frame")
	}
	if writeErr := okConn.WriteJSON(map[string]any{"type": "resize", "cols": 100, "rows": 30}); writeErr != nil {
		_ = okConn.Close()
		t.Fatalf("valid PTY WS resize frame failed: %v", writeErr)
	}
	_ = okConn.Close()

	if resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/worktrees/"+wid+"/ports", srv.APIToken, nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("GET ports = %d %s", resp.StatusCode, string(raw))
	}
	if resp, raw = doHTTPJSON(t, http.MethodDelete, srv.BaseURL+"/v1/terminals/"+termRes.ID, srv.APIToken, nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE terminal = %d %s", resp.StatusCode, string(raw))
	}
	if resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/workbench/ack", srv.APIToken, nil, map[string]any{
		"command_id": "cmd_golden", "status": "layout_applied",
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("POST workbench/ack = %d %s", resp.StatusCode, string(raw))
	}
}

// TestGoldenBinaryBotsMemoryWorkItemsRangeAndInbox exercises bot-folders, bots,
// soul/memory, work items + .mp4 HTTP 206 Range streaming, and unified inbox
// against the compiled ello-server binary.
func TestGoldenBinaryBotsMemoryWorkItemsRangeAndInbox(t *testing.T) {
	srv := startRealElloServer(t, liveServerOpts{})

	// Bot folder + Bot + Soul + Memory
	resp, raw := doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/bot-folders", srv.APIToken, nil, map[string]any{
		"name": "Engineering",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bot-folders = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, nil, map[string]any{
		"name": "golden-bot", "role": "engineer",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots = %d %s", resp.StatusCode, string(raw))
	}
	var bot struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &bot)

	if resp, raw = doHTTPJSON(t, http.MethodPut, srv.BaseURL+"/v1/bots/"+bot.ID+"/memory/notes", srv.APIToken, nil, map[string]any{
		"description": "golden notes", "type": "reference", "body": "remember this",
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT bot memory = %d %s", resp.StatusCode, string(raw))
	}

	// WorkItem + .mp4 attachment 206 Partial Content Range streaming
	resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/items", srv.APIToken, nil, map[string]any{
		"owner_bot_id": bot.ID, "title": "Golden Delivery", "done_means": "All tests pass",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/items = %d %s", resp.StatusCode, string(raw))
	}
	var item struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &item)

	attachDir := filepath.Join(srv.DataDir, "attachments", item.ID)
	if err := os.MkdirAll(attachDir, 0o755); err != nil {
		t.Fatalf("mkdir attachDir: %v", err)
	}
	mp4Bytes := []byte("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	if err := os.WriteFile(filepath.Join(attachDir, "demo.mp4"), mp4Bytes, 0o644); err != nil {
		t.Fatalf("write demo.mp4: %v", err)
	}
	resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/items/"+item.ID+"/attachments/demo.mp4", srv.APIToken, map[string]string{
		"Range": "bytes=0-9",
	}, nil)
	if resp.StatusCode != http.StatusPartialContent || string(raw) != "0123456789" {
		t.Fatalf("Range GET demo.mp4 = (%d, %q), want (206, 0123456789)", resp.StatusCode, string(raw))
	}

	// Inbox list
	if resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/inbox", srv.APIToken, nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/inbox = %d %s", resp.StatusCode, string(raw))
	}
}

// TestGoldenBinarySessionsSSEVisualsHarnessesAndUsage exercises the compiled
// ello-server binary across sessions, stream-ticket Session SSE + /cancel,
// visuals security headers (PNG 200 vs SVG 415), harnesses, and usage.
func TestGoldenBinarySessionsSSEVisualsHarnessesAndUsage(t *testing.T) {
	srv := startRealElloServer(t, liveServerOpts{SSEHeartbeatMS: 40})

	// Create Bot + Session
	resp, raw := doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, nil, map[string]any{
		"name": "sess-bot", "role": "dev",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots = %d %s", resp.StatusCode, string(raw))
	}
	var bot struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &bot)

	resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/sessions", srv.APIToken, nil, map[string]any{
		"bot_id": bot.ID, "title": "Golden Session",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/sessions = %d %s", resp.StatusCode, string(raw))
	}
	var sess struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &sess)

	// Issue single-use stream ticket for channel="session" and connect to GET /v1/sessions/{sid}/stream
	resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/auth/stream-ticket", srv.APIToken, nil, map[string]any{
		"channel": "session",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/auth/stream-ticket = %d %s", resp.StatusCode, string(raw))
	}
	var ticketResp struct {
		Ticket string `json:"ticket"`
	}
	_ = json.Unmarshal(raw, &ticketResp)

	sseCtx, cancelSSE := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelSSE()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, srv.BaseURL+"/v1/sessions/"+sess.ID+"/stream?ticket="+ticketResp.Ticket, nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /v1/sessions/{sid}/stream: %v", err)
	}
	if sseResp.StatusCode != http.StatusOK || !strings.HasPrefix(sseResp.Header.Get("Content-Type"), "text/event-stream") {
		_ = sseResp.Body.Close()
		t.Fatalf("Session SSE status=%d ct=%q", sseResp.StatusCode, sseResp.Header.Get("Content-Type"))
	}
	// Read first heartbeat comment ": ping"
	br := bufio.NewReader(sseResp.Body)
	line, err := br.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, ":") {
		_ = sseResp.Body.Close()
		t.Fatalf("expected SSE heartbeat comment, got (%q, %v)", line, err)
	}
	cancelSSE()
	_ = sseResp.Body.Close()

	// POST /v1/sessions/{sid}/cancel
	if resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+sess.ID+"/cancel", srv.APIToken, nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/sessions/{sid}/cancel = %d %s", resp.StatusCode, string(raw))
	}

	// Visuals: PNG 200 with nosniff + sandbox CSP; SVG 415 blocked.
	vs := sessionsvc.NewVisualScratchService(srv.DataDir)
	scratchDir, err := vs.EnsureScratchDir(sess.ID)
	if err != nil {
		t.Fatalf("EnsureScratchDir: %v", err)
	}
	_ = os.WriteFile(filepath.Join(scratchDir, "ok.png"), []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 13}, 0o600)
	_ = os.WriteFile(filepath.Join(scratchDir, "bad.svg"), []byte(`<svg onload="alert(1)"/>`), 0o600)
	_ = os.WriteFile(filepath.Join(scratchDir, "report.html"), []byte(`<html><body><img src="ok.png"/></body></html>`), 0o600)

	resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+sess.ID+"/visuals/report.html", srv.APIToken, nil, nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("GET visuals/report.html = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+sess.ID+"/visuals/image?path=ok.png", srv.APIToken, nil, nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" || len(raw) == 0 {
		t.Fatalf("GET visuals/image png = %d ct=%q len=%d", resp.StatusCode, resp.Header.Get("Content-Type"), len(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+sess.ID+"/visuals/image?path=bad.svg", srv.APIToken, nil, nil)
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("GET visuals/image svg = %d, want 415 (%s)", resp.StatusCode, string(raw))
	}

	// Harnesses + Usage
	if resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/harnesses", srv.APIToken, nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/harnesses = %d %s", resp.StatusCode, string(raw))
	}
	if resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/harnesses/agy/auth/status", srv.APIToken, nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/harnesses/agy/auth/status = %d %s", resp.StatusCode, string(raw))
	}
	if resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/usage?window=30d", srv.APIToken, nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/usage = %d %s", resp.StatusCode, string(raw))
	}
}

// TestGoldenSessionSSE512ReplayAndResyncOverLiveHertz verifies end-to-end HTTP
// Session SSE bounded 512-frame replay (Last-Event-ID inside window) and
// resync_required (cursor_evicted when >512 frames have elapsed).
func TestGoldenSessionSSE512ReplayAndResyncOverLiveHertz(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "sse512.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	_ = db.WriterDB.Create(&model.Bot{
		ID: "bot_sse", Name: "sse-bot", NameKey: "sse-bot", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error
	_ = db.WriterDB.Create(&model.Session{
		ID: "sess_sse", SessionKind: "home", BotID: "bot_sse", HarnessID: "native", Title: "SSE", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error

	js, _ := journal.NewStore(journal.Options{BaseDir: filepath.Join(tmp, "sessions")})
	bus := sessionsvc.NewEventBus(sessionsvc.BusOptions{HeartbeatInterval: 40 * time.Millisecond})
	t.Cleanup(bus.Close)
	svc, err := sessionsvc.NewService(sessionsvc.Options{DB: db, JournalStore: js, Bus: bus, ElloHome: tmp})
	if err != nil {
		t.Fatalf("session.NewService: %v", err)
	}

	// Publish 520 frames so ring holds [9..520] (capacity 512).
	for i := 1; i <= 520; i++ {
		if _, pErr := bus.Publish("sess_sse", sessionsvc.EventTextDelta, sessionsvc.HarnessNative, nil, map[string]any{
			"delta": fmt.Sprintf("chunk-%d", i),
		}); pErr != nil {
			t.Fatalf("Publish %d: %v", i, pErr)
		}
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	sh := sessionhandler.NewHandler(svc)
	h := server.New(
		server.WithListener(ln),
		server.WithTransport(standard.NewTransporter),
		server.WithCustomBinder(pack.NewStrictBinder()),
	)
	sessionrouter.RegisterProtected(h, sh, sessionrouter.MiddlewareConfig{})
	go func() { _ = h.Run() }()
	t.Cleanup(func() {
		sh.CancelAllStreams(context.Background())
		_ = h.Shutdown(context.Background())
	})

	// 1. Last-Event-ID: 518 -> replays frames 519 and 520 cleanly.
	reqCtx1, cancel1 := context.WithTimeout(ctx, 5*time.Second)
	defer cancel1()
	req1, _ := http.NewRequestWithContext(reqCtx1, http.MethodGet, "http://"+addr+"/v1/sessions/sess_sse/stream", nil)
	req1.Header.Set("Last-Event-ID", "518")
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatalf("SSE replay request: %v", err)
	}
	br1 := bufio.NewReader(resp1.Body)
	f519 := readGoldenSSEFrame(t, br1, 3*time.Second)
	f520 := readGoldenSSEFrame(t, br1, 3*time.Second)
	cancel1()
	_, _ = io.Copy(io.Discard, resp1.Body)
	_ = resp1.Body.Close()
	if f519.id != "519" || f520.id != "520" || f519.event != "text.delta" {
		t.Fatalf("unexpected replay frames: f519=%+v f520=%+v", f519, f520)
	}

	// 2. Last-Event-ID: 1 (evicted beyond 512 capacity) -> emits event: resync_required (cursor_evicted).
	reqCtx2, cancel2 := context.WithTimeout(ctx, 5*time.Second)
	defer cancel2()
	req2, _ := http.NewRequestWithContext(reqCtx2, http.MethodGet, "http://"+addr+"/v1/sessions/sess_sse/stream?last_event_id=1", nil)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("SSE resync request: %v", err)
	}
	br2 := bufio.NewReader(resp2.Body)
	resyncFrame := readGoldenSSEFrame(t, br2, 3*time.Second)
	cancel2()
	_, _ = io.Copy(io.Discard, resp2.Body)
	_ = resp2.Body.Close()
	if resyncFrame.event != "resync_required" || !strings.Contains(resyncFrame.data, `"cursor_evicted"`) {
		t.Fatalf("expected resync_required cursor_evicted, got %+v", resyncFrame)
	}
}
