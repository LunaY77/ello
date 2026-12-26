package integration_test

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
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/biz/service/session/visuals"
	"github.com/LunaY77/ello/server/pkg/constants"
)

func initTestGitRepo(t *testing.T, dir string) {
	t.Helper()
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.email", "test@ello.local")
	runGit("config", "user.name", "Ello Test")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n// search-token\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatalf("write main.go: %v", err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "initial")
}

// TestInProcessDomainMediaPTYWSAndSessionStream exercises cross-domain HTTP
// contracts that complement handler unit tests in a single in-process app.New
// instance: PTY WebSocket role isolation (4401/4403/replay_done), work-item
// HTTP 206 Partial Content Range streaming, and session visual MIME/CSP
// isolation (PNG 200 vs SVG 415).
func TestInProcessDomainMediaPTYWSAndSessionStream(t *testing.T) {
	fakeHome := t.TempDir()
	srv := startInProcessServer(t, inProcessServerOpts{HomeDir: fakeHome, SSEHeartbeatMS: 40})
	repoDir := filepath.Join(fakeHome, "test-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	initTestGitRepo(t, repoDir)

	// Project + primary worktree + Bot + Session
	resp, raw := doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/projects", srv.APIToken, nil, map[string]any{
		"name":      "test-proj",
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

	resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, nil, map[string]any{
		"name": "domain-bot", "role": "dev",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots = %d %s", resp.StatusCode, string(raw))
	}
	var botRes struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &botRes)

	resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/sessions", srv.APIToken, nil, map[string]any{
		"bot_id": botRes.ID, "project_id": proj.ID, "worktree_id": wid, "title": "Domain Integration",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/sessions = %d %s", resp.StatusCode, string(raw))
	}
	var sessRes struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &sessRes)

	// 1. PTY WS 4401 (unauth) / 4403 (execution_node) / valid replay_done.
	resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/worktrees/"+wid+"/terminals", srv.APIToken, nil, map[string]any{
		"cols": 80, "rows": 24, "title": "test-pty",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST terminals = %d %s", resp.StatusCode, string(raw))
	}
	var termRes struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &termRes)

	badConn := dialAuthenticatedWS(t, srv.Addr, "/v1/terminals/"+termRes.ID+"/ws", "")
	_, _, err := badConn.ReadMessage()
	if err == nil || !websocket.IsCloseError(err, constants.WSCloseDeviceRevoked) {
		_ = badConn.Close()
		t.Fatalf("unauth PTY WS err = %v, want close 4401", err)
	}
	_ = badConn.Close()

	nodeDev, _ := pairTestDevice(t, srv.BaseURL, srv.APIToken, "execution_node", "Node", "linux")
	nodeConn := dialAuthenticatedWS(t, srv.Addr, "/v1/terminals/"+termRes.ID+"/ws", nodeDev.GetDeviceToken())
	_, _, err = nodeConn.ReadMessage()
	if err == nil || !websocket.IsCloseError(err, 4403) {
		_ = nodeConn.Close()
		t.Fatalf("execution_node PTY WS err = %v, want close 4403", err)
	}
	_ = nodeConn.Close()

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
		t.Fatal("valid PTY WS did not deliver replay_done JSON control frame")
	}
	if writeErr := okConn.WriteJSON(map[string]any{"type": "resize", "cols": 100, "rows": 30}); writeErr != nil {
		_ = okConn.Close()
		t.Fatalf("valid PTY WS resize frame failed: %v", writeErr)
	}
	_ = okConn.Close()
	if resp, raw = doHTTPJSON(t, http.MethodDelete, srv.BaseURL+"/v1/terminals/"+termRes.ID, srv.APIToken, nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE terminal = %d %s", resp.StatusCode, string(raw))
	}

	// 2. WorkItem .mp4 attachment HTTP 206 Partial Content Range streaming.
	resp, raw = doHTTPJSON(t, http.MethodPost, srv.BaseURL+"/v1/items", srv.APIToken, nil, map[string]any{
		"owner_bot_id": botRes.ID, "title": "Range Check", "done_means": "206 Range works",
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
	if err := os.WriteFile(filepath.Join(attachDir, "demo.mp4"), []byte("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"), 0o644); err != nil {
		t.Fatalf("write demo.mp4: %v", err)
	}
	resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/items/"+item.ID+"/attachments/demo.mp4", srv.APIToken, map[string]string{
		"Range": "bytes=0-9",
	}, nil)
	if resp.StatusCode != http.StatusPartialContent || string(raw) != "0123456789" {
		t.Fatalf("Range GET demo.mp4 = (%d, %q), want (206, 0123456789)", resp.StatusCode, string(raw))
	}

	// 3. Visuals security headers: HTML/PNG 200 with nosniff vs SVG 415 blocked.
	vs := visuals.NewVisualScratchService(srv.DataDir)
	scratchDir, err := vs.EnsureScratchDir(sessRes.ID)
	if err != nil {
		t.Fatalf("EnsureScratchDir: %v", err)
	}
	_ = os.WriteFile(filepath.Join(scratchDir, "ok.png"), []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 13}, 0o600)
	_ = os.WriteFile(filepath.Join(scratchDir, "bad.svg"), []byte(`<svg onload="alert(1)"/>`), 0o600)
	_ = os.WriteFile(filepath.Join(scratchDir, "report.html"), []byte(`<html><body><img src="ok.png"/></body></html>`), 0o600)

	resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+sessRes.ID+"/visuals/report.html", srv.APIToken, nil, nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("GET visuals/report.html = %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+sessRes.ID+"/visuals/image?path=ok.png", srv.APIToken, nil, nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" || len(raw) == 0 {
		t.Fatalf("GET visuals/image png = %d ct=%q len=%d", resp.StatusCode, resp.Header.Get("Content-Type"), len(raw))
	}
	resp, raw = doHTTPJSON(t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+sessRes.ID+"/visuals/image?path=bad.svg", srv.APIToken, nil, nil)
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("GET visuals/image svg = %d, want 415 (%s)", resp.StatusCode, string(raw))
	}
}

// TestSessionSSE512ReplayAndResyncOverLiveHertz verifies end-to-end HTTP
// Session SSE bounded 512-frame replay (Last-Event-ID inside window) and
// resync_required (cursor_evicted when >512 frames have elapsed).
func TestSessionSSE512ReplayAndResyncOverLiveHertz(t *testing.T) {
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
	bus := sse.NewEventBus(sse.BusOptions{HeartbeatInterval: 40 * time.Millisecond})
	t.Cleanup(bus.Close)
	svc, err := sessionsvc.NewService(sessionsvc.Options{DB: db, JournalStore: js, Bus: bus, ElloHome: tmp})
	if err != nil {
		t.Fatalf("session.NewService: %v", err)
	}

	// Publish 520 frames so ring holds [9..520] (capacity 512).
	for i := 1; i <= 520; i++ {
		if _, pErr := bus.Publish("sess_sse", sse.EventTextDelta, sse.HarnessNative, nil, map[string]any{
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
	sessionrouter.Register(h, sh)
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
	f519 := readSSEFrame(t, br1, 3*time.Second)
	f520 := readSSEFrame(t, br1, 3*time.Second)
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
	resyncFrame := readSSEFrame(t, br2, 3*time.Second)
	cancel2()
	_, _ = io.Copy(io.Discard, resp2.Body)
	_ = resp2.Body.Close()
	if resyncFrame.event != "resync_required" || !strings.Contains(resyncFrame.data, `"cursor_evicted"`) {
		t.Fatalf("expected resync_required cursor_evicted, got %+v", resyncFrame)
	}
}
