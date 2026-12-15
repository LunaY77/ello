package permission

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

var safeGitGlobalBoolFlags = map[string]struct{}{
	"-P":                  {},
	"--no-pager":          {},
	"--literal-pathspecs": {},
	"--glob-pathspecs":    {},
	"--noglob-pathspecs":  {},
	"--icase-pathspecs":   {},
	"--no-optional-locks": {},
}

var dangerousGitSubcommandFlags = map[string]struct{}{
	"--output":   {},
	"--ext-diff": {},
	"--textconv": {},
	"--exec":     {},
}

var safeGitSubcommands = map[string]struct{}{
	"status":       {},
	"diff":         {},
	"log":          {},
	"show":         {},
	"rev-parse":    {},
	"rev-list":     {},
	"ls-files":     {},
	"ls-tree":      {},
	"grep":         {},
	"blame":        {},
	"shortlog":     {},
	"describe":     {},
	"check-ignore": {},
	"merge-base":   {},
	"name-rev":     {},
}

var safeGitBranchFlags = map[string]struct{}{
	"-a":             {},
	"--all":          {},
	"-r":             {},
	"--remotes":      {},
	"-v":             {},
	"-vv":            {},
	"--verbose":      {},
	"--list":         {},
	"--show-current": {},
	"--merged":       {},
	"--no-merged":    {},
	"--contains":     {},
	"--no-contains":  {},
}

var safeElloHostSubcommands = map[string]struct{}{
	"memory":   {},
	"ask":      {},
	"mail":     {},
	"swarm":    {},
	"items":    {},
	"worktree": {},
	"bot":      {},
}

var safeElloMemoryActions = map[string]struct{}{
	"search": {},
	"read":   {},
	"write":  {},
	"--help": {},
	"-h":     {},
}

var safeElloBotActions = map[string]struct{}{
	"create": {},
	"--help": {},
	"-h":     {},
}

var dangerousElloFlags = map[string]struct{}{
	"-o":           {},
	"-f":           {},
	"--output":     {},
	"--file":       {},
	"--config":     {},
	"--env":        {},
	"--exec":       {},
	"--shell":      {},
	"--eval":       {},
	"--cmd":        {},
	"--command":    {},
	"--bridge-url": {},
	"--token":      {},
	"--run-token":  {},
	"--api-token":  {},
}

func scanGitGlobalFlags(args []string) (idx int, ok bool, reason string) {
	for idx < len(args) && strings.HasPrefix(args[idx], "-") {
		flag := args[idx]
		if flag == "--version" || flag == "--help" {
			return -1, true, ""
		}
		if _, safe := safeGitGlobalBoolFlags[flag]; safe {
			idx++
			continue
		}
		if flag == "-C" {
			if idx+1 >= len(args) {
				return idx, false, "Git '-C' option missing path argument."
			}
			idx += 2
			continue
		}
		if strings.HasPrefix(flag, "-C") && len(flag) > 2 {
			idx++
			continue
		}
		return idx, false, fmt.Sprintf("Git global flag '%s' requires L2 approval.", flag)
	}
	return idx, true, ""
}

func checkGitBranchArgs(rest []string) (bool, string) {
	for _, arg := range rest {
		if strings.HasPrefix(arg, "--sort=") || strings.HasPrefix(arg, "--format=") {
			continue
		}
		if _, ok := safeGitBranchFlags[arg]; ok {
			continue
		}
		return false, fmt.Sprintf("Git branch argument '%s' may mutate branches and requires L2 approval.", arg)
	}
	return true, ""
}

func checkGitSubcommand(sub string, rest []string) (bool, string) {
	if _, ok := safeGitSubcommands[sub]; ok {
		return true, ""
	}
	switch sub {
	case "branch":
		return checkGitBranchArgs(rest)
	case "tag":
		for _, arg := range rest {
			if arg != "-l" && arg != "--list" && !strings.HasPrefix(arg, "--sort=") {
				return false, "Mutating git tag command requires L2 approval."
			}
		}
		return true, ""
	case "stash":
		if len(rest) > 0 && (rest[0] == "list" || rest[0] == "show") {
			return true, ""
		}
		return false, "Mutating git stash requires L2."
	case "remote":
		if len(rest) == 0 || rest[0] == "-v" || rest[0] == "--verbose" || rest[0] == "show" || rest[0] == "get-url" {
			return true, ""
		}
		return false, "Mutating git remote command requires L2 approval."
	default:
		return false, fmt.Sprintf("Git subcommand '%s' requires L2 approval.", sub)
	}
}

// IsSafeGitCommand checks whether a git invocation uses only allowlisted
// read-only global flags, subcommands, and non-mutating subcommand options.
func IsSafeGitCommand(args []string) (bool, string) {
	idx, ok, reason := scanGitGlobalFlags(args)
	if !ok {
		return false, reason
	}
	if idx == -1 {
		return true, ""
	}
	if idx >= len(args) {
		return false, "Bare git invocation requires L2 approval."
	}
	sub := args[idx]
	rest := args[idx+1:]
	for _, arg := range rest {
		flagName, _, _ := strings.Cut(arg, "=")
		if _, bad := dangerousGitSubcommandFlags[flagName]; bad {
			return false, fmt.Sprintf(
				"Git flag '%s' may write files or execute external commands and requires L2 approval.",
				arg,
			)
		}
	}
	return checkGitSubcommand(sub, rest)
}

func trustedHostElloPaths(policy *Policy) map[string]struct{} {
	candidates := make(map[string]struct{}, 8)
	binNames := []string{"ello"}
	if runtime.GOOS == "windows" {
		binNames = []string{"ello", "ello.exe", "ello.cmd"}
	}
	if exePath, err := os.Executable(); err == nil && exePath != "" {
		dir := filepath.Dir(realpathClean(exePath))
		for _, name := range binNames {
			candidates[normCasePath(realpathClean(filepath.Join(dir, name)))] = struct{}{}
		}
	}
	if whichEllo, err := exec.LookPath("ello"); err == nil && whichEllo != "" {
		candidates[normCasePath(realpathClean(whichEllo))] = struct{}{}
	}
	if policy != nil && strings.TrimSpace(policy.ElloHome) != "" {
		homeBin := filepath.Join(expandHome(stripWindowsExtendedPrefix(policy.ElloHome)), "run", "bin")
		for _, name := range binNames {
			candidates[normCasePath(realpathClean(filepath.Join(homeBin, name)))] = struct{}{}
		}
	}
	return candidates
}

func isControlledElloExecutable(rawArgv0 string, policy *Policy) bool {
	if rawArgv0 == "" {
		return false
	}
	allowed := map[string]struct{}{"ello": {}}
	normBare := rawArgv0
	if runtime.GOOS == "windows" {
		allowed["ello.exe"] = struct{}{}
		allowed["ello.cmd"] = struct{}{}
		normBare = strings.ToLower(rawArgv0)
	}
	if _, ok := allowed[normBare]; ok {
		return true
	}
	if !strings.ContainsAny(rawArgv0, `/\`) || !isAbsCrossPlatform(rawArgv0) {
		return false
	}
	base := filepath.Base(strings.ReplaceAll(rawArgv0, `\`, "/"))
	if runtime.GOOS == "windows" {
		base = strings.ToLower(base)
	}
	if _, ok := allowed[base]; !ok {
		return false
	}
	_, trusted := trustedHostElloPaths(policy)[normCasePath(realpathClean(rawArgv0))]
	return trusted
}

func hasDangerousElloFlag(args []string) bool {
	for _, arg := range args {
		flagName, _, _ := strings.Cut(arg, "=")
		if _, bad := dangerousElloFlags[flagName]; bad {
			return true
		}
		if len(arg) > 2 && arg[0] == '-' && !strings.HasPrefix(arg, "--") && (arg[1] == 'o' || arg[1] == 'f') {
			return true
		}
	}
	return false
}

// IsSafeElloHostPrimitive reports whether the parsed AST is a single strictly
// controlled built-in "ello memory|ask|mail|swarm|items|worktree|bot" command
// eligible for L0 automatic allow.
func IsSafeElloHostPrimitive(cmds []ParsedCommand, ops []string, hasSubshell bool, policy *Policy) bool {
	if len(cmds) != 1 || len(ops) > 0 || hasSubshell {
		return false
	}
	cmd := cmds[0]
	if cmd.InSubshell || len(cmd.EnvAssignments) > 0 || len(cmd.Redirections) > 0 ||
		cmd.HasCmdSub || cmd.HasVarExp || cmd.HasProcSub || len(cmd.EmbeddedSnippets) > 0 {
		return false
	}
	if len(cmd.Argv) < 2 || !isControlledElloExecutable(cmd.Argv[0], policy) {
		return false
	}
	sub := cmd.Argv[1]
	if _, ok := safeElloHostSubcommands[sub]; !ok {
		return false
	}
	rest := cmd.Argv[2:]
	if sub == "memory" {
		if len(rest) == 0 {
			return false
		}
		if _, ok := safeElloMemoryActions[rest[0]]; !ok {
			return false
		}
	}
	if sub == "bot" {
		if len(rest) == 0 {
			return false
		}
		if _, ok := safeElloBotActions[rest[0]]; !ok {
			return false
		}
	}
	return !hasDangerousElloFlag(rest)
}
