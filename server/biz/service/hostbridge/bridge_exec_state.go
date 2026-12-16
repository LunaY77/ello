package hostbridge

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/LunaY77/ello/server/pkg/constants"
)

type activeExecCall struct {
	callID       string
	hostID       string
	connectionID string
	leaseEpoch   int64
	capability   Capability
	action       string
	sessionID    string
	runID        string
	harness      string
	onChunk      ExecChunkHook

	mu      sync.Mutex
	chunks  []ExecChunkParams
	stdout  strings.Builder
	stderr  strings.Builder
	lastSeq int
	done    bool
	doneCh  chan execWaitResult
}

type execWaitResult struct {
	outcome *ExecOutcome
	err     error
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

func (a *activeExecCall) snapshotOutput() ([]ExecChunkParams, string, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	chunks := make([]ExecChunkParams, len(a.chunks))
	copy(chunks, a.chunks)
	return chunks, a.stdout.String(), a.stderr.String()
}

func (b *Bridge) handleExecChunk(ctx context.Context, bc *bridgeConn, raw json.RawMessage) (ackResult, error) {
	var params ExecChunkParams
	if err := decodeStrictObject(raw, &params); err != nil {
		return ackResult{}, &RPCError{Code: JSONRPCInvalidParams, Message: err.Error()}
	}
	if err := params.Validate(); err != nil {
		return ackResult{}, &RPCError{Code: JSONRPCInvalidParams, Message: err.Error()}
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
	active.chunks = append(active.chunks, safeChunk)
	switch safeChunk.Stream {
	case ExecStreamStdout:
		active.stdout.WriteString(safeData)
	case ExecStreamStderr:
		active.stderr.WriteString(safeData)
	}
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

func (b *Bridge) handleExecFinish(bc *bridgeConn, raw json.RawMessage) (ackResult, error) {
	var params ExecFinishParams
	if err := decodeStrictObject(raw, &params); err != nil {
		return ackResult{}, &RPCError{Code: JSONRPCInvalidParams, Message: err.Error()}
	}
	if err := params.Validate(); err != nil {
		return ackResult{}, &RPCError{Code: JSONRPCInvalidParams, Message: err.Error()}
	}

	active, ignoreReason := b.resolveActiveExecForLease(params.CallID, params.LeaseEpoch, bc.peer.ID())
	if active == nil {
		return ackResult{OK: false, Ignored: true, Reason: ignoreReason}, nil
	}
	popped := b.popActiveExecAndDecrement(params.CallID)
	if popped == nil {
		return ackResult{OK: false, Ignored: true, Reason: "unknown_or_finished_call"}, nil
	}

	chunks, stdout, stderr := popped.snapshotOutput()
	outcome := &ExecOutcome{
		CallID:     popped.callID,
		HostID:     popped.hostID,
		LeaseEpoch: popped.leaseEpoch,
		Status:     params.Status,
		ExitCode:   params.ExitCode,
		Result:     b.redactRawJSON(params.Result),
		Artifacts:  params.Artifacts,
		DurationMs: params.DurationMs,
		Chunks:     chunks,
		Stdout:     stdout,
		Stderr:     stderr,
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
// concurrent timeouts and host.exec.finish arrivals.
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
		chunks, stdout, stderr := active.snapshotOutput()
		discErr := &HostDisconnectedError{
			Message:       reason,
			HostID:        active.hostID,
			CallID:        active.callID,
			PartialChunks: chunks,
			PartialStdout: stdout,
			PartialStderr: stderr,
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

func normalizeExecRequest(req ExecRequest) (ExecStartParams, time.Duration) {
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
	return ExecStartParams{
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
