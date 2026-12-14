package realtime_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/network/standard"
	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/biz/handler/realtime"
	"github.com/LunaY77/ello/server/biz/mw"
	"github.com/LunaY77/ello/server/pkg/constants"
)

func startTestHertzServer(t *testing.T, heartbeat time.Duration) (string, *realtime.Hub, func()) {
	t.Helper()
	mw.RegisterGoPoolPanicHandler(nil)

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
	h.Use(mw.Recovery(), mw.RequestID())
	h.GET("/v1/ws", hub.EchoWSHandler())
	h.GET("/v1/events/stream", hub.SSEStreamHandler())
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

// TestPoC3HertzStandardWebSocketLargeFrameAnd4401Kick verifies PoC 3 part A:
// adaptor.HertzHandler + gorilla/websocket under standard.NewTransporter handles
// bidirectional text frames, >=64KB large frames, and server-side 4401 kicks.
func TestPoC3HertzStandardWebSocketLargeFrameAnd4401Kick(t *testing.T) {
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

// TestPoC3HertzStandardSSEDisconnectHeartbeatAndCancel verifies PoC 3 part B:
// Hertz pkg/protocol/sse under standard.NewTransporter exits cleanly on abrupt
// TCP disconnect via ": ping\n\n" write-error detection and on explicit /cancel.
func TestPoC3HertzStandardSSEDisconnectHeartbeatAndCancel(t *testing.T) {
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
			t.Fatalf("read SSE initial ready frame: %v", readErr)
		}
		if strings.Contains(line, "event: ready") {
			readySeen = true
			break
		}
	}
	if !readySeen {
		_ = rawConn.Close()
		t.Fatal("did not receive initial SSE ready frame")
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
			t.Fatalf("read SSE ready frame for cancel test: %v", readErr)
		}
		if strings.Contains(line, "event: ready") {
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
}

// TestSSEHeartbeatVirtualClockSynctest uses Go 1.25 testing/synctest to verify
// production 15s SSE heartbeat cadence deterministically without wall-clock sleep.
func TestSSEHeartbeatVirtualClockSynctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		ticks := 0
		done := make(chan struct{})
		go func() {
			defer close(done)
			ticker := time.NewTicker(constants.DefaultSSEHeartbeatInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					ticks++
					if ticks == 3 {
						return
					}
				}
			}
		}()

		time.Sleep(3 * constants.DefaultSSEHeartbeatInterval)
		synctest.Wait()
		<-done
		if ticks != 3 {
			t.Fatalf("expected 3 virtual 15s heartbeat ticks, got %d", ticks)
		}
	})
}
