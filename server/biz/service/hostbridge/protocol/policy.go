package protocol

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

var (
	safeHostIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

	allowedGitActions = map[string]struct{}{
		"status":    {},
		"diff":      {},
		"log":       {},
		"branch":    {},
		"rev-parse": {},
		"show":      {},
	}

	allowedDockerActions = map[string]struct{}{
		"ps":      {},
		"images":  {},
		"logs":    {},
		"inspect": {},
		"compose": {},
		"exec":    {},
		"version": {},
	}

	allowedLocalFSActions = map[string]struct{}{
		"stat": {},
		"list": {},
		"read": {},
	}

	// forbiddenGitFlags blocks git options that execute arbitrary external helpers,
	// override repository roots, or write arbitrary files via diff/show output flags.
	forbiddenGitFlags = []string{
		"-c",
		"--config-env",
		"--exec-path",
		"--upload-pack",
		"--receive-pack",
		"--ext-diff",
		"--git-dir",
		"--work-tree",
		"--output",
		"--textconv",
	}

	forbiddenDockerFlags = []string{
		"-H",
		"--host",
		"--context",
	}

	forbiddenRestrictedEnvPrefixes = []string{
		"GIT_",
		"DOCKER_",
		"LD_",
		"DYLD_",
		"PYTHON",
	}
)

// CommandSpec represents a validated execution specification built from
// ExecStartParams. Non-shell capabilities always resolve to explicit Argv
// without invoking a command shell.
type CommandSpec struct {
	Argv         []string
	ShellCommand string
}

// ValidateExecPolicy enforces capability allowlists, subcommand restrictions,
// dangerous CLI flag blocks, and high-risk environment variable blocks on both
// the server (before dispatch) and the execution node (before spawning).
func ValidateExecPolicy(params ExecStartParams) error {
	if err := params.Validate(); err != nil {
		return err
	}
	if err := validateEnvOverrides(params.Capability, params.EnvOverrides); err != nil {
		return err
	}
	switch params.Capability {
	case CapabilityLocalFS:
		return validateLocalFSParams(params)
	case CapabilityLinuxShell, CapabilityLocalGit, CapabilityDockerOps:
		_, err := BuildCommandSpec(params)
		return err
	default:
		return fmt.Errorf("remote execution is not supported for capability %q", params.Capability)
	}
}

// BuildCommandSpec validates and constructs the concrete process invocation for
// subprocess capabilities. Only linux_shell may execute a shell command string.
func BuildCommandSpec(params ExecStartParams) (CommandSpec, error) {
	if err := validateEnvOverrides(params.Capability, params.EnvOverrides); err != nil {
		return CommandSpec{}, err
	}
	switch params.Capability {
	case CapabilityLinuxShell:
		if len(params.Args.Argv) > 0 {
			return CommandSpec{Argv: append([]string(nil), params.Args.Argv...)}, nil
		}
		if strings.TrimSpace(params.Args.Command) != "" {
			return CommandSpec{ShellCommand: params.Args.Command}, nil
		}
		return CommandSpec{}, errors.New("linux_shell requires non-empty args.command or args.argv")
	case CapabilityLocalGit:
		argv, err := buildToolArgv("git", allowedGitActions, forbiddenGitFlags, params)
		if err != nil {
			return CommandSpec{}, err
		}
		return CommandSpec{Argv: argv}, nil
	case CapabilityDockerOps:
		argv, err := buildToolArgv("docker", allowedDockerActions, forbiddenDockerFlags, params)
		if err != nil {
			return CommandSpec{}, err
		}
		return CommandSpec{Argv: argv}, nil
	default:
		return CommandSpec{}, fmt.Errorf("subprocess execution is not supported for capability %q", params.Capability)
	}
}

// ValidateSafeHostID verifies that hostID is a safe single-segment cross-platform
// identifier free of path traversal, Windows extended prefixes, ADS, trailing
// dots/spaces, and reserved Windows device names.
func ValidateSafeHostID(hostID string) (string, error) {
	if hostID == "" || hostID != strings.TrimSpace(hostID) {
		return "", errno.InvalidRequest.WithMessage("Invalid host_id format.")
	}
	if safefs.HasExtendedOrNTPrefix(hostID) || strings.HasPrefix(hostID, "/") || strings.HasPrefix(hostID, `\`) {
		return "", errno.InvalidRequest.WithMessage("Invalid host_id format.")
	}
	if strings.Contains(hostID, "..") || strings.ContainsAny(hostID, `/\:`+"\x00") {
		return "", errno.InvalidRequest.WithMessage("Invalid host_id format.")
	}
	if safefs.HasTrailingDotOrSpace(hostID) || !safeHostIDPattern.MatchString(hostID) {
		return "", errno.InvalidRequest.WithMessage("Invalid host_id format.")
	}
	if safefs.IsWindowsReservedDeviceName(hostID) {
		return "", errno.InvalidRequest.WithMessage("Invalid host_id format.")
	}
	return hostID, nil
}

// ValidatePathSyntax delegates raw Windows/POSIX path smuggling checks to
// server/pkg/safefs and normalizes failures into errno.WorkspaceInvalidPath.
func ValidatePathSyntax(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if err := safefs.RejectForbiddenRawSyntax(raw); err != nil {
		return errno.WorkspaceInvalidPath.WithMessage(err.Error())
	}
	if trimmed != raw {
		if err := safefs.RejectForbiddenRawSyntax(trimmed); err != nil {
			return errno.WorkspaceInvalidPath.WithMessage(err.Error())
		}
	}
	remainder := stripOptionalDrivePrefix(raw)
	for _, seg := range strings.Split(strings.ReplaceAll(remainder, `\`, "/"), "/") {
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		if safefs.HasTrailingDotOrSpace(seg) {
			return errno.WorkspaceInvalidPath.WithMessage("Path segment with trailing dot or space is forbidden.")
		}
		if safefs.IsWindowsReservedDeviceName(seg) {
			return errno.WorkspaceInvalidPath.WithMessage("Windows reserved device name is forbidden in path.")
		}
	}
	return nil
}

// AssertNoReparseChain walks targetPath and every ancestor up to stopAt (or the
// filesystem root when stopAt is empty) using server/pkg/safefs reparse checks,
// rejecting both active and dangling symlinks or Windows NTFS Directory Junctions
// without calling filepath.EvalSymlinks first.
func AssertNoReparseChain(targetPath, stopAt string) error {
	cur := filepath.Clean(targetPath)
	cleanStop := ""
	if stopAt != "" {
		cleanStop = filepath.Clean(stopAt)
	}
	for cur != "" && cur != "." {
		if shouldStopAncestorWalk(cur) {
			break
		}
		isLink, err := safefs.IsSymlinkOrReparsePoint(cur)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("inspect path %s: %w", cur, err)
			}
		} else if isLink {
			return errno.WorkspaceInvalidPath.WithMessage("Symlink or NTFS junction is forbidden in path.")
		}
		if cleanStop != "" && PathsEqual(cur, cleanStop) {
			break
		}
		next := filepath.Dir(cur)
		if next == cur {
			break
		}
		cur = next
	}
	return nil
}

// ValidateFSPath validates rawPath syntax, checks the target and ancestor chain
// for symlinks and NTFS Junctions (even when workspaceRoot is empty), and
// enforces containment inside workspaceRoot when configured.
func ValidateFSPath(rawPath, workspaceRoot string) (string, error) {
	if err := ValidatePathSyntax(rawPath); err != nil {
		return "", err
	}
	if workspaceRoot == "" {
		absPath, err := filepath.Abs(rawPath)
		if err != nil {
			return "", errno.WorkspaceInvalidPath.WithCause(err)
		}
		cleanTarget := filepath.Clean(absPath)
		if err := AssertNoReparseChain(cleanTarget, ""); err != nil {
			return "", err
		}
		return cleanTarget, nil
	}

	if err := ValidatePathSyntax(workspaceRoot); err != nil {
		return "", err
	}
	absRoot, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return "", errno.WorkspaceInvalidPath.WithCause(err)
	}
	cleanRoot := filepath.Clean(absRoot)
	if err := AssertNoReparseChain(cleanRoot, ""); err != nil {
		return "", err
	}

	candidate := rawPath
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(cleanRoot, candidate)
	}
	cleanCandidate := filepath.Clean(candidate)
	if !IsWithinRoot(cleanRoot, cleanCandidate) {
		return "", errno.WorkspacePathForbidden.WithMessage("Path escapes configured workspace root.")
	}
	if err := AssertNoReparseChain(cleanCandidate, cleanRoot); err != nil {
		return "", err
	}
	return cleanCandidate, nil
}

// PathsEqual compares two clean filesystem paths using platform case sensitivity.
func PathsEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// IsWithinRoot reports whether target is equal to or strictly nested under root.
func IsWithinRoot(root, target string) bool {
	rNorm := root
	tNorm := target
	if runtime.GOOS == "windows" {
		rNorm = strings.ToLower(rNorm)
		tNorm = strings.ToLower(tNorm)
	}
	rel, err := filepath.Rel(rNorm, tNorm)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func validateLocalFSParams(params ExecStartParams) error {
	if _, ok := allowedLocalFSActions[params.Action]; !ok {
		return fmt.Errorf("unsupported local_fs action %q", params.Action)
	}
	if strings.TrimSpace(params.Args.Path) == "" {
		return errors.New("local_fs requires non-empty args.path")
	}
	if len(params.Args.Argv) > 0 || strings.TrimSpace(params.Args.Command) != "" {
		return errors.New("local_fs does not accept argv or shell command arguments")
	}
	return ValidatePathSyntax(params.Args.Path)
}

func validateEnvOverrides(capName Capability, env map[string]string) error {
	if len(env) == 0 {
		return nil
	}
	for k, v := range env {
		if strings.TrimSpace(k) == "" || strings.ContainsRune(k, '\x00') || strings.ContainsRune(v, '\x00') {
			return errors.New("env_overrides contains empty key or NUL byte")
		}
		if capName == CapabilityLinuxShell {
			continue
		}
		upper := strings.ToUpper(strings.TrimSpace(k))
		if upper == "PATH" {
			return fmt.Errorf("env override %q is forbidden for capability %q", k, capName)
		}
		for _, prefix := range forbiddenRestrictedEnvPrefixes {
			if strings.HasPrefix(upper, prefix) {
				return fmt.Errorf("env override %q is forbidden for capability %q", k, capName)
			}
		}
	}
	return nil
}

func buildToolArgv(
	binary string,
	allowedActions map[string]struct{},
	forbiddenFlags []string,
	params ExecStartParams,
) ([]string, error) {
	if strings.TrimSpace(params.Args.Command) != "" {
		return nil, fmt.Errorf("%s does not permit shell command strings", params.Capability)
	}
	var tail []string
	if len(params.Args.Argv) > 0 {
		tail = stripLeadingBinary(binary, params.Args.Argv)
		if len(tail) == 0 {
			return nil, fmt.Errorf("%s args.argv must specify an allowed subcommand", params.Capability)
		}
	} else {
		tail = make([]string, 0, 1+len(params.Args.ExtraArgs))
		tail = append(tail, params.Action)
		tail = append(tail, params.Args.ExtraArgs...)
	}

	subcommand := tail[0]
	if _, ok := allowedActions[subcommand]; !ok {
		return nil, fmt.Errorf("%s subcommand %q is not in allowed_actions", params.Capability, subcommand)
	}
	for _, arg := range tail {
		if strings.ContainsRune(arg, '\x00') {
			return nil, fmt.Errorf("%s argument contains NUL byte", params.Capability)
		}
		if flag, blocked := matchForbiddenFlag(arg, forbiddenFlags); blocked {
			return nil, fmt.Errorf("%s forbids dangerous flag %q", params.Capability, flag)
		}
	}

	out := make([]string, 0, 1+len(tail))
	out = append(out, binary)
	out = append(out, tail...)
	return out, nil
}

func stripLeadingBinary(binary string, argv []string) []string {
	if len(argv) == 0 {
		return nil
	}
	first := strings.TrimSpace(argv[0])
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(first, `\`, "/")))
	if base == binary || base == binary+".exe" {
		return argv[1:]
	}
	return argv
}

func matchForbiddenFlag(arg string, forbidden []string) (string, bool) {
	trimmed := strings.TrimSpace(arg)
	if trimmed == "" {
		return "", false
	}
	lower := strings.ToLower(trimmed)
	for _, flag := range forbidden {
		if strings.HasPrefix(flag, "--") {
			lowerFlag := strings.ToLower(flag)
			if lower == lowerFlag || strings.HasPrefix(lower, lowerFlag+"=") {
				return flag, true
			}
			continue
		}
		// Short flags such as -c or -H may appear as exact tokens, "-c=...",
		// or attached short values like "-ccore.sshCommand=..." or "-Htcp://...".
		if trimmed == flag || strings.HasPrefix(trimmed, flag+"=") || strings.HasPrefix(trimmed, flag) {
			return flag, true
		}
	}
	return "", false
}

func stripOptionalDrivePrefix(raw string) string {
	if len(raw) >= 3 && safefs.IsASCIIAlpha(raw[0]) && raw[1] == ':' && (raw[2] == '\\' || raw[2] == '/') {
		return raw[2:]
	}
	return raw
}

func shouldStopAncestorWalk(cur string) bool {
	if runtime.GOOS == "windows" {
		return false
	}
	// macOS places user directories under system symlinks /var -> /private/var,
	// /tmp -> /private/tmp, and /etc -> /private/etc.
	return cur == "/var" || cur == "/tmp" || cur == "/etc"
}
