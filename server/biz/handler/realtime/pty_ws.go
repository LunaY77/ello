package realtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/adaptor"
	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/pty"
)

// WSCloseTerminalNotFound is the custom WebSocket close code when the target
// terminal ID does not exist (aligned with legacy terminals_ws.py).
const WSCloseTerminalNotFound = 4404

const (
	defaultPTYWSPingInterval        = 30 * time.Second
	defaultPTYWSPongTimeout         = 10 * time.Second
	defaultPTYWSWriteTimeout        = 10 * time.Second
	defaultPTYWSProcessPollInterval = 250 * time.Millisecond
	defaultPTYWSReplayChunkBytes    = 16 * 1024
	defaultPTYWSMaxInboundBytes     = 256 * 1024
)

// PTYSessionHandle is the narrow runtime interface required by PTYWSGateway
// to stream, resize, signal, and inspect a live PTY terminal without importing
// DAL packages into biz/handler.
type PTYSessionHandle interface {
	ID() string
	WorktreeID() string
	Size() (cols, rows int)
	Status() string
	ExitCode() (int, bool)
	Write(p []byte) (int, error)
	Resize(cols, rows int) error
	SendSignal(sig pty.SignalName) error
	Subscribe() *pty.Subscription
	ForegroundProcessState(ctx context.Context) (active bool, label string)
	AttachClient() func()
}

// PTYSessionLookup resolves a terminal ID to its live PTYSessionHandle.
type PTYSessionLookup func(terminalID string) (PTYSessionHandle, error)

// PTYWSAuthResult carries the verified principal identity and optional close
// rejection code produced during WebSocket handshake authentication (RT-WS-001).
type PTYWSAuthResult struct {
	DeviceID  string
	Role      string
	CloseCode int
	Reason    string
}

// PTYWSAuthenticator validates Bearer tokens or one-time stream tickets for
// WS /v1/terminals/{tid}/ws. Returning Role=="execution_node" is unconditionally
// rejected with 4403; non-zero CloseCode != 1000 rejects with that close code.
type PTYWSAuthenticator func(r *http.Request) PTYWSAuthResult

// PTYWSGatewayConfig configures the interactive PTY WebSocket gateway.
type PTYWSGatewayConfig struct {
	Hub                 *Hub
	LookupSession       PTYSessionLookup
	Authenticator       PTYWSAuthenticator
	PingInterval        time.Duration
	PongTimeout         time.Duration
	WriteTimeout        time.Duration
	ProcessPollInterval time.Duration
	ReplayChunkBytes    int
	MaxInboundBytes     int64
}

type ptyWSConn struct {
	connID   string
	deviceID string
	conn     *websocket.Conn
	hubEntry *wsEntry

	writeMu   sync.Mutex
	closeOnce sync.Once
	closed    atomic.Bool
	cancel    context.CancelFunc
}

func (c *ptyWSConn) sendBinary(data []byte, timeout time.Duration) error {
	if c.closed.Load() {
		return websocket.ErrCloseSent
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() {
		return websocket.ErrCloseSent
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(timeout))
	return c.conn.WriteMessage(websocket.BinaryMessage, data)
}

func (c *ptyWSConn) sendJSON(v any, timeout time.Duration) error {
	if c.closed.Load() {
		return websocket.ErrCloseSent
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() {
		return websocket.ErrCloseSent
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(timeout))
	return c.conn.WriteJSON(v)
}

func (c *ptyWSConn) sendPing(timeout time.Duration) error {
	if c.closed.Load() {
		return websocket.ErrCloseSent
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() {
		return websocket.ErrCloseSent
	}
	return c.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(timeout))
}

func (c *ptyWSConn) closeWithCode(code int, reason string) {
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		if c.cancel != nil {
			c.cancel()
		}
		c.writeMu.Lock()
		msg := websocket.FormatCloseMessage(code, reason)
		_ = c.conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
		_ = c.conn.Close()
		c.writeMu.Unlock()
	})
}

// PTYWSGateway serves interactive bidirectional PTY WebSocket streams over
// Hertz adaptor.HertzHandler + gorilla/websocket (RT-WS-001..009) with strict
// role isolation (4403), per-device 4401 revocation kicks, heartbeat Pong
// timeout cleanup, and zero-leak 1001 Going Away graceful shutdown.
type PTYWSGateway struct {
	hub                 *Hub
	lookup              PTYSessionLookup
	authFn              PTYWSAuthenticator
	pingInterval        time.Duration
	pongTimeout         time.Duration
	writeTimeout        time.Duration
	processPollInterval time.Duration
	replayChunkBytes    int
	maxInboundBytes     int64
	connSeq             atomic.Uint64

	mu       sync.Mutex
	draining bool
	conns    map[string]*ptyWSConn
	byDevice map[string]map[string]*ptyWSConn
	wg       sync.WaitGroup
}

// NewPTYWSGateway constructs a PTYWSGateway with safe production defaults.
func NewPTYWSGateway(cfg PTYWSGatewayConfig) *PTYWSGateway {
	if cfg.PingInterval <= 0 {
		cfg.PingInterval = defaultPTYWSPingInterval
	}
	if cfg.PongTimeout <= 0 {
		cfg.PongTimeout = defaultPTYWSPongTimeout
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = defaultPTYWSWriteTimeout
	}
	if cfg.ProcessPollInterval <= 0 {
		cfg.ProcessPollInterval = defaultPTYWSProcessPollInterval
	}
	if cfg.ReplayChunkBytes <= 0 {
		cfg.ReplayChunkBytes = defaultPTYWSReplayChunkBytes
	}
	if cfg.MaxInboundBytes <= 0 {
		cfg.MaxInboundBytes = defaultPTYWSMaxInboundBytes
	}
	return &PTYWSGateway{
		hub:                 cfg.Hub,
		lookup:              cfg.LookupSession,
		authFn:              cfg.Authenticator,
		pingInterval:        cfg.PingInterval,
		pongTimeout:         cfg.PongTimeout,
		writeTimeout:        cfg.WriteTimeout,
		processPollInterval: cfg.ProcessPollInterval,
		replayChunkBytes:    cfg.ReplayChunkBytes,
		maxInboundBytes:     cfg.MaxInboundBytes,
		conns:               make(map[string]*ptyWSConn),
		byDevice:            make(map[string]map[string]*ptyWSConn),
	}
}

// HertzHandler returns a Hertz app.HandlerFunc for WS /v1/terminals/:tid/ws
// using pkg/common/adaptor.HertzHandler and gorilla/websocket.
func (g *PTYWSGateway) HertzHandler() app.HandlerFunc {
	return g.Handler(extractTerminalIDFromPath)
}

// Handler returns a Hertz app.HandlerFunc using a custom terminal-ID extractor.
func (g *PTYWSGateway) Handler(extractTID func(r *http.Request) string) app.HandlerFunc {
	if extractTID == nil {
		extractTID = extractTerminalIDFromPath
	}
	upgrader := newUpgrader()
	stdHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		g.handleUpgradedConn(r.Context(), r, conn, extractTID(r))
	})
	return adaptor.HertzHandler(stdHandler)
}

// ActiveConnections returns the number of currently active PTY WS connections.
func (g *PTYWSGateway) ActiveConnections() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.conns)
}

// HasDeviceConnections reports whether deviceID has any live PTY WS connection.
func (g *PTYWSGateway) HasDeviceConnections(deviceID string) bool {
	if deviceID == "" {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.byDevice[deviceID]) > 0
}

// KickDevice immediately closes every active PTY WebSocket connection indexed
// under deviceID with closeCode (typically 4401 Device Revoked) without ever
// holding g.mu across Close() calls, and returns the number of kicked sockets.
func (g *PTYWSGateway) KickDevice(deviceID string, closeCode int, reason string) int {
	if deviceID == "" {
		return 0
	}
	g.mu.Lock()
	var targets []*ptyWSConn
	if set := g.byDevice[deviceID]; set != nil {
		targets = make([]*ptyWSConn, 0, len(set))
		for _, pc := range set {
			targets = append(targets, pc)
			delete(g.conns, pc.connID)
		}
		delete(g.byDevice, deviceID)
	}
	g.mu.Unlock()

	for _, pc := range targets {
		pc.closeWithCode(closeCode, reason)
	}
	return len(targets)
}

// Shutdown marks the gateway draining, sends 1001 Going Away to all live
// terminal WebSocket connections (outside g.mu), and waits for every read/write
// goroutine to exit or ctx to expire.
func (g *PTYWSGateway) Shutdown(ctx context.Context) error {
	g.mu.Lock()
	g.draining = true
	targets := make([]*ptyWSConn, 0, len(g.conns))
	for id, pc := range g.conns {
		targets = append(targets, pc)
		delete(g.conns, id)
	}
	clear(g.byDevice)
	g.mu.Unlock()

	for _, pc := range targets {
		pc.closeWithCode(constants.WSCloseGoingAway, "Server draining")
	}

	done := make(chan struct{})
	gopool.CtxGo(context.WithoutCancel(ctx), func() {
		g.wg.Wait()
		close(done)
	})
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *PTYWSGateway) handleUpgradedConn(reqCtx context.Context, r *http.Request, conn *websocket.Conn, terminalID string) {
	if g.isDraining() {
		closeRawWS(conn, constants.WSCloseGoingAway, "Server draining")
		return
	}
	deviceID, ok := g.authenticateHandshake(r, conn)
	if !ok {
		return
	}
	if g.lookup == nil || strings.TrimSpace(terminalID) == "" {
		closeRawWS(conn, WSCloseTerminalNotFound, "Terminal not found")
		return
	}
	sess, err := g.lookup(terminalID)
	if err != nil || sess == nil {
		closeRawWS(conn, WSCloseTerminalNotFound, "Terminal not found")
		return
	}

	connCtx, cancel := context.WithCancel(context.WithoutCancel(reqCtx))
	pc, registered := g.registerConn(deviceID, conn, cancel)
	if !registered {
		cancel()
		closeRawWS(conn, constants.WSCloseGoingAway, "Server draining")
		return
	}
	defer g.unregisterConn(pc)
	defer cancel()

	g.streamTerminalSession(connCtx, pc, sess)
}

func (g *PTYWSGateway) authenticateHandshake(r *http.Request, conn *websocket.Conn) (string, bool) {
	if g.authFn == nil {
		return strings.TrimSpace(r.URL.Query().Get("device_id")), true
	}
	res := g.authFn(r)
	if res.CloseCode != 0 && res.CloseCode != constants.WSCloseNormal {
		closeRawWS(conn, res.CloseCode, res.Reason)
		return "", false
	}
	if strings.EqualFold(strings.TrimSpace(res.Role), "execution_node") {
		closeRawWS(conn, constants.WSCloseForbidden, "Execution node role cannot attach to interactive terminals")
		return "", false
	}
	// Authenticated connections strictly ignore ?device_id= and ?conn_id=.
	return res.DeviceID, true
}

func (g *PTYWSGateway) isDraining() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.draining
}

func (g *PTYWSGateway) registerConn(deviceID string, conn *websocket.Conn, cancel context.CancelFunc) (*ptyWSConn, bool) {
	connID := "ptyws_" + strconv.FormatUint(g.connSeq.Add(1), 10)
	pc := &ptyWSConn{
		connID:   connID,
		deviceID: deviceID,
		conn:     conn,
		cancel:   cancel,
	}

	g.mu.Lock()
	if g.draining {
		g.mu.Unlock()
		return nil, false
	}
	g.conns[connID] = pc
	if deviceID != "" {
		if g.byDevice[deviceID] == nil {
			g.byDevice[deviceID] = make(map[string]*ptyWSConn)
		}
		g.byDevice[deviceID][connID] = pc
	}
	g.wg.Add(1)
	g.mu.Unlock()

	if g.hub != nil {
		pc.hubEntry = g.hub.registerWS(connID, deviceID, conn)
	}
	return pc, true
}

func (g *PTYWSGateway) unregisterConn(pc *ptyWSConn) {
	g.mu.Lock()
	if g.conns[pc.connID] == pc {
		delete(g.conns, pc.connID)
	}
	if pc.deviceID != "" {
		if set := g.byDevice[pc.deviceID]; set != nil {
			if set[pc.connID] == pc {
				delete(set, pc.connID)
			}
			if len(set) == 0 {
				delete(g.byDevice, pc.deviceID)
			}
		}
	}
	g.mu.Unlock()

	if g.hub != nil && pc.hubEntry != nil {
		g.hub.unregisterWS(pc.hubEntry)
	}
	pc.closeWithCode(constants.WSCloseNormal, "")
	g.wg.Done()
}

func (g *PTYWSGateway) streamTerminalSession(ctx context.Context, pc *ptyWSConn, sess PTYSessionHandle) {
	detach := sess.AttachClient()
	if detach != nil {
		defer detach()
	}

	sub := sess.Subscribe()
	defer sub.Cancel()

	if err := g.sendReplayAndMeta(pc, sess, sub.Replay); err != nil {
		return
	}
	if code, exited := sess.ExitCode(); exited {
		_ = pc.sendJSON(map[string]any{"type": "exit", "code": code}, g.writeTimeout)
		return
	}

	initActive, initLabel := sess.ForegroundProcessState(ctx)
	if err := pc.sendJSON(buildProcessFrame(initActive, initLabel), g.writeTimeout); err != nil {
		return
	}

	g.runDuplexLoops(ctx, pc, sess, sub, initActive, initLabel)
}

func (g *PTYWSGateway) sendReplayAndMeta(pc *ptyWSConn, sess PTYSessionHandle, replay []byte) error {
	for offset := 0; offset < len(replay); offset += g.replayChunkBytes {
		end := min(offset+g.replayChunkBytes, len(replay))
		if err := pc.sendBinary(replay[offset:end], g.writeTimeout); err != nil {
			return err
		}
	}
	cols, rows := sess.Size()
	return pc.sendJSON(map[string]any{
		"type":        "replay_done",
		"terminal_id": sess.ID(),
		"cols":        cols,
		"rows":        rows,
		"status":      sess.Status(),
	}, g.writeTimeout)
}

func (g *PTYWSGateway) runDuplexLoops(
	parentCtx context.Context,
	pc *ptyWSConn,
	sess PTYSessionHandle,
	sub *pty.Subscription,
	initActive bool,
	initLabel string,
) {
	loopCtx, loopCancel := context.WithCancel(parentCtx)
	defer loopCancel()

	pc.conn.SetReadLimit(g.maxInboundBytes)
	_ = pc.conn.SetReadDeadline(time.Now().Add(g.pingInterval + g.pongTimeout))
	pc.conn.SetPongHandler(func(string) error {
		return pc.conn.SetReadDeadline(time.Now().Add(g.pingInterval + g.pongTimeout))
	})

	var loopWG sync.WaitGroup
	loopWG.Add(4)

	gopool.CtxGo(loopCtx, func() {
		defer loopWG.Done()
		defer loopCancel()
		g.pumpPTYToWS(loopCtx, pc, sub)
	})
	gopool.CtxGo(loopCtx, func() {
		defer loopWG.Done()
		defer loopCancel()
		g.pumpWSToPTY(loopCtx, pc, sess)
	})
	gopool.CtxGo(loopCtx, func() {
		defer loopWG.Done()
		g.pumpHeartbeatPings(loopCtx, pc)
	})
	gopool.CtxGo(loopCtx, func() {
		defer loopWG.Done()
		g.pumpProcessState(loopCtx, pc, sess, initActive, initLabel)
	})

	<-loopCtx.Done()
	// Unblock ReadMessage immediately if another loop terminated first.
	_ = pc.conn.SetReadDeadline(time.Now())
	pc.closeWithCode(constants.WSCloseNormal, "")
	loopWG.Wait()
}

func (g *PTYWSGateway) pumpPTYToWS(ctx context.Context, pc *ptyWSConn, sub *pty.Subscription) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-sub.Events:
			if !ok {
				return
			}
			if ev.Exited {
				_ = pc.sendJSON(map[string]any{"type": "exit", "code": ev.ExitCode}, g.writeTimeout)
				return
			}
			if len(ev.Output) > 0 {
				if err := pc.sendBinary(ev.Output, g.writeTimeout); err != nil {
					return
				}
			}
		}
	}
}

func (g *PTYWSGateway) pumpWSToPTY(ctx context.Context, pc *ptyWSConn, sess PTYSessionHandle) {
	for {
		if ctx.Err() != nil {
			return
		}
		msgType, payload, err := pc.conn.ReadMessage()
		if err != nil {
			return
		}
		_ = pc.conn.SetReadDeadline(time.Now().Add(g.pingInterval + g.pongTimeout))
		if msgType == websocket.BinaryMessage {
			_, _ = sess.Write(payload)
			continue
		}
		if msgType == websocket.TextMessage {
			g.handleInboundText(pc, sess, string(payload))
		}
	}
}

func (g *PTYWSGateway) handleInboundText(pc *ptyWSConn, sess PTYSessionHandle, rawText string) {
	if strings.HasPrefix(rawText, "{") {
		var obj map[string]any
		if err := json.Unmarshal([]byte(rawText), &obj); err == nil {
			if _, hasType := obj["type"]; hasType {
				g.handleJSONControlFrame(pc, sess, obj)
				return
			}
		}
	}
	_, _ = sess.Write([]byte(rawText))
}

func (g *PTYWSGateway) handleJSONControlFrame(pc *ptyWSConn, sess PTYSessionHandle, obj map[string]any) {
	msgType, _ := obj["type"].(string)
	switch msgType {
	case "ping":
		_ = pc.sendJSON(map[string]any{"type": "pong"}, g.writeTimeout)
	case "pong":
		return
	case "input":
		data, ok := obj["data"].(string)
		if !ok {
			g.sendErrorFrame(pc, "INVALID_INPUT", "input frame requires string 'data'.")
			return
		}
		_, _ = sess.Write([]byte(data))
	case "resize":
		cols, okC := parsePositiveIntField(obj["cols"])
		rows, okR := parsePositiveIntField(obj["rows"])
		if !okC || !okR {
			g.sendErrorFrame(pc, "INVALID_RESIZE", "resize frame requires positive integer 'cols' and 'rows'.")
			return
		}
		if err := sess.Resize(cols, rows); err != nil {
			g.sendErrorFrame(pc, "INVALID_RESIZE", err.Error())
		}
	case "signal":
		sig, ok := obj["signal"].(string)
		if !ok || strings.TrimSpace(sig) == "" {
			g.sendErrorFrame(pc, "INVALID_SIGNAL", "signal frame requires non-empty string 'signal'.")
			return
		}
		if err := sess.SendSignal(pty.SignalName(strings.ToUpper(strings.TrimSpace(sig)))); err != nil {
			g.sendErrorFrame(pc, "INVALID_SIGNAL", err.Error())
		}
	default:
		g.sendErrorFrame(pc, "INVALID_FRAME", fmt.Sprintf("Unsupported control message type: %q", msgType))
	}
}

func (g *PTYWSGateway) sendErrorFrame(pc *ptyWSConn, code, message string) {
	_ = pc.sendJSON(map[string]any{
		"type":    "error",
		"code":    code,
		"message": message,
	}, g.writeTimeout)
}

func (g *PTYWSGateway) pumpHeartbeatPings(ctx context.Context, pc *ptyWSConn) {
	ticker := time.NewTicker(g.pingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := pc.sendPing(g.writeTimeout); err != nil {
				pc.closeWithCode(constants.WSCloseGoingAway, "Ping failed")
				return
			}
		}
	}
}

func (g *PTYWSGateway) pumpProcessState(
	ctx context.Context,
	pc *ptyWSConn,
	sess PTYSessionHandle,
	lastActive bool,
	lastLabel string,
) {
	ticker := time.NewTicker(g.processPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if sess.Status() != "running" {
				return
			}
			active, label := sess.ForegroundProcessState(ctx)
			if active == lastActive && label == lastLabel {
				continue
			}
			lastActive, lastLabel = active, label
			if err := pc.sendJSON(buildProcessFrame(active, label), g.writeTimeout); err != nil {
				return
			}
		}
	}
}

func buildProcessFrame(active bool, label string) map[string]any {
	frame := map[string]any{
		"type":   "process",
		"active": active,
	}
	if active && label != "" {
		frame["label"] = label
	}
	return frame
}

func parsePositiveIntField(raw any) (int, bool) {
	switch v := raw.(type) {
	case float64:
		n := int(v)
		if float64(n) != v || n < 1 {
			return 0, false
		}
		return n, true
	case int:
		return v, v >= 1
	default:
		return 0, false
	}
}

func closeRawWS(conn *websocket.Conn, code int, reason string) {
	msg := websocket.FormatCloseMessage(code, reason)
	_ = conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
	_ = conn.Close()
}

func extractTerminalIDFromPath(r *http.Request) string {
	if q := strings.TrimSpace(r.URL.Query().Get("tid")); q != "" {
		return q
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	for i := 0; i < len(parts)-1; i++ {
		if parts[i] == "terminals" && i+1 < len(parts) && parts[i+1] != "ws" {
			return parts[i+1]
		}
	}
	return ""
}
