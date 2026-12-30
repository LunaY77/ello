package agy

// ACP (Agent Client Protocol) JSON-RPC 2.0 client and strongly-typed wire
// codecs for persistent `agy acp` subprocesses.
//
// Isolation & routing invariants:
//   - Subprocesses run under a detached pool-level lifecycle context so
//     cancelling a single run never tears down a shared pooled ACP process.
//   - Session notifications arriving before RegisterSessionRoutes are buffered
//     per sessionId up to agyEarlyNotifyBufferCap and flushed in FIFO order.
//   - Server-initiated approval RPCs fail closed (-32602) if no handler is
//     registered for the exact sessionId, never routing across sessions.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	agyACPProtocolVersion   = 1
	agyEarlyNotifyBufferCap = 256
	defaultAgyACPRPTimeout  = 20 * time.Second
)

// ACPNotification represents one inbound `session/update` or ACP notification frame.
type ACPNotification struct {
	Method string
	Params json.RawMessage
}

// ACPNotificationHandler receives routed ACP notifications for one sessionId.
type ACPNotificationHandler func(n ACPNotification)

// ACPUsageData captures strongly-typed token usage returned by `session/prompt`.
type ACPUsageData struct {
	InputTokens          json.RawMessage `json:"inputTokens"`
	InputTokensSnake     json.RawMessage `json:"input_tokens"`
	OutputTokens         json.RawMessage `json:"outputTokens"`
	OutputTokensSnake    json.RawMessage `json:"output_tokens"`
	CacheReadTokens      json.RawMessage `json:"cacheReadTokens"`
	CacheReadTokensSnake json.RawMessage `json:"cache_read_tokens"`
}

// ACPPromptResult carries the strongly-typed result of an ACP `session/prompt` turn.
type ACPPromptResult struct {
	Text  string
	Usage *ACPUsageData
}

// ACPUpdate is the parsed representation of one ACP `session/update` notification.
type ACPUpdate struct {
	Kind      string
	Text      string
	ToolID    string
	ToolName  string
	ToolKind  string
	Status    string
	RawInput  json.RawMessage
	RawOutput json.RawMessage
}

// ACPAvailableModel represents one model variant returned by ACP `session/new`.
type ACPAvailableModel struct {
	ModelID     string `json:"modelId"`
	ModelIDAlt  string `json:"model_id,omitempty"`
	ID          string `json:"id,omitempty"`
	Name        string `json:"name,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
	Description string `json:"description,omitempty"`
}

// EffectiveID returns the canonical non-empty model identifier.
func (m ACPAvailableModel) EffectiveID() string {
	return core.FirstNonEmpty(
		strings.TrimSpace(m.ModelID),
		strings.TrimSpace(m.ModelIDAlt),
		strings.TrimSpace(m.ID),
	)
}

// EffectiveName returns the preferred human-readable model label.
func (m ACPAvailableModel) EffectiveName() string {
	return core.FirstNonEmpty(
		strings.TrimSpace(m.Name),
		strings.TrimSpace(m.DisplayName),
	)
}

// ACPConfigOptionChoice represents one selectable choice (or nested group) in
// an ACP session config option.
type ACPConfigOptionChoice struct {
	Value       string                  `json:"value"`
	Name        string                  `json:"name,omitempty"`
	Description string                  `json:"description,omitempty"`
	Group       string                  `json:"group,omitempty"`
	Options     []ACPConfigOptionChoice `json:"options,omitempty"`
}

// ACPConfigOption represents one strongly-typed ACP session config option
// (such as `model` or `thought_level`).
type ACPConfigOption struct {
	ID           string                  `json:"id"`
	Name         string                  `json:"name,omitempty"`
	Category     string                  `json:"category,omitempty"`
	Type         string                  `json:"type,omitempty"`
	CurrentValue string                  `json:"currentValue,omitempty"`
	Options      []ACPConfigOptionChoice `json:"options,omitempty"`
}

// FlatChoices flattens top-level and grouped option choices in declaration order.
func (o ACPConfigOption) FlatChoices() []ACPConfigOptionChoice {
	out := make([]ACPConfigOptionChoice, 0, len(o.Options))
	for _, ch := range o.Options {
		if len(ch.Options) > 0 {
			for _, nested := range ch.Options {
				if strings.TrimSpace(nested.Value) != "" {
					out = append(out, nested)
				}
			}
			continue
		}
		if strings.TrimSpace(ch.Value) != "" {
			out = append(out, ch)
		}
	}
	return out
}

// ACPSessionResult holds the strongly-typed session metadata returned by ACP
// `session/new`, including available models and configurable session options.
type ACPSessionResult struct {
	SessionID       string
	AvailableModels []ACPAvailableModel
	CurrentModelID  string
	ConfigOptions   []ACPConfigOption
}

// ACPClient speaks JSON-RPC 2.0 ACP over a persistent `agy acp` subprocess.
type ACPClient struct {
	mp         *core.ManagedProcess
	rpc        *core.JSONRPCClient
	procCancel context.CancelFunc
	rpcTimeout time.Duration
	stopGrace  time.Duration

	mu                       sync.Mutex
	sinks                    map[string]ACPNotificationHandler
	approvalHandlers         map[string]core.RPCRequestHandler
	earlyBuffer              map[string][]ACPNotification
	suppressNotify           map[string]int
	loadedSessions           map[string]bool
	sessionConfigOpts        map[string][]ACPConfigOption
	sessionModels            map[string]string
	sessionEfforts           map[string]string
	onClose                  func(*ACPClient)
	onCloseOnce              sync.Once
	nativeSystemPromptAppend bool
	closed                   bool
	unhealthy                bool
}

// NewACPClient launches `agy acp` bound to proc.TreeGuard using a detached
// pool-level lifecycle context and performs the compliant ACP `initialize`
// handshake using ctx for handshake cancellation/timeout only.
func NewACPClient(
	ctx context.Context,
	factory core.CommandFactory,
	binary string,
	cwd string,
	env []string,
	rpcTimeout time.Duration,
	stopGrace time.Duration,
) (*ACPClient, error) {
	return newACPClientWithArgs(ctx, factory, binary, nil, cwd, env, rpcTimeout, stopGrace)
}

func newACPClientWithArgs(
	ctx context.Context,
	factory core.CommandFactory,
	binary string,
	extraArgs []string,
	cwd string,
	env []string,
	rpcTimeout time.Duration,
	stopGrace time.Duration,
) (*ACPClient, error) {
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
		stopGrace = core.DefaultStopGrace
	}
	procCtx, procCancel := context.WithCancel(context.WithoutCancel(ctx))
	mp, err := core.StartManagedProcess(procCtx, factory, binary, argv, cwd, env)
	if err != nil {
		procCancel()
		return nil, errno.HarnessExecutionError.WithMessage(err.Error()).WithCause(err)
	}
	client := &ACPClient{
		mp:                mp,
		procCancel:        procCancel,
		rpcTimeout:        rpcTimeout,
		stopGrace:         stopGrace,
		sinks:             make(map[string]ACPNotificationHandler),
		approvalHandlers:  make(map[string]core.RPCRequestHandler),
		earlyBuffer:       make(map[string][]ACPNotification),
		suppressNotify:    make(map[string]int),
		loadedSessions:    make(map[string]bool),
		sessionConfigOpts: make(map[string][]ACPConfigOption),
		sessionModels:     make(map[string]string),
		sessionEfforts:    make(map[string]string),
	}
	client.rpc = core.NewJSONRPCClient(procCtx, mp, client.dispatchServerRequest, client.dispatchNotification)
	client.watchTransportExit(procCtx)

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

func (c *ACPClient) initialize(ctx context.Context) error {
	clientInfo, err := BuildClientInfo(ClientName, ClientVersion)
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
		return errno.HarnessExecutionError.WithMessage("ACP initialize failed").WithCause(err)
	}
	if _, err := ValidateInitializeResult(res); err != nil {
		return err
	}
	if supportsNativeSystemPromptAppend(res) {
		c.mu.Lock()
		c.nativeSystemPromptAppend = true
		c.mu.Unlock()
	}
	return nil
}

// SupportsNativeSystemPromptAppend reports whether the connected ACP server
// advertised `agentCapabilities._meta.antigravity.systemPrompt.append == true`
// during the `initialize` handshake.
func (c *ACPClient) SupportsNativeSystemPromptAppend() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.nativeSystemPromptAppend
}

// SetOnClose registers a callback invoked once when Close tears down this
// client OR when the underlying `agy acp` subprocess exits unexpectedly
// (used by Adapter to revoke per-session auth files and detach idle routes
// immediately without waiting for PoolIdleTimeout).
func (c *ACPClient) SetOnClose(fn func(*ACPClient)) {
	c.mu.Lock()
	c.onClose = fn
	alreadyDead := c.closed || c.unhealthy
	c.mu.Unlock()
	if !alreadyDead && c.rpc != nil {
		select {
		case <-c.rpc.Done():
			alreadyDead = true
		default:
		}
	}
	if alreadyDead {
		c.fireOnClose()
	}
}

func (c *ACPClient) fireOnClose() {
	c.mu.Lock()
	fn := c.onClose
	c.mu.Unlock()
	if fn == nil {
		return
	}
	c.onCloseOnce.Do(func() {
		fn(c)
	})
}

// watchTransportExit listens for unexpected subprocess / JSON-RPC transport
// exits on pooled idle or active clients so session credentials and idle
// routes are revoked immediately instead of lingering until PoolIdleTimeout.
func (c *ACPClient) watchTransportExit(procCtx context.Context) {
	gopool.CtxGo(procCtx, func() {
		<-c.rpc.Done()
		c.mu.Lock()
		c.unhealthy = true
		c.sinks = make(map[string]ACPNotificationHandler)
		c.approvalHandlers = make(map[string]core.RPCRequestHandler)
		c.earlyBuffer = make(map[string][]ACPNotification)
		c.suppressNotify = make(map[string]int)
		c.loadedSessions = make(map[string]bool)
		c.sessionConfigOpts = make(map[string][]ACPConfigOption)
		c.sessionModels = make(map[string]string)
		c.sessionEfforts = make(map[string]string)
		c.mu.Unlock()
		c.fireOnClose()
	})
}

// IsSessionLoaded reports whether sessionID has already been created or loaded
// in this healthy, live ACPClient instance so subsequent turns skip duplicate
// session/load.
func (c *ACPClient) IsSessionLoaded(sessionID string) bool {
	if strings.TrimSpace(sessionID) == "" || !c.IsHealthy() {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.closed && !c.unhealthy && c.loadedSessions[sessionID]
}

// CachedSessionConfigOptions returns a defensive copy of the most recently
// observed configOptions for a loaded sessionID.
func (c *ACPClient) CachedSessionConfigOptions(sessionID string) []ACPConfigOption {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.sessionConfigOpts[sessionID])
}

// CachedSessionModel returns the last model applied on sessionID in this client.
func (c *ACPClient) CachedSessionModel(sessionID string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessionModels[sessionID]
}

// CachedSessionEffort returns the last thinking effort applied on sessionID in this client.
func (c *ACPClient) CachedSessionEffort(sessionID string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessionEfforts[sessionID]
}

// ClearEarlyBuffer discards any buffered pre-route notifications for sessionID
// (such as post-session setup or stale replay frames) before attaching live turn routes.
func (c *ACPClient) ClearEarlyBuffer(sessionID string) {
	c.mu.Lock()
	delete(c.earlyBuffer, sessionID)
	c.mu.Unlock()
}

// RegisterSessionRoutes atomically attaches both the notification consumer and
// per-session approval handler for sessionID, flushing any buffered early
// notifications in FIFO order.
func (c *ACPClient) RegisterSessionRoutes(
	sessionID string,
	handler ACPNotificationHandler,
	approvalHandler core.RPCRequestHandler,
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
func (c *ACPClient) UnregisterSessionRoutes(sessionID string) {
	c.mu.Lock()
	delete(c.sinks, sessionID)
	delete(c.approvalHandlers, sessionID)
	delete(c.earlyBuffer, sessionID)
	c.mu.Unlock()
}

// RegisterSessionSink attaches a notification consumer for sessionID and flushes
// any buffered early notifications in FIFO order.
func (c *ACPClient) RegisterSessionSink(sessionID string, handler ACPNotificationHandler) {
	c.RegisterSessionRoutes(sessionID, handler, nil)
}

// UnregisterSessionSink detaches the notification and approval consumers for sessionID.
func (c *ACPClient) UnregisterSessionSink(sessionID string) {
	c.UnregisterSessionRoutes(sessionID)
}

// NewSession calls ACP `session/new` and returns the strongly-typed session
// identifier, available model list, and configurable session options.
func (c *ACPClient) NewSession(ctx context.Context, cwd, model string) (ACPSessionResult, error) {
	res, _, err := c.NewSessionWithSystemPrompt(ctx, cwd, model, "")
	return res, err
}

// NewSessionWithSystemPrompt calls ACP `session/new`, natively passing
// `_meta.antigravity.systemPrompt.append` when systemPrompt is non-empty and
// the peer advertised `agentCapabilities._meta.antigravity.systemPrompt.append`.
// The returned bool reports whether the prompt was injected natively so callers
// know whether to fall back to first-turn `<ello_host_context>` wrapping.
func (c *ACPClient) NewSessionWithSystemPrompt(ctx context.Context, cwd, model, systemPrompt string) (ACPSessionResult, bool, error) {
	callCtx, cancel := context.WithTimeout(ctx, c.rpcTimeout)
	defer cancel()
	params := acpNewSessionParams{
		CWD:        cwd,
		MCPServers: []json.RawMessage{},
		Model:      model,
	}
	nativeInjected := false
	if sp := strings.TrimSpace(systemPrompt); sp != "" && c.SupportsNativeSystemPromptAppend() {
		params.Meta = &acpSessionMeta{
			Antigravity: &acpAntigravitySessionMeta{
				SystemPrompt: &acpSystemPromptMeta{
					Append: sp,
				},
			},
		}
		nativeInjected = true
	}
	res, err := c.rpc.Call(callCtx, "session/new", params)
	if err != nil {
		return ACPSessionResult{}, false, err
	}
	parsed := decodeACPSessionResult(res)
	if parsed.SessionID == "" {
		return ACPSessionResult{}, false, errors.New("ACP session/new returned empty sessionId")
	}
	c.mu.Lock()
	if !c.closed {
		c.loadedSessions[parsed.SessionID] = true
		c.sessionConfigOpts[parsed.SessionID] = slices.Clone(parsed.ConfigOptions)
		if appliedModel := strings.TrimSpace(parsed.CurrentModelID); appliedModel != "" {
			c.sessionModels[parsed.SessionID] = appliedModel
		}
		if modelOpt, ok := findACPConfigOption(parsed.ConfigOptions, "model"); ok && strings.TrimSpace(modelOpt.CurrentValue) != "" {
			c.sessionModels[parsed.SessionID] = strings.TrimSpace(modelOpt.CurrentValue)
		}
		if effortOpt, ok := findACPConfigOption(parsed.ConfigOptions, "thought_level"); ok && strings.TrimSpace(effortOpt.CurrentValue) != "" {
			c.sessionEfforts[parsed.SessionID] = strings.TrimSpace(effortOpt.CurrentValue)
		}
	}
	c.mu.Unlock()
	return parsed, nativeInjected, nil
}

// LoadSession resumes an existing ACP sessionId via `session/load` and returns
// any session configOptions reported by the server.
//
// Replay-isolation invariant: `agy acp` replays prior turns as `session/update`
// notifications while `session/load` executes. Because the JSON-RPC reader loop
// delivers notifications synchronously before resolving the `session/load`
// response, suppressing notifications for sessionID across the RPC call and
// clearing earlyBuffer[sessionID] guarantees historical turns never leak into
// the subsequent Prompt's live stream.
func (c *ACPClient) LoadSession(ctx context.Context, sessionID, cwd string) ([]ACPConfigOption, error) {
	c.mu.Lock()
	c.suppressNotify[sessionID]++
	delete(c.earlyBuffer, sessionID)
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if n := c.suppressNotify[sessionID] - 1; n > 0 {
			c.suppressNotify[sessionID] = n
		} else {
			delete(c.suppressNotify, sessionID)
		}
		delete(c.earlyBuffer, sessionID)
		c.mu.Unlock()
	}()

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
	opts := decodeACPConfigOptions(res)
	c.mu.Lock()
	if !c.closed {
		c.loadedSessions[sessionID] = true
		c.sessionConfigOpts[sessionID] = slices.Clone(opts)
		if modelOpt, ok := findACPConfigOption(opts, "model"); ok && strings.TrimSpace(modelOpt.CurrentValue) != "" {
			c.sessionModels[sessionID] = strings.TrimSpace(modelOpt.CurrentValue)
		}
		if effortOpt, ok := findACPConfigOption(opts, "thought_level"); ok && strings.TrimSpace(effortOpt.CurrentValue) != "" {
			c.sessionEfforts[sessionID] = strings.TrimSpace(effortOpt.CurrentValue)
		}
	}
	c.mu.Unlock()
	return opts, nil
}

// SetConfigOption calls ACP `session/set_config_option` for sessionID and
// returns the updated configOptions reported by the server when present.
func (c *ACPClient) SetConfigOption(ctx context.Context, sessionID, configID, value string) ([]ACPConfigOption, error) {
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
	opts := decodeACPConfigOptions(res)
	c.mu.Lock()
	if !c.closed && c.loadedSessions[sessionID] {
		if len(opts) > 0 {
			c.sessionConfigOpts[sessionID] = slices.Clone(opts)
			if modelOpt, ok := findACPConfigOption(opts, "model"); ok && strings.TrimSpace(modelOpt.CurrentValue) != "" {
				c.sessionModels[sessionID] = strings.TrimSpace(modelOpt.CurrentValue)
			}
			if effortOpt, ok := findACPConfigOption(opts, "thought_level"); ok && strings.TrimSpace(effortOpt.CurrentValue) != "" {
				c.sessionEfforts[sessionID] = strings.TrimSpace(effortOpt.CurrentValue)
			}
		}
		if strings.EqualFold(strings.TrimSpace(configID), "model") && strings.TrimSpace(value) != "" {
			c.sessionModels[sessionID] = strings.TrimSpace(value)
		}
		if strings.EqualFold(strings.TrimSpace(configID), "thought_level") && strings.TrimSpace(value) != "" {
			c.sessionEfforts[sessionID] = strings.TrimSpace(value)
		}
	}
	c.mu.Unlock()
	return opts, nil
}

// SetModel calls ACP `session/set_model` for sessionID when configOptions do
// not expose a selectable model option.
func (c *ACPClient) SetModel(ctx context.Context, sessionID, modelID string) error {
	callCtx, cancel := context.WithTimeout(ctx, c.rpcTimeout)
	defer cancel()
	_, err := c.rpc.Call(callCtx, "session/set_model", acpSetModelParams{
		SessionID: sessionID,
		ModelID:   modelID,
	})
	if err == nil {
		c.mu.Lock()
		if !c.closed && c.loadedSessions[sessionID] && strings.TrimSpace(modelID) != "" {
			c.sessionModels[sessionID] = strings.TrimSpace(modelID)
		}
		c.mu.Unlock()
	}
	return err
}

// ACPPromptBlock represents a text or base64 image block in ACP `session/prompt`.
type ACPPromptBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

// Prompt executes one synchronous ACP `session/prompt` turn and returns the
// decoded ACPPromptResult.
func (c *ACPClient) Prompt(ctx context.Context, sessionID, text string) (ACPPromptResult, error) {
	res, err := c.rpc.Call(ctx, "session/prompt", acpPromptParams{
		SessionID: sessionID,
		Prompt:    []acpPromptBlock{{Type: "text", Text: text}},
	})
	if err != nil {
		return ACPPromptResult{}, err
	}
	return decodeACPPromptResult(res), nil
}

// PromptBlocks executes one synchronous ACP `session/prompt` turn with explicit
// multimodal content blocks (e.g. image + text) and returns ACPPromptResult.
func (c *ACPClient) PromptBlocks(ctx context.Context, sessionID string, blocks []ACPPromptBlock) (ACPPromptResult, error) {
	res, err := c.rpc.Call(ctx, "session/prompt", acpMultimodalPromptParams{
		SessionID: sessionID,
		Prompt:    blocks,
	})
	if err != nil {
		return ACPPromptResult{}, err
	}
	return decodeACPPromptResult(res), nil
}

// CancelSession sends a `session/cancel` notification for sessionID.
func (c *ACPClient) CancelSession(sessionID string) error {
	return c.rpc.Notify("session/cancel", acpSessionIDParam{SessionID: sessionID})
}

// CloseSession requests clean disposal of sessionID on the ACP server.
func (c *ACPClient) CloseSession(ctx context.Context, sessionID string) error {
	c.mu.Lock()
	delete(c.loadedSessions, sessionID)
	delete(c.sessionConfigOpts, sessionID)
	delete(c.sessionModels, sessionID)
	delete(c.sessionEfforts, sessionID)
	c.mu.Unlock()
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := c.rpc.Call(callCtx, "session/close", acpSessionIDParam{SessionID: sessionID})
	return err
}

// PID returns the OS process ID of the underlying `agy acp` process.
func (c *ACPClient) PID() int { return c.mp.PID() }

// StderrText returns captured bounded stderr text from the ACP subprocess.
func (c *ACPClient) StderrText() string { return c.mp.StderrText() }

// MarkUnhealthy flags this client so the pool evicts it instead of reusing it.
func (c *ACPClient) MarkUnhealthy() {
	c.mu.Lock()
	c.unhealthy = true
	c.mu.Unlock()
}

// IsHealthy reports whether the client is still open, connected, and healthy.
func (c *ACPClient) IsHealthy() bool {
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
func (c *ACPClient) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.unhealthy = true
	c.sinks = make(map[string]ACPNotificationHandler)
	c.approvalHandlers = make(map[string]core.RPCRequestHandler)
	c.earlyBuffer = make(map[string][]ACPNotification)
	c.suppressNotify = make(map[string]int)
	c.loadedSessions = make(map[string]bool)
	c.sessionConfigOpts = make(map[string][]ACPConfigOption)
	c.sessionModels = make(map[string]string)
	c.sessionEfforts = make(map[string]string)
	c.mu.Unlock()

	c.fireOnClose()
	c.rpc.Close()
	if c.procCancel != nil {
		c.procCancel()
	}
	_ = c.mp.ForceKill()
	<-c.rpc.Done()
	_, _ = c.mp.Wait()
	return nil
}

func (c *ACPClient) dispatchServerRequest(ctx context.Context, method string, params json.RawMessage) (any, *core.JSONRPCError) {
	sid := strings.TrimSpace(extractACPSessionID(params))
	var fn core.RPCRequestHandler
	if sid != "" {
		c.mu.Lock()
		fn = c.approvalHandlers[sid]
		c.mu.Unlock()
	}
	if fn != nil {
		return fn(ctx, method, params)
	}
	return nil, &core.JSONRPCError{
		Code:    -32602,
		Message: fmt.Sprintf("No active route for sessionId=%q", sid),
	}
}

func (c *ACPClient) dispatchNotification(method string, params json.RawMessage) {
	sid := extractACPSessionID(params)
	if sid == "" {
		return
	}
	note := ACPNotification{Method: method, Params: params}
	c.mu.Lock()
	if c.suppressNotify[sid] > 0 {
		c.mu.Unlock()
		return
	}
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

// --- ACP Wire Frame Codecs ---

type acpFSCapabilities struct {
	ReadTextFile  bool `json:"readTextFile"`
	WriteTextFile bool `json:"writeTextFile"`
}

type acpClientCapabilities struct {
	FS       acpFSCapabilities `json:"fs"`
	Terminal bool              `json:"terminal"`
}

type acpInitializeParams struct {
	ProtocolVersion    int                   `json:"protocolVersion"`
	ClientInfo         ClientInfo            `json:"clientInfo"`
	ClientCapabilities acpClientCapabilities `json:"clientCapabilities"`
}

type acpInitializeResult struct {
	ProtocolVersion      json.RawMessage `json:"protocolVersion"`
	ProtocolVersionSnake json.RawMessage `json:"protocol_version"`
	AgentCapabilities    json.RawMessage `json:"agentCapabilities"`
}

type acpSystemPromptMeta struct {
	Append string `json:"append,omitempty"`
}

type acpAntigravitySessionMeta struct {
	SystemPrompt *acpSystemPromptMeta `json:"systemPrompt,omitempty"`
}

type acpSessionMeta struct {
	Antigravity *acpAntigravitySessionMeta `json:"antigravity,omitempty"`
}

type acpNewSessionParams struct {
	CWD        string            `json:"cwd"`
	MCPServers []json.RawMessage `json:"mcpServers"`
	Model      string            `json:"model,omitempty"`
	Meta       *acpSessionMeta   `json:"_meta,omitempty"`
}

type acpLoadSessionParams struct {
	SessionID  string            `json:"sessionId"`
	CWD        string            `json:"cwd"`
	MCPServers []json.RawMessage `json:"mcpServers"`
}

type acpPromptBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type acpPromptParams struct {
	SessionID string           `json:"sessionId"`
	Prompt    []acpPromptBlock `json:"prompt"`
}

type acpMultimodalPromptParams struct {
	SessionID string           `json:"sessionId"`
	Prompt    []ACPPromptBlock `json:"prompt"`
}

type acpSessionIDParam struct {
	SessionID string `json:"sessionId"`
}

type acpSetConfigOptionParams struct {
	SessionID string `json:"sessionId"`
	ConfigID  string `json:"configId"`
	Value     string `json:"value"`
}

type acpSetModelParams struct {
	SessionID string `json:"sessionId"`
	ModelID   string `json:"modelId"`
}

type acpSessionModelsRaw struct {
	AvailableModels      []ACPAvailableModel `json:"availableModels"`
	AvailableModelsSnake []ACPAvailableModel `json:"available_models"`
	CurrentModelID       string              `json:"currentModelId"`
	CurrentModelIDSnake  string              `json:"current_model_id"`
}

type acpSessionResultRaw struct {
	SessionID          json.RawMessage   `json:"sessionId"`
	SessionIDSnake     json.RawMessage   `json:"session_id"`
	ID                 json.RawMessage   `json:"id"`
	Models             json.RawMessage   `json:"models"`
	ConfigOptions      []ACPConfigOption `json:"configOptions"`
	ConfigOptionsSnake []ACPConfigOption `json:"config_options"`
}

type acpConfigOptionsResultRaw struct {
	ConfigOptions      []ACPConfigOption `json:"configOptions"`
	ConfigOptionsSnake []ACPConfigOption `json:"config_options"`
}

type acpSessionIDResult struct {
	SessionID      json.RawMessage `json:"sessionId"`
	SessionIDSnake json.RawMessage `json:"session_id"`
	ID             json.RawMessage `json:"id"`
}

type acpPromptResultRaw struct {
	Text  json.RawMessage `json:"text"`
	Usage json.RawMessage `json:"usage"`
}

type acpUpdateEnvelope struct {
	Update        json.RawMessage `json:"update"`
	SessionUpdate json.RawMessage `json:"sessionUpdate"`
	Type          json.RawMessage `json:"type"`
	Text          json.RawMessage `json:"text"`
	Delta         json.RawMessage `json:"delta"`
	Content       json.RawMessage `json:"content"`
	ToolCallID    json.RawMessage `json:"toolCallId"`
	ID            json.RawMessage `json:"id"`
	Title         json.RawMessage `json:"title"`
	Kind          json.RawMessage `json:"kind"`
	Name          json.RawMessage `json:"name"`
	Status        json.RawMessage `json:"status"`
	RawInput      json.RawMessage `json:"rawInput"`
	RawOutput     json.RawMessage `json:"rawOutput"`
}

type acpContentText struct {
	Text json.RawMessage `json:"text"`
}

// ValidateInitializeResult strictly validates an ACP `initialize` response
// ensuring it is a JSON object with a positive integer protocolVersion.
func ValidateInitializeResult(raw json.RawMessage) (int, error) {
	if !core.IsJSONObject(raw) {
		return 0, errno.HarnessExecutionError.WithMessage("invalid ACP initialize result: expected JSON object")
	}
	var res acpInitializeResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return 0, errno.HarnessExecutionError.WithMessage("invalid ACP initialize result: malformed JSON object")
	}
	pv := parseStrictACPProtocolVersion(res.ProtocolVersion, res.ProtocolVersionSnake)
	if pv < agyACPProtocolVersion {
		return 0, errno.HarnessExecutionError.WithMessage("invalid ACP initialize result: unsupported protocolVersion")
	}
	return pv, nil
}

// supportsNativeSystemPromptAppend tolerantly inspects an ACP `initialize`
// result payload for `agentCapabilities._meta.antigravity.systemPrompt.append == true`.
// Any schema drift or unexpected JSON type degrades safely to false without
// ever breaking ValidateInitializeResult or ACP handshake.
func supportsNativeSystemPromptAppend(raw json.RawMessage) bool {
	if !core.IsJSONObject(raw) {
		return false
	}
	var res acpInitializeResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return false
	}
	metaRaw, ok := extractJSONObjectField(res.AgentCapabilities, "_meta")
	if !ok {
		return false
	}
	agRaw, ok := extractJSONObjectField(metaRaw, "antigravity")
	if !ok {
		return false
	}
	spRaw, ok := extractJSONObjectField(agRaw, "systemPrompt")
	if !ok {
		return false
	}
	appendRaw, ok := extractJSONObjectField(spRaw, "append")
	if !ok {
		return false
	}
	var supported bool
	if err := json.Unmarshal(appendRaw, &supported); err != nil {
		return false
	}
	return supported
}

func extractJSONObjectField(objRaw json.RawMessage, key string) (json.RawMessage, bool) {
	if !core.IsJSONObject(objRaw) {
		return nil, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(objRaw, &fields); err != nil {
		return nil, false
	}
	val, exists := fields[key]
	if !exists || len(val) == 0 {
		return nil, false
	}
	return val, true
}

func parseStrictACPProtocolVersion(candidates ...json.RawMessage) int {
	for _, raw := range candidates {
		if f, ok := core.ParseStrictJSONNumber(raw); ok && f >= 1 && math.Trunc(f) == f {
			return int(f)
		}
	}
	return 0
}

func decodeACPPromptResult(raw json.RawMessage) ACPPromptResult {
	if !core.IsJSONObject(raw) {
		return ACPPromptResult{}
	}
	var parsed acpPromptResultRaw
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return ACPPromptResult{}
	}
	out := ACPPromptResult{}
	out.Text, _ = core.ExtractStrictJSONString(parsed.Text)
	if core.IsJSONObject(parsed.Usage) {
		var u ACPUsageData
		if err := json.Unmarshal(parsed.Usage, &u); err == nil {
			out.Usage = &u
		}
	}
	return out
}

func extractACPSessionID(raw json.RawMessage) string {
	if !core.IsJSONObject(raw) {
		return ""
	}
	var res acpSessionIDResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return ""
	}
	s1, _ := core.ExtractStrictJSONString(res.SessionID)
	s2, _ := core.ExtractStrictJSONString(res.SessionIDSnake)
	s3, _ := core.ExtractStrictJSONString(res.ID)
	return core.FirstNonEmpty(s1, s2, s3)
}

func decodeACPSessionResult(raw json.RawMessage) ACPSessionResult {
	if !core.IsJSONObject(raw) {
		return ACPSessionResult{}
	}
	var parsed acpSessionResultRaw
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return ACPSessionResult{}
	}
	s1, _ := core.ExtractStrictJSONString(parsed.SessionID)
	s2, _ := core.ExtractStrictJSONString(parsed.SessionIDSnake)
	s3, _ := core.ExtractStrictJSONString(parsed.ID)
	out := ACPSessionResult{
		SessionID: core.FirstNonEmpty(s1, s2, s3),
	}
	if len(parsed.ConfigOptions) > 0 {
		out.ConfigOptions = parsed.ConfigOptions
	} else if len(parsed.ConfigOptionsSnake) > 0 {
		out.ConfigOptions = parsed.ConfigOptionsSnake
	}
	if core.IsJSONObject(parsed.Models) {
		var modelsRaw acpSessionModelsRaw
		if err := json.Unmarshal(parsed.Models, &modelsRaw); err == nil {
			if len(modelsRaw.AvailableModels) > 0 {
				out.AvailableModels = modelsRaw.AvailableModels
			} else if len(modelsRaw.AvailableModelsSnake) > 0 {
				out.AvailableModels = modelsRaw.AvailableModelsSnake
			}
			out.CurrentModelID = core.FirstNonEmpty(
				strings.TrimSpace(modelsRaw.CurrentModelID),
				strings.TrimSpace(modelsRaw.CurrentModelIDSnake),
			)
		}
	}
	return out
}

func decodeACPConfigOptions(raw json.RawMessage) []ACPConfigOption {
	if !core.IsJSONObject(raw) {
		return nil
	}
	var parsed acpConfigOptionsResultRaw
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	if len(parsed.ConfigOptions) > 0 {
		return parsed.ConfigOptions
	}
	if len(parsed.ConfigOptionsSnake) > 0 {
		return parsed.ConfigOptionsSnake
	}
	return nil
}

// ComputeEnvHash returns a deterministic 64-bit FNV-1a hex digest of sorted
// sanitized environment entries using stdlib hash/fnv.
func ComputeEnvHash(env []string) string {
	sorted := make([]string, len(env))
	copy(sorted, env)
	slices.Sort(sorted)
	h := fnv.New64a()
	nul := []byte{0}
	for _, kv := range sorted {
		_, _ = h.Write([]byte(kv))
		_, _ = h.Write(nul)
	}
	return fmt.Sprintf("%016x", h.Sum64())
}

// ParseACPUpdate maps an ACP `session/update` notification into a typed ACPUpdate.
func ParseACPUpdate(params json.RawMessage) ACPUpdate {
	if !core.IsJSONObject(params) {
		return ACPUpdate{}
	}
	var root acpUpdateEnvelope
	if err := json.Unmarshal(params, &root); err != nil {
		return ACPUpdate{}
	}
	update := root
	if core.IsJSONObject(root.Update) {
		var nested acpUpdateEnvelope
		if err := json.Unmarshal(root.Update, &nested); err == nil {
			update = nested
		}
	}
	su, _ := core.ExtractStrictJSONString(update.SessionUpdate)
	ty, _ := core.ExtractStrictJSONString(update.Type)
	kind := strings.TrimSpace(core.FirstNonEmpty(su, ty))
	out := ACPUpdate{Kind: kind}
	switch kind {
	case "agent_message_chunk", "text_delta", "agent_thought_chunk", "thinking_delta":
		out.Text = extractACPContentText(update)
	case "tool_call", "tool_call_update":
		tid, _ := core.ExtractStrictJSONString(update.ToolCallID)
		id, _ := core.ExtractStrictJSONString(update.ID)
		title, _ := core.ExtractStrictJSONString(update.Title)
		uKind, _ := core.ExtractStrictJSONString(update.Kind)
		name, _ := core.ExtractStrictJSONString(update.Name)
		status, _ := core.ExtractStrictJSONString(update.Status)
		out.ToolID = core.FirstNonEmpty(tid, id, "tool")
		out.ToolName = core.FirstNonEmpty(title, uKind, name, "tool")
		out.ToolKind = strings.ToLower(strings.TrimSpace(uKind))
		out.Status = strings.ToLower(strings.TrimSpace(status))
		out.RawInput = core.CloneRawJSON(update.RawInput)
		out.RawOutput = core.CloneRawJSON(update.RawOutput)
	}
	return out
}

func extractACPContentText(update acpUpdateEnvelope) string {
	if s, ok := core.ExtractStrictJSONString(update.Text); ok && s != "" {
		return s
	}
	if s, ok := core.ExtractStrictJSONString(update.Delta); ok && s != "" {
		return s
	}
	if core.IsJSONObject(update.Content) {
		var content acpContentText
		if err := json.Unmarshal(update.Content, &content); err == nil {
			if s, ok := core.ExtractStrictJSONString(content.Text); ok {
				return s
			}
		}
	}
	return ""
}
