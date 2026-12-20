// Package codex bridges Ello runs to `codex app-server` over bidirectional
// JSON-RPC 2.0 NDJSON stdio with proc.TreeGuard process-tree isolation,
// interactive approval RPCs, live turn steering, read-only `config.toml` +
// live `model/list` RPC discovery, and SecretRedactor scrubbing.
package codex

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// Options configures a Codex Adapter instance.
type Options struct {
	Binary               string
	CmdFactory           core.CommandFactory
	VersionProber        core.VersionProber
	DefaultContextWindow int64
	StopGrace            time.Duration
	RPCTimeout           time.Duration
	JournalCoordinator   *sessjournal.Coordinator
	Redactor             *eventbus.SecretRedactor
	Clock                func() time.Time
	ConfigDir            string              // Optional override for $CODEX_HOME / ~/.codex (used for read-only isolation in tests).
	LookupEnv            func(string) string // Optional env lookup override for isolated unit tests.
	EnableLiveDiscovery  *bool               // Optional toggle for spawning short-lived `codex app-server` model/list discovery.
	DiscoveryTimeout     time.Duration       // Bounded timeout for live RPC model discovery (default 8s).
	DiscoveryCacheTTL    time.Duration       // In-memory cache TTL for discovered models (default 60s).
}

// Adapter bridges Ello runs to `codex app-server` over bidirectional JSON-RPC
// 2.0 stdio with TreeGuard process-tree isolation, approval RPCs, and
// SecretRedactor scrubbing.
type Adapter struct {
	binary               string
	cmdFactory           core.CommandFactory
	versionProber        core.VersionProber
	detailedProber       core.DetailedVersionProber
	defaultContextWindow int64
	stopGrace            time.Duration
	rpcTimeout           time.Duration
	journalCoord         *sessjournal.Coordinator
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

// NewAdapter constructs a Codex Adapter.
func NewAdapter(opts Options) *Adapter {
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
		grace = core.DefaultStopGrace
	}
	rpcTimeout := opts.RPCTimeout
	if rpcTimeout <= 0 {
		rpcTimeout = 20 * time.Second
	}
	var detailed core.DetailedVersionProber
	prober := opts.VersionProber
	liveDiscovery := opts.VersionProber == nil
	if opts.EnableLiveDiscovery != nil {
		liveDiscovery = *opts.EnableLiveDiscovery
	}
	if prober == nil {
		detailed = core.DefaultDetailedVersionProber(opts.CmdFactory)
		prober = core.DefaultVersionProber(opts.CmdFactory)
	}
	discoveryTimeout := opts.DiscoveryTimeout
	if discoveryTimeout <= 0 {
		discoveryTimeout = defaultCodexDiscoveryTimeout
	}
	discoveryTTL := opts.DiscoveryCacheTTL
	if discoveryTTL <= 0 {
		discoveryTTL = defaultCodexDiscoveryCacheTTL
	}
	return &Adapter{
		binary:               bin,
		cmdFactory:           opts.CmdFactory,
		versionProber:        prober,
		detailedProber:       detailed,
		defaultContextWindow: ctxWin,
		stopGrace:            grace,
		rpcTimeout:           rpcTimeout,
		journalCoord:         opts.JournalCoordinator,
		redactor:             core.DefaultRedactor(opts.Redactor),
		clock:                opts.Clock,
		configDir:            opts.ConfigDir,
		lookupEnv:            opts.LookupEnv,
		liveDiscovery:        liveDiscovery,
		discoveryTimeout:     discoveryTimeout,
		discoveryTTL:         discoveryTTL,
	}
}

// ID returns session.HarnessCodex.
func (a *Adapter) ID() sse.HarnessID {
	return sse.HarnessCodex
}

// Capabilities declares Codex app-server's runtime capabilities.
func (a *Adapter) Capabilities() core.Capabilities {
	return core.Capabilities{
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
func (a *Adapter) Probe(ctx context.Context) (core.ProbeResult, error) {
	return a.probeWithRefresh(ctx, false)
}

// ProbeFresh bypasses the in-memory RPC model cache and forces a live
// `codex app-server` discovery probe alongside fresh local config reads.
func (a *Adapter) ProbeFresh(ctx context.Context) (core.ProbeResult, error) {
	return a.probeWithRefresh(ctx, true)
}

func (a *Adapter) probeWithRefresh(ctx context.Context, forceRPC bool) (core.ProbeResult, error) {
	var outcome core.VersionProbeOutcome
	if a.detailedProber != nil {
		outcome = a.detailedProber(ctx, a.binary)
	} else {
		installed, ver := a.versionProber(ctx, a.binary)
		outcome = core.VersionProbeOutcome{Installed: installed, Healthy: installed, Version: ver}
	}
	models := a.discoverModels(ctx, outcome.Installed && outcome.Healthy, forceRPC)
	return core.ProbeCLIHarness(ctx, core.CLIProbeSpec{
		HarnessID:       sse.HarnessCodex,
		DisplayName:     "Codex CLI",
		Binary:          a.binary,
		MinVersion:      MinCodexVersion,
		Capabilities:    a.Capabilities(),
		DefaultModels:   models,
		DefaultCommands: DefaultCodexCommands,
		DetailedProber: func(_ context.Context, _ string) core.VersionProbeOutcome {
			return outcome
		},
		Clock: a.clock,
	}), nil
}

// Start spawns `codex app-server`, runs the JSON-RPC handshake (`initialize` ->
// `initialized` -> `thread/start|thread/resume` -> `turn/start`), and returns
// a live RunHandle streaming notifications into req.EventSink.
func (a *Adapter) Start(ctx context.Context, req core.RunRequest) (core.RunHandle, error) {
	req.HarnessID = sse.HarnessCodex
	redactor := core.DefaultRedactor(req.Redactor)
	if req.Redactor == nil {
		redactor = a.redactor
	}
	env := core.FilterSubprocessEnv(core.BaseHostEnv(), req.Boundary.Env, req.Boundary.ExtraPass)
	mp, err := core.StartManagedProcess(ctx, a.cmdFactory, a.binary, []string{"app-server"}, req.Boundary.CWD, env)
	if err != nil {
		return nil, errno.HarnessProcessError.WithMessage(redactor.RedactText(err.Error())).WithCause(err)
	}

	recorder := core.NewProcessJournalRecorder(ctx, core.ProcessJournalConfig{
		Coordinator: a.journalCoord,
		SessionID:   req.SessionID,
		RunID:       req.RunID,
		Model:       req.Model,
		Redactor:    redactor,
		EventSink:   req.EventSink,
		HarnessID:   sse.HarnessCodex,
	})

	h := &codexHandle{
		runID:         req.RunID,
		mp:            mp,
		req:           req,
		redactor:      redactor,
		recorder:      recorder,
		stopGrace:     a.stopGrace,
		rpcTimeout:    a.rpcTimeout,
		contextWindow: a.defaultContextWindow,
		turnDone:      make(chan struct{}),
		done:          make(chan struct{}),
	}
	h.rpc = core.NewJSONRPCClient(ctx, mp, h.handleServerRPC, h.handleNotification)

	if err := h.bootstrapTurn(ctx); err != nil {
		h.recorder.Discard()
		h.rpc.Close()
		_ = mp.ForceKill()
		<-h.rpc.Done()
		_, _ = mp.Wait()
		return nil, errno.HarnessProcessError.WithMessage(redactor.RedactText(err.Error())).WithCause(err)
	}

	gopool.CtxGo(ctx, func() {
		h.waitLoop(ctx)
	})
	return h, nil
}

// Close releases adapter-level resources (no-op for stateless Adapter).
func (a *Adapter) Close() error {
	return nil
}

type codexHandle struct {
	runID         string
	mp            *core.ManagedProcess
	rpc           *core.JSONRPCClient
	req           core.RunRequest
	redactor      *eventbus.SecretRedactor
	recorder      *core.ProcessJournalRecorder
	stopGrace     time.Duration
	rpcTimeout    time.Duration
	contextWindow int64

	mu                 sync.Mutex
	threadID           string
	turnID             string
	useFallbackHandoff bool
	rollbackCommitted  bool
	textChunks         []string
	thinkingChunks     []string
	deltaPhase         core.DeltaPhaseTracker
	inputTokens        int64
	outputTokens       int64
	cacheRead          int64
	contextTokens      int64
	terminalErr        error
	turnCompleted      bool
	cancelled          bool
	outcome            scheduler.RunOutcome
	waitErr            error
	turnOnce           sync.Once
	turnDone           chan struct{}
	done               chan struct{}
}

// RunID returns the active run identifier.
func (h *codexHandle) RunID() string { return h.runID }

// PID returns the OS process ID of the Codex app-server subprocess.
func (h *codexHandle) PID() int { return h.mp.PID() }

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
	threadID, isNewThread, err := h.startOrResumeThread(callCtx)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.threadID = threadID
	useFallbackHandoff := h.useFallbackHandoff
	h.mu.Unlock()

	images := core.ExtractRunInputImages(h.req.Inputs, h.req.ScratchDir)
	prompt := formatCodexTurnPrompt(h.req, isNewThread, useFallbackHandoff, images)
	res, err := h.rpc.Call(callCtx, "turn/start", codexTurnStartParams{
		ThreadID: threadID,
		Input:    buildCodexTurnInputs(prompt, images),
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

// startOrResumeThread resumes an existing Codex thread when HarnessRef is set.
// Context-preservation & First Run invariants:
//   - `thread/start` persists only the durable SystemPrompt (never FirstRunPrompt)
//     in `developerInstructions`, so First Run never leaks into resumed turns.
//   - If `thread/resume` fails, it falls back to a fresh `thread/start` ONLY
//     when the peer error clearly indicates the thread no longer exists (and
//     emits an EventSystemNotice warning). Auth, network, timeout, or process
//     errors fail fast so conversation history is never silently discarded.
func (h *codexHandle) startOrResumeThread(ctx context.Context) (threadID string, isNewThread bool, err error) {
	approvalPol, sandbox := effectiveThreadPolicy(h.req.PermissionMode, h.req.ToolsPolicy)
	if h.req.HarnessRef != nil && strings.TrimSpace(*h.req.HarnessRef) != "" {
		ref := strings.TrimSpace(*h.req.HarnessRef)
		res, resumeErr := h.rpc.Call(ctx, "thread/resume", codexThreadResumeParams{
			ThreadID:       ref,
			CWD:            h.req.Boundary.CWD,
			ApprovalPolicy: approvalPol,
			Sandbox:        sandbox,
		})
		if resumeErr == nil {
			tid := extractCodexThreadID(res)
			if tid == "" {
				return "", false, fmt.Errorf("codex thread/resume returned empty threadId")
			}
			if h.req.RollbackTurns > 0 {
				if _, rbErr := h.rpc.Call(ctx, "thread/rollback", codexThreadRollbackParams{
					ThreadID: tid,
					NumTurns: h.req.RollbackTurns,
				}); rbErr == nil {
					h.mu.Lock()
					h.rollbackCommitted = true
					h.mu.Unlock()
					return tid, false, nil
				} else {
					slog.WarnContext(ctx, "codex thread/rollback unsupported or failed; recreating thread with pre-rewind context",
						"session_id", h.req.SessionID,
						"run_id", h.runID,
						"thread_id", tid,
						"num_turns", h.req.RollbackTurns,
						"error", rbErr,
					)
					h.mu.Lock()
					h.useFallbackHandoff = true
					h.mu.Unlock()
					core.EmitEvent(h.req, sse.EventSystemNotice, core.SystemNoticeEventPayload{
						Code:    "HARNESS_REWIND_RECREATED",
						Message: "Codex thread rollback was unavailable; started a fresh thread with pre-rewind context summary.",
					})
				}
			} else {
				return tid, false, nil
			}
		} else {
			if !core.IsNotFoundSessionError(resumeErr) {
				return "", false, fmt.Errorf("codex thread/resume %q: %w", ref, resumeErr)
			}
			h.mu.Lock()
			h.useFallbackHandoff = true
			h.mu.Unlock()
			slog.WarnContext(ctx, "codex thread not found during resume; starting fresh thread",
				"session_id", h.req.SessionID,
				"run_id", h.runID,
				"thread_id", ref,
				"error", resumeErr,
			)
			core.EmitEvent(h.req, sse.EventSystemNotice, core.SystemNoticeEventPayload{
				Code:    "HARNESS_SESSION_RECREATED",
				Message: "Previous Codex thread expired or was not found; started a fresh thread.",
			})
		}
	}
	res, startErr := h.rpc.Call(ctx, "thread/start", codexThreadStartParams{
		CWD:                   h.req.Boundary.CWD,
		ApprovalPolicy:        approvalPol,
		Sandbox:               sandbox,
		Model:                 h.req.Model,
		DeveloperInstructions: strings.TrimSpace(h.req.SystemPrompt),
	})
	if startErr != nil {
		return "", false, fmt.Errorf("codex thread/start: %w", startErr)
	}
	tid := extractCodexThreadID(res)
	if tid == "" {
		return "", false, fmt.Errorf("codex thread/start returned empty threadId")
	}
	if h.req.RollbackTurns > 0 {
		h.mu.Lock()
		h.rollbackCommitted = true
		h.mu.Unlock()
	}
	return tid, true, nil
}

// formatCodexTurnPrompt builds the wire text for `turn/start`, attaching the
// one-shot FirstRunPrompt only on a newly started thread without writing it to
// `.v4.jsonl` or persisting it in thread-level `developerInstructions`.
// When useFallbackHandoff is true (thread/rollback failed and a fresh thread
// was created), FallbackHandoffMarkdown is preserved and deduplicated alongside
// any incremental HandoffMarkdown (e.g. merged btw conclusions).
func formatCodexTurnPrompt(
	req core.RunRequest,
	isNewThread bool,
	useFallbackHandoff bool,
	images []core.ResolvedImageInput,
) string {
	prompt := core.RenderRunInputs(req.Inputs)
	if imgPaths := core.FormatAttachedImagesBlock(images); imgPaths != "" {
		prompt = strings.TrimSpace(prompt + "\n\n" + imgPaths)
	}
	handoff := mergeCodexHandoffMarkdown(req.HandoffMarkdown, req.FallbackHandoffMarkdown, useFallbackHandoff)
	if handoff != "" {
		prompt = strings.TrimSpace(handoff + "\n\n" + prompt)
	}
	if !isNewThread {
		return prompt
	}
	fr := strings.TrimSpace(req.FirstRunPrompt)
	if fr == "" {
		return prompt
	}
	prefix := "<ello_first_run>\n" + fr + "\n</ello_first_run>"
	if prompt == "" {
		return prefix
	}
	return prefix + "\n\n" + prompt
}

func mergeCodexHandoffMarkdown(deltaRaw, fallbackRaw string, useFallback bool) string {
	delta := strings.TrimSpace(deltaRaw)
	if !useFallback {
		return delta
	}
	fallback := strings.TrimSpace(fallbackRaw)
	switch {
	case fallback == "":
		return delta
	case delta == "":
		return fallback
	case fallback == delta || strings.Contains(fallback, delta):
		return fallback
	case strings.Contains(delta, fallback):
		return delta
	default:
		return fallback + "\n\n" + delta
	}
}

func buildCodexTurnInputs(prompt string, images []core.ResolvedImageInput) []any {
	if len(images) == 0 {
		return []any{codexTextInput{Type: "text", Text: prompt}}
	}
	inputs := make([]any, 0, len(images)+1)
	if strings.TrimSpace(prompt) != "" {
		inputs = append(inputs, codexTextInput{Type: "text", Text: prompt})
	}
	for _, img := range images {
		if strings.TrimSpace(img.LocalPath) != "" {
			inputs = append(inputs, codexLocalImageInput{Type: "localImage", Path: img.LocalPath})
		} else {
			inputs = append(inputs, codexImageURLInput{Type: "image", URL: img.DataURL})
		}
	}
	return inputs
}

// Steer sends a live turn/steer JSON-RPC call to the active Codex turn.
func (h *codexHandle) Steer(ctx context.Context, item scheduler.RunInputItem) (bool, error) {
	images := core.ExtractRunInputImages([]scheduler.RunInputItem{item}, h.req.ScratchDir)
	text := strings.TrimSpace(item.Text)
	if imgPaths := core.FormatAttachedImagesBlock(images); imgPaths != "" {
		text = strings.TrimSpace(text + "\n\n" + imgPaths)
	}
	if text == "" && len(images) == 0 {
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
		Input:    buildCodexTurnInputs(text, images),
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
	return h.mp.Terminate(ctx, h.stopGrace)
}

// ForceKill immediately destroys the Codex app-server process tree.
func (h *codexHandle) ForceKill(_ context.Context) error {
	h.mu.Lock()
	h.cancelled = true
	h.mu.Unlock()
	h.rpc.Close()
	return h.mp.ForceKill()
}

// Wait blocks until the Codex turn finishes or ctx is cancelled.
func (h *codexHandle) Wait(ctx context.Context) (scheduler.RunOutcome, error) {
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
	defer h.recorder.Discard()
	select {
	case <-h.turnDone:
		h.rpc.Close()
		graceTimer := time.NewTimer(h.stopGrace)
		select {
		case <-h.rpc.Done():
			graceTimer.Stop()
		case <-graceTimer.C:
			_ = h.mp.Terminate(context.WithoutCancel(ctx), h.stopGrace)
			<-h.rpc.Done()
		}
	case <-h.rpc.Done():
	case <-ctx.Done():
		_ = h.Cancel(context.WithoutCancel(ctx))
		<-h.rpc.Done()
	}
	exitCode, waitErr := h.mp.Wait()
	h.outcome, h.waitErr = h.buildOutcome(ctx, exitCode, waitErr)
}

func (h *codexHandle) buildOutcome(ctx context.Context, exitCode int, waitErr error) (scheduler.RunOutcome, error) {
	h.mu.Lock()
	cancelled := h.cancelled
	termErr := h.terminalErr
	turnCompleted := h.turnCompleted
	text := strings.Join(h.textChunks, "")
	tid := h.threadID
	usage := &scheduler.RunUsage{
		Model:           strings.TrimSpace(h.req.Model),
		InputTokens:     h.inputTokens,
		OutputTokens:    h.outputTokens,
		CacheReadTokens: h.cacheRead,
	}
	ctxTokens := h.contextTokens
	ctxWin := h.contextWindow
	rollbackCommitted := h.rollbackCommitted
	h.mu.Unlock()

	journalRes, _ := h.recorder.FlushTerminal(ctx, usage, text)
	costUSD, savingsUSD := core.EstimateRunCostUSD(sse.HarnessCodex, h.req.Model, usage)

	outcome := scheduler.RunOutcome{
		Status:             scheduler.RunStatusCompleted,
		AssistantText:      text,
		AssistantPersisted: journalRes.AssistantPersisted,
		HarnessRef:         core.StrPtr(tid),
		Usage:              usage,
		CostUSDEst:         costUSD,
		CacheSavingsUSDEst: savingsUSD,
		ContextTokens:      ctxTokens,
		ContextWindow:      ctxWin,
		HasFileChanges:     journalRes.HasFileChanges,
		RollbackCommitted:  rollbackCommitted,
	}
	if cancelled || ctx.Err() != nil {
		outcome.Status = scheduler.RunStatusCancelled
		return outcome, nil
	}
	if termErr != nil {
		outcome.Status = scheduler.RunStatusFailed
		code := core.ExtractErrKey(termErr)
		msg := h.redactor.RedactText(termErr.Error())
		outcome.ErrorCode = &code
		outcome.ErrorMessage = &msg
		return outcome, nil
	}
	if !turnCompleted {
		stderrClean := h.redactor.RedactText(strings.TrimSpace(h.mp.StderrText()))
		msg := core.FirstNonEmpty(stderrClean, fmt.Sprintf("codex disconnected before turn/completed (exit %d)", exitCode))
		if waitErr != nil && stderrClean == "" {
			msg = h.redactor.RedactText(waitErr.Error())
		}
		code := errno.HarnessProcessError.Key
		outcome.Status = scheduler.RunStatusFailed
		outcome.ErrorCode = &code
		outcome.ErrorMessage = &msg
		return outcome, nil
	}
	return outcome, nil
}
