package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/proc"
)

const (
	// DefaultGitTimeout is the default deadline for local git commands.
	DefaultGitTimeout = 30 * time.Second
	// DefaultPushTimeout is the default deadline for network git push commands.
	DefaultPushTimeout = 60 * time.Second
	// DefaultShortGitTimeout is the deadline for fast metadata probes.
	DefaultShortGitTimeout = 10 * time.Second
	// EmptyTreeSHA is Git's well-known SHA-1 for an empty tree object.
	EmptyTreeSHA = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
)

var (
	sensitiveEnvPrefixes = []string{
		"ELLO_API_TOKEN",
		"ELLO_SERVER_TOKEN",
		"ELLO_SECRET_",
		"OPENAI_API_KEY",
		"ANTHROPIC_API_KEY",
	}
	sensitiveEnvSuffixes = []string{
		"_APP_SECRET",
		"_ENCRYPT_KEY",
		"_VERIFICATION_TOKEN",
		"_TENANT_ACCESS_TOKEN",
	}
)

// CommandResult captures stdout, stderr, and exit status from an external subprocess.
type CommandResult struct {
	ReturnCode int
	Stdout     []byte
	Stderr     []byte
}

// StdoutText returns Stdout as a UTF-8 string.
func (r CommandResult) StdoutText() string {
	return string(r.Stdout)
}

// StderrText returns Stderr as a UTF-8 string.
func (r CommandResult) StderrText() string {
	return string(r.Stderr)
}

// SubprocessRunner executes a command argument vector (zero shell interpolation)
// with optional working directory, extra environment variables, stdin payload,
// and timeout.
type SubprocessRunner func(
	ctx context.Context,
	argv []string,
	cwd string,
	envExtra map[string]string,
	stdinData []byte,
	timeout time.Duration,
) (CommandResult, error)

// BuildSafeSubprocessEnv builds a filtered environment slice that strips
// sensitive Ello/provider credentials and disables interactive Git/GH prompts.
func BuildSafeSubprocessEnv(envExtra map[string]string) []string {
	rawEnv := os.Environ()
	filtered := make([]string, 0, len(rawEnv)+len(envExtra)+6)
	overrides := map[string]string{
		"GIT_TERMINAL_PROMPT": "0",
		"GIT_ASKPASS":         "",
		"GCM_INTERACTIVE":     "never",
		"GH_PROMPT_DISABLED":  "1",
		"LC_MESSAGES":         "C",
	}
	for k, v := range envExtra {
		overrides[k] = v
	}

	for _, kv := range rawEnv {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			continue
		}
		key := kv[:eq]
		upper := strings.ToUpper(key)
		if isSensitiveEnvKey(upper) {
			continue
		}
		if _, overridden := overrides[key]; overridden {
			continue
		}
		if _, overriddenUpper := overrides[upper]; overriddenUpper {
			continue
		}
		filtered = append(filtered, kv)
	}
	for k, v := range overrides {
		filtered = append(filtered, k+"="+v)
	}
	return filtered
}

func isSensitiveEnvKey(upper string) bool {
	for _, prefix := range sensitiveEnvPrefixes {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	for _, suffix := range sensitiveEnvSuffixes {
		if strings.HasSuffix(upper, suffix) {
			return true
		}
	}
	return false
}

// DefaultSubprocessRunner executes argv directly via exec.CommandContext (never
// a shell) and binds the child to a cross-platform proc.TreeGuard so timeouts
// and cancellations atomically reap the entire process tree.
func DefaultSubprocessRunner(
	ctx context.Context,
	argv []string,
	cwd string,
	envExtra map[string]string,
	stdinData []byte,
	timeout time.Duration,
) (CommandResult, error) {
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return CommandResult{ReturnCode: -1}, errors.New("argv must not be empty")
	}
	if timeout <= 0 {
		timeout = DefaultGitTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Dir = cwd
	cmd.Env = BuildSafeSubprocessEnv(envExtra)

	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf
	if stdinData != nil {
		cmd.Stdin = bytes.NewReader(stdinData)
	}

	guard, guardErr := proc.NewTreeGuard()
	if guardErr == nil {
		guard.ConfigureCmd(cmd)
		defer func() { _ = guard.Close() }()
	}

	if err := cmd.Start(); err != nil {
		return CommandResult{ReturnCode: -1}, err
	}
	if guardErr == nil && cmd.Process != nil {
		_ = guard.Attach(cmd.Process.Pid)
		stopWatch := context.AfterFunc(runCtx, func() {
			_ = guard.Close()
		})
		defer stopWatch()
	}

	waitErr := cmd.Wait()
	if runCtx.Err() != nil {
		return CommandResult{
			ReturnCode: -1,
			Stdout:     stdoutBuf.Bytes(),
			Stderr:     stderrBuf.Bytes(),
		}, runCtx.Err()
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			return CommandResult{
				ReturnCode: exitErr.ExitCode(),
				Stdout:     stdoutBuf.Bytes(),
				Stderr:     stderrBuf.Bytes(),
			}, nil
		}
		return CommandResult{
			ReturnCode: -1,
			Stdout:     stdoutBuf.Bytes(),
			Stderr:     stderrBuf.Bytes(),
		}, waitErr
	}
	return CommandResult{
		ReturnCode: 0,
		Stdout:     stdoutBuf.Bytes(),
		Stderr:     stderrBuf.Bytes(),
	}, nil
}

// GitRunner wraps SubprocessRunner with per-repository write serialization and
// structured errno mapping.
type GitRunner struct {
	run   SubprocessRunner
	mu    sync.Mutex
	locks map[string]*repoLockEntry
}

type repoLockEntry struct {
	mu   sync.Mutex
	refs int
}

// NewGitRunner creates a GitRunner backed by runner (defaults to DefaultSubprocessRunner).
func NewGitRunner(runner SubprocessRunner) *GitRunner {
	if runner == nil {
		runner = DefaultSubprocessRunner
	}
	return &GitRunner{
		run:   runner,
		locks: make(map[string]*repoLockEntry),
	}
}

// LockRepo acquires a per-repository write mutex keyed by canonical repoDir and
// returns an unlock function that releases the lock and prunes idle entries.
func (g *GitRunner) LockRepo(repoDir string) func() {
	key := normPathKey(repoDir)
	if realPath, err := CanonicalizePath(repoDir); err == nil {
		key = normPathKey(realPath)
	}
	g.mu.Lock()
	entry, ok := g.locks[key]
	if !ok {
		entry = &repoLockEntry{}
		g.locks[key] = entry
	}
	entry.refs++
	g.mu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		g.mu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(g.locks, key)
		}
		g.mu.Unlock()
	}
}

// RunGit executes a git command with `-c core.quotepath=false` and zero shell
// interpolation. When check is true, non-zero exit codes return a structured errno.ErrNo.
func (g *GitRunner) RunGit(
	ctx context.Context,
	cwd string,
	args []string,
	stdinData []byte,
	timeout time.Duration,
	check bool,
) (CommandResult, error) {
	if timeout <= 0 {
		timeout = DefaultGitTimeout
	}
	argv := make([]string, 0, len(args)+3)
	argv = append(argv, "git", "-c", "core.quotepath=false")
	argv = append(argv, args...)

	res, err := g.run(ctx, argv, cwd, nil, stdinData, timeout)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			cmdName := "git"
			if len(args) > 0 {
				cmdName = args[0]
			}
			return res, errno.New(50402, "GIT_TIMEOUT", http.StatusGatewayTimeout, true,
				fmt.Sprintf("Git command timed out after %.0fs.", timeout.Seconds()),
			).WithDetails(map[string]string{"command": cmdName})
		}
		return res, errno.GitError.WithMessage(err.Error()).WithCause(err)
	}
	if check && res.ReturnCode != 0 {
		stderr := strings.TrimSpace(res.StderrText())
		return res, buildClassifiedGitErr(stderr, args, res.ReturnCode)
	}
	return res, nil
}

// RunRaw invokes the underlying SubprocessRunner directly (used for `gh` CLI).
func (g *GitRunner) RunRaw(
	ctx context.Context,
	argv []string,
	cwd string,
	envExtra map[string]string,
	stdinData []byte,
	timeout time.Duration,
) (CommandResult, error) {
	return g.run(ctx, argv, cwd, envExtra, stdinData, timeout)
}

// ClassifyGitError maps git stderr text to a canonical error key, HTTP status,
// and retryability flag matching legacy Ello contracts.
func ClassifyGitError(stderr string) (code string, httpStatus int, retryable bool) {
	lower := strings.ToLower(stderr)
	authTokens := []string{
		"authentication failed",
		"could not read username",
		"could not read password",
		"permission denied (publickey)",
		"terminal prompts disabled",
		"invalid credentials",
		"host key verification failed",
		"returned error: 401",
		"returned error: 403",
		"access denied",
	}
	for _, tok := range authTokens {
		if strings.Contains(lower, tok) {
			return "GIT_AUTH_FAILED", http.StatusUnauthorized, false
		}
	}
	notFoundTokens := []string{
		"repository not found",
		"does not appear to be a git repository",
		"returned error: 404",
	}
	for _, tok := range notFoundTokens {
		if strings.Contains(lower, tok) {
			return "GIT_REPO_NOT_FOUND", http.StatusNotFound, false
		}
	}
	netTokens := []string{
		"could not resolve host",
		"unable to access",
		"connection refused",
		"network is unreachable",
		"failed to connect",
		"operation timed out",
		"timed out",
	}
	for _, tok := range netTokens {
		if strings.Contains(lower, tok) {
			return "GIT_NETWORK_ERROR", http.StatusBadGateway, true
		}
	}
	if strings.Contains(lower, "conflict") &&
		(strings.Contains(lower, "merge") || strings.Contains(lower, "automatic merge failed")) {
		return "GIT_MERGE_CONFLICT", http.StatusConflict, false
	}
	return errno.GitError.Key, http.StatusBadRequest, false
}

func buildClassifiedGitErr(stderr string, args []string, exitCode int) errno.ErrNo {
	redactedStderr := RedactURLCredentialsInText(stderr)
	key, status, retryable := ClassifyGitError(redactedStderr)
	msg := redactedStderr
	if msg == "" {
		sub := "git"
		if len(args) > 0 {
			sub = "git " + strings.Join(args[:min(2, len(args))], " ")
		}
		msg = fmt.Sprintf("%s failed with exit code %d.", sub, exitCode)
	}
	details := map[string]string{"returncode": strconv.Itoa(exitCode), "stderr": redactedStderr}
	if key == errno.GitError.Key {
		return errno.GitError.WithMessage(msg).WithDetails(details)
	}
	return errno.New(errno.GitError.Code, key, status, retryable, msg).WithDetails(details)
}
