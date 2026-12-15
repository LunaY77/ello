package harness

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// MinCodexVersion is the recommended minimum Codex CLI version.
const MinCodexVersion = "0.20.0"

// DefaultCodexCommands lists canonical Codex slash commands.
var DefaultCodexCommands = []SlashCommandSpec{
	{Name: "/compact", Description: "Compact active Codex thread context", Source: "provider"},
	{Name: "/diff", Description: "Inspect workspace git diff", Source: "provider"},
	{Name: "/review", Description: "Run Codex code review on changes", Source: "provider"},
	{Name: "/model", Description: "Switch Codex model", Source: "provider"},
}

// DefaultCodexModels lists default Codex models when live model/list is unavailable.
var DefaultCodexModels = []ModelCapabilitySchema{
	{
		ModelID:          "gpt-5.4",
		DisplayName:      "GPT-5.4",
		RoutingGroup:     strPtr("Codex"),
		ContextWindow:    400_000,
		Available:        true,
		EffortLevels:     []string{"low", "medium", "high", "xhigh"},
		Fast:             true,
		Ultracode:        false,
		SupportsVision:   true,
		PricingPerMTok:   map[string]float64{"input": 2.5, "output": 10.0, "cache_read": 0.25},
		ProviderCommands: DefaultCodexCommands,
	},
	{
		ModelID:          "gpt-5.3-codex",
		DisplayName:      "GPT-5.3 Codex",
		RoutingGroup:     strPtr("Codex"),
		ContextWindow:    272_000,
		Available:        true,
		EffortLevels:     []string{"low", "medium", "high", "xhigh"},
		Fast:             true,
		Ultracode:        false,
		SupportsVision:   true,
		PricingPerMTok:   map[string]float64{"input": 1.5, "output": 6.0, "cache_read": 0.15},
		ProviderCommands: DefaultCodexCommands,
	},
}

// CodexApprovalPolicy maps unified Ello permission modes to Codex app-server
// approvalPolicy and sandbox values.
func CodexApprovalPolicy(mode permission.Mode) (approvalPolicy, sandbox string) {
	switch mode {
	case permission.ModeAsk:
		return "untrusted", "workspace-write"
	case permission.ModeAcceptEdits:
		return "on-request", "workspace-write"
	case permission.ModeSmartAuto:
		return "on-failure", "workspace-write"
	case permission.ModeFullAccess:
		return "never", "danger-full-access"
	default:
		return "on-request", "workspace-write"
	}
}

// CodexOptions configures a CodexAdapter instance.
type CodexOptions struct {
	Binary               string
	CmdFactory           CommandFactory
	VersionProber        VersionProber
	DefaultContextWindow int64
	StopGrace            time.Duration
	RPCTimeout           time.Duration
	Redactor             *eventbus.SecretRedactor
	Clock                func() time.Time
}

// CodexAdapter bridges Ello runs to `codex app-server` over bidirectional
// JSON-RPC 2.0 stdio with TreeGuard process-tree isolation, approval RPCs,
// and SecretRedactor scrubbing.
type CodexAdapter struct {
	binary               string
	cmdFactory           CommandFactory
	versionProber        VersionProber
	defaultContextWindow int64
	stopGrace            time.Duration
	rpcTimeout           time.Duration
	redactor             *eventbus.SecretRedactor
	clock                func() time.Time
}

// NewCodexAdapter constructs a CodexAdapter.
func NewCodexAdapter(opts CodexOptions) *CodexAdapter {
	bin := strings.TrimSpace(opts.Binary)
	if bin == "" {
		bin = "codex"
	}
	ctxWin := opts.DefaultContextWindow
	if ctxWin <= 0 {
		ctxWin = 400_000
	}
	grace := opts.StopGrace
	if grace <= 0 {
		grace = defaultStopGrace
	}
	rpcTimeout := opts.RPCTimeout
	if rpcTimeout <= 0 {
		rpcTimeout = 20 * time.Second
	}
	prober := opts.VersionProber
	if prober == nil {
		prober = DefaultVersionProber(opts.CmdFactory)
	}
	return &CodexAdapter{
		binary:               bin,
		cmdFactory:           opts.CmdFactory,
		versionProber:        prober,
		defaultContextWindow: ctxWin,
		stopGrace:            grace,
		rpcTimeout:           rpcTimeout,
		redactor:             defaultRedactor(opts.Redactor),
		clock:                opts.Clock,
	}
}

// ID returns session.HarnessCodex.
func (a *CodexAdapter) ID() session.HarnessID {
	return session.HarnessCodex
}

// Capabilities declares Codex app-server's runtime capabilities.
func (a *CodexAdapter) Capabilities() Capabilities {
	return Capabilities{
		StreamingText:         true,
		StreamingReasoning:    true,
		StreamingToolEvents:   true,
		LiveSteer:             true,
		MidRunModelSwitch:     false,
		NativeForkAtHead:      true,
		NativeForkAnyNode:     false,
		NativeRewindAnyNode:   true,
		NativeCompact:         true,
		InlineToolApproval:    true,
		ExactContextBreakdown: false,
		PromptSuggestions:     false,
		SupportsSmartAuto:     true,
	}
}

// Probe inspects local `codex` CLI availability, version, and model schemas.
func (a *CodexAdapter) Probe(ctx context.Context) (ProbeResult, error) {
	installed, ver := a.versionProber(ctx, a.binary)
	var cliVer *string
	if ver != "" {
		cliVer = &ver
	}
	upgradeAvail := false
	var upgradeHint *string
	if installed && ver != "" && VersionIsBelow(ver, MinCodexVersion) {
		upgradeAvail = true
		hint := fmt.Sprintf("Codex CLI %s is below recommended minimum %s.", ver, MinCodexVersion)
		upgradeHint = &hint
	}
	models := make([]ModelCapabilitySchema, 0, len(DefaultCodexModels))
	for _, m := range DefaultCodexModels {
		mc := m
		mc.Available = installed && m.Available
		mc.CLIVersion = cliVer
		mc.UpgradeHint = upgradeHint
		models = append(models, mc)
	}
	authMode := AuthModeUnknown
	if installed {
		authMode = AuthModePersonalSubscription
	}
	return ProbeResult{
		HarnessID:        session.HarnessCodex,
		Installed:        installed,
		Healthy:          installed,
		AuthMode:         authMode,
		CLIVersion:       cliVer,
		UpgradeAvailable: upgradeAvail,
		UpgradeHint:      upgradeHint,
		Capabilities:     a.Capabilities(),
		Models:           models,
		ProviderCommands: DefaultCodexCommands,
		SkillRoots:       []string{},
		CircuitBreaker:   CircuitBreakerSnapshot{State: "closed"},
		ProbedAt:         nowISO(a.clock),
	}, nil
}

// Start spawns `codex app-server`, runs the JSON-RPC handshake (`initialize` ->
// `initialized` -> `thread/start|thread/resume` -> `turn/start`), and returns
// a live RunHandle streaming notifications into req.EventSink.
func (a *CodexAdapter) Start(ctx context.Context, req RunRequest) (RunHandle, error) {
	req.HarnessID = session.HarnessCodex
	redactor := defaultRedactor(req.Redactor)
	if req.Redactor == nil {
		redactor = a.redactor
	}
	env := FilterSubprocessEnv(baseHostEnv(), req.Boundary.Env, req.Boundary.ExtraPass)
	mp, err := startManagedProcess(ctx, a.cmdFactory, a.binary, []string{"app-server"}, req.Boundary.CWD, env)
	if err != nil {
		return nil, errno.HarnessProcessError.WithMessage(redactor.RedactText(err.Error())).WithCause(err)
	}

	h := &codexHandle{
		runID:         req.RunID,
		mp:            mp,
		req:           req,
		redactor:      redactor,
		stopGrace:     a.stopGrace,
		rpcTimeout:    a.rpcTimeout,
		contextWindow: a.defaultContextWindow,
		turnDone:      make(chan struct{}),
		done:          make(chan struct{}),
	}
	h.rpc = NewJSONRPCClient(ctx, mp, h.handleServerRPC, h.handleNotification)

	if err := h.bootstrapTurn(ctx); err != nil {
		h.rpc.Close()
		_ = mp.forceKill()
		<-h.rpc.Done()
		_, _ = mp.wait()
		return nil, errno.HarnessProcessError.WithMessage(redactor.RedactText(err.Error())).WithCause(err)
	}

	gopool.CtxGo(ctx, func() {
		h.waitLoop(ctx)
	})
	return h, nil
}

// Close releases adapter-level resources (no-op for stateless CodexAdapter).
func (a *CodexAdapter) Close() error {
	return nil
}

type codexHandle struct {
	runID         string
	mp            *managedProcess
	rpc           *JSONRPCClient
	req           RunRequest
	redactor      *eventbus.SecretRedactor
	stopGrace     time.Duration
	rpcTimeout    time.Duration
	contextWindow int64

	mu             sync.Mutex
	threadID       string
	turnID         string
	textChunks     []string
	thinkingChunks []string
	inputTokens    int64
	outputTokens   int64
	cacheRead      int64
	contextTokens  int64
	terminalErr    error
	turnCompleted  bool
	cancelled      bool
	outcome        session.RunOutcome
	waitErr        error
	turnOnce       sync.Once
	turnDone       chan struct{}
	done           chan struct{}
}

// RunID returns the active run identifier.
func (h *codexHandle) RunID() string { return h.runID }

// PID returns the OS process ID of the Codex app-server subprocess.
func (h *codexHandle) PID() int { return h.mp.pid }

func (h *codexHandle) bootstrapTurn(ctx context.Context) error {
	callCtx, cancel := context.WithTimeout(ctx, h.rpcTimeout)
	defer cancel()

	if _, err := h.rpc.Call(callCtx, "initialize", map[string]any{
		"clientInfo": map[string]any{"name": "ello", "version": "1.0.0"},
	}); err != nil {
		return fmt.Errorf("codex initialize: %w", err)
	}
	if err := h.rpc.Notify("initialized", map[string]any{}); err != nil {
		return fmt.Errorf("codex initialized notify: %w", err)
	}
	threadID, err := h.startOrResumeThread(callCtx)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.threadID = threadID
	h.mu.Unlock()

	prompt := RenderRunInputs(h.req.Inputs)
	if h.req.HandoffMarkdown != "" {
		prompt = strings.TrimSpace(h.req.HandoffMarkdown + "\n\n" + prompt)
	}
	turnParams := map[string]any{
		"threadId": threadID,
		"input": []map[string]any{
			{"type": "text", "text": prompt},
		},
	}
	if h.req.Model != "" {
		turnParams["model"] = h.req.Model
	}
	if h.req.Effort != "" {
		turnParams["effort"] = h.req.Effort
	}
	res, err := h.rpc.Call(callCtx, "turn/start", turnParams)
	if err != nil {
		return fmt.Errorf("codex turn/start: %w", err)
	}
	if m, ok := res.(map[string]any); ok {
		turnID := firstNonEmpty(asString(m["turnId"]), nestedString(m, "turn", "id"))
		h.mu.Lock()
		h.turnID = turnID
		h.mu.Unlock()
	}
	return nil
}

func (h *codexHandle) startOrResumeThread(ctx context.Context) (string, error) {
	approvalPol, sandbox := CodexApprovalPolicy(h.req.PermissionMode)
	if h.req.HarnessRef != nil && strings.TrimSpace(*h.req.HarnessRef) != "" {
		res, err := h.rpc.Call(ctx, "thread/resume", map[string]any{
			"threadId":       strings.TrimSpace(*h.req.HarnessRef),
			"cwd":            h.req.Boundary.CWD,
			"approvalPolicy": approvalPol,
			"sandbox":        sandbox,
		})
		if err == nil {
			if tid := extractCodexThreadID(res); tid != "" {
				return tid, nil
			}
		}
	}
	params := map[string]any{
		"cwd":            h.req.Boundary.CWD,
		"approvalPolicy": approvalPol,
		"sandbox":        sandbox,
	}
	if h.req.Model != "" {
		params["model"] = h.req.Model
	}
	if sp := strings.TrimSpace(h.req.SystemPrompt); sp != "" {
		params["developerInstructions"] = sp
	}
	res, err := h.rpc.Call(ctx, "thread/start", params)
	if err != nil {
		return "", fmt.Errorf("codex thread/start: %w", err)
	}
	tid := extractCodexThreadID(res)
	if tid == "" {
		return "", fmt.Errorf("codex thread/start returned empty threadId")
	}
	return tid, nil
}

// Steer sends a live turn/steer JSON-RPC call to the active Codex turn.
func (h *codexHandle) Steer(ctx context.Context, item session.RunInputItem) (bool, error) {
	text := strings.TrimSpace(item.Text)
	if text == "" {
		return false, nil
	}
	h.mu.Lock()
	tid, turnID := h.threadID, h.turnID
	h.mu.Unlock()
	if tid == "" {
		return false, nil
	}
	callCtx, cancel := context.WithTimeout(ctx, h.rpcTimeout)
	defer cancel()
	_, err := h.rpc.Call(callCtx, "turn/steer", map[string]any{
		"threadId": tid,
		"turnId":   turnID,
		"input":    []map[string]any{{"type": "text", "text": text}},
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

// Cancel sends turn/interrupt and gracefully terminates the Codex process tree.
func (h *codexHandle) Cancel(ctx context.Context) error {
	h.mu.Lock()
	h.cancelled = true
	tid, turnID := h.threadID, h.turnID
	h.mu.Unlock()

	if tid != "" {
		intCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, _ = h.rpc.Call(intCtx, "turn/interrupt", map[string]any{
			"threadId": tid,
			"turnId":   turnID,
		})
		cancel()
	}
	h.rpc.Close()
	return h.mp.terminate(ctx, h.stopGrace)
}

// ForceKill immediately destroys the Codex app-server process tree.
func (h *codexHandle) ForceKill(_ context.Context) error {
	h.mu.Lock()
	h.cancelled = true
	h.mu.Unlock()
	h.rpc.Close()
	return h.mp.forceKill()
}

// Wait blocks until the Codex turn finishes or ctx is cancelled.
func (h *codexHandle) Wait(ctx context.Context) (session.RunOutcome, error) {
	select {
	case <-h.done:
		return h.outcome, h.waitErr
	case <-ctx.Done():
		_ = h.Cancel(context.WithoutCancel(ctx))
		<-h.done
		return h.outcome, ctx.Err()
	}
}

func (h *codexHandle) waitLoop(ctx context.Context) {
	defer close(h.done)
	select {
	case <-h.turnDone:
		h.rpc.Close()
		graceTimer := time.NewTimer(h.stopGrace)
		select {
		case <-h.rpc.Done():
			graceTimer.Stop()
		case <-graceTimer.C:
			_ = h.mp.terminate(context.WithoutCancel(ctx), h.stopGrace)
			<-h.rpc.Done()
		}
	case <-h.rpc.Done():
	case <-ctx.Done():
		_ = h.Cancel(context.WithoutCancel(ctx))
		<-h.rpc.Done()
	}
	exitCode, waitErr := h.mp.wait()
	h.outcome, h.waitErr = h.buildOutcome(ctx, exitCode, waitErr)
}

func (h *codexHandle) handleServerRPC(ctx context.Context, method string, params map[string]any) (any, *JSONRPCError) {
	switch method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "execCommandApproval", "applyPatchApproval":
		return h.decideApprovalRPC(ctx, method, params), nil
	default:
		return map[string]any{"decision": "decline"}, nil
	}
}

func (h *codexHandle) decideApprovalRPC(ctx context.Context, method string, params map[string]any) map[string]any {
	toolName := "bash"
	if strings.Contains(strings.ToLower(method), "file") || strings.Contains(strings.ToLower(method), "patch") {
		toolName = "file_edit"
	}
	reqID := firstNonEmpty(asString(params["itemId"]), asString(params["callId"]), method)
	safeArgs := h.redactor.RedactToolOutput(toolName, params, eventbus.ToolRedactionMeta{})
	emitEvent(h.req, session.EventApprovalRequested, map[string]any{
		"request_id": reqID,
		"tool_name":  toolName,
		"arguments":  safeArgs,
	})
	decision := ApprovalDecision{Approved: false, Reason: "No approval bridge configured."}
	if h.req.Approval != nil {
		if dec, err := h.req.Approval.Decide(ctx, ApprovalRequest{
			RequestID:      reqID,
			RunID:          h.req.RunID,
			SessionID:      h.req.SessionID,
			BotID:          h.req.BotID,
			HarnessID:      session.HarnessCodex,
			ToolName:       toolName,
			Arguments:      params,
			PermissionMode: h.req.PermissionMode,
			CWD:            h.req.Boundary.CWD,
		}); err == nil {
			decision = dec
		}
	}
	emitEvent(h.req, session.EventApprovalResolved, map[string]any{
		"request_id": reqID,
		"approved":   decision.Approved,
		"reason":     decision.Reason,
	})
	if decision.Approved {
		return map[string]any{"decision": "accept"}
	}
	return map[string]any{"decision": "decline", "reason": decision.Reason}
}

func (h *codexHandle) handleNotification(method string, params map[string]any) {
	switch method {
	case "item/agentMessage/delta":
		if delta := asString(params["delta"]); delta != "" {
			h.mu.Lock()
			h.textChunks = append(h.textChunks, delta)
			h.mu.Unlock()
			emitEvent(h.req, session.EventTextDelta, map[string]any{"delta": delta})
		}
	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		if delta := asString(params["delta"]); delta != "" {
			h.mu.Lock()
			h.thinkingChunks = append(h.thinkingChunks, delta)
			h.mu.Unlock()
			emitEvent(h.req, session.EventThinkingDelta, map[string]any{"delta": delta})
		}
	case "item/started":
		h.handleItemStarted(params)
	case "item/completed":
		h.handleItemCompleted(params)
	case "thread/tokenUsage/updated":
		h.handleTokenUsage(params)
	case "turn/completed":
		h.handleTurnCompleted(params)
	case "turn/failed", "error":
		h.handleTurnError(params)
	}
}

func (h *codexHandle) handleItemStarted(params map[string]any) {
	item, ok := params["item"].(map[string]any)
	if !ok {
		return
	}
	itemType := asString(item["type"])
	if itemType == "agentMessage" || itemType == "userMessage" || itemType == "reasoning" {
		return
	}
	callID := firstNonEmpty(asString(item["id"]), itemType)
	emitEvent(h.req, session.EventToolStarted, map[string]any{
		"call_id":       callID,
		"name":          itemType,
		"display_title": itemType,
		"arguments":     h.redactor.RedactToolOutput(itemType, item, eventbus.ToolRedactionMeta{}),
	})
}

func (h *codexHandle) handleItemCompleted(params map[string]any) {
	item, ok := params["item"].(map[string]any)
	if !ok {
		return
	}
	itemType := asString(item["type"])
	if itemType == "agentMessage" {
		if text := asString(item["text"]); text != "" {
			h.mu.Lock()
			empty := len(h.textChunks) == 0
			if empty {
				h.textChunks = append(h.textChunks, text)
			}
			h.mu.Unlock()
			if empty {
				emitEvent(h.req, session.EventTextDelta, map[string]any{"delta": text})
			}
		}
		return
	}
	if itemType == "userMessage" || itemType == "reasoning" {
		return
	}
	callID := firstNonEmpty(asString(item["id"]), itemType)
	outcome := "ok"
	if status := asString(item["status"]); status == "failed" || status == "declined" {
		outcome = "failed"
	}
	emitEvent(h.req, session.EventToolFinished, map[string]any{
		"call_id": callID,
		"name":    itemType,
		"outcome": outcome,
		"output":  h.redactor.RedactToolOutput(itemType, item["aggregatedOutput"], eventbus.ToolRedactionMeta{}),
	})
}

func (h *codexHandle) handleTokenUsage(params map[string]any) {
	usage, ok := params["tokenUsage"].(map[string]any)
	if !ok {
		usage = params
	}
	total, ok := usage["total"].(map[string]any)
	if !ok {
		total = usage
	}
	inp := firstPositiveInt64(total, "inputTokens", "input_tokens")
	out := firstPositiveInt64(total, "outputTokens", "output_tokens")
	cr := firstPositiveInt64(total, "cachedInputTokens", "cache_read_tokens")
	win := firstPositiveInt64(usage, "modelContextWindow", "context_window")
	if win <= 0 {
		win = h.contextWindow
	}
	h.mu.Lock()
	prev := h.contextTokens
	h.inputTokens = inp
	h.outputTokens = out
	h.cacheRead = cr
	h.contextTokens = inp + out
	h.contextWindow = win
	h.mu.Unlock()
	emitEvent(h.req, session.EventContextUpdated, map[string]any{
		"tokens":      inp + out,
		"prev_tokens": prev,
		"window":      win,
	})
}

func (h *codexHandle) handleTurnCompleted(params map[string]any) {
	if turn, ok := params["turn"].(map[string]any); ok {
		if status := asString(turn["status"]); status == "failed" {
			h.handleTurnError(turn)
			return
		}
	}
	h.mu.Lock()
	h.turnCompleted = true
	h.mu.Unlock()
	h.turnOnce.Do(func() { close(h.turnDone) })
}

func (h *codexHandle) handleTurnError(params map[string]any) {
	msg := firstNonEmpty(
		nestedString(params, "error", "message"),
		asString(params["message"]),
		"Codex turn failed",
	)
	msg = h.redactor.RedactText(msg)
	h.mu.Lock()
	h.terminalErr = errno.HarnessProcessError.WithMessage(msg)
	h.mu.Unlock()
	emitEvent(h.req, session.EventError, map[string]any{
		"code":    errno.HarnessProcessError.Key,
		"message": msg,
	})
	h.turnOnce.Do(func() { close(h.turnDone) })
}

func (h *codexHandle) buildOutcome(ctx context.Context, exitCode int, waitErr error) (session.RunOutcome, error) {
	h.mu.Lock()
	cancelled := h.cancelled
	termErr := h.terminalErr
	turnCompleted := h.turnCompleted
	text := strings.Join(h.textChunks, "")
	tid := h.threadID
	usage := &session.RunUsage{
		InputTokens:     h.inputTokens,
		OutputTokens:    h.outputTokens,
		CacheReadTokens: h.cacheRead,
	}
	ctxTokens := h.contextTokens
	ctxWin := h.contextWindow
	h.mu.Unlock()

	outcome := session.RunOutcome{
		Status:        session.RunStatusCompleted,
		AssistantText: text,
		HarnessRef:    strPtr(tid),
		Usage:         usage,
		ContextTokens: ctxTokens,
		ContextWindow: ctxWin,
	}
	if cancelled || ctx.Err() != nil {
		outcome.Status = session.RunStatusCancelled
		return outcome, nil
	}
	if termErr != nil {
		outcome.Status = session.RunStatusFailed
		code := extractErrKey(termErr)
		msg := h.redactor.RedactText(termErr.Error())
		outcome.ErrorCode = &code
		outcome.ErrorMessage = &msg
		return outcome, nil
	}
	if !turnCompleted {
		stderrClean := h.redactor.RedactText(strings.TrimSpace(h.mp.stderrText()))
		msg := firstNonEmpty(stderrClean, fmt.Sprintf("codex disconnected before turn/completed (exit %d)", exitCode))
		if waitErr != nil && stderrClean == "" {
			msg = h.redactor.RedactText(waitErr.Error())
		}
		code := errno.HarnessProcessError.Key
		outcome.Status = session.RunStatusFailed
		outcome.ErrorCode = &code
		outcome.ErrorMessage = &msg
		return outcome, nil
	}
	return outcome, nil
}

func extractCodexThreadID(res any) string {
	m, ok := res.(map[string]any)
	if !ok {
		return ""
	}
	return firstNonEmpty(asString(m["threadId"]), nestedString(m, "thread", "id"), asString(m["id"]))
}

func nestedString(m map[string]any, key1, key2 string) string {
	sub, ok := m[key1].(map[string]any)
	if !ok {
		return ""
	}
	return asString(sub[key2])
}
