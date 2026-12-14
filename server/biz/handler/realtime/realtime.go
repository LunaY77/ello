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

// Hub tracks active WebSocket connections (for 4401 revocation kicks) and
// active SSE streams (for explicit /cancel and leak-free exit tracking).
type Hub struct {
	heartbeatInterval time.Duration

	mu          sync.Mutex
	wsConns     map[string]*websocket.Conn
	streamStops map[string]context.CancelFunc
	exited      map[string]chan struct{}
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
		streamStops:       make(map[string]context.CancelFunc),
		exited:            make(map[string]chan struct{}),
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
		doneCh := h.registerStream(streamID, cancel)

		writer := sse.NewWriter(c)

		// Publish initial ready frame synchronously before launching the
		// background heartbeat pump via gopool.CtxGo.
		if err := writer.WriteEvent("1", "ready", []byte(`{"status":"connected"}`)); err != nil {
			h.finishStream(streamID, cancel, doneCh)
			return
		}

		workerDone := make(chan struct{})
		gopool.CtxGo(streamCtx, func() {
			defer close(workerDone)
			defer h.finishStream(streamID, cancel, doneCh)
			h.runSSEHeartbeatLoop(streamCtx, writer)
		})
		<-workerDone
	}
}

func (h *Hub) runSSEHeartbeatLoop(ctx context.Context, writer *sse.Writer) {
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

func (h *Hub) registerStream(streamID string, cancel context.CancelFunc) chan struct{} {
	doneCh := make(chan struct{})
	h.mu.Lock()
	h.streamStops[streamID] = cancel
	h.exited[streamID] = doneCh
	h.mu.Unlock()
	return doneCh
}

func (h *Hub) finishStream(streamID string, cancel context.CancelFunc, doneCh chan struct{}) {
	cancel()
	h.mu.Lock()
	delete(h.streamStops, streamID)
	h.mu.Unlock()
	close(doneCh)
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
	cancel, ok := h.streamStops[streamID]
	h.mu.Unlock()
	if !ok {
		return errors.New("active stream not found")
	}
	cancel()
	return nil
}

// WaitStreamExited blocks until streamID has exited or ctx expires.
func (h *Hub) WaitStreamExited(ctx context.Context, streamID string) error {
	h.mu.Lock()
	doneCh, ok := h.exited[streamID]
	h.mu.Unlock()
	if !ok {
		return errors.New("stream was never registered")
	}
	select {
	case <-doneCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
