// Package hub implements the control-plane HostBridge coordinator: WebSocket
// connection management, bidirectional JSON-RPC 2.0 multiplexing, monotonic
// lease-epoch host registry, platform-aware routing, streaming remote execution
// state machines, and streaming remote artifact persistence.
//
// Package hub is strictly control-plane only and never imports hostbridge/node.
package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// FrameReader reads UTF-8 JSON frames sequentially from a live WebSocket connection.
type FrameReader interface {
	ReadFrame() ([]byte, error)
}

// HostEventHook receives validated browser.event notifications from connected hosts.
type HostEventHook func(ctx context.Context, eventName string, payload json.RawMessage) error

// ExecChunkHook receives each redacted streaming chunk for an in-flight execution.
type ExecChunkHook func(ctx context.Context, chunk protocol.ExecChunkParams)

// BridgeOption customizes Bridge construction.
type BridgeOption func(*Bridge)

// WithEventPublisher attaches an EventPublisher for host_bridge and tool.delta events.
func WithEventPublisher(pub EventPublisher) BridgeOption {
	return func(b *Bridge) {
		b.publisher = pub
	}
}

// WithSecretRedactor overrides the SecretRedactor used for scrubbing exec outputs.
func WithSecretRedactor(redactor *eventbus.SecretRedactor) BridgeOption {
	return func(b *Bridge) {
		if redactor != nil {
			b.redactor = redactor
		}
	}
}

// WithHostEventHook registers a callback for inbound browser.event notifications.
func WithHostEventHook(hook HostEventHook) BridgeOption {
	return func(b *Bridge) {
		b.onHostEvent = hook
	}
}

// WithArtifactsRoot sets an explicit root directory for remote artifact uploads.
func WithArtifactsRoot(root string) BridgeOption {
	return func(b *Bridge) {
		b.artifactsRoot = strings.TrimSpace(root)
	}
}

// WithClock overrides the clock used by the underlying Registry.
func WithClock(nowFn func() time.Time) BridgeOption {
	return func(b *Bridge) {
		if nowFn != nil {
			b.clock = nowFn
		}
	}
}

// WithMaxExecOutputBytes overrides the per-stream (stdout/stderr) byte ceiling
// applied to in-memory exec output buffering (default DefaultMaxExecStreamBytes).
func WithMaxExecOutputBytes(limit int) BridgeOption {
	return func(b *Bridge) {
		if limit > 0 {
			b.maxExecStreamBytes = limit
		}
	}
}

type pendingRPCCall struct {
	resultCh chan protocol.RPCCallOutcome
}

type ackResult struct {
	OK      bool   `json:"ok"`
	Ignored bool   `json:"ignored,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// bridgeConn wraps a single active host WebSocket session with serialized
// outbound writes and a per-connection pending RPC table.
//
// Concurrency invariants:
//   - writeMu serializes all outbound frames to peer.SendJSON (gorilla/websocket
//     allows only one concurrent writer).
//   - mu guards only the pending map and is never held across peer I/O.
//   - markClosed executes exactly once via sync.Once, closing closedCh and
//     unblocking every pending RPC waiter with HostDisconnectedError.
type bridgeConn struct {
	peer     PeerConn
	closedCh chan struct{}
	once     sync.Once

	writeMu sync.Mutex
	mu      sync.Mutex
	pending map[string]*pendingRPCCall
}

func newBridgeConn(peer PeerConn) *bridgeConn {
	return &bridgeConn{
		peer:     peer,
		closedCh: make(chan struct{}),
		pending:  make(map[string]*pendingRPCCall),
	}
}

func (bc *bridgeConn) sendJSON(ctx context.Context, payload any) error {
	bc.writeMu.Lock()
	defer bc.writeMu.Unlock()
	return bc.peer.SendJSON(ctx, payload)
}

func (bc *bridgeConn) markClosed(reason string) {
	bc.once.Do(func() {
		close(bc.closedCh)
		bc.mu.Lock()
		pending := bc.pending
		bc.pending = make(map[string]*pendingRPCCall)
		bc.mu.Unlock()

		discErr := &protocol.HostDisconnectedError{Message: reason}
		for _, call := range pending {
			select {
			case call.resultCh <- protocol.RPCCallOutcome{Err: discErr}:
			default:
			}
		}
	})
}

func (bc *bridgeConn) registerPending(id string) *pendingRPCCall {
	call := &pendingRPCCall{resultCh: make(chan protocol.RPCCallOutcome, 1)}
	bc.mu.Lock()
	bc.pending[id] = call
	bc.mu.Unlock()
	return call
}

func (bc *bridgeConn) removePending(id string) {
	bc.mu.Lock()
	delete(bc.pending, id)
	bc.mu.Unlock()
}

func (bc *bridgeConn) resolvePending(id string, outcome protocol.RPCCallOutcome) {
	bc.mu.Lock()
	call, ok := bc.pending[id]
	if ok {
		delete(bc.pending, id)
	}
	bc.mu.Unlock()
	if ok {
		select {
		case call.resultCh <- outcome:
		default:
		}
	}
}

// Bridge manages bidirectional JSON-RPC 2.0 WebSocket connections, host leases,
// heartbeat eviction, per-device revocation kicks, and streaming remote execution.
//
// Concurrency invariants:
//   - mu protects closed, conns, connsByDevice, and activeExecs.
//   - mu is never held while performing WebSocket I/O, invoking EventPublisher,
//     or acquiring activeExecCall.mu or Registry.mu, preventing lock inversion.
type Bridge struct {
	cfg                protocol.Config
	registry           *Registry
	publisher          EventPublisher
	redactor           *eventbus.SecretRedactor
	onHostEvent        HostEventHook
	artifactsRoot      string
	clock              func() time.Time
	maxExecStreamBytes int

	rpcSeq atomic.Uint64

	mu            sync.Mutex
	closed        bool
	conns         map[string]*bridgeConn
	connsByDevice map[string]map[string]*bridgeConn
	activeExecs   map[string]*activeExecCall
	wg            sync.WaitGroup
}

// NewBridge constructs a Bridge with safe production defaults.
func NewBridge(cfg protocol.Config, opts ...BridgeOption) *Bridge {
	norm := cfg.Normalized()
	b := &Bridge{
		cfg:                norm,
		redactor:           eventbus.NewSecretRedactor(),
		maxExecStreamBytes: DefaultMaxExecStreamBytes,
		conns:              make(map[string]*bridgeConn),
		connsByDevice:      make(map[string]map[string]*bridgeConn),
		activeExecs:        make(map[string]*activeExecCall),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(b)
		}
	}
	var regOpts []RegistryOption
	if b.clock != nil {
		regOpts = append(regOpts, WithRegistryClock(b.clock))
	}
	b.registry = NewRegistry(norm, b.publisher, regOpts...)
	return b
}

// Config returns the normalized bridge configuration.
func (b *Bridge) Config() protocol.Config {
	return b.cfg
}

// Registry returns the underlying host registry.
func (b *Bridge) Registry() *Registry {
	return b.registry
}

// Redactor returns the SecretRedactor used to scrub remote execution outputs.
func (b *Bridge) Redactor() *eventbus.SecretRedactor {
	return b.redactor
}

// ArtifactsRoot returns the configured remote artifact storage root, if set.
func (b *Bridge) ArtifactsRoot() string {
	return b.artifactsRoot
}

// IsDraining reports whether the bridge has begun shutting down.
func (b *Bridge) IsDraining() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed
}

// ServeConnection runs a persistent frame read pump and independent heartbeat
// watchdog for peer until the socket closes, heartbeats expire, or ctx cancels.
// Per-RPC timeouts or cancellations never interrupt or close the read pump.
func (b *Bridge) ServeConnection(ctx context.Context, peer PeerConn, reader FrameReader) error {
	if peer == nil || reader == nil {
		return errors.New("peer connection and frame reader are required")
	}
	bc, ok := b.registerBridgeConn(peer)
	if !ok {
		_ = peer.Close(constants.WSCloseGoingAway, "Server draining")
		return errno.ServiceUnavailable
	}
	connDone := make(chan struct{})
	watchdogDone := b.startHeartbeatWatchdog(ctx, bc, connDone)
	defer func() {
		close(connDone)
		<-watchdogDone
		b.cleanupBridgeConn(bc, "Execution host disconnected.")
		b.wg.Done()
	}()

	for {
		raw, err := reader.ReadFrame()
		if err != nil {
			return nil
		}
		b.handleInboundFrame(ctx, bc, raw)
	}
}

// HasDeviceConnections reports whether deviceID currently owns any active
// HostBridge WebSocket connection.
func (b *Bridge) HasDeviceConnections(deviceID string) bool {
	if deviceID == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.connsByDevice[deviceID]) > 0
}

// KickDevice immediately disconnects all active HostBridge connections belonging
// to deviceID with closeCode (typically 4401), failing their in-flight execs.
func (b *Bridge) KickDevice(deviceID string, closeCode int, reason string) int {
	if deviceID == "" {
		return 0
	}
	b.mu.Lock()
	var targets []*bridgeConn
	if set := b.connsByDevice[deviceID]; set != nil {
		targets = make([]*bridgeConn, 0, len(set))
		for _, bc := range set {
			targets = append(targets, bc)
			delete(b.conns, bc.peer.ID())
		}
		delete(b.connsByDevice, deviceID)
	}
	b.mu.Unlock()

	for _, bc := range targets {
		b.failActiveExecs("", bc.peer.ID(), "Execution host device revoked.")
		b.registry.UnregisterByConnection(bc.peer.ID())
		bc.markClosed("Execution host device revoked.")
		_ = bc.peer.Close(closeCode, reason)
	}
	return len(targets)
}

// PruneStaleHosts evicts heartbeat-expired hosts, fails their in-flight execs,
// and closes their connections with 1001 Going Away.
func (b *Bridge) PruneStaleHosts() []protocol.HostInfo {
	removed := b.registry.PruneStale()
	for _, info := range removed {
		reason := fmt.Sprintf("Execution host '%s' heartbeat timed out.", info.HostID)
		b.failActiveExecs(info.HostID, info.ConnectionID, reason)
		if bc := b.detachBridgeConn(info.ConnectionID); bc != nil {
			bc.markClosed(reason)
			_ = bc.peer.Close(constants.WSCloseGoingAway, "host_heartbeat_timeout")
		}
	}
	return removed
}

// Close idempotently drains the bridge, fails all active executions, closes all
// active host connections with 1001 Going Away, and waits for handlers to exit.
func (b *Bridge) Close(ctx context.Context) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	targets := make([]*bridgeConn, 0, len(b.conns))
	for _, bc := range b.conns {
		targets = append(targets, bc)
	}
	clear(b.conns)
	clear(b.connsByDevice)
	b.mu.Unlock()

	b.failActiveExecs("", "", "HostBridge is closing.")
	for _, bc := range targets {
		bc.markClosed("HostBridge is closing.")
		_ = bc.peer.Close(constants.WSCloseGoingAway, "HostBridge closing")
	}
	b.registry.Clear()

	done := make(chan struct{})
	go func() {
		b.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// handleInboundFrame strictly decodes a wire frame, responds to transport
// pings, correlates JSON-RPC responses with pending server-initiated calls, or
// dispatches inbound host RPC requests/notifications.
//
// Malformed frames and outbound write errors are logged with structured context
// rather than silently swallowed; malformed requests carrying a JSON-RPC ID
// receive an explicit JSONRPCInvalidRequest error response.
func (b *Bridge) handleInboundFrame(ctx context.Context, bc *bridgeConn, raw []byte) {
	var frame protocol.RPCFrame
	if err := protocol.DecodeStrictObject(raw, &frame); err != nil {
		slog.Warn("hostbridge hub rejected malformed inbound frame",
			"conn_id", bc.peer.ID(),
			"err", err,
		)
		// Best-effort extraction of JSON-RPC id so callers waiting on a request
		// receive an immediate protocol error instead of hanging until timeout.
		var rawIDEnvelope struct {
			ID json.RawMessage `json:"id"`
		}
		if json.Unmarshal(raw, &rawIDEnvelope) == nil && protocol.HasRPCID(rawIDEnvelope.ID) {
			if sendErr := bc.sendJSON(ctx, protocol.RPCFrame{
				JSONRPC: "2.0",
				ID:      rawIDEnvelope.ID,
				Error:   &protocol.RPCError{Code: protocol.JSONRPCInvalidRequest, Message: err.Error()},
			}); sendErr != nil {
				slog.Warn("hostbridge hub failed to send invalid-request reply",
					"conn_id", bc.peer.ID(),
					"err", sendErr,
				)
			}
		}
		return
	}
	if frame.Type == "ping" {
		if err := bc.sendJSON(ctx, protocol.RPCFrame{Type: "pong"}); err != nil {
			slog.Warn("hostbridge hub failed to send pong",
				"conn_id", bc.peer.ID(),
				"err", err,
			)
		}
		return
	}
	if frame.Type == "pong" {
		return
	}
	if frame.JSONRPC != "2.0" {
		slog.Warn("hostbridge hub ignored frame with unsupported jsonrpc version",
			"conn_id", bc.peer.ID(),
			"jsonrpc", frame.JSONRPC,
			"type", frame.Type,
		)
		return
	}
	if frame.Method == "" {
		b.handleRPCResponse(bc, frame)
		return
	}
	b.dispatchInboundRequest(ctx, bc, frame)
}

func (b *Bridge) handleRPCResponse(bc *bridgeConn, frame protocol.RPCFrame) {
	reqID, ok := protocol.DecodeRPCIDKey(frame.ID)
	if !ok {
		slog.Warn("hostbridge hub ignored rpc response without valid id",
			"conn_id", bc.peer.ID(),
		)
		return
	}
	if frame.Error != nil {
		bc.resolvePending(reqID, protocol.RPCCallOutcome{Err: frame.Error})
		return
	}
	bc.resolvePending(reqID, protocol.RPCCallOutcome{Result: frame.Result})
}

func (b *Bridge) dispatchInboundRequest(ctx context.Context, bc *bridgeConn, frame protocol.RPCFrame) {
	var (
		res any
		err error
	)
	switch frame.Method {
	case "host.register":
		res, err = b.handleRegister(bc, frame.Params)
	case "host.heartbeat":
		res, err = b.handleHeartbeat(bc, frame.Params)
	case "host.unregister":
		res, err = b.handleUnregister(bc, frame.Params)
	case "host.exec.chunk":
		res, err = b.handleExecChunk(ctx, bc, frame.Params)
	case "host.exec.finish":
		res, err = b.handleExecFinish(bc, frame.Params)
	case "browser.event":
		res, err = b.handleBrowserEvent(ctx, frame.Params)
	default:
		err = &protocol.RPCError{Code: protocol.JSONRPCMethodNotFound, Message: fmt.Sprintf("unknown method %q", frame.Method)}
	}

	if !protocol.HasRPCID(frame.ID) {
		if err != nil {
			slog.Warn("hostbridge hub inbound notification failed",
				"conn_id", bc.peer.ID(),
				"method", frame.Method,
				"err", err,
			)
		}
		return
	}
	if err != nil {
		var rpcErr *protocol.RPCError
		if !errors.As(err, &rpcErr) {
			rpcErr = &protocol.RPCError{Code: protocol.JSONRPCInvalidParams, Message: err.Error()}
		}
		if sendErr := bc.sendJSON(ctx, protocol.RPCFrame{JSONRPC: "2.0", ID: frame.ID, Error: rpcErr}); sendErr != nil {
			slog.Warn("hostbridge hub failed to send rpc error response",
				"conn_id", bc.peer.ID(),
				"method", frame.Method,
				"err", sendErr,
			)
		}
		return
	}
	encoded, mErr := json.Marshal(res)
	if mErr != nil {
		if sendErr := bc.sendJSON(ctx, protocol.RPCFrame{
			JSONRPC: "2.0",
			ID:      frame.ID,
			Error:   &protocol.RPCError{Code: protocol.JSONRPCInternalError, Message: mErr.Error()},
		}); sendErr != nil {
			slog.Warn("hostbridge hub failed to send marshal-error response",
				"conn_id", bc.peer.ID(),
				"method", frame.Method,
				"err", sendErr,
			)
		}
		return
	}
	if sendErr := bc.sendJSON(ctx, protocol.RPCFrame{JSONRPC: "2.0", ID: frame.ID, Result: encoded}); sendErr != nil {
		slog.Warn("hostbridge hub failed to send rpc response",
			"conn_id", bc.peer.ID(),
			"method", frame.Method,
			"err", sendErr,
		)
	}
}

func (b *Bridge) handleRegister(bc *bridgeConn, raw json.RawMessage) (protocol.RegisterResult, error) {
	var params protocol.RegisterParams
	if err := protocol.DecodeStrictObject(raw, &params); err != nil {
		return protocol.RegisterResult{}, &protocol.RPCError{Code: protocol.JSONRPCInvalidParams, Message: err.Error()}
	}
	info, prevInfo, err := b.registry.Register(params, bc.peer)
	if err != nil {
		return protocol.RegisterResult{}, &protocol.RPCError{Code: protocol.JSONRPCInvalidParams, Message: err.Error()}
	}
	if prevInfo != nil && prevInfo.ConnectionID != bc.peer.ID() {
		reason := fmt.Sprintf("Execution host '%s' re-registered on lease epoch %d.", info.HostID, info.LeaseEpoch)
		b.failActiveExecs(info.HostID, prevInfo.ConnectionID, reason)
	}
	return protocol.RegisterResult{
		HostID:       info.HostID,
		ConnectionID: info.ConnectionID,
		Capabilities: info.Capabilities,
		Status:       "registered",
		ConnectedAt:  info.ConnectedAt,
		LeaseEpoch:   info.LeaseEpoch,
		NodeKind:     info.NodeKind,
		Transport:    info.Transport,
	}, nil
}

func (b *Bridge) handleHeartbeat(bc *bridgeConn, raw json.RawMessage) (protocol.HeartbeatResult, error) {
	var params protocol.HeartbeatParams
	if err := protocol.DecodeStrictObject(raw, &params); err != nil {
		return protocol.HeartbeatResult{}, &protocol.RPCError{Code: protocol.JSONRPCInvalidParams, Message: err.Error()}
	}
	info, accepted, err := b.registry.Heartbeat(params, bc.peer.ID())
	if err != nil {
		return protocol.HeartbeatResult{}, &protocol.RPCError{Code: protocol.JSONRPCInvalidParams, Message: err.Error()}
	}
	if !accepted {
		return protocol.HeartbeatResult{
			OK:      false,
			Ignored: true,
			Reason:  "stale_lease_epoch",
			HostID:  params.HostID,
		}, nil
	}
	return protocol.HeartbeatResult{
		OK:              true,
		HostID:          info.HostID,
		LeaseEpoch:      info.LeaseEpoch,
		LastHeartbeatAt: info.LastHeartbeatAt,
	}, nil
}

func (b *Bridge) handleUnregister(bc *bridgeConn, raw json.RawMessage) (protocol.UnregisterResult, error) {
	var params protocol.UnregisterParams
	if err := protocol.DecodeStrictObject(raw, &params); err != nil {
		return protocol.UnregisterResult{}, &protocol.RPCError{Code: protocol.JSONRPCInvalidParams, Message: err.Error()}
	}
	removed, ok := b.registry.Unregister(params.HostID, params.LeaseEpoch, bc.peer.ID())
	if !ok {
		return protocol.UnregisterResult{
			OK:      false,
			Ignored: true,
			Reason:  "stale_lease_epoch",
			HostID:  params.HostID,
		}, nil
	}
	reasonText := params.Reason
	if reasonText == "" {
		reasonText = "normal"
	}
	b.failActiveExecs(params.HostID, bc.peer.ID(), fmt.Sprintf("Execution host '%s' unregistered (%s).", params.HostID, reasonText))
	return protocol.UnregisterResult{
		OK:         true,
		HostID:     params.HostID,
		LeaseEpoch: removed.LeaseEpoch,
	}, nil
}

func (b *Bridge) handleBrowserEvent(ctx context.Context, raw json.RawMessage) (ackResult, error) {
	var params protocol.BrowserEventParams
	if err := protocol.DecodeStrictObject(raw, &params); err != nil {
		return ackResult{}, &protocol.RPCError{Code: protocol.JSONRPCInvalidParams, Message: err.Error()}
	}
	if strings.TrimSpace(params.Event) == "" {
		return ackResult{}, &protocol.RPCError{Code: protocol.JSONRPCInvalidParams, Message: "browser.event requires non-empty event"}
	}
	if len(params.Payload) > 0 {
		if err := protocol.ValidateOptionalMetadataObject(params.Payload); err != nil {
			return ackResult{}, &protocol.RPCError{Code: protocol.JSONRPCInvalidParams, Message: err.Error()}
		}
	}
	if b.onHostEvent != nil {
		if err := b.onHostEvent(ctx, params.Event, params.Payload); err != nil {
			return ackResult{}, err
		}
	}
	return ackResult{OK: true}, nil
}

func (b *Bridge) registerBridgeConn(peer PeerConn) (*bridgeConn, bool) {
	bc := newBridgeConn(peer)
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, false
	}
	b.conns[peer.ID()] = bc
	if devID := peer.DeviceID(); devID != "" {
		if b.connsByDevice[devID] == nil {
			b.connsByDevice[devID] = make(map[string]*bridgeConn)
		}
		b.connsByDevice[devID][peer.ID()] = bc
	}
	b.wg.Add(1)
	b.mu.Unlock()
	return bc, true
}

func (b *Bridge) detachBridgeConn(connID string) *bridgeConn {
	b.mu.Lock()
	bc, ok := b.conns[connID]
	if ok {
		delete(b.conns, connID)
		if devID := bc.peer.DeviceID(); devID != "" {
			if set := b.connsByDevice[devID]; set != nil {
				delete(set, connID)
				if len(set) == 0 {
					delete(b.connsByDevice, devID)
				}
			}
		}
	}
	b.mu.Unlock()
	return bc
}

func (b *Bridge) lookupBridgeConn(connID string) (*bridgeConn, bool) {
	b.mu.Lock()
	bc, ok := b.conns[connID]
	b.mu.Unlock()
	return bc, ok
}

func (b *Bridge) cleanupBridgeConn(bc *bridgeConn, reason string) {
	b.detachBridgeConn(bc.peer.ID())
	b.failActiveExecs("", bc.peer.ID(), reason)
	b.registry.UnregisterByConnection(bc.peer.ID())
	bc.markClosed(reason)
	_ = bc.peer.Close(constants.WSCloseNormal, "bridge_closed")
}

func (b *Bridge) startHeartbeatWatchdog(ctx context.Context, bc *bridgeConn, connDone <-chan struct{}) <-chan struct{} {
	interval := b.cfg.HeartbeatTimeout / 3
	if interval < 50*time.Millisecond {
		interval = 50 * time.Millisecond
	}
	if interval > 5*time.Second {
		interval = 5 * time.Second
	}
	done := make(chan struct{})
	// Run in a direct goroutine rather than the global worker pool so the
	// watchdog stays inside the caller's testing/synctest bubble and is joined
	// synchronously via done when ServeConnection exits.
	go func() {
		defer close(done)
		defer func() {
			if r := recover(); r != nil {
				b.logRecoveredWatchdogPanic(r)
			}
		}()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-connDone:
				return
			case <-ctx.Done():
				_ = bc.peer.Close(constants.WSCloseGoingAway, "context_cancelled")
				return
			case <-ticker.C:
				if b.IsDraining() {
					_ = bc.peer.Close(constants.WSCloseGoingAway, "HostBridge closing")
					return
				}
				if b.registry.IsConnectionStale(bc.peer.ID()) {
					_ = bc.peer.Close(constants.WSCloseGoingAway, "host_heartbeat_timeout")
					return
				}
			}
		}
	}()
	return done
}

func (b *Bridge) logRecoveredWatchdogPanic(recovered any) {
	msg := fmt.Sprintf("hostbridge heartbeat watchdog panic recovered: %v\n%s\n", recovered, string(debug.Stack()))
	if b.redactor != nil {
		msg = b.redactor.RedactText(msg)
	}
	_, _ = io.WriteString(os.Stderr, msg)
}
