package hostbridge

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

var (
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

	forbiddenGitFlags = []string{
		"-c",
		"--config-env",
		"--exec-path",
		"--upload-pack",
		"--receive-pack",
		"--ext-diff",
		"--git-dir",
		"--work-tree",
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
