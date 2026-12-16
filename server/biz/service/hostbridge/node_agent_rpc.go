package hostbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

func (a *NodeAgent) readTransportLoop(ctx context.Context, transport BridgeTransport) error {
	for {
		raw, err := transport.ReceiveText(ctx)
		if err != nil {
			return err
		}
		a.handleInboundFrame(ctx, transport, raw)
	}
}

func (a *NodeAgent) handleInboundFrame(ctx context.Context, transport BridgeTransport, raw []byte) {
	var frame RPCFrame
	if err := decodeStrictObject(raw, &frame); err != nil {
		return
	}
	if frame.Type == "ping" {
		_ = a.sendJSON(ctx, transport, RPCFrame{Type: "pong"})
		return
	}
	if frame.Type == "pong" || frame.JSONRPC != "2.0" {
		return
	}
	if frame.Method == "" {
		a.resolvePendingRPC(frame)
		return
	}
	a.handleInboundRPC(ctx, transport, frame)
}

func (a *NodeAgent) handleInboundRPC(ctx context.Context, transport BridgeTransport, frame RPCFrame) {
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
		err = &RPCError{Code: JSONRPCMethodNotFound, Message: fmt.Sprintf("unknown node RPC method %q", frame.Method)}
	}

	if !hasRPCID(frame.ID) {
		return
	}
	if err != nil {
		var rpcErr *RPCError
		if !errors.As(err, &rpcErr) {
			rpcErr = &RPCError{Code: JSONRPCInvalidParams, Message: err.Error()}
		}
		_ = a.sendJSON(ctx, transport, RPCFrame{JSONRPC: "2.0", ID: frame.ID, Error: rpcErr})
		return
	}
	encoded, mErr := json.Marshal(res)
	if mErr != nil {
		_ = a.sendJSON(ctx, transport, RPCFrame{
			JSONRPC: "2.0",
			ID:      frame.ID,
			Error:   &RPCError{Code: JSONRPCInternalError, Message: mErr.Error()},
		})
		return
	}
	_ = a.sendJSON(ctx, transport, RPCFrame{JSONRPC: "2.0", ID: frame.ID, Result: encoded})
}

func (a *NodeAgent) handleExecStart(ctx context.Context, transport BridgeTransport, raw json.RawMessage) (ExecStartResult, error) {
	var params ExecStartParams
	if err := decodeStrictObject(raw, &params); err != nil {
		return ExecStartResult{}, &RPCError{Code: JSONRPCInvalidParams, Message: err.Error()}
	}
	epoch := a.LeaseEpoch()
	if epoch < 1 {
		epoch = 1
	}
	emitChunk := func(cbCtx context.Context, chunk ExecChunkParams) error {
		encoded, err := json.Marshal(chunk)
		if err != nil {
			return err
		}
		return a.sendJSON(cbCtx, transport, RPCFrame{
			JSONRPC: "2.0",
			Method:  "host.exec.chunk",
			Params:  encoded,
		})
	}
	emitFinish := func(cbCtx context.Context, finish ExecFinishParams) error {
		encoded, err := json.Marshal(finish)
		if err != nil {
			return err
		}
		return a.sendJSON(cbCtx, transport, RPCFrame{
			JSONRPC: "2.0",
			Method:  "host.exec.finish",
			Params:  encoded,
		})
	}
	return a.executor.StartExec(ctx, params, epoch, emitChunk, emitFinish)
}

func (a *NodeAgent) handleExecCancel(ctx context.Context, raw json.RawMessage) (ExecCancelResult, error) {
	var params ExecCancelParams
	if err := decodeStrictObject(raw, &params); err != nil {
		return ExecCancelResult{}, &RPCError{Code: JSONRPCInvalidParams, Message: err.Error()}
	}
	if err := params.Validate(); err != nil {
		return ExecCancelResult{}, &RPCError{Code: JSONRPCInvalidParams, Message: err.Error()}
	}
	return a.executor.CancelExec(ctx, params), nil
}

func (a *NodeAgent) sendJSON(ctx context.Context, transport BridgeTransport, frame RPCFrame) error {
	raw, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	a.sendMu.Lock()
	defer a.sendMu.Unlock()
	return transport.SendText(ctx, raw)
}

func (a *NodeAgent) sendRPCRequest(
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
	ch := make(chan rpcCallOutcome, 1)
	a.mu.Lock()
	a.pendingRPC[reqKey] = ch
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.pendingRPC, reqKey)
		a.mu.Unlock()
	}()

	if err := a.sendJSON(ctx, transport, RPCFrame{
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
		return outcome.result, outcome.err
	case <-timer.C:
		return nil, fmt.Errorf("rpc %s timed out", method)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (a *NodeAgent) resolvePendingRPC(frame RPCFrame) {
	key, ok := decodeRPCIDKey(frame.ID)
	if !ok {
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
		ch <- rpcCallOutcome{err: frame.Error}
		return
	}
	ch <- rpcCallOutcome{result: frame.Result}
}

func (a *NodeAgent) failAllPendingRPC(err error) {
	a.mu.Lock()
	pending := a.pendingRPC
	a.pendingRPC = make(map[string]chan rpcCallOutcome)
	a.mu.Unlock()
	for _, ch := range pending {
		select {
		case ch <- rpcCallOutcome{err: err}:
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

func computeBackoffDelay(base, maxDelay time.Duration, step int) time.Duration {
	delay := base
	for range step {
		if delay >= maxDelay {
			return maxDelay
		}
		delay *= 2
	}
	if delay > maxDelay {
		return maxDelay
	}
	return delay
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
