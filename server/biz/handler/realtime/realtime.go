// Package realtime implements Hertz standard.NewTransporter WebSocket (via
// pkg/common/adaptor + gorilla/websocket) and SSE (via pkg/protocol/sse with
// heartbeat write-error disconnect detection and explicit /cancel) handlers.
package realtime

import (
	"context"
	"errors"
	"net/http"
	"sync"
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

type streamEntry struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// Hub tracks active WebSocket connections (for 4401 revocation kicks) and
// active SSE streams (for explicit /cancel, duplicate takeover, and leak-free
// lifecycle tracking).
type Hub struct {
	heartbeatInterval time.Duration

	mu      sync.Mutex
	wsConns map[string]*websocket.Conn
	streams map[string]*streamEntry
}

// NewHub creates a realtime Hub with the given SSE heartbeat interval.
// Production defaults to 15s (constants.DefaultSSEHeartbeatInterval).
func NewHub(heartbeatInterval time.Duration) *Hub {
	if heartbeatInterval <= 0 {
		heartbeatInterval = constants.DefaultSSEHeartbeatInterval
	}
	return &Hub{
		heartbeatInterval: heartbeatInterval,
		wsConns:           make(map[string]*websocket.Conn),
		streams:           make(map[string]*streamEntry),
	}
}

// Upgrader configures gorilla/websocket for Hertz adaptor upgrades.
func newUpgrader() websocket.Upgrader {
	return websocket.Upgrader{
		ReadBufferSize:  64 * 1024,
		WriteBufferSize: 64 * 1024,
		CheckOrigin:     func(*http.Request) bool { return true },
	}
}

// EchoWSHandler returns a Hertz handler backed by adaptor.HertzHandler and
// gorilla/websocket that echoes text/binary frames (including >=64KB payloads)
// and supports server-side 4401 device revocation kicks.
func (h *Hub) EchoWSHandler() app.HandlerFunc {
	upgrader := newUpgrader()
	stdHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connID := r.URL.Query().Get("conn_id")
		if connID == "" {
			connID = "default"
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		h.registerWS(connID, conn)
		defer h.unregisterWS(connID, conn)

		for {
			msgType, payload, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if err := conn.WriteMessage(msgType, payload); err != nil {
				return
			}
		}
	})
	return adaptor.HertzHandler(stdHandler)
}

func (h *Hub) registerWS(connID string, conn *websocket.Conn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.wsConns[connID] = conn
}

func (h *Hub) unregisterWS(connID string, conn *websocket.Conn) {
	h.mu.Lock()
	if h.wsConns[connID] == conn {
		delete(h.wsConns, connID)
	}
	h.mu.Unlock()
	_ = conn.Close()
}

// KickWS closes the tracked WebSocket connection connID with closeCode (e.g.
// 4401 Device Revoked) and reason.
func (h *Hub) KickWS(connID string, closeCode int, reason string) error {
	h.mu.Lock()
	conn, ok := h.wsConns[connID]
	h.mu.Unlock()
	if !ok || conn == nil {
		return errno.ResourceNotFound.WithMessage("websocket connection not found")
	}
	msg := websocket.FormatCloseMessage(closeCode, reason)
	_ = conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
	return conn.Close()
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

		c.Response.Header.Set("Content-Type", "text/event-stream; charset=utf-8")
		c.Response.Header.Set("Cache-Control", "no-cache")
		c.Response.Header.Set("Connection", "keep-alive")
		c.SetStatusCode(http.StatusOK)

		streamCtx, cancel := context.WithCancel(ctx)
		entry := h.registerStream(streamID, cancel)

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

func (h *Hub) registerStream(streamID string, cancel context.CancelFunc) *streamEntry {
	entry := &streamEntry{
		cancel: cancel,
		done:   make(chan struct{}),
	}
	h.mu.Lock()
	prev := h.streams[streamID]
	h.streams[streamID] = entry
	h.mu.Unlock()
	// Cancel any superseded stream with the same streamID so it cannot leak
	// as an orphan goroutine or block graceful shutdown.
	if prev != nil {
		prev.cancel()
	}
	return entry
}

func (h *Hub) finishStream(streamID string, entry *streamEntry) {
	entry.cancel()
	h.mu.Lock()
	// Delete only if entry is still the active instance for streamID so an
	// exiting superseded stream never evicts its replacement.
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
		c.JSON(http.StatusOK, map[string]any{"cancelled": true, "stream_id": streamID})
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
