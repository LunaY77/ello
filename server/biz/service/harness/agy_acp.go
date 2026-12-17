package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	agyACPProtocolVersion   = 1
	agyEarlyNotifyBufferCap = 256
	defaultAgyACPRPTimeout  = 20 * time.Second
)

// AgyACPClient speaks JSON-RPC 2.0 ACP over a persistent `agy acp` subprocess.
type AgyACPClient struct {
	mp         *managedProcess
	rpc        *JSONRPCClient
	procCancel context.CancelFunc
	rpcTimeout time.Duration
	stopGrace  time.Duration

	mu               sync.Mutex
	sinks            map[string]ACPNotificationHandler
	approvalHandlers map[string]RPCRequestHandler
	earlyBuffer      map[string][]ACPNotification
	closed           bool
	unhealthy        bool
}

// NewAgyACPClient launches `agy acp` bound to proc.TreeGuard using a detached
// pool-level lifecycle context (so cancelling an individual run never kills
// the shared ACP subprocess) and performs the compliant ACP `initialize`
// handshake using ctx for handshake cancellation/timeout only.
func NewAgyACPClient(
	ctx context.Context,
	factory CommandFactory,
	binary string,
	cwd string,
	env []string,
	rpcTimeout time.Duration,
	stopGrace time.Duration,
) (*AgyACPClient, error) {
	return newAgyACPClientWithArgs(ctx, factory, binary, nil, cwd, env, rpcTimeout, stopGrace)
}

func newAgyACPClientWithArgs(
	ctx context.Context,
	factory CommandFactory,
	binary string,
	extraArgs []string,
	cwd string,
	env []string,
	rpcTimeout time.Duration,
	stopGrace time.Duration,
) (*AgyACPClient, error) {
	argv := make([]string, 0, 1+len(extraArgs))
	argv = append(argv, "acp")
	argv = append(argv, extraArgs...)
	if err := AssertNotToollessProxyArgv(argv); err != nil {
		return nil, err
	}
	if rpcTimeout <= 0 {
		rpcTimeout = defaultAgyACPRPTimeout
	}
	if stopGrace <= 0 {
		stopGrace = defaultStopGrace
	}
	// Detach subprocess and JSON-RPC reader loop from the caller's per-run ctx;
	// procCancel is invoked only when Close() tears down the pooled client.
	procCtx, procCancel := context.WithCancel(context.WithoutCancel(ctx))
	mp, err := startManagedProcess(procCtx, factory, binary, argv, cwd, env)
	if err != nil {
		procCancel()
		return nil, errno.HarnessProcessError.WithMessage(err.Error()).WithCause(err)
	}
	client := &AgyACPClient{
		mp:               mp,
		procCancel:       procCancel,
		rpcTimeout:       rpcTimeout,
		stopGrace:        stopGrace,
		sinks:            make(map[string]ACPNotificationHandler),
		approvalHandlers: make(map[string]RPCRequestHandler),
		earlyBuffer:      make(map[string][]ACPNotification),
	}
	client.rpc = NewJSONRPCClient(procCtx, mp, client.dispatchServerRequest, client.dispatchNotification)

	if err := client.initialize(ctx); err != nil {
		stderr := strings.TrimSpace(client.StderrText())
		_ = client.Close()
		if stderr != "" {
			return nil, fmt.Errorf("%w: %s", err, stderr)
		}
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

	res, err := c.rpc.Call(callCtx, "initialize", acpInitializeParams{
		ProtocolVersion: agyACPProtocolVersion,
		ClientInfo:      clientInfo,
		ClientCapabilities: acpClientCapabilities{
			FS:       acpFSCapabilities{ReadTextFile: true, WriteTextFile: true},
			Terminal: true,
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

// RegisterSessionRoutes atomically attaches both the notification consumer and
// per-session approval handler for sessionID, flushing any buffered early
// notifications in FIFO order.
func (c *AgyACPClient) RegisterSessionRoutes(
	sessionID string,
	handler ACPNotificationHandler,
	approvalHandler RPCRequestHandler,
) {
	c.mu.Lock()
	if handler != nil {
		c.sinks[sessionID] = handler
	}
	if approvalHandler != nil {
		c.approvalHandlers[sessionID] = approvalHandler
	}
	buffered := c.earlyBuffer[sessionID]
	delete(c.earlyBuffer, sessionID)
	c.mu.Unlock()

	if handler != nil {
		for _, n := range buffered {
			handler(n)
		}
	}
}

// UnregisterSessionRoutes atomically detaches both notification and approval
// handlers for sessionID.
func (c *AgyACPClient) UnregisterSessionRoutes(sessionID string) {
	c.mu.Lock()
	delete(c.sinks, sessionID)
	delete(c.approvalHandlers, sessionID)
	delete(c.earlyBuffer, sessionID)
	c.mu.Unlock()
}

// RegisterSessionSink attaches a notification consumer for sessionID and flushes
// any buffered early notifications in FIFO order.
func (c *AgyACPClient) RegisterSessionSink(sessionID string, handler ACPNotificationHandler) {
	c.RegisterSessionRoutes(sessionID, handler, nil)
}

// UnregisterSessionSink detaches the notification and approval consumers for sessionID.
func (c *AgyACPClient) UnregisterSessionSink(sessionID string) {
	c.UnregisterSessionRoutes(sessionID)
}

// NewSession calls ACP `session/new` and returns the strongly-typed session
// identifier, available model list, and configurable session options.
func (c *AgyACPClient) NewSession(ctx context.Context, cwd, model string) (ACPSessionResult, error) {
	callCtx, cancel := context.WithTimeout(ctx, c.rpcTimeout)
	defer cancel()
	res, err := c.rpc.Call(callCtx, "session/new", acpNewSessionParams{
		CWD:        cwd,
		MCPServers: []json.RawMessage{},
		Model:      model,
	})
	if err != nil {
		return ACPSessionResult{}, err
	}
	parsed := decodeACPSessionResult(res)
	if parsed.SessionID == "" {
		return ACPSessionResult{}, errors.New("ACP session/new returned empty sessionId")
	}
	return parsed, nil
}

// LoadSession resumes an existing ACP sessionId via `session/load` and returns
// any session configOptions reported by the server.
func (c *AgyACPClient) LoadSession(ctx context.Context, sessionID, cwd string) ([]ACPConfigOption, error) {
	callCtx, cancel := context.WithTimeout(ctx, c.rpcTimeout)
	defer cancel()
	res, err := c.rpc.Call(callCtx, "session/load", acpLoadSessionParams{
		SessionID:  sessionID,
		CWD:        cwd,
		MCPServers: []json.RawMessage{},
	})
	if err != nil {
		return nil, err
	}
	return decodeACPConfigOptions(res), nil
}

// SetConfigOption calls ACP `session/set_config_option` for sessionID and
// returns the updated configOptions reported by the server when present.
func (c *AgyACPClient) SetConfigOption(ctx context.Context, sessionID, configID, value string) ([]ACPConfigOption, error) {
	callCtx, cancel := context.WithTimeout(ctx, c.rpcTimeout)
	defer cancel()
	res, err := c.rpc.Call(callCtx, "session/set_config_option", acpSetConfigOptionParams{
		SessionID: sessionID,
		ConfigID:  configID,
		Value:     value,
	})
	if err != nil {
		return nil, err
	}
	return decodeACPConfigOptions(res), nil
}

// SetModel calls ACP `session/set_model` for sessionID when configOptions do
// not expose a selectable model option.
func (c *AgyACPClient) SetModel(ctx context.Context, sessionID, modelID string) error {
	callCtx, cancel := context.WithTimeout(ctx, c.rpcTimeout)
	defer cancel()
	_, err := c.rpc.Call(callCtx, "session/set_model", acpSetModelParams{
		SessionID: sessionID,
		ModelID:   modelID,
	})
	return err
}

// Prompt executes one synchronous ACP `session/prompt` turn and returns the
// decoded ACPPromptResult.
func (c *AgyACPClient) Prompt(ctx context.Context, sessionID, text string) (ACPPromptResult, error) {
	res, err := c.rpc.Call(ctx, "session/prompt", acpPromptParams{
		SessionID: sessionID,
		Prompt:    []acpPromptBlock{{Type: "text", Text: text}},
	})
	if err != nil {
		return ACPPromptResult{}, err
	}
	return decodeACPPromptResult(res), nil
}

// CancelSession sends a `session/cancel` notification for sessionID.
func (c *AgyACPClient) CancelSession(sessionID string) error {
	return c.rpc.Notify("session/cancel", acpSessionIDParam{SessionID: sessionID})
}

// CloseSession requests clean disposal of sessionID on the ACP server.
func (c *AgyACPClient) CloseSession(ctx context.Context, sessionID string) error {
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := c.rpc.Call(callCtx, "session/close", acpSessionIDParam{SessionID: sessionID})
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

// Close terminates the ACP process tree and waits for RPC reader & stderr sync
// before reaping the child process.
func (c *AgyACPClient) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.sinks = make(map[string]ACPNotificationHandler)
	c.approvalHandlers = make(map[string]RPCRequestHandler)
	c.earlyBuffer = make(map[string][]ACPNotification)
	c.mu.Unlock()

	c.rpc.Close()
	if c.procCancel != nil {
		c.procCancel()
	}
	_ = c.mp.forceKill()
	<-c.rpc.Done()
	_, _ = c.mp.wait()
	return nil
}

func (c *AgyACPClient) dispatchServerRequest(ctx context.Context, method string, params json.RawMessage) (any, *JSONRPCError) {
	sid := strings.TrimSpace(extractACPSessionID(params))
	var fn RPCRequestHandler
	if sid != "" {
		c.mu.Lock()
		fn = c.approvalHandlers[sid]
		c.mu.Unlock()
	}
	if fn != nil {
		return fn(ctx, method, params)
	}
	// Fail-closed: never fall back to another session's approval handler.
	return nil, &JSONRPCError{
		Code:    -32602,
		Message: fmt.Sprintf("No active route for sessionId=%q", sid),
	}
}

func (c *AgyACPClient) dispatchNotification(method string, params json.RawMessage) {
	sid := extractACPSessionID(params)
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
