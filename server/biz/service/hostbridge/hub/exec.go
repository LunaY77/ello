package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Hard ceilings for in-memory remote execution output buffering so a chatty
// remote process can never exhaust control-plane RAM.
const (
	DefaultMaxExecStreamBytes = 1 * 1024 * 1024 // 1 MiB per stdout / stderr buffer
	DefaultMaxExecChunks      = 4096            // maximum retained ExecChunkParams records
	execOutputTruncatedMarker = "\n...[output truncated]"
)

// ExecRequest describes a server-initiated remote execution call on a host.
type ExecRequest struct {
	HostID         string
	Capability     protocol.Capability
	Action         string
	Args           protocol.ExecArgs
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

// activeExecCall tracks the streaming state machine of one in-flight remote
// execution registered in Bridge.activeExecs.
//
// Concurrency and protocol invariants:
//   - Immutable routing metadata (callID, hostID, connectionID, leaseEpoch, ...)
//     is fixed before insertion into Bridge.activeExecs.
//   - mu guards chunks, stdout, stderr, truncation counters, lastSeq, and done.
//     Bridge.mu is never held while acquiring activeExecCall.mu.
//   - stdout, stderr, and chunks are strictly bounded by maxStreamBytes,
//     maxChunksBytes (= 2*maxStreamBytes), and maxChunks so unbounded remote
//     output never causes OOM; overflow sets truncated flags, records dropped
//     bytes, and appends a single truncation marker per truncated stream.
//   - resolve settles the execution at most once (guarded by done) and sends on
//     buffered doneCh (capacity 1) without holding mu, so concurrent finish,
//     timeout, and disconnect paths never block or deadlock.
//   - lastSeq enforces strictly increasing sequence numbers per call to drop
//     duplicate or out-of-order chunks.
type activeExecCall struct {
	callID         string
	hostID         string
	connectionID   string
	leaseEpoch     int64
	capability     protocol.Capability
	action         string
	sessionID      string
	runID          string
	harness        string
	onChunk        ExecChunkHook
	maxStreamBytes int
	maxChunksBytes int
	maxChunks      int

	mu              sync.Mutex
	chunks          []protocol.ExecChunkParams
	chunkBytes      int
	chunksTruncated bool
	stdout          strings.Builder
	stderr          strings.Builder
	stdoutTruncated bool
	stderrTruncated bool
	truncatedBytes  int64
	lastSeq         int
	done            bool
	doneCh          chan execWaitResult
}

type execWaitResult struct {
	outcome *protocol.ExecOutcome
	err     error
}

type execOutputSnapshot struct {
	chunks         []protocol.ExecChunkParams
	stdout         string
	stderr         string
	truncated      bool
	truncatedBytes int64
}

func (a *activeExecCall) resolve(res execWaitResult) bool {
	a.mu.Lock()
	if a.done {
		a.mu.Unlock()
		return false
	}
	a.done = true
	a.mu.Unlock()
	a.doneCh <- res
	return true
}

func (a *activeExecCall) appendChunkLocked(chunk protocol.ExecChunkParams) {
	// 1. Bound per-stream stdout / stderr accumulation.
	switch chunk.Stream {
	case protocol.ExecStreamStdout:
		a.appendStreamLocked(&a.stdout, &a.stdoutTruncated, chunk.Data)
	case protocol.ExecStreamStderr:
		a.appendStreamLocked(&a.stderr, &a.stderrTruncated, chunk.Data)
	}

	// 2. Bound retained chunks slice by count and aggregate payload bytes.
	if a.chunksTruncated {
		return
	}
	if len(a.chunks) >= a.maxChunks {
		a.chunksTruncated = true
		return
	}
	remaining := a.maxChunksBytes - a.chunkBytes
	if remaining <= 0 {
		a.chunksTruncated = true
		return
	}
	if len(chunk.Data) <= remaining {
		a.chunks = append(a.chunks, chunk)
		a.chunkBytes += len(chunk.Data)
		return
	}
	clipped := truncateUTF8Bytes(chunk.Data, remaining)
	if len(clipped) > 0 {
		chunk.Data = clipped
		a.chunks = append(a.chunks, chunk)
		a.chunkBytes += len(clipped)
	}
	a.chunksTruncated = true
}

func (a *activeExecCall) appendStreamLocked(buf *strings.Builder, truncated *bool, data string) {
	if len(data) == 0 {
		return
	}
	if *truncated {
		a.truncatedBytes += int64(len(data))
		return
	}
	remaining := a.maxStreamBytes - buf.Len()
	if len(data) <= remaining {
		buf.WriteString(data)
		return
	}
	clipped := truncateUTF8Bytes(data, remaining)
	if len(clipped) > 0 {
		buf.WriteString(clipped)
	}
	a.truncatedBytes += int64(len(data) - len(clipped))
	*truncated = true
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) == 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func (a *activeExecCall) snapshotOutput() execOutputSnapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	chunks := make([]protocol.ExecChunkParams, len(a.chunks))
	copy(chunks, a.chunks)
	stdout := a.stdout.String()
	if a.stdoutTruncated {
		stdout += execOutputTruncatedMarker
	}
	stderr := a.stderr.String()
	if a.stderrTruncated {
		stderr += execOutputTruncatedMarker
	}
	return execOutputSnapshot{
		chunks:         chunks,
		stdout:         stdout,
		stderr:         stderr,
		truncated:      a.stdoutTruncated || a.stderrTruncated || a.chunksTruncated,
		truncatedBytes: a.truncatedBytes,
	}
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
		return nil, errno.HostUnavailable.
			WithMessage(fmt.Sprintf("Execution host '%s' is offline or heartbeat expired.", hostID)).
			WithDetails(map[string]string{"host_id": hostID, "method": method})
	}
	bc, exists := b.lookupBridgeConn(info.ConnectionID)
	if !exists {
		b.evictHostAtomically(hostID, fmt.Sprintf("Execution host '%s' connection is closed.", hostID))
		return nil, errno.HostUnavailable.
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

	if err := bc.sendJSON(ctx, protocol.RPCFrame{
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
	return &protocol.HostDisconnectedError{Message: reason, HostID: hostID, Method: method}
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
		if outcome.Err != nil {
			var discErr *protocol.HostDisconnectedError
			if errors.As(outcome.Err, &discErr) {
				b.evictHostAtomically(hostID, discErr.Error())
				return nil, &protocol.HostDisconnectedError{Message: discErr.Error(), HostID: hostID, Method: method}
			}
			return nil, outcome.Err
		}
		return outcome.Result, nil
	case <-bc.closedCh:
		reason := fmt.Sprintf("Execution host '%s' connection closed during RPC '%s'.", hostID, method)
		b.evictHostAtomically(hostID, reason)
		return nil, &protocol.HostDisconnectedError{Message: reason, HostID: hostID, Method: method}
	case <-timer.C:
		return nil, errno.HostUnavailable.
			WithMessage(fmt.Sprintf("Execution host '%s' RPC '%s' timed out.", hostID, method)).
			WithDetails(map[string]string{"host_id": hostID, "method": method, "reason": "timeout"})
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// CallCapableHost resolves an online host advertising capability and executes method.
func (b *Bridge) CallCapableHost(
	ctx context.Context,
	capability protocol.Capability,
	method string,
	params any,
	preferredHostID string,
	timeout time.Duration,
) (protocol.HostInfo, json.RawMessage, error) {
	info, _, ok := b.registry.FindCapableHost(capability, preferredHostID, preferredHostID != "")
	if !ok {
		return protocol.HostInfo{}, nil, errno.HostUnavailable.
			WithMessage(fmt.Sprintf("No online execution host advertises capability '%s'.", capability)).
			WithDetails(map[string]string{"required_capability": string(capability), "method": method})
	}
	res, err := b.CallHost(ctx, info.HostID, method, params, timeout)
	if err != nil {
		return protocol.HostInfo{}, nil, err
	}
	return info, res, nil
}

// ExecOnHost dispatches a validated host.exec.start call, streams redacted
// chunks, and awaits host.exec.finish (or cancels cleanly on timeout).
//
// Active-call registration happens BEFORE sending host.exec.start so early
// streaming chunks or fast completion notifications arriving before the
// host.exec.start response are never lost.
func (b *Bridge) ExecOnHost(ctx context.Context, req ExecRequest) (*protocol.ExecOutcome, error) {
	startParams, timeout := normalizeExecRequest(req)
	if err := protocol.ValidateExecPolicy(startParams); err != nil {
		return nil, errno.InvalidRequest.WithMessage(err.Error())
	}

	info, _, ok := b.registry.GetConnection(req.HostID)
	if !ok {
		b.evictHostAtomically(req.HostID, fmt.Sprintf("Execution host '%s' is offline.", req.HostID))
		return nil, errno.HostUnavailable.
			WithMessage(fmt.Sprintf("Execution host '%s' is offline or heartbeat expired.", req.HostID)).
			WithDetails(map[string]string{"host_id": req.HostID})
	}
	if !info.HasCapability(req.Capability) {
		return nil, errno.HostUnavailable.
			WithMessage(fmt.Sprintf("Execution host '%s' does not advertise capability '%s'.", req.HostID, req.Capability)).
			WithDetails(map[string]string{"host_id": req.HostID, "required_capability": string(req.Capability)})
	}

	maxStreamBytes := b.maxExecStreamBytes
	if maxStreamBytes <= 0 {
		maxStreamBytes = DefaultMaxExecStreamBytes
	}
	active := &activeExecCall{
		callID:         startParams.CallID,
		hostID:         info.HostID,
		connectionID:   info.ConnectionID,
		leaseEpoch:     info.LeaseEpoch,
		capability:     startParams.Capability,
		action:         startParams.Action,
		sessionID:      req.SessionID,
		runID:          req.RunID,
		harness:        req.Harness,
		onChunk:        req.OnChunk,
		maxStreamBytes: maxStreamBytes,
		maxChunksBytes: maxStreamBytes * 2,
		maxChunks:      DefaultMaxExecChunks,
		doneCh:         make(chan execWaitResult, 1),
	}
	b.registerActiveExec(active)
	b.registry.AdjustActiveJobs(info.HostID, 1, info.LeaseEpoch)

	startRPCTimeout := min(b.cfg.RPCTimeout, timeout)
	rawStart, err := b.CallHost(ctx, info.HostID, "host.exec.start", startParams, startRPCTimeout)
	if err != nil {
		b.popActiveExecAndDecrement(active.callID)
		return nil, err
	}
	var startRes protocol.ExecStartResult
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
		snap := active.snapshotOutput()
		return &protocol.ExecOutcome{
			CallID:          active.callID,
			HostID:          info.HostID,
			LeaseEpoch:      info.LeaseEpoch,
			Status:          protocol.ExecStatusTimeout,
			Chunks:          snap.chunks,
			Stdout:          snap.stdout,
			Stderr:          snap.stderr,
			OutputTruncated: snap.truncated,
			TruncatedBytes:  snap.truncatedBytes,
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
func (b *Bridge) CancelExec(ctx context.Context, hostID, callID, reason string) (*protocol.ExecCancelResult, error) {
	if reason == "" {
		reason = "cancelled"
	}
	raw, err := b.CallHost(ctx, hostID, "host.exec.cancel", protocol.ExecCancelParams{
		CallID: callID,
		Reason: reason,
	}, b.cfg.RPCTimeout)
	if err != nil {
		return nil, err
	}
	var res protocol.ExecCancelResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("decode host.exec.cancel result: %w", err)
	}
	return &res, nil
}

// handleExecChunk validates lease-epoch fencing and sequence monotonicity for
// an inbound host.exec.chunk frame, redacts secret material, appends to the
// call's bounded output buffers, and forwards the chunk to SSE/hook listeners.
func (b *Bridge) handleExecChunk(ctx context.Context, bc *bridgeConn, raw json.RawMessage) (ackResult, error) {
	var params protocol.ExecChunkParams
	if err := protocol.DecodeStrictObject(raw, &params); err != nil {
		return ackResult{}, &protocol.RPCError{Code: protocol.JSONRPCInvalidParams, Message: err.Error()}
	}
	if err := params.Validate(); err != nil {
		return ackResult{}, &protocol.RPCError{Code: protocol.JSONRPCInvalidParams, Message: err.Error()}
	}

	active, ignoreReason := b.resolveActiveExecForLease(params.CallID, params.LeaseEpoch, bc.peer.ID())
	if active == nil {
		return ackResult{OK: false, Ignored: true, Reason: ignoreReason}, nil
	}

	safeData := b.redactor.RedactText(params.Data)
	safeChunk := params
	safeChunk.Data = safeData

	active.mu.Lock()
	if active.done || safeChunk.Seq <= active.lastSeq {
		active.mu.Unlock()
		return ackResult{OK: false, Ignored: true, Reason: "duplicate_seq"}, nil
	}
	active.lastSeq = safeChunk.Seq
	active.appendChunkLocked(safeChunk)
	active.mu.Unlock()

	if b.publisher != nil && active.sessionID != "" {
		b.publisher.PublishToolDelta(ToolDeltaEvent{
			SessionID:  active.sessionID,
			RunID:      active.runID,
			Harness:    active.harness,
			CallID:     active.callID,
			HostID:     active.hostID,
			LeaseEpoch: active.leaseEpoch,
			Capability: active.capability,
			Action:     active.action,
			Seq:        safeChunk.Seq,
			Stream:     safeChunk.Stream,
			Data:       safeChunk.Data,
		})
	}
	if active.onChunk != nil {
		active.onChunk(ctx, safeChunk)
	}
	return ackResult{OK: true}, nil
}

// handleExecFinish validates lease-epoch fencing, atomically pops the call from
// Bridge.activeExecs (decrementing active_jobs once), redacts the JSON result,
// and resolves the waiting ExecOnHost caller.
func (b *Bridge) handleExecFinish(bc *bridgeConn, raw json.RawMessage) (ackResult, error) {
	var params protocol.ExecFinishParams
	if err := protocol.DecodeStrictObject(raw, &params); err != nil {
		return ackResult{}, &protocol.RPCError{Code: protocol.JSONRPCInvalidParams, Message: err.Error()}
	}
	if err := params.Validate(); err != nil {
		return ackResult{}, &protocol.RPCError{Code: protocol.JSONRPCInvalidParams, Message: err.Error()}
	}

	active, ignoreReason := b.resolveActiveExecForLease(params.CallID, params.LeaseEpoch, bc.peer.ID())
	if active == nil {
		return ackResult{OK: false, Ignored: true, Reason: ignoreReason}, nil
	}
	popped := b.popActiveExecAndDecrement(params.CallID)
	if popped == nil {
		return ackResult{OK: false, Ignored: true, Reason: "unknown_or_finished_call"}, nil
	}

	snap := popped.snapshotOutput()
	outcome := &protocol.ExecOutcome{
		CallID:          popped.callID,
		HostID:          popped.hostID,
		LeaseEpoch:      popped.leaseEpoch,
		Status:          params.Status,
		ExitCode:        params.ExitCode,
		Result:          b.redactRawJSON(params.Result),
		Artifacts:       params.Artifacts,
		DurationMs:      params.DurationMs,
		Chunks:          snap.chunks,
		Stdout:          snap.stdout,
		Stderr:          snap.stderr,
		OutputTruncated: snap.truncated,
		TruncatedBytes:  snap.truncatedBytes,
	}
	popped.resolve(execWaitResult{outcome: outcome})
	return ackResult{OK: true}, nil
}

func (b *Bridge) registerActiveExec(active *activeExecCall) {
	b.mu.Lock()
	b.activeExecs[active.callID] = active
	b.mu.Unlock()
}

// popActiveExecAndDecrement atomically removes callID and decrements active_jobs
// ONLY when callID was actually present, preventing double decrements between
// concurrent timeouts, disconnects, and host.exec.finish arrivals.
func (b *Bridge) popActiveExecAndDecrement(callID string) *activeExecCall {
	b.mu.Lock()
	active, ok := b.activeExecs[callID]
	if ok {
		delete(b.activeExecs, callID)
	}
	b.mu.Unlock()
	if ok && active != nil {
		b.registry.AdjustActiveJobs(active.hostID, -1, active.leaseEpoch)
		return active
	}
	return nil
}

// resolveActiveExecForLease fences inbound streaming/completion frames against
// both the call's bound connection/lease and the registry's currently live lease
// so frames from a superseded WebSocket cannot corrupt an active execution.
func (b *Bridge) resolveActiveExecForLease(callID string, leaseEpoch int64, connID string) (*activeExecCall, string) {
	b.mu.Lock()
	active, ok := b.activeExecs[callID]
	b.mu.Unlock()
	if !ok || active == nil {
		return nil, "unknown_or_finished_call"
	}
	if active.connectionID != connID || active.leaseEpoch != leaseEpoch {
		return nil, "stale_lease_epoch"
	}
	if !b.registry.IsCurrentLease(active.hostID, leaseEpoch, connID) {
		return nil, "stale_lease_epoch"
	}
	return active, ""
}

func (b *Bridge) failActiveExecs(hostID, connID, reason string) int {
	b.mu.Lock()
	var matched []*activeExecCall
	for id, active := range b.activeExecs {
		if connID != "" && active.connectionID != connID {
			continue
		}
		if hostID != "" && active.hostID != hostID {
			continue
		}
		delete(b.activeExecs, id)
		matched = append(matched, active)
	}
	b.mu.Unlock()

	failed := 0
	for _, active := range matched {
		b.registry.AdjustActiveJobs(active.hostID, -1, active.leaseEpoch)
		snap := active.snapshotOutput()
		discErr := &protocol.HostDisconnectedError{
			Message:          reason,
			HostID:           active.hostID,
			CallID:           active.callID,
			PartialChunks:    snap.chunks,
			PartialStdout:    snap.stdout,
			PartialStderr:    snap.stderr,
			PartialTruncated: snap.truncated,
		}
		if active.resolve(execWaitResult{err: discErr}) {
			failed++
		}
	}
	return failed
}

// evictHostAtomically unregisters a stale or disconnected host, fails all its
// in-flight executions, and closes the underlying connection cleanly.
func (b *Bridge) evictHostAtomically(hostID, reason string) {
	info, peer, hadEntry := b.registry.GetEntryIncludingStale(hostID)
	connID := ""
	if hadEntry {
		connID = info.ConnectionID
		epoch := info.LeaseEpoch
		b.registry.Unregister(hostID, &epoch, connID)
	}
	b.failActiveExecs(hostID, connID, reason)
	if connID != "" {
		if bc := b.detachBridgeConn(connID); bc != nil {
			bc.markClosed(reason)
			_ = bc.peer.Close(constants.WSCloseGoingAway, "host_evicted")
			return
		}
	}
	if peer != nil {
		_ = peer.Close(constants.WSCloseGoingAway, "host_evicted")
	}
}

func (b *Bridge) redactRawJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return json.RawMessage(strconv.Quote(b.redactor.RedactText(string(raw))))
	}
	scrubbed := b.redactor.RedactValue(parsed, nil, nil)
	encoded, err := json.Marshal(scrubbed)
	if err != nil {
		return nil
	}
	return encoded
}

func normalizeExecRequest(req ExecRequest) (protocol.ExecStartParams, time.Duration) {
	callID := strings.TrimSpace(req.CallID)
	if callID == "" {
		callID = "exec_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	}
	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if idemKey == "" {
		idemKey = callID
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	var envCopy map[string]string
	if len(req.EnvOverrides) > 0 {
		envCopy = make(map[string]string, len(req.EnvOverrides))
		for k, v := range req.EnvOverrides {
			envCopy[k] = v
		}
	}
	return protocol.ExecStartParams{
		CallID:         callID,
		IdempotencyKey: idemKey,
		Capability:     req.Capability,
		Action:         req.Action,
		Args:           req.Args,
		Cwd:            req.Cwd,
		EnvOverrides:   envCopy,
		TimeoutSec:     timeout.Seconds(),
		Stream:         req.Stream,
		MaxInlineBytes: req.MaxInlineBytes,
	}, timeout
}
