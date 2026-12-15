package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/bytedance/gopkg/util/gopool"
)

// JSONRPCError represents a JSON-RPC 2.0 error object returned by a peer.
type JSONRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// Error implements the error interface.
func (e *JSONRPCError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("jsonrpc error %d: %s", e.Code, e.Message)
}

// RPCRequestHandler handles inbound JSON-RPC 2.0 requests initiated by the peer.
type RPCRequestHandler func(ctx context.Context, method string, params map[string]any) (any, *JSONRPCError)

// RPCNotificationHandler handles inbound JSON-RPC 2.0 notifications (no id).
type RPCNotificationHandler func(method string, params map[string]any)

type rpcOutcome struct {
	result any
	err    error
}

// JSONRPCClient implements concurrency-safe bidirectional JSON-RPC 2.0 framing
// over a managedProcess's newline-delimited stdin/stdout pipes.
type JSONRPCClient struct {
	mp        *managedProcess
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
// to mp.stdout and routes responses, server requests, and notifications.
func NewJSONRPCClient(
	ctx context.Context,
	mp *managedProcess,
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
func (c *JSONRPCClient) Call(ctx context.Context, method string, params any) (any, error) {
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

	frame := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
	}
	if params != nil {
		frame["params"] = params
	}
	raw, err := MarshalCanonicalJSON(frame)
	if err != nil {
		c.removePending(id)
		return nil, err
	}
	if err := c.mp.writeLine(raw); err != nil {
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

	frame := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
	}
	if params != nil {
		frame["params"] = params
	}
	raw, err := MarshalCanonicalJSON(frame)
	if err != nil {
		return err
	}
	return c.mp.writeLine(raw)
}

// Done returns a channel closed once the peer stdout reader exits and all
// pending requests have been failed.
func (c *JSONRPCClient) Done() <-chan struct{} {
	return c.done
}

// Close marks the client closed, closes stdin, and fails any pending calls.
func (c *JSONRPCClient) Close() {
	c.failAllPending(errors.New("jsonrpc client closed"))
	c.mp.closeStdin()
}

func (c *JSONRPCClient) readLoop(ctx context.Context) {
	defer close(c.done)
	readErr := readNDJSONLines(c.mp.stdout, func(line []byte) error {
		c.dispatchLine(ctx, line)
		return nil
	})
	if readErr == nil {
		readErr = errors.New("jsonrpc peer disconnected")
	}
	c.failAllPending(readErr)
}

func (c *JSONRPCClient) dispatchLine(ctx context.Context, line []byte) {
	frame, ok := decodeJSONObject(line)
	if !ok {
		return
	}
	method, hasMethod := frame["method"].(string)
	rawID, hasIDKey := frame["id"]
	hasID := hasIDKey && rawID != nil

	if hasMethod && !hasID {
		if c.onNotify != nil {
			params, _ := frame["params"].(map[string]any)
			c.onNotify(method, params)
		}
		return
	}
	if hasMethod && hasID {
		gopool.CtxGo(ctx, func() {
			c.handleServerRequest(ctx, rawID, method, frame["params"])
		})
		return
	}
	if hasID {
		c.resolveResponse(rawID, frame)
	}
}

func (c *JSONRPCClient) handleServerRequest(ctx context.Context, rawID any, method string, rawParams any) {
	params, _ := rawParams.(map[string]any)
	if params == nil {
		params = map[string]any{}
	}
	if c.onRequest == nil {
		c.sendErrorResponse(rawID, &JSONRPCError{Code: -32601, Message: "method not supported"})
		return
	}
	result, rpcErr := c.onRequest(ctx, method, params)
	if rpcErr != nil {
		c.sendErrorResponse(rawID, rpcErr)
		return
	}
	resp := map[string]any{
		"jsonrpc": "2.0",
		"id":      rawID,
		"result":  result,
	}
	if raw, err := MarshalCanonicalJSON(resp); err == nil {
		_ = c.mp.writeLine(raw)
	}
}

func (c *JSONRPCClient) sendErrorResponse(rawID any, rpcErr *JSONRPCError) {
	resp := map[string]any{
		"jsonrpc": "2.0",
		"id":      rawID,
		"error":   rpcErr,
	}
	if raw, err := MarshalCanonicalJSON(resp); err == nil {
		_ = c.mp.writeLine(raw)
	}
}

func (c *JSONRPCClient) resolveResponse(rawID any, frame map[string]any) {
	id, ok := parseRPCID(rawID)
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
	if rawErr, hasErr := frame["error"]; hasErr && rawErr != nil {
		ch <- rpcOutcome{err: decodeJSONRPCError(rawErr)}
		return
	}
	ch <- rpcOutcome{result: frame["result"]}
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

func parseRPCID(raw any) (int64, bool) {
	switch v := raw.(type) {
	case float64:
		return int64(v), true
	case int64:
		return v, true
	case int:
		return int64(v), true
	case json.Number:
		i, err := v.Int64()
		return i, err == nil
	default:
		return 0, false
	}
}

func decodeJSONRPCError(raw any) *JSONRPCError {
	m, ok := raw.(map[string]any)
	if !ok {
		return &JSONRPCError{Code: -32000, Message: fmt.Sprintf("%v", raw)}
	}
	code := int(firstPositiveInt64(m, "code"))
	if f, ok := m["code"].(float64); ok {
		code = int(f)
	}
	msg := firstNonEmpty(asString(m["message"]), "jsonrpc error")
	return &JSONRPCError{Code: code, Message: msg, Data: m["data"]}
}
