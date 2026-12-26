// Package realtime implements Hertz standard.NewTransporter WebSocket (via
// pkg/common/adaptor + gorilla/websocket) and SSE (via pkg/protocol/sse with
// 15s ": ping\n\n" heartbeat write-error disconnect detection, Last-Event-ID
// replay, resync_required, per-device 4401 revocation kicks, and /cancel).
package realtime

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/adaptor"
	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// WSAuthenticator verifies an incoming WebSocket upgrade request and returns
// (deviceID, closeCode, reason). Returning closeCode != 1000 rejects the
// connection immediately with that WebSocket close code (e.g. 4401 or 4403).
type WSAuthenticator func(r *http.Request) (deviceID string, closeCode int, reason string)

type streamKey struct {
	deviceID string
	streamID string
}

type streamEntry struct {
	key      streamKey
	deviceID string
	cancel   context.CancelFunc
	done     chan struct{}
}

type wsEntry struct {
	connID   string
	deviceID string
	writeMu  sync.Mutex
	conn     *websocket.Conn
}

func (e *wsEntry) writeMessage(msgType int, payload []byte) error {
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	return e.conn.WriteMessage(msgType, payload)
}

func (e *wsEntry) writeClose(closeCode int, reason string) error {
	if e == nil || e.conn == nil {
		return nil
	}
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	msg := websocket.FormatCloseMessage(closeCode, reason)
	_ = e.conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
	return e.conn.Close()
}

// Hub tracks active WebSocket connections (indexed by connID and deviceID for
// millisecond 4401 revocation kicks), active SSE streams (indexed by
// (deviceID, streamID) for explicit /cancel, same-device takeover, cross-device
// hijack prevention, and device revocation), and the GlobalEventBus.
type Hub struct {
	heartbeatInterval time.Duration
	bus               *GlobalEventBus
	streamSeq         atomic.Uint64
	wsSeq             atomic.Uint64

	mu        sync.Mutex
	wsClosing bool
	wsConns   map[string]*wsEntry
	wsByDev   map[string]map[string]*wsEntry
	streams   map[streamKey]*streamEntry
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
		streams:           make(map[streamKey]*streamEntry),
	}
}

// Bus returns the Hub's GlobalEventBus for publishing and replaying global deltas.
func (h *Hub) Bus() *GlobalEventBus {
	return h.bus
}

// ActiveGUISubscriberCount returns the number of live Global SSE subscribers
// explicitly registered with client=gui.
func (h *Hub) ActiveGUISubscriberCount() int {
	if h == nil || h.bus == nil {
		return 0
	}
	return h.bus.ActiveGUISubscriberCount()
}

// newUpgrader configures gorilla/websocket for Hertz adaptor upgrades.
func newUpgrader() websocket.Upgrader {
	return websocket.Upgrader{
		ReadBufferSize:  64 * 1024,
		WriteBufferSize: 64 * 1024,
		CheckOrigin:     func(*http.Request) bool { return true },
	}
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
		if writeErr := entry.writeMessage(msgType, payload); writeErr != nil {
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
		return errno.NotFound.WithMessage("websocket connection not found")
	}
	return entry.writeClose(closeCode, reason)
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

	for _, entry := range targets {
		_ = entry.writeClose(closeCode, reason)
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
