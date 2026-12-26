package realtime_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/network/standard"
	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/biz/handler/realtime"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/pkg/constants"
)

func startTestHertzServer(t *testing.T, heartbeat time.Duration) (string, *realtime.Hub, func()) {
	t.Helper()
	middleware.RegisterGoPoolPanicHandler(nil)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 127.0.0.1:0: %v", err)
	}
	addr := ln.Addr().String()

	hub := realtime.NewHub(heartbeat)
	h := server.New(
		server.WithListener(ln),
		server.WithTransport(standard.NewTransporter),
		server.WithStreamBody(true),
		server.WithExitWaitTime(500*time.Millisecond),
	)
	h.Use(middleware.Recovery(), middleware.RequestID())
	h.GET("/v1/ws", hub.DeviceWSHandler(nil))
	h.GET("/v1/events/stream", func(ctx context.Context, c *app.RequestContext) {
		hub.ServeGlobalSSE(ctx, c, "", "", nil)
	})
	h.POST("/v1/events/cancel", hub.CancelHandler())

	go func() {
		_ = h.Run()
	}()

	// Wait until the listener accepts HTTP connections.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, dialErr := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			break
		}
		runtime.Gosched()
	}

	cleanup := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = h.Shutdown(ctx)
	}
	return addr, hub, cleanup
}

// TestHertzStandardWebSocketLargeFrameAnd4401Kick verifies that
// adaptor.HertzHandler + gorilla/websocket under standard.NewTransporter handles
// bidirectional text frames, >=64KB large frames, and server-side 4401 kicks.
func TestHertzStandardWebSocketLargeFrameAnd4401Kick(t *testing.T) {
	addr, hub, cleanup := startTestHertzServer(t, 30*time.Millisecond)
	defer cleanup()

	wsURL := fmt.Sprintf("ws://%s/v1/ws?conn_id=dev-1", addr)
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial failed: %v", err)
	}
	defer func() {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		_ = conn.Close()
	}()

	// 1. Small bidirectional text frame.
	if err := conn.WriteMessage(websocket.TextMessage, []byte("hello-hertz-standard")); err != nil {
		t.Fatalf("ws write small text: %v", err)
	}
	mt, got, err := conn.ReadMessage()
	if err != nil || mt != websocket.TextMessage || string(got) != "hello-hertz-standard" {
		t.Fatalf("unexpected small echo: mt=%d got=%q err=%v", mt, string(got), err)
	}

	// 2. Large >=64KB frame (96KB payload).
	largePayload := strings.Repeat("A", 96*1024)
	if err := conn.WriteMessage(websocket.TextMessage, []byte(largePayload)); err != nil {
		t.Fatalf("ws write 96KB frame: %v", err)
	}
	mt, gotLarge, err := conn.ReadMessage()
	if err != nil || mt != websocket.TextMessage || len(gotLarge) != len(largePayload) {
		t.Fatalf("unexpected large echo: mt=%d len=%d err=%v", mt, len(gotLarge), err)
	}

	// 3. Server-initiated 4401 revocation kick.
	if err := hub.KickWS("dev-1", constants.WSCloseDeviceRevoked, "device_revoked"); err != nil {
		t.Fatalf("KickWS failed: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, _, readErr := conn.ReadMessage()
	var closeErr *websocket.CloseError
	if !errors.As(readErr, &closeErr) {
		t.Fatalf("expected *websocket.CloseError on 4401 kick, got: %v", readErr)
	}
	if closeErr.Code != constants.WSCloseDeviceRevoked {
		t.Fatalf("expected close code %d, got %d", constants.WSCloseDeviceRevoked, closeErr.Code)
	}
}

// TestHertzStandardSSEDisconnectHeartbeatAndCancel verifies that
// Hertz pkg/protocol/sse under standard.NewTransporter exits cleanly on abrupt
// TCP disconnect via ": ping\n\n" write-error detection and on explicit /cancel.
func TestHertzStandardSSEDisconnectHeartbeatAndCancel(t *testing.T) {
	addr, hub, cleanup := startTestHertzServer(t, 30*time.Millisecond)
	defer cleanup()

	// Part A: Abrupt client TCP reset detected by periodic ": ping\n\n" heartbeat.
	rawConn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("raw tcp dial: %v", err)
	}
	reqText := "GET /v1/events/stream?stream_id=drop-1 HTTP/1.1\r\nHost: " + addr + "\r\nAccept: text/event-stream\r\n\r\n"
	if _, err := rawConn.Write([]byte(reqText)); err != nil {
		_ = rawConn.Close()
		t.Fatalf("write SSE HTTP request: %v", err)
	}
	reader := bufio.NewReader(rawConn)
	readySeen := false
	_ = rawConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for i := 0; i < 32; i++ {
		line, readErr := reader.ReadString('\n')
		if readErr != nil {
			_ = rawConn.Close()
			t.Fatalf("read SSE initial connected comment: %v", readErr)
		}
		if strings.Contains(line, ":connected") || strings.Contains(line, ": connected") {
			readySeen = true
			break
		}
	}
	if !readySeen {
		_ = rawConn.Close()
		t.Fatal("did not receive initial SSE connected comment")
	}

	// Abruptly reset client TCP socket to simulate Windows client crash/drop.
	if tcpConn, ok := rawConn.(*net.TCPConn); ok {
		_ = tcpConn.SetLinger(0)
	}
	_ = rawConn.Close()

	waitCtx, waitCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer waitCancel()
	if err := hub.WaitStreamExited(waitCtx, "drop-1"); err != nil {
		t.Fatalf("SSE handler did not exit after client TCP drop: %v", err)
	}

	// Part B: Explicit POST /v1/events/cancel cancels an active stream immediately.
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+addr+"/v1/events/stream?stream_id=cancel-1", nil)
	if err != nil {
		t.Fatalf("build SSE request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("open SSE stream for cancel test: %v", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	br := bufio.NewReader(resp.Body)
	for i := 0; i < 16; i++ {
		line, readErr := br.ReadString('\n')
		if readErr != nil {
			t.Fatalf("read SSE connected comment for cancel test: %v", readErr)
		}
		if strings.Contains(line, ":connected") || strings.Contains(line, ": connected") {
			break
		}
	}

	cancelResp, err := http.Post("http://"+addr+"/v1/events/cancel?stream_id=cancel-1", "application/json", nil)
	if err != nil {
		t.Fatalf("POST /cancel failed: %v", err)
	}
	_ = cancelResp.Body.Close()
	if cancelResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /cancel, got %d", cancelResp.StatusCode)
	}

	cancelWaitCtx, cancelWaitCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelWaitCancel()
	if err := hub.WaitStreamExited(cancelWaitCtx, "cancel-1"); err != nil {
		t.Fatalf("SSE stream did not exit after /cancel: %v", err)
	}
	if got := hub.ActiveStreamCount(); got != 0 {
		t.Fatalf("expected 0 active streams after cleanup, got %d", got)
	}
}

// TestHubDuplicateStreamIDTakeoverAndZeroTimeoutShutdown verifies that
// registering a duplicate stream_id immediately cancels the superseded stream,
// preserves the replacement stream handle on old-stream teardown, releases all
// tracking entries on exit, and allows graceful Hertz shutdown without timeout.
func TestHubDuplicateStreamIDTakeoverAndZeroTimeoutShutdown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 127.0.0.1:0: %v", err)
	}
	addr := ln.Addr().String()
	middleware.RegisterGoPoolPanicHandler(nil)

	hub := realtime.NewHub(50 * time.Millisecond)
	h := server.New(
		server.WithListener(ln),
		server.WithTransport(standard.NewTransporter),
		server.WithStreamBody(true),
		server.WithExitWaitTime(2*time.Second),
	)
	h.Use(middleware.Recovery(), middleware.RequestID())
	h.GET("/v1/events/stream", func(ctx context.Context, c *app.RequestContext) {
		hub.ServeGlobalSSE(ctx, c, "", "", nil)
	})
	h.POST("/v1/events/cancel", hub.CancelHandler())
	h.OnShutdown = append(h.OnShutdown, func(_ context.Context) {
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

	client := &http.Client{
		Transport: &http.Transport{DisableKeepAlives: true},
	}

	openStream := func(streamID string) (*http.Response, *bufio.Reader) {
		t.Helper()
		req, reqErr := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+addr+"/v1/events/stream?stream_id="+streamID, nil)
		if reqErr != nil {
			t.Fatalf("build SSE request: %v", reqErr)
		}
		resp, doErr := client.Do(req)
		if doErr != nil {
			t.Fatalf("open SSE stream: %v", doErr)
		}
		br := bufio.NewReader(resp.Body)
		for i := 0; i < 16; i++ {
			line, readErr := br.ReadString('\n')
			if readErr != nil {
				_ = resp.Body.Close()
				t.Fatalf("read SSE connected comment: %v", readErr)
			}
			if strings.Contains(line, ":connected") || strings.Contains(line, ": connected") {
				return resp, br
			}
		}
		_ = resp.Body.Close()
		t.Fatal("did not receive :connected comment")
		return nil, nil
	}

	// Open stream #1 with stream_id=dup-1.
	resp1, br1 := openStream("dup-1")
	defer func() { _ = resp1.Body.Close() }()

	// Open stream #2 with the same stream_id=dup-1; stream #1 must be cancelled promptly.
	resp2, br2 := openStream("dup-1")
	defer func() { _ = resp2.Body.Close() }()

	stream1Closed := make(chan error, 1)
	go func() {
		_, copyErr := io.Copy(io.Discard, br1)
		stream1Closed <- copyErr
	}()
	select {
	case copyErr := <-stream1Closed:
		if copyErr != nil && !errors.Is(copyErr, io.EOF) {
			t.Fatalf("unexpected error draining superseded stream #1: %v", copyErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("superseded stream #1 did not terminate after duplicate stream_id takeover")
	}
	_ = resp1.Body.Close()

	// Stream #2 must still be registered and cancellable via /cancel.
	if got := hub.ActiveStreamCount(); got != 1 {
		t.Fatalf("expected 1 active stream after takeover, got %d", got)
	}
	cancelResp, err := client.Post("http://"+addr+"/v1/events/cancel?stream_id=dup-1", "application/json", nil)
	if err != nil {
		t.Fatalf("POST /cancel for replacement stream failed: %v", err)
	}
	_ = cancelResp.Body.Close()
	if cancelResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 cancelling replacement stream #2, got %d", cancelResp.StatusCode)
	}

	waitCtx, waitCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer waitCancel()
	if err := hub.WaitStreamExited(waitCtx, "dup-1"); err != nil {
		t.Fatalf("replacement stream #2 did not exit after /cancel: %v", err)
	}
	_, _ = io.Copy(io.Discard, br2)
	_ = resp2.Body.Close()
	if got := hub.ActiveStreamCount(); got != 0 {
		t.Fatalf("expected 0 active streams after cancelling replacement stream, got %d", got)
	}

	// Graceful shutdown must complete rapidly with zero timeout error.
	shutdownStart := time.Now()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutdownCancel()
	if err := h.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("graceful shutdown failed: %v", err)
	}
	if elapsed := time.Since(shutdownStart); elapsed >= 1500*time.Millisecond {
		t.Fatalf("graceful shutdown took too long (%v), indicating an orphaned stream", elapsed)
	}
}

type mockSSEWriter struct {
	mu          sync.Mutex
	comments    []string
	failAfterOK int
	failErr     error
}

func (m *mockSSEWriter) WriteComment(comment string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failAfterOK > 0 && len(m.comments) >= m.failAfterOK {
		return m.failErr
	}
	m.comments = append(m.comments, comment)
	return nil
}

func (m *mockSSEWriter) snapshot() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(m.comments))
	copy(out, m.comments)
	return out
}

// TestSSEHeartbeatVirtualClockSynctest drives the production Hub
// RunSSEHeartbeatLoop under Go 1.25 testing/synctest virtual time to assert
// three 15s ": ping" heartbeats followed by immediate cancel-and-exit on write
// error with zero goroutine leaks.
func TestSSEHeartbeatVirtualClockSynctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Default interval (0) resolves to production 15s heartbeat.
		hub := realtime.NewHub(0)
		writer := &mockSSEWriter{
			failAfterOK: 3,
			failErr:     io.ErrClosedPipe,
		}

		streamCtx, cancel := context.WithCancel(context.Background())
		defer cancel()

		done := make(chan struct{})
		go func() {
			defer close(done)
			defer cancel()
			hub.RunSSEHeartbeatLoop(streamCtx, writer)
		}()

		// Advance 3 production 15s heartbeat ticks (45s virtual time).
		time.Sleep(3 * constants.DefaultSSEHeartbeatInterval)
		synctest.Wait()

		got := writer.snapshot()
		if len(got) != 3 {
			t.Fatalf("expected 3 production ': ping' heartbeats after 45s virtual time, got %d (%v)", len(got), got)
		}
		for i, c := range got {
			if c != "ping" {
				t.Fatalf("heartbeat[%d] = %q, want %q", i, c, "ping")
			}
		}

		// On the 4th 15s tick the writer returns io.ErrClosedPipe; the loop must
		// exit immediately and trigger stream context cancellation with no leak.
		time.Sleep(constants.DefaultSSEHeartbeatInterval)
		synctest.Wait()

		select {
		case <-done:
		default:
			t.Fatal("production RunSSEHeartbeatLoop did not exit on write error")
		}
		if !errors.Is(streamCtx.Err(), context.Canceled) {
			t.Fatalf("expected streamCtx to be cancelled after write error, got %v", streamCtx.Err())
		}
	})
}
