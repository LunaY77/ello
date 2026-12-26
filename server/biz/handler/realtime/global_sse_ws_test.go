package realtime_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"strconv"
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

func startGlobalRealtimeServer(t *testing.T, heartbeat time.Duration) (string, *realtime.Hub, func()) {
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
		cursor := strings.TrimSpace(string(c.Request.Header.Peek("Last-Event-ID")))
		if cursor == "" {
			cursor = strings.TrimSpace(string(c.QueryArgs().Peek("after")))
		}
		deviceID := strings.TrimSpace(string(c.QueryArgs().Peek("device_id")))
		hub.ServeGlobalSSE(ctx, c, cursor, deviceID, nil)
	})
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

	return addr, hub, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = h.Shutdown(ctx)
	}
}

type sseFrame struct {
	id    string
	event string
	data  string
}

func readSSEFrame(t *testing.T, br *bufio.Reader) sseFrame {
	t.Helper()
	var f sseFrame
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("readSSEFrame error: %v", err)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if f.event != "" || f.data != "" || f.id != "" {
				return f
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "id:") {
			f.id = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
		} else if strings.HasPrefix(line, "event:") {
			f.event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		} else if strings.HasPrefix(line, "data:") {
			f.data = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		}
	}
}

// TestHubKickDevice4401TargetedWSAndSSEDisconnect verifies millisecond-level
// targeted 4401 WebSocket kicks across multiple connections for a revoked
// device without impacting other connected devices, and immediate termination
// of that device's active Global SSE stream.
func TestHubKickDevice4401TargetedWSAndSSEDisconnect(t *testing.T) {
	addr, hub, cleanup := startGlobalRealtimeServer(t, 5*time.Second)
	defer cleanup()

	dialWS := func(connID, deviceID string) *websocket.Conn {
		t.Helper()
		u := fmt.Sprintf("ws://%s/v1/ws?conn_id=%s&device_id=%s", addr, connID, deviceID)
		c, resp, err := websocket.DefaultDialer.Dial(u, nil)
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if err != nil {
			t.Fatalf("dial %s: %v", u, err)
		}
		return c
	}

	wsA1 := dialWS("c-a1", "dev_A")
	defer func() { _ = wsA1.Close() }()
	wsA2 := dialWS("c-a2", "dev_A")
	defer func() { _ = wsA2.Close() }()
	wsB1 := dialWS("c-b1", "dev_B")
	defer func() { _ = wsB1.Close() }()

	// Confirm every upgraded WebSocket has completed server-side registerWS
	// before calling KickDevice; HTTP 101 completes before registerWS runs, so
	// an echo round-trip eliminates scheduling races under heavy CI load.
	confirmWSRegistered := func(name string, conn *websocket.Conn, token string) {
		t.Helper()
		if wErr := conn.WriteMessage(websocket.TextMessage, []byte(token)); wErr != nil {
			t.Fatalf("%s handshake echo write: %v", name, wErr)
		}
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, got, rErr := conn.ReadMessage()
		if rErr != nil || string(got) != token {
			t.Fatalf("%s handshake echo read = (%q, %v), want %q", name, string(got), rErr, token)
		}
		_ = conn.SetReadDeadline(time.Time{})
	}
	confirmWSRegistered("wsA1", wsA1, "ready-a1")
	confirmWSRegistered("wsA2", wsA2, "ready-a2")
	confirmWSRegistered("wsB1", wsB1, "ready-b1")

	// Open a Global SSE stream for dev_A and confirm both the initial :connected
	// comment (written strictly after registerStream + bus.Subscribe) and the
	// seeded backlog event before kicking dev_A.
	hub.Bus().Publish("device", "dev_A", "created", nil, map[string]any{"device_id": "dev_A"}, nil)
	sseReq, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+addr+"/v1/events/stream?device_id=dev_A&after=0", nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("open SSE for dev_A: %v", err)
	}
	defer func() { _ = sseResp.Body.Close() }()
	sseBR := bufio.NewReader(sseResp.Body)
	connectedLine, err := sseBR.ReadString('\n')
	if err != nil {
		t.Fatalf("read initial SSE connected comment: %v", err)
	}
	if got := strings.TrimRight(connectedLine, "\r\n"); !strings.HasPrefix(got, ":") || strings.TrimSpace(strings.TrimPrefix(got, ":")) != "connected" {
		t.Fatalf("first SSE line = %q, want ':connected' or ': connected'", got)
	}
	firstFrame := readSSEFrame(t, sseBR)
	if firstFrame.event != "entity.changed" || firstFrame.id != "1" {
		t.Fatalf("unexpected initial SSE frame: %+v", firstFrame)
	}

	if !hub.HasDeviceConnections("dev_A") {
		t.Fatal("expected HasDeviceConnections(dev_A) to be true before kick")
	}

	// Kick dev_A with 4401 and verify millisecond disconnect of both WS + SSE.
	kickStart := time.Now()
	kicked := hub.KickDevice("dev_A", constants.WSCloseDeviceRevoked, "Device revoked")
	if kicked != 2 {
		t.Fatalf("KickDevice(dev_A) kicked = %d, want 2", kicked)
	}

	for name, conn := range map[string]*websocket.Conn{"wsA1": wsA1, "wsA2": wsA2} {
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _, rErr := conn.ReadMessage()
		var closeErr *websocket.CloseError
		if !errors.As(rErr, &closeErr) || closeErr.Code != constants.WSCloseDeviceRevoked {
			t.Fatalf("%s expected close code 4401, got: %v", name, rErr)
		}
	}
	if elapsed := time.Since(kickStart); elapsed > time.Second {
		t.Fatalf("4401 WS kick took too long: %v", elapsed)
	}

	// dev_A's SSE stream must hit EOF immediately.
	sseClosed := make(chan error, 1)
	go func() {
		_, cErr := io.Copy(io.Discard, sseBR)
		sseClosed <- cErr
	}()
	select {
	case cErr := <-sseClosed:
		if cErr != nil && !errors.Is(cErr, io.EOF) {
			t.Fatalf("unexpected error closing dev_A SSE stream: %v", cErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("dev_A Global SSE stream did not terminate after KickDevice")
	}

	// dev_B's WebSocket must remain completely unaffected.
	if err := wsB1.WriteMessage(websocket.TextMessage, []byte("still-alive")); err != nil {
		t.Fatalf("wsB1 write after dev_A kick: %v", err)
	}
	_ = wsB1.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, msg, err := wsB1.ReadMessage()
	if err != nil || string(msg) != "still-alive" {
		t.Fatalf("wsB1 echo failed after dev_A kick: msg=%q err=%v", string(msg), err)
	}
}

// TestGlobalSSEEntitiesResumeAndResyncRequired verifies device, host_bridge,
// and settings entity.changed frames, Last-Event-ID exact replay, and
// resync_required on evicted/ahead/invalid cursors.
func TestGlobalSSEEntitiesResumeAndResyncRequired(t *testing.T) {
	addr, hub, cleanup := startGlobalRealtimeServer(t, 5*time.Second)
	defer cleanup()

	rev := int64(2)
	hub.Bus().Publish("device", "dev_1", "created", nil, map[string]any{"name": "Phone"}, nil)
	hub.Bus().Publish("host_bridge", "host_1", "updated", nil, map[string]any{"online": true}, nil)
	hub.Bus().Publish("settings", "global", "updated", &rev, map[string]any{"keep_awake": true}, nil)

	// 1. Resume from Last-Event-ID: 1 -> must replay seq 2 (host_bridge) and seq 3 (settings).
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/v1/events/stream", nil)
	req.Header.Set("Last-Event-ID", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /v1/events/stream: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	br := bufio.NewReader(resp.Body)

	f2 := readSSEFrame(t, br)
	f3 := readSSEFrame(t, br)
	if f2.id != "2" || f2.event != "entity.changed" || !strings.Contains(f2.data, `"entity":"host_bridge"`) {
		t.Fatalf("unexpected frame 2: %+v", f2)
	}
	if f3.id != "3" || f3.event != "entity.changed" || !strings.Contains(f3.data, `"entity":"settings"`) {
		t.Fatalf("unexpected frame 3: %+v", f3)
	}
	cancel()

	// 2. Cursor ahead -> resync_required without SSE id:.
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	req2, _ := http.NewRequestWithContext(ctx2, http.MethodGet, "http://"+addr+"/v1/events/stream", nil)
	req2.Header.Set("Last-Event-ID", "999")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("GET /v1/events/stream ahead: %v", err)
	}
	defer func() { _ = resp2.Body.Close() }()
	fResync := readSSEFrame(t, bufio.NewReader(resp2.Body))
	if fResync.event != "resync_required" || fResync.id != "" {
		t.Fatalf("expected resync_required without id:, got %+v", fResync)
	}
	var payload realtime.ResyncRequiredEvent
	if err := json.Unmarshal([]byte(fResync.data), &payload); err != nil {
		t.Fatalf("unmarshal resync_required: %v", err)
	}
	if payload.Reason != "cursor_ahead" || payload.LatestSeq != 3 {
		t.Fatalf("unexpected resync_required payload: %+v", payload)
	}
	cancel2()

	// 3. Evicted cursor (publish 4 events on a 2-slot ring -> ring holds [3,4], seq 2 is evicted).
	smallBus := realtime.NewGlobalEventBus(2, 8, nil)
	smallBus.Publish("device", "dev_1", "created", nil, nil, nil)
	smallBus.Publish("device", "dev_2", "created", nil, nil, nil)
	smallBus.Publish("device", "dev_3", "created", nil, nil, nil)
	smallBus.Publish("device", "dev_4", "created", nil, nil, nil)
	subEvicted := smallBus.Subscribe("1", "")
	defer subEvicted.Close("test_done")
	firstEvicted, ok := subEvicted.NextBacklog()
	if !ok || firstEvicted.Resync == nil || firstEvicted.Resync.Reason != "cursor_evicted" {
		t.Fatalf("expected cursor_evicted resync frame, got (%+v, %v)", firstEvicted, ok)
	}

	// 4. Invalid cursor -> invalid_cursor resync_required frame.
	subInvalid := smallBus.Subscribe("not-a-seq", "")
	defer subInvalid.Close("test_done")
	firstInvalid, ok := subInvalid.NextBacklog()
	if !ok || firstInvalid.Resync == nil || firstInvalid.Resync.Reason != "invalid_cursor" {
		t.Fatalf("expected invalid_cursor resync frame, got (%+v, %v)", firstInvalid, ok)
	}
}

type mockGlobalSSEWriter struct {
	mu          sync.Mutex
	events      []string
	comments    []string
	failAfterHB int
}

func (m *mockGlobalSSEWriter) WriteEvent(id, event string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, id+"|"+event+"|"+string(data))
	return nil
}

func (m *mockGlobalSSEWriter) WriteComment(comment string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failAfterHB > 0 && len(m.comments) >= m.failAfterHB {
		return io.ErrClosedPipe
	}
	m.comments = append(m.comments, comment)
	return nil
}

// TestGlobalSSELoopSynctest15sHeartbeatAndEvents drives the production
// Hub.RunGlobalSSELoop under Go 1.25 testing/synctest virtual time to assert
// backlog replay, live entity.changed delivery, 15s ": ping" heartbeats, and
// zero-leak exit on write error.
func TestGlobalSSELoopSynctest15sHeartbeatAndEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub := realtime.NewHub(0) // resolves to production 15s heartbeat
		hub.Bus().Publish("device", "dev_sync", "created", nil, map[string]any{"name": "Pixel"}, nil)

		sub := hub.Bus().Subscribe("0", "dev_sync")
		writer := &mockGlobalSSEWriter{failAfterHB: 2}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		done := make(chan struct{})
		go func() {
			defer close(done)
			defer sub.Close("done")
			hub.RunGlobalSSELoop(ctx, writer, sub)
		}()

		synctest.Wait()
		hub.Bus().Publish("settings", "global", "updated", nil, map[string]any{"keep_awake": true}, nil)
		synctest.Wait()

		// Advance 2 production 15s heartbeat intervals (30s virtual time).
		time.Sleep(2 * constants.DefaultSSEHeartbeatInterval)
		synctest.Wait()

		writer.mu.Lock()
		evCount := len(writer.events)
		comments := append([]string(nil), writer.comments...)
		writer.mu.Unlock()
		if evCount != 2 || len(comments) != 2 || comments[0] != "ping" || comments[1] != "ping" {
			t.Fatalf("expected 2 events and 2 'ping' heartbeats after 30s virtual time, got events=%d comments=%q", evCount, comments)
		}

		// 3rd heartbeat fails with io.ErrClosedPipe -> loop exits cleanly without leaking.
		time.Sleep(constants.DefaultSSEHeartbeatInterval)
		synctest.Wait()

		select {
		case <-done:
		default:
			t.Fatal("RunGlobalSSELoop did not exit after heartbeat write error")
		}
	})
}

// TestGlobalEventBusSlowConsumerEvictionDoesNotDeadlock reproduces PR #177
// Round-1 P0 deadlock where PublishNamed called sub.Close("slow_consumer")
// while still holding b.mu.Lock(), deadlocking on non-reentrant sync.Mutex.
func TestGlobalEventBusSlowConsumerEvictionDoesNotDeadlock(t *testing.T) {
	bus := realtime.NewGlobalEventBus(16, 2, nil)
	defer bus.Close()

	slowSub := bus.Subscribe("", "dev_slow")
	defer slowSub.Close("test_cleanup")

	// Publish 3 events against queueSize=2 without draining slowSub.
	// The 3rd publish MUST evict slowSub without deadlocking.
	pubDone := make(chan struct{})
	go func() {
		defer close(pubDone)
		bus.Publish("device", "dev_1", "created", nil, map[string]any{"n": 1}, nil)
		bus.Publish("device", "dev_2", "created", nil, map[string]any{"n": 2}, nil)
		bus.Publish("device", "dev_3", "created", nil, map[string]any{"n": 3}, nil)
	}()

	select {
	case <-pubDone:
	case <-time.After(2 * time.Second):
		t.Fatal("DEADLOCK: GlobalEventBus.PublishNamed hung on slow-consumer eviction")
	}

	// Bus must remain fully responsive after eviction.
	if got := bus.LatestSeq(); got != 3 {
		t.Fatalf("LatestSeq = %d, want 3", got)
	}
	if bus.HasDeviceSubscribers("dev_slow") {
		t.Fatal("expected evicted slow subscriber to be removed from bus")
	}
	ev4 := bus.Publish("device", "dev_4", "created", nil, map[string]any{"n": 4}, nil)
	if ev4.Seq != 4 {
		t.Fatalf("post-eviction Publish seq = %d, want 4", ev4.Seq)
	}

	// Evicted subscription Done() must be closed and queue must contain resync_required(slow_consumer).
	select {
	case <-slowSub.Done():
	case <-time.After(time.Second):
		t.Fatal("evicted slow subscription Done() was not closed")
	}

	var sawResync *realtime.ResyncRequiredEvent
	for {
		select {
		case frame := <-slowSub.Events():
			if frame.Resync != nil {
				sawResync = frame.Resync
			}
		default:
			goto drained
		}
	}
drained:
	if sawResync == nil || sawResync.Reason != "slow_consumer" || sawResync.LatestSeq != 3 {
		t.Fatalf("expected resync_required(reason=slow_consumer, latest_seq=3), got %+v", sawResync)
	}

	// Verify RunGlobalSSELoop delivers resync_required(slow_consumer) without an SSE id:.
	hub := realtime.NewHub(5 * time.Second)
	bus2 := realtime.NewGlobalEventBus(16, 1, nil)
	defer bus2.Close()
	evictedSub := bus2.Subscribe("", "dev_slow_sse")
	bus2.Publish("device", "d1", "created", nil, nil, nil)
	bus2.Publish("device", "d2", "created", nil, nil, nil) // triggers slow_consumer eviction

	writer := &mockGlobalSSEWriter{}
	hub.RunGlobalSSELoop(context.Background(), writer, evictedSub)
	writer.mu.Lock()
	events := append([]string(nil), writer.events...)
	writer.mu.Unlock()

	foundSlowResync := false
	for _, ev := range events {
		if strings.HasPrefix(ev, "|resync_required|") && strings.Contains(ev, `"reason":"slow_consumer"`) {
			foundSlowResync = true
		}
	}
	if !foundSlowResync {
		t.Fatalf("expected RunGlobalSSELoop to emit resync_required(slow_consumer) without id:, got %v", events)
	}
}

// TestHubMultiWSWithoutConnIDAllKickedWith4401AndQuerySpoofBlocked reproduces
// Security boundary checks:
//  1. Multiple WS connections for the same device without ?conn_id= (or with
//     duplicate ?conn_id=) must NEVER overwrite each other; KickDevice(4401)
//     must disconnect ALL of them.
//  2. When authFn != nil returns an empty deviceID (local_admin), untrusted
//     ?device_id=victim query params must be strictly ignored.
func TestHubMultiWSWithoutConnIDAllKickedWith4401AndQuerySpoofBlocked(t *testing.T) {
	middleware.RegisterGoPoolPanicHandler(nil)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 127.0.0.1:0: %v", err)
	}
	addr := ln.Addr().String()

	hub := realtime.NewHub(5 * time.Second)
	h := server.New(
		server.WithListener(ln),
		server.WithTransport(standard.NewTransporter),
		server.WithStreamBody(true),
		server.WithExitWaitTime(500*time.Millisecond),
	)
	h.Use(middleware.Recovery(), middleware.RequestID())
	h.GET("/v1/ws-echo", hub.DeviceWSHandler(nil))
	h.GET("/v1/ws-auth", hub.DeviceWSHandler(func(r *http.Request) (string, int, string) {
		switch r.Header.Get("Authorization") {
		case "Bearer tok-dev":
			return "dev_auth", constants.WSCloseNormal, ""
		case "Bearer tok-admin":
			return "", constants.WSCloseNormal, ""
		default:
			return "", constants.WSCloseDeviceRevoked, "Unauthorized"
		}
	}))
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
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = h.Shutdown(ctx)
	}()

	dial := func(path string, hdr http.Header) *websocket.Conn {
		t.Helper()
		c, resp, dErr := websocket.DefaultDialer.Dial("ws://"+addr+path, hdr)
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if dErr != nil {
			t.Fatalf("dial %s: %v", path, dErr)
		}
		return c
	}

	assertEcho := func(name string, c *websocket.Conn, payload string) {
		t.Helper()
		if wErr := c.WriteMessage(websocket.TextMessage, []byte(payload)); wErr != nil {
			t.Fatalf("%s write: %v", name, wErr)
		}
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, got, rErr := c.ReadMessage()
		if rErr != nil || string(got) != payload {
			t.Fatalf("%s echo got (%q, %v), want %q", name, string(got), rErr, payload)
		}
	}

	assertClosed4401 := func(name string, c *websocket.Conn) {
		t.Helper()
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _, rErr := c.ReadMessage()
		var closeErr *websocket.CloseError
		if !errors.As(rErr, &closeErr) || closeErr.Code != constants.WSCloseDeviceRevoked {
			t.Fatalf("%s expected close code 4401, got: %v", name, rErr)
		}
	}

	// 1. Two unauthenticated echo WS connections for dev_A WITHOUT ?conn_id= -> both kicked with 4401.
	wsA1 := dial("/v1/ws-echo?device_id=dev_A", nil)
	defer func() { _ = wsA1.Close() }()
	wsA2 := dial("/v1/ws-echo?device_id=dev_A", nil)
	defer func() { _ = wsA2.Close() }()
	assertEcho("wsA1", wsA1, "ping-1")
	assertEcho("wsA2", wsA2, "ping-2")

	if kicked := hub.KickDevice("dev_A", constants.WSCloseDeviceRevoked, "Device revoked"); kicked != 2 {
		t.Fatalf("KickDevice(dev_A) kicked = %d, want 2", kicked)
	}
	assertClosed4401("wsA1", wsA1)
	assertClosed4401("wsA2", wsA2)

	// 2. Duplicate explicit ?conn_id=same must NOT overwrite the existing slot.
	wsDup1 := dial("/v1/ws-echo?device_id=dev_dup&conn_id=same", nil)
	defer func() { _ = wsDup1.Close() }()
	wsDup2 := dial("/v1/ws-echo?device_id=dev_dup&conn_id=same", nil)
	defer func() { _ = wsDup2.Close() }()
	assertEcho("wsDup1", wsDup1, "dup-1")
	assertEcho("wsDup2", wsDup2, "dup-2")

	if kicked := hub.KickDevice("dev_dup", constants.WSCloseDeviceRevoked, "Device revoked"); kicked != 2 {
		t.Fatalf("KickDevice(dev_dup) kicked = %d, want 2", kicked)
	}
	assertClosed4401("wsDup1", wsDup1)
	assertClosed4401("wsDup2", wsDup2)

	// 3. Authenticated multi-WS without ?conn_id= and with spoofed ?device_id=spoofed.
	devHdr := http.Header{"Authorization": {"Bearer tok-dev"}}
	wsAuth1 := dial("/v1/ws-auth", devHdr)
	defer func() { _ = wsAuth1.Close() }()
	wsAuth2 := dial("/v1/ws-auth?conn_id=dup&device_id=spoofed", devHdr)
	defer func() { _ = wsAuth2.Close() }()
	assertEcho("wsAuth1", wsAuth1, "auth-1")
	assertEcho("wsAuth2", wsAuth2, "auth-2")

	if hub.HasDeviceConnections("spoofed") {
		t.Fatal("authenticated WS must ignore spoofed ?device_id=spoofed query param")
	}
	if kicked := hub.KickDevice("dev_auth", constants.WSCloseDeviceRevoked, "Device revoked"); kicked != 2 {
		t.Fatalf("KickDevice(dev_auth) kicked = %d, want 2", kicked)
	}
	assertClosed4401("wsAuth1", wsAuth1)
	assertClosed4401("wsAuth2", wsAuth2)

	// 4. local_admin (authFn returns empty deviceID) carrying malicious ?device_id=dev_victim
	// MUST NOT pollute dev_victim's connection index or be kicked by KickDevice(dev_victim).
	adminHdr := http.Header{"Authorization": {"Bearer tok-admin"}}
	wsAdmin := dial("/v1/ws-auth?device_id=dev_victim&conn_id=victim_slot", adminHdr)
	defer func() { _ = wsAdmin.Close() }()
	assertEcho("wsAdmin", wsAdmin, "admin-alive-1")

	if hub.HasDeviceConnections("dev_victim") {
		t.Fatal("local_admin WS with ?device_id=dev_victim polluted dev_victim connection table")
	}
	if kicked := hub.KickDevice("dev_victim", constants.WSCloseDeviceRevoked, "Device revoked"); kicked != 0 {
		t.Fatalf("KickDevice(dev_victim) kicked = %d, want 0", kicked)
	}
	assertEcho("wsAdmin-after-victim-kick", wsAdmin, "admin-alive-2")
}

// TestGlobalSSEEmptyStreamImmediateConnectedHeaderAndLiveEvent verifies that
// GET /v1/events/stream on an empty bus with the default 15s heartbeat flushes
// HTTP 200 OK headers and ": connected\n\n" immediately (< 1s), delivers live
// events published right after onOpen, and cleans up cleanly on cancellation.
func TestGlobalSSEEmptyStreamImmediateConnectedHeaderAndLiveEvent(t *testing.T) {
	addr, hub, cleanup := startGlobalRealtimeServer(t, 0) // default 15s heartbeat
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/v1/events/stream?stream_id=empty_fast&device_id=dev_fast", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	start := time.Now()
	resp, err := http.DefaultClient.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("GET /v1/events/stream: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if elapsed >= time.Second {
		t.Fatalf("initial SSE 200 OK header took %v, expected < 1s (must not block on 15s heartbeat)", elapsed)
	}

	br := bufio.NewReader(resp.Body)
	firstLine, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("read initial connected comment: %v", err)
	}
	if got := strings.TrimRight(firstLine, "\r\n"); !strings.HasPrefix(got, ":") || strings.TrimSpace(strings.TrimPrefix(got, ":")) != "connected" {
		t.Fatalf("first SSE line = %q, want ':connected' or ': connected'", got)
	}

	// Publish an event immediately after receiving ": connected" and assert instant delivery.
	hub.Bus().Publish("settings", "global", "updated", nil, map[string]any{"theme": "dark"}, nil)
	frame := readSSEFrame(t, br)
	if frame.id != "1" || frame.event != "entity.changed" || !strings.Contains(frame.data, `"entity":"settings"`) {
		t.Fatalf("unexpected live SSE frame: %+v", frame)
	}

	// Cancel stream scoped to dev_fast and verify zero goroutine / stream-table leak.
	if err := hub.CancelDeviceStream("dev_fast", "empty_fast"); err != nil {
		t.Fatalf("CancelDeviceStream: %v", err)
	}
	if err := hub.WaitDeviceStreamExited(ctx, "dev_fast", "empty_fast"); err != nil {
		t.Fatalf("WaitDeviceStreamExited: %v", err)
	}
	if got := hub.ActiveStreamCount(); got != 0 {
		t.Fatalf("ActiveStreamCount = %d after cancel, want 0", got)
	}
}

func TestGlobalEventBusRunActivityThrottlingAndBypass(t *testing.T) {
	var (
		clockMu sync.Mutex
		now     = time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	)
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}
	bus := realtime.NewGlobalEventBus(64, 64, func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	})
	defer bus.Close()

	sub := bus.Subscribe("", "dev_1")
	defer sub.Close("test_done")

	parentSID := "sess_parent_1"
	// 1. First event for a run publishes immediately.
	ev1, ok := bus.PublishRunActivity(realtime.RunActivityPayload{
		BotID:           "bot_1",
		SessionID:       "sess_child_1",
		ParentSessionID: &parentSID,
		RunID:           "run_act_1",
		Status:          "running",
		CurrentActivity: "bash: go test ./...",
	})
	if !ok || ev1.Event != "run.activity" || ev1.Entity != "run" || ev1.EntityID != "run_act_1" {
		t.Fatalf("first PublishRunActivity = (%+v, %t), want published run.activity", ev1, ok)
	}
	if ev1.Scope["parent_session_id"] != parentSID {
		t.Fatalf("expected parent_session_id in scope, got %+v", ev1.Scope)
	}

	// 2. Rapid same-status update inside the 1.5s throttle window is suppressed.
	advance(500 * time.Millisecond)
	if _, ok := bus.PublishRunActivity(realtime.RunActivityPayload{
		BotID:           "bot_1",
		SessionID:       "sess_child_1",
		ParentSessionID: &parentSID,
		RunID:           "run_act_1",
		Status:          "running",
		CurrentActivity: "read: service.go",
	}); ok {
		t.Fatal("expected rapid same-status activity update within 1.5s to be throttled")
	}

	// 3. Advancing past the 1.5s window permits the next same-status update.
	advance(1100 * time.Millisecond)
	ev2, ok := bus.PublishRunActivity(realtime.RunActivityPayload{
		BotID:           "bot_1",
		SessionID:       "sess_child_1",
		ParentSessionID: &parentSID,
		RunID:           "run_act_1",
		Status:          "running",
		CurrentActivity: "edit: delegations.go",
	})
	if !ok || !strings.Contains(string(ev2.Payload), `"current_activity":"edit: delegations.go"`) {
		t.Fatalf("expected post-window activity update to publish, got (%+v, %t)", ev2, ok)
	}

	// 4. Status transition bypasses throttle immediately even 100ms later.
	advance(100 * time.Millisecond)
	ev3, ok := bus.PublishRunActivity(realtime.RunActivityPayload{
		BotID:           "bot_1",
		SessionID:       "sess_child_1",
		ParentSessionID: &parentSID,
		RunID:           "run_act_1",
		Status:          "waiting_for_user",
		CurrentActivity: "Waiting for approval: bash",
	})
	if !ok || !strings.Contains(string(ev3.Payload), `"status":"waiting_for_user"`) {
		t.Fatalf("expected status transition to bypass throttle, got (%+v, %t)", ev3, ok)
	}

	// 5. Terminal status bypasses throttle immediately and evicts throttle map entry.
	advance(50 * time.Millisecond)
	ev4, ok := bus.PublishRunActivity(realtime.RunActivityPayload{
		BotID:           "bot_1",
		SessionID:       "sess_child_1",
		ParentSessionID: &parentSID,
		RunID:           "run_act_1",
		Status:          "completed",
		CurrentActivity: "",
	})
	if !ok || !strings.Contains(string(ev4.Payload), `"status":"completed"`) {
		t.Fatalf("expected terminal status to bypass throttle, got (%+v, %t)", ev4, ok)
	}

	// Explicit ClearRunActivity also resets throttle state immediately.
	if _, ok := bus.PublishRunActivity(realtime.RunActivityPayload{
		BotID:           "bot_1",
		SessionID:       "sess_child_1",
		RunID:           "run_act_clear",
		Status:          "running",
		CurrentActivity: "step 1",
	}); !ok {
		t.Fatal("expected initial run_act_clear publish to succeed")
	}
	bus.ClearRunActivity("run_act_clear")
	advance(10 * time.Millisecond)
	if _, ok := bus.PublishRunActivity(realtime.RunActivityPayload{
		BotID:           "bot_1",
		SessionID:       "sess_child_1",
		RunID:           "run_act_clear",
		Status:          "running",
		CurrentActivity: "step 1",
	}); !ok {
		t.Fatal("expected publish immediately after ClearRunActivity to bypass previous throttle state")
	}

	// 6. Concurrent publishes across runs remain race-free.
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			rid := "run_conc_" + strconv.Itoa(idx)
			bus.PublishRunActivity(realtime.RunActivityPayload{
				BotID:           "bot_c",
				SessionID:       "sess_c_" + strconv.Itoa(idx),
				RunID:           rid,
				Status:          "running",
				CurrentActivity: "running step",
			})
			bus.PublishRunActivity(realtime.RunActivityPayload{
				BotID:     "bot_c",
				SessionID: "sess_c_" + strconv.Itoa(idx),
				RunID:     rid,
				Status:    "completed",
			})
		}(i)
	}
	wg.Wait()
}

func TestGlobalEventBusActiveGUISubscriberCount(t *testing.T) {
	bus := realtime.NewGlobalEventBus(32, 8, nil)
	defer bus.Close()

	if got := bus.ActiveGUISubscriberCount(); got != 0 {
		t.Fatalf("initial ActiveGUISubscriberCount = %d, want 0", got)
	}

	// Non-GUI CLI subscribers MUST NOT increment ActiveGUISubscriberCount.
	cliSub := bus.Subscribe("", "")
	defer cliSub.Close("test_done")
	cliSub2 := bus.SubscribeWithClient("", "", "cli")
	defer cliSub2.Close("test_done")
	if got := bus.ActiveGUISubscriberCount(); got != 0 {
		t.Fatalf("ActiveGUISubscriberCount with CLI watchers = %d, want 0", got)
	}

	// GUI subscribers tagged with client=gui (case-insensitive) are counted accurately.
	guiSub1 := bus.SubscribeWithClient("", "dev_desktop", "gui")
	guiSub2 := bus.SubscribeWithClient("", "dev_mobile", " GUI ")
	if got := bus.ActiveGUISubscriberCount(); got != 2 {
		t.Fatalf("ActiveGUISubscriberCount with 2 GUI clients = %d, want 2", got)
	}

	guiSub1.Close("test_done")
	if got := bus.ActiveGUISubscriberCount(); got != 1 {
		t.Fatalf("ActiveGUISubscriberCount after closing 1 GUI client = %d, want 1", got)
	}

	guiSub2.Close("test_done")
	if got := bus.ActiveGUISubscriberCount(); got != 0 {
		t.Fatalf("ActiveGUISubscriberCount after closing all GUI clients = %d, want 0", got)
	}
}

// TestGlobalEventBusRingWrapAroundAndReplayOrder verifies that the O(1) circular
// replay ring preserves exact EarliestSeq/LatestSeq bounds, strictly ascending
// Last-Event-ID replay order, cursor_evicted/cursor_ahead boundaries, and
// slow-consumer resync_required metadata across multiple full 1,024-event wraps.
func TestGlobalEventBusRingWrapAroundAndReplayOrder(t *testing.T) {
	t.Parallel()

	bus := realtime.NewGlobalEventBus(0, 64, nil) // default 1,024-slot ring
	defer bus.Close()

	if earliest, ok := bus.EarliestSeq(); ok || earliest != 0 {
		t.Fatalf("empty bus EarliestSeq = (%d, %v), want (0, false)", earliest, ok)
	}

	const totalEvents = 2500
	const wantEarliest = int64(totalEvents - 1024 + 1) // 1477
	for i := 1; i <= totalEvents; i++ {
		ev := bus.Publish("item", fmt.Sprintf("it_%d", i), "updated", nil, map[string]int{"n": i}, nil)
		if ev.Seq != int64(i) {
			t.Fatalf("publish %d seq = %d, want %d", i, ev.Seq, i)
		}
	}

	if got := bus.LatestSeq(); got != totalEvents {
		t.Fatalf("LatestSeq = %d, want %d", got, totalEvents)
	}
	earliest, ok := bus.EarliestSeq()
	if !ok || earliest != wantEarliest {
		t.Fatalf("EarliestSeq = (%d, %v), want (%d, true)", earliest, ok, wantEarliest)
	}

	// 1. Cursor immediately before earliest retained slot triggers cursor_evicted.
	subEvicted := bus.Subscribe(strconv.FormatInt(wantEarliest-2, 10), "")
	defer subEvicted.Close("test_done")
	evictedFrame, hasEvicted := subEvicted.NextBacklog()
	if !hasEvicted || evictedFrame.Resync == nil || evictedFrame.Resync.Reason != "cursor_evicted" {
		t.Fatalf("expected cursor_evicted frame, got (%+v, %v)", evictedFrame, hasEvicted)
	}
	if evictedFrame.Resync.OldestAvailableSeq == nil || *evictedFrame.Resync.OldestAvailableSeq != wantEarliest || evictedFrame.Resync.LatestSeq != totalEvents {
		t.Fatalf("unexpected cursor_evicted bounds: %+v", evictedFrame.Resync)
	}

	// 2. Cursor == wantEarliest-1 replays all 1,024 retained events in strict ascending order.
	subFull := bus.Subscribe(strconv.FormatInt(wantEarliest-1, 10), "")
	defer subFull.Close("test_done")
	for wantSeq := wantEarliest; wantSeq <= totalEvents; wantSeq++ {
		frame, hasFrame := subFull.NextBacklog()
		if !hasFrame || frame.Delta == nil {
			t.Fatalf("missing replay delta at seq %d: (%+v, %v)", wantSeq, frame, hasFrame)
		}
		if frame.Delta.Seq != wantSeq || frame.Delta.EntityID != fmt.Sprintf("it_%d", wantSeq) {
			t.Fatalf("replayed frame = (seq=%d, id=%q), want (seq=%d, id=it_%d)", frame.Delta.Seq, frame.Delta.EntityID, wantSeq, wantSeq)
		}
	}
	if extra, hasExtra := subFull.NextBacklog(); hasExtra {
		t.Fatalf("unexpected extra backlog frame after full replay: %+v", extra)
	}

	// 3. Partial tail replay, caught-up cursor, and cursor_ahead.
	subTail := bus.Subscribe(strconv.FormatInt(totalEvents-5, 10), "")
	defer subTail.Close("test_done")
	for wantSeq := int64(totalEvents - 4); wantSeq <= totalEvents; wantSeq++ {
		frame, hasFrame := subTail.NextBacklog()
		if !hasFrame || frame.Delta == nil || frame.Delta.Seq != wantSeq {
			t.Fatalf("tail replay got (%+v, %v), want seq %d", frame, hasFrame, wantSeq)
		}
	}
	if _, hasExtra := subTail.NextBacklog(); hasExtra {
		t.Fatal("unexpected extra frame after tail replay")
	}

	subCaughtUp := bus.Subscribe(strconv.FormatInt(totalEvents, 10), "")
	defer subCaughtUp.Close("test_done")
	if _, hasFrame := subCaughtUp.NextBacklog(); hasFrame {
		t.Fatal("caught-up cursor must not produce backlog")
	}

	subAhead := bus.Subscribe(strconv.FormatInt(totalEvents+1, 10), "")
	defer subAhead.Close("test_done")
	aheadFrame, hasAhead := subAhead.NextBacklog()
	if !hasAhead || aheadFrame.Resync == nil || aheadFrame.Resync.Reason != "cursor_ahead" {
		t.Fatalf("expected cursor_ahead frame, got (%+v, %v)", aheadFrame, hasAhead)
	}
	if aheadFrame.Resync.OldestAvailableSeq == nil || *aheadFrame.Resync.OldestAvailableSeq != wantEarliest {
		t.Fatalf("unexpected cursor_ahead OldestAvailableSeq: %+v", aheadFrame.Resync)
	}

	// 4. Slow-consumer eviction on a wrapped ring reports accurate OldestAvailableSeq.
	busSlow := realtime.NewGlobalEventBus(4, 2, nil)
	defer busSlow.Close()
	for i := 1; i <= 10; i++ {
		busSlow.Publish("item", fmt.Sprintf("pre_%d", i), "updated", nil, nil, nil)
	}
	slowSub := busSlow.Subscribe("", "dev_wrap_slow")
	defer slowSub.Close("test_done")
	busSlow.Publish("item", "s1", "updated", nil, nil, nil) // seq 11
	busSlow.Publish("item", "s2", "updated", nil, nil, nil) // seq 12
	busSlow.Publish("item", "s3", "updated", nil, nil, nil) // seq 13 -> evicts slowSub, ring holds [10..13]

	var slowResync *realtime.ResyncRequiredEvent
	for {
		select {
		case frame := <-slowSub.Events():
			if frame.Resync != nil {
				slowResync = frame.Resync
			}
		default:
			goto checkedSlow
		}
	}
checkedSlow:
	if slowResync == nil || slowResync.Reason != "slow_consumer" || slowResync.LatestSeq != 13 || slowResync.OldestAvailableSeq == nil || *slowResync.OldestAvailableSeq != 10 {
		t.Fatalf("unexpected slow_consumer resync on wrapped ring: %+v", slowResync)
	}

	// 5. Boundary capacity maxReplay=1 wraps cleanly.
	busOne := realtime.NewGlobalEventBus(1, 4, nil)
	defer busOne.Close()
	for i := 1; i <= 5; i++ {
		busOne.Publish("item", fmt.Sprintf("one_%d", i), "updated", nil, nil, nil)
	}
	if e, ok := busOne.EarliestSeq(); !ok || e != 5 {
		t.Fatalf("maxReplay=1 EarliestSeq = (%d, %v), want (5, true)", e, ok)
	}
	subOne := busOne.Subscribe("4", "")
	defer subOne.Close("test_done")
	fOne, okOne := subOne.NextBacklog()
	if !okOne || fOne.Delta == nil || fOne.Delta.Seq != 5 {
		t.Fatalf("maxReplay=1 replay got (%+v, %v), want seq 5", fOne, okOne)
	}
}

// TestGlobalEventBusRingWrapAroundConcurrentRace stresses concurrent publishers
// wrapping the default 1,024-slot ring multiple times alongside concurrent
// replay subscribers, slow-consumer evictions, and device disconnects under -race.
func TestGlobalEventBusRingWrapAroundConcurrentRace(t *testing.T) {
	t.Parallel()

	bus := realtime.NewGlobalEventBus(0, 8, nil) // default 1,024-slot ring, tight queue to trigger evictions
	defer bus.Close()

	const (
		publishers    = 8
		eventsPerPub  = 400
		totalExpected = publishers * eventsPerPub // 3,200 (> 3 full wraps of 1,024)
	)

	stopReaders := make(chan struct{})
	var readerWG sync.WaitGroup
	for r := range 6 {
		readerWG.Add(1)
		go func(idx int) {
			defer readerWG.Done()
			devID := fmt.Sprintf("dev_ring_race_%d", idx)
			for i := 0; ; i++ {
				select {
				case <-stopReaders:
					return
				default:
				}
				earliest, hasEarliest := bus.EarliestSeq()
				latest := bus.LatestSeq()
				if hasEarliest && earliest > latest {
					t.Errorf("EarliestSeq %d exceeded later LatestSeq %d", earliest, latest)
					return
				}

				var cursor string
				switch i % 4 {
				case 0:
					cursor = strconv.FormatInt(max(0, latest-10), 10)
				case 1:
					cursor = "1" // frequently evicted after wrap-around
				case 2:
					cursor = strconv.FormatInt(latest+50, 10) // ahead
				default:
					cursor = ""
				}
				sub := bus.Subscribe(cursor, devID)
				var prevSeq int64
				for {
					frame, ok := sub.NextBacklog()
					if !ok {
						break
					}
					if frame.Delta != nil {
						if prevSeq > 0 && frame.Delta.Seq != prevSeq+1 {
							t.Errorf("non-contiguous replay sequence: prev=%d cur=%d", prevSeq, frame.Delta.Seq)
							sub.Close("err")
							return
						}
						prevSeq = frame.Delta.Seq
					}
				}
				if i%5 == 0 {
					bus.DisconnectDevice(devID)
				}
				sub.Close("loop_done")
				runtime.Gosched()
			}
		}(r)
	}

	var pubWG sync.WaitGroup
	pubWG.Add(publishers)
	for p := range publishers {
		go func(pid int) {
			defer pubWG.Done()
			for n := range eventsPerPub {
				bus.Publish("item", fmt.Sprintf("p%d_%d", pid, n), "updated", nil, map[string]int{"p": pid, "n": n}, nil)
			}
		}(p)
	}

	pubWG.Wait()
	close(stopReaders)
	readerWG.Wait()

	if got := bus.LatestSeq(); got != totalExpected {
		t.Fatalf("LatestSeq = %d, want %d", got, totalExpected)
	}
	wantEarliest := int64(totalExpected - 1024 + 1)
	if earliest, ok := bus.EarliestSeq(); !ok || earliest != wantEarliest {
		t.Fatalf("EarliestSeq = (%d, %v), want (%d, true)", earliest, ok, wantEarliest)
	}
}

type stubStreamVerifier struct{}

func (stubStreamVerifier) VerifyBearerToken(_ context.Context, rawToken, _ string) (*middleware.Principal, error) {
	switch rawToken {
	case "tok-dev-a":
		return &middleware.Principal{Kind: "device", DeviceID: "dev_A", Role: middleware.RoleUIClient, Scopes: []string{middleware.ScopeAPIWrite}}, nil
	case "tok-dev-b":
		return &middleware.Principal{Kind: "device", DeviceID: "dev_B", Role: middleware.RoleUIClient, Scopes: []string{middleware.ScopeAPIWrite}}, nil
	default:
		return nil, errors.New("unauthorized")
	}
}

func (stubStreamVerifier) VerifyStreamTicket(_ context.Context, _, _ string) (*middleware.Principal, error) {
	return nil, errors.New("unused")
}

// TestGlobalSSEStreamIDIsolatedByDevice verifies that activeStreams keys by
// (deviceID, streamID) so a second paired device sharing the same ?stream_id=
// cannot hijack or force-close another device's Global SSE stream via either
// duplicate connection or POST /v1/events/cancel.
func TestGlobalSSEStreamIDIsolatedByDevice(t *testing.T) {
	middleware.RegisterGoPoolPanicHandler(nil)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()

	hub := realtime.NewHub(50 * time.Millisecond)
	h := server.New(
		server.WithListener(ln),
		server.WithTransport(standard.NewTransporter),
		server.WithStreamBody(true),
		server.WithExitWaitTime(500*time.Millisecond),
	)
	verifier := stubStreamVerifier{}
	h.GET("/v1/events/stream", middleware.Auth(verifier), func(ctx context.Context, c *app.RequestContext) {
		p, _ := middleware.PrincipalFromContext(ctx)
		hub.ServeGlobalSSE(ctx, c, "", p.DeviceID, nil)
	})
	h.POST("/v1/events/cancel", middleware.Auth(verifier), hub.CancelHandler())
	h.OnShutdown = append(h.OnShutdown, func(_ context.Context) { hub.CancelAllStreams() })

	go func() { _ = h.Run() }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if c, dErr := net.DialTimeout("tcp", addr, 100*time.Millisecond); dErr == nil {
			_ = c.Close()
			break
		}
		runtime.Gosched()
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = h.Shutdown(ctx)
	}()

	openForToken := func(token, streamID string) (*http.Response, *bufio.Reader) {
		t.Helper()
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet,
			"http://"+addr+"/v1/events/stream?stream_id="+streamID, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("open SSE (%s): resp=%v err=%v", token, resp, dErr)
		}
		br := bufio.NewReader(resp.Body)
		line, rErr := br.ReadString('\n')
		if rErr != nil || !strings.Contains(line, "connected") {
			_ = resp.Body.Close()
			t.Fatalf("read initial connected comment (%s): %q err=%v", token, line, rErr)
		}
		return resp, br
	}

	respA, brA := openForToken("tok-dev-a", "shared-id")
	defer func() { _ = respA.Body.Close() }()

	// dev_B opens the same stream_id="shared-id": MUST NOT displace dev_A.
	respB, _ := openForToken("tok-dev-b", "shared-id")
	defer func() { _ = respB.Body.Close() }()

	if got := hub.ActiveStreamCount(); got != 2 {
		t.Fatalf("ActiveStreamCount = %d, want 2 (isolated per device)", got)
	}

	// dev_B cancels stream_id="shared-id": cancels ONLY dev_B, NOT dev_A.
	cancelB, _ := http.NewRequestWithContext(context.Background(), http.MethodPost,
		"http://"+addr+"/v1/events/cancel?stream_id=shared-id", nil)
	cancelB.Header.Set("Authorization", "Bearer tok-dev-b")
	cancelBResp, err := http.DefaultClient.Do(cancelB)
	if err != nil || cancelBResp.StatusCode != http.StatusOK {
		t.Fatalf("dev_B cancel own stream: resp=%v err=%v", cancelBResp, err)
	}
	_ = cancelBResp.Body.Close()

	waitCtx, waitCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer waitCancel()
	if err := hub.WaitDeviceStreamExited(waitCtx, "dev_B", "shared-id"); err != nil {
		t.Fatalf("WaitDeviceStreamExited(dev_B): %v", err)
	}

	// Second cancel by dev_B MUST return 404 and leave dev_A alive.
	cancelB2, _ := http.NewRequestWithContext(context.Background(), http.MethodPost,
		"http://"+addr+"/v1/events/cancel?stream_id=shared-id", nil)
	cancelB2.Header.Set("Authorization", "Bearer tok-dev-b")
	cancelB2Resp, err := http.DefaultClient.Do(cancelB2)
	if err != nil {
		t.Fatalf("dev_B second cancel: %v", err)
	}
	_ = cancelB2Resp.Body.Close()
	if cancelB2Resp.StatusCode != http.StatusNotFound {
		t.Fatalf("dev_B cross-device cancel status = %d, want 404", cancelB2Resp.StatusCode)
	}
	if got := hub.ActiveStreamCount(); got != 1 {
		t.Fatalf("ActiveStreamCount = %d, want 1 (dev_A still active)", got)
	}

	// Publish an event and prove dev_A still receives live frames.
	hub.Bus().Publish("settings", "global", "updated", nil, map[string]any{"theme": "light"}, nil)
	frame := readSSEFrame(t, brA)
	if frame.event != "entity.changed" || !strings.Contains(frame.data, `"entity":"settings"`) {
		t.Fatalf("dev_A did not receive live frame after dev_B cancel: %+v", frame)
	}

	// dev_A cancels its own stream cleanly.
	if err := hub.CancelDeviceStream("dev_A", "shared-id"); err != nil {
		t.Fatalf("CancelDeviceStream(dev_A): %v", err)
	}
	if err := hub.WaitDeviceStreamExited(waitCtx, "dev_A", "shared-id"); err != nil {
		t.Fatalf("WaitDeviceStreamExited(dev_A): %v", err)
	}
}
