package harness

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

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
	ConfigDir            string              // Optional override for $CODEX_HOME / ~/.codex (used for read-only isolation in tests).
	LookupEnv            func(string) string // Optional env lookup override for isolated unit tests.
	EnableLiveDiscovery  *bool               // Optional toggle for spawning short-lived `codex app-server` model/list discovery.
	DiscoveryTimeout     time.Duration       // Bounded timeout for live RPC model discovery (default 8s).
	DiscoveryCacheTTL    time.Duration       // In-memory cache TTL for discovered models (default 60s).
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
	configDir            string
	lookupEnv            func(string) string
	liveDiscovery        bool
	discoveryTimeout     time.Duration
	discoveryTTL         time.Duration

	discoveryMu    sync.Mutex
	discoveryCache codexDiscoveryCache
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
	liveDiscovery := opts.VersionProber == nil
	if opts.EnableLiveDiscovery != nil {
		liveDiscovery = *opts.EnableLiveDiscovery
	}
	if prober == nil {
		prober = DefaultVersionProber(opts.CmdFactory)
	}
	discoveryTimeout := opts.DiscoveryTimeout
	if discoveryTimeout <= 0 {
		discoveryTimeout = defaultCodexDiscoveryTimeout
	}
	discoveryTTL := opts.DiscoveryCacheTTL
	if discoveryTTL <= 0 {
		discoveryTTL = defaultCodexDiscoveryCacheTTL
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
		configDir:            opts.ConfigDir,
		lookupEnv:            opts.LookupEnv,
		liveDiscovery:        liveDiscovery,
		discoveryTimeout:     discoveryTimeout,
		discoveryTTL:         discoveryTTL,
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

// Probe inspects local `codex` CLI availability, version, and dynamically
// discovered model schemas from `codex app-server` (`model/list`) and local
// `$CODEX_HOME` / `~/.codex` configuration. Local config files are always read
// fresh while successful live RPC results are cached for DiscoveryCacheTTL
// until config.toml changes or the TTL expires.
func (a *CodexAdapter) Probe(ctx context.Context) (ProbeResult, error) {
	return a.probeWithRefresh(ctx, false)
}

// ProbeFresh bypasses the in-memory RPC model cache and forces a live
// `codex app-server` discovery probe alongside fresh local config reads.
func (a *CodexAdapter) ProbeFresh(ctx context.Context) (ProbeResult, error) {
	return a.probeWithRefresh(ctx, true)
}

func (a *CodexAdapter) probeWithRefresh(ctx context.Context, forceRPC bool) (ProbeResult, error) {
	installed, ver := a.versionProber(ctx, a.binary)
	models := a.discoverModels(ctx, installed, forceRPC)
	return probeCLIHarness(ctx, cliProbeSpec{
		harnessID:       session.HarnessCodex,
		displayName:     "Codex CLI",
		binary:          a.binary,
		minVersion:      MinCodexVersion,
		capabilities:    a.Capabilities(),
		defaultModels:   models,
		defaultCommands: DefaultCodexCommands,
		versionProber: func(_ context.Context, _ string) (bool, string) {
			return installed, ver
		},
		clock: a.clock,
	}), nil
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

	if _, err := h.rpc.Call(callCtx, "initialize", codexInitializeParams{
		ClientInfo: codexClientInfo{Name: "ello", Version: "1.0.0"},
	}); err != nil {
		return fmt.Errorf("codex initialize: %w", err)
	}
	if err := h.rpc.Notify("initialized", codexEmptyParams{}); err != nil {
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
	res, err := h.rpc.Call(callCtx, "turn/start", codexTurnStartParams{
		ThreadID: threadID,
		Input:    []codexTextInput{{Type: "text", Text: prompt}},
		Model:    h.req.Model,
		Effort:   h.req.Effort,
	})
	if err != nil {
		return fmt.Errorf("codex turn/start: %w", err)
	}
	if turnID := extractCodexTurnID(res); turnID != "" {
		h.mu.Lock()
		h.turnID = turnID
		h.mu.Unlock()
	}
	return nil
}

func (h *codexHandle) startOrResumeThread(ctx context.Context) (string, error) {
	approvalPol, sandbox := CodexApprovalPolicy(h.req.PermissionMode)
	if h.req.HarnessRef != nil && strings.TrimSpace(*h.req.HarnessRef) != "" {
		res, err := h.rpc.Call(ctx, "thread/resume", codexThreadResumeParams{
			ThreadID:       strings.TrimSpace(*h.req.HarnessRef),
			CWD:            h.req.Boundary.CWD,
			ApprovalPolicy: approvalPol,
			Sandbox:        sandbox,
		})
		if err == nil {
			if tid := extractCodexThreadID(res); tid != "" {
				return tid, nil
			}
		}
	}
	res, err := h.rpc.Call(ctx, "thread/start", codexThreadStartParams{
		CWD:                   h.req.Boundary.CWD,
		ApprovalPolicy:        approvalPol,
		Sandbox:               sandbox,
		Model:                 h.req.Model,
		DeveloperInstructions: strings.TrimSpace(h.req.SystemPrompt),
	})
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
	_, err := h.rpc.Call(callCtx, "turn/steer", codexTurnSteerParams{
		ThreadID: tid,
		TurnID:   turnID,
		Input:    []codexTextInput{{Type: "text", Text: text}},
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
		_, _ = h.rpc.Call(intCtx, "turn/interrupt", codexTurnInterruptParams{
			ThreadID: tid,
			TurnID:   turnID,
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
