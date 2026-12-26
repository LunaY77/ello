// Package git provides Ello's Git subprocess execution engine, credential-safe
// environment filtering, per-repository concurrency serialization, cross-platform
// path and Git reference validation, 5-dimensional diff parsing (backed by
// bluekeyes/go-gitdiff), hunk patching, checkpoints, and repository mutations.
package git

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/envguard"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/keylock"
	"github.com/LunaY77/ello/server/pkg/proc"
	"github.com/LunaY77/ello/server/pkg/safefs"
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

	maxLinkResolutionDepth = 40
)

var (
	refControlRe = regexp.MustCompile(`[\x00-\x1f\x7f\s]`)

	vcsDirNames = map[string]struct{}{
		".git": {}, ".hg": {}, ".svn": {}, ".jj": {},
	}

	testPathPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(?:^|/)(?:__tests__|tests?|specs?|e2e)(?:/|$)`),
		regexp.MustCompile(`(?i)(?:^|/)test_[^/]+\.py$`),
		regexp.MustCompile(`(?i)(?:^|/)conftest\.py$`),
		regexp.MustCompile(`(?i)_test\.(?:py|go|rs|ts|tsx|js|jsx|rb|c|cc|cpp|h|hpp)$`),
		regexp.MustCompile(`(?i)\.(?:test|spec|stories)\.(?:ts|tsx|js|jsx|mjs|cjs|py|rb|swift|kt|java)$`),
		regexp.MustCompile(`(?:Test|Tests|Spec|Specs)\.(?:java|kt|scala|swift|cs)$`),
	}

	coauthorLineRe  = regexp.MustCompile(`(?i)^\s*co-authored-by:\s*(.+?)\s*$`)
	agentCoauthorRe = regexp.MustCompile(
		`(?i)(?:` +
			`noreply@anthropic\.com|` +
			`noreply@openai\.com|` +
			`copilot@github\.com|` +
			`noreply@ello|` +
			`@anthropic\.com|` +
			`@openai\.com|` +
			`@cursor\.com|` +
			`@cursor\.sh|` +
			`@windsurf\.|` +
			`@codeium\.|` +
			`@google\.com.*(?:gemini|jules|antigravity)|` +
			`\[bot\]|` +
			`\b(?:claude(?:\s+code)?|anthropic|codex|chatgpt|openai|gemini|antigravity|agy|` +
			`copilot|github\s+copilot|cursor(?:agent)?|windsurf|codeium|aider|cline|devin|` +
			`sweep|factory|jules|ello[\s-]?bot|ai[\s-]?assistant)\b|` +
			`(?:^|[<\s._-])(?:bot|agent)@` +
			`)`,
	)

	scpRemoteRe = regexp.MustCompile(`^(?:[^@\s/:]+@)?(?P<host>[^:\s/]+):(?P<path>.+)$`)
	slugSafeRe  = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
	// urlCredsInTextRe greedily matches embedded userinfo up to the LAST '@' in
	// a URL's authority component (before '/', '?', '#', whitespace, or quotes)
	// so passwords containing '@' are fully stripped without leaking suffixes.
	urlCredsInTextRe = regexp.MustCompile(`(?i)\b(https?|ssh|git)://[^\s/'"><)?#]+@`)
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

// BuildSafeSubprocessEnv builds a filtered environment slice backed by
// server/pkg/envguard that strips LLM/cloud/GitHub/Ello/connector credentials
// while disabling interactive Git and GH prompts. Explicit envExtra entries
// (such as GH_HOST for GitHub Enterprise) are preserved.
func BuildSafeSubprocessEnv(envExtra map[string]string) []string {
	rawEnv := os.Environ()
	// Pre-filter connector-specific keys not covered by generic suffixes before
	// delegating to envguard.SanitizeEnv for the full sensitive key catalog
	// (OPENAI_*, ANTHROPIC_*, GEMINI_*, GITHUB_TOKEN, GH_TOKEN, AWS_*, ELLO_*, etc.).
	preFiltered := make([]string, 0, len(rawEnv))
	for _, entry := range rawEnv {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			continue
		}
		upper := strings.ToUpper(key)
		if strings.HasSuffix(upper, "_ENCRYPT_KEY") || strings.HasSuffix(upper, "_APP_SECRET") {
			continue
		}
		preFiltered = append(preFiltered, entry)
	}

	defaults := []string{
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=",
		"GCM_INTERACTIVE=never",
		"GH_PROMPT_DISABLED=1",
		"LC_MESSAGES=C",
	}
	var extras []string
	if len(envExtra) > 0 {
		extras = make([]string, 0, len(envExtra))
		for k, v := range envExtra {
			extras = append(extras, k+"="+v)
		}
	}
	return envguard.SanitizeEnv(preFiltered, defaults, extras)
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

// Runner wraps SubprocessRunner with reference-counted per-repository write
// serialization (via pkg/keylock) and structured errno mapping.
type Runner struct {
	run   SubprocessRunner
	locks *keylock.Map[string]
}

// NewRunner creates a Runner backed by runner (defaults to DefaultSubprocessRunner).
func NewRunner(runner SubprocessRunner) *Runner {
	if runner == nil {
		runner = DefaultSubprocessRunner
	}
	return &Runner{
		run:   runner,
		locks: keylock.New[string](),
	}
}

// LockRepo acquires a per-repository write mutex keyed by canonical repoDir and
// returns an idempotent unlock function that reclaims idle entries automatically.
func (g *Runner) LockRepo(repoDir string) func() {
	key := NormPathKey(repoDir)
	if realPath, err := CanonicalizePath(repoDir); err == nil {
		key = NormPathKey(realPath)
	}
	return g.locks.Lock(key)
}

// RunGit executes a git command with normalized diff/path configuration
// (`-c core.quotepath=false -c diff.noprefix=false -c diff.mnemonicPrefix=false`)
// so user ~/.gitconfig preferences never break diff parsing or `git apply -p1`.
// When check is true, non-zero exit codes return a structured errno.ErrNo.
func (g *Runner) RunGit(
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
	argv := make([]string, 0, len(args)+7)
	argv = append(
		argv,
		"git",
		"-c", "core.quotepath=false",
		"-c", "diff.noprefix=false",
		"-c", "diff.mnemonicPrefix=false",
	)
	argv = append(argv, args...)

	res, err := g.run(ctx, argv, cwd, nil, stdinData, timeout)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			cmdName := "git"
			if len(args) > 0 {
				cmdName = args[0]
			}
			return res, errno.Timeout.
				WithMessage(fmt.Sprintf("Git command timed out after %.0fs.", timeout.Seconds())).
				WithDetails(map[string]string{"command": cmdName}).
				WithCause(err).
				WithDiagnosis(errno.CategoryRuntime, errno.StageGitFS, "git_timeout")
		}
		return res, errno.WorkspaceGitError.
			WithMessage(err.Error()).
			WithCause(err).
			WithDiagnosis(errno.CategoryRuntime, errno.StageGitFS, "git_exec_failed")
	}
	if check && res.ReturnCode != 0 {
		stderr := strings.TrimSpace(res.StderrText())
		return res, BuildClassifiedGitErr(stderr, args, res.ReturnCode)
	}
	return res, nil
}

// RunRaw invokes the underlying SubprocessRunner directly (used for `gh` CLI).
func (g *Runner) RunRaw(
	ctx context.Context,
	argv []string,
	cwd string,
	envExtra map[string]string,
	stdinData []byte,
	timeout time.Duration,
) (CommandResult, error) {
	return g.run(ctx, argv, cwd, envExtra, stdinData, timeout)
}

// ClassifyGitError maps git stderr text to a canonical errno.Spec and low-cardinality reason.
func ClassifyGitError(stderr string) (spec errno.Spec, reason string) {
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
			return errno.ConnectorAuthError, "git_auth_failed"
		}
	}
	notFoundTokens := []string{
		"repository not found",
		"does not appear to be a git repository",
		"returned error: 404",
	}
	for _, tok := range notFoundTokens {
		if strings.Contains(lower, tok) {
			return errno.NotFound, "git_repo_not_found"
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
			return errno.UpstreamError, "git_network_error"
		}
	}
	if strings.Contains(lower, "conflict") &&
		(strings.Contains(lower, "merge") || strings.Contains(lower, "automatic merge failed")) {
		return errno.Conflict, "git_merge_conflict"
	}
	return errno.WorkspaceGitError, "git_command_failed"
}

// BuildClassifiedGitErr redacts credentials from git stderr and returns a
// classified *errno.Error describing the failed command.
func BuildClassifiedGitErr(stderr string, args []string, exitCode int) *errno.Error {
	redactedStderr := RedactURLCredentialsInText(stderr)
	spec, reason := ClassifyGitError(redactedStderr)
	msg := redactedStderr
	if msg == "" {
		sub := "git"
		if len(args) > 0 {
			sub = "git " + strings.Join(args[:min(2, len(args))], " ")
		}
		msg = fmt.Sprintf("%s failed with exit code %d.", sub, exitCode)
	}
	details := map[string]string{
		"returncode": strconv.Itoa(exitCode),
		"stderr":     redactedStderr,
		"reason":     reason,
	}
	switch spec.Code {
	case errno.NotFound.Code:
		details["entity"] = "git_repo"
	case errno.UpstreamError.Code:
		details["upstream"] = "git_remote"
	}
	return spec.WithMessage(msg).
		WithDetails(details).
		WithDiagnosis(errno.CategoryRuntime, errno.StageGitFS, reason)
}

// --- Path safety & containment helpers backed by server/pkg/safefs ---

// IsSymlinkOrReparsePoint reports whether path is a symlink or Windows NTFS
// reparse point (including Directory Junctions) without following it.
func IsSymlinkOrReparsePoint(path string) (bool, error) {
	return safefs.IsSymlinkOrReparsePoint(path)
}

// HasWindowsExtendedPrefix reports whether raw starts with a Windows extended
// or NT object device prefix (\\?\, \\.\, \??\, or slash variants).
func HasWindowsExtendedPrefix(raw string) bool {
	return safefs.HasExtendedOrNTPrefix(raw)
}

// IsWindowsUNCPath reports whether raw is a UNC network share path excluding
// extended device prefixes.
func IsWindowsUNCPath(raw string) bool {
	return !safefs.HasExtendedOrNTPrefix(raw) && safefs.IsUNCPath(raw)
}

// StripWindowsExtendedPrefix removes Windows extended and NT object prefixes
// before root/sandbox comparisons.
func StripWindowsExtendedPrefix(raw string) string {
	return safefs.StripExtendedPrefix(raw)
}

// IsWindowsDriveRelative reports Windows drive-relative paths such as "C:foo".
func IsWindowsDriveRelative(raw string) bool {
	return safefs.IsWindowsDriveRelative(raw)
}

// IsWindowsRootRelative reports drive-less root-relative paths on Windows.
func IsWindowsRootRelative(raw string) bool {
	if runtime.GOOS != "windows" || raw == "" {
		return false
	}
	return (raw[0] == '/' || raw[0] == '\\') &&
		!strings.HasPrefix(raw, `\\`) && !strings.HasPrefix(raw, "//")
}

// HasNTFSADSSyntax reports whether raw contains an NTFS Alternate Data Stream colon.
func HasNTFSADSSyntax(raw string) bool {
	return safefs.HasNTFSADS(raw)
}

// HasTrailingDotOrSpace reports whether a path segment ends with '.' or ' '.
func HasTrailingDotOrSpace(seg string) bool {
	return safefs.HasTrailingDotOrSpace(seg)
}

// IsWindowsReservedDeviceName reports whether seg matches a Windows reserved
// DOS device name (CON, PRN, AUX, NUL, COM1-9, LPT1-9) including extension and
// space-padded variants such as "CON .txt".
func IsWindowsReservedDeviceName(seg string) bool {
	return safefs.IsWindowsReservedDeviceName(seg)
}

// ValidateSegmentSafety enforces cross-platform path segment safety rules
// (trailing dot/space, Windows reserved device names, and NTFS ADS colons).
func ValidateSegmentSafety(seg, label, fullPath string) error {
	if safefs.HasTrailingDotOrSpace(seg) {
		return errno.WorkspacePathForbidden.WithMessage(
			fmt.Sprintf("Trailing dot or space is forbidden in %s.", label),
		).WithDetails(map[string]string{"field": label, "path": fullPath})
	}
	if safefs.IsWindowsReservedDeviceName(seg) {
		return errno.WorkspacePathForbidden.WithMessage(
			fmt.Sprintf("Windows reserved device name is forbidden in %s.", label),
		).WithDetails(map[string]string{"field": label, "path": fullPath})
	}
	if strings.ContainsRune(seg, ':') {
		return errno.WorkspacePathForbidden.WithMessage(
			fmt.Sprintf("NTFS alternate data stream syntax is forbidden in %s.", label),
		).WithDetails(map[string]string{"field": label, "path": fullPath})
	}
	return nil
}

// RejectNullBytes rejects strings containing NUL bytes.
func RejectNullBytes(raw, label string) error {
	if strings.ContainsRune(raw, '\x00') {
		return errno.WorkspaceInvalidPath.WithMessage(
			fmt.Sprintf("Invalid %s: null byte is forbidden.", label),
		).WithDetails(map[string]string{"field": label})
	}
	return nil
}

// ExpandHome expands a leading "~" or "~/" using the current user's home directory.
func ExpandHome(raw string) (string, error) {
	if raw == "" || raw[0] != '~' {
		return raw, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	if raw == "~" {
		return home, nil
	}
	if raw[1] == '/' || raw[1] == '\\' {
		return filepath.Join(home, raw[2:]), nil
	}
	return raw, nil
}

// ResolveLinkOrJunctionTarget resolves the real destination of a symlink or
// Windows NTFS Directory Junction via os.Readlink (fail-closed on any error or
// dangling target).
func ResolveLinkOrJunctionTarget(linkPath string) (string, error) {
	resolved, err := resolveSingleLinkTarget(linkPath, filepath.Dir(linkPath), 1)
	if err != nil {
		return "", err
	}
	return filepath.Clean(safefs.StripExtendedPrefix(resolved)), nil
}

// CanonicalizePath resolves every symlink and Windows NTFS Directory Junction
// component iteratively. Existing ancestors are canonicalized and remaining
// non-existent leaf segments are appended; dangling links, cycles, and
// unreadable reparse points fail closed with PathAccessDenied.
func CanonicalizePath(raw string) (string, error) {
	cleaned := safefs.StripExtendedPrefix(raw)
	abs, err := filepath.Abs(cleaned)
	if err != nil {
		return "", err
	}
	return canonicalizeAbs(abs, 0, false)
}

func canonicalizeAbs(abs string, depth int, mustExist bool) (string, error) {
	if depth > maxLinkResolutionDepth {
		return "", errno.WorkspacePathForbidden.WithMessage("Too many levels of symlinks or NTFS junctions.")
	}
	cur, parts := splitAbsPath(abs)
	for i := 0; i < len(parts); i++ {
		candidate := filepath.Join(cur, parts[i])
		isLink, lErr := safefs.IsSymlinkOrReparsePoint(candidate)
		if lErr != nil {
			if errors.Is(lErr, os.ErrNotExist) {
				if mustExist {
					return "", errno.WorkspacePathForbidden.WithMessage(
						"Dangling symlink or NTFS junction target does not exist.",
					)
				}
				base := evalExistingNonLinkPrefix(cur)
				rem := make([]string, 0, len(parts)-i+1)
				rem = append(rem, base)
				rem = append(rem, parts[i:]...)
				return filepath.Clean(filepath.Join(rem...)), nil
			}
			return "", errno.WorkspacePathForbidden.WithMessage(
				"Failed to inspect path component.",
			).WithCause(lErr)
		}
		if isLink {
			targetReal, rErr := resolveSingleLinkTarget(candidate, cur, depth+1)
			if rErr != nil {
				return "", rErr
			}
			cur = targetReal
			continue
		}
		cur = candidate
	}
	return evalExistingNonLinkPrefix(cur), nil
}

func resolveSingleLinkTarget(linkPath, parentReal string, nextDepth int) (string, error) {
	if nextDepth > maxLinkResolutionDepth {
		return "", errno.WorkspacePathForbidden.WithMessage("Too many levels of symlinks or NTFS junctions.")
	}
	rawTarget, err := os.Readlink(linkPath)
	if err != nil {
		return "", errno.WorkspacePathForbidden.WithMessage(
			"Failed to resolve symlink or NTFS junction target.",
		).WithCause(err)
	}
	target := safefs.StripExtendedPrefix(strings.TrimSpace(rawTarget))
	if target == "" || strings.HasPrefix(strings.ToLower(target), "volume{") {
		return "", errno.WorkspacePathForbidden.WithMessage(
			"Unsupported or unresolvable symlink or NTFS junction target.",
		)
	}
	if runtime.GOOS == "windows" && !IsWindowsUNCPath(target) &&
		(strings.HasPrefix(target, `\`) || strings.HasPrefix(target, "/")) {
		if vol := filepath.VolumeName(parentReal); vol != "" {
			target = vol + target
		}
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(parentReal, target)
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", errno.WorkspacePathForbidden.WithMessage("Invalid symlink or NTFS junction target.").WithCause(err)
	}
	return canonicalizeAbs(absTarget, nextDepth, true)
}

func splitAbsPath(abs string) (root string, parts []string) {
	cleaned := filepath.Clean(safefs.StripExtendedPrefix(abs))
	vol := filepath.VolumeName(cleaned)
	rest := strings.TrimPrefix(cleaned, vol)
	if vol != "" {
		root = vol + string(filepath.Separator)
	} else {
		root = string(filepath.Separator)
	}
	normRest := strings.Trim(strings.ReplaceAll(rest, `\`, "/"), "/")
	if normRest == "" {
		return root, nil
	}
	rawParts := strings.Split(normRest, "/")
	parts = make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		if p != "" && p != "." {
			parts = append(parts, p)
		}
	}
	return root, parts
}

func evalExistingNonLinkPrefix(cur string) string {
	cleaned := filepath.Clean(safefs.StripExtendedPrefix(cur))
	if evaled, err := filepath.EvalSymlinks(cleaned); err == nil {
		return filepath.Clean(safefs.StripExtendedPrefix(evaled))
	}
	return cleaned
}

// NormPathKey normalizes a path for map lookup keys (case-folding on Windows).
func NormPathKey(p string) string {
	c := filepath.Clean(safefs.StripExtendedPrefix(p))
	if runtime.GOOS == "windows" {
		return strings.ToLower(c)
	}
	return c
}

// IsWithinRoot reports whether target is equal to or strictly inside root.
func IsWithinRoot(root, target string) bool {
	rel, err := filepath.Rel(NormPathKey(root), NormPathKey(target))
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// IsWithinRoots reports whether realPath resides inside at least one allowed root.
func IsWithinRoots(realPath string, allowedRoots []string) bool {
	for _, root := range allowedRoots {
		if IsWithinRoot(root, realPath) {
			return true
		}
	}
	return false
}

// OpenDirRoot opens dir using Go 1.25 os.OpenRoot for TOCTOU-safe relative file
// operations confined strictly to dir.
func OpenDirRoot(dir string) (*os.Root, error) {
	return os.OpenRoot(dir)
}

// ValidateSingleName checks a single directory or repo name segment (no
// separators, dots, leading hyphen, ADS, trailing dot/space, or reserved names).
func ValidateSingleName(name, label string) (string, error) {
	if err := RejectNullBytes(name, label); err != nil {
		return "", err
	}
	if safefs.HasTrailingDotOrSpace(name) {
		return "", errno.WorkspacePathForbidden.WithMessage(
			fmt.Sprintf("Trailing dot or space is forbidden in %s.", label),
		).WithDetails(map[string]string{"field": label, "path": name})
	}
	cleaned := strings.TrimSpace(name)
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "", errno.WorkspaceInvalidPath.WithMessage(
			fmt.Sprintf("Invalid %s: must be a non-empty single path segment.", label),
		).WithDetails(map[string]string{"field": label})
	}
	if strings.ContainsAny(cleaned, `/\`) {
		return "", errno.WorkspaceInvalidPath.WithMessage(
			fmt.Sprintf("Invalid %s: path separators are not allowed.", label),
		).WithDetails(map[string]string{"field": label})
	}
	if strings.HasPrefix(cleaned, "-") {
		return "", errno.WorkspaceInvalidPath.WithMessage(
			fmt.Sprintf("Invalid %s: leading hyphen is not allowed.", label),
		).WithDetails(map[string]string{"field": label})
	}
	if err := ValidateSegmentSafety(cleaned, label, cleaned); err != nil {
		return "", err
	}
	return cleaned, nil
}

// ValidateAbsolutePathSyntax enforces path containment and cross-platform
// syntax safety checks on an incoming user-supplied absolute or ~-prefixed path.
func ValidateAbsolutePathSyntax(raw, label string) (string, error) {
	if err := RejectNullBytes(raw, label); err != nil {
		return "", err
	}
	stripped := strings.TrimSpace(raw)
	if safefs.HasExtendedOrNTPrefix(raw) || safefs.HasExtendedOrNTPrefix(stripped) {
		return "", errno.WorkspacePathForbidden.WithMessage(
			"Windows extended device prefix is forbidden.",
		).WithDetails(map[string]string{"field": label, "path": stripped})
	}
	if IsWindowsUNCPath(raw) || IsWindowsUNCPath(stripped) {
		return "", errno.WorkspacePathForbidden.WithMessage(
			"UNC network path is forbidden.",
		).WithDetails(map[string]string{"field": label, "path": stripped})
	}
	if err := CheckPathSegmentsSafety(raw, label); err != nil {
		return "", err
	}
	if safefs.IsWindowsDriveRelative(stripped) || IsWindowsRootRelative(stripped) {
		return "", errno.WorkspacePathForbidden.WithMessage(
			"Drive-relative or root-relative path is forbidden.",
		).WithDetails(map[string]string{"field": label, "path": stripped})
	}
	if safefs.HasNTFSADS(stripped) {
		return "", errno.WorkspacePathForbidden.WithMessage(
			"NTFS alternate data stream path syntax is forbidden.",
		).WithDetails(map[string]string{"field": label, "path": stripped})
	}
	if err := CheckPathSegmentsSafety(stripped, label); err != nil {
		return "", err
	}
	return stripped, nil
}

// CheckPathSegmentsSafety verifies every segment of rawPath against trailing
// dot/space, Windows reserved device names, and NTFS ADS syntax.
func CheckPathSegmentsSafety(rawPath, label string) error {
	normalized := strings.ReplaceAll(safefs.StripExtendedPrefix(rawPath), `\`, "/")
	for i, seg := range strings.Split(normalized, "/") {
		if seg == "" || seg == "." || seg == ".." || seg == "~" {
			continue
		}
		if i == 0 && len(seg) == 2 && safefs.IsASCIIAlpha(seg[0]) && seg[1] == ':' {
			continue
		}
		if err := ValidateSegmentSafety(seg, label, rawPath); err != nil {
			return err
		}
	}
	return nil
}

// ResolveBrowsePath expands "~" and resolves rawPath to a canonical path while
// enforcing path syntax safety and containment inside allowedRoots.
func ResolveBrowsePath(rawPath string, allowedRoots []string) (string, error) {
	if len(allowedRoots) == 0 {
		return "", errno.WorkspacePathForbidden.WithMessage("No browse roots are configured.")
	}
	if strings.TrimSpace(rawPath) == "" {
		if home, err := os.UserHomeDir(); err == nil {
			if realHome, rErr := CanonicalizePath(home); rErr == nil && IsWithinRoots(realHome, allowedRoots) {
				return realHome, nil
			}
		}
		return allowedRoots[0], nil
	}

	stripped, err := ValidateAbsolutePathSyntax(rawPath, "path")
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(stripped, "~") && !filepath.IsAbs(stripped) {
		return "", errno.WorkspaceInvalidPath.WithMessage(
			"Browse path must be absolute or start with '~'.",
		).WithDetails(map[string]string{"path": stripped})
	}
	expanded, err := ExpandHome(stripped)
	if err != nil {
		return "", errno.WorkspaceInvalidPath.WithMessage(err.Error())
	}
	realPath, err := CanonicalizePath(expanded)
	if err != nil {
		if errors.Is(err, errno.WorkspacePathForbidden) {
			return "", err
		}
		return "", errno.WorkspaceInvalidPath.WithMessage(err.Error())
	}
	if !IsWithinRoots(realPath, allowedRoots) {
		return "", errno.WorkspacePathForbidden.WithMessage(
			"Requested path is outside allowed browse roots.",
		).WithDetails(map[string]string{"path": stripped})
	}
	return realPath, nil
}

// ResolveContainedPath resolves a relative path inside baseReal, blocking
// traversal (".."), extended prefixes, drive/root-relative paths, NTFS ADS,
// trailing dot/space, reserved device names, and escaping symlinks/junctions.
func ResolveContainedPath(baseReal, relPath, label string) (string, error) {
	if err := RejectNullBytes(relPath, label); err != nil {
		return "", err
	}
	if strings.TrimSpace(relPath) == "" || strings.TrimSpace(relPath) == "." {
		return baseReal, nil
	}
	if safefs.HasTrailingDotOrSpace(relPath) {
		return "", errno.WorkspacePathForbidden.WithMessage(
			fmt.Sprintf("Trailing dot or space is forbidden in %s.", label),
		).WithDetails(map[string]string{"field": label, "path": relPath})
	}
	cleaned := strings.TrimSpace(relPath)
	if safefs.HasExtendedOrNTPrefix(cleaned) || safefs.IsWindowsDriveRelative(cleaned) || IsWindowsRootRelative(cleaned) {
		return "", errno.WorkspacePathForbidden.WithMessage(
			fmt.Sprintf("Drive-relative, root-relative, or extended-prefix path is forbidden in %s.", label),
		).WithDetails(map[string]string{"field": label, "path": cleaned})
	}
	if safefs.HasNTFSADS(cleaned) {
		return "", errno.WorkspacePathForbidden.WithMessage(
			fmt.Sprintf("NTFS alternate data stream syntax is forbidden in %s.", label),
		).WithDetails(map[string]string{"field": label, "path": cleaned})
	}
	if strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, `\`) || filepath.IsAbs(cleaned) {
		return "", errno.WorkspaceInvalidPath.WithMessage(
			fmt.Sprintf("Invalid %s: must be a relative path.", label),
		).WithDetails(map[string]string{"field": label, "path": cleaned})
	}

	rawParts := strings.Split(strings.ReplaceAll(cleaned, `\`, "/"), "/")
	parts := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		if p == "" || p == "." {
			continue
		}
		if p == ".." {
			return "", errno.WorkspacePathForbidden.WithMessage(
				fmt.Sprintf("Path traversal is forbidden in %s.", label),
			).WithDetails(map[string]string{"field": label, "path": cleaned})
		}
		if err := ValidateSegmentSafety(p, label, cleaned); err != nil {
			return "", err
		}
		parts = append(parts, p)
	}
	if len(parts) == 0 {
		return baseReal, nil
	}

	cur := baseReal
	for _, seg := range parts {
		cur = filepath.Join(cur, seg)
		isLink, err := safefs.IsSymlinkOrReparsePoint(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				break
			}
			return "", errno.WorkspacePathForbidden.WithMessage(
				fmt.Sprintf("Failed to inspect path component in %s.", label),
			).WithDetails(map[string]string{"field": label, "path": cleaned})
		}
		if isLink {
			targetReal, rErr := ResolveLinkOrJunctionTarget(cur)
			if rErr != nil || !IsWithinRoot(baseReal, targetReal) {
				return "", errno.WorkspacePathForbidden.WithMessage(
					fmt.Sprintf("Resolved %s escapes workspace boundary via symlink or junction.", label),
				).WithDetails(map[string]string{"field": label, "path": cleaned})
			}
		}
	}

	joined := filepath.Join(append([]string{baseReal}, parts...)...)
	resolved, err := CanonicalizePath(joined)
	if err != nil {
		return "", errno.WorkspacePathForbidden.WithMessage(err.Error())
	}
	if !IsWithinRoot(baseReal, resolved) {
		return "", errno.WorkspacePathForbidden.WithMessage(
			fmt.Sprintf("Resolved %s escapes workspace boundary via symlink or junction.", label),
		).WithDetails(map[string]string{"field": label, "path": cleaned})
	}
	return resolved, nil
}

// ResolveContainedPathStrict enforces hard L3 sandbox checks for hunk patches
// and destructive file discards: forbids backslashes, absolute paths, "..",
// VCS metadata segments (.git/.hg/.svn/.jj), and any symlink or NTFS junction.
func ResolveContainedPathStrict(repoDir, rawRel string) (string, error) {
	if strings.ContainsRune(rawRel, '\x00') {
		return "", errno.PolicyBlocked.WithMessage("Workspace path contains a NUL byte.")
	}
	if strings.ContainsRune(rawRel, '\\') {
		return "", errno.WorkspaceInvalidPath.WithMessage("Backslashes are not allowed.")
	}
	if strings.HasPrefix(rawRel, "/") {
		return "", errno.PolicyBlocked.WithMessage("Absolute workspace paths are forbidden.")
	}
	if safefs.HasExtendedOrNTPrefix(rawRel) || safefs.IsWindowsDriveRelative(rawRel) || safefs.HasNTFSADS(rawRel) {
		return "", errno.PolicyBlocked.WithMessage("Unsafe Windows path syntax is forbidden.")
	}
	if rawRel == "" || rawRel == "." || strings.HasSuffix(rawRel, "/") {
		return "", errno.WorkspaceInvalidPath.WithMessage("File path must be a non-empty relative path.")
	}

	rootReal, err := CanonicalizePath(repoDir)
	if err != nil {
		return "", errno.NotFound.WithMessage("Worktree root not found.")
	}
	segments := strings.Split(rawRel, "/")
	for _, seg := range segments {
		if seg == ".." {
			return "", errno.PolicyBlocked.WithMessage("Parent directory traversal ('..') is forbidden.")
		}
		if seg == "" || seg == "." {
			return "", errno.WorkspaceInvalidPath.WithMessage("Path must not contain empty or '.' segments.")
		}
		if _, isVCS := vcsDirNames[strings.ToLower(seg)]; isVCS {
			return "", errno.PolicyBlocked.WithMessage(
				fmt.Sprintf("Access to VCS metadata directory %q is forbidden.", seg),
			).WithDetails(map[string]string{"path": rawRel, "segment": seg})
		}
		if err := ValidateSegmentSafety(seg, "path", rawRel); err != nil {
			return "", err
		}
	}

	cur := rootReal
	for _, seg := range segments {
		cur = filepath.Join(cur, seg)
		isLink, lErr := safefs.IsSymlinkOrReparsePoint(cur)
		if lErr == nil && isLink {
			return "", errno.PolicyBlocked.WithMessage(
				"Modifying or traversing symlinks or NTFS junctions is forbidden.",
			).WithDetails(map[string]string{"path": rawRel})
		}
		if lErr != nil && !errors.Is(lErr, os.ErrNotExist) {
			return "", errno.PolicyBlocked.WithMessage("Cannot inspect target path component.")
		}
		resolved, rErr := CanonicalizePath(cur)
		if rErr != nil || !IsWithinRoot(rootReal, resolved) {
			return "", errno.PolicyBlocked.WithMessage("Path escapes worktree root boundary.")
		}
		rel, _ := filepath.Rel(rootReal, resolved)
		if rel != "." {
			for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
				if _, isVCS := vcsDirNames[strings.ToLower(part)]; isVCS {
					return "", errno.PolicyBlocked.WithMessage("Resolved path enters VCS metadata directory.")
				}
			}
		}
	}
	return cur, nil
}

// --- Git ref, URL, coauthor, cursor, and timestamp helpers ---

// ValidateGitRefArg validates a Git branch, ref, remote, or commit SHA to
// prevent leading-hyphen option injection and malformed refs.
func ValidateGitRefArg(value, label string) (string, error) {
	if err := RejectNullBytes(value, label); err != nil {
		return "", err
	}
	cleaned := strings.TrimSpace(value)
	if cleaned == "" {
		return "", errno.WorkspaceInvalidPath.WithMessage(
			fmt.Sprintf("Invalid %s: must not be empty.", label),
		).WithDetails(map[string]string{"field": label})
	}
	if strings.HasPrefix(cleaned, "-") {
		return "", errno.WorkspaceInvalidPath.WithMessage(
			fmt.Sprintf("Invalid %s: leading hyphen is forbidden.", label),
		).WithDetails(map[string]string{"field": label})
	}
	if refControlRe.MatchString(cleaned) {
		return "", errno.WorkspaceInvalidPath.WithMessage(
			fmt.Sprintf("Invalid %s: whitespace or control characters are forbidden.", label),
		).WithDetails(map[string]string{"field": label})
	}
	if strings.Contains(cleaned, "..") || strings.Contains(cleaned, "@{") ||
		strings.HasSuffix(cleaned, "/") || strings.HasSuffix(cleaned, ".lock") {
		return "", errno.WorkspaceInvalidPath.WithMessage(
			fmt.Sprintf("Invalid %s: malformed git reference.", label),
		).WithDetails(map[string]string{"field": label})
	}
	return cleaned, nil
}

// ValidateGitBranchArg validates a single Git branch name, forbidding refspec
// syntax (':' deletion/remapping and leading '+' force-push prefix).
func ValidateGitBranchArg(value, label string) (string, error) {
	cleaned, err := ValidateGitRefArg(value, label)
	if err != nil {
		return "", err
	}
	if strings.ContainsRune(cleaned, ':') || strings.HasPrefix(cleaned, "+") {
		return "", errno.WorkspaceInvalidPath.WithMessage(
			fmt.Sprintf("Invalid %s: refspec syntax (':' or leading '+') is forbidden.", label),
		).WithDetails(map[string]string{"field": label})
	}
	return cleaned, nil
}

// ValidateGitRemoteName validates a named Git remote (e.g. "origin"), forbidding
// raw URLs, transport prefixes, path separators, and leading hyphens.
func ValidateGitRemoteName(value, label string) (string, error) {
	cleaned, err := ValidateGitRefArg(value, label)
	if err != nil {
		return "", err
	}
	if strings.Contains(cleaned, "://") || strings.ContainsAny(cleaned, `/\:`) {
		return "", errno.WorkspaceInvalidPath.WithMessage(
			fmt.Sprintf("Invalid %s: must be a configured remote name, not a URL or path.", label),
		).WithDetails(map[string]string{"field": label})
	}
	return cleaned, nil
}

// ValidateGitPathspec validates a repository-relative pathspec passed after `--`
// to Git commands, rejecting traversal, leading hyphens, and unsafe Windows syntax.
func ValidateGitPathspec(raw, label string) (string, error) {
	if err := RejectNullBytes(raw, label); err != nil {
		return "", err
	}
	if safefs.HasTrailingDotOrSpace(raw) {
		return "", errno.WorkspacePathForbidden.WithMessage(
			fmt.Sprintf("Trailing dot or space is forbidden in %s.", label),
		).WithDetails(map[string]string{"field": label, "path": raw})
	}
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	if cleaned == "" {
		return "", errno.WorkspaceInvalidPath.WithMessage(
			fmt.Sprintf("Invalid %s: must not be empty.", label),
		).WithDetails(map[string]string{"field": label})
	}
	if safefs.HasExtendedOrNTPrefix(cleaned) || safefs.IsWindowsDriveRelative(cleaned) || safefs.HasNTFSADS(cleaned) {
		return "", errno.WorkspacePathForbidden.WithMessage(
			fmt.Sprintf("Unsafe Windows path syntax is forbidden in %s.", label),
		).WithDetails(map[string]string{"field": label, "path": cleaned})
	}
	if strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "-") {
		return "", errno.WorkspaceInvalidPath.WithMessage(
			fmt.Sprintf("Invalid %s: must be a relative path without leading hyphen.", label),
		).WithDetails(map[string]string{"field": label, "path": cleaned})
	}
	rawParts := strings.Split(cleaned, "/")
	parts := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		if p == "" {
			continue
		}
		if p == "." || p == ".." {
			return "", errno.WorkspacePathForbidden.WithMessage(
				fmt.Sprintf("Path traversal is forbidden in %s.", label),
			).WithDetails(map[string]string{"field": label, "path": cleaned})
		}
		if err := ValidateSegmentSafety(p, label, cleaned); err != nil {
			return "", err
		}
		parts = append(parts, p)
	}
	if len(parts) == 0 {
		return "", errno.WorkspaceInvalidPath.WithMessage(
			fmt.Sprintf("Invalid %s: must not be empty.", label),
		).WithDetails(map[string]string{"field": label})
	}
	return strings.Join(parts, "/"), nil
}

// ValidateHTTPURL verifies that raw is a non-empty http:// or https:// URL
// with a non-empty host and no whitespace/control characters.
func ValidateHTTPURL(raw, field string) (string, error) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return "", errno.ValidationError.WithMessage(
			fmt.Sprintf("%s must not be empty.", field),
		).WithDetails(map[string]string{"field": field})
	}
	if refControlRe.MatchString(cleaned) {
		return "", errno.ValidationError.WithMessage(
			fmt.Sprintf("%s must not contain whitespace or control characters.", field),
		).WithDetails(map[string]string{"field": field})
	}
	parsed, err := url.Parse(cleaned)
	if err != nil {
		return "", errno.ValidationError.WithMessage(
			fmt.Sprintf("%s must be a valid http:// or https:// URL.", field),
		).WithDetails(map[string]string{"field": field})
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "http" && scheme != "https") || parsed.Host == "" {
		return "", errno.ValidationError.WithMessage(
			fmt.Sprintf("%s must start with http:// or https://.", field),
		).WithDetails(map[string]string{"field": field})
	}
	return cleaned, nil
}

// RedactURLCredentialsInText strips embedded user:pass@ credentials from every
// HTTP(S)/SSH/Git URL appearing inside arbitrary text.
func RedactURLCredentialsInText(text string) string {
	if !strings.Contains(text, "://") || !strings.Contains(text, "@") {
		return text
	}
	return urlCredsInTextRe.ReplaceAllString(text, "$1://")
}

// RedactURLCredentials removes embedded user:pass@ credentials from HTTP(S)/SSH URLs.
func RedactURLCredentials(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if !strings.Contains(trimmed, "://") {
		return trimmed
	}
	if parsed, err := url.Parse(trimmed); err == nil {
		if parsed.User != nil {
			parsed.User = nil
			return parsed.String()
		}
		return trimmed
	}
	return RedactURLCredentialsInText(trimmed)
}

// ExtractRemoteHost extracts the lowercased hostname from an HTTP(S)/SSH/SCP Git remote URL.
func ExtractRemoteHost(remoteURL string) string {
	cleaned := strings.TrimSpace(remoteURL)
	if cleaned == "" {
		return ""
	}
	if strings.Contains(cleaned, "://") {
		parsed, err := url.Parse(cleaned)
		if err != nil || strings.EqualFold(parsed.Scheme, "file") {
			return ""
		}
		return strings.ToLower(parsed.Hostname())
	}
	m := scpRemoteRe.FindStringSubmatch(cleaned)
	if len(m) < 2 {
		return ""
	}
	return strings.ToLower(m[1])
}

// DetectGitProvider infers "github", "gitlab", or "other" from a Git remote URL.
func DetectGitProvider(remoteURL string) *string {
	host := ExtractRemoteHost(remoteURL)
	if host == "" {
		return nil
	}
	var provider string
	switch {
	case host == "github.com" || strings.HasSuffix(host, ".github.com") || strings.HasSuffix(host, ".ghe.com"):
		provider = "github"
	case host == "gitlab.com" || strings.HasSuffix(host, ".gitlab.com") || strings.HasPrefix(host, "gitlab."):
		provider = "gitlab"
	default:
		provider = "other"
	}
	return &provider
}

// IsTestFilePath reports whether relPath matches common test or Storybook file patterns.
func IsTestFilePath(relPath string) bool {
	normalized := strings.TrimPrefix(strings.ReplaceAll(relPath, `\`, "/"), "./")
	for _, p := range testPathPatterns {
		if p.MatchString(normalized) {
			return true
		}
	}
	return false
}

// StripAgentCoauthors removes AI-generated Co-Authored-By trailer lines while
// preserving human co-author trailers.
func StripAgentCoauthors(message string) (string, int) {
	lines := strings.Split(strings.ReplaceAll(message, "\r\n", "\n"), "\n")
	kept := make([]string, 0, len(lines))
	stripped := 0
	for _, line := range lines {
		m := coauthorLineRe.FindStringSubmatch(line)
		if len(m) >= 2 && agentCoauthorRe.MatchString(m[1]) {
			stripped++
			continue
		}
		kept = append(kept, line)
	}
	for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
		kept = kept[:len(kept)-1]
	}
	return strings.Join(kept, "\n"), stripped
}

// SlugifySegment converts a branch or relative path into a safe directory segment.
func SlugifySegment(value string) string {
	cleaned := strings.Trim(slugSafeRe.ReplaceAllString(strings.TrimSpace(value), "-"), "-.")
	if cleaned == "" {
		return "worktree"
	}
	return cleaned
}

// EncodeCursor encodes ordered pagination tuple components as URL-safe Base64.
func EncodeCursor(parts ...string) string {
	return base64.URLEncoding.EncodeToString([]byte(strings.Join(parts, "|")))
}

// DecodeCursorParts strictly decodes a URL-safe Base64 pagination cursor.
func DecodeCursorParts(cursor string, expectedCount int) ([]string, error) {
	if cursor == "" {
		return nil, nil
	}
	if len(cursor) > 512 {
		return nil, errno.InvalidRequest.WithMessage("Invalid cursor")
	}
	decoded, err := base64.URLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, errno.InvalidRequest.WithMessage("Invalid cursor")
	}
	parts := strings.Split(string(decoded), "|")
	if len(parts) != expectedCount {
		return nil, errno.InvalidRequest.WithMessage("Invalid cursor")
	}
	return parts, nil
}

// DetectGitMarker inspects dirPath via Go 1.25 os.Root + Lstat to detect a
// `.git` directory (regular repository) or `.git` file starting with `gitdir:`
// (linked worktree / submodule).
func DetectGitMarker(dirPath string) (isGitRepo bool, isWorktree bool) {
	root, err := OpenDirRoot(dirPath)
	if err != nil {
		return false, false
	}
	defer func() { _ = root.Close() }()

	fi, err := root.Lstat(".git")
	if err != nil {
		return false, false
	}
	if fi.IsDir() {
		return true, false
	}
	if !fi.Mode().IsRegular() {
		return false, false
	}
	f, err := root.Open(".git")
	if err != nil {
		return false, false
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, 256)
	n, _ := f.Read(buf)
	trimmed := strings.TrimSpace(strings.ToLower(string(buf[:n])))
	if strings.HasPrefix(trimmed, "gitdir:") {
		return true, true
	}
	return false, false
}

// FormatUTCNow returns the current UTC timestamp formatted with millisecond
// precision matching SQLite ISO-8601 columns.
func FormatUTCNow() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
}

// NormalizeUTCISO normalizes RFC3339 / ISO8601 timestamps to UTC millisecond ISO8601.
func NormalizeUTCISO(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return FormatUTCNow()
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.999999",
		"2006-01-02T15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, trimmed); err == nil {
			return t.UTC().Format("2006-01-02T15:04:05.000Z")
		}
	}
	return FormatUTCNow()
}
