package harness

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// AgyOptions configures an AgyAdapter instance.
type AgyOptions struct {
	Binary               string
	HomeDir              string
	CmdFactory           CommandFactory
	VersionProber        VersionProber
	QuotaProbeFunc       AgyUsageProbeFunc
	DefaultContextWindow int64
	StopGrace            time.Duration
	RPCTimeout           time.Duration
	PoolIdleTimeout      time.Duration
	PoolMaxClients       int
	LoginTimeout         time.Duration
	Redactor             *eventbus.SecretRedactor
	Clock                func() time.Time
}

// AgyAdapter bridges Ello runs to Google Antigravity (`agy --acp`) with pooled
// ACP processes, Google OAuth sign-in state machine, ToS circuit breaker, and
// zero-billing `/usage` quota polling.
type AgyAdapter struct {
	binary               string
	homeDir              string
	cmdFactory           CommandFactory
	versionProber        VersionProber
	defaultContextWindow int64
	stopGrace            time.Duration
	rpcTimeout           time.Duration
	redactor             *eventbus.SecretRedactor
	clock                func() time.Time

	Breaker *AgyCircuitBreaker
	Pool    *AgyACPPool
	SignIn  *AgySignInManager
	Quota   *AgyQuotaPoller
}

// NewAgyAdapter constructs a fully wired AgyAdapter.
func NewAgyAdapter(opts AgyOptions) *AgyAdapter {
	bin := strings.TrimSpace(opts.Binary)
	if bin == "" {
		bin = "agy"
	}
	ctxWin := opts.DefaultContextWindow
	if ctxWin <= 0 {
		ctxWin = 1_000_000
	}
	grace := opts.StopGrace
	if grace <= 0 {
		grace = defaultStopGrace
	}
	rpcTimeout := opts.RPCTimeout
	if rpcTimeout <= 0 {
		rpcTimeout = defaultAgyACPRPTimeout
	}
	prober := opts.VersionProber
	if prober == nil {
		prober = DefaultVersionProber(opts.CmdFactory)
	}
	redactor := defaultRedactor(opts.Redactor)
	breaker := NewAgyCircuitBreaker(opts.Clock)

	adapter := &AgyAdapter{
		binary:               bin,
		homeDir:              opts.HomeDir,
		cmdFactory:           opts.CmdFactory,
		versionProber:        prober,
		defaultContextWindow: ctxWin,
		stopGrace:            grace,
		rpcTimeout:           rpcTimeout,
		redactor:             redactor,
		clock:                opts.Clock,
		Breaker:              breaker,
	}

	adapter.Pool = NewAgyACPPool(ACPPoolOptions{
		IdleTimeout: opts.PoolIdleTimeout,
		MaxClients:  opts.PoolMaxClients,
		Clock:       opts.Clock,
		Dial: func(ctx context.Context, key ACPPoolKey, cwd string, env []string) (*AgyACPClient, error) {
			return NewAgyACPClient(ctx, opts.CmdFactory, key.Binary, cwd, env, rpcTimeout, grace)
		},
	})

	adapter.Quota = NewAgyQuotaPoller(AgyQuotaOptions{
		Binary:          bin,
		CmdFactory:      opts.CmdFactory,
		ProbeFunc:       opts.QuotaProbeFunc,
		Breaker:         breaker,
		LoginRevisionFn: adapter.Pool.LoginRevision,
		Redactor:        redactor,
		Clock:           opts.Clock,
	})

	adapter.SignIn = NewAgySignInManager(AgySignInOptions{
		Binary:     bin,
		CmdFactory: opts.CmdFactory,
		Timeout:    opts.LoginTimeout,
		StopGrace:  grace,
		Clock:      opts.Clock,
		Redactor:   redactor,
		Breaker:    breaker,
		OnSignedIn: func() {
			adapter.Pool.EvictAll(true)
			adapter.Quota.InvalidateOnSignIn()
		},
	})

	return adapter
}

// ID returns session.HarnessAgy.
func (a *AgyAdapter) ID() session.HarnessID {
	return session.HarnessAgy
}

// Capabilities declares AGY ACP's runtime capabilities.
func (a *AgyAdapter) Capabilities() Capabilities {
	return Capabilities{
		StreamingText:         true,
		StreamingReasoning:    true,
		StreamingToolEvents:   true,
		LiveSteer:             false,
		MidRunModelSwitch:     false,
		NativeForkAtHead:      false,
		NativeForkAnyNode:     false,
		NativeRewindAnyNode:   false,
		NativeCompact:         true,
		InlineToolApproval:    true,
		ExactContextBreakdown: false,
		PromptSuggestions:     false,
		SupportsSmartAuto:     true,
	}
}

// Probe inspects local `agy` CLI availability, version, auth state, folded
// model families, and ToS circuit-breaker status.
func (a *AgyAdapter) Probe(ctx context.Context) (ProbeResult, error) {
	installed, ver := a.versionProber(ctx, a.binary)
	var cliVer *string
	if ver != "" {
		cliVer = &ver
	}
	upgradeAvail := false
	var upgradeHint *string
	if installed && ver != "" && VersionIsBelow(ver, MinAgyVersion) {
		upgradeAvail = true
		hint := fmt.Sprintf("AGY CLI %s is below recommended minimum %s.", ver, MinAgyVersion)
		upgradeHint = &hint
	}
	breakerSnap := a.Breaker.Snapshot()
	healthy := installed && breakerSnap.State == "closed"
	models := FoldAgyModelFamilies(DefaultAgyModels)
	for i := range models {
		models[i].Available = healthy && models[i].Available
		models[i].CLIVersion = cliVer
		models[i].UpgradeHint = upgradeHint
	}
	var authBool *bool
	authStatus := a.SignIn.Status()
	if authStatus.Authenticated != nil {
		v := *authStatus.Authenticated
		authBool = &v
	} else if authStatus.Flow != nil && authStatus.Flow.Phase == AgySignInSignedIn {
		t := true
		authBool = &t
	}
	authMode := AuthModeUnknown
	if installed {
		authMode = AuthModePersonalSubscription
	}
	return ProbeResult{
		HarnessID:        session.HarnessAgy,
		Installed:        installed,
		Healthy:          healthy,
		Authenticated:    authBool,
		AuthMode:         authMode,
		CLIVersion:       cliVer,
		UpgradeAvailable: upgradeAvail,
		UpgradeHint:      upgradeHint,
		Capabilities:     a.Capabilities(),
		Models:           models,
		ProviderCommands: DefaultAgyCommands,
		SkillRoots:       []string{},
		CircuitBreaker:   breakerSnap,
		ProbedAt:         nowISO(a.clock),
	}, nil
}

// Start acquires a pooled `agy acp` client (after asserting the ToS circuit
// breaker is closed), initializes or resumes the ACP session, and streams
// updates into req.EventSink via gopool.CtxGo.
func (a *AgyAdapter) Start(ctx context.Context, req RunRequest) (RunHandle, error) {
	if err := a.Breaker.AssertClosed(); err != nil {
		return nil, err
	}
	req.HarnessID = session.HarnessAgy
	redactor := defaultRedactor(req.Redactor)
	if req.Redactor == nil {
		redactor = a.redactor
	}
	env := SanitizeAgyACPEnvWithExtraPass(baseHostEnv(), req.Boundary.Env, req.Boundary.ExtraPass)
	key := a.buildPoolKey(env)
	client, err := a.Pool.Acquire(ctx, key, req.Boundary.CWD, env)
	if err != nil {
		return nil, a.classifyAndMaybeTrip(redactor.RedactText(err.Error()), err)
	}

	h := &agyHandle{
		runID:         req.RunID,
		adapter:       a,
		poolKey:       key,
		client:        client,
		req:           req,
		redactor:      redactor,
		contextWindow: a.defaultContextWindow,
		done:          make(chan struct{}),
	}

	gopool.CtxGo(ctx, func() {
		h.execute(ctx)
	})
	return h, nil
}

// Close shuts down the AGY sign-in manager and ACP pool.
func (a *AgyAdapter) Close() error {
	_ = a.SignIn.Close()
	return a.Pool.Close()
}

func (a *AgyAdapter) buildPoolKey(env []string) ACPPoolKey {
	var mtimeNS int64
	if fi, err := os.Stat(a.binary); err == nil {
		mtimeNS = fi.ModTime().UnixNano()
	}
	return ACPPoolKey{
		Binary:        a.binary,
		BinaryMtimeNS: mtimeNS,
		EnvHash:       ComputeEnvHash(env),
		HomeDir:       a.homeDir,
		LoginRevision: a.Pool.LoginRevision(),
		SingleRun:     hasPerRunUniqueEnv(env),
	}
}

// hasPerRunUniqueEnv reports whether env contains per-run unique credentials or
// identifiers (ELLO_RUN_TOKEN / ELLO_RUN_ID) that prevent safe cross-run pool
// reuse and require immediate teardown upon Release.
func hasPerRunUniqueEnv(env []string) bool {
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(v) == "" {
			continue
		}
		switch strings.ToUpper(strings.TrimSpace(k)) {
		case "ELLO_RUN_TOKEN", "ELLO_RUN_ID":
			return true
		}
	}
	return false
}

func (a *AgyAdapter) classifyAndMaybeTrip(text string, cause error) error {
	if match := DetectToSViolation(text); match != nil {
		a.Breaker.Trip(match.Reason, match.ErrorCode, match.AppealURL)
		a.Pool.EvictAll(false)
		return errno.TosViolation.WithMessage(match.Reason).WithCause(cause)
	}
	if classified := ClassifyAgyError(text); classified != nil {
		return classified.WithCause(cause)
	}
	return errno.HarnessProcessError.WithMessage(text).WithCause(cause)
}

type agyHandle struct {
	runID         string
	adapter       *AgyAdapter
	poolKey       ACPPoolKey
	client        *AgyACPClient
	req           RunRequest
	redactor      *eventbus.SecretRedactor
	contextWindow int64

	mu            sync.Mutex
	acpSessionID  string
	textChunks    []string
	thinkingText  []string
	cancelled     bool
	outcome       session.RunOutcome
	waitErr       error
	done          chan struct{}
}

// RunID returns the active run identifier.
func (h *agyHandle) RunID() string { return h.runID }

// PID returns the OS process ID of the pooled ACP subprocess.
func (h *agyHandle) PID() int { return h.client.PID() }

// Steer reports false because AGY ACP does not support mid-turn steering.
func (h *agyHandle) Steer(_ context.Context, _ session.RunInputItem) (bool, error) {
	return false, nil
}

// Cancel sends an ACP session/cancel notification for the active turn.
func (h *agyHandle) Cancel(_ context.Context) error {
	h.mu.Lock()
	h.cancelled = true
	sid := h.acpSessionID
	h.mu.Unlock()
	if sid != "" {
		return h.client.CancelSession(sid)
	}
	return nil
}

// ForceKill marks the pooled ACP client unhealthy and terminates its process tree.
func (h *agyHandle) ForceKill(_ context.Context) error {
	h.mu.Lock()
	h.cancelled = true
	h.mu.Unlock()
	h.client.MarkUnhealthy()
	return h.client.Close()
}

// Wait blocks until the AGY run finishes or ctx is cancelled.
func (h *agyHandle) Wait(ctx context.Context) (session.RunOutcome, error) {
	select {
	case <-h.done:
		return h.outcome, h.waitErr
	case <-ctx.Done():
		_ = h.Cancel(context.WithoutCancel(ctx))
		<-h.done
		return h.outcome, ctx.Err()
	}
}

func (h *agyHandle) execute(ctx context.Context) {
	defer close(h.done)
	defer h.adapter.Pool.Release(h.poolKey, h.client)

	sid, err := h.openOrResumeSession(ctx)
	if err != nil {
		if ctx.Err() != nil && h.client.IsHealthy() {
			h.outcome = session.RunOutcome{
				Status:        session.RunStatusCancelled,
				AssistantText: h.joinedText(),
			}
			return
		}
		h.client.MarkUnhealthy()
		h.finishError(err)
		return
	}
	h.mu.Lock()
	h.acpSessionID = sid
	h.mu.Unlock()

	h.client.RegisterSessionRoutes(sid, h.handleNotification, h.handleACPApproval)
	defer h.client.UnregisterSessionRoutes(sid)

	prompt := RenderRunInputs(h.req.Inputs)
	if h.req.HandoffMarkdown != "" {
		prompt = strings.TrimSpace(h.req.HandoffMarkdown + "\n\n" + prompt)
	}
	res, err := h.client.Prompt(ctx, sid, prompt)
	if err != nil {
		h.mu.Lock()
		cancelled := h.cancelled
		h.mu.Unlock()
		if cancelled || ctx.Err() != nil {
			// Notify ACP to cancel only this session turn without killing the shared process.
			if !cancelled {
				_ = h.client.CancelSession(sid)
			}
			h.outcome = session.RunOutcome{
				Status:        session.RunStatusCancelled,
				AssistantText: h.joinedText(),
				HarnessRef:    strPtr(sid),
			}
			return
		}
		h.client.MarkUnhealthy()
		h.finishError(err)
		return
	}
	h.finishSuccess(sid, res)
}

func (h *agyHandle) openOrResumeSession(ctx context.Context) (string, error) {
	if h.req.HarnessRef != nil && strings.TrimSpace(*h.req.HarnessRef) != "" {
		ref := strings.TrimSpace(*h.req.HarnessRef)
		if err := h.client.LoadSession(ctx, ref, h.req.Boundary.CWD); err == nil {
			return ref, nil
		}
	}
	return h.client.NewSession(ctx, h.req.Boundary.CWD, h.req.Model)
}

func (h *agyHandle) handleNotification(n ACPNotification) {
	kind, text, toolID, toolName, status, payload := ParseAgyACPUpdate(n.Params)
	switch kind {
	case "agent_message_chunk", "text_delta":
		if text != "" {
			h.mu.Lock()
			h.textChunks = append(h.textChunks, text)
			h.mu.Unlock()
			emitEvent(h.req, session.EventTextDelta, map[string]any{"delta": text})
		}
	case "agent_thought_chunk", "thinking_delta":
		if text != "" {
			h.mu.Lock()
			h.thinkingText = append(h.thinkingText, text)
			h.mu.Unlock()
			emitEvent(h.req, session.EventThinkingDelta, map[string]any{"delta": text})
		}
	case "tool_call":
		emitEvent(h.req, session.EventToolStarted, map[string]any{
			"call_id":       toolID,
			"name":          toolName,
			"display_title": toolName,
			"arguments":     h.redactor.RedactToolOutput(toolName, payload["rawInput"], eventbus.ToolRedactionMeta{}),
		})
	case "tool_call_update":
		if status == "completed" || status == "failed" || status == "error" {
			outStatus := "ok"
			if status != "completed" {
				outStatus = "failed"
			}
			emitEvent(h.req, session.EventToolFinished, map[string]any{
				"call_id": toolID,
				"name":    toolName,
				"outcome": outStatus,
				"output":  h.redactor.RedactToolOutput(toolName, payload["rawOutput"], eventbus.ToolRedactionMeta{}),
			})
		}
	}
}

func (h *agyHandle) handleACPApproval(ctx context.Context, method string, params map[string]any) (any, *JSONRPCError) {
	if method != "session/request_permission" {
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
	}
	toolCall, _ := params["toolCall"].(map[string]any)
	reqID := firstNonEmpty(asString(toolCall["toolCallId"]), asString(params["requestId"]), "acp_perm")
	toolName := firstNonEmpty(asString(toolCall["title"]), asString(toolCall["kind"]), "tool")
	args, _ := toolCall["rawInput"].(map[string]any)
	if args == nil {
		args = map[string]any{}
	}
	emitEvent(h.req, session.EventApprovalRequested, map[string]any{
		"request_id": reqID,
		"tool_name":  toolName,
		"arguments":  h.redactor.RedactToolOutput(toolName, args, eventbus.ToolRedactionMeta{}),
	})
	decision := ApprovalDecision{Approved: false, Reason: "No approval bridge configured."}
	if h.req.Approval != nil {
		if dec, err := h.req.Approval.Decide(ctx, ApprovalRequest{
			RequestID:      reqID,
			RunID:          h.req.RunID,
			SessionID:      h.req.SessionID,
			BotID:          h.req.BotID,
			HarnessID:      session.HarnessAgy,
			ToolName:       toolName,
			Arguments:      args,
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
		return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": "allow_once"}}, nil
	}
	return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
}

func (h *agyHandle) finishSuccess(sid string, res map[string]any) {
	var usage *session.RunUsage
	if u, ok := res["usage"].(map[string]any); ok {
		usage = &session.RunUsage{
			InputTokens:     firstPositiveInt64(u, "inputTokens", "input_tokens"),
			OutputTokens:    firstPositiveInt64(u, "outputTokens", "output_tokens"),
			CacheReadTokens: firstPositiveInt64(u, "cacheReadTokens", "cache_read_tokens"),
		}
		total := usage.InputTokens + usage.OutputTokens
		emitEvent(h.req, session.EventContextUpdated, map[string]any{
			"tokens": total,
			"window": h.contextWindow,
		})
	}
	text := h.joinedText()
	if text == "" {
		if fallback := asString(res["text"]); fallback != "" {
			text = fallback
			emitEvent(h.req, session.EventTextDelta, map[string]any{"delta": fallback})
		}
	}
	var ctxTok int64
	if usage != nil {
		ctxTok = usage.InputTokens + usage.OutputTokens
	}
	h.outcome = session.RunOutcome{
		Status:        session.RunStatusCompleted,
		AssistantText: text,
		HarnessRef:    strPtr(sid),
		Usage:         usage,
		ContextTokens: ctxTok,
		ContextWindow: h.contextWindow,
	}
}

func (h *agyHandle) finishError(err error) {
	combined := strings.TrimSpace(h.redactor.RedactText(err.Error() + " " + h.client.StderrText()))
	classified := h.adapter.classifyAndMaybeTrip(combined, err)
	code := extractErrKey(classified)
	msg := h.redactor.RedactText(classified.Error())
	emitEvent(h.req, session.EventError, map[string]any{
		"code":    code,
		"message": msg,
	})
	h.outcome = session.RunOutcome{
		Status:        session.RunStatusFailed,
		AssistantText: h.joinedText(),
		HarnessRef:    strPtr(h.acpSessionID),
		ErrorCode:     &code,
		ErrorMessage:  &msg,
	}
}

func (h *agyHandle) joinedText() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.textChunks, "")
}
