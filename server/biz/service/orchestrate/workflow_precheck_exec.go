package orchestrate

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

	"github.com/LunaY77/ello/server/pkg/proc"
)

const precheckRawBufferCap = DefaultPrecheckMaxOutBytes * 4

var precheckSafeEnvKeys = map[string]struct{}{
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

var precheckSensitiveEnvSubstrings = []string{
	"KEY", "TOKEN", "SECRET", "PASS", "CREDENTIAL", "AUTH", "COOKIE",
	"SESSION", "PRIVATE", "ANTHROPIC", "OPENAI", "GEMINI", "GOOGLE_API",
	"AWS_", "AZURE_", "GITHUB_", "GH_", "SLACK_", "LINEAR_", "STRIPE_",
	"DATABASE_URL", "BEARER",
}

// PrecheckResult summarizes a single precheck command execution.
type PrecheckResult struct {
	ExitCode   int
	Output     string
	DurationMS int64
	TimedOut   bool
	Error      string
}

// Passed reports whether precheck exited with code 0 without timeout or error.
func (r PrecheckResult) Passed() bool {
	return !r.TimedOut && r.Error == "" && r.ExitCode == 0
}

// Skipped reports whether precheck cleanly exited with a non-zero status code.
func (r PrecheckResult) Skipped() bool {
	return !r.TimedOut && r.Error == "" && r.ExitCode != 0
}

// PrecheckRunner executes validated precheck pipelines without a shell.
type PrecheckRunner interface {
	Run(ctx context.Context, cmd, cwd string, timeout time.Duration) PrecheckResult
}

type execPrecheckRunner struct {
	redactor SecretRedactor
}

// Run executes a validated precheck pipeline under a process tree guard,
// sanitized environment allowlist, and strict timeout.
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

	exitCode, out, execErr := runExecPipeline(runCtx, stages, cwd)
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
	}
	out = truncateUTF8Head(out, DefaultPrecheckMaxOutBytes)
	return PrecheckResult{ExitCode: exitCode, Output: out, DurationMS: elapsed}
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

func buildSanitizedPrecheckEnv() []string {
	raw := os.Environ()
	env := make([]string, 0, len(precheckSafeEnvKeys)+2)
	for _, kv := range raw {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			continue
		}
		upperKey := strings.ToUpper(kv[:eq])
		if _, allowed := precheckSafeEnvKeys[upperKey]; !allowed {
			continue
		}
		if isSensitiveEnvKey(upperKey) {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "ELLO_PRECHECK=1", "GIT_TERMINAL_PROMPT=0")
	return env
}

func isSensitiveEnvKey(upperKey string) bool {
	for _, sub := range precheckSensitiveEnvSubstrings {
		if strings.Contains(upperKey, sub) {
			return true
		}
	}
	return false
}

type pipelineStageIO struct {
	cmds       []*exec.Cmd
	parentFDs  []*os.File
	lastOut    *lockedLimitedBuffer
	stderrBufs []*lockedLimitedBuffer
}

func runExecPipeline(ctx context.Context, stages [][]string, cwd string) (int, string, error) {
	guard, guardErr := proc.NewTreeGuard()
	if guardErr != nil {
		guard = nil
	} else {
		defer func() { _ = guard.Close() }()
	}
	pio, err := buildPipelineCmds(ctx, stages, cwd, guard)
	if err != nil {
		return -1, "", err
	}
	started, startErr := startPipelineCmds(pio, guard)
	if startErr != nil {
		terminatePipelineGuard(ctx, guard)
		for _, c := range started {
			_ = c.Wait()
		}
		return -1, "", startErr
	}

	// Ensure a context timeout kills the full process tree promptly across all
	// stages rather than relying solely on individual process signals.
	doneCh := make(chan struct{})
	watchDone := make(chan struct{})
	if guard != nil {
		gopool.CtxGo(ctx, func() {
			defer close(watchDone)
			select {
			case <-ctx.Done():
				terminatePipelineGuard(ctx, guard)
			case <-doneCh:
			}
		})
	} else {
		close(watchDone)
	}
	exitCode, waitErr := waitPipelineCmdsConcurrent(ctx, pio.cmds)
	close(doneCh)
	<-watchDone
	if waitErr != nil {
		return -1, "", waitErr
	}
	return exitCode, combinePipelineOutput(pio.lastOut.String(), joinStageStderr(pio.stderrBufs)), nil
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
		if guard != nil {
			guard.ConfigureCmd(c)
		}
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
		if guard != nil && c.Process != nil {
			_ = guard.Attach(c.Process.Pid)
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
	if guard == nil {
		return
	}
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
