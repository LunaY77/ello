package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/envguard"
	"github.com/LunaY77/ello/server/pkg/proc"
)

const (
	// MaxShellOutputBytes caps combined stdout/stderr retention per stream at 30 KB.
	MaxShellOutputBytes      = 30000
	defaultBashTimeoutS      = 120
	maxBashTimeoutS          = 600
	shellTerminateGrace      = 2 * time.Second
	shellHeadKeepBytes       = 15000
	shellTailKeepBytes       = 15000
	maxBackgroundUnreadBytes = MaxShellOutputBytes * 2
)

var nonInteractiveEnv = []string{
	"PAGER=cat",
	"GIT_PAGER=cat",
	"CI=true",
	"GIT_TERMINAL_PROMPT=0",
	"GIT_EDITOR=true",
	"EDITOR=true",
	"DEBIAN_FRONTEND=noninteractive",
	"NO_COLOR=1",
	"TERM=dumb",
	"PIP_NO_INPUT=1",
}

var bashSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "command": {"type": "string", "minLength": 1, "description": "Shell command to execute in the workspace directory"},
    "timeout": {"type": "integer", "minimum": 1, "maximum": 600, "description": "Timeout in seconds (default 120)"},
    "run_in_background": {"type": "boolean", "description": "Start in background and return a task_id for bash_output"}
  },
  "required": ["command"],
  "additionalProperties": false
}`)

var bashOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "task_id": {"type": "string", "minLength": 1, "description": "Background shell task_id returned by bash"},
    "stdin": {"type": "string", "description": "Optional text to write to stdin before reading"},
    "close_stdin": {"type": "boolean", "description": "Close stdin after writing"},
    "timeout": {"type": "integer", "minimum": 0, "maximum": 600, "description": "Seconds to wait for new output"}
  },
  "required": ["task_id"],
  "additionalProperties": false
}`)

type bashArgs struct {
	Command         string `json:"command"`
	Timeout         int    `json:"timeout"`
	RunInBackground bool   `json:"run_in_background"`
}

type bashOutputArgs struct {
	TaskID     string  `json:"task_id"`
	Stdin      *string `json:"stdin"`
	CloseStdin bool    `json:"close_stdin"`
	Timeout    int     `json:"timeout"`
}

// BashOption customizes a BashTool instance.
type BashOption func(*BashTool)

// WithBashExtraEnv configures domain-agnostic subprocess environment overrides
// and sensitive-key allowlist entries for foreground and background shell runs.
// Maps are defensively cloned so later caller mutations cannot race.
func WithBashExtraEnv(extraEnv map[string]string, extraPass map[string]struct{}) BashOption {
	return func(t *BashTool) {
		t.extraEnv = maps.Clone(extraEnv)
		t.extraEnvPass = maps.Clone(extraPass)
		t.hasCustomEnv = true
	}
}

// BashTool executes shell commands inside workDir protected by proc.TreeGuard,
// output caps, timeout reaping, sanitized extra environment injection, and
// SecretRedactor scrubbing.
type BashTool struct {
	workDir      string
	shells       *ShellManager
	redactor     agent.SecretRedactor
	extraEnv     map[string]string
	extraEnvPass map[string]struct{}
	extraSecrets []string
	hasCustomEnv bool
}

// NewBashTool constructs a BashTool bound to workDir, optional ShellManager,
// optional SecretRedactor, and optional BashOption overrides.
func NewBashTool(workDir string, shells *ShellManager, redactor agent.SecretRedactor, opts ...BashOption) *BashTool {
	t := &BashTool{workDir: workDir, shells: shells, redactor: redactor}
	for _, opt := range opts {
		if opt != nil {
			opt(t)
		}
	}
	if !t.hasCustomEnv && t.shells != nil {
		t.extraEnv, t.extraEnvPass = t.shells.defaultExtraEnv()
	}
	if t.shells == nil {
		t.shells = NewShellManager(WithShellExtraEnv(t.extraEnv, t.extraEnvPass))
	}
	t.extraSecrets = envguard.CollectAllowlistedSensitiveValues(t.extraEnv, t.extraEnvPass)
	return t
}

// Name returns "bash".
func (t *BashTool) Name() string { return "bash" }

// Description describes the bash tool contract.
func (t *BashTool) Description() string {
	return "Run a shell command in the workspace directory with non-interactive defaults, process-tree cleanup on timeout, 30KB stream caps, and secret redaction. Supports run_in_background."
}

// Schema returns the JSON Schema for bash arguments.
func (t *BashTool) Schema() json.RawMessage { return bashSchema }

// ReadOnly returns false.
func (t *BashTool) ReadOnly() bool { return false }

// ConcurrentSafe returns false.
func (t *BashTool) ConcurrentSafe() bool { return false }

// Timeout returns 0 (managed per-call by args.Timeout).
func (t *BashTool) Timeout() time.Duration { return 0 }

// Display formats a compact label for bash calls.
func (t *BashTool) Display(rawArgs json.RawMessage) tool.Display {
	var a bashArgs
	if err := json.Unmarshal(rawArgs, &a); err != nil {
		return tool.Display{Title: "Bash"}
	}
	summary := strings.Join(strings.Fields(a.Command), " ")
	if a.RunInBackground {
		summary += " · background"
	}
	return tool.Display{Title: "Bash", Summary: summary}
}

// Execute runs the command in foreground (or spawns a managed background shell).
func (t *BashTool) Execute(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
	var args bashArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid bash arguments", err)
	}
	if args.RunInBackground {
		taskID, err := t.shells.StartWithEnv(ctx, t.workDir, args.Command, t.extraEnv, t.extraEnvPass)
		if err != nil {
			return tool.Result{}, err
		}
		payload, _ := json.Marshal(map[string]any{"status": "accepted", "task_id": taskID})
		return tool.Result{
			Content:  string(payload),
			Metadata: map[string]any{"status": "accepted", "task_id": taskID},
			Summary:  fmt.Sprintf("Running in background (task %s)", taskID),
		}, nil
	}
	timeoutSec := args.Timeout
	if timeoutSec <= 0 {
		timeoutSec = defaultBashTimeoutS
	}
	if timeoutSec > maxBashTimeoutS {
		timeoutSec = maxBashTimeoutS
	}
	return t.runForeground(ctx, args.Command, time.Duration(timeoutSec)*time.Second)
}

func (t *BashTool) runForeground(ctx context.Context, command string, timeout time.Duration) (tool.Result, error) {
	guard, err := proc.NewTreeGuard()
	if err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "create process tree guard", err)
	}
	defer func() { _ = guard.Close() }()

	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := buildShellCommand(cmdCtx, t.workDir, command, t.extraEnv, t.extraEnvPass)
	guard.ConfigureCmd(cmd)

	stdoutCap := newHeadTailCapture(shellHeadKeepBytes, shellTailKeepBytes)
	stderrCap := newHeadTailCapture(shellHeadKeepBytes, shellTailKeepBytes)
	cmd.Stdout = stdoutCap
	cmd.Stderr = stderrCap

	if err := cmd.Start(); err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "cannot start shell", err)
	}
	_ = guard.Attach(cmd.Process.Pid)

	waitCh := make(chan error, 1)
	gopool.CtxGo(ctx, func() {
		waitCh <- cmd.Wait()
	})

	var waitErr error
	timedOut := false
	select {
	case waitErr = <-waitCh:
	case <-cmdCtx.Done():
		timedOut = ctx.Err() == nil
		_, _ = guard.Terminate(context.WithoutCancel(ctx), shellTerminateGrace)
		waitErr = <-waitCh
	}

	stdout := t.scrub(stdoutCap.String())
	stderr := t.scrub(stderrCap.String())
	if timedOut {
		return tool.Result{}, agent.NewError(agent.ErrKindToolTimeout, formatTimeoutOutput(timeout, stdout, stderr))
	}
	if ctx.Err() != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindCancelled, "shell command cancelled", ctx.Err())
	}

	exitCode := extractExitCode(waitErr)
	content := formatBashContent(stdout, stderr, exitCode)
	return tool.Result{
		Content: content,
		Metadata: map[string]any{
			"stdout":    stdout,
			"stderr":    stderr,
			"exit_code": exitCode,
		},
		Summary: fmt.Sprintf("exit code %d", exitCode),
	}, nil
}

func (t *BashTool) scrub(text string) string {
	if t.redactor == nil || text == "" {
		return text
	}
	return t.redactor.RedactText(text, t.extraSecrets...)
}

// BashOutputTool reads incremental output (and optionally writes stdin) for a
// background shell started by BashTool.
type BashOutputTool struct {
	shells   *ShellManager
	redactor agent.SecretRedactor
}

// NewBashOutputTool constructs a BashOutputTool sharing shells with BashTool.
func NewBashOutputTool(shells *ShellManager, redactor agent.SecretRedactor) *BashOutputTool {
	if shells == nil {
		shells = NewShellManager()
	}
	return &BashOutputTool{shells: shells, redactor: redactor}
}

// Name returns "bash_output".
func (t *BashOutputTool) Name() string { return "bash_output" }

// Description describes the bash_output tool contract.
func (t *BashOutputTool) Description() string {
	return "Read new output of a background bash command since the last read, optionally writing/closing stdin first."
}

// Schema returns the JSON Schema for bash_output arguments.
func (t *BashOutputTool) Schema() json.RawMessage { return bashOutputSchema }

// ReadOnly returns false.
func (t *BashOutputTool) ReadOnly() bool { return false }

// ConcurrentSafe returns false.
func (t *BashOutputTool) ConcurrentSafe() bool { return false }

// Timeout returns 0.
func (t *BashOutputTool) Timeout() time.Duration { return 0 }

// Execute reads incremental background shell output and redacts secrets.
func (t *BashOutputTool) Execute(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
	var args bashOutputArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid bash_output arguments", err)
	}
	out, exitCode, extraSecrets, err := t.shells.ReadNewWithSecrets(ctx, args.TaskID, args.Stdin, args.CloseStdin, time.Duration(args.Timeout)*time.Second)
	if err != nil {
		return tool.Result{}, err
	}
	if t.redactor != nil && out != "" {
		out = t.redactor.RedactText(out, extraSecrets...)
	}
	statusLine := "[running]"
	summary := "running"
	if exitCode != nil {
		statusLine = fmt.Sprintf("[exit code: %d]", *exitCode)
		summary = fmt.Sprintf("exit code %d", *exitCode)
	}
	body := strings.TrimRight(out, "\r\n")
	if body == "" {
		body = "(no new output)"
	}
	return tool.Result{
		Content: body + "\n" + statusLine,
		Metadata: map[string]any{
			"task_id":   args.TaskID,
			"output":    out,
			"exit_code": exitCode,
		},
		Summary: summary,
	}, nil
}

func buildShellCommand(
	ctx context.Context,
	workDir, command string,
	extraEnv map[string]string,
	extraEnvPass map[string]struct{},
) *exec.Cmd {
	shellBin, shellArgs := resolveShellBinary(command)
	cmd := exec.CommandContext(ctx, shellBin, shellArgs...)
	if workDir != "" {
		cmd.Dir = workDir
	}
	cmd.Env = envguard.SanitizeEnvWithExtraPass(os.Environ(), extraEnv, extraEnvPass, nonInteractiveEnv)
	return cmd
}

// resolveShellBinary selects the native OS shell binary and arguments.
// On Windows, it follows pwsh -> powershell.exe -> cmd.exe and never selects
// WSL stub bash.exe binaries (System32\bash.exe / WindowsApps\bash.exe).
func resolveShellBinary(command string) (string, []string) {
	if runtime.GOOS == "windows" {
		if pwsh, err := exec.LookPath("pwsh"); err == nil && !isForbiddenWindowsWSLStub(pwsh) {
			return pwsh, []string{"-NoProfile", "-NonInteractive", "-Command", command}
		}
		if ps, err := exec.LookPath("powershell.exe"); err == nil && !isForbiddenWindowsWSLStub(ps) {
			return ps, []string{"-NoProfile", "-NonInteractive", "-Command", command}
		}
		if cmdExe, err := exec.LookPath("cmd.exe"); err == nil {
			return cmdExe, []string{"/c", command}
		}
		return "cmd.exe", []string{"/c", command}
	}
	shellBin := "/bin/bash"
	if _, err := os.Stat(shellBin); err != nil {
		shellBin = "/bin/sh"
	}
	return shellBin, []string{"-c", command}
}

// isForbiddenWindowsWSLStub reports whether shellPath points to a Windows WSL
// bash.exe stub (e.g. C:\Windows\System32\bash.exe or WindowsApps\bash.exe)
// that would escape Windows Job Object TreeGuard isolation.
func isForbiddenWindowsWSLStub(shellPath string) bool {
	norm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(shellPath), "\\", "/"))
	return strings.HasSuffix(norm, "/system32/bash.exe") ||
		strings.HasSuffix(norm, "/syswow64/bash.exe") ||
		strings.HasSuffix(norm, "/windowsapps/bash.exe")
}

// ValidateWindowsShellPath rejects WSL bash.exe stub paths if a caller supplies
// an explicit shell executable on Windows.
func ValidateWindowsShellPath(shellPath string) error {
	if isForbiddenWindowsWSLStub(shellPath) {
		return agent.NewError(agent.ErrKindSecurity, fmt.Sprintf("WSL stub shell %q is forbidden on Windows", shellPath))
	}
	return nil
}

func extractExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 1
}
