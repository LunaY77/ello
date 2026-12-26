package realtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/network/standard"
	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/biz/handler/realtime"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/service/workspacert/terminal"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/pty"
)

type fakePTYSession struct {
	id         string
	worktreeID string

	mu        sync.Mutex
	cols      int
	rows      int
	status    string
	exited    bool
	exitCode  int
	replay    []byte
	written   []byte
	signals   []pty.SignalName
	subs      map[uint64]chan pty.StreamEvent
	nextSubID uint64
	fgActive  bool
	fgLabel   string
	attached  atomic.Int64
	writeCh   chan []byte
	resizeCh  chan [2]int
	signalCh  chan pty.SignalName
}

func newFakePTYSession(id string, replay []byte) *fakePTYSession {
	return &fakePTYSession{
		id:         id,
		worktreeID: "wt_fake",
		cols:       80,
		rows:       24,
		status:     "running",
		replay:     append([]byte(nil), replay...),
		subs:       make(map[uint64]chan pty.StreamEvent),
		writeCh:    make(chan []byte, 16),
		resizeCh:   make(chan [2]int, 8),
		signalCh:   make(chan pty.SignalName, 8),
	}
}

func (f *fakePTYSession) ID() string         { return f.id }
func (f *fakePTYSession) WorktreeID() string { return f.worktreeID }

func (f *fakePTYSession) Size() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cols, f.rows
}

func (f *fakePTYSession) Status() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

func (f *fakePTYSession) ExitCode() (int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.exitCode, f.exited
}

func (f *fakePTYSession) Write(p []byte) (int, error) {
	cp := append([]byte(nil), p...)
	f.mu.Lock()
	f.written = append(f.written, cp...)
	f.mu.Unlock()
	select {
	case f.writeCh <- cp:
	default:
	}
	return len(p), nil
}

func (f *fakePTYSession) Resize(cols, rows int) error {
	if cols < pty.MinCols || cols > pty.MaxCols || rows < pty.MinRows || rows > pty.MaxRows {
		return pty.ErrInvalidDimensions
	}
	f.mu.Lock()
	f.cols = cols
	f.rows = rows
	f.mu.Unlock()
	select {
	case f.resizeCh <- [2]int{cols, rows}:
	default:
	}
	return nil
}

func (f *fakePTYSession) SendSignal(sig pty.SignalName) error {
	if sig != pty.SignalINT && sig != pty.SignalTERM && sig != pty.SignalKILL {
		return pty.ErrUnsupportedSignal
	}
	f.mu.Lock()
	f.signals = append(f.signals, sig)
	f.mu.Unlock()
	select {
	case f.signalCh <- sig:
	default:
	}
	return nil
}

func (f *fakePTYSession) Subscribe() *pty.Subscription {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextSubID++
	id := f.nextSubID
	ch := make(chan pty.StreamEvent, 32)
	f.subs[id] = ch
	replay := append([]byte(nil), f.replay...)
	var once sync.Once
	return &pty.Subscription{
		Replay: replay,
		Events: ch,
		Cancel: func() {
			once.Do(func() {
				f.mu.Lock()
				if c, ok := f.subs[id]; ok {
					delete(f.subs, id)
					close(c)
				}
				f.mu.Unlock()
			})
		},
	}
}

func (f *fakePTYSession) ForegroundProcessState(_ context.Context) (bool, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fgActive, f.fgLabel
}

func (f *fakePTYSession) setForeground(active bool, label string) {
	f.mu.Lock()
	f.fgActive = active
	f.fgLabel = label
	f.mu.Unlock()
}

func (f *fakePTYSession) emitOutput(data []byte) {
	f.mu.Lock()
	for _, ch := range f.subs {
		ch <- pty.StreamEvent{Output: append([]byte(nil), data...)}
	}
	f.mu.Unlock()
}

func (f *fakePTYSession) emitExit(code int) {
	f.mu.Lock()
	f.status = "exited"
	f.exited = true
	f.exitCode = code
	targets := make([]chan pty.StreamEvent, 0, len(f.subs))
	for _, ch := range f.subs {
		targets = append(targets, ch)
	}
	clear(f.subs)
	f.mu.Unlock()
	for _, ch := range targets {
		ch <- pty.StreamEvent{Exited: true, ExitCode: code}
		close(ch)
	}
}

func (f *fakePTYSession) AttachClient() func() {
	f.attached.Add(1)
	var once sync.Once
	return func() {
		once.Do(func() { f.attached.Add(-1) })
	}
}

var registerPTYGoPoolOnce sync.Once

func startPTYWSServer(t *testing.T, cfg realtime.PTYWSGatewayConfig) (string, *realtime.PTYWSGateway, *realtime.Hub, func()) {
	t.Helper()
	registerPTYGoPoolOnce.Do(func() {
		middleware.RegisterGoPoolPanicHandler(nil)
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 127.0.0.1:0: %v", err)
	}
	addr := ln.Addr().String()

	hub := cfg.Hub
	if hub == nil {
		hub = realtime.NewHub(5 * time.Second)
		cfg.Hub = hub
	}
	gw := realtime.NewPTYWSGateway(cfg)

	h := server.New(
		server.WithListener(ln),
		server.WithTransport(standard.NewTransporter),
		server.WithStreamBody(true),
		server.WithExitWaitTime(500*time.Millisecond),
	)
	h.Use(middleware.Recovery(), middleware.RequestID())
	h.GET("/v1/terminals/:tid/ws", gw.HertzHandler())
	h.OnShutdown = append(h.OnShutdown, func(ctx context.Context) {
		_ = gw.Shutdown(ctx)
		hub.CancelAllStreams()
	})

	go func() {
		_ = h.Run()
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, dialErr := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			break
		}
		runtime.Gosched()
	}

	return addr, gw, hub, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = gw.Shutdown(ctx)
		_ = h.Shutdown(ctx)
	}
}

func readJSONFrame(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	mt, payload, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("readJSONFrame error: %v", err)
	}
	if mt != websocket.TextMessage {
		t.Fatalf("expected text JSON frame, got type=%d payload=%q", mt, string(payload))
	}
	var out map[string]any
	if err := json.Unmarshal(payload, &out); err != nil {
		t.Fatalf("unmarshal JSON frame %q: %v", string(payload), err)
	}
	return out
}

func expectCloseCode(t *testing.T, conn *websocket.Conn, want int) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		_, _, err := conn.ReadMessage()
		if err == nil {
			continue
		}
		var ce *websocket.CloseError
		if !errors.As(err, &ce) || ce.Code != want {
			t.Fatalf("expected close code %d, got %v", want, err)
		}
		return
	}
}

// TestPTYWSAuthRoleIsolationAndMultiConn4401Kick covers WebSocket auth, role isolation, and multi-connection 4401 kick:
// execution_node -> 4403, invalid -> 4401, missing terminal -> 4404, ignoring
// spoofed ?device_id=/?conn_id=, and millisecond multi-connection 4401 kick
// via both PTYWSGateway.KickDevice and Hub.KickDevice without deadlocking.
func TestPTYWSAuthRoleIsolationAndMultiConn4401Kick(t *testing.T) {
	t.Parallel()
	sess := newFakePTYSession("term_auth", nil)
	addr, gw, hub, cleanup := startPTYWSServer(t, realtime.PTYWSGatewayConfig{
		LookupSession: func(tid string) (realtime.PTYSessionHandle, error) {
			if tid == sess.ID() {
				return sess, nil
			}
			return nil, errors.New("not found")
		},
		Authenticator: func(r *http.Request) realtime.PTYWSAuthResult {
			switch r.Header.Get("Authorization") {
			case "Bearer tok-node":
				return realtime.PTYWSAuthResult{DeviceID: "dev_node", Role: "execution_node"}
			case "Bearer tok-ui-a":
				return realtime.PTYWSAuthResult{DeviceID: "dev_ui_a", Role: "ui_client"}
			case "Bearer tok-ui-b":
				return realtime.PTYWSAuthResult{DeviceID: "dev_ui_b", Role: "ui_client"}
			case "Bearer tok-admin":
				return realtime.PTYWSAuthResult{DeviceID: "", Role: "local_admin"}
			default:
				return realtime.PTYWSAuthResult{CloseCode: constants.WSCloseDeviceRevoked, Reason: "Unauthorized"}
			}
		},
	})
	defer cleanup()

	dial := func(path string, hdr http.Header) *websocket.Conn {
		t.Helper()
		c, resp, err := websocket.DefaultDialer.Dial("ws://"+addr+path, hdr)
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if err != nil {
			t.Fatalf("dial %s: %v", path, err)
		}
		return c
	}

	// 1. execution_node rejected with 4403.
	cNode := dial("/v1/terminals/term_auth/ws", http.Header{"Authorization": {"Bearer tok-node"}})
	defer func() { _ = cNode.Close() }()
	expectCloseCode(t, cNode, constants.WSCloseForbidden)

	// 2. Invalid/missing token rejected with 4401.
	cBad := dial("/v1/terminals/term_auth/ws", nil)
	defer func() { _ = cBad.Close() }()
	expectCloseCode(t, cBad, constants.WSCloseDeviceRevoked)

	// 3. Unknown terminal rejected with 4404.
	cMiss := dial("/v1/terminals/term_missing/ws", http.Header{"Authorization": {"Bearer tok-ui-a"}})
	defer func() { _ = cMiss.Close() }()
	expectCloseCode(t, cMiss, realtime.WSCloseTerminalNotFound)

	// 4. Multiple connections for dev_ui_a (with spoofed query params ignored) + dev_ui_b + local_admin.
	cA1 := dial("/v1/terminals/term_auth/ws?device_id=spoof&conn_id=dup", http.Header{"Authorization": {"Bearer tok-ui-a"}})
	defer func() { _ = cA1.Close() }()
	cA2 := dial("/v1/terminals/term_auth/ws?device_id=spoof&conn_id=dup", http.Header{"Authorization": {"Bearer tok-ui-a"}})
	defer func() { _ = cA2.Close() }()
	cB1 := dial("/v1/terminals/term_auth/ws", http.Header{"Authorization": {"Bearer tok-ui-b"}})
	defer func() { _ = cB1.Close() }()
	cAdmin := dial("/v1/terminals/term_auth/ws?device_id=dev_ui_a", http.Header{"Authorization": {"Bearer tok-admin"}})
	defer func() { _ = cAdmin.Close() }()

	// Drain initial replay_done + process frames on all 4 sockets.
	for _, c := range []*websocket.Conn{cA1, cA2, cB1, cAdmin} {
		f1 := readJSONFrame(t, c)
		if f1["type"] != "replay_done" {
			t.Fatalf("expected replay_done, got %+v", f1)
		}
		f2 := readJSONFrame(t, c)
		if f2["type"] != "process" {
			t.Fatalf("expected initial process frame, got %+v", f2)
		}
	}

	if gw.HasDeviceConnections("spoof") || hub.HasDeviceConnections("spoof") {
		t.Fatal("authenticated WS must ignore spoofed ?device_id=spoof")
	}

	// Kick dev_ui_a via gw.KickDevice -> kicks BOTH cA1 and cA2 with 4401 in ms; leaves cB1 and cAdmin untouched.
	start := time.Now()
	kicked := gw.KickDevice("dev_ui_a", constants.WSCloseDeviceRevoked, "Device revoked")
	if kicked != 2 {
		t.Fatalf("gw.KickDevice(dev_ui_a) = %d, want 2", kicked)
	}
	expectCloseCode(t, cA1, constants.WSCloseDeviceRevoked)
	expectCloseCode(t, cA2, constants.WSCloseDeviceRevoked)
	if time.Since(start) > 5*time.Second {
		t.Fatalf("4401 kick exceeded 5s: %v", time.Since(start))
	}

	// Kick dev_ui_b via shared Hub.KickDevice -> also kicks PTY WS with 4401!
	if hk := hub.KickDevice("dev_ui_b", constants.WSCloseDeviceRevoked, "Hub revoked"); hk != 1 {
		t.Fatalf("hub.KickDevice(dev_ui_b) = %d, want 1", hk)
	}
	expectCloseCode(t, cB1, constants.WSCloseDeviceRevoked)

	// local_admin (spoofed ?device_id=dev_ui_a ignored) must remain alive and respond to ping.
	if err := cAdmin.WriteJSON(map[string]any{"type": "ping"}); err != nil {
		t.Fatalf("cAdmin ping write: %v", err)
	}
	pong := readJSONFrame(t, cAdmin)
	if pong["type"] != "pong" {
		t.Fatalf("expected pong on unaffected local_admin socket, got %+v", pong)
	}

	// Graceful Shutdown sends 1001 Going Away and exits with zero active connections.
	shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := gw.Shutdown(shutCtx); err != nil {
		t.Fatalf("gw.Shutdown: %v", err)
	}
	expectCloseCode(t, cAdmin, constants.WSCloseGoingAway)
	if gw.ActiveConnections() != 0 {
		t.Fatalf("expected 0 active connections after Shutdown, got %d", gw.ActiveConnections())
	}
}

// TestPTYWSDuplexFramesReplayProcessExitAndErrors covers PTY WebSocket duplex frames, replay, process state, exit, and error frames:
// binary replay + live output, replay_done, binary/JSON/text input, resize,
// signal, ping/pong, foreground process updates, exit frame, and error frames.
func TestPTYWSDuplexFramesReplayProcessExitAndErrors(t *testing.T) {
	t.Parallel()
	replay := []byte(strings.Repeat("R", 20*1024)) // > 16KB chunk to test multi-chunk binary replay
	sess := newFakePTYSession("term_duplex", replay)

	addr, _, _, cleanup := startPTYWSServer(t, realtime.PTYWSGatewayConfig{
		LookupSession: func(tid string) (realtime.PTYSessionHandle, error) {
			if tid == sess.ID() {
				return sess, nil
			}
			return nil, errors.New("not found")
		},
		PingInterval:        5 * time.Second,
		PongTimeout:         2 * time.Second,
		ProcessPollInterval: 30 * time.Millisecond,
	})
	defer cleanup()

	c, resp, err := websocket.DefaultDialer.Dial("ws://"+addr+"/v1/terminals/term_duplex/ws", nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial duplex ws: %v", err)
	}
	defer func() { _ = c.Close() }()

	// Multi-chunk binary replay followed by replay_done.
	var replayed []byte
	var replayDone map[string]any
	for {
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		mt, data, rErr := c.ReadMessage()
		if rErr != nil {
			t.Fatalf("read replay: %v", rErr)
		}
		if mt == websocket.BinaryMessage {
			replayed = append(replayed, data...)
			continue
		}
		if err := json.Unmarshal(data, &replayDone); err != nil {
			t.Fatalf("unmarshal replay_done: %v", err)
		}
		break
	}
	if len(replayed) != len(replay) {
		t.Fatalf("replayed %d bytes, want %d", len(replayed), len(replay))
	}
	if replayDone["type"] != "replay_done" || replayDone["terminal_id"] != "term_duplex" {
		t.Fatalf("unexpected replay_done: %+v", replayDone)
	}

	// Initial process frame (active=false).
	procInit := readJSONFrame(t, c)
	if procInit["type"] != "process" || procInit["active"] != false {
		t.Fatalf("unexpected initial process frame: %+v", procInit)
	}

	// Binary input, JSON input, and raw text input.
	if err := c.WriteMessage(websocket.BinaryMessage, []byte("bin-in")); err != nil {
		t.Fatal(err)
	}
	if err := c.WriteJSON(map[string]any{"type": "input", "data": "json-in"}); err != nil {
		t.Fatal(err)
	}
	if err := c.WriteMessage(websocket.TextMessage, []byte("raw-text")); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"bin-in", "json-in", "raw-text"} {
		select {
		case got := <-sess.writeCh:
			if string(got) != want {
				t.Fatalf("input got %q, want %q", string(got), want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for input %q", want)
		}
	}

	// Resize + signal frames.
	if err := c.WriteJSON(map[string]any{"type": "resize", "cols": 140, "rows": 45}); err != nil {
		t.Fatal(err)
	}
	select {
	case sz := <-sess.resizeCh:
		if sz[0] != 140 || sz[1] != 45 {
			t.Fatalf("resize got %v, want [140 45]", sz)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for resize")
	}
	if err := c.WriteJSON(map[string]any{"type": "signal", "signal": "SIGINT"}); err != nil {
		t.Fatal(err)
	}
	select {
	case sig := <-sess.signalCh:
		if sig != pty.SignalINT {
			t.Fatalf("signal got %q, want SIGINT", sig)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for signal")
	}

	// Invalid frames emit JSON error without tearing down session.
	for _, tc := range []struct {
		frame map[string]any
		code  string
	}{
		{map[string]any{"type": "resize", "cols": -1, "rows": 24}, "INVALID_RESIZE"},
		{map[string]any{"type": "signal", "signal": "SIGBOGUS"}, "INVALID_SIGNAL"},
		{map[string]any{"type": "input", "data": 123}, "INVALID_INPUT"},
		{map[string]any{"type": "unknown_op"}, "INVALID_FRAME"},
	} {
		if err := c.WriteJSON(tc.frame); err != nil {
			t.Fatal(err)
		}
		errFrame := readJSONFrame(t, c)
		if errFrame["type"] != "error" || errFrame["code"] != tc.code {
			t.Fatalf("expected error code %s, got %+v", tc.code, errFrame)
		}
	}

	// JSON ping -> pong.
	if err := c.WriteJSON(map[string]any{"type": "ping"}); err != nil {
		t.Fatal(err)
	}
	if pong := readJSONFrame(t, c); pong["type"] != "pong" {
		t.Fatalf("expected pong frame, got %+v", pong)
	}

	// Live foreground process state transition pushes process frame.
	sess.setForeground(true, "go test")
	procUpdate := readJSONFrame(t, c)
	if procUpdate["type"] != "process" || procUpdate["active"] != true || procUpdate["label"] != "go test" {
		t.Fatalf("expected process active update, got %+v", procUpdate)
	}

	// Live binary PTY output.
	sess.emitOutput([]byte("LIVE_STREAM_OK"))
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	mt, liveBytes, err := c.ReadMessage()
	if err != nil || mt != websocket.BinaryMessage || string(liveBytes) != "LIVE_STREAM_OK" {
		t.Fatalf("live binary output got (mt=%d, %q, err=%v)", mt, string(liveBytes), err)
	}

	// Process exit pushes exit frame with exit code.
	sess.emitExit(0)
	exitFrame := readJSONFrame(t, c)
	if exitFrame["type"] != "exit" || exitFrame["code"] != float64(0) {
		t.Fatalf("expected exit frame code=0, got %+v", exitFrame)
	}
}

// TestPTYWSRealManagedTerminalAndPongTimeout verifies real pkg/pty streaming
// end-to-end over Hertz adaptor WS and Pong timeout disconnect.
func TestPTYWSRealManagedTerminalAndPongTimeout(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := t.TempDir()
	termSvc := terminal.NewService(terminal.ServiceConfig{})
	defer func() { _ = termSvc.Close() }()

	var sh string
	var args []string
	if runtime.GOOS == "windows" {
		sh = "cmd.exe"
		args = []string{"/d", "/c", "echo REAL_PTY_WS_OK & exit 0"}
	} else {
		sh = "/bin/sh"
		args = []string{"-c", "echo REAL_PTY_WS_OK; exit 0"}
	}
	snap, err := termSvc.CreateTerminal(ctx, terminal.CreateInput{
		WorktreeID:   "wt_real_ws",
		WorktreePath: root,
		Shell:        sh,
		Args:         args,
		Cols:         80,
		Rows:         24,
	})
	if err != nil {
		t.Fatalf("CreateTerminal: %v", err)
	}

	addr, gw, _, cleanup := startPTYWSServer(t, realtime.PTYWSGatewayConfig{
		LookupSession: func(tid string) (realtime.PTYSessionHandle, error) {
			return termSvc.GetManagedTerminal(tid)
		},
		PingInterval: 60 * time.Millisecond,
		PongTimeout:  80 * time.Millisecond,
	})
	defer cleanup()

	u := fmt.Sprintf("ws://%s/v1/terminals/%s/ws", addr, snap.ID)
	c, resp, err := websocket.DefaultDialer.Dial(u, nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial real PTY ws: %v", err)
	}
	defer func() { _ = c.Close() }()

	var captured strings.Builder
	sawReplayDone := false
	sawExit := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !sawExit {
		_ = c.SetReadDeadline(deadline)
		mt, data, rErr := c.ReadMessage()
		if rErr != nil {
			break
		}
		if mt == websocket.BinaryMessage {
			captured.Write(data)
			continue
		}
		var frame map[string]any
		if json.Unmarshal(data, &frame) == nil {
			switch frame["type"] {
			case "replay_done":
				sawReplayDone = true
			case "exit":
				sawExit = true
			}
		}
	}
	if !sawReplayDone || !sawExit || !strings.Contains(captured.String(), "REAL_PTY_WS_OK") {
		t.Fatalf("real PTY WS stream incomplete: replayDone=%v exit=%v output=%q", sawReplayDone, sawExit, captured.String())
	}
	_ = c.Close()

	// Verify Pong timeout disconnects an unresponsive client cleanly.
	fakeSess := newFakePTYSession("term_pong", nil)
	addr2, gw2, _, cleanup2 := startPTYWSServer(t, realtime.PTYWSGatewayConfig{
		LookupSession: func(tid string) (realtime.PTYSessionHandle, error) {
			if tid == fakeSess.ID() {
				return fakeSess, nil
			}
			return nil, errors.New("not found")
		},
		PingInterval: 50 * time.Millisecond,
		PongTimeout:  60 * time.Millisecond,
	})
	defer cleanup2()

	c2, resp2, err := websocket.DefaultDialer.Dial("ws://"+addr2+"/v1/terminals/term_pong/ws", nil)
	if resp2 != nil && resp2.Body != nil {
		_ = resp2.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial pong-timeout ws: %v", err)
	}
	defer func() { _ = c2.Close() }()
	// Suppress automatic Pong replies so server-side Pong timeout triggers.
	c2.SetPingHandler(func(string) error { return nil })

	// Drain until server closes due to Pong timeout.
	_ = c2.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		if _, _, rErr := c2.ReadMessage(); rErr != nil {
			break
		}
	}
	// Wait briefly for server unregister cleanup across both gateways (zero time.Sleep).
	waitEnd := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitEnd) && (gw2.ActiveConnections() > 0 || gw.ActiveConnections() > 0) {
		runtime.Gosched()
	}
	if gw2.ActiveConnections() != 0 || gw.ActiveConnections() != 0 {
		t.Fatalf("expected 0 active connections after disconnect/timeout, got gw=%d gw2=%d", gw.ActiveConnections(), gw2.ActiveConnections())
	}
}

// TestPTYWSRapidExitAlwaysDeliversExitFrame verifies that both an already-exited
// managed terminal and a rapidly exiting live terminal always flush output and
// the JSON exit frame before closing the WebSocket connection.
func TestPTYWSRapidExitAlwaysDeliversExitFrame(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := t.TempDir()
	termSvc := terminal.NewService(terminal.ServiceConfig{})
	defer func() { _ = termSvc.Close() }()

	sh, args := "/bin/sh", []string{"-c", "echo FAST_EXIT_OK; exit 0"}
	if runtime.GOOS == "windows" {
		sh, args = "cmd.exe", []string{"/d", "/c", "echo FAST_EXIT_OK & exit 0"}
	}
	snap, err := termSvc.CreateTerminal(ctx, terminal.CreateInput{
		WorktreeID:   "wt_fast_exit",
		WorktreePath: root,
		Shell:        sh,
		Args:         args,
		Cols:         80,
		Rows:         24,
	})
	if err != nil {
		t.Fatalf("CreateTerminal: %v", err)
	}
	managed, err := termSvc.GetManagedTerminal(snap.ID)
	if err != nil {
		t.Fatalf("GetManagedTerminal: %v", err)
	}
	// Wait until the process has fully exited so we also exercise the immediate
	// post-exit Subscribe + replay_done + exit + graceful close path.
	waitDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(waitDeadline) {
		if _, exited := managed.ExitCode(); exited {
			break
		}
		runtime.Gosched()
	}

	addr, gw, _, cleanup := startPTYWSServer(t, realtime.PTYWSGatewayConfig{
		LookupSession: func(tid string) (realtime.PTYSessionHandle, error) {
			return termSvc.GetManagedTerminal(tid)
		},
	})
	defer cleanup()

	c, resp, err := websocket.DefaultDialer.Dial(fmt.Sprintf("ws://%s/v1/terminals/%s/ws", addr, snap.ID), nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial post-exit PTY ws: %v", err)
	}
	defer func() { _ = c.Close() }()

	var out strings.Builder
	sawReplayDone := false
	sawExit := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !sawExit {
		_ = c.SetReadDeadline(deadline)
		mt, data, rErr := c.ReadMessage()
		if rErr != nil {
			break
		}
		if mt == websocket.BinaryMessage {
			out.Write(data)
			continue
		}
		var frame struct {
			Type string `json:"type"`
			Code int    `json:"code"`
		}
		if json.Unmarshal(data, &frame) == nil {
			switch frame.Type {
			case "replay_done":
				sawReplayDone = true
			case "exit":
				sawExit = true
			}
		}
	}
	if !sawReplayDone || !sawExit || !strings.Contains(out.String(), "FAST_EXIT_OK") {
		t.Fatalf("post-exit PTY WS stream incomplete: replayDone=%v exit=%v output=%q", sawReplayDone, sawExit, out.String())
	}
	_ = c.Close()
	waitEnd := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitEnd) && gw.ActiveConnections() > 0 {
		runtime.Gosched()
	}
	if gw.ActiveConnections() != 0 {
		t.Fatalf("expected 0 active connections after post-exit close, got %d", gw.ActiveConnections())
	}
}
