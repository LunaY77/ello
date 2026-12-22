package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"sync/atomic"

	"github.com/bytedance/gopkg/util/gopool"
)

// JSONRPCError represents a JSON-RPC 2.0 error object returned by a peer.
type JSONRPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Error implements the error interface.
func (e *JSONRPCError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("jsonrpc error %d: %s", e.Code, e.Message)
}

// RPCRequestHandler handles inbound JSON-RPC 2.0 requests initiated by the peer.
// params is guaranteed to be a valid JSON object (`{...}`).
type RPCRequestHandler func(ctx context.Context, method string, params json.RawMessage) (any, *JSONRPCError)

// RPCNotificationHandler handles inbound JSON-RPC 2.0 notifications (no id).
// params is guaranteed to be a valid JSON object (`{...}`).
type RPCNotificationHandler func(method string, params json.RawMessage)

type rpcOutcome struct {
	result json.RawMessage
	err    error
}

type jsonRPCRequestFrame struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type jsonRPCNotifyFrame struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type jsonRPCResultResponseFrame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result"`
}

type jsonRPCErrorResponseFrame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   *JSONRPCError   `json:"error"`
}

type jsonRPCInboundFrame struct {
	ID     json.RawMessage `json:"id"`
	Method json.RawMessage `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

type jsonRPCErrorPayload struct {
	Code    json.RawMessage `json:"code"`
	Message json.RawMessage `json:"message"`
	Data    json.RawMessage `json:"data"`
}

// JSONRPCClient implements concurrency-safe bidirectional JSON-RPC 2.0 framing
// over a ManagedProcess's newline-delimited stdin/stdout pipes.
//
// Failure invariant: if writing a server-request response (e.g., an approval
// reply) fails, the client logs the error, fails all pending outbound calls,
// and closes stdin so the peer subprocess never hangs waiting for a reply.
type JSONRPCClient struct {
	mp        *ManagedProcess
	onRequest RPCRequestHandler
	onNotify  RPCNotificationHandler

	nextID atomic.Int64

	mu       sync.Mutex
	pending  map[int64]chan rpcOutcome
	closed   bool
	closeErr error
	done     chan struct{}
}

// NewJSONRPCClient attaches a background NDJSON reader loop via gopool.CtxGo
// to mp.Stdout() and routes responses, server requests, and notifications.
func NewJSONRPCClient(
	ctx context.Context,
	mp *ManagedProcess,
	onRequest RPCRequestHandler,
	onNotify RPCNotificationHandler,
) *JSONRPCClient {
	c := &JSONRPCClient{
		mp:        mp,
		onRequest: onRequest,
		onNotify:  onNotify,
		pending:   make(map[int64]chan rpcOutcome),
		done:      make(chan struct{}),
	}
	gopool.CtxGo(ctx, func() {
		c.readLoop(ctx)
	})
	return c
}

// Call sends a JSON-RPC 2.0 request and awaits the correlated peer response,
// unblocking cleanly if ctx is cancelled or the peer disconnects.
func (c *JSONRPCClient) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	ch := make(chan rpcOutcome, 1)

	c.mu.Lock()
	if c.closed {
		err := c.disconnectErrLocked()
		c.mu.Unlock()
		return nil, err
	}
	c.pending[id] = ch
	c.mu.Unlock()

	frame := jsonRPCRequestFrame{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	}
	raw, err := MarshalCanonicalJSON(frame)
	if err != nil {
		c.removePending(id)
		return nil, err
	}
	if err := c.mp.WriteLine(raw); err != nil {
		c.removePending(id)
		return nil, fmt.Errorf("jsonrpc write %s: %w", method, err)
	}

	select {
	case out := <-ch:
		return out.result, out.err
	case <-ctx.Done():
		c.removePending(id)
		return nil, ctx.Err()
	}
}

// Notify sends a one-way JSON-RPC 2.0 notification (no id field).
func (c *JSONRPCClient) Notify(method string, params any) error {
	c.mu.Lock()
	if c.closed {
		err := c.disconnectErrLocked()
		c.mu.Unlock()
		return err
	}
	c.mu.Unlock()

	frame := jsonRPCNotifyFrame{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	}
	raw, err := MarshalCanonicalJSON(frame)
	if err != nil {
		return err
	}
	return c.mp.WriteLine(raw)
}

// Done returns a channel closed once the peer stdout reader exits and all
// pending requests have been failed.
func (c *JSONRPCClient) Done() <-chan struct{} {
	return c.done
}

// Close marks the client closed, closes stdin, and fails any pending calls.
func (c *JSONRPCClient) Close() {
	c.failAllPending(errors.New("jsonrpc client closed"))
	c.mp.CloseStdin()
}

func (c *JSONRPCClient) readLoop(ctx context.Context) {
	defer close(c.done)
	readErr := ReadNDJSONLines(c.mp.Stdout(), func(line []byte) error {
		c.dispatchLine(ctx, line)
		return nil
	})
	if readErr == nil {
		readErr = errors.New("jsonrpc peer disconnected")
	}
	c.failAllPending(readErr)
}

func (c *JSONRPCClient) dispatchLine(ctx context.Context, line []byte) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return
	}
	var frame jsonRPCInboundFrame
	if err := json.Unmarshal(trimmed, &frame); err != nil {
		return
	}
	method, hasMethod := ExtractStrictJSONString(frame.Method)
	hasID := hasNonNullJSON(frame.ID)

	if hasMethod && !hasID {
		if c.onNotify != nil {
			c.onNotify(method, NormalizeJSONObjectRaw(frame.Params))
		}
		return
	}
	if hasMethod && hasID {
		rawID := CloneRawJSON(frame.ID)
		params := NormalizeJSONObjectRaw(frame.Params)
		gopool.CtxGo(ctx, func() {
			c.handleServerRequest(ctx, rawID, method, params)
		})
		return
	}
	if hasID {
		c.resolveResponse(frame)
	}
}

func (c *JSONRPCClient) handleServerRequest(ctx context.Context, rawID json.RawMessage, method string, params json.RawMessage) {
	if c.onRequest == nil {
		c.sendErrorResponse(ctx, rawID, method, &JSONRPCError{Code: -32601, Message: "method not supported"})
		return
	}
	result, rpcErr := c.onRequest(ctx, method, params)
	if rpcErr != nil {
		c.sendErrorResponse(ctx, rawID, method, rpcErr)
		return
	}
	resp := jsonRPCResultResponseFrame{
		JSONRPC: "2.0",
		ID:      rawID,
		Result:  result,
	}
	raw, err := MarshalCanonicalJSON(resp)
	if err != nil {
		c.abortOnResponseWriteError(ctx, method, fmt.Errorf("marshal jsonrpc response: %w", err))
		return
	}
	if err := c.mp.WriteLine(raw); err != nil {
		c.abortOnResponseWriteError(ctx, method, fmt.Errorf("write jsonrpc response: %w", err))
	}
}

func (c *JSONRPCClient) sendErrorResponse(ctx context.Context, rawID json.RawMessage, method string, rpcErr *JSONRPCError) {
	resp := jsonRPCErrorResponseFrame{
		JSONRPC: "2.0",
		ID:      rawID,
		Error:   rpcErr,
	}
	raw, err := MarshalCanonicalJSON(resp)
	if err != nil {
		c.abortOnResponseWriteError(ctx, method, fmt.Errorf("marshal jsonrpc error response: %w", err))
		return
	}
	if err := c.mp.WriteLine(raw); err != nil {
		c.abortOnResponseWriteError(ctx, method, fmt.Errorf("write jsonrpc error response: %w", err))
	}
}

// abortOnResponseWriteError fails pending calls and closes stdin whenever a
// server-request reply cannot be delivered so the peer subprocess cannot block
// indefinitely waiting for an approval or callback response.
func (c *JSONRPCClient) abortOnResponseWriteError(ctx context.Context, method string, err error) {
	slog.ErrorContext(ctx, "jsonrpc response delivery failed; closing transport",
		"method", method,
		"error", err,
	)
	c.failAllPending(err)
	c.mp.CloseStdin()
}

func (c *JSONRPCClient) resolveResponse(frame jsonRPCInboundFrame) {
	id, ok := parseRPCID(frame.ID)
	if !ok {
		return
	}
	c.mu.Lock()
	ch, exists := c.pending[id]
	if exists {
		delete(c.pending, id)
	}
	c.mu.Unlock()
	if !exists {
		return
	}
	if hasNonNullJSON(frame.Error) {
		ch <- rpcOutcome{err: decodeJSONRPCError(frame.Error)}
		return
	}
	ch <- rpcOutcome{result: CloneRawJSON(frame.Result)}
}

func (c *JSONRPCClient) removePending(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

func (c *JSONRPCClient) failAllPending(err error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.closeErr = err
	waiters := c.pending
	c.pending = make(map[int64]chan rpcOutcome)
	c.mu.Unlock()

	for _, ch := range waiters {
		ch <- rpcOutcome{err: err}
	}
}

func (c *JSONRPCClient) disconnectErrLocked() error {
	if c.closeErr != nil {
		return c.closeErr
	}
	return errors.New("jsonrpc peer disconnected")
}

func hasNonNullJSON(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func parseRPCID(raw json.RawMessage) (int64, bool) {
	f, ok := ParseStrictJSONNumber(raw)
	if !ok || math.Trunc(f) != f {
		return 0, false
	}
	return int64(f), true
}

func decodeJSONRPCError(raw json.RawMessage) *JSONRPCError {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return &JSONRPCError{Code: -32000, Message: string(trimmed)}
	}
	var payload jsonRPCErrorPayload
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return &JSONRPCError{Code: -32000, Message: string(trimmed)}
	}
	code := 0
	if f, ok := ParseStrictJSONNumber(payload.Code); ok {
		code = int(f)
	}
	msg, _ := ExtractStrictJSONString(payload.Message)
	msg = FirstNonEmpty(msg, "jsonrpc error")
	return &JSONRPCError{
		Code:    code,
		Message: msg,
		Data:    CloneRawJSON(payload.Data),
	}
}
