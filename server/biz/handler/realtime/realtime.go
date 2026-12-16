// Package realtime implements Hertz standard.NewTransporter WebSocket (via
// pkg/common/adaptor + gorilla/websocket) and SSE (via pkg/protocol/sse with
// 15s ": ping\n\n" heartbeat write-error disconnect detection, Last-Event-ID
// replay, resync_required, per-device 4401 revocation kicks, and /cancel).
package realtime

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/adaptor"
	"github.com/cloudwego/hertz/pkg/protocol/sse"
	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// SSECommentWriter is the minimal SSE writer interface required by the
// heartbeat loop; Hertz's *sse.Writer satisfies it directly.
type SSECommentWriter interface {
	WriteComment(comment string) error
}

// WSAuthenticator verifies an incoming WebSocket upgrade request and returns
// (deviceID, closeCode, reason). Returning closeCode != 1000 rejects the
// connection immediately with that WebSocket close code (e.g. 4401 or 4403).
type WSAuthenticator func(r *http.Request) (deviceID string, closeCode int, reason string)

type streamEntry struct {
	deviceID string
	cancel   context.CancelFunc
	done     chan struct{}
}

type wsEntry struct {
	connID   string
	deviceID string
	conn     *websocket.Conn
}

// Hub tracks active WebSocket connections (indexed by connID and deviceID for
// millisecond 4401 revocation kicks), active SSE streams (for explicit /cancel,
// duplicate takeover, and device revocation), and the GlobalEventBus.
type Hub struct {
	heartbeatInterval time.Duration
	bus               *GlobalEventBus
	streamSeq         atomic.Uint64
	wsSeq             atomic.Uint64

	mu        sync.Mutex
	wsClosing bool
	wsConns   map[string]*wsEntry
	wsByDev   map[string]map[string]*wsEntry
	streams   map[string]*streamEntry
}

// NewHub creates a realtime Hub with the given SSE heartbeat interval.
// Production defaults to 15s (constants.DefaultSSEHeartbeatInterval).
func NewHub(heartbeatInterval time.Duration) *Hub {
	if heartbeatInterval <= 0 {
		heartbeatInterval = constants.DefaultSSEHeartbeatInterval
	}
	return &Hub{
		heartbeatInterval: heartbeatInterval,
		bus:               NewGlobalEventBus(defaultMaxReplay, defaultSubscriberQueueSize, nil),
		wsConns:           make(map[string]*wsEntry),
		wsByDev:           make(map[string]map[string]*wsEntry),
		streams:           make(map[string]*streamEntry),
	}
}

// Bus returns the Hub's GlobalEventBus for publishing and replaying global deltas.
func (h *Hub) Bus() *GlobalEventBus {
	return h.bus
}

// newUpgrader configures gorilla/websocket for Hertz adaptor upgrades.
func newUpgrader() websocket.Upgrader {
	return websocket.Upgrader{
		ReadBufferSize:  64 * 1024,
		WriteBufferSize: 64 * 1024,
		CheckOrigin:     func(*http.Request) bool { return true },
	}
}

// EchoWSHandler returns a Hertz handler backed by adaptor.HertzHandler and
// gorilla/websocket that echoes text/binary frames (including >=64KB payloads),
// optionally binds connections to device_id, and supports server-side 4401 kicks.
func (h *Hub) EchoWSHandler() app.HandlerFunc {
	return h.DeviceWSHandler(nil)
}

// DeviceWSHandler upgrades WebSocket connections via adaptor.HertzHandler +
// gorilla/websocket, validates credentials via authFn (when non-nil), indexes
// each live connection under its device_id, and echoes frames until closed or
// kicked with 4401.
func (h *Hub) DeviceWSHandler(authFn WSAuthenticator) app.HandlerFunc {
	upgrader := newUpgrader()
	stdHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		connID, deviceID, ok := h.authenticateWSUpgrade(r, conn, authFn)
		if !ok {
			return
		}
		h.serveEchoWSConn(connID, deviceID, conn)
	})
	return adaptor.HertzHandler(stdHandler)
}

func (h *Hub) nextWSConnID() string {
	return "ws_" + strconv.FormatUint(h.wsSeq.Add(1), 10)
}

func (h *Hub) authenticateWSUpgrade(r *http.Request, conn *websocket.Conn, authFn WSAuthenticator) (string, string, bool) {
	if authFn == nil {
		connID := strings.TrimSpace(r.URL.Query().Get("conn_id"))
		if connID == "" {
			connID = h.nextWSConnID()
		}
		deviceID := strings.TrimSpace(r.URL.Query().Get("device_id"))
		return connID, deviceID, true
	}
	authDevID, closeCode, reason := authFn(r)
	if closeCode != 0 && closeCode != constants.WSCloseNormal {
		msg := websocket.FormatCloseMessage(closeCode, reason)
		_ = conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
		_ = conn.Close()
		return "", "", false
	}
	// Authenticated connections always receive a unique server-generated connID
	// and strictly ignore untrusted ?conn_id= and ?device_id= query parameters.
	return h.nextWSConnID(), authDevID, true
}

func (h *Hub) serveEchoWSConn(connID, deviceID string, conn *websocket.Conn) {
	entry := h.registerWS(connID, deviceID, conn)
	if entry == nil {
		return
	}
	defer h.unregisterWS(entry)

	for {
		msgType, payload, readErr := conn.ReadMessage()
		if readErr != nil {
			return
		}
		if writeErr := conn.WriteMessage(msgType, payload); writeErr != nil {
			return
		}
	}
}

func (h *Hub) registerWS(connID, deviceID string, conn *websocket.Conn) *wsEntry {
	h.mu.Lock()
	if h.wsClosing {
		h.mu.Unlock()
		msg := websocket.FormatCloseMessage(websocket.CloseGoingAway, "Server shutting down")
		_ = conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
		_ = conn.Close()
		return nil
	}
	defer h.mu.Unlock()
	// Never allow an incoming connection to overwrite a live connection slot.
	if connID == "" || h.wsConns[connID] != nil {
		connID = h.nextWSConnID()
	}
	entry := &wsEntry{
		connID:   connID,
		deviceID: deviceID,
		conn:     conn,
	}
	h.wsConns[connID] = entry
	if deviceID != "" {
		if h.wsByDev[deviceID] == nil {
			h.wsByDev[deviceID] = make(map[string]*wsEntry)
		}
		h.wsByDev[deviceID][connID] = entry
	}
	return entry
}

func (h *Hub) unregisterWS(entry *wsEntry) {
	h.mu.Lock()
	if h.wsConns[entry.connID] == entry {
		delete(h.wsConns, entry.connID)
	}
	if entry.deviceID != "" {
		if set := h.wsByDev[entry.deviceID]; set != nil {
			if set[entry.connID] == entry {
				delete(set, entry.connID)
			}
			if len(set) == 0 {
				delete(h.wsByDev, entry.deviceID)
			}
		}
	}
	h.mu.Unlock()
	_ = entry.conn.Close()
}

// KickWS closes the tracked WebSocket connection connID with closeCode (e.g.
// 4401 Device Revoked) and reason.
func (h *Hub) KickWS(connID string, closeCode int, reason string) error {
	h.mu.Lock()
	entry, ok := h.wsConns[connID]
	h.mu.Unlock()
	if !ok || entry == nil || entry.conn == nil {
		return errno.ResourceNotFound.WithMessage("websocket connection not found")
	}
	msg := websocket.FormatCloseMessage(closeCode, reason)
	_ = entry.conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
	return entry.conn.Close()
}

// KickDevice immediately sends closeCode (typically 4401) to every active
// WebSocket registered under deviceID, cancels all active SSE streams for
// deviceID, and returns the count of kicked WebSocket connections.
func (h *Hub) KickDevice(deviceID string, closeCode int, reason string) int {
	if deviceID == "" {
		return 0
	}
	h.mu.Lock()
	var targets []*wsEntry
	if set := h.wsByDev[deviceID]; set != nil {
		targets = make([]*wsEntry, 0, len(set))
		for _, entry := range set {
			targets = append(targets, entry)
			if h.wsConns[entry.connID] == entry {
				delete(h.wsConns, entry.connID)
			}
		}
		delete(h.wsByDev, deviceID)
	}
	var streamCancels []context.CancelFunc
	for _, st := range h.streams {
		if st.deviceID == deviceID {
			streamCancels = append(streamCancels, st.cancel)
		}
	}
	h.mu.Unlock()

	msg := websocket.FormatCloseMessage(closeCode, reason)
	for _, entry := range targets {
		_ = entry.conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
		_ = entry.conn.Close()
	}
	for _, cancel := range streamCancels {
		cancel()
	}
	h.bus.DisconnectDevice(deviceID)
	return len(targets)
}

// HasDeviceConnections reports whether deviceID holds any active WebSocket
// connection or Global SSE subscription.
func (h *Hub) HasDeviceConnections(deviceID string) bool {
	if deviceID == "" {
		return false
	}
	h.mu.Lock()
	wsCount := len(h.wsByDev[deviceID])
	h.mu.Unlock()
	if wsCount > 0 {
		return true
	}
	return h.bus.HasDeviceSubscribers(deviceID)
}

// ServeGlobalSSE streams GlobalEventBus delta events, resync_required frames,
// and 15s ": ping\n\n" heartbeats over Hertz pkg/protocol/sse.
func (h *Hub) ServeGlobalSSE(ctx context.Context, c *app.RequestContext, lastEventID string, deviceID string, onClose func()) {
	streamID := string(c.QueryArgs().Peek("stream_id"))
	if streamID == "" {
		streamID = "gsse_" + strconv.FormatUint(h.streamSeq.Add(1), 10)
	}

	c.Response.Header.Set("Content-Type", "text/event-stream; charset=utf-8")
	c.Response.Header.Set("Cache-Control", "no-cache")
	c.Response.Header.Set("X-Accel-Buffering", "no")
	c.Response.Header.Set("Connection", "keep-alive")
	c.SetStatusCode(http.StatusOK)

	streamCtx, cancel := context.WithCancel(ctx)
	entry := h.registerStream(streamID, deviceID, cancel)
	sub := h.bus.Subscribe(lastEventID, deviceID)
	writer := sse.NewWriter(c)

	workerDone := make(chan struct{})
	gopool.CtxGo(streamCtx, func() {
		defer close(workerDone)
		defer sub.Close("stream_closed")
		defer h.finishStream(streamID, entry)
		if onClose != nil {
			defer onClose()
		}
		h.RunGlobalSSELoop(streamCtx, writer, sub)
	})
	<-workerDone
	c.SetConnectionClose()
}

// RunGlobalSSELoop drains backlog frames, delivers live bus events, and emits
// periodic ": ping\n\n" comments at the Hub's heartbeat interval until ctx or
// sub closes or writer returns an error.
func (h *Hub) RunGlobalSSELoop(ctx context.Context, writer SSEEventWriter, sub *GlobalSubscription) {
	if !drainSubscriptionBacklog(writer, sub) {
		return
	}

	ticker := time.NewTicker(h.heartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-sub.Done():
			h.drainRemainingFrames(writer, sub)
			return
		case frame := <-sub.Events():
			if !deliverLiveFrame(writer, sub, frame) {
				return
			}
		case <-ticker.C:
			if err := writer.WriteComment("ping"); err != nil {
				return
			}
		}
	}
}

func drainSubscriptionBacklog(writer SSEEventWriter, sub *GlobalSubscription) bool {
	for {
		frame, ok := sub.NextBacklog()
		if !ok {
			return true
		}
		if err := writeGlobalStreamFrame(writer, frame); err != nil {
			return false
		}
	}
}

func deliverLiveFrame(writer SSEEventWriter, sub *GlobalSubscription, frame GlobalStreamFrame) bool {
	if frame.Delta != nil {
		if frame.Delta.Seq <= sub.lastSeq {
			return true
		}
		sub.lastSeq = frame.Delta.Seq
	}
	return writeGlobalStreamFrame(writer, frame) == nil
}

func (h *Hub) drainRemainingFrames(writer SSEEventWriter, sub *GlobalSubscription) {
	for {
		select {
		case frame := <-sub.Events():
			if frame.Resync != nil {
				_ = writeGlobalStreamFrame(writer, frame)
				return
			}
		default:
			return
		}
	}
}

// SSEStreamHandler serves a Hertz native pkg/protocol/sse stream that emits an
// initial ready frame, sends periodic ": ping\n\n" heartbeats for cross-platform
// (especially Windows) write-error disconnect detection, and cancels cleanly
// when CancelStream is invoked via POST /cancel.
func (h *Hub) SSEStreamHandler() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		streamID := string(c.QueryArgs().Peek("stream_id"))
		if streamID == "" {
			streamID = "default"
		}
		deviceID := string(c.QueryArgs().Peek("device_id"))

		c.Response.Header.Set("Content-Type", "text/event-stream; charset=utf-8")
		c.Response.Header.Set("Cache-Control", "no-cache")
		c.Response.Header.Set("Connection", "keep-alive")
		c.SetStatusCode(http.StatusOK)

		streamCtx, cancel := context.WithCancel(ctx)
		entry := h.registerStream(streamID, deviceID, cancel)

		writer := sse.NewWriter(c)

		// Publish initial ready frame synchronously before launching the
		// background heartbeat pump via gopool.CtxGo.
		if err := writer.WriteEvent("1", "ready", []byte(`{"status":"connected"}`)); err != nil {
			h.finishStream(streamID, entry)
			return
		}

		workerDone := make(chan struct{})
		gopool.CtxGo(streamCtx, func() {
			defer close(workerDone)
			defer h.finishStream(streamID, entry)
			h.RunSSEHeartbeatLoop(streamCtx, writer)
		})
		<-workerDone
		c.SetConnectionClose()
	}
}

// RunSSEHeartbeatLoop emits periodic ": ping" comments at the Hub's configured
// heartbeat interval until ctx is cancelled or writer returns an error.
func (h *Hub) RunSSEHeartbeatLoop(ctx context.Context, writer SSECommentWriter) {
	ticker := time.NewTicker(h.heartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := writer.WriteComment("ping"); err != nil {
				return
			}
		}
	}
}

func (h *Hub) registerStream(streamID, deviceID string, cancel context.CancelFunc) *streamEntry {
	entry := &streamEntry{
		deviceID: deviceID,
		cancel:   cancel,
		done:     make(chan struct{}),
	}
	h.mu.Lock()
	prev := h.streams[streamID]
	h.streams[streamID] = entry
	h.mu.Unlock()
	if prev != nil {
		prev.cancel()
	}
	return entry
}

func (h *Hub) finishStream(streamID string, entry *streamEntry) {
	entry.cancel()
	h.mu.Lock()
	if h.streams[streamID] == entry {
		delete(h.streams, streamID)
	}
	h.mu.Unlock()
	close(entry.done)
}

// CancelHandler exposes an explicit POST /cancel endpoint so clients (or
// Windows reconnect flows) can immediately cancel an in-flight stream context.
func (h *Hub) CancelHandler() app.HandlerFunc {
	return func(_ context.Context, c *app.RequestContext) {
		streamID := string(c.QueryArgs().Peek("stream_id"))
		if streamID == "" {
			streamID = "default"
		}
		if err := h.CancelStream(streamID); err != nil {
			c.JSON(http.StatusNotFound, errno.ResourceNotFound.WithMessage(err.Error()).ToEnvelope())
			return
		}
		c.JSON(http.StatusOK, cancelStreamResponse{Cancelled: true, StreamID: streamID})
	}
}

// CancelStream cancels the context of an active SSE stream by streamID.
func (h *Hub) CancelStream(streamID string) error {
	h.mu.Lock()
	entry, ok := h.streams[streamID]
	h.mu.Unlock()
	if !ok || entry == nil {
		return errors.New("active stream not found")
	}
	entry.cancel()
	return nil
}

// CancelAllStreams cancels every currently tracked active SSE stream so
// graceful server shutdown completes without waiting on open streams.
func (h *Hub) CancelAllStreams() {
	h.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(h.streams))
	for _, entry := range h.streams {
		cancels = append(cancels, entry.cancel)
	}
	h.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	h.bus.Close()
}

// ActiveStreamCount returns the number of currently tracked active SSE streams.
func (h *Hub) ActiveStreamCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.streams)
}

// WaitStreamExited blocks until the currently active stream for streamID exits
// or ctx expires. If no stream with streamID is active, it returns nil.
func (h *Hub) WaitStreamExited(ctx context.Context, streamID string) error {
	h.mu.Lock()
	entry, ok := h.streams[streamID]
	h.mu.Unlock()
	if !ok || entry == nil {
		return nil
	}
	select {
	case <-entry.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
