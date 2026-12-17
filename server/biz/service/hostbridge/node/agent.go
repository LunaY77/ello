// Package node implements the stateless execution node runtime (ello-node):
// pairing exchange and credential storage, reverse WebSocket transport,
// bidirectional JSON-RPC 2.0 loop, local process/filesystem execution, and
// crash-recovery PID ledger management.
//
// Package node must never import hostbridge/hub, biz/dal, gorm, sqlite, or hertz.
package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/sethvargo/go-retry"

	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/pkg/constants"
)

const (
	closeFrameGraceTimeout = 250 * time.Millisecond
	reconnectJitterPercent = 20
	finishEmitMaxRetries   = 2
	finishEmitRetryBase    = 50 * time.Millisecond
	defaultFallbackNodeVer = "0.1.0"
)

// ErrRelayTransportUnsupported is returned when a node is configured with
// transport="relay" without an explicit custom TransportFactory.
var ErrRelayTransportUnsupported = errors.New("relay transport is unsupported without an injected TransportFactory")

// TransportFactory builds a fresh BridgeTransport for each reconnect attempt.
type TransportFactory func(cfg Config) (BridgeTransport, error)

// SleepFunc waits for d or returns early if ctx is canceled.
type SleepFunc func(ctx context.Context, d time.Duration) error

// AgentOptions configures a stateless Agent runtime.
type AgentOptions struct {
	Config            Config
	Executor          *Executor
	TransportFactory  TransportFactory
	HeartbeatInterval time.Duration
	ReconnectBase     time.Duration
	ReconnectMax      time.Duration
	WorkspaceRoot     string
	LedgerPath        string
	ShellVersion      string
	SleepFn           SleepFunc
	MaxAttempts       int
}

// Agent runs the stateless execution node loop: orphan cleanup, reverse
// WebSocket connection, registration, periodic heartbeat, jittered exponential
// backoff reconnect, and immediate shutdown on 4401/4403 auth rejection.
//
// Concurrency invariants:
//   - sendMu serializes all outbound WebSocket frames on the active transport.
//   - mu guards pendingRPC, leaseEpoch, revocation state, and reconnect metrics;
//     it is never held across transport I/O or SleepFn.
//   - A session spawns one reader goroutine and (after registration) one
//     heartbeat goroutine; both are joined before the transport closes.
type Agent struct {
	cfg               Config
	executor          *Executor
	transportFactory  TransportFactory
	heartbeatInterval time.Duration
	reconnectBase     time.Duration
	reconnectMax      time.Duration
	shellVersion      string
	sleepFn           SleepFunc
	maxAttempts       int

	rpcSeq atomic.Uint64

	mu              sync.Mutex
	sendMu          sync.Mutex
	pendingRPC      map[string]chan protocol.RPCCallOutcome
	leaseEpoch      int64
	revoked         bool
	fatalCloseCode  int
	revokedReason   string
	connectAttempts int
	reconnectDelays []time.Duration
}

// DefaultShellVersion derives the node version from Go build metadata when
// available, falling back to a semantic version string for local dev builds.
func DefaultShellVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return defaultFallbackNodeVer
}

// NewNodeAgent constructs a Agent from opts.
func NewNodeAgent(opts AgentOptions) *Agent {
	hb := opts.HeartbeatInterval
	if hb <= 0 {
		hb = protocol.DefaultHeartbeatInterval
	}
	base := opts.ReconnectBase
	if base <= 0 {
		base = time.Second
	}
	maxDelay := opts.ReconnectMax
	if maxDelay <= 0 {
		maxDelay = 15 * time.Second
	}
	exec := opts.Executor
	if exec == nil {
		uploader := NewHTTPArtifactUploader(opts.Config.Endpoint, opts.Config.HostID, opts.Config.DeviceToken, nil)
		exec = NewNodeExecutor(ExecutorConfig{
			EnabledCapabilities: opts.Config.Capabilities,
			WorkspaceRoot:       opts.WorkspaceRoot,
			LedgerPath:          opts.LedgerPath,
			ArtifactUploader:    uploader,
		})
	}
	tf := opts.TransportFactory
	if tf == nil {
		tf = defaultTransportFactory
	}
	sleepFn := opts.SleepFn
	if sleepFn == nil {
		sleepFn = defaultContextSleep
	}
	ver := opts.ShellVersion
	if ver == "" {
		ver = DefaultShellVersion()
	}
	return &Agent{
		cfg:               opts.Config,
		executor:          exec,
		transportFactory:  tf,
		heartbeatInterval: hb,
		reconnectBase:     base,
		reconnectMax:      maxDelay,
		shellVersion:      ver,
		sleepFn:           sleepFn,
		maxAttempts:       opts.MaxAttempts,
		pendingRPC:        make(map[string]chan protocol.RPCCallOutcome),
	}
}

func defaultTransportFactory(cfg Config) (BridgeTransport, error) {
	if cfg.Transport == protocol.TransportRelay {
		return nil, ErrRelayTransportUnsupported
	}
	return NewDirectWSTransport(cfg.Endpoint, cfg.DeviceToken, nil)
}

// Executor returns the local Executor.
func (a *Agent) Executor() *Executor {
	return a.executor
}

// LeaseEpoch returns the most recent lease_epoch issued by host.register.
func (a *Agent) LeaseEpoch() int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.leaseEpoch
}

// IsRevoked reports whether the agent halted due to 4401 or 4403 auth rejection.
func (a *Agent) IsRevoked() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.revoked
}

// FatalCloseCode returns the fatal close code (4401 or 4403) that stopped the agent.
func (a *Agent) FatalCloseCode() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.fatalCloseCode
}

// RevokedReason returns the fatal close reason string.
func (a *Agent) RevokedReason() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.revokedReason
}

// ConnectAttempts returns the total number of connection attempts performed.
func (a *Agent) ConnectAttempts() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.connectAttempts
}

// ReconnectDelays returns a snapshot of recorded backoff wait durations.
func (a *Agent) ReconnectDelays() []time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]time.Duration(nil), a.reconnectDelays...)
}

// Run executes the node agent lifecycle until ctx is canceled, maxAttempts is
// reached, a non-retryable transport error occurs, or a fatal 4401/4403 auth
// rejection halts reconnection immediately.
// Returns exit code 0 on normal shutdown, 44 on 4401 revocation, 43 on 4403/403,
// and 1 on fatal transport configuration errors such as unsupported relay mode.
func (a *Agent) Run(ctx context.Context) (int, error) {
	a.executor.CleanupOrphans(ctx)
	defer func() {
		cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		a.executor.CancelAll(cancelCtx, "node_shutdown")
		cancel()
	}()

	backoff := newReconnectBackoff(a.reconnectBase, a.reconnectMax)
	for {
		if ctx.Err() != nil {
			return 0, nil
		}
		if a.maxAttempts > 0 && a.ConnectAttempts() >= a.maxAttempts {
			return 0, nil
		}

		registered, closeErr, fatalErr := a.runSingleSession(ctx)
		if ctx.Err() != nil {
			return 0, nil
		}
		if fatalErr != nil {
			return 1, fatalErr
		}
		if closeErr != nil && closeErr.IsFatalAuth() {
			return a.recordFatalAuthStop(closeErr)
		}
		if registered {
			backoff = newReconnectBackoff(a.reconnectBase, a.reconnectMax)
		}
		if a.maxAttempts > 0 && a.ConnectAttempts() >= a.maxAttempts {
			return 0, nil
		}

		delay, stop := backoff.Next()
		if stop || delay <= 0 {
			delay = a.reconnectBase
		}
		a.mu.Lock()
		a.reconnectDelays = append(a.reconnectDelays, delay)
		a.mu.Unlock()

		if err := a.sleepFn(ctx, delay); err != nil {
			return 0, nil
		}
	}
}

func newReconnectBackoff(base, maxDelay time.Duration) retry.Backoff {
	// Jittered exponential backoff backed by sethvargo/go-retry prevents
	// reconnect thundering herds when many execution nodes drop simultaneously.
	b := retry.NewExponential(base)
	b = retry.WithJitterPercent(reconnectJitterPercent, b)
	return retry.WithCappedDuration(maxDelay, b)
}

func (a *Agent) recordFatalAuthStop(closeErr *BridgeCloseError) (int, error) {
	reason := closeErr.Reason
	if reason == "" {
		reason = "authentication rejected by control plane"
	}
	a.mu.Lock()
	a.revoked = true
	a.fatalCloseCode = closeErr.Code
	a.revokedReason = reason
	a.mu.Unlock()

	exitCode := 44
	if closeErr.Code == constants.WSCloseForbidden || closeErr.Code == 403 {
		exitCode = 43
	}
	return exitCode, closeErr
}

func (a *Agent) runSingleSession(ctx context.Context) (bool, *BridgeCloseError, error) {
	a.mu.Lock()
	a.connectAttempts++
	a.mu.Unlock()

	transport, err := a.transportFactory(a.cfg)
	if err != nil {
		if errors.Is(err, ErrRelayTransportUnsupported) {
			return false, nil, err
		}
		return false, &BridgeCloseError{Code: 1006, Reason: err.Error()}, nil
	}
	defer func() {
		a.failAllPendingRPC(errors.New("node transport disconnected"))
		a.mu.Lock()
		a.leaseEpoch = 0
		a.mu.Unlock()
		_ = transport.Close(constants.WSCloseNormal, "session_end")
	}()

	if err := transport.Connect(ctx); err != nil {
		return false, toBridgeCloseError(err), nil
	}
	registered, closeErr := a.driveConnectedSession(ctx, transport)
	return registered, closeErr, nil
}

func (a *Agent) driveConnectedSession(ctx context.Context, transport BridgeTransport) (bool, *BridgeCloseError) {
	sessionCtx, cancelSession := context.WithCancel(ctx)
	defer cancelSession()

	readErrCh := make(chan error, 1)
	gopool.CtxGo(sessionCtx, func() {
		err := a.readTransportLoop(sessionCtx, transport)
		a.failAllPendingRPC(err)
		readErrCh <- err
	})

	if err := a.registerWithBrain(sessionCtx, transport); err != nil {
		readErr := awaitReadErrBeforeClose(ctx, readErrCh, cancelSession, transport, "register_failed")
		if closeErr := extractFatalOrCloseErr(err, readErr); closeErr != nil {
			return false, closeErr
		}
		return false, toBridgeCloseError(err)
	}

	hbErrCh := make(chan error, 1)
	gopool.CtxGo(sessionCtx, func() {
		hbErrCh <- a.heartbeatLoop(sessionCtx, transport)
	})

	var sessionErr error
	select {
	case sessionErr = <-readErrCh:
		cancelSession()
		drainErrChan(hbErrCh)
	case sessionErr = <-hbErrCh:
		readErr := awaitReadErrBeforeClose(ctx, readErrCh, cancelSession, transport, "heartbeat_failed")
		if closeErr := extractFatalOrCloseErr(sessionErr, readErr); closeErr != nil {
			return true, closeErr
		}
		return true, toBridgeCloseError(sessionErr)
	case <-ctx.Done():
		a.sendUnregisterBestEffort(ctx, transport)
		cancelSession()
		_ = transport.Close(constants.WSCloseNormal, "node_shutdown")
		drainErrChan(readErrCh)
		drainErrChan(hbErrCh)
		return true, nil
	}
	return true, toBridgeCloseError(sessionErr)
}

// awaitReadErrBeforeClose grants the transport reader a short grace window to
// receive an in-flight peer Close frame (such as 4401/4403) before cancelling
// the session context and closing the socket.
func awaitReadErrBeforeClose(
	ctx context.Context,
	readErrCh <-chan error,
	cancelSession context.CancelFunc,
	transport BridgeTransport,
	reason string,
) error {
	timer := time.NewTimer(closeFrameGraceTimeout)
	defer timer.Stop()

	select {
	case readErr := <-readErrCh:
		cancelSession()
		_ = transport.Close(constants.WSCloseNormal, reason)
		return readErr
	case <-ctx.Done():
		cancelSession()
		_ = transport.Close(constants.WSCloseNormal, reason)
		return <-readErrCh
	case <-timer.C:
		cancelSession()
		_ = transport.Close(constants.WSCloseNormal, reason)
		return <-readErrCh
	}
}

func (a *Agent) registerWithBrain(ctx context.Context, transport BridgeTransport) error {
	nodeOS, nodeArch := DetectNodeOSArch()
	rawRes, err := a.sendRPCRequest(ctx, transport, "host.register", protocol.RegisterParams{
		HostID:       a.cfg.HostID,
		DisplayName:  a.cfg.DisplayName,
		Capabilities: a.cfg.Capabilities,
		NodeKind:     protocol.NodeKindHeadlessNode,
		OS:           nodeOS,
		Arch:         nodeArch,
		Platform:     nodeOS,
		ShellVersion: a.shellVersion,
		Transport:    transport.TransportKind(),
	}, 15*time.Second)
	if err != nil {
		return err
	}
	var regRes protocol.RegisterResult
	if err := json.Unmarshal(rawRes, &regRes); err != nil {
		return fmt.Errorf("decode host.register result: %w", err)
	}
	epoch := regRes.LeaseEpoch
	if epoch < 1 {
		epoch = 1
	}
	a.mu.Lock()
	a.leaseEpoch = epoch
	a.mu.Unlock()
	return nil
}

func (a *Agent) heartbeatLoop(ctx context.Context, transport BridgeTransport) error {
	for {
		if err := a.sleepFn(ctx, a.heartbeatInterval); err != nil {
			return err
		}
		if ctx.Err() != nil || !transport.IsConnected() {
			return ctx.Err()
		}
		epoch := a.LeaseEpoch()
		var epochPtr *int64
		if epoch > 0 {
			epochPtr = &epoch
		}
		activeJobs := a.executor.ActiveJobCount()
		params, err := json.Marshal(protocol.HeartbeatParams{
			HostID:       a.cfg.HostID,
			LeaseEpoch:   epochPtr,
			Capabilities: a.cfg.Capabilities,
			ActiveJobs:   &activeJobs,
			At:           protocol.FormatUTCISO(time.Now().UTC()),
		})
		if err != nil {
			return err
		}
		if err := a.sendJSON(ctx, transport, protocol.RPCFrame{
			JSONRPC: "2.0",
			Method:  "host.heartbeat",
			Params:  params,
		}); err != nil {
			return err
		}
	}
}

func (a *Agent) sendUnregisterBestEffort(ctx context.Context, transport BridgeTransport) {
	if !transport.IsConnected() {
		return
	}
	epoch := a.LeaseEpoch()
	var epochPtr *int64
	if epoch > 0 {
		epochPtr = &epoch
	}
	params, err := json.Marshal(protocol.UnregisterParams{
		HostID:     a.cfg.HostID,
		LeaseEpoch: epochPtr,
		Reason:     "node_shutdown",
	})
	if err != nil {
		return
	}
	unregCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := a.sendJSON(unregCtx, transport, protocol.RPCFrame{
		JSONRPC: "2.0",
		Method:  "host.unregister",
		Params:  params,
	}); err != nil {
		slog.Debug("hostbridge node best-effort unregister send failed", "host_id", a.cfg.HostID, "err", err)
	}
}

func (a *Agent) readTransportLoop(ctx context.Context, transport BridgeTransport) error {
	for {
		raw, err := transport.ReceiveText(ctx)
		if err != nil {
			return err
		}
		a.handleInboundFrame(ctx, transport, raw)
	}
}

// handleInboundFrame strictly validates inbound JSON-RPC 2.0 frames from the
// control plane. Malformed frames and outbound write failures are logged
// explicitly instead of silently dropped.
func (a *Agent) handleInboundFrame(ctx context.Context, transport BridgeTransport, raw []byte) {
	var frame protocol.RPCFrame
	if err := protocol.DecodeStrictObject(raw, &frame); err != nil {
		slog.Warn("hostbridge node rejected malformed inbound frame",
			"host_id", a.cfg.HostID,
			"err", err,
		)
		var rawIDEnvelope struct {
			ID json.RawMessage `json:"id"`
		}
		if json.Unmarshal(raw, &rawIDEnvelope) == nil && protocol.HasRPCID(rawIDEnvelope.ID) {
			if sendErr := a.sendJSON(ctx, transport, protocol.RPCFrame{
				JSONRPC: "2.0",
				ID:      rawIDEnvelope.ID,
				Error:   &protocol.RPCError{Code: protocol.JSONRPCInvalidRequest, Message: err.Error()},
			}); sendErr != nil {
				slog.Warn("hostbridge node failed to send invalid-request reply",
					"host_id", a.cfg.HostID,
					"err", sendErr,
				)
			}
		}
		return
	}
	if frame.Type == "ping" {
		if err := a.sendJSON(ctx, transport, protocol.RPCFrame{Type: "pong"}); err != nil {
			slog.Warn("hostbridge node failed to send pong",
				"host_id", a.cfg.HostID,
				"err", err,
			)
		}
		return
	}
	if frame.Type == "pong" {
		return
	}
	if frame.JSONRPC != "2.0" {
		slog.Warn("hostbridge node ignored frame with unsupported jsonrpc version",
			"host_id", a.cfg.HostID,
			"jsonrpc", frame.JSONRPC,
			"type", frame.Type,
		)
		return
	}
	if frame.Method == "" {
		a.resolvePendingRPC(frame)
		return
	}
	a.handleInboundRPC(ctx, transport, frame)
}

func (a *Agent) handleInboundRPC(ctx context.Context, transport BridgeTransport, frame protocol.RPCFrame) {
	var (
		res any
		err error
	)
	switch frame.Method {
	case "host.exec.start":
		res, err = a.handleExecStart(ctx, transport, frame.Params)
	case "host.exec.cancel":
		res, err = a.handleExecCancel(ctx, frame.Params)
	default:
		err = &protocol.RPCError{Code: protocol.JSONRPCMethodNotFound, Message: fmt.Sprintf("unknown node RPC method %q", frame.Method)}
	}

	if !protocol.HasRPCID(frame.ID) {
		if err != nil {
			slog.Warn("hostbridge node inbound notification failed",
				"host_id", a.cfg.HostID,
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
		if sendErr := a.sendJSON(ctx, transport, protocol.RPCFrame{JSONRPC: "2.0", ID: frame.ID, Error: rpcErr}); sendErr != nil {
			slog.Warn("hostbridge node failed to send rpc error reply",
				"host_id", a.cfg.HostID,
				"method", frame.Method,
				"err", sendErr,
			)
		}
		return
	}
	encoded, mErr := json.Marshal(res)
	if mErr != nil {
		if sendErr := a.sendJSON(ctx, transport, protocol.RPCFrame{
			JSONRPC: "2.0",
			ID:      frame.ID,
			Error:   &protocol.RPCError{Code: protocol.JSONRPCInternalError, Message: mErr.Error()},
		}); sendErr != nil {
			slog.Warn("hostbridge node failed to send marshal-error reply",
				"host_id", a.cfg.HostID,
				"method", frame.Method,
				"err", sendErr,
			)
		}
		return
	}
	if sendErr := a.sendJSON(ctx, transport, protocol.RPCFrame{JSONRPC: "2.0", ID: frame.ID, Result: encoded}); sendErr != nil {
		slog.Warn("hostbridge node failed to send rpc response",
			"host_id", a.cfg.HostID,
			"method", frame.Method,
			"err", sendErr,
		)
	}
}

// handleExecStart dispatches a validated host.exec.start call into the local
// Executor. Outbound host.exec.finish delivery retries briefly on transient
// write errors and closes the transport if terminal delivery permanently fails
// so the control plane immediately detects disconnect instead of stalling.
func (a *Agent) handleExecStart(ctx context.Context, transport BridgeTransport, raw json.RawMessage) (protocol.ExecStartResult, error) {
	var params protocol.ExecStartParams
	if err := protocol.DecodeStrictObject(raw, &params); err != nil {
		return protocol.ExecStartResult{}, &protocol.RPCError{Code: protocol.JSONRPCInvalidParams, Message: err.Error()}
	}
	epoch := a.LeaseEpoch()
	if epoch < 1 {
		epoch = 1
	}
	emitChunk := func(cbCtx context.Context, chunk protocol.ExecChunkParams) error {
		encoded, err := json.Marshal(chunk)
		if err != nil {
			return err
		}
		return a.sendJSON(cbCtx, transport, protocol.RPCFrame{
			JSONRPC: "2.0",
			Method:  "host.exec.chunk",
			Params:  encoded,
		})
	}
	emitFinish := func(cbCtx context.Context, finish protocol.ExecFinishParams) error {
		encoded, err := json.Marshal(finish)
		if err != nil {
			return err
		}
		frame := protocol.RPCFrame{
			JSONRPC: "2.0",
			Method:  "host.exec.finish",
			Params:  encoded,
		}
		backoff := retry.WithMaxRetries(finishEmitMaxRetries, retry.NewExponential(finishEmitRetryBase))
		sendErr := retry.Do(cbCtx, backoff, func(attemptCtx context.Context) error {
			if err := a.sendJSON(attemptCtx, transport, frame); err != nil {
				return retry.RetryableError(err)
			}
			return nil
		})
		if sendErr != nil {
			slog.Error("hostbridge node failed to deliver terminal host.exec.finish; closing transport to force resync",
				"host_id", a.cfg.HostID,
				"call_id", finish.CallID,
				"err", sendErr,
			)
			_ = transport.Close(constants.WSCloseGoingAway, "exec_finish_delivery_failed")
			return sendErr
		}
		return nil
	}
	return a.executor.StartExec(ctx, params, epoch, emitChunk, emitFinish)
}

func (a *Agent) handleExecCancel(ctx context.Context, raw json.RawMessage) (protocol.ExecCancelResult, error) {
	var params protocol.ExecCancelParams
	if err := protocol.DecodeStrictObject(raw, &params); err != nil {
		return protocol.ExecCancelResult{}, &protocol.RPCError{Code: protocol.JSONRPCInvalidParams, Message: err.Error()}
	}
	if err := params.Validate(); err != nil {
		return protocol.ExecCancelResult{}, &protocol.RPCError{Code: protocol.JSONRPCInvalidParams, Message: err.Error()}
	}
	return a.executor.CancelExec(ctx, params), nil
}

func (a *Agent) sendJSON(ctx context.Context, transport BridgeTransport, frame protocol.RPCFrame) error {
	raw, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	a.sendMu.Lock()
	defer a.sendMu.Unlock()
	return transport.SendText(ctx, raw)
}

func (a *Agent) sendRPCRequest(
	ctx context.Context,
	transport BridgeTransport,
	method string,
	params any,
	timeout time.Duration,
) (json.RawMessage, error) {
	seq := a.rpcSeq.Add(1)
	reqIDStr := a.cfg.HostID + ":" + strconv.FormatUint(seq, 10)
	reqIDJSON, _ := json.Marshal(reqIDStr)
	reqKey := "s:" + reqIDStr

	rawParams, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	ch := make(chan protocol.RPCCallOutcome, 1)
	a.mu.Lock()
	a.pendingRPC[reqKey] = ch
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.pendingRPC, reqKey)
		a.mu.Unlock()
	}()

	if err := a.sendJSON(ctx, transport, protocol.RPCFrame{
		JSONRPC: "2.0",
		ID:      reqIDJSON,
		Method:  method,
		Params:  rawParams,
	}); err != nil {
		return nil, err
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case outcome := <-ch:
		return outcome.Result, outcome.Err
	case <-timer.C:
		return nil, fmt.Errorf("rpc %s timed out", method)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (a *Agent) resolvePendingRPC(frame protocol.RPCFrame) {
	key, ok := protocol.DecodeRPCIDKey(frame.ID)
	if !ok {
		slog.Warn("hostbridge node ignored rpc response without valid id", "host_id", a.cfg.HostID)
		return
	}
	a.mu.Lock()
	ch, exists := a.pendingRPC[key]
	if exists {
		delete(a.pendingRPC, key)
	}
	a.mu.Unlock()
	if !exists {
		return
	}
	if frame.Error != nil {
		ch <- protocol.RPCCallOutcome{Err: frame.Error}
		return
	}
	ch <- protocol.RPCCallOutcome{Result: frame.Result}
}

func (a *Agent) failAllPendingRPC(err error) {
	a.mu.Lock()
	pending := a.pendingRPC
	a.pendingRPC = make(map[string]chan protocol.RPCCallOutcome)
	a.mu.Unlock()
	for _, ch := range pending {
		select {
		case ch <- protocol.RPCCallOutcome{Err: err}:
		default:
		}
	}
}

func drainErrChan(ch <-chan error) {
	if err := <-ch; err != nil {
		return
	}
}

func defaultContextSleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func toBridgeCloseError(err error) *BridgeCloseError {
	if err == nil {
		return nil
	}
	var closeErr *BridgeCloseError
	if errors.As(err, &closeErr) {
		return closeErr
	}
	return &BridgeCloseError{Code: 1006, Reason: err.Error()}
}

func extractFatalOrCloseErr(errs ...error) *BridgeCloseError {
	var fallback *BridgeCloseError
	for _, err := range errs {
		if err == nil {
			continue
		}
		var closeErr *BridgeCloseError
		if errors.As(err, &closeErr) {
			if closeErr.IsFatalAuth() {
				return closeErr
			}
			if fallback == nil {
				fallback = closeErr
			}
		}
	}
	return fallback
}
