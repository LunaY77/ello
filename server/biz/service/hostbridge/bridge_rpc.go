package hostbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

type ackResult struct {
	OK      bool   `json:"ok"`
	Ignored bool   `json:"ignored,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

func (b *Bridge) handleInboundFrame(ctx context.Context, bc *bridgeConn, raw []byte) {
	var frame RPCFrame
	if err := decodeStrictObject(raw, &frame); err != nil {
		return
	}
	if frame.Type == "ping" {
		_ = bc.sendJSON(ctx, RPCFrame{Type: "pong"})
		return
	}
	if frame.Type == "pong" || frame.JSONRPC != "2.0" {
		return
	}
	if frame.Method == "" {
		b.handleRPCResponse(bc, frame)
		return
	}
	b.dispatchInboundRequest(ctx, bc, frame)
}

func (b *Bridge) handleRPCResponse(bc *bridgeConn, frame RPCFrame) {
	reqID, ok := decodeRPCIDKey(frame.ID)
	if !ok {
		return
	}
	if frame.Error != nil {
		bc.resolvePending(reqID, rpcCallOutcome{err: frame.Error})
		return
	}
	bc.resolvePending(reqID, rpcCallOutcome{result: frame.Result})
}

func (b *Bridge) dispatchInboundRequest(ctx context.Context, bc *bridgeConn, frame RPCFrame) {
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
		err = &RPCError{Code: JSONRPCMethodNotFound, Message: fmt.Sprintf("unknown method %q", frame.Method)}
	}

	if !hasRPCID(frame.ID) {
		return
	}
	if err != nil {
		var rpcErr *RPCError
		if !errors.As(err, &rpcErr) {
			rpcErr = &RPCError{Code: JSONRPCInvalidParams, Message: err.Error()}
		}
		_ = bc.sendJSON(ctx, RPCFrame{JSONRPC: "2.0", ID: frame.ID, Error: rpcErr})
		return
	}
	encoded, mErr := json.Marshal(res)
	if mErr != nil {
		_ = bc.sendJSON(ctx, RPCFrame{
			JSONRPC: "2.0",
			ID:      frame.ID,
			Error:   &RPCError{Code: JSONRPCInternalError, Message: mErr.Error()},
		})
		return
	}
	_ = bc.sendJSON(ctx, RPCFrame{JSONRPC: "2.0", ID: frame.ID, Result: encoded})
}

func (b *Bridge) handleRegister(bc *bridgeConn, raw json.RawMessage) (RegisterResult, error) {
	var params RegisterParams
	if err := decodeStrictObject(raw, &params); err != nil {
		return RegisterResult{}, &RPCError{Code: JSONRPCInvalidParams, Message: err.Error()}
	}
	info, prevInfo, err := b.registry.Register(params, bc.peer)
	if err != nil {
		return RegisterResult{}, &RPCError{Code: JSONRPCInvalidParams, Message: err.Error()}
	}
	if prevInfo != nil && prevInfo.ConnectionID != bc.peer.ID() {
		reason := fmt.Sprintf("Execution host '%s' re-registered on lease epoch %d.", info.HostID, info.LeaseEpoch)
		b.failActiveExecs(info.HostID, prevInfo.ConnectionID, reason)
	}
	return RegisterResult{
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

func (b *Bridge) handleHeartbeat(bc *bridgeConn, raw json.RawMessage) (HeartbeatResult, error) {
	var params HeartbeatParams
	if err := decodeStrictObject(raw, &params); err != nil {
		return HeartbeatResult{}, &RPCError{Code: JSONRPCInvalidParams, Message: err.Error()}
	}
	info, accepted, err := b.registry.Heartbeat(params, bc.peer.ID())
	if err != nil {
		return HeartbeatResult{}, &RPCError{Code: JSONRPCInvalidParams, Message: err.Error()}
	}
	if !accepted {
		return HeartbeatResult{
			OK:      false,
			Ignored: true,
			Reason:  "stale_lease_epoch",
			HostID:  params.HostID,
		}, nil
	}
	return HeartbeatResult{
		OK:              true,
		HostID:          info.HostID,
		LeaseEpoch:      info.LeaseEpoch,
		LastHeartbeatAt: info.LastHeartbeatAt,
	}, nil
}

func (b *Bridge) handleUnregister(bc *bridgeConn, raw json.RawMessage) (UnregisterResult, error) {
	var params UnregisterParams
	if err := decodeStrictObject(raw, &params); err != nil {
		return UnregisterResult{}, &RPCError{Code: JSONRPCInvalidParams, Message: err.Error()}
	}
	removed, ok := b.registry.Unregister(params.HostID, params.LeaseEpoch, bc.peer.ID())
	if !ok {
		return UnregisterResult{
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
	return UnregisterResult{
		OK:         true,
		HostID:     params.HostID,
		LeaseEpoch: removed.LeaseEpoch,
	}, nil
}

func (b *Bridge) handleBrowserEvent(ctx context.Context, raw json.RawMessage) (ackResult, error) {
	var params BrowserEventParams
	if err := decodeStrictObject(raw, &params); err != nil {
		return ackResult{}, &RPCError{Code: JSONRPCInvalidParams, Message: err.Error()}
	}
	if strings.TrimSpace(params.Event) == "" {
		return ackResult{}, &RPCError{Code: JSONRPCInvalidParams, Message: "browser.event requires non-empty event"}
	}
	if len(params.Payload) > 0 {
		if err := validateOptionalMetadataObject(params.Payload); err != nil {
			return ackResult{}, &RPCError{Code: JSONRPCInvalidParams, Message: err.Error()}
		}
	}
	if b.onHostEvent != nil {
		if err := b.onHostEvent(ctx, params.Event, params.Payload); err != nil {
			return ackResult{}, err
		}
	}
	return ackResult{OK: true}, nil
}

func hasRPCID(raw json.RawMessage) bool {
	_, ok := decodeRPCIDKey(raw)
	return ok
}

func decodeRPCIDKey(raw json.RawMessage) (string, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "", false
	}
	var strID string
	if err := json.Unmarshal([]byte(trimmed), &strID); err == nil {
		return "s:" + strID, true
	}
	var numID int64
	if err := json.Unmarshal([]byte(trimmed), &numID); err == nil {
		return "n:" + strconv.FormatInt(numID, 10), true
	}
	return "", false
}
