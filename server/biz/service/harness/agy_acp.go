package harness

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	agyACPProtocolVersion      = 1
	agyEarlyNotifyBufferCap    = 256
	defaultAgyACPRPTimeout     = 20 * time.Second
)

// ACPNotification represents one inbound `session/update` or ACP notification frame.
type ACPNotification struct {
	Method string
	Params map[string]any
}

// ACPNotificationHandler receives routed ACP notifications for one sessionId.
type ACPNotificationHandler func(n ACPNotification)

// AgyACPClient speaks JSON-RPC 2.0 ACP over a persistent `agy --acp` subprocess.
type AgyACPClient struct {
	mp         *managedProcess
	rpc        *JSONRPCClient
	rpcTimeout time.Duration
	stopGrace  time.Duration

	mu          sync.Mutex
	sinks       map[string]ACPNotificationHandler
	earlyBuffer map[string][]ACPNotification
	approvalFn  RPCRequestHandler
	closed      bool
	unhealthy   bool
}

// ValidateInitializeResult strictly validates an ACP `initialize` response
// ensuring protocolVersion is a supported positive integer.
func ValidateInitializeResult(raw any) (int, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return 0, errno.HarnessProcessError.WithMessage("invalid ACP initialize result: expected JSON object")
	}
	pv := int(firstPositiveInt64(m, "protocolVersion", "protocol_version"))
	if pv < agyACPProtocolVersion {
		return 0, errno.HarnessProcessError.WithMessage("invalid ACP initialize result: unsupported protocolVersion")
	}
	return pv, nil
}

// NewAgyACPClient launches `agy --acp` bound to proc.TreeGuard and performs
// the compliant ACP `initialize` handshake with honest Ello clientInfo.
func NewAgyACPClient(
	ctx context.Context,
	factory CommandFactory,
	binary string,
	cwd string,
	env []string,
	rpcTimeout time.Duration,
	stopGrace time.Duration,
) (*AgyACPClient, error) {
	argv := []string{"--acp"}
	if err := AssertNotToollessProxyArgv(argv); err != nil {
		return nil, err
	}
	if rpcTimeout <= 0 {
		rpcTimeout = defaultAgyACPRPTimeout
	}
	if stopGrace <= 0 {
		stopGrace = defaultStopGrace
	}
	mp, err := startManagedProcess(ctx, factory, binary, argv, cwd, env)
	if err != nil {
		return nil, errno.HarnessProcessError.WithMessage(err.Error()).WithCause(err)
	}
	client := &AgyACPClient{
		mp:          mp,
		rpcTimeout:  rpcTimeout,
		stopGrace:   stopGrace,
		sinks:       make(map[string]ACPNotificationHandler),
		earlyBuffer: make(map[string][]ACPNotification),
	}
	client.rpc = NewJSONRPCClient(ctx, mp, client.dispatchServerRequest, client.dispatchNotification)

	if err := client.initialize(ctx); err != nil {
		_ = client.Close()
		return nil, err
	}
	return client, nil
}

func (c *AgyACPClient) initialize(ctx context.Context) error {
	clientInfo, err := BuildAgyClientInfo(AgyClientName, AgyClientVersion)
	if err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, c.rpcTimeout)
	defer cancel()

	res, err := c.rpc.Call(callCtx, "initialize", map[string]any{
		"protocolVersion": agyACPProtocolVersion,
		"clientInfo":      clientInfo,
		"clientCapabilities": map[string]any{
			"fs":       map[string]any{"readTextFile": true, "writeTextFile": true},
			"terminal": true,
		},
	})
	if err != nil {
		return errno.HarnessProcessError.WithMessage("ACP initialize failed").WithCause(err)
	}
	if _, err := ValidateInitializeResult(res); err != nil {
		return err
	}
	return nil
}

// SetApprovalHandler installs a handler for inbound ACP permission requests.
func (c *AgyACPClient) SetApprovalHandler(fn RPCRequestHandler) {
	c.mu.Lock()
	c.approvalFn = fn
	c.mu.Unlock()
}

// RegisterSessionSink attaches a notification consumer for sessionID and flushes
// any buffered early notifications in FIFO order.
func (c *AgyACPClient) RegisterSessionSink(sessionID string, handler ACPNotificationHandler) {
	c.mu.Lock()
	c.sinks[sessionID] = handler
	buffered := c.earlyBuffer[sessionID]
	delete(c.earlyBuffer, sessionID)
	c.mu.Unlock()

	for _, n := range buffered {
		handler(n)
	}
}

// UnregisterSessionSink detaches the notification consumer for sessionID.
func (c *AgyACPClient) UnregisterSessionSink(sessionID string) {
	c.mu.Lock()
	delete(c.sinks, sessionID)
	delete(c.earlyBuffer, sessionID)
	c.mu.Unlock()
}

// NewSession calls ACP `session/new` and returns the provider sessionId.
func (c *AgyACPClient) NewSession(ctx context.Context, cwd, model string) (string, error) {
	params := map[string]any{"cwd": cwd, "mcpServers": []any{}}
	if model != "" {
		params["model"] = model
	}
	callCtx, cancel := context.WithTimeout(ctx, c.rpcTimeout)
	defer cancel()
	res, err := c.rpc.Call(callCtx, "session/new", params)
	if err != nil {
		return "", err
	}
	sid := extractACPSessionID(res)
	if sid == "" {
		return "", errors.New("ACP session/new returned empty sessionId")
	}
	return sid, nil
}

// LoadSession resumes an existing ACP sessionId via `session/load`.
func (c *AgyACPClient) LoadSession(ctx context.Context, sessionID, cwd string) error {
	callCtx, cancel := context.WithTimeout(ctx, c.rpcTimeout)
	defer cancel()
	_, err := c.rpc.Call(callCtx, "session/load", map[string]any{
		"sessionId":  sessionID,
		"cwd":        cwd,
		"mcpServers": []any{},
	})
	return err
}

// Prompt executes one synchronous ACP `session/prompt` turn and returns the raw result map.
func (c *AgyACPClient) Prompt(ctx context.Context, sessionID, text string) (map[string]any, error) {
	res, err := c.rpc.Call(ctx, "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt": []map[string]any{
			{"type": "text", "text": text},
		},
	})
	if err != nil {
		return nil, err
	}
	m, _ := res.(map[string]any)
	return m, nil
}

// CancelSession sends a `session/cancel` notification for sessionID.
func (c *AgyACPClient) CancelSession(sessionID string) error {
	return c.rpc.Notify("session/cancel", map[string]any{"sessionId": sessionID})
}

// CloseSession requests clean disposal of sessionID on the ACP server.
func (c *AgyACPClient) CloseSession(ctx context.Context, sessionID string) error {
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := c.rpc.Call(callCtx, "session/close", map[string]any{"sessionId": sessionID})
	return err
}

// PID returns the OS process ID of the underlying `agy --acp` process.
func (c *AgyACPClient) PID() int {
	return c.mp.pid
}

// StderrText returns captured bounded stderr text from the ACP subprocess.
func (c *AgyACPClient) StderrText() string {
	return c.mp.stderrText()
}

// MarkUnhealthy flags this client so the pool evicts it instead of reusing it.
func (c *AgyACPClient) MarkUnhealthy() {
	c.mu.Lock()
	c.unhealthy = true
	c.mu.Unlock()
}

// IsHealthy reports whether the client is still open, connected, and healthy.
func (c *AgyACPClient) IsHealthy() bool {
	c.mu.Lock()
	bad := c.closed || c.unhealthy
	c.mu.Unlock()
	if bad {
		return false
	}
	select {
	case <-c.rpc.Done():
		return false
	default:
		return true
	}
}

// Close terminates the ACP process tree and releases resources.
func (c *AgyACPClient) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.sinks = make(map[string]ACPNotificationHandler)
	c.earlyBuffer = make(map[string][]ACPNotification)
	c.mu.Unlock()

	c.rpc.Close()
	_ = c.mp.forceKill()
	_, _ = c.mp.wait()
	return nil
}

func (c *AgyACPClient) dispatchServerRequest(ctx context.Context, method string, params map[string]any) (any, *JSONRPCError) {
	c.mu.Lock()
	fn := c.approvalFn
	c.mu.Unlock()
	if fn != nil {
		return fn(ctx, method, params)
	}
	return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
}

func (c *AgyACPClient) dispatchNotification(method string, params map[string]any) {
	sid := firstNonEmpty(asString(params["sessionId"]), asString(params["session_id"]))
	if sid == "" {
		return
	}
	note := ACPNotification{Method: method, Params: params}
	c.mu.Lock()
	sink := c.sinks[sid]
	if sink == nil {
		buf := c.earlyBuffer[sid]
		if len(buf) >= agyEarlyNotifyBufferCap {
			buf = buf[1:]
		}
		c.earlyBuffer[sid] = append(buf, note)
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()
	sink(note)
}

func extractACPSessionID(res any) string {
	m, ok := res.(map[string]any)
	if !ok {
		return ""
	}
	return firstNonEmpty(asString(m["sessionId"]), asString(m["session_id"]), asString(m["id"]))
}

// ComputeEnvHash returns a deterministic short hash of sorted sanitized env entries.
func ComputeEnvHash(env []string) string {
	sorted := make([]string, len(env))
	copy(sorted, env)
	slices.Sort(sorted)
	var h uint64 = 14695981039346656037
	const prime uint64 = 1099511628211
	for _, kv := range sorted {
		for i := 0; i < len(kv); i++ {
			h ^= uint64(kv[i])
			h *= prime
		}
		h ^= 0
		h *= prime
	}
	return fmt.Sprintf("%016x", h)
}

// ParseAgyACPUpdate maps an ACP `session/update` notification into canonical
// session SSE events while returning accumulated text/thinking/tool deltas.
func ParseAgyACPUpdate(params map[string]any) (kind string, text string, toolID string, toolName string, status string, payload map[string]any) {
	update, ok := params["update"].(map[string]any)
	if !ok {
		update = params
	}
	kind = strings.TrimSpace(firstNonEmpty(asString(update["sessionUpdate"]), asString(update["type"])))
	switch kind {
	case "agent_message_chunk", "text_delta":
		text = extractACPContentText(update)
	case "agent_thought_chunk", "thinking_delta":
		text = extractACPContentText(update)
	case "tool_call", "tool_call_update":
		toolID = firstNonEmpty(asString(update["toolCallId"]), asString(update["id"]), "tool")
		toolName = firstNonEmpty(asString(update["title"]), asString(update["kind"]), asString(update["name"]), "tool")
		status = strings.ToLower(strings.TrimSpace(asString(update["status"])))
		payload = update
	}
	return kind, text, toolID, toolName, status, payload
}

func extractACPContentText(update map[string]any) string {
	if s := asString(update["text"]); s != "" {
		return s
	}
	if s := asString(update["delta"]); s != "" {
		return s
	}
	if content, ok := update["content"].(map[string]any); ok {
		return asString(content["text"])
	}
	return ""
}
