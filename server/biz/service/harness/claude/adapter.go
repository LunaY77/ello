// Package claude bridges Ello runs to the official `claude` CLI over
// bidirectional `stream-json` NDJSON stdio with proc.TreeGuard process-tree
// isolation, interactive `control_request`/`control_response` tool approval,
// live mid-run steering, read-only local settings model discovery, and
// SecretRedactor scrubbing.
package claude

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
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

// Probe inspects local `claude` CLI availability, version, health, auth mode,
// and dynamically discovered model schemas from local settings.
func (a *Adapter) Probe(ctx context.Context) (core.ProbeResult, error) {
	res := core.ProbeCLIHarness(ctx, core.CLIProbeSpec{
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
	})
	if res.Installed {
		res.AuthMode = a.detectAuthMode()
	}
	return res, nil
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
	if strings.ContainsRune(req.SystemPrompt, '\x00') ||
		strings.ContainsRune(req.FirstRunPrompt, '\x00') ||
		strings.ContainsRune(req.ContextDeltaMarkdown, '\x00') {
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
	if sp := strings.TrimSpace(req.SystemPrompt); sp != "" && !strings.ContainsRune(sp, '\x00') {
		// Always pass strictly the frozen req.SystemPrompt across both initial
		// and --resume invocations so Claude's system prompt prefix never drifts.
		// Single-token `--flag=value` ensures Markdown bullets (`- item`) are never parsed as flags.
		argv = append(argv, "--append-system-prompt="+sp)
	}
	for _, root := range req.Boundary.Roots {
		r := strings.TrimSpace(root)
		if r != "" && r != req.Boundary.CWD && !strings.HasPrefix(r, "-") && !strings.ContainsRune(r, '\x00') {
			argv = append(argv, "--add-dir="+r)
		}
	}
	return argv
}

func formatClaudeInitialTurnText(req core.RunRequest, images []core.ResolvedImageInput) string {
	isResume := req.HarnessRef != nil && strings.TrimSpace(*req.HarnessRef) != ""
	promptText := core.RenderRunInputs(req.Inputs)
	if imgPaths := core.FormatAttachedImagesBlock(images); imgPaths != "" {
		promptText = strings.TrimSpace(promptText + "\n\n" + imgPaths)
	}
	if hm := strings.TrimSpace(req.HandoffMarkdown); hm != "" {
		promptText = strings.TrimSpace(hm + "\n\n" + promptText)
	}
	if cd := strings.TrimSpace(req.ContextDeltaMarkdown); cd != "" {
		promptText = strings.TrimSpace(cd + "\n\n" + promptText)
	}
	if !isResume {
		if fr := strings.TrimSpace(req.FirstRunPrompt); fr != "" {
			prefix := "<ello_first_run>\n" + fr + "\n</ello_first_run>"
			if promptText == "" {
				promptText = prefix
			} else {
				promptText = prefix + "\n\n" + promptText
			}
		}
	}
	return promptText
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
		return nil, errno.HarnessExecutionError.WithMessage(redactor.RedactText(err.Error())).WithCause(err)
	}

	images := core.ExtractRunInputImages(req.Inputs, req.ScratchDir)
	promptText := formatClaudeInitialTurnText(req, images)
	frameBytes, mErr := formatClaudeUserFrame(promptText, images)
	if mErr != nil {
		_ = mp.ForceKill()
		_, _ = mp.Wait()
		return nil, errno.HarnessExecutionError.WithMessage("failed to encode initial Claude user frame").WithCause(mErr)
	}
	if wErr := mp.WriteLine(frameBytes); wErr != nil {
		_ = mp.ForceKill()
		_, _ = mp.Wait()
		return nil, errno.HarnessExecutionError.WithMessage("failed to send initial Claude user frame").WithCause(wErr)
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
