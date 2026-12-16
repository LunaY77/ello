package hostbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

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
type ExecChunkHook func(ctx context.Context, chunk ExecChunkParams)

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

type pendingRPCCall struct {
	resultCh chan rpcCallOutcome
}

type rpcCallOutcome struct {
	result json.RawMessage
	err    error
}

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

		discErr := &HostDisconnectedError{Message: reason}
		for _, call := range pending {
			select {
			case call.resultCh <- rpcCallOutcome{err: discErr}:
			default:
			}
		}
	})
}

func (bc *bridgeConn) registerPending(id string) *pendingRPCCall {
	call := &pendingRPCCall{resultCh: make(chan rpcCallOutcome, 1)}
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

func (bc *bridgeConn) resolvePending(id string, outcome rpcCallOutcome) {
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
type Bridge struct {
	cfg           Config
	registry      *Registry
	publisher     EventPublisher
	redactor      *eventbus.SecretRedactor
	onHostEvent   HostEventHook
	artifactsRoot string
	clock         func() time.Time

	rpcSeq atomic.Uint64

	mu            sync.Mutex
	closed        bool
	conns         map[string]*bridgeConn
	connsByDevice map[string]map[string]*bridgeConn
	activeExecs   map[string]*activeExecCall
	wg            sync.WaitGroup
}

// NewBridge constructs a Bridge with safe production defaults.
func NewBridge(cfg Config, opts ...BridgeOption) *Bridge {
	norm := cfg.normalized()
	b := &Bridge{
		cfg:           norm,
		redactor:      eventbus.NewSecretRedactor(),
		conns:         make(map[string]*bridgeConn),
		connsByDevice: make(map[string]map[string]*bridgeConn),
		activeExecs:   make(map[string]*activeExecCall),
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
func (b *Bridge) Config() Config {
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
		return errno.ServerDraining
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
func (b *Bridge) PruneStaleHosts() []HostInfo {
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
