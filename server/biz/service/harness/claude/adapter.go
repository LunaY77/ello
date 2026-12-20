// Package claude bridges Ello runs to the official `claude` CLI over
// bidirectional `stream-json` NDJSON stdio with proc.TreeGuard process-tree
// isolation, interactive `control_request`/`control_response` tool approval,
// live mid-run steering, read-only local settings model discovery, and
// SecretRedactor scrubbing.
package claude

import (
	"context"
	"encoding/json"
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

// Options configures a ClaudeAdapter instance.
type Options struct {
	Binary               string
	CmdFactory           core.CommandFactory
	VersionProber        core.VersionProber
	DefaultContextWindow int64
	StopGrace            time.Duration
	JournalCoordinator   *sessjournal.Coordinator
	Redactor             *eventbus.SecretRedactor
	Clock                func() time.Time
	ConfigDir            string              // Optional override for $CLAUDE_CONFIG_DIR / ~/.claude (used for isolation in tests).
	LookupEnv            func(string) string // Optional env lookup override for isolated unit tests.
}

// Adapter bridges Ello runs to the official `claude` CLI over bidirectional
// `stream-json` stdio with TreeGuard process-tree isolation, interactive tool
// approval, live steer, and SecretRedactor scrubbing.
type Adapter struct {
	binary               string
	cmdFactory           core.CommandFactory
	versionProber        core.VersionProber
	detailedProber       core.DetailedVersionProber
	defaultContextWindow int64
	stopGrace            time.Duration
	journalCoord         *sessjournal.Coordinator
	redactor             *eventbus.SecretRedactor
	clock                func() time.Time
	configDir            string
	lookupEnv            func(string) string
	probeMu              sync.Mutex
	lastProbeSnap        claudeLocalSnapshot
}

// NewAdapter constructs a Claude CLI Adapter.
func NewAdapter(opts Options) *Adapter {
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
		grace = core.DefaultStopGrace
	}
	var detailed core.DetailedVersionProber
	prober := opts.VersionProber
	if prober == nil {
		detailed = core.DefaultDetailedVersionProber(opts.CmdFactory)
		prober = core.DefaultVersionProber(opts.CmdFactory)
	}
	return &Adapter{
		binary:               bin,
		cmdFactory:           opts.CmdFactory,
		versionProber:        prober,
		detailedProber:       detailed,
		defaultContextWindow: ctxWin,
		stopGrace:            grace,
		journalCoord:         opts.JournalCoordinator,
		redactor:             core.DefaultRedactor(opts.Redactor),
		clock:                opts.Clock,
		configDir:            opts.ConfigDir,
		lookupEnv:            opts.LookupEnv,
	}
}

// ID returns session.HarnessClaude.
func (a *Adapter) ID() sse.HarnessID {
	return sse.HarnessClaude
}

// Capabilities declares Claude Code's runtime capabilities.
func (a *Adapter) Capabilities() core.Capabilities {
	return core.Capabilities{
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

// Probe inspects local `claude` CLI availability, version, health, and
// dynamically discovered model schemas from local settings.
func (a *Adapter) Probe(ctx context.Context) (core.ProbeResult, error) {
	return core.ProbeCLIHarness(ctx, core.CLIProbeSpec{
		HarnessID:       sse.HarnessClaude,
		DisplayName:     "Claude CLI",
		Binary:          a.binary,
		MinVersion:      MinClaudeVersion,
		Capabilities:    a.Capabilities(),
		DefaultModels:   a.discoverModels(),
		DefaultCommands: DefaultClaudeCommands,
		VersionProber:   a.versionProber,
		DetailedProber:  a.detailedProber,
		Clock:           a.clock,
	}), nil
}

// ValidateRunRequest rejects CLI option injection (`-`-prefixed values) and
// NUL bytes on Claude CLI flag arguments before process launch.
func ValidateRunRequest(req core.RunRequest) error {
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
	if strings.ContainsRune(req.SystemPrompt, '\x00') || strings.ContainsRune(req.FirstRunPrompt, '\x00') {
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
func (a *Adapter) BuildArgv(req core.RunRequest) []string {
	argv := []string{
		"-p",
		"--verbose",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--include-partial-messages",
		"--replay-user-messages",
		"--forward-subagent-text",
	}
	argv = append(argv, PermissionFlags(req.PermissionMode)...)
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
	if sp := combineClaudeSystemPrompt(req.SystemPrompt, req.FirstRunPrompt); sp != "" && !strings.ContainsRune(sp, '\x00') {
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

func combineClaudeSystemPrompt(persistent, firstRun string) string {
	p := strings.TrimSpace(persistent)
	fr := strings.TrimSpace(firstRun)
	switch {
	case p != "" && fr != "":
		return p + "\n\n" + fr
	case p != "":
		return p
	default:
		return fr
	}
}

func buildClaudeToolsFlags(tp core.ToolsPolicy) []string {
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
func (a *Adapter) Start(ctx context.Context, req core.RunRequest) (core.RunHandle, error) {
	if err := ValidateRunRequest(req); err != nil {
		return nil, err
	}
	req.HarnessID = sse.HarnessClaude
	redactor := core.DefaultRedactor(req.Redactor)
	if req.Redactor == nil {
		redactor = a.redactor
	}
	env := core.FilterSubprocessEnv(core.BaseHostEnv(), req.Boundary.Env, req.Boundary.ExtraPass)
	mp, err := core.StartManagedProcess(ctx, a.cmdFactory, a.binary, a.BuildArgv(req), req.Boundary.CWD, env)
	if err != nil {
		return nil, errno.HarnessProcessError.WithMessage(redactor.RedactText(err.Error())).WithCause(err)
	}

	images := core.ExtractRunInputImages(req.Inputs, req.ScratchDir)
	promptText := core.RenderRunInputs(req.Inputs)
	if imgPaths := core.FormatAttachedImagesBlock(images); imgPaths != "" {
		promptText = strings.TrimSpace(promptText + "\n\n" + imgPaths)
	}
	if req.HandoffMarkdown != "" {
		promptText = strings.TrimSpace(req.HandoffMarkdown + "\n\n" + promptText)
	}
	frameBytes, mErr := formatClaudeUserFrame(promptText, images)
	if mErr != nil {
		_ = mp.ForceKill()
		_, _ = mp.Wait()
		return nil, errno.HarnessProcessError.WithMessage("failed to encode initial Claude user frame").WithCause(mErr)
	}
	if wErr := mp.WriteLine(frameBytes); wErr != nil {
		_ = mp.ForceKill()
		_, _ = mp.Wait()
		return nil, errno.HarnessProcessError.WithMessage("failed to send initial Claude user frame").WithCause(wErr)
	}

	recorder := core.NewProcessJournalRecorder(ctx, core.ProcessJournalConfig{
		Coordinator: a.journalCoord,
		SessionID:   req.SessionID,
		RunID:       req.RunID,
		Model:       req.Model,
		Redactor:    redactor,
		EventSink:   req.EventSink,
		HarnessID:   sse.HarnessClaude,
	})
	streamState := NewStreamState(a.defaultContextWindow)
	streamState.SetRecorder(recorder)

	h := &claudeHandle{
		runID:     req.RunID,
		mp:        mp,
		req:       req,
		redactor:  redactor,
		state:     streamState,
		recorder:  recorder,
		stopGrace: a.stopGrace,
		done:      make(chan struct{}),
	}
	gopool.CtxGo(ctx, func() {
		h.runLoop(ctx)
	})
	return h, nil
}

// Close releases adapter-level resources (no-op for stateless Adapter).
func (a *Adapter) Close() error {
	return nil
}

type claudeImageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type claudeUserContentBlock struct {
	Type   string             `json:"type"`
	Text   string             `json:"text,omitempty"`
	Source *claudeImageSource `json:"source,omitempty"`
}

type claudeUserMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type claudeUserFrame struct {
	Type    string            `json:"type"`
	Message claudeUserMessage `json:"message"`
}

type claudeControlResponseBody struct {
	Behavior     string          `json:"behavior"`
	Message      string          `json:"message,omitempty"`
	UpdatedInput json.RawMessage `json:"updatedInput,omitempty"`
}

type claudeControlResponseOuter struct {
	Subtype   string                    `json:"subtype"`
	RequestID string                    `json:"request_id"`
	Response  claudeControlResponseBody `json:"response"`
}

type claudeControlResponseFrame struct {
	Type     string                     `json:"type"`
	Response claudeControlResponseOuter `json:"response"`
}

func formatClaudeUserFrame(text string, images []core.ResolvedImageInput) ([]byte, error) {
	if len(images) == 0 {
		return core.MarshalCanonicalJSON(claudeUserFrame{
			Type: "user",
			Message: claudeUserMessage{
				Role:    "user",
				Content: text,
			},
		})
	}
	blocks := make([]claudeUserContentBlock, 0, len(images)+1)
	for _, img := range images {
		blocks = append(blocks, claudeUserContentBlock{
			Type: "image",
			Source: &claudeImageSource{
				Type:      "base64",
				MediaType: img.MediaType,
				Data:      img.Base64,
			},
		})
	}
	if strings.TrimSpace(text) != "" {
		blocks = append(blocks, claudeUserContentBlock{
			Type: "text",
			Text: text,
		})
	}
	return core.MarshalCanonicalJSON(claudeUserFrame{
		Type: "user",
		Message: claudeUserMessage{
			Role:    "user",
			Content: blocks,
		},
	})
}

type claudeHandle struct {
	runID     string
	mp        *core.ManagedProcess
	req       core.RunRequest
	redactor  *eventbus.SecretRedactor
	state     *StreamState
	recorder  *core.ProcessJournalRecorder
	stopGrace time.Duration

	mu        sync.Mutex
	cancelled bool
	outcome   scheduler.RunOutcome
	waitErr   error
	done      chan struct{}
}

// RunID returns the active run identifier.
func (h *claudeHandle) RunID() string { return h.runID }

// PID returns the OS process ID of the Claude CLI subprocess.
func (h *claudeHandle) PID() int { return h.mp.PID() }

// Steer injects a live user message frame into Claude CLI's stream-json stdin.
func (h *claudeHandle) Steer(_ context.Context, item scheduler.RunInputItem) (bool, error) {
	images := core.ExtractRunInputImages([]scheduler.RunInputItem{item}, h.req.ScratchDir)
	text := strings.TrimSpace(item.Text)
	if imgPaths := core.FormatAttachedImagesBlock(images); imgPaths != "" {
		text = strings.TrimSpace(text + "\n\n" + imgPaths)
	}
	if text == "" && len(images) == 0 {
		return false, nil
	}
	raw, err := formatClaudeUserFrame(text, images)
	if err != nil {
		return false, err
	}
	if err := h.mp.WriteLine(raw); err != nil {
		return false, err
	}
	return true, nil
}

// Cancel gracefully terminates the Claude CLI process tree.
func (h *claudeHandle) Cancel(ctx context.Context) error {
	h.mu.Lock()
	h.cancelled = true
	h.mu.Unlock()
	return h.mp.Terminate(ctx, h.stopGrace)
}

// ForceKill immediately destroys the Claude CLI process tree.
func (h *claudeHandle) ForceKill(_ context.Context) error {
	h.mu.Lock()
	h.cancelled = true
	h.mu.Unlock()
	return h.mp.ForceKill()
}

// Wait blocks until the Claude run completes or ctx is cancelled.
func (h *claudeHandle) Wait(ctx context.Context) (scheduler.RunOutcome, error) {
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
	defer h.recorder.Discard()
	readErr := core.ReadNDJSONLines(h.mp.Stdout(), func(line []byte) error {
		raw := json.RawMessage(line)
		if !core.IsJSONObject(raw) {
			return nil
		}
		if ctrl := ExtractControlRequest(raw); ctrl != nil {
			return h.handleApproval(ctx, ctrl)
		}
		h.state.TranslateFrame(raw, h.req, h.redactor)
		if h.state.turnCompleted {
			h.mp.CloseStdin()
		}
		return nil
	})
	exitCode, waitErr := h.mp.Wait()
	h.outcome, h.waitErr = h.buildFinalOutcome(ctx, exitCode, readErr, waitErr)
}

// handleApproval evaluates an inbound Claude `control_request` via the shared
// approval helper and writes the `control_response` frame back to stdin.
// If encoding or writing the response fails, the subprocess is force-killed and
// a non-nil error is returned so runLoop fails cleanly instead of deadlocking.
func (h *claudeHandle) handleApproval(ctx context.Context, ctrl *ControlRequest) error {
	decision := core.DecideApprovalWithEvents(
		ctx,
		h.req,
		h.redactor, sse.HarnessClaude, ctrl.RequestID,
		ctrl.ToolName,
		ctrl.Arguments,
		ctrl.RawArguments,
	)
	body := claudeControlResponseBody{
		Behavior: "deny",
		Message:  core.FirstNonEmpty(decision.Reason, "Denied by Ello approval policy"),
	}
	if decision.Approved {
		updated := ctrl.RawArguments
		if core.IsJSONObject(decision.ModifiedArguments) {
			updated = decision.ModifiedArguments
		}
		body = claudeControlResponseBody{
			Behavior:     "allow",
			UpdatedInput: core.NormalizeJSONObjectRaw(updated),
		}
	}
	respFrame := claudeControlResponseFrame{
		Type: "control_response",
		Response: claudeControlResponseOuter{
			Subtype:   "success",
			RequestID: ctrl.RequestID,
			Response:  body,
		},
	}
	raw, err := core.MarshalCanonicalJSON(respFrame)
	if err != nil {
		slog.ErrorContext(ctx, "failed to marshal Claude approval response",
			"run_id", h.runID,
			"request_id", ctrl.RequestID,
			"error", err,
		)
		h.state.terminalErr = errno.HarnessProcessError.WithMessage("failed to encode Claude approval response").WithCause(err)
		_ = h.mp.ForceKill()
		return h.state.terminalErr
	}
	if err := h.mp.WriteLine(raw); err != nil {
		slog.ErrorContext(ctx, "failed to write Claude approval response to stdin",
			"run_id", h.runID,
			"request_id", ctrl.RequestID,
			"error", err,
		)
		h.state.terminalErr = errno.HarnessProcessError.WithMessage("failed to deliver Claude approval response").WithCause(err)
		_ = h.mp.ForceKill()
		return h.state.terminalErr
	}
	return nil
}

func (h *claudeHandle) buildFinalOutcome(ctx context.Context, exitCode int, readErr, waitErr error) (scheduler.RunOutcome, error) {
	h.mu.Lock()
	cancelled := h.cancelled
	h.mu.Unlock()

	usage := &scheduler.RunUsage{
		Model:            strings.TrimSpace(h.req.Model),
		InputTokens:      h.state.InputTokens(),
		OutputTokens:     h.state.OutputTokens(),
		CacheReadTokens:  h.state.CacheReadTokens(),
		CacheWriteTokens: h.state.CacheWriteTokens(),
	}
	assistantText := strings.Join(h.state.textChunks, "")
	journalRes, _ := h.recorder.FlushTerminal(ctx, usage, assistantText)
	costUSD, savingsUSD := core.EstimateRunCostUSD(sse.HarnessClaude, h.req.Model, usage)

	outcome := scheduler.RunOutcome{
		Status:             scheduler.RunStatusCompleted,
		AssistantText:      assistantText,
		AssistantPersisted: journalRes.AssistantPersisted,
		HarnessRef:         core.StrPtr(h.state.harnessRef),
		Usage:              usage,
		CostUSDEst:         costUSD,
		CacheSavingsUSDEst: savingsUSD,
		ContextTokens:      h.state.contextTokens,
		ContextWindow:      h.state.contextWindow,
		HasFileChanges:     journalRes.HasFileChanges,
		LastSuggestion:     core.StrPtr(h.state.suggestion),
	}
	if cancelled || ctx.Err() != nil {
		outcome.Status = scheduler.RunStatusCancelled
		return outcome, nil
	}
	if h.state.terminalErr != nil {
		outcome.Status = scheduler.RunStatusFailed
		code := core.ExtractErrKey(h.state.terminalErr)
		msg := h.redactor.RedactText(h.state.terminalErr.Error())
		outcome.ErrorCode = &code
		outcome.ErrorMessage = &msg
		return outcome, nil
	}
	if readErr != nil || (exitCode != 0 && !h.state.turnCompleted) {
		stderrClean := h.redactor.RedactText(strings.TrimSpace(h.mp.StderrText()))
		errText := core.FirstNonEmpty(stderrClean, fmt.Sprintf("claude exited with status %d", exitCode))
		if readErr != nil {
			errText = h.redactor.RedactText(readErr.Error())
		} else if waitErr != nil && stderrClean == "" {
			errText = h.redactor.RedactText(waitErr.Error())
		}
		classified := ClassifyErrorText(errText)
		code := errno.HarnessProcessError.Key
		if classified != nil {
			code = classified.Key
			errText = classified.Message
		}
		outcome.Status = scheduler.RunStatusFailed
		outcome.ErrorCode = &code
		outcome.ErrorMessage = &errText
		return outcome, nil
	}
	return outcome, nil
}
