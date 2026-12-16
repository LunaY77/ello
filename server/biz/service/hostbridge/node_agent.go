package hostbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/pkg/constants"
)

const closeFrameGraceTimeout = 250 * time.Millisecond

// TransportFactory builds a fresh BridgeTransport for each reconnect attempt.
type TransportFactory func(cfg NodeConfig) (BridgeTransport, error)

// SleepFunc waits for d or returns early if ctx is canceled.
type SleepFunc func(ctx context.Context, d time.Duration) error

// NodeAgentOptions configures a stateless NodeAgent runtime.
type NodeAgentOptions struct {
	Config            NodeConfig
	Executor          *NodeExecutor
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

// NodeAgent runs the stateless execution node loop: orphan cleanup, reverse
// WebSocket connection, registration, periodic heartbeat, exponential backoff
// reconnect, and immediate shutdown on 4401/4403 auth rejection.
type NodeAgent struct {
	cfg               NodeConfig
	executor          *NodeExecutor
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
	pendingRPC      map[string]chan rpcCallOutcome
	leaseEpoch      int64
	revoked         bool
	fatalCloseCode  int
	revokedReason   string
	connectAttempts int
	reconnectDelays []time.Duration
}

// NewNodeAgent constructs a NodeAgent from opts.
func NewNodeAgent(opts NodeAgentOptions) *NodeAgent {
	hb := opts.HeartbeatInterval
	if hb <= 0 {
		hb = DefaultHeartbeatInterval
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
		exec = NewNodeExecutor(NodeExecutorConfig{
			EnabledCapabilities: opts.Config.Capabilities,
			WorkspaceRoot:       opts.WorkspaceRoot,
			LedgerPath:          opts.LedgerPath,
			ArtifactUploader:    uploader,
		})
	}
	tf := opts.TransportFactory
	if tf == nil {
		tf = func(cfg NodeConfig) (BridgeTransport, error) {
			return NewDirectWSTransport(cfg.Endpoint, cfg.DeviceToken, nil)
		}
	}
	sleepFn := opts.SleepFn
	if sleepFn == nil {
		sleepFn = defaultContextSleep
	}
	ver := opts.ShellVersion
	if ver == "" {
		ver = "0.1.0"
	}
	return &NodeAgent{
		cfg:               opts.Config,
		executor:          exec,
		transportFactory:  tf,
		heartbeatInterval: hb,
		reconnectBase:     base,
		reconnectMax:      maxDelay,
		shellVersion:      ver,
		sleepFn:           sleepFn,
		maxAttempts:       opts.MaxAttempts,
		pendingRPC:        make(map[string]chan rpcCallOutcome),
	}
}

// Executor returns the local NodeExecutor.
func (a *NodeAgent) Executor() *NodeExecutor {
	return a.executor
}

// LeaseEpoch returns the most recent lease_epoch issued by host.register.
func (a *NodeAgent) LeaseEpoch() int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.leaseEpoch
}

// IsRevoked reports whether the agent halted due to 4401 or 4403 auth rejection.
func (a *NodeAgent) IsRevoked() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.revoked
}

// FatalCloseCode returns the fatal close code (4401 or 4403) that stopped the agent.
func (a *NodeAgent) FatalCloseCode() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.fatalCloseCode
}

// RevokedReason returns the fatal close reason string.
func (a *NodeAgent) RevokedReason() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.revokedReason
}

// ConnectAttempts returns the total number of connection attempts performed.
func (a *NodeAgent) ConnectAttempts() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.connectAttempts
}

// ReconnectDelays returns a snapshot of recorded backoff wait durations.
func (a *NodeAgent) ReconnectDelays() []time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]time.Duration(nil), a.reconnectDelays...)
}

// Run executes the node agent lifecycle until ctx is canceled, maxAttempts is
// reached, or a fatal 4401/4403 auth rejection halts reconnection immediately.
// Returns exit code 0 on normal shutdown, 44 on 4401 revocation, and 43 on 4403/403.
func (a *NodeAgent) Run(ctx context.Context) (int, error) {
	a.executor.CleanupOrphans(ctx)
	defer func() {
		cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		a.executor.CancelAll(cancelCtx, "node_shutdown")
		cancel()
	}()

	backoffStep := 0
	for {
		if ctx.Err() != nil {
			return 0, nil
		}
		if a.maxAttempts > 0 && a.ConnectAttempts() >= a.maxAttempts {
			return 0, nil
		}

		registered, closeErr := a.runSingleSession(ctx)
		if ctx.Err() != nil {
			return 0, nil
		}
		if closeErr != nil && closeErr.IsFatalAuth() {
			return a.recordFatalAuthStop(closeErr)
		}
		if registered {
			backoffStep = 0
		}
		if a.maxAttempts > 0 && a.ConnectAttempts() >= a.maxAttempts {
			return 0, nil
		}

		delay := computeBackoffDelay(a.reconnectBase, a.reconnectMax, backoffStep)
		backoffStep++
		a.mu.Lock()
		a.reconnectDelays = append(a.reconnectDelays, delay)
		a.mu.Unlock()

		if err := a.sleepFn(ctx, delay); err != nil {
			return 0, nil
		}
	}
}

func (a *NodeAgent) recordFatalAuthStop(closeErr *BridgeCloseError) (int, error) {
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

func (a *NodeAgent) runSingleSession(ctx context.Context) (bool, *BridgeCloseError) {
	a.mu.Lock()
	a.connectAttempts++
	a.mu.Unlock()

	transport, err := a.transportFactory(a.cfg)
	if err != nil {
		return false, &BridgeCloseError{Code: 1006, Reason: err.Error()}
	}
	defer func() {
		a.failAllPendingRPC(errors.New("node transport disconnected"))
		a.mu.Lock()
		a.leaseEpoch = 0
		a.mu.Unlock()
		_ = transport.Close(constants.WSCloseNormal, "session_end")
	}()

	if err := transport.Connect(ctx); err != nil {
		return false, toBridgeCloseError(err)
	}
	return a.driveConnectedSession(ctx, transport)
}

func (a *NodeAgent) driveConnectedSession(ctx context.Context, transport BridgeTransport) (bool, *BridgeCloseError) {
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

func (a *NodeAgent) registerWithBrain(ctx context.Context, transport BridgeTransport) error {
	nodeOS, nodeArch := DetectNodeOSArch()
	rawRes, err := a.sendRPCRequest(ctx, transport, "host.register", RegisterParams{
		HostID:       a.cfg.HostID,
		DisplayName:  a.cfg.DisplayName,
		Capabilities: a.cfg.Capabilities,
		NodeKind:     NodeKindHeadlessNode,
		OS:           nodeOS,
		Arch:         nodeArch,
		Platform:     nodeOS,
		ShellVersion: a.shellVersion,
		Transport:    transport.TransportKind(),
	}, 15*time.Second)
	if err != nil {
		return err
	}
	var regRes RegisterResult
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

func (a *NodeAgent) heartbeatLoop(ctx context.Context, transport BridgeTransport) error {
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
		params, err := json.Marshal(HeartbeatParams{
			HostID:       a.cfg.HostID,
			LeaseEpoch:   epochPtr,
			Capabilities: a.cfg.Capabilities,
			ActiveJobs:   &activeJobs,
			At:           formatUTCISO(time.Now().UTC()),
		})
		if err != nil {
			return err
		}
		if err := a.sendJSON(ctx, transport, RPCFrame{
			JSONRPC: "2.0",
			Method:  "host.heartbeat",
			Params:  params,
		}); err != nil {
			return err
		}
	}
}

func (a *NodeAgent) sendUnregisterBestEffort(ctx context.Context, transport BridgeTransport) {
	if !transport.IsConnected() {
		return
	}
	epoch := a.LeaseEpoch()
	var epochPtr *int64
	if epoch > 0 {
		epochPtr = &epoch
	}
	params, err := json.Marshal(UnregisterParams{
		HostID:     a.cfg.HostID,
		LeaseEpoch: epochPtr,
		Reason:     "node_shutdown",
	})
	if err != nil {
		return
	}
	unregCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = a.sendJSON(unregCtx, transport, RPCFrame{
		JSONRPC: "2.0",
		Method:  "host.unregister",
		Params:  params,
	})
}
