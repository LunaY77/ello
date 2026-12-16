package automation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/proc"
)

const (
	defaultDriverBinary     = "agent-browser"
	defaultDriverTimeout    = 30 * time.Second
	defaultHeadlessMaxProfs = 16
	defaultHeadlessIdleTTL  = 10 * time.Minute
	defaultProcessStopGrace = 2 * time.Second
)

// SubprocessResult captures raw exit code and streams from a driver invocation.
type SubprocessResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
	PID      int
}

// CommandRunner abstracts subprocess execution for the headless browser driver
// so unit tests can inject deterministic in-memory runners.
type CommandRunner interface {
	Run(ctx context.Context, argv []string, stdinData []byte, timeout time.Duration) (SubprocessResult, error)
	Close(ctx context.Context) error
}

// DriverOutput is the parsed and redacted outcome of a single browser driver call.
type DriverOutput struct {
	OK            bool
	Output        string
	URL           string
	Title         string
	Navigated     bool
	Snapshot      *string
	ConsoleErrors []string
	Dialogs       []string
	Downloads     []string
	NewTabIDs     []string
	BlockedPrint  bool
	Signals       HandoffSignals
	ErrorCode     *string
	ErrorMessage  *string
}

// DriverBatchStepOutput is the parsed and redacted outcome of one batch step.
type DriverBatchStepOutput struct {
	Index         int
	OK            bool
	Output        string
	URL           string
	Title         string
	Navigated     bool
	Snapshot      *string
	ConsoleErrors []string
	Dialogs       []string
	Downloads     []string
	BlockedPrint  bool
	Signals       HandoffSignals
	ErrorCode     *string
	ErrorMessage  *string
}

// ProcCommandRunner executes driver subprocesses guarded by server/pkg/proc
// TreeGuard (Windows Job Objects / POSIX process groups) so child trees are
// always reaped cleanly on timeout, cancellation, or shutdown.
type ProcCommandRunner struct {
	mu     sync.Mutex
	active map[int]proc.TreeGuard
	closed bool
}

// NewProcCommandRunner constructs a process-tree-guarded CommandRunner.
func NewProcCommandRunner() *ProcCommandRunner {
	return &ProcCommandRunner{
		active: make(map[int]proc.TreeGuard),
	}
}

// ActiveProcessCount returns the number of currently running driver processes.
func (r *ProcCommandRunner) ActiveProcessCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.active)
}

// Run launches argv without a shell, attaches its PID to a fresh TreeGuard,
// feeds stdinData (used for secret values so secrets never appear in argv), and
// guarantees process-tree termination on timeout or cancellation.
func (r *ProcCommandRunner) Run(
	ctx context.Context,
	argv []string,
	stdinData []byte,
	timeout time.Duration,
) (SubprocessResult, error) {
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return SubprocessResult{}, errno.ValidationError.WithMessage("Driver argv must not be empty.")
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return SubprocessResult{}, errno.BrowserDriverError.WithMessage("Headless browser command runner is closed.")
	}
	r.mu.Unlock()

	if timeout <= 0 {
		timeout = defaultDriverTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	guard, err := proc.NewTreeGuard()
	if err != nil {
		return SubprocessResult{}, errno.BrowserDriverError.WithMessage(fmt.Sprintf("Create process tree guard: %v", err))
	}

	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Env = buildCleanDriverEnv(os.Environ())
	guard.ConfigureCmd(cmd)
	if len(stdinData) > 0 {
		cmd.Stdin = bytes.NewReader(stdinData)
	}
	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		_ = guard.Close()
		return SubprocessResult{}, errno.BrowserDriverError.WithMessage(fmt.Sprintf("Start browser driver failed: %v", err))
	}

	pid := cmd.Process.Pid
	if err := guard.Attach(pid); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = guard.Close()
		return SubprocessResult{}, errno.BrowserDriverError.WithMessage(fmt.Sprintf("Attach process tree guard: %v", err))
	}

	r.mu.Lock()
	r.active[pid] = guard
	r.mu.Unlock()

	waitErr := cmd.Wait()

	r.mu.Lock()
	delete(r.active, pid)
	r.mu.Unlock()

	termCtx := context.WithoutCancel(ctx)
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		_, _ = guard.Terminate(termCtx, defaultProcessStopGrace)
		return SubprocessResult{}, errno.BrowserDriverError.WithMessage(
			fmt.Sprintf("Browser driver command timed out after %s.", timeout),
		)
	}
	if ctx.Err() != nil {
		_, _ = guard.Terminate(termCtx, defaultProcessStopGrace)
		return SubprocessResult{}, ctx.Err()
	}
	_ = guard.Close()

	exitCode := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = 1
		}
	}
	return SubprocessResult{
		ExitCode: exitCode,
		Stdout:   stdoutBuf.String(),
		Stderr:   stderrBuf.String(),
		PID:      pid,
	}, nil
}

// Close terminates all active driver process trees without leaving orphans.
func (r *ProcCommandRunner) Close(ctx context.Context) error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	guards := make([]proc.TreeGuard, 0, len(r.active))
	for _, g := range r.active {
		guards = append(guards, g)
	}
	clear(r.active)
	r.mu.Unlock()

	var firstErr error
	for _, g := range guards {
		if _, err := g.Terminate(ctx, defaultProcessStopGrace); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// HeadlessDriver wraps the local agent-browser CLI over CDP or isolated
// headless profiles while scrubbing all outputs through SecretRedactor.
type HeadlessDriver struct {
	binary         string
	runner         CommandRunner
	redactor       *eventbus.SecretRedactor
	defaultTimeout time.Duration
}

// NewHeadlessDriver constructs a HeadlessDriver backed by runner.
func NewHeadlessDriver(binary string, runner CommandRunner, redactor *eventbus.SecretRedactor) *HeadlessDriver {
	if strings.TrimSpace(binary) == "" {
		binary = defaultDriverBinary
	}
	if runner == nil {
		runner = NewProcCommandRunner()
	}
	if redactor == nil {
		redactor = eventbus.NewSecretRedactor()
	}
	return &HeadlessDriver{
		binary:         binary,
		runner:         runner,
		redactor:       redactor,
		defaultTimeout: defaultDriverTimeout,
	}
}

// BuildBaseArgv builds common CLI flags for desktop CDP or headless profiles.
func (d *HeadlessDriver) BuildBaseArgv(cdpWSURL, profileDir string, pinTab, headless bool) []string {
	argv := make([]string, 0, 8)
	argv = append(argv, d.binary)
	if cdpWSURL != "" {
		argv = append(argv, "--cdp", cdpWSURL)
		if pinTab {
			argv = append(argv, "--pin-tab")
		}
	} else {
		if headless {
			argv = append(argv, "--headless")
		}
		if profileDir != "" {
			argv = append(argv, "--profile", profileDir)
		}
	}
	argv = append(argv, "--json")
	return argv
}

// ExecuteAction runs one browser action and scrubs any resolvedSecret from all
// outputs and error strings. Resolved secrets are sent strictly via stdin.
func (d *HeadlessDriver) ExecuteAction(
	ctx context.Context,
	req BrowserActionRequest,
	cdpWSURL, profileDir string,
	headless bool,
	resolvedSecret string,
	hasSecret bool,
) (DriverOutput, error) {
	if err := validateDriverBaseArgs(cdpWSURL, profileDir); err != nil {
		return DriverOutput{}, err
	}
	if req.ExpectURL != nil && *req.ExpectURL != "" {
		if err := validateDriverURLArg("expect_url", *req.ExpectURL, true); err != nil {
			return DriverOutput{}, err
		}
	}
	base := d.BuildBaseArgv(cdpWSURL, profileDir, true, headless)
	subcmd, stdinData, err := buildActionSubcommand(req, resolvedSecret, hasSecret)
	if err != nil {
		return DriverOutput{}, err
	}
	if req.ExpectURL != nil && *req.ExpectURL != "" {
		subcmd = appendBeforeTerminator(subcmd, "--expect-url", strings.TrimSpace(*req.ExpectURL))
	}
	argv := append(base, subcmd...)
	timeout := time.Duration(req.EffectiveTimeoutMS()) * time.Millisecond
	if timeout < time.Second {
		timeout = time.Second
	}
	res, err := d.runner.Run(ctx, argv, stdinData, timeout)
	if err != nil {
		return DriverOutput{}, d.redactErr(err, resolvedSecret, hasSecret)
	}
	return d.parseSingleResult(res, req.Action == ActionSnapshot, resolvedSecret, hasSecret), nil
}

// ExecuteSnapshot runs a compact accessibility snapshot command.
func (d *HeadlessDriver) ExecuteSnapshot(
	ctx context.Context,
	cdpWSURL, profileDir string,
	headless, delta, interactiveOnly, compact bool,
	selector *string,
) (DriverOutput, error) {
	req := BrowserActionRequest{
		Action:          ActionSnapshot,
		Selector:        selector,
		Delta:           &delta,
		InteractiveOnly: &interactiveOnly,
		Compact:         &compact,
		TimeoutMS:       int(d.defaultTimeout / time.Millisecond),
	}
	return d.ExecuteAction(ctx, req, cdpWSURL, profileDir, headless, "", false)
}

// ExecuteBatch dispatches a multi-step batch payload over stdin JSON.
func (d *HeadlessDriver) ExecuteBatch(
	ctx context.Context,
	steps []BrowserActionRequest,
	bail bool,
	expectURL *string,
	cdpWSURL, profileDir string,
	headless bool,
	resolvedSecrets map[int]string,
) ([]DriverBatchStepOutput, error) {
	if err := validateDriverBaseArgs(cdpWSURL, profileDir); err != nil {
		return nil, err
	}
	if expectURL != nil && *expectURL != "" {
		if err := validateDriverURLArg("expect_url", *expectURL, true); err != nil {
			return nil, err
		}
	}
	argv := d.buildBatchArgv(cdpWSURL, profileDir, headless, bail, expectURL)
	wireSteps, extraSecrets, totalTimeout, err := buildBatchWireSteps(steps, resolvedSecrets)
	if err != nil {
		return nil, err
	}
	stdinPayload, err := json.Marshal(wireSteps)
	if err != nil {
		return nil, fmt.Errorf("encode batch steps: %w", err)
	}
	totalTimeout = clampBatchTimeout(totalTimeout, d.defaultTimeout)
	res, err := d.runner.Run(ctx, argv, stdinPayload, totalTimeout)
	if err != nil {
		return nil, d.redactErrMulti(err, extraSecrets)
	}
	return d.parseBatchResult(res, extraSecrets), nil
}

func (d *HeadlessDriver) buildBatchArgv(cdpWSURL, profileDir string, headless, bail bool, expectURL *string) []string {
	argv := append(d.BuildBaseArgv(cdpWSURL, profileDir, true, headless), "batch")
	if bail {
		argv = append(argv, "--bail")
	}
	if expectURL != nil && *expectURL != "" {
		argv = append(argv, "--expect-url", strings.TrimSpace(*expectURL))
	}
	return argv
}

func buildBatchWireSteps(
	steps []BrowserActionRequest,
	resolvedSecrets map[int]string,
) ([][]string, []string, time.Duration, error) {
	wireSteps := make([][]string, 0, len(steps))
	extraSecrets := make([]string, 0, len(resolvedSecrets))
	totalTimeout := time.Duration(0)
	for i, step := range steps {
		totalTimeout += time.Duration(step.EffectiveTimeoutMS()) * time.Millisecond
		sec, hasSec := resolvedSecrets[i]
		if hasSec && sec != "" {
			extraSecrets = append(extraSecrets, sec)
		}
		sub, err := buildSingleBatchWireStep(step, sec, hasSec)
		if err != nil {
			return nil, nil, 0, err
		}
		wireSteps = append(wireSteps, sub)
	}
	return wireSteps, extraSecrets, totalTimeout, nil
}

func buildSingleBatchWireStep(step BrowserActionRequest, sec string, hasSec bool) ([]string, error) {
	if (step.Action == ActionFill || step.Action == ActionType) && hasSec {
		target := targetSelector(step)
		if err := validateDriverArg("selector", target); err != nil {
			return nil, err
		}
		return []string{string(step.Action), "--", target, sec}, nil
	}
	sub, _, err := buildActionSubcommand(step, "", false)
	return sub, err
}

func clampBatchTimeout(total, minTimeout time.Duration) time.Duration {
	if total < minTimeout {
		return minTimeout
	}
	if total > 180*time.Second {
		return 180 * time.Second
	}
	return total
}

// Close terminates any active driver subprocesses.
func (d *HeadlessDriver) Close(ctx context.Context) error {
	return d.runner.Close(ctx)
}

func (d *HeadlessDriver) redactErr(err error, secret string, hasSecret bool) error {
	if !hasSecret || secret == "" {
		return d.redactErrMulti(err, nil)
	}
	return d.redactErrMulti(err, []string{secret})
}

func (d *HeadlessDriver) redactErrMulti(err error, extraSecrets []string) error {
	var appErr errno.ErrNo
	if errors.As(err, &appErr) {
		appErr.Message = NormalizePasswordMasks(d.redactor.RedactText(appErr.Message, extraSecrets...))
		return appErr
	}
	return errno.BrowserDriverError.WithMessage(
		NormalizePasswordMasks(d.redactor.RedactText(err.Error(), extraSecrets...)),
	)
}
