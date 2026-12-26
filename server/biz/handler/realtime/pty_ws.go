package realtime

import (
	"context"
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
// terminal ID does not exist.
const WSCloseTerminalNotFound = 4404

const (
	defaultPTYWSPingInterval           = 30 * time.Second
	defaultPTYWSPongTimeout            = 10 * time.Second
	defaultPTYWSWriteTimeout           = 10 * time.Second
	defaultPTYWSProcessPollInterval    = 250 * time.Millisecond
	defaultPTYWSProcessPollMaxInterval = 3 * time.Second
	defaultPTYWSReplayChunkBytes       = 16 * 1024
	defaultPTYWSMaxInboundBytes        = 256 * 1024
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
// rejection code produced during WebSocket handshake authentication.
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
// Hub is accepted for caller wiring compatibility; PTYWSGateway owns its own
// connection registry and never registers raw WebSocket handles on Hub so all
// data and control frames stay serialized through ptyWSConn.writeMu.
type PTYWSGatewayConfig struct {
	Hub                    *Hub
	LookupSession          PTYSessionLookup
	Authenticator          PTYWSAuthenticator
	PingInterval           time.Duration
	PongTimeout            time.Duration
	WriteTimeout           time.Duration
	ProcessPollInterval    time.Duration
	ProcessPollMaxInterval time.Duration
	ReplayChunkBytes       int
	MaxInboundBytes        int64
}

// PTYWSGateway serves interactive bidirectional PTY WebSocket streams over
// Hertz adaptor.HertzHandler + gorilla/websocket with strict role isolation
// (4403), per-device 4401 revocation kicks, heartbeat Pong timeout cleanup,
// adaptive idle process-state polling, and zero-leak 1001 Going Away graceful
// shutdown.
type PTYWSGateway struct {
	lookup                 PTYSessionLookup
	authFn                 PTYWSAuthenticator
	pingInterval           time.Duration
	pongTimeout            time.Duration
	writeTimeout           time.Duration
	processPollInterval    time.Duration
	processPollMaxInterval time.Duration
	replayChunkBytes       int
	maxInboundBytes        int64
	connSeq                atomic.Uint64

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
	if cfg.ProcessPollMaxInterval <= 0 {
		if cfg.ProcessPollInterval < defaultPTYWSProcessPollInterval {
			cfg.ProcessPollMaxInterval = min(defaultPTYWSProcessPollMaxInterval, cfg.ProcessPollInterval*12)
		} else {
			cfg.ProcessPollMaxInterval = max(defaultPTYWSProcessPollMaxInterval, cfg.ProcessPollInterval)
		}
	}
	if cfg.ProcessPollMaxInterval < cfg.ProcessPollInterval {
		cfg.ProcessPollMaxInterval = cfg.ProcessPollInterval
	}
	if cfg.ReplayChunkBytes <= 0 {
		cfg.ReplayChunkBytes = defaultPTYWSReplayChunkBytes
	}
	if cfg.MaxInboundBytes <= 0 {
		cfg.MaxInboundBytes = defaultPTYWSMaxInboundBytes
	}
	return &PTYWSGateway{
		lookup:                 cfg.LookupSession,
		authFn:                 cfg.Authenticator,
		pingInterval:           cfg.PingInterval,
		pongTimeout:            cfg.PongTimeout,
		writeTimeout:           cfg.WriteTimeout,
		processPollInterval:    cfg.ProcessPollInterval,
		processPollMaxInterval: cfg.ProcessPollMaxInterval,
		replayChunkBytes:       cfg.ReplayChunkBytes,
		maxInboundBytes:        cfg.MaxInboundBytes,
		conns:                  make(map[string]*ptyWSConn),
		byDevice:               make(map[string]map[string]*ptyWSConn),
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
		connID:     connID,
		deviceID:   deviceID,
		conn:       conn,
		cancel:     cancel,
		activityCh: make(chan struct{}, 1),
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

	pc.closeWithCode(constants.WSCloseNormal, "")
	g.wg.Done()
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
