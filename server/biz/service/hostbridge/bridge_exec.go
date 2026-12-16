package hostbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// ExecRequest describes a server-initiated remote execution call on a host.
type ExecRequest struct {
	HostID         string
	Capability     Capability
	Action         string
	Args           ExecArgs
	CallID         string
	IdempotencyKey string
	Cwd            string
	EnvOverrides   map[string]string
	Timeout        time.Duration
	Stream         *bool
	MaxInlineBytes *int
	SessionID      string
	RunID          string
	Harness        string
	OnChunk        ExecChunkHook
}

// CallHost invokes a JSON-RPC 2.0 method on hostID.
// When hostID is stale or disconnected, CallHost atomically unregisters the
// host, fails all its in-flight executions, and closes the stale connection.
// A per-RPC context cancellation or timeout NEVER evicts a healthy online host.
func (b *Bridge) CallHost(
	ctx context.Context,
	hostID string,
	method string,
	params any,
	timeout time.Duration,
) (json.RawMessage, error) {
	info, peer, ok := b.registry.GetConnection(hostID)
	if !ok || peer == nil || peer.IsClosed() {
		b.evictHostAtomically(hostID, fmt.Sprintf("Execution host '%s' is offline or heartbeat expired.", hostID))
		return nil, errno.DesktopHostUnavailable.
			WithMessage(fmt.Sprintf("Execution host '%s' is offline or heartbeat expired.", hostID)).
			WithDetails(map[string]string{"host_id": hostID, "method": method})
	}
	bc, exists := b.lookupBridgeConn(info.ConnectionID)
	if !exists {
		b.evictHostAtomically(hostID, fmt.Sprintf("Execution host '%s' connection is closed.", hostID))
		return nil, errno.DesktopHostUnavailable.
			WithMessage(fmt.Sprintf("Execution host '%s' connection is closed.", hostID)).
			WithDetails(map[string]string{"host_id": hostID, "method": method})
	}

	effectiveTimeout := timeout
	if effectiveTimeout <= 0 {
		effectiveTimeout = b.cfg.RPCTimeout
	}

	reqIDStr := "srv_" + strconv.FormatUint(b.rpcSeq.Add(1), 10)
	reqIDJSON, _ := json.Marshal(reqIDStr)
	reqKey := "s:" + reqIDStr

	var rawParams json.RawMessage
	if params != nil {
		encoded, err := json.Marshal(params)
		if err != nil {
			return nil, fmt.Errorf("marshal rpc params: %w", err)
		}
		rawParams = encoded
	}

	pending := bc.registerPending(reqKey)
	defer bc.removePending(reqKey)

	if err := bc.sendJSON(ctx, RPCFrame{
		JSONRPC: "2.0",
		ID:      reqIDJSON,
		Method:  method,
		Params:  rawParams,
	}); err != nil {
		return nil, b.handleSendRPCError(ctx, bc, hostID, method, err)
	}

	return b.waitForRPCResponse(ctx, bc, pending, hostID, method, effectiveTimeout)
}

func (b *Bridge) handleSendRPCError(
	ctx context.Context,
	bc *bridgeConn,
	hostID string,
	method string,
	err error,
) error {
	// Distinguish caller context cancellation from a dead transport socket:
	// never evict a healthy host simply because the caller canceled ctx.
	if (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) && ctx.Err() != nil && !bc.peer.IsClosed() {
		return ctx.Err()
	}
	reason := fmt.Sprintf("Execution host '%s' disconnected during RPC '%s'.", hostID, method)
	b.evictHostAtomically(hostID, reason)
	return &HostDisconnectedError{Message: reason, HostID: hostID, Method: method}
}

func (b *Bridge) waitForRPCResponse(
	ctx context.Context,
	bc *bridgeConn,
	pending *pendingRPCCall,
	hostID string,
	method string,
	effectiveTimeout time.Duration,
) (json.RawMessage, error) {
	timer := time.NewTimer(effectiveTimeout)
	defer timer.Stop()

	select {
	case outcome := <-pending.resultCh:
		if outcome.err != nil {
			var discErr *HostDisconnectedError
			if errors.As(outcome.err, &discErr) {
				b.evictHostAtomically(hostID, discErr.Error())
				return nil, &HostDisconnectedError{Message: discErr.Error(), HostID: hostID, Method: method}
			}
			return nil, outcome.err
		}
		return outcome.result, nil
	case <-bc.closedCh:
		reason := fmt.Sprintf("Execution host '%s' connection closed during RPC '%s'.", hostID, method)
		b.evictHostAtomically(hostID, reason)
		return nil, &HostDisconnectedError{Message: reason, HostID: hostID, Method: method}
	case <-timer.C:
		return nil, errno.DesktopHostUnavailable.
			WithMessage(fmt.Sprintf("Execution host '%s' RPC '%s' timed out.", hostID, method)).
			WithDetails(map[string]string{"host_id": hostID, "method": method, "reason": "timeout"})
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// CallCapableHost resolves an online host advertising capability and executes method.
func (b *Bridge) CallCapableHost(
	ctx context.Context,
	capability Capability,
	method string,
	params any,
	preferredHostID string,
	timeout time.Duration,
) (HostInfo, json.RawMessage, error) {
	info, _, ok := b.registry.FindCapableHost(capability, preferredHostID, preferredHostID != "")
	if !ok {
		return HostInfo{}, nil, errno.DesktopHostUnavailable.
			WithMessage(fmt.Sprintf("No online execution host advertises capability '%s'.", capability)).
			WithDetails(map[string]string{"required_capability": string(capability), "method": method})
	}
	res, err := b.CallHost(ctx, info.HostID, method, params, timeout)
	if err != nil {
		return HostInfo{}, nil, err
	}
	return info, res, nil
}

// ExecOnHost dispatches a validated host.exec.start call, streams redacted
// chunks, and awaits host.exec.finish (or cancels cleanly on timeout).
func (b *Bridge) ExecOnHost(ctx context.Context, req ExecRequest) (*ExecOutcome, error) {
	startParams, timeout := normalizeExecRequest(req)
	if err := ValidateExecPolicy(startParams); err != nil {
		return nil, errno.InvalidRequest.WithMessage(err.Error())
	}

	info, _, ok := b.registry.GetConnection(req.HostID)
	if !ok {
		b.evictHostAtomically(req.HostID, fmt.Sprintf("Execution host '%s' is offline.", req.HostID))
		return nil, errno.DesktopHostUnavailable.
			WithMessage(fmt.Sprintf("Execution host '%s' is offline or heartbeat expired.", req.HostID)).
			WithDetails(map[string]string{"host_id": req.HostID})
	}
	if !info.HasCapability(req.Capability) {
		return nil, errno.DesktopHostUnavailable.
			WithMessage(fmt.Sprintf("Execution host '%s' does not advertise capability '%s'.", req.HostID, req.Capability)).
			WithDetails(map[string]string{"host_id": req.HostID, "required_capability": string(req.Capability)})
	}

	active := &activeExecCall{
		callID:       startParams.CallID,
		hostID:       info.HostID,
		connectionID: info.ConnectionID,
		leaseEpoch:   info.LeaseEpoch,
		capability:   startParams.Capability,
		action:       startParams.Action,
		sessionID:    req.SessionID,
		runID:        req.RunID,
		harness:      req.Harness,
		onChunk:      req.OnChunk,
		doneCh:       make(chan execWaitResult, 1),
	}
	b.registerActiveExec(active)
	b.registry.AdjustActiveJobs(info.HostID, 1, info.LeaseEpoch)

	startRPCTimeout := min(b.cfg.RPCTimeout, timeout)
	rawStart, err := b.CallHost(ctx, info.HostID, "host.exec.start", startParams, startRPCTimeout)
	if err != nil {
		b.popActiveExecAndDecrement(active.callID)
		return nil, err
	}
	var startRes ExecStartResult
	if err := json.Unmarshal(rawStart, &startRes); err != nil {
		b.popActiveExecAndDecrement(active.callID)
		return nil, fmt.Errorf("decode host.exec.start result: %w", err)
	}
	if !startRes.Accepted {
		b.popActiveExecAndDecrement(active.callID)
		return nil, fmt.Errorf("host %q rejected host.exec.start for call %q", info.HostID, active.callID)
	}

	waitTimer := time.NewTimer(timeout + 5*time.Second)
	defer waitTimer.Stop()

	select {
	case res := <-active.doneCh:
		return res.outcome, res.err
	case <-waitTimer.C:
		cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_, _ = b.CancelExec(cancelCtx, info.HostID, active.callID, "brain_timeout")
		cancel()
		b.popActiveExecAndDecrement(active.callID)
		chunks, stdout, stderr := active.snapshotOutput()
		return &ExecOutcome{
			CallID:     active.callID,
			HostID:     info.HostID,
			LeaseEpoch: info.LeaseEpoch,
			Status:     ExecStatusTimeout,
			Chunks:     chunks,
			Stdout:     stdout,
			Stderr:     stderr,
		}, nil
	case <-ctx.Done():
		cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_, _ = b.CancelExec(cancelCtx, info.HostID, active.callID, "caller_cancelled")
		cancel()
		b.popActiveExecAndDecrement(active.callID)
		return nil, ctx.Err()
	}
}

// CancelExec sends an idempotent host.exec.cancel RPC to hostID.
func (b *Bridge) CancelExec(ctx context.Context, hostID, callID, reason string) (*ExecCancelResult, error) {
	if reason == "" {
		reason = "cancelled"
	}
	raw, err := b.CallHost(ctx, hostID, "host.exec.cancel", ExecCancelParams{
		CallID: callID,
		Reason: reason,
	}, b.cfg.RPCTimeout)
	if err != nil {
		return nil, err
	}
	var res ExecCancelResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("decode host.exec.cancel result: %w", err)
	}
	return &res, nil
}
