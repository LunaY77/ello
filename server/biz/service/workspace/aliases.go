package workspace

import (
	"context"
	"os"
	"time"

	wsgit "github.com/LunaY77/ello/server/biz/service/workspace/git"
	wsprs "github.com/LunaY77/ello/server/biz/service/workspace/prs"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

// MaxDiffFileBytes caps individual file diffs before marking truncated=true.
const MaxDiffFileBytes = wsgit.MaxDiffFileBytes

// Transition aliases re-exporting workspace/git and workspace/prs symbols so
// external wiring packages (e.g. biz/app) and cross-domain tests continue to
// compile without edits while the workspace sub-packages are adopted.

type (
	// GitRunner executes serialized git subprocesses with sanitized env.
	GitRunner = wsgit.Runner
	// CommandResult captures git subprocess stdout, stderr, and exit status.
	CommandResult = wsgit.CommandResult
	// SubprocessRunner injects a subprocess executor for GitRunner / PrService.
	SubprocessRunner = wsgit.SubprocessRunner
	// GitOperations implements read/write Git workflows bound to worktrees.
	GitOperations = wsgit.Operations
	// DiffQueryInput holds validated parameters for 5-dimension diff queries.
	DiffQueryInput = wsgit.DiffQueryInput
	// GitCommitInput carries validated commit parameters.
	GitCommitInput = wsgit.CommitInput
	// GitMergeInput carries validated merge parameters.
	GitMergeInput = wsgit.MergeInput
	// GitPushInput carries validated push parameters.
	GitPushInput = wsgit.PushInput
	// CommitDraftGenerator synthesizes draft commit messages from diffs.
	CommitDraftGenerator = wsgit.CommitDraftGenerator

	// PrService caches and queries pull requests via gh / glab CLIs.
	PrService = wsprs.Service
	// PrServiceConfig configures PrService.
	PrServiceConfig = wsprs.Config
)

// NewGitRunner constructs a workspace/git subprocess runner.
func NewGitRunner(runner SubprocessRunner) *GitRunner {
	return wsgit.NewRunner(runner)
}

// NewPrService constructs a workspace/prs PR discovery service.
func NewPrService(cfg PrServiceConfig) *PrService {
	return wsprs.NewService(cfg)
}

// CanonicalizePath normalizes and resolves symlinks on path via safefs.
func CanonicalizePath(raw string) (string, error) {
	return wsgit.CanonicalizePath(raw)
}

// StripWindowsExtendedPrefix removes Windows \\?\, \\.\, and \\?\UNC\ prefixes.
func StripWindowsExtendedPrefix(raw string) string {
	return wsgit.StripWindowsExtendedPrefix(raw)
}

// OpenDirRoot opens a Go 1.25 os.Root containment handle on dir.
func OpenDirRoot(dir string) (*os.Root, error) {
	return wsgit.OpenDirRoot(dir)
}

// IsSymlinkOrReparsePoint checks whether path is a symlink or Windows reparse point.
func IsSymlinkOrReparsePoint(path string) (bool, error) {
	return safefs.IsSymlinkOrReparsePoint(path)
}

// ResolveBrowsePath validates a directory browser path against allowed roots.
func ResolveBrowsePath(rawPath string, allowedRoots []string) (string, error) {
	return wsgit.ResolveBrowsePath(rawPath, allowedRoots)
}

// ResolveContainedPath resolves a relative path inside rootDir.
func ResolveContainedPath(rootDir, relPath, field string) (string, error) {
	return wsgit.ResolveContainedPath(rootDir, relPath, field)
}

// ResolveContainedPathStrict resolves a relative path inside rootDir with L3 hard-block errors.
func ResolveContainedPathStrict(rootDir, relPath string) (string, error) {
	return wsgit.ResolveContainedPathStrict(rootDir, relPath)
}

// RejectNullBytes returns an error when s contains embedded NUL bytes.
func RejectNullBytes(s, field string) error {
	return wsgit.RejectNullBytes(s, field)
}

// ValidateGitPathspec validates a relative Git pathspec.
func ValidateGitPathspec(raw, field string) (string, error) {
	return wsgit.ValidateGitPathspec(raw, field)
}

// ValidateGitRefArg validates a Git branch, tag, or commit ref argument.
func ValidateGitRefArg(raw, field string) (string, error) {
	return wsgit.ValidateGitRefArg(raw, field)
}

// ValidateAndNormalizePatch validates and normalizes a unified diff patch.
func ValidateAndNormalizePatch(worktreeDir, rawPatch string) ([]byte, error) {
	return wsgit.ValidateAndNormalizePatch(worktreeDir, rawPatch)
}

// RedactURLCredentialsInText strips embedded credentials from URLs in text.
func RedactURLCredentialsInText(text string) string {
	return wsgit.RedactURLCredentialsInText(text)
}

// BuildSafeSubprocessEnv builds a sanitized subprocess environment.
func BuildSafeSubprocessEnv(extra map[string]string) []string {
	return wsgit.BuildSafeSubprocessEnv(extra)
}

// DefaultSubprocessRunner executes an external command with bounded timeout and sanitized env.
func DefaultSubprocessRunner(
	ctx context.Context,
	argv []string,
	cwd string,
	envExtra map[string]string,
	stdinData []byte,
	timeout time.Duration,
) (CommandResult, error) {
	return wsgit.DefaultSubprocessRunner(ctx, argv, cwd, envExtra, stdinData, timeout)
}

// ParseUnifiedDiffHunks parses unified diff output into per-file hunk maps.
func ParseUnifiedDiffHunks(rawDiff string) map[string]wsgit.ParsedFileHunks {
	return wsgit.ParseUnifiedDiffHunks(rawDiff)
}

func buildClassifiedGitErr(stderr string, args []string, exitCode int) errno.ErrNo {
	return wsgit.BuildClassifiedGitErr(stderr, args, exitCode)
}
