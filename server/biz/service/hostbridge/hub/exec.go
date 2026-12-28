package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// CallHost invokes a JSON-RPC 2.0 method on hostID.
// When hostID is stale or disconnected, CallHost atomically unregisters the
// host and closes the stale connection.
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

// evictHostAtomically unregisters a stale or disconnected host and closes the
// underlying connection cleanly.
func (b *Bridge) evictHostAtomically(hostID, reason string) {
	info, peer, hadEntry := b.registry.GetEntryIncludingStale(hostID)
	connID := ""
	if hadEntry {
		connID = info.ConnectionID
		epoch := info.LeaseEpoch
		b.registry.Unregister(hostID, &epoch, connID)
	}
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
