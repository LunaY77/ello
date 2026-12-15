package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// ClaudeOptions configures a ClaudeAdapter instance.
type ClaudeOptions struct {
	Binary               string
	CmdFactory           CommandFactory
	VersionProber        VersionProber
	DefaultContextWindow int64
	StopGrace            time.Duration
	Redactor             *eventbus.SecretRedactor
	Clock                func() time.Time
}

// ClaudeAdapter bridges Ello runs to the official `claude` CLI over
// bidirectional `stream-json` stdio with TreeGuard process-tree isolation,
// interactive tool approval, live steer, and SecretRedactor scrubbing.
type ClaudeAdapter struct {
	binary               string
	cmdFactory           CommandFactory
	versionProber        VersionProber
	defaultContextWindow int64
	stopGrace            time.Duration
	redactor             *eventbus.SecretRedactor
	clock                func() time.Time
}

// NewClaudeAdapter constructs a ClaudeAdapter.
func NewClaudeAdapter(opts ClaudeOptions) *ClaudeAdapter {
	bin := strings.TrimSpace(opts.Binary)
	if bin == "" {
		bin = "claude"
	}
	ctxWin := opts.DefaultContextWindow
	if ctxWin <= 0 {
		ctxWin = 1_000_000
	}
	grace := opts.StopGrace
	if grace <= 0 {
		grace = defaultStopGrace
	}
	prober := opts.VersionProber
	if prober == nil {
		prober = DefaultVersionProber(opts.CmdFactory)
	}
	return &ClaudeAdapter{
		binary:               bin,
		cmdFactory:           opts.CmdFactory,
		versionProber:        prober,
		defaultContextWindow: ctxWin,
		stopGrace:            grace,
		redactor:             defaultRedactor(opts.Redactor),
		clock:                opts.Clock,
	}
}

// ID returns session.HarnessClaude.
func (a *ClaudeAdapter) ID() session.HarnessID {
	return session.HarnessClaude
}

// Capabilities declares Claude Code's runtime capabilities.
func (a *ClaudeAdapter) Capabilities() Capabilities {
	return Capabilities{
		StreamingText:         true,
		StreamingReasoning:    true,
		StreamingToolEvents:   true,
		LiveSteer:             true,
		MidRunModelSwitch:     false,
		NativeForkAtHead:      true,
		NativeForkAnyNode:     false,
		NativeRewindAnyNode:   false,
		NativeCompact:         true,
		InlineToolApproval:    true,
		ExactContextBreakdown: false,
		PromptSuggestions:     true,
		SupportsSmartAuto:     true,
	}
}

// Probe inspects local `claude` CLI availability, version, and model schemas.
func (a *ClaudeAdapter) Probe(ctx context.Context) (ProbeResult, error) {
	installed, ver := a.versionProber(ctx, a.binary)
	var cliVer *string
	if ver != "" {
		cliVer = &ver
	}
	upgradeAvail := false
	var upgradeHint *string
	if installed && ver != "" && VersionIsBelow(ver, MinClaudeVersion) {
		upgradeAvail = true
		hint := fmt.Sprintf("Claude CLI %s is below recommended minimum %s.", ver, MinClaudeVersion)
		upgradeHint = &hint
	}
	models := make([]ModelCapabilitySchema, 0, len(DefaultClaudeModels))
	for _, m := range DefaultClaudeModels {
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
		HarnessID:        session.HarnessClaude,
		Installed:        installed,
		Healthy:          installed,
		AuthMode:         authMode,
		CLIVersion:       cliVer,
		UpgradeAvailable: upgradeAvail,
		UpgradeHint:      upgradeHint,
		Capabilities:     a.Capabilities(),
		Models:           models,
		ProviderCommands: DefaultClaudeCommands,
		SkillRoots:       []string{},
		CircuitBreaker:   CircuitBreakerSnapshot{State: "closed"},
		ProbedAt:         nowISO(a.clock),
	}, nil
}

// ValidateClaudeRunRequest rejects CLI option injection (`-`-prefixed values)
// and NUL bytes on Claude CLI flag arguments before process launch.
func ValidateClaudeRunRequest(req RunRequest) error {
	if err := validateCLIFlagValue("model", req.Model); err != nil {
		return err
	}
	if req.HarnessRef != nil {
		if err := validateCLIFlagValue("resume_id", *req.HarnessRef); err != nil {
			return err
		}
	}
	if err := validateCLIFlagValue("cwd", req.Boundary.CWD); err != nil {
		return err
	}
	for _, root := range req.Boundary.Roots {
		if err := validateCLIFlagValue("add_dir", root); err != nil {
			return err
		}
	}
	if strings.ContainsRune(req.SystemPrompt, '\x00') {
		return errno.InvalidRequest.WithMessage("Claude system prompt must not contain NUL bytes.")
	}
	return nil
}

func validateCLIFlagValue(field, raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if strings.ContainsRune(trimmed, '\x00') {
		return errno.InvalidRequest.WithMessage(fmt.Sprintf("Claude CLI %s must not contain NUL bytes.", field))
	}
	if strings.HasPrefix(trimmed, "-") {
		return errno.InvalidRequest.WithMessage(fmt.Sprintf("Claude CLI %s must not start with '-': %q", field, trimmed))
	}
	return nil
}

// BuildArgv constructs the `claude -p --input-format stream-json --output-format stream-json`
// argument slice (never passing `--restricted`) using `--flag=value` binding
// and rejecting `-`-prefixed values on option arguments to prevent CLI flag injection.
func (a *ClaudeAdapter) BuildArgv(req RunRequest) []string {
	argv := []string{
		"-p",
		"--verbose",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--include-partial-messages",
		"--replay-user-messages",
		"--forward-subagent-text",
	}
	argv = append(argv, ClaudePermissionFlags(req.PermissionMode)...)
	if model := strings.TrimSpace(req.Model); model != "" && !strings.HasPrefix(model, "-") && !strings.ContainsRune(model, '\x00') {
		argv = append(argv, "--model="+model)
	}
	if _, ok := claudeEfforts[req.Effort]; ok {
		argv = append(argv, "--effort="+req.Effort)
	}
	if req.HarnessRef != nil {
		if ref := strings.TrimSpace(*req.HarnessRef); ref != "" && !strings.HasPrefix(ref, "-") && !strings.ContainsRune(ref, '\x00') {
			argv = append(argv, "--resume="+ref)
		}
	}
	if req.PromptSuggestions {
		argv = append(argv, "--prompt-suggestions=true")
	}
	if sp := strings.TrimSpace(req.SystemPrompt); sp != "" && !strings.ContainsRune(sp, '\x00') {
		// Single-token `--flag=value` ensures Markdown bullets (`- item`) are never parsed as flags.
		argv = append(argv, "--append-system-prompt="+sp)
	}
	for _, root := range req.Boundary.Roots {
		r := strings.TrimSpace(root)
		if r != "" && r != req.Boundary.CWD && !strings.HasPrefix(r, "-") && !strings.ContainsRune(r, '\x00') {
			argv = append(argv, "--add-dir="+r)
		}
	}
	argv = append(argv, buildClaudeToolsFlags(req.ToolsPolicy)...)
	return argv
}

func buildClaudeToolsFlags(tp ToolsPolicy) []string {
	var flags, disallowed []string
	if !tp.Web {
		disallowed = append(disallowed, "WebSearch", "WebFetch")
	}
	if !tp.Browser {
		flags = append(flags, "--no-chrome")
		disallowed = append(disallowed, "mcp__claude-in-chrome__*")
	}
	if !tp.Terminal {
		disallowed = append(disallowed, "Bash", "PowerShell")
	}
	if len(disallowed) > 0 {
		flags = append(flags, "--disallowedTools")
		flags = append(flags, disallowed...)
	}
	return flags
}

// Start spawns the Claude CLI child process bound to proc.TreeGuard, sends
// the initial stream-json user frame, and begins asynchronous event streaming
// via gopool.CtxGo.
func (a *ClaudeAdapter) Start(ctx context.Context, req RunRequest) (RunHandle, error) {
	if err := ValidateClaudeRunRequest(req); err != nil {
		return nil, err
	}
	req.HarnessID = session.HarnessClaude
	redactor := defaultRedactor(req.Redactor)
	if req.Redactor == nil {
		redactor = a.redactor
	}
	env := FilterSubprocessEnv(baseHostEnv(), req.Boundary.Env, req.Boundary.ExtraPass)
	mp, err := startManagedProcess(ctx, a.cmdFactory, a.binary, a.BuildArgv(req), req.Boundary.CWD, env)
	if err != nil {
		return nil, errno.HarnessProcessError.WithMessage(redactor.RedactText(err.Error())).WithCause(err)
	}

	promptText := RenderRunInputs(req.Inputs)
	if req.HandoffMarkdown != "" {
		promptText = strings.TrimSpace(req.HandoffMarkdown + "\n\n" + promptText)
	}
	if frameBytes, mErr := formatClaudeUserFrame(promptText); mErr == nil {
		if wErr := mp.writeLine(frameBytes); wErr != nil {
			_ = mp.forceKill()
			return nil, errno.HarnessProcessError.WithMessage("failed to send initial Claude user frame").WithCause(wErr)
		}
	}

	h := &claudeHandle{
		runID:      req.RunID,
		mp:         mp,
		req:        req,
		redactor:   redactor,
		state:      newClaudeStreamState(a.defaultContextWindow),
		stopGrace:  a.stopGrace,
		done:       make(chan struct{}),
	}
	gopool.CtxGo(ctx, func() {
		h.runLoop(ctx)
	})
	return h, nil
}

// Close releases adapter-level resources (no-op for stateless ClaudeAdapter).
func (a *ClaudeAdapter) Close() error {
	return nil
}

func formatClaudeUserFrame(text string) ([]byte, error) {
	return MarshalCanonicalJSON(map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": text,
		},
	})
}

type claudeHandle struct {
	runID     string
	mp        *managedProcess
	req       RunRequest
	redactor  *eventbus.SecretRedactor
	state     *claudeStreamState
	stopGrace time.Duration

	mu        sync.Mutex
	cancelled bool
	outcome   session.RunOutcome
	waitErr   error
	done      chan struct{}
}

// RunID returns the active run identifier.
func (h *claudeHandle) RunID() string { return h.runID }

// PID returns the OS process ID of the Claude CLI subprocess.
func (h *claudeHandle) PID() int { return h.mp.pid }

// Steer injects a live user message frame into Claude CLI's stream-json stdin.
func (h *claudeHandle) Steer(_ context.Context, item session.RunInputItem) (bool, error) {
	text := strings.TrimSpace(item.Text)
	if text == "" {
		return false, nil
	}
	raw, err := formatClaudeUserFrame(text)
	if err != nil {
		return false, err
	}
	if err := h.mp.writeLine(raw); err != nil {
		return false, err
	}
	return true, nil
}

// Cancel gracefully terminates the Claude CLI process tree.
func (h *claudeHandle) Cancel(ctx context.Context) error {
	h.mu.Lock()
	h.cancelled = true
	h.mu.Unlock()
	return h.mp.terminate(ctx, h.stopGrace)
}

// ForceKill immediately destroys the Claude CLI process tree.
func (h *claudeHandle) ForceKill(_ context.Context) error {
	h.mu.Lock()
	h.cancelled = true
	h.mu.Unlock()
	return h.mp.forceKill()
}

// Wait blocks until the Claude run completes or ctx is cancelled.
func (h *claudeHandle) Wait(ctx context.Context) (session.RunOutcome, error) {
	select {
	case <-h.done:
		return h.outcome, h.waitErr
	case <-ctx.Done():
		_ = h.Cancel(context.WithoutCancel(ctx))
		<-h.done
		return h.outcome, ctx.Err()
	}
}

func (h *claudeHandle) runLoop(ctx context.Context) {
	defer close(h.done)
	readErr := readNDJSONLines(h.mp.stdout, func(line []byte) error {
		frame, ok := decodeJSONObject(line)
		if !ok {
			return nil
		}
		if ctrl := ExtractClaudeControlRequest(frame); ctrl != nil {
			h.handleApproval(ctx, ctrl)
			return nil
		}
		h.state.translateFrame(frame, h.req, h.redactor)
		if h.state.turnCompleted {
			h.mp.closeStdin()
		}
		return nil
	})
	exitCode, waitErr := h.mp.wait()
	h.outcome, h.waitErr = h.buildFinalOutcome(ctx, exitCode, readErr, waitErr)
}

func (h *claudeHandle) handleApproval(ctx context.Context, ctrl *ClaudeControlRequest) {
	safeArgs := h.redactor.RedactToolOutput(ctrl.ToolName, ctrl.Arguments, eventbus.ToolRedactionMeta{})
	emitEvent(h.req, session.EventApprovalRequested, map[string]any{
		"request_id": ctrl.RequestID,
		"tool_name":  ctrl.ToolName,
		"arguments":  safeArgs,
	})
	decision := ApprovalDecision{Approved: false, Reason: "No approval bridge configured."}
	if h.req.Approval != nil {
		if dec, err := h.req.Approval.Decide(ctx, ApprovalRequest{
			RequestID:      ctrl.RequestID,
			RunID:          h.req.RunID,
			SessionID:      h.req.SessionID,
			BotID:          h.req.BotID,
			HarnessID:      session.HarnessClaude,
			ToolName:       ctrl.ToolName,
			Arguments:      ctrl.Arguments,
			PermissionMode: h.req.PermissionMode,
			CWD:            h.req.Boundary.CWD,
		}); err == nil {
			decision = dec
		}
	}
	emitEvent(h.req, session.EventApprovalResolved, map[string]any{
		"request_id": ctrl.RequestID,
		"approved":   decision.Approved,
		"reason":     decision.Reason,
	})
	body := map[string]any{"behavior": "deny", "message": firstNonEmpty(decision.Reason, "Denied by Ello approval policy")}
	if decision.Approved {
		updated := ctrl.Arguments
		if decision.ModifiedArguments != nil {
			updated = decision.ModifiedArguments
		}
		body = map[string]any{"behavior": "allow", "updatedInput": updated}
	}
	respFrame := map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype":    "success",
			"request_id": ctrl.RequestID,
			"response":   body,
		},
	}
	if raw, err := MarshalCanonicalJSON(respFrame); err == nil {
		_ = h.mp.writeLine(raw)
	}
}

func (h *claudeHandle) buildFinalOutcome(ctx context.Context, exitCode int, readErr, waitErr error) (session.RunOutcome, error) {
	h.mu.Lock()
	cancelled := h.cancelled
	h.mu.Unlock()

	usage := &session.RunUsage{
		InputTokens:      h.state.inputTokens,
		OutputTokens:     h.state.outputTokens,
		CacheReadTokens:  h.state.cacheReadTokens,
		CacheWriteTokens: h.state.cacheWriteTokens,
	}
	outcome := session.RunOutcome{
		Status:        session.RunStatusCompleted,
		AssistantText: strings.Join(h.state.textChunks, ""),
		HarnessRef:    strPtr(h.state.harnessRef),
		Usage:         usage,
		ContextTokens: h.state.contextTokens,
		ContextWindow: h.state.contextWindow,
		LastSuggestion: strPtr(h.state.suggestion),
	}
	if cancelled || ctx.Err() != nil {
		outcome.Status = session.RunStatusCancelled
		return outcome, nil
	}
	if h.state.terminalErr != nil {
		outcome.Status = session.RunStatusFailed
		code := extractErrKey(h.state.terminalErr)
		msg := h.redactor.RedactText(h.state.terminalErr.Error())
		outcome.ErrorCode = &code
		outcome.ErrorMessage = &msg
		return outcome, nil
	}
	if readErr != nil || (exitCode != 0 && !h.state.turnCompleted) {
		stderrClean := h.redactor.RedactText(strings.TrimSpace(h.mp.stderrText()))
		errText := firstNonEmpty(stderrClean, fmt.Sprintf("claude exited with status %d", exitCode))
		if readErr != nil {
			errText = h.redactor.RedactText(readErr.Error())
		} else if waitErr != nil && stderrClean == "" {
			errText = h.redactor.RedactText(waitErr.Error())
		}
		classified := ClassifyClaudeErrorText(errText)
		code := errno.HarnessProcessError.Key
		if classified != nil {
			code = classified.Key
			errText = classified.Message
		}
		outcome.Status = session.RunStatusFailed
		outcome.ErrorCode = &code
		outcome.ErrorMessage = &errText
		return outcome, nil
	}
	return outcome, nil
}

func extractErrKey(err error) string {
	if err == nil {
		return ""
	}
	var e errno.ErrNo
	if errors.As(err, &e) && e.Key != "" {
		return e.Key
	}
	return errno.HarnessProcessError.Key
}
