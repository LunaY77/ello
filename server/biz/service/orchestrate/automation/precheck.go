package automation

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/envguard"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/proc"
)

// CLI subscription compliance constants and precheck bounds.
const (
	CLIMinCadenceSeconds        = 900
	DefaultPrecheckTimeoutS     = 15
	DefaultPrecheckMaxOutBytes  = 8192
	MaxUntrustedEventFieldChars = 8192
	precheckKillGrace           = 2 * time.Second
	precheckRawBufferCap        = DefaultPrecheckMaxOutBytes * 4
	precheckTruncatedSuffix     = "\n...[truncated]"
	eventFieldTruncatedSuffix   = "...[truncated]"
)

var (
	cliSubscriptionHarnesses = map[string]struct{}{
		"agy":         {},
		"antigravity": {},
		"claude":      {},
		"codex":       {},
	}

	executableSuffixes = []string{".exe", ".cmd", ".bat", ".com", ".sh", ".ps1"}

	forbiddenPrecheckShells = map[string]struct{}{
		"sh": {}, "bash": {}, "zsh": {}, "dash": {}, "ash": {}, "ksh": {},
		"csh": {}, "tcsh": {}, "fish": {}, "cmd": {}, "powershell": {}, "pwsh": {},
		"env": {}, "eval": {}, "exec": {}, "su": {}, "sudo": {}, "xargs": {},
	}

	scriptInterpreterNames = map[string]struct{}{
		"python": {}, "python2": {}, "python3": {}, "py": {},
		"node": {}, "nodejs": {}, "deno": {}, "bun": {},
		"perl": {}, "ruby": {}, "php": {}, "lua": {},
		"awk": {}, "gawk": {}, "nawk": {},
	}

	inlineExecFlags = map[string]struct{}{
		"-c": {}, "/c": {}, "-e": {}, "--eval": {}, "-r": {}, "-p": {},
		"--command": {}, "-command": {}, "-encodedcommand": {}, "-enc": {},
	}

	precheckSafeEnvKeys = map[string]struct{}{
		"PATH":                   {},
		"PATHEXT":                {},
		"SYSTEMROOT":             {},
		"WINDIR":                 {},
		"COMSPEC":                {},
		"TEMP":                   {},
		"TMP":                    {},
		"TMPDIR":                 {},
		"HOME":                   {},
		"USERPROFILE":            {},
		"HOMEDRIVE":              {},
		"HOMEPATH":               {},
		"LANG":                   {},
		"LC_ALL":                 {},
		"LC_CTYPE":               {},
		"TERM":                   {},
		"TZ":                     {},
		"USER":                   {},
		"USERNAME":               {},
		"LOGNAME":                {},
		"OS":                     {},
		"NUMBER_OF_PROCESSORS":   {},
		"PROCESSOR_ARCHITECTURE": {},
		"PROGRAMFILES":           {},
		"PROGRAMFILES(X86)":      {},
		"COMMONPROGRAMFILES":     {},
		"APPDATA":                {},
		"LOCALAPPDATA":           {},
		"XDG_CONFIG_HOME":        {},
		"XDG_CACHE_HOME":         {},
		"XDG_DATA_HOME":          {},
		"GOPATH":                 {},
		"GOMODCACHE":             {},
		"GOCACHE":                {},
		"GOROOT":                 {},
		"CARGO_HOME":             {},
		"RUSTUP_HOME":            {},
		"NODE_ENV":               {},
		"NO_COLOR":               {},
		"CI":                     {},
		"GIT_CONFIG_NOSYSTEM":    {},
	}
)

func extractFirstCommandToken(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if trimmed[0] == '"' || trimmed[0] == '\'' {
		quote := trimmed[0]
		if end := strings.IndexByte(trimmed[1:], quote); end >= 0 {
			return trimmed[1 : 1+end]
		}
		return strings.Trim(trimmed, `"'`)
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] == ' ' || trimmed[i] == '\t' || trimmed[i] == '\r' || trimmed[i] == '\n' {
			return trimmed[:i]
		}
	}
	return trimmed
}

func normalizeExecutableBasename(token string) string {
	cleaned := strings.TrimSpace(strings.Trim(token, `"'`))
	if cleaned == "" {
		return ""
	}
	if idx := strings.LastIndexAny(cleaned, `/\`); idx >= 0 {
		cleaned = cleaned[idx+1:]
	}
	cleaned = strings.ToLower(cleaned)
	for {
		stripped := false
		for _, suffix := range executableSuffixes {
			if strings.HasSuffix(cleaned, suffix) {
				cleaned = strings.TrimSuffix(cleaned, suffix)
				stripped = true
				break
			}
		}
		if !stripped {
			break
		}
	}
	return cleaned
}

// ParsePrecheckPipeline strictly parses a precheck command into pure-argv
// pipeline stages connected only by '|' via mvdan.cc/sh/v3/syntax, rejecting
// control characters, command substitution, variable expansion, env prefixes,
// shell wrappers, inline script execution flags, and shell operators with
// 422 WORKFLOW_VALIDATION_ERROR.
func ParsePrecheckPipeline(cmd string) ([][]string, error) {
	stages, err := ports.ParsePOSIXPipeline(cmd, true)
	if err != nil {
		return nil, errno.ValidationError.WithMessage("Invalid precheck_cmd: " + err.Error())
	}
	for _, argv := range stages {
		if err := validatePrecheckStage(argv); err != nil {
			return nil, err
		}
	}
	return stages, nil
}

func validatePrecheckStage(argv []string) error {
	exe := argv[0]
	base := normalizeExecutableBasename(exe)
	if _, bad := forbiddenPrecheckShells[base]; bad {
		return errno.ValidationError.WithMessage(
			fmt.Sprintf("Shell wrapper %q is forbidden in precheck_cmd.", exe),
		)
	}
	if _, interp := scriptInterpreterNames[base]; interp {
		for _, arg := range argv[1:] {
			if _, badFlag := inlineExecFlags[strings.ToLower(strings.TrimSpace(arg))]; badFlag {
				return errno.ValidationError.WithMessage(
					fmt.Sprintf("Inline script execution flag %q for %q is forbidden in precheck_cmd.", arg, exe),
				)
			}
		}
	}
	return nil
}

// PrecheckResult summarizes a single precheck command execution.
type PrecheckResult struct {
	ExitCode        int
	Output          string
	Stdout          string
	StdoutSeparated bool
	DurationMS      int64
	TimedOut        bool
	Error           string
}

// Passed reports whether precheck exited with code 0 without timeout or error.
func (r PrecheckResult) Passed() bool {
	return !r.TimedOut && r.Error == "" && r.ExitCode == 0
}

// Skipped reports whether precheck cleanly exited with a non-zero status code.
func (r PrecheckResult) Skipped() bool {
	return !r.TimedOut && r.Error == "" && r.ExitCode != 0
}

// ShouldSkip reports whether the automation run should skip at zero LLM token
// cost based on precheck exit status and stdout emptiness. Non-zero exit codes
// always skip; when skipOnEmptyStdout is true (default), exit code 0 with blank
// stdout also skips in milliseconds without launching an LLM session.
func (r PrecheckResult) ShouldSkip(skipOnEmptyStdout bool) bool {
	if r.TimedOut || r.Error != "" {
		return false
	}
	if r.ExitCode != 0 {
		return true
	}
	if !skipOnEmptyStdout {
		return false
	}
	stdoutText := r.Stdout
	if !r.StdoutSeparated {
		stdoutText = r.Output
	}
	return strings.TrimSpace(stdoutText) == ""
}

// PrecheckRunner executes validated precheck pipelines without a shell.
type PrecheckRunner interface {
	Run(ctx context.Context, cmd, cwd string, timeout time.Duration) PrecheckResult
}

type execPrecheckRunner struct {
	redactor ports.SecretRedactor
}

// NewExecPrecheckRunner constructs the production pure-argv precheck runner.
func NewExecPrecheckRunner(redactor ports.SecretRedactor) PrecheckRunner {
	return &execPrecheckRunner{redactor: redactor}
}

// Run executes a validated precheck pipeline under a mandatory process tree
// guard, sanitized environment allowlist + pkg/envguard scrub, and timeout.
func (r *execPrecheckRunner) Run(ctx context.Context, cmd, cwd string, timeout time.Duration) PrecheckResult {
	start := time.Now()
	stages, err := ParsePrecheckPipeline(cmd)
	if err != nil {
		return PrecheckResult{ExitCode: -1, DurationMS: time.Since(start).Milliseconds(), Error: err.Error()}
	}
	if timeout <= 0 {
		timeout = DefaultPrecheckTimeoutS * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	exitCode, stdoutRaw, out, execErr := runExecPipeline(runCtx, stages, cwd)
	elapsed := time.Since(start).Milliseconds()
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return PrecheckResult{
			ExitCode:   -1,
			DurationMS: elapsed,
			TimedOut:   true,
			Error:      fmt.Sprintf("Precheck command timed out after %ds.", int(timeout.Seconds())),
		}
	}
	if execErr != nil {
		errText := execErr.Error()
		if r.redactor != nil {
			errText = r.redactor.RedactText(errText)
		}
		return PrecheckResult{ExitCode: -1, DurationMS: elapsed, Error: errText}
	}
	if r.redactor != nil {
		out = r.redactor.RedactText(out)
		stdoutRaw = r.redactor.RedactText(stdoutRaw)
	}
	out = truncateUTF8Head(out, DefaultPrecheckMaxOutBytes)
	stdoutRaw = truncateUTF8Head(stdoutRaw, DefaultPrecheckMaxOutBytes)
	return PrecheckResult{
		ExitCode:        exitCode,
		Output:          out,
		Stdout:          stdoutRaw,
		StdoutSeparated: true,
		DurationMS:      elapsed,
	}
}

type lockedLimitedBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (b *lockedLimitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rem := b.limit - b.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			_, _ = b.buf.Write(p)
		} else {
			_, _ = b.buf.Write(p[:rem])
		}
	}
	// Always report full length written so child processes do not fail on write.
	return len(p), nil
}

func (b *lockedLimitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// buildSanitizedPrecheckEnv combines an explicit allowlist of non-secret system
// environment variables with server/pkg/envguard's canonical sensitive-key
// detector so host credentials never enter precheck subprocesses.
func buildSanitizedPrecheckEnv() []string {
	sanitized := envguard.SanitizeEnv(os.Environ())
	env := make([]string, 0, len(precheckSafeEnvKeys)+2)
	for _, kv := range sanitized {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			continue
		}
		upperKey := strings.ToUpper(kv[:eq])
		if _, allowed := precheckSafeEnvKeys[upperKey]; !allowed {
			continue
		}
		if envguard.IsSensitiveKey(upperKey) {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "ELLO_PRECHECK=1", "GIT_TERMINAL_PROMPT=0")
	return env
}

type pipelineStageIO struct {
	cmds       []*exec.Cmd
	parentFDs  []*os.File
	lastOut    *lockedLimitedBuffer
	stderrBufs []*lockedLimitedBuffer
}

// runExecPipeline runs all pipeline stages directly (no shell) under a
// mandatory proc.TreeGuard. Initialization or attachment failure fails closed
// so precheck commands can never run unconfined or leak child processes.
func runExecPipeline(ctx context.Context, stages [][]string, cwd string) (int, string, string, error) {
	guard, guardErr := proc.NewTreeGuard()
	if guardErr != nil {
		return -1, "", "", fmt.Errorf("initialize precheck process tree guard: %w", guardErr)
	}
	defer func() { _ = guard.Close() }()

	pio, err := buildPipelineCmds(ctx, stages, cwd, guard)
	if err != nil {
		return -1, "", "", err
	}
	started, startErr := startPipelineCmds(pio, guard)
	if startErr != nil {
		terminatePipelineGuard(ctx, guard)
		for _, c := range started {
			if c.Process != nil {
				_ = c.Process.Kill()
			}
			_ = c.Wait()
		}
		return -1, "", "", startErr
	}

	// Ensure a context timeout kills the full process tree promptly across all
	// stages rather than relying solely on individual process signals.
	doneCh := make(chan struct{})
	watchDone := make(chan struct{})
	gopool.CtxGo(ctx, func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			terminatePipelineGuard(ctx, guard)
		case <-doneCh:
		}
	})
	exitCode, waitErr := waitPipelineCmdsConcurrent(ctx, pio.cmds)
	close(doneCh)
	<-watchDone
	if waitErr != nil {
		return -1, "", "", waitErr
	}
	stdoutStr := pio.lastOut.String()
	return exitCode, stdoutStr, combinePipelineOutput(stdoutStr, joinStageStderr(pio.stderrBufs)), nil
}

func buildPipelineCmds(
	ctx context.Context,
	stages [][]string,
	cwd string,
	guard proc.TreeGuard,
) (*pipelineStageIO, error) {
	env := buildSanitizedPrecheckEnv()
	pio := &pipelineStageIO{
		cmds:       make([]*exec.Cmd, len(stages)),
		lastOut:    &lockedLimitedBuffer{limit: precheckRawBufferCap},
		stderrBufs: make([]*lockedLimitedBuffer, len(stages)),
	}
	for i, argv := range stages {
		c := exec.CommandContext(ctx, argv[0], argv[1:]...)
		c.Dir = cwd
		c.Env = env
		c.WaitDelay = precheckKillGrace
		errBuf := &lockedLimitedBuffer{limit: precheckRawBufferCap}
		c.Stderr = errBuf
		pio.stderrBufs[i] = errBuf
		guard.ConfigureCmd(c)
		if i > 0 {
			r, w, pipeErr := os.Pipe()
			if pipeErr != nil {
				closeOSFiles(pio.parentFDs)
				return nil, pipeErr
			}
			pio.cmds[i-1].Stdout = w
			c.Stdin = r
			pio.parentFDs = append(pio.parentFDs, r, w)
		}
		if i == len(stages)-1 {
			c.Stdout = pio.lastOut
		}
		pio.cmds[i] = c
	}
	return pio, nil
}

func startPipelineCmds(pio *pipelineStageIO, guard proc.TreeGuard) ([]*exec.Cmd, error) {
	started := make([]*exec.Cmd, 0, len(pio.cmds))
	var startErr error
	for _, c := range pio.cmds {
		if err := c.Start(); err != nil {
			startErr = err
			break
		}
		started = append(started, c)
		if c.Process != nil {
			if attachErr := guard.Attach(c.Process.Pid); attachErr != nil {
				startErr = fmt.Errorf("attach process tree guard to pid %d: %w", c.Process.Pid, attachErr)
				break
			}
		}
	}
	// Close parent references to all inter-stage OS pipe ends immediately after
	// launching children so an early downstream exit delivers immediate EPIPE /
	// SIGPIPE to upstream stages instead of deadlocking.
	closeOSFiles(pio.parentFDs)
	return started, startErr
}

func waitPipelineCmdsConcurrent(ctx context.Context, cmds []*exec.Cmd) (int, error) {
	waitErrs := make([]error, len(cmds))
	var wg sync.WaitGroup
	wg.Add(len(cmds))
	for i, c := range cmds {
		idx := i
		cmd := c
		gopool.CtxGo(ctx, func() {
			defer wg.Done()
			waitErrs[idx] = cmd.Wait()
		})
	}
	wg.Wait()

	lastErr := waitErrs[len(cmds)-1]
	if lastErr == nil {
		return 0, nil
	}
	var ee *exec.ExitError
	if errors.As(lastErr, &ee) {
		return ee.ExitCode(), nil
	}
	return -1, lastErr
}

func terminatePipelineGuard(ctx context.Context, guard proc.TreeGuard) {
	termCtx, termCancel := context.WithTimeout(context.WithoutCancel(ctx), precheckKillGrace)
	_, _ = guard.Terminate(termCtx, precheckKillGrace)
	termCancel()
}

func joinStageStderr(bufs []*lockedLimitedBuffer) string {
	parts := make([]string, 0, len(bufs))
	for _, b := range bufs {
		if s := strings.TrimSpace(b.String()); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n")
}

func combinePipelineOutput(stdoutRaw, stderrRaw string) string {
	stdoutText := strings.TrimSpace(stdoutRaw)
	stderrText := strings.TrimSpace(stderrRaw)
	if stdoutText != "" && stderrText != "" {
		return stdoutText + "\n[stderr]\n" + stderrText
	}
	if stdoutText != "" {
		return stdoutText
	}
	return stderrText
}

func closeOSFiles(files []*os.File) {
	for _, f := range files {
		if f != nil {
			_ = f.Close()
		}
	}
}

func truncateUTF8Head(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	budget := max(0, maxBytes-len(precheckTruncatedSuffix))
	for budget > 0 && !utf8.RuneStart(text[budget]) {
		budget--
	}
	return text[:budget] + precheckTruncatedSuffix
}
