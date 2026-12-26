package hostbridge

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/adaptor"
	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/hub"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	hostBridgeMaxFrameBytes int64 = 2 * 1024 * 1024
	wsCloseDrainTimeout           = 200 * time.Millisecond
	wsCloseDrainMaxFrames         = 8
	wsCloseDrainReadLimit   int64 = 64 * 1024
)

// WSBridgeHandler returns the Hertz WebSocket handler for GET /v1/hosts/bridge
// backed by adaptor.HertzHandler and gorilla/websocket.
func (h *Handler) WSBridgeHandler() app.HandlerFunc {
	upgrader := websocket.Upgrader{
		ReadBufferSize:  64 * 1024,
		WriteBufferSize: 64 * 1024,
		CheckOrigin:     func(*http.Request) bool { return true },
	}
	stdHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		h.serveUpgradedBridgeConn(r.Context(), r, conn)
	})
	return adaptor.HertzHandler(stdHandler)
}

func (h *Handler) serveUpgradedBridgeConn(ctx context.Context, r *http.Request, conn *websocket.Conn) {
	if h.bridge == nil {
		closeRawWS(conn, constants.WSCloseGoingAway, "HostBridge not configured")
		return
	}
	if h.isDraining() {
		closeRawWS(conn, constants.WSCloseGoingAway, "Server draining")
		return
	}

	principal, closeCode, closeReason := h.authenticateWS(ctx, r)
	if principal == nil {
		closeRawWS(conn, closeCode, closeReason)
		return
	}

	conn.SetReadLimit(hostBridgeMaxFrameBytes)
	connID := "hbws_" + strconv.FormatUint(h.wsConnSeq.Add(1), 10)
	adapter := newWSPeerAdapter(connID, principal, conn)
	_ = h.bridge.ServeConnection(context.WithoutCancel(ctx), adapter, adapter)
}

func (h *Handler) authenticateWS(ctx context.Context, r *http.Request) (*middleware.Principal, int, string) {
	if h.verifier == nil {
		return middleware.LocalAdminPrincipal(), constants.WSCloseNormal, ""
	}
	clientIP := extractHTTPClientIP(r)

	var (
		principal *middleware.Principal
		err       error
	)
	if token, ok := parseBearerAuth(r.Header.Get("Authorization")); ok {
		principal, err = h.verifier.VerifyBearerToken(ctx, token, clientIP)
	} else if ticket := strings.TrimSpace(r.URL.Query().Get("ticket")); ticket != "" {
		principal, err = h.verifier.VerifyStreamTicket(ctx, ticket, h.bridge.Config().Channel)
	} else {
		return nil, constants.WSCloseDeviceRevoked, "Missing authentication credentials"
	}

	if err != nil || principal == nil {
		if errors.Is(err, errno.AuthForbidden) {
			return nil, constants.WSCloseForbidden, "Forbidden"
		}
		return nil, constants.WSCloseDeviceRevoked, "Unauthorized"
	}
	if !principal.CanConnectHostBridge() {
		return nil, constants.WSCloseForbidden, "Caller role is not permitted on host bridge"
	}
	return principal, constants.WSCloseNormal, ""
}

func parseBearerAuth(raw string) (string, bool) {
	parts := strings.SplitN(strings.TrimSpace(raw), " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	tok := strings.TrimSpace(parts[1])
	return tok, tok != ""
}

func extractHTTPClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	if strings.TrimSpace(r.RemoteAddr) != "" {
		return strings.TrimSpace(r.RemoteAddr)
	}
	return "127.0.0.1"
}

// closeRawWS writes a WebSocket Close control frame and briefly drains inbound
// frames per RFC 6455 before closing the socket so in-flight client bytes do
// not trigger a TCP RST that discards the close frame on Windows.
func closeRawWS(conn *websocket.Conn, code int, reason string) {
	msg := websocket.FormatCloseMessage(code, reason)
	_ = conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
	conn.SetReadLimit(wsCloseDrainReadLimit)
	_ = conn.SetReadDeadline(time.Now().Add(wsCloseDrainTimeout))
	for range wsCloseDrainMaxFrames {
		if _, _, err := conn.ReadMessage(); err != nil {
			break
		}
	}
	_ = conn.Close()
}

// WSPeerAdapter bridges an upgraded gorilla/websocket connection to the
// HostBridge service PeerConn and FrameReader interfaces with serialized writes.
type WSPeerAdapter struct {
	id          string
	deviceID    string
	role        string
	boundHostID string
	conn        *websocket.Conn

	writeMu sync.Mutex
	closed  atomic.Bool
}

var (
	_ hub.PeerConn    = (*WSPeerAdapter)(nil)
	_ hub.FrameReader = (*WSPeerAdapter)(nil)
)

func newWSPeerAdapter(connID string, principal *middleware.Principal, conn *websocket.Conn) *WSPeerAdapter {
	return &WSPeerAdapter{
		id:          connID,
		deviceID:    principal.DeviceID,
		role:        string(principal.Role),
		boundHostID: principal.HostID,
		conn:        conn,
	}
}

// ID returns the server-assigned WebSocket connection identifier.
func (a *WSPeerAdapter) ID() string { return a.id }

// DeviceID returns the authenticated paired device identifier, if any.
func (a *WSPeerAdapter) DeviceID() string { return a.deviceID }

// Role returns the authenticated caller role string.
func (a *WSPeerAdapter) Role() string { return a.role }

// BoundHostID returns the host_id pinned to an execution_node token, if set.
func (a *WSPeerAdapter) BoundHostID() string { return a.boundHostID }

// IsClosed reports whether the underlying WebSocket connection has been closed.
func (a *WSPeerAdapter) IsClosed() bool { return a.closed.Load() }

// SendJSON serializes and writes a single JSON text frame to the peer.
func (a *WSPeerAdapter) SendJSON(ctx context.Context, payload any) error {
	if a.closed.Load() {
		return net.ErrClosed
	}
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	if deadline, ok := ctx.Deadline(); ok {
		_ = a.conn.SetWriteDeadline(deadline)
	} else {
		_ = a.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	}
	if err := a.conn.WriteJSON(payload); err != nil {
		a.closed.Store(true)
		return err
	}
	return nil
}

// ReadFrame blocks until the next WebSocket frame arrives from the peer.
func (a *WSPeerAdapter) ReadFrame() ([]byte, error) {
	_, payload, err := a.conn.ReadMessage()
	if err != nil {
		a.closed.Store(true)
		return nil, err
	}
	return payload, nil
}

// Close idempotently sends a WebSocket close control frame and closes the socket.
func (a *WSPeerAdapter) Close(code int, reason string) error {
	if !a.closed.CompareAndSwap(false, true) {
		return nil
	}
	a.writeMu.Lock()
	msg := websocket.FormatCloseMessage(code, reason)
	_ = a.conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
	a.writeMu.Unlock()
	return a.conn.Close()
}
