package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LunaY77/ello/server/biz/service/automation/ports"
	"github.com/LunaY77/ello/server/pkg/envguard"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/proc"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

const (
	defaultDriverBinary     = "agent-browser"
	defaultDriverTimeout    = 30 * time.Second
	defaultHeadlessMaxProfs = 16
	defaultHeadlessIdleTTL  = 10 * time.Minute
	defaultProcessStopGrace = 2 * time.Second
)

// allowedDriverEnvKeys restricts headless driver child processes to minimal OS
// runtime variables. Entries are additionally scrubbed through server/pkg/envguard
// so credentials, API keys, tokens, and ELLO_* variables never leak into children.
var allowedDriverEnvKeys = map[string]struct{}{
	"PATH": {}, "HOME": {}, "TMP": {}, "TMPDIR": {}, "TEMP": {},
	"LANG": {}, "LC_ALL": {}, "LC_CTYPE": {}, "TZ": {}, "TERM": {}, "NO_COLOR": {},
	"SSL_CERT_FILE": {}, "SSL_CERT_DIR": {}, "NODE_EXTRA_CA_CERTS": {},
	"SYSTEMROOT": {}, "WINDIR": {}, "COMSPEC": {}, "PATHEXT": {},
	"USERPROFILE": {}, "HOMEDRIVE": {}, "HOMEPATH": {},
	"LOCALAPPDATA": {}, "APPDATA": {}, "PROGRAMDATA": {},
	"PROGRAMFILES": {}, "PROGRAMFILES(X86)": {}, "COMMONPROGRAMFILES": {},
	"NUMBER_OF_PROCESSORS": {}, "OS": {}, "PROCESSOR_ARCHITECTURE": {},
	"USER": {}, "LOGNAME": {}, "SHELL": {},
	"DISPLAY": {}, "WAYLAND_DISPLAY": {}, "DBUS_SESSION_BUS_ADDRESS": {},
	"XAUTHORITY": {}, "XDG_RUNTIME_DIR": {}, "XDG_CONFIG_HOME": {},
	"XDG_CACHE_HOME": {}, "XDG_DATA_HOME": {}, "XDG_STATE_HOME": {},
}

var (
	allowedScrollDirections = map[string]struct{}{"up": {}, "down": {}, "left": {}, "right": {}}
	allowedDialogActions    = map[string]struct{}{"accept": {}, "dismiss": {}}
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
	Downloads     []DownloadEffect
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
	Downloads     []DownloadEffect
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
	cmd.WaitDelay = defaultProcessStopGrace
	cmd.Cancel = func() error {
		termCtx, termCancel := context.WithTimeout(context.WithoutCancel(ctx), defaultProcessStopGrace)
		defer termCancel()
		sig, termErr := guard.Terminate(termCtx, defaultProcessStopGrace)
		if sig == proc.StopSignalNone && cmd.Process != nil {
			return cmd.Process.Kill()
		}
		return termErr
	}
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

// buildCleanDriverEnv scrubs sensitive keys via server/pkg/envguard and
// restricts the surviving environment to minimal OS runtime variables so
// parent credentials and ELLO_* secrets never leak into driver subprocesses.
func buildCleanDriverEnv(parentEnv []string) []string {
	sanitized := envguard.SanitizeEnv(parentEnv)
	clean := make([]string, 0, len(allowedDriverEnvKeys))
	for _, entry := range sanitized {
		eq := strings.IndexByte(entry, '=')
		if eq <= 0 {
			continue
		}
		key := strings.ToUpper(entry[:eq])
		if strings.HasPrefix(key, "ELLO_") || envguard.IsSensitiveKey(key) {
			continue
		}
		if _, ok := allowedDriverEnvKeys[key]; !ok {
			continue
		}
		clean = append(clean, entry)
	}
	return clean
}

// HeadlessDriver wraps the local agent-browser CLI over CDP or isolated
// headless profiles (with an automatic built-in headless Chromium CDP fallback
// when the default external CLI binary is not installed) while scrubbing all
// outputs through SecretRedactor.
type HeadlessDriver struct {
	binary         string
	runner         CommandRunner
	cdp            *cdpHeadlessManager
	redactor       *eventbus.SecretRedactor
	defaultTimeout time.Duration
}

// NewHeadlessDriver constructs a HeadlessDriver backed by runner.
func NewHeadlessDriver(binary string, runner CommandRunner, redactor *eventbus.SecretRedactor) *HeadlessDriver {
	if strings.TrimSpace(binary) == "" {
		binary = defaultDriverBinary
	}
	var cdpMgr *cdpHeadlessManager
	if runner == nil {
		runner = NewProcCommandRunner()
		if binary == defaultDriverBinary {
			cdpMgr = newCDPHeadlessManager(redactor)
		}
	}
	if redactor == nil {
		redactor = eventbus.NewSecretRedactor()
	}
	if cdpMgr != nil {
		cdpMgr.redactor = redactor
	}
	return &HeadlessDriver{
		binary:         binary,
		runner:         runner,
		cdp:            cdpMgr,
		redactor:       redactor,
		defaultTimeout: defaultDriverTimeout,
	}
}

func (d *HeadlessDriver) shouldUseNativeCDP(cdpWSURL, profileDir string) bool {
	if d.cdp == nil || cdpWSURL != "" || strings.TrimSpace(profileDir) == "" {
		return false
	}
	if strings.TrimSpace(os.Getenv("ELLO_BROWSER_CDP_FALLBACK")) == "0" {
		return false
	}
	_, err := exec.LookPath(d.binary)
	return err != nil
}

func (d *HeadlessDriver) needsInitialCDPNav(profileDir string) bool {
	if d == nil || !d.shouldUseNativeCDP("", profileDir) {
		return false
	}
	return !d.cdp.hasNonBlankSession(profileDir)
}

// ReleaseProfileDir closes any persistent native headless Chromium process
// attached to profileDir.
func (d *HeadlessDriver) ReleaseProfileDir(profileDir string) {
	if d != nil && d.cdp != nil && strings.TrimSpace(profileDir) != "" {
		d.cdp.releaseProfileDir(profileDir)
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

// headlessInitialNav carries optional initial tab URL synchronization for
// native headless CDP sessions so tabs opened with CreateTab(url) navigate
// before executing their first non-goto action or snapshot.
type headlessInitialNav struct {
	url   string
	force bool
}

// ExecuteAction runs one browser action and scrubs any resolvedSecret from all
// outputs and error strings. Resolved secrets are sent strictly via stdin.
// Non-JSON or malformed JSON driver output fails closed with BrowserDriverError.
func (d *HeadlessDriver) ExecuteAction(
	ctx context.Context,
	req ActionRequest,
	cdpWSURL, profileDir string,
	headless bool,
	resolvedSecret string,
	hasSecret bool,
) (DriverOutput, error) {
	return d.executeActionWithInitialNav(ctx, req, cdpWSURL, profileDir, headless, resolvedSecret, hasSecret, headlessInitialNav{})
}

func (d *HeadlessDriver) executeActionWithInitialNav(
	ctx context.Context,
	req ActionRequest,
	cdpWSURL, profileDir string,
	headless bool,
	resolvedSecret string,
	hasSecret bool,
	initNav headlessInitialNav,
) (DriverOutput, error) {
	if err := validateDriverBaseArgs(cdpWSURL, profileDir); err != nil {
		return DriverOutput{}, err
	}
	if req.ExpectURL != nil && *req.ExpectURL != "" {
		if err := validateDriverURLArg("expect_url", *req.ExpectURL, true); err != nil {
			return DriverOutput{}, err
		}
	}
	if err := validateDriverActionRequest(req, hasSecret); err != nil {
		return DriverOutput{}, err
	}
	if d.shouldUseNativeCDP(cdpWSURL, profileDir) {
		out, err := d.cdp.executeActionWithInitialNav(ctx, profileDir, req, resolvedSecret, hasSecret, initNav)
		if err != nil {
			return DriverOutput{}, d.redactErr(err, resolvedSecret, hasSecret)
		}
		return out, nil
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
	var extra []string
	if hasSecret && resolvedSecret != "" {
		extra = []string{resolvedSecret}
	}
	return parseDriverPayload(d.redactor, res, extra)
}

// ExecuteSnapshot runs a compact accessibility snapshot command.
func (d *HeadlessDriver) ExecuteSnapshot(
	ctx context.Context,
	cdpWSURL, profileDir string,
	headless, delta, interactiveOnly, compact bool,
	selector *string,
) (DriverOutput, error) {
	return d.executeSnapshotWithInitialNav(ctx, cdpWSURL, profileDir, headless, delta, interactiveOnly, compact, selector, headlessInitialNav{})
}

func (d *HeadlessDriver) executeSnapshotWithInitialNav(
	ctx context.Context,
	cdpWSURL, profileDir string,
	headless, delta, interactiveOnly, compact bool,
	selector *string,
	initNav headlessInitialNav,
) (DriverOutput, error) {
	req := ActionRequest{
		Action:          ActionSnapshot,
		Selector:        selector,
		Delta:           &delta,
		InteractiveOnly: &interactiveOnly,
		Compact:         &compact,
		TimeoutMS:       int(d.defaultTimeout / time.Millisecond),
	}
	return d.executeActionWithInitialNav(ctx, req, cdpWSURL, profileDir, headless, "", false, initNav)
}

// ExecuteBatch dispatches a multi-step batch payload over stdin JSON.
// Non-JSON output, empty results arrays, or corrupted step entries fail closed.
func (d *HeadlessDriver) ExecuteBatch(
	ctx context.Context,
	steps []ActionRequest,
	bail bool,
	expectURL *string,
	cdpWSURL, profileDir string,
	headless bool,
	resolvedSecrets map[int]string,
) ([]DriverBatchStepOutput, error) {
	return d.executeBatchWithInitialNav(ctx, steps, bail, expectURL, cdpWSURL, profileDir, headless, resolvedSecrets, headlessInitialNav{})
}

func (d *HeadlessDriver) executeBatchWithInitialNav(
	ctx context.Context,
	steps []ActionRequest,
	bail bool,
	expectURL *string,
	cdpWSURL, profileDir string,
	headless bool,
	resolvedSecrets map[int]string,
	initNav headlessInitialNav,
) ([]DriverBatchStepOutput, error) {
	if err := validateDriverBaseArgs(cdpWSURL, profileDir); err != nil {
		return nil, err
	}
	if expectURL != nil && *expectURL != "" {
		if err := validateDriverURLArg("expect_url", *expectURL, true); err != nil {
			return nil, err
		}
	}
	if d.shouldUseNativeCDP(cdpWSURL, profileDir) {
		for i, step := range steps {
			_, hasSec := resolvedSecrets[i]
			if i == 0 && expectURL != nil && *expectURL != "" && step.ExpectURL == nil {
				step.ExpectURL = expectURL
			}
			if err := validateDriverActionRequest(step, hasSec); err != nil {
				return nil, err
			}
		}
		out := make([]DriverBatchStepOutput, 0, len(steps))
		for i, step := range steps {
			sec, hasSec := resolvedSecrets[i]
			if i == 0 && expectURL != nil && *expectURL != "" && step.ExpectURL == nil {
				step.ExpectURL = expectURL
			}
			stepInitNav := headlessInitialNav{}
			if i == 0 {
				stepInitNav = initNav
			}
			stepOut, err := d.cdp.executeActionWithInitialNav(ctx, profileDir, step, sec, hasSec, stepInitNav)
			if err != nil {
				return nil, d.redactErr(err, sec, hasSec)
			}
			out = append(out, driverOutputToBatchStep(i, stepOut))
			if !stepOut.OK && bail {
				break
			}
		}
		return out, nil
	}
	argv := append(d.BuildBaseArgv(cdpWSURL, profileDir, true, headless), "batch")
	if bail {
		argv = append(argv, "--bail")
	}
	if expectURL != nil && *expectURL != "" {
		argv = append(argv, "--expect-url", strings.TrimSpace(*expectURL))
	}

	wireSteps := make([][]string, 0, len(steps))
	extraSecrets := make([]string, 0, len(resolvedSecrets))
	var totalTimeout time.Duration
	for i, step := range steps {
		totalTimeout += time.Duration(step.EffectiveTimeoutMS()) * time.Millisecond
		sec, hasSec := resolvedSecrets[i]
		if hasSec && sec != "" {
			extraSecrets = append(extraSecrets, sec)
		}
		sub, err := buildSingleBatchWireStep(step, sec, hasSec)
		if err != nil {
			return nil, err
		}
		wireSteps = append(wireSteps, sub)
	}
	stdinPayload, err := json.Marshal(wireSteps)
	if err != nil {
		return nil, fmt.Errorf("encode batch steps: %w", err)
	}
	if totalTimeout < d.defaultTimeout {
		totalTimeout = d.defaultTimeout
	}
	if totalTimeout > 180*time.Second {
		totalTimeout = 180 * time.Second
	}
	res, err := d.runner.Run(ctx, argv, stdinPayload, totalTimeout)
	if err != nil {
		return nil, d.redactErrMulti(err, extraSecrets)
	}
	return parseBatchResult(d.redactor, res, len(steps), extraSecrets)
}

// Close terminates any active driver subprocesses and native headless sessions.
func (d *HeadlessDriver) Close(ctx context.Context) error {
	var firstErr error
	if d.cdp != nil {
		if err := d.cdp.closeAll(ctx); err != nil {
			firstErr = err
		}
	}
	if err := d.runner.Close(ctx); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

func (d *HeadlessDriver) redactErr(err error, secret string, hasSecret bool) error {
	if !hasSecret || secret == "" {
		return d.redactErrMulti(err, nil)
	}
	return d.redactErrMulti(err, []string{secret})
}

func (d *HeadlessDriver) redactErrMulti(err error, extraSecrets []string) error {
	if appErr, ok := errno.AsError(err); ok {
		return appErr.WithMessage(ports.SanitizeText(d.redactor, appErr.Detail(), extraSecrets))
	}
	return errno.BrowserDriverError.WithMessage(ports.SanitizeText(d.redactor, err.Error(), extraSecrets)).
		WithDiagnosis(errno.CategoryUpstream, errno.StageToolCall, "browser_driver_error")
}

func buildSingleBatchWireStep(step ActionRequest, sec string, hasSec bool) ([]string, error) {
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

// Driver CLI argument validation and flag-injection defenses.

func validateDriverBaseArgs(cdpWSURL, profileDir string) error {
	if cdpWSURL != "" {
		if err := validateDriverArg("cdp_ws_url", cdpWSURL); err != nil {
			return err
		}
		parsed, err := url.Parse(cdpWSURL)
		if err != nil || (parsed.Scheme != "ws" && parsed.Scheme != "wss" && parsed.Scheme != "http" && parsed.Scheme != "https") {
			return errno.ValidationError.WithMessage("Invalid CDP endpoint URL.")
		}
	}
	if profileDir != "" {
		if err := validateDriverArg("profile_dir", profileDir); err != nil {
			return err
		}
	}
	return nil
}

// validateDriverArg rejects control characters and leading '-' / '--' CLI flag
// injection payloads on arguments passed to the headless browser CLI.
func validateDriverArg(field, raw string) error {
	if raw == "" {
		return nil
	}
	if hasControlChar(raw) {
		return errno.ValidationError.WithMessage(
			fmt.Sprintf("Driver argument %q must not contain control characters.", field),
		)
	}
	if strings.HasPrefix(strings.TrimSpace(raw), "-") {
		return errno.ValidationError.WithMessage(
			fmt.Sprintf("Driver argument %q must not start with '-' (CLI flag injection blocked).", field),
		)
	}
	return nil
}

func validateDriverDirection(raw string) (string, error) {
	dir := strings.ToLower(strings.TrimSpace(raw))
	if dir == "" {
		return "down", nil
	}
	if _, ok := allowedScrollDirections[dir]; !ok {
		return "", errno.ValidationError.WithMessage(
			fmt.Sprintf("Unsupported scroll direction %q; expected one of up, down, left, right.", raw),
		)
	}
	return dir, nil
}

func validateDriverDialogAction(raw string) (string, error) {
	act := strings.ToLower(strings.TrimSpace(raw))
	if act == "" {
		return "accept", nil
	}
	if _, ok := allowedDialogActions[act]; !ok {
		return "", errno.ValidationError.WithMessage(
			fmt.Sprintf("Unsupported dialog action %q; expected accept or dismiss.", raw),
		)
	}
	return act, nil
}

func validateDriverURLArg(field, raw string, allowAboutBlank bool) error {
	trimmed := strings.TrimSpace(raw)
	if err := validateDriverArg(field, trimmed); err != nil {
		return err
	}
	if strings.EqualFold(trimmed, "about:blank") {
		if allowAboutBlank {
			return nil
		}
		return errno.ValidationError.WithMessage(fmt.Sprintf("%q must not be about:blank.", field))
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" {
		return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid URL in %q.", field))
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
		if strings.TrimSpace(parsed.Host) == "" {
			return errno.ValidationError.WithMessage(fmt.Sprintf("URL in %q must include a host.", field))
		}
		return nil
	case "file":
		return nil
	default:
		return errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported URL scheme %q in %q.", parsed.Scheme, field))
	}
}

func appendBeforeTerminator(subcmd []string, flags ...string) []string {
	if len(flags) == 0 {
		return subcmd
	}
	for i, arg := range subcmd {
		if arg == "--" {
			out := make([]string, 0, len(subcmd)+len(flags))
			out = append(out, subcmd[:i]...)
			out = append(out, flags...)
			out = append(out, subcmd[i:]...)
			return out
		}
	}
	return append(subcmd, flags...)
}

// validateDriverActionRequest enforces uniform fail-closed URL, selector,
// direction, dialog, and CLI-flag-injection checks across BOTH the native CDP
// backend and the external CLI driver.
func validateDriverActionRequest(req ActionRequest, hasSecret bool) error {
	target := targetSelector(req)
	if err := validateDriverArg("selector", target); err != nil {
		return err
	}
	if req.ExpectURL != nil && *req.ExpectURL != "" {
		if err := validateDriverURLArg("expect_url", *req.ExpectURL, true); err != nil {
			return err
		}
	}
	switch req.Action {
	case ActionGoto:
		if req.URL == nil || strings.TrimSpace(*req.URL) == "" {
			return errno.ValidationError.WithMessage("'goto' action requires non-empty 'url'.")
		}
		return validateDriverURLArg("url", *req.URL, false)
	case ActionFill, ActionType:
		if !hasSecret {
			return validateDriverArg("value", ports.DerefStr(req.Value))
		}
	case ActionSelect, ActionUpload:
		return validateDriverArg("value", ports.DerefStr(req.Value))
	case ActionPress:
		key := ports.FirstNonEmpty(ports.DerefStr(req.Key), ports.DerefStr(req.Value), "Enter")
		return validateDriverArg("key", key)
	case ActionScroll:
		_, _, err := resolveScrollArgs(req)
		return err
	case ActionDialog:
		if req.ExtraArgs != nil && hasControlChar(req.ExtraArgs.PromptText) {
			return errno.ValidationError.WithMessage("Driver argument \"prompt_text\" must not contain control characters.")
		}
		_, err := validateDriverDialogAction(ports.DerefStr(req.Value))
		return err
	case ActionEval:
		return validateDriverArg("value", ports.DerefStr(req.Value))
	}
	return nil
}

func buildActionSubcommand(req ActionRequest, resolvedSecret string, hasSecret bool) ([]string, []byte, error) {
	target := targetSelector(req)
	if err := validateDriverArg("selector", target); err != nil {
		return nil, nil, err
	}
	switch req.Action {
	case ActionFill, ActionType:
		if hasSecret {
			return []string{string(req.Action), "--value-stdin", "--", target}, []byte(resolvedSecret), nil
		}
		val := ports.DerefStr(req.Value)
		if err := validateDriverArg("value", val); err != nil {
			return nil, nil, err
		}
		return []string{string(req.Action), "--", target, val}, nil, nil
	case ActionSnapshot:
		cmd := []string{"snapshot"}
		if req.EffectiveInteractiveOnly() {
			cmd = append(cmd, "-i")
		}
		if req.EffectiveCompact() {
			cmd = append(cmd, "-c")
		}
		if req.EffectiveDelta() {
			cmd = append(cmd, "--delta")
		}
		if target != "" {
			cmd = append(cmd, "--selector", target)
		}
		return cmd, nil, nil
	case ActionGoto:
		if req.URL == nil || strings.TrimSpace(*req.URL) == "" {
			return nil, nil, errno.ValidationError.WithMessage("'goto' action requires non-empty 'url'.")
		}
		if err := validateDriverURLArg("url", *req.URL, false); err != nil {
			return nil, nil, err
		}
		return []string{"open", "--", strings.TrimSpace(*req.URL)}, nil, nil
	case ActionScreenshot:
		cmd := []string{"screenshot"}
		if req.ExtraArgs != nil && req.ExtraArgs.Annotate {
			cmd = append(cmd, "--annotate")
		}
		if target != "" {
			cmd = append(cmd, "--selector", target)
		}
		return cmd, nil, nil
	case ActionClick:
		return []string{"click", "--", target}, nil, nil
	case ActionHover:
		return []string{"hover", "--", target}, nil, nil
	case ActionSelect, ActionUpload:
		val := ports.DerefStr(req.Value)
		if err := validateDriverArg("value", val); err != nil {
			return nil, nil, err
		}
		return []string{string(req.Action), "--", target, val}, nil, nil
	case ActionPress:
		key := ports.FirstNonEmpty(ports.DerefStr(req.Key), ports.DerefStr(req.Value), "Enter")
		if err := validateDriverArg("key", key); err != nil {
			return nil, nil, err
		}
		return []string{"press", "--", key}, nil, nil
	case ActionScroll:
		dir, amt, err := resolveScrollArgs(req)
		if err != nil {
			return nil, nil, err
		}
		return []string{"scroll", "--", dir, strconv.Itoa(amt)}, nil, nil
	case ActionWait:
		if target != "" {
			return []string{"wait", "--", target}, nil, nil
		}
		ms := 500
		if req.ExtraArgs != nil && req.ExtraArgs.MS > 0 {
			ms = req.ExtraArgs.MS
		}
		return []string{"wait", "--", strconv.Itoa(ms)}, nil, nil
	case ActionDialog:
		act, err := validateDriverDialogAction(ports.DerefStr(req.Value))
		if err != nil {
			return nil, nil, err
		}
		return []string{"dialog", "--", act}, nil, nil
	case ActionEval:
		val := ports.DerefStr(req.Value)
		if err := validateDriverArg("value", val); err != nil {
			return nil, nil, err
		}
		return []string{"eval", "--", val}, nil, nil
	default:
		return []string{"read"}, nil, nil
	}
}

func targetSelector(req ActionRequest) string {
	if req.Ref != nil && strings.TrimSpace(*req.Ref) != "" {
		return strings.TrimSpace(*req.Ref)
	}
	if req.Selector != nil {
		return strings.TrimSpace(*req.Selector)
	}
	return ""
}

// resolveScrollArgs parses scroll direction and pixel amount consistently from
// req.ExtraArgs and optional req.Value (supporting "<direction>", "<pixels>",
// or "<direction> <pixels>").
func resolveScrollArgs(req ActionRequest) (string, int, error) {
	rawDir := ""
	amt := 0
	if req.ExtraArgs != nil {
		rawDir = strings.TrimSpace(req.ExtraArgs.Direction)
		if req.ExtraArgs.Amount > 0 {
			amt = req.ExtraArgs.Amount
		}
	}
	if val := strings.TrimSpace(ports.DerefStr(req.Value)); val != "" {
		if hasControlChar(val) {
			return "", 0, errno.ValidationError.WithMessage("Driver argument \"value\" must not contain control characters.")
		}
		fields := strings.Fields(val)
		switch len(fields) {
		case 1:
			if n, err := strconv.Atoi(fields[0]); err == nil {
				if n < 0 {
					if rawDir == "" {
						rawDir = "up"
					}
					n = -n
				}
				if amt == 0 && n > 0 {
					amt = n
				}
			} else if rawDir == "" {
				rawDir = fields[0]
			}
		case 2:
			if rawDir == "" {
				rawDir = fields[0]
			}
			if n, err := strconv.Atoi(fields[1]); err == nil && n > 0 && amt == 0 {
				amt = n
			} else if err != nil || n <= 0 {
				return "", 0, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid scroll amount %q; expected positive integer pixels.", fields[1]))
			}
		default:
			return "", 0, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid scroll value %q; expected direction, pixels, or '<direction> <pixels>'.", val))
		}
	}
	dir, err := validateDriverDirection(rawDir)
	if err != nil {
		return "", 0, err
	}
	if amt <= 0 {
		amt = 400
	}
	return dir, amt, nil
}

// Fail-closed JSON wire response parsing for headless CLI and desktop RPC.

type wireDriverOutput struct {
	OK                  *bool                      `json:"ok"`
	Output              string                     `json:"output"`
	Text                string                     `json:"text"`
	Content             string                     `json:"content"`
	URL                 string                     `json:"url"`
	Title               string                     `json:"title"`
	Navigated           bool                       `json:"navigated"`
	Snapshot            *string                    `json:"snapshot"`
	Delta               *string                    `json:"delta"`
	ConsoleErrors       []string                   `json:"console_errors"`
	ConsoleErrAlt       []string                   `json:"consoleErrors"`
	PageErrors          []string                   `json:"page_errors"`
	PageErrorsAlt       []string                   `json:"pageErrors"`
	Dialogs             []string                   `json:"dialogs"`
	Popups              []string                   `json:"popups"`
	Downloads           []json.RawMessage          `json:"downloads"`
	NewTabIDs           []string                   `json:"new_tab_ids"`
	NewTabsAlt          []string                   `json:"newTabs"`
	BlockedPrint        bool                       `json:"blocked_print"`
	BlockedPrtAlt       bool                       `json:"blockedPrint"`
	Signals             map[string]json.RawMessage `json:"signals"`
	ErrorCode           string                     `json:"error_code"`
	Error               string                     `json:"error"`
	ErrorMessage        string                     `json:"error_message"`
	ExceptionDetails    json.RawMessage            `json:"exception_details"`
	ExceptionDetailsAlt json.RawMessage            `json:"exceptionDetails"`
	Exception           json.RawMessage            `json:"exception"`
	Index               *int                       `json:"index"`
	Results             json.RawMessage            `json:"results"`
	PasskeyReq          json.RawMessage            `json:"passkey_request"`
	PasskeyReqAlt       json.RawMessage            `json:"passkeyRequest"`
	FileChooser         json.RawMessage            `json:"file_chooser_opened"`
	FileChooserAlt      json.RawMessage            `json:"fileChooserOpened"`
	PermPrompt          json.RawMessage            `json:"permission_prompt"`
	PermPromptAlt       json.RawMessage            `json:"permissionPrompt"`
	ExtProtocol         json.RawMessage            `json:"external_protocol"`
	ClientCert          json.RawMessage            `json:"client_cert_prompt"`
	ManualTakeover      json.RawMessage            `json:"manual_takeover"`
	PwdManager          json.RawMessage            `json:"password_manager_dialog"`
	HandoffCat          json.RawMessage            `json:"handoff_category"`
}

// parseDriverPayload decodes headless CLI stdout strictly as a JSON object.
// Any non-JSON or malformed output fails closed with BrowserDriverError so a
// broken driver binary can never fabricate OK=true.
func parseDriverPayload(
	redactor *eventbus.SecretRedactor,
	res SubprocessResult,
	extraSecrets []string,
) (DriverOutput, error) {
	trimmed := bytes.TrimSpace([]byte(res.Stdout))
	var parsed wireDriverOutput
	if len(trimmed) == 0 || trimmed[0] != '{' {
		if res.ExitCode != 0 {
			return nonZeroDriverFailure(redactor, res, extraSecrets), nil
		}
		return DriverOutput{}, errno.BrowserDriverError.WithMessage(
			"Browser driver returned non-JSON output.",
		)
	}
	if err := json.Unmarshal(trimmed, &parsed); err != nil {
		if res.ExitCode != 0 {
			return nonZeroDriverFailure(redactor, res, extraSecrets), nil
		}
		return DriverOutput{}, errno.BrowserDriverError.WithMessage(
			fmt.Sprintf("Browser driver returned malformed JSON: %v", err),
		)
	}
	out := wireToDriverOutput(redactor, parsed, extraSecrets)
	if res.ExitCode != 0 {
		out.OK = false
		if out.ErrorCode == nil {
			code := "DRIVER_NONZERO_EXIT"
			out.ErrorCode = &code
		}
		if (out.ErrorMessage == nil || isGenericEvalException(*out.ErrorMessage)) && strings.TrimSpace(res.Stderr) != "" {
			m := ports.SanitizeText(redactor, strings.TrimSpace(res.Stderr), extraSecrets)
			out.ErrorMessage = &m
		}
	}
	return out, nil
}

func nonZeroDriverFailure(redactor *eventbus.SecretRedactor, res SubprocessResult, extraSecrets []string) DriverOutput {
	cleanOut := ports.SanitizeText(redactor, strings.TrimSpace(res.Stdout), extraSecrets)
	cleanErr := ports.SanitizeText(redactor, strings.TrimSpace(res.Stderr), extraSecrets)
	code := "DRIVER_NONZERO_EXIT"
	msg := cleanErr
	if msg == "" {
		msg = fmt.Sprintf("agent-browser exited with code %d", res.ExitCode)
	}
	return DriverOutput{
		OK:            false,
		Output:        cleanOut,
		ConsoleErrors: []string{},
		Dialogs:       []string{},
		Downloads:     []DownloadEffect{},
		NewTabIDs:     []string{},
		ErrorCode:     &code,
		ErrorMessage:  &msg,
	}
}

// parseBatchResult strictly decodes a batch CLI response. Corrupted JSON, an
// explicit empty results array, or any unparseable step entry fails closed with
// BrowserDriverError rather than fabricating a synthetic OK=true step.
func parseBatchResult(
	redactor *eventbus.SecretRedactor,
	res SubprocessResult,
	expectedSteps int,
	extraSecrets []string,
) ([]DriverBatchStepOutput, error) {
	trimmed := bytes.TrimSpace([]byte(res.Stdout))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errno.BrowserDriverError.WithMessage("Browser batch driver returned non-JSON output.")
	}
	var envelope wireDriverOutput
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return nil, errno.BrowserDriverError.WithMessage(fmt.Sprintf("Browser batch driver returned malformed JSON: %v", err))
	}

	rawResults := bytes.TrimSpace(envelope.Results)
	if len(rawResults) > 0 && !bytes.Equal(rawResults, []byte("null")) {
		var items []json.RawMessage
		if err := json.Unmarshal(rawResults, &items); err != nil {
			return nil, errno.BrowserDriverError.WithMessage(fmt.Sprintf("Browser batch driver returned malformed results array: %v", err))
		}
		if len(items) == 0 {
			return nil, errno.BrowserDriverError.WithMessage("Browser batch driver returned zero step results.")
		}
		out := make([]DriverBatchStepOutput, 0, len(items))
		for i, itemRaw := range items {
			var step wireDriverOutput
			if err := json.Unmarshal(itemRaw, &step); err != nil {
				return nil, errno.BrowserDriverError.WithMessage(
					fmt.Sprintf("Browser batch driver returned malformed step[%d] JSON: %v", i, err),
				)
			}
			idx := i
			if step.Index != nil {
				idx = *step.Index
			}
			parsed := wireToDriverOutput(redactor, step, extraSecrets)
			if res.ExitCode != 0 {
				parsed.OK = false
			}
			out = append(out, driverOutputToBatchStep(idx, parsed))
		}
		return out, nil
	}

	if expectedSteps != 1 {
		return nil, errno.BrowserDriverError.WithMessage("Browser batch driver response is missing required 'results' array.")
	}
	single := wireToDriverOutput(redactor, envelope, extraSecrets)
	if res.ExitCode != 0 {
		single.OK = false
	}
	return []DriverBatchStepOutput{driverOutputToBatchStep(0, single)}, nil
}

// parseRPCDriverOutput strictly decodes a desktop host JSON-RPC payload.
// Empty, non-JSON, or malformed responses fail closed with BrowserDriverError.
func parseRPCDriverOutput(redactor *eventbus.SecretRedactor, raw json.RawMessage, extraSecrets []string) (DriverOutput, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return DriverOutput{}, errno.BrowserDriverError.WithMessage("Desktop browser RPC returned non-JSON payload.")
	}
	var parsed wireDriverOutput
	if err := json.Unmarshal(trimmed, &parsed); err != nil {
		return DriverOutput{}, errno.BrowserDriverError.WithMessage(fmt.Sprintf("Desktop browser RPC returned malformed JSON: %v", err))
	}
	return wireToDriverOutput(redactor, parsed, extraSecrets), nil
}

// wireToDriverOutput converts a decoded JSON wire envelope into a redacted
// DriverOutput. Security invariant: OK is fail-closed (false unless explicitly
// true in the JSON payload).
func wireToDriverOutput(
	redactor *eventbus.SecretRedactor,
	w wireDriverOutput,
	extraSecrets []string,
) DriverOutput {
	ok := w.OK != nil && *w.OK
	rawOutput := ports.FirstNonEmpty(w.Output, w.Text, w.Content)
	var snap *string
	if w.Snapshot != nil {
		s := ports.SanitizeText(redactor, *w.Snapshot, extraSecrets)
		snap = &s
	} else if w.Delta != nil {
		s := ports.SanitizeText(redactor, *w.Delta, extraSecrets)
		snap = &s
	}
	var errCode, errMsg *string
	if strings.TrimSpace(w.ErrorCode) != "" {
		c := strings.TrimSpace(w.ErrorCode)
		errCode = &c
	}
	if resolvedErr := extractWireErrorMessage(w); resolvedErr != "" {
		m := ports.SanitizeText(redactor, resolvedErr, extraSecrets)
		errMsg = &m
	}
	consoleErrs := mergeUniqueErrors(w.ConsoleErrors, w.ConsoleErrAlt, w.PageErrors, w.PageErrorsAlt)
	dialogs := w.Dialogs
	if len(dialogs) == 0 {
		dialogs = w.Popups
	}
	newTabs := w.NewTabIDs
	if len(newTabs) == 0 {
		newTabs = w.NewTabsAlt
	}
	if newTabs == nil {
		newTabs = []string{}
	}
	return DriverOutput{
		OK:            ok,
		Output:        ports.SanitizeText(redactor, rawOutput, extraSecrets),
		URL:           ports.SanitizeText(redactor, w.URL, extraSecrets),
		Title:         ports.SanitizeText(redactor, w.Title, extraSecrets),
		Navigated:     w.Navigated,
		Snapshot:      snap,
		ConsoleErrors: ports.SanitizeSlice(redactor, consoleErrs, extraSecrets),
		Dialogs:       ports.SanitizeSlice(redactor, dialogs, extraSecrets),
		Downloads:     parseWireDownloads(redactor, w.Downloads, extraSecrets),
		NewTabIDs:     newTabs,
		BlockedPrint:  w.BlockedPrint || w.BlockedPrtAlt,
		Signals:       extractHandoffSignals(w),
		ErrorCode:     errCode,
		ErrorMessage:  errMsg,
	}
}

func isGenericEvalException(msg string) bool {
	lower := strings.ToLower(strings.TrimSpace(msg))
	return lower == "" || lower == "eval exception" || lower == "uncaught" || lower == "script failed to execute"
}

func extractWireErrorMessage(w wireDriverOutput) string {
	detail := extractStructuredExceptionDetail(w.ExceptionDetails)
	if detail == "" {
		detail = extractStructuredExceptionDetail(w.ExceptionDetailsAlt)
	}
	if detail == "" {
		detail = extractStructuredExceptionDetail(w.Exception)
	}
	rawErr := ports.FirstNonEmpty(w.ErrorMessage, w.Error)
	if detail != "" && (isGenericEvalException(rawErr) || len(detail) > len(rawErr)) {
		return detail
	}
	return ports.FirstNonEmpty(rawErr, detail)
}

func extractStructuredExceptionDetail(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var asStr string
	if json.Unmarshal(trimmed, &asStr) == nil {
		return strings.TrimSpace(asStr)
	}
	var obj struct {
		Text        string `json:"text"`
		Message     string `json:"message"`
		Description string `json:"description"`
		Exception   *struct {
			Description string `json:"description"`
			Value       any    `json:"value"`
			ClassName   string `json:"className"`
		} `json:"exception"`
	}
	if json.Unmarshal(trimmed, &obj) != nil {
		return ""
	}
	if obj.Exception != nil {
		if desc := firstNonEmptyLine(obj.Exception.Description); desc != "" {
			return desc
		}
		if obj.Exception.Value != nil {
			if valStr := strings.TrimSpace(fmt.Sprint(obj.Exception.Value)); valStr != "" && valStr != "<nil>" {
				if obj.Exception.ClassName != "" && !strings.Contains(valStr, obj.Exception.ClassName) {
					return obj.Exception.ClassName + ": " + valStr
				}
				return valStr
			}
		}
	}
	if desc := firstNonEmptyLine(obj.Description); desc != "" {
		return desc
	}
	if msg := strings.TrimSpace(obj.Message); msg != "" {
		return msg
	}
	return strings.TrimSpace(obj.Text)
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func mergeUniqueErrors(groups ...[]string) []string {
	seen := make(map[string]struct{}, 8)
	out := make([]string, 0, 8)
	for _, grp := range groups {
		for _, item := range grp {
			trimmed := strings.TrimSpace(item)
			if trimmed == "" {
				continue
			}
			if _, ok := seen[trimmed]; ok {
				continue
			}
			seen[trimmed] = struct{}{}
			out = append(out, trimmed)
		}
	}
	return out
}

func parseWireDownloads(redactor *eventbus.SecretRedactor, rawItems []json.RawMessage, extraSecrets []string) []DownloadEffect {
	if len(rawItems) == 0 {
		return []DownloadEffect{}
	}
	out := make([]DownloadEffect, 0, len(rawItems))
	for _, raw := range rawItems {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			continue
		}
		var dl DownloadEffect
		if trimmed[0] == '{' && json.Unmarshal(trimmed, &dl) == nil {
			dl.Filename = ports.SanitizeText(redactor, strings.TrimSpace(dl.Filename), extraSecrets)
			dl.URL = ports.SanitizeText(redactor, strings.TrimSpace(dl.URL), extraSecrets)
			dl.MimeType = ports.SanitizeText(redactor, strings.TrimSpace(dl.MimeType), extraSecrets)
			dl.InitiatedByBotID = strings.TrimSpace(dl.InitiatedByBotID)
			dl.InitiatedByBotName = strings.TrimPrefix(strings.TrimSpace(dl.InitiatedByBotName), "@")
			if dl.Filename == "" && dl.URL != "" {
				dl.Filename = inferFilenameFromURL(dl.URL)
			}
			if dl.Filename != "" || dl.URL != "" {
				out = append(out, dl)
			}
			continue
		}
		var plain string
		if json.Unmarshal(trimmed, &plain) == nil {
			cleaned := ports.SanitizeText(redactor, strings.TrimSpace(plain), extraSecrets)
			if cleaned == "" {
				continue
			}
			item := DownloadEffect{Filename: cleaned}
			if strings.Contains(cleaned, "://") {
				item.URL = cleaned
				item.Filename = inferFilenameFromURL(cleaned)
			}
			out = append(out, item)
		}
	}
	return out
}

func inferFilenameFromURL(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return filepath.Base(rawURL)
	}
	base := filepath.Base(strings.TrimRight(parsed.Path, "/"))
	if base == "" || base == "." || base == "/" {
		return "download"
	}
	return base
}

func extractHandoffSignals(w wireDriverOutput) HandoffSignals {
	sig := HandoffSignals{
		ActiveFlags: make(map[string]bool),
	}
	applySignalEntry := func(key string, raw json.RawMessage) {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			return
		}
		var b bool
		if json.Unmarshal(trimmed, &b) == nil {
			if b {
				sig.ActiveFlags[key] = true
			}
			return
		}
		var s string
		if json.Unmarshal(trimmed, &s) == nil && strings.TrimSpace(s) != "" {
			if key == "handoff_category" || key == "permission_prompt" || key == "permissionPrompt" {
				sig.ExplicitValues = append(sig.ExplicitValues, s)
			}
			sig.ActiveFlags[key] = true
		}
	}
	for k, v := range w.Signals {
		applySignalEntry(k, v)
	}
	if w.BlockedPrint {
		sig.ActiveFlags["blocked_print"] = true
	}
	if w.BlockedPrtAlt {
		sig.ActiveFlags["blockedPrint"] = true
	}
	topLevel := []struct {
		key string
		raw json.RawMessage
	}{
		{"passkey_request", w.PasskeyReq},
		{"passkeyRequest", w.PasskeyReqAlt},
		{"file_chooser_opened", w.FileChooser},
		{"fileChooserOpened", w.FileChooserAlt},
		{"permission_prompt", w.PermPrompt},
		{"permissionPrompt", w.PermPromptAlt},
		{"external_protocol", w.ExtProtocol},
		{"client_cert_prompt", w.ClientCert},
		{"manual_takeover", w.ManualTakeover},
		{"password_manager_dialog", w.PwdManager},
		{"handoff_category", w.HandoffCat},
	}
	for _, entry := range topLevel {
		applySignalEntry(entry.key, entry.raw)
	}
	return sig
}

func driverOutputToEffects(out DriverOutput) ActionEffects {
	return normalizedEffects(ActionEffects{
		URL:           out.URL,
		Title:         out.Title,
		Navigated:     out.Navigated,
		NewTabIDs:     out.NewTabIDs,
		ConsoleErrors: out.ConsoleErrors,
		Dialogs:       out.Dialogs,
		Downloads:     out.Downloads,
		BlockedPrint:  out.BlockedPrint,
		DeltaSnapshot: ports.CloneStrPtr(out.Snapshot),
	})
}

func driverOutputToBatchStep(idx int, out DriverOutput) DriverBatchStepOutput {
	return DriverBatchStepOutput{
		Index:         idx,
		OK:            out.OK,
		Output:        out.Output,
		URL:           out.URL,
		Title:         out.Title,
		Navigated:     out.Navigated,
		Snapshot:      out.Snapshot,
		ConsoleErrors: out.ConsoleErrors,
		Dialogs:       out.Dialogs,
		Downloads:     out.Downloads,
		BlockedPrint:  out.BlockedPrint,
		Signals:       out.Signals,
		ErrorCode:     out.ErrorCode,
		ErrorMessage:  out.ErrorMessage,
	}
}

// HeadlessBrowserPoolConfig tunes headless profile concurrency and eviction.
type HeadlessBrowserPoolConfig struct {
	MaxProfiles int
	IdleTTL     time.Duration
}

type profileLease struct {
	profileID        string
	profileDir       string
	mu               sync.Mutex
	lastUsedUnixNano atomic.Int64
}

func (l *profileLease) touch(t time.Time) {
	l.lastUsedUnixNano.Store(t.UnixNano())
}

func (l *profileLease) lastUsedTime() time.Time {
	return time.Unix(0, l.lastUsedUnixNano.Load()).UTC()
}

// HeadlessBrowserPool isolates per-profile disk directories under
// <elloHome>/browser/profiles/<profile_id>, serializes operations per profile,
// and tears down child processes cleanly on Close.
//
// Security Invariant: an empty elloHome is NEVER normalized to "." (CWD);
// callers attempting to execute headless operations without an explicit
// elloHome fail closed with BrowserDriverError.
type HeadlessBrowserPool struct {
	elloHome     string
	profilesRoot string
	driver       *HeadlessDriver
	maxProfiles  int
	idleTTL      time.Duration
	clock        func() time.Time

	mu     sync.Mutex
	leases map[string]*profileLease
	closed bool
}

// NewHeadlessBrowserPool constructs a HeadlessBrowserPool rooted at elloHome.
func NewHeadlessBrowserPool(
	elloHome string,
	driver *HeadlessDriver,
	cfg HeadlessBrowserPoolConfig,
	clock func() time.Time,
) *HeadlessBrowserPool {
	if driver == nil {
		driver = NewHeadlessDriver("", nil, nil)
	}
	if cfg.MaxProfiles < 1 {
		cfg.MaxProfiles = defaultHeadlessMaxProfs
	}
	if cfg.IdleTTL <= 0 {
		cfg.IdleTTL = defaultHeadlessIdleTTL
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	trimmed := strings.TrimSpace(elloHome)
	var cleanHome, profilesRoot string
	if trimmed != "" {
		cleanHome = filepath.Clean(trimmed)
		profilesRoot = filepath.Join(cleanHome, "browser", "profiles")
	}
	return &HeadlessBrowserPool{
		elloHome:     cleanHome,
		profilesRoot: profilesRoot,
		driver:       driver,
		maxProfiles:  cfg.MaxProfiles,
		idleTTL:      cfg.IdleTTL,
		clock:        clock,
		leases:       make(map[string]*profileLease),
	}
}

// ActiveProfileCount returns the number of active cached profile leases.
func (p *HeadlessBrowserPool) ActiveProfileCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.leases)
}

// ProfileDirFor returns the isolated directory path for profileID after strict validation.
func (p *HeadlessBrowserPool) ProfileDirFor(profileID string) (string, error) {
	if p.profilesRoot == "" {
		return "", errno.BrowserDriverError.WithMessage("Headless browser pool requires a non-empty elloHome directory.")
	}
	safeID, err := ValidateProfileID(profileID)
	if err != nil {
		return "", err
	}
	return filepath.Join(p.profilesRoot, safeID), nil
}

// usesNativeCDP reports whether profileID executes on the built-in headless
// Chromium CDP backend (which supports automatic initial tab URL navigation).
func (p *HeadlessBrowserPool) usesNativeCDP(profileID string) bool {
	if p == nil || p.driver == nil {
		return false
	}
	dir, err := p.ProfileDirFor(profileID)
	if err != nil {
		return false
	}
	return p.driver.shouldUseNativeCDP("", dir)
}

// needsInitialCDPNav reports whether profileID's native headless CDP session
// is not yet running or is still positioned at about:blank.
func (p *HeadlessBrowserPool) needsInitialCDPNav(profileID string) bool {
	if p == nil || p.driver == nil {
		return false
	}
	dir, err := p.ProfileDirFor(profileID)
	if err != nil {
		return false
	}
	return p.driver.needsInitialCDPNav(dir)
}

// ExecuteAction runs a single headless action serialized per profileID.
func (p *HeadlessBrowserPool) ExecuteAction(
	ctx context.Context,
	profileID string,
	req ActionRequest,
	resolvedSecret string,
	hasSecret bool,
) (DriverOutput, error) {
	return p.executeActionWithInitialNav(ctx, profileID, req, resolvedSecret, hasSecret, headlessInitialNav{})
}

func (p *HeadlessBrowserPool) executeActionWithInitialNav(
	ctx context.Context,
	profileID string,
	req ActionRequest,
	resolvedSecret string,
	hasSecret bool,
	initNav headlessInitialNav,
) (DriverOutput, error) {
	lease, err := p.acquireLease(profileID)
	if err != nil {
		return DriverOutput{}, err
	}
	lease.mu.Lock()
	defer lease.mu.Unlock()
	lease.touch(p.clock())
	return p.driver.executeActionWithInitialNav(ctx, req, "", lease.profileDir, true, resolvedSecret, hasSecret, initNav)
}

// ExecuteBatch runs a multi-step headless batch serialized per profileID.
func (p *HeadlessBrowserPool) ExecuteBatch(
	ctx context.Context,
	profileID string,
	steps []ActionRequest,
	bail bool,
	expectURL *string,
	resolvedSecrets map[int]string,
) ([]DriverBatchStepOutput, error) {
	return p.executeBatchWithInitialNav(ctx, profileID, steps, bail, expectURL, resolvedSecrets, headlessInitialNav{})
}

func (p *HeadlessBrowserPool) executeBatchWithInitialNav(
	ctx context.Context,
	profileID string,
	steps []ActionRequest,
	bail bool,
	expectURL *string,
	resolvedSecrets map[int]string,
	initNav headlessInitialNav,
) ([]DriverBatchStepOutput, error) {
	lease, err := p.acquireLease(profileID)
	if err != nil {
		return nil, err
	}
	lease.mu.Lock()
	defer lease.mu.Unlock()
	lease.touch(p.clock())
	return p.driver.executeBatchWithInitialNav(ctx, steps, bail, expectURL, "", lease.profileDir, true, resolvedSecrets, initNav)
}

// ExecuteSnapshot runs a headless snapshot serialized per profileID.
func (p *HeadlessBrowserPool) ExecuteSnapshot(
	ctx context.Context,
	profileID string,
	delta, interactiveOnly, compact bool,
	selector *string,
) (DriverOutput, error) {
	return p.executeSnapshotWithInitialNav(ctx, profileID, delta, interactiveOnly, compact, selector, headlessInitialNav{})
}

func (p *HeadlessBrowserPool) executeSnapshotWithInitialNav(
	ctx context.Context,
	profileID string,
	delta, interactiveOnly, compact bool,
	selector *string,
	initNav headlessInitialNav,
) (DriverOutput, error) {
	lease, err := p.acquireLease(profileID)
	if err != nil {
		return DriverOutput{}, err
	}
	lease.mu.Lock()
	defer lease.mu.Unlock()
	lease.touch(p.clock())
	return p.driver.executeSnapshotWithInitialNav(ctx, "", lease.profileDir, true, delta, interactiveOnly, compact, selector, initNav)
}

// ReleaseProfile evicts the in-memory lease for profileID and closes any
// native headless session attached to its profile directory.
func (p *HeadlessBrowserPool) ReleaseProfile(profileID string) error {
	safeID, err := ValidateProfileID(profileID)
	if err != nil {
		return err
	}
	p.mu.Lock()
	lease, had := p.leases[safeID]
	delete(p.leases, safeID)
	p.mu.Unlock()
	if had && lease != nil && p.driver != nil {
		p.driver.ReleaseProfileDir(lease.profileDir)
	}
	return nil
}

// Close releases all leases and terminates underlying driver subprocesses.
func (p *HeadlessBrowserPool) Close(ctx context.Context) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	clear(p.leases)
	p.mu.Unlock()
	return p.driver.Close(ctx)
}

func (p *HeadlessBrowserPool) acquireLease(profileID string) (*profileLease, error) {
	if p.profilesRoot == "" {
		return nil, errno.BrowserDriverError.WithMessage("Headless browser pool requires a non-empty elloHome directory.")
	}
	safeID, err := ValidateProfileID(profileID)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, errno.BrowserDriverError.WithMessage("Headless browser pool is closed.")
	}
	if existing, ok := p.leases[safeID]; ok {
		existing.touch(p.clock())
		p.mu.Unlock()
		if err := p.verifyProfileDirSafe(existing.profileDir, true); err != nil {
			p.mu.Lock()
			if cur, still := p.leases[safeID]; still && cur == existing {
				delete(p.leases, safeID)
			}
			p.mu.Unlock()
			if p.driver != nil {
				p.driver.ReleaseProfileDir(existing.profileDir)
			}
			return nil, err
		}
		return existing, nil
	}
	evictedDirs := p.evictStaleLocked()
	if len(p.leases) >= p.maxProfiles {
		if dir := p.evictOldestLocked(); dir != "" {
			evictedDirs = append(evictedDirs, dir)
		}
	}
	p.mu.Unlock()

	p.releaseProfileDirs(evictedDirs)

	profileDir := filepath.Join(p.profilesRoot, safeID)
	if err := p.verifyProfileDirSafe(profileDir, false); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		return nil, errno.BrowserDriverError.WithMessage(fmt.Sprintf("Create headless profile directory: %v", err))
	}
	if err := p.verifyProfileDirSafe(profileDir, true); err != nil {
		return nil, err
	}

	var lateEvicted []string
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, errno.BrowserDriverError.WithMessage("Headless browser pool is closed.")
	}
	if existing, ok := p.leases[safeID]; ok {
		existing.touch(p.clock())
		p.mu.Unlock()
		return existing, nil
	}
	if len(p.leases) >= p.maxProfiles {
		lateEvicted = append(lateEvicted, p.evictStaleLocked()...)
		if len(p.leases) >= p.maxProfiles {
			if dir := p.evictOldestLocked(); dir != "" {
				lateEvicted = append(lateEvicted, dir)
			}
		}
	}
	lease := &profileLease{
		profileID:  safeID,
		profileDir: profileDir,
	}
	lease.touch(p.clock())
	p.leases[safeID] = lease
	p.mu.Unlock()

	p.releaseProfileDirs(lateEvicted)
	return lease, nil
}

func (p *HeadlessBrowserPool) releaseProfileDirs(dirs []string) {
	if p.driver == nil || len(dirs) == 0 {
		return
	}
	for _, dir := range dirs {
		if strings.TrimSpace(dir) != "" {
			p.driver.ReleaseProfileDir(dir)
		}
	}
}

func (p *HeadlessBrowserPool) evictStaleLocked() []string {
	now := p.clock()
	var evicted []string
	for id, lease := range p.leases {
		if now.Sub(lease.lastUsedTime()) >= p.idleTTL && lease.mu.TryLock() {
			lease.mu.Unlock()
			delete(p.leases, id)
			evicted = append(evicted, lease.profileDir)
		}
	}
	return evicted
}

func (p *HeadlessBrowserPool) evictOldestLocked() string {
	var oldestID string
	var oldestDir string
	var oldestTime time.Time
	for id, lease := range p.leases {
		if !lease.mu.TryLock() {
			continue
		}
		lease.mu.Unlock()
		usedAt := lease.lastUsedTime()
		if oldestID == "" || usedAt.Before(oldestTime) {
			oldestID = id
			oldestDir = lease.profileDir
			oldestTime = usedAt
		}
	}
	if oldestID != "" {
		delete(p.leases, oldestID)
	}
	return oldestDir
}

// verifyProfileDirSafe walks from profileDir up through profilesRoot to elloHome
// using safefs.IsSymlinkOrReparsePoint (never EvalSymlinks) to reject any
// symlink or NTFS junction before passing --profile to the driver.
func (p *HeadlessBrowserPool) verifyProfileDirSafe(profileDir string, mustExist bool) error {
	cleanTarget := filepath.Clean(profileDir)
	cleanStop := filepath.Clean(p.elloHome)
	cur := cleanTarget
	for cur != "" && cur != "." {
		isLink, err := safefs.IsSymlinkOrReparsePoint(cur)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return errno.WorkspacePathForbidden.WithMessage(fmt.Sprintf("Inspect headless profile path failed: %v", err))
		}
		if isLink {
			return errno.WorkspaceInvalidPath.WithMessage(
				"Symbolic links and NTFS junctions are forbidden in headless browser profile paths.",
			)
		}
		if samePathEqual(cur, cleanStop) {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	fi, err := os.Lstat(cleanTarget)
	if err != nil {
		if !mustExist && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return errno.WorkspacePathForbidden.WithMessage(fmt.Sprintf("Inspect headless profile directory failed: %v", err))
	}
	if !fi.IsDir() {
		return errno.WorkspacePathForbidden.WithMessage("Headless browser profile path must be a real directory.")
	}
	return nil
}
