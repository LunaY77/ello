package shell

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/LunaY77/ello/server/pkg/safefs"
)

var windowsExeSuffixes = []string{".exe", ".cmd", ".bat", ".com"}

// WrapperExecutables lists shells and execution wrappers that can delegate to
// arbitrary nested commands and therefore always require L2 approval plus
// recursive L3 scanning.
var WrapperExecutables = map[string]struct{}{
	"sh": {}, "bash": {}, "zsh": {}, "dash": {}, "fish": {}, "ksh": {},
	"csh": {}, "tcsh": {}, "cmd": {}, "powershell": {}, "pwsh": {},
	"eval": {}, "exec": {}, "source": {}, ".": {}, "env": {}, "xargs": {},
	"command": {}, "builtin": {}, "nohup": {}, "sudo": {}, "su": {},
	"doas": {}, "time": {}, "nice": {}, "timeout": {}, "stdbuf": {}, "ionice": {},
}

// L3 hard-blocked credential, password manager, keychain, and OS privacy CLIs
// enforced across controlled permission modes (ask / accept_edits / smart_auto).
var (
	l3CLIExecutables = map[string]struct{}{
		"tccutil":       {},
		"keepassxc-cli": {},
		"secret-tool":   {},
		"kwallet-query": {},
	}
	l3SecuritySubcommands = map[string]struct{}{
		"find-generic-password":    {},
		"find-internet-password":   {},
		"dump-keychain":            {},
		"export":                   {},
		"delete-generic-password":  {},
		"delete-internet-password": {},
		"unlock-keychain":          {},
		"show-keychain-info":       {},
	}
	l3VaultCLIs = map[string]map[string]struct{}{
		"op": {"item": {}, "read": {}, "inject": {}, "run": {}, "signin": {}, "vault": {}, "document": {}},
		"bw": {"get": {}, "list": {}, "unlock": {}, "export": {}, "encode": {}, "sync": {}},
	}
)

// L1 allowlisted read-only and local verification executables.
var (
	safeReadonlyExecutables = map[string]struct{}{
		"ls": {}, "pwd": {}, "wc": {}, "head": {}, "tail": {}, "cat": {}, "nl": {},
		"stat": {}, "file": {}, "which": {}, "type": {}, "dirname": {}, "basename": {},
		"realpath": {}, "readlink": {}, "uname": {}, "id": {}, "whoami": {}, "echo": {},
		"printf": {}, "true": {}, "false": {}, "test": {}, "[": {}, "grep": {},
		"egrep": {}, "fgrep": {}, "ag": {}, "diff": {}, "cmp": {}, "comm": {},
		"uniq": {}, "cut": {}, "tr": {}, "jq": {}, "du": {}, "df": {}, "ps": {},
		"pytest": {}, "pyright": {}, "mypy": {}, "tsc": {}, "vitest": {}, "jest": {},
	}
	dangerousRGFlags   = map[string]struct{}{"--pre": {}, "--pre-glob": {}}
	dangerousFDFlags   = map[string]struct{}{"-x": {}, "-X": {}, "--exec": {}, "--exec-batch": {}}
	dangerousFindFlags = map[string]struct{}{
		"-exec": {}, "-execdir": {}, "-ok": {}, "-okdir": {},
		"-delete": {}, "-fls": {}, "-fprint": {}, "-fprint0": {}, "-fprintf": {},
	}
	safeCargoSubs = map[string]struct{}{"test": {}, "check": {}, "clippy": {}, "metadata": {}, "--version": {}}
	safeGoSubs    = map[string]struct{}{"test": {}, "vet": {}, "version": {}, "list": {}}
	safeJSPkgSubs = map[string]struct{}{"test": {}, "list": {}, "--version": {}}
	safeJSRunSubs = map[string]struct{}{"test": {}, "lint": {}, "typecheck": {}, "check": {}}
)

// Git L1 allowlist tables: only strictly read-only global flags, subcommands,
// and non-mutating flags pass L1; flags capable of writing files or spawning
// external helpers (--output, --ext-diff, --textconv, --exec) escalate to L2.
var (
	safeGitGlobalBoolFlags = map[string]struct{}{
		"-P":                  {},
		"--no-pager":          {},
		"--literal-pathspecs": {},
		"--glob-pathspecs":    {},
		"--noglob-pathspecs":  {},
		"--icase-pathspecs":   {},
		"--no-optional-locks": {},
	}
	dangerousGitSubcommandFlags = map[string]struct{}{
		"--output":   {},
		"--ext-diff": {},
		"--textconv": {},
		"--exec":     {},
	}
	safeGitSubcommands = map[string]struct{}{
		"status": {}, "diff": {}, "log": {}, "show": {}, "rev-parse": {},
		"rev-list": {}, "ls-files": {}, "ls-tree": {}, "grep": {}, "blame": {},
		"shortlog": {}, "describe": {}, "check-ignore": {}, "merge-base": {},
		"name-rev": {},
	}
	safeGitBranchFlags = map[string]struct{}{
		"-a": {}, "--all": {}, "-r": {}, "--remotes": {}, "-v": {}, "-vv": {},
		"--verbose": {}, "--list": {}, "--show-current": {}, "--merged": {},
		"--no-merged": {}, "--contains": {}, "--no-contains": {},
	}
)

// Ello host primitive L0 allowlist: each top-level subcommand explicitly pins
// its safe secondary actions so mutating/destructive operations (e.g.
// `ello worktree remove --force`) and cross-host remote routing (`--on <host>`)
// never receive L0 automatic allow and instead escalate to L2.
var (
	safeElloSubcommandActions = map[string]map[string]struct{}{
		"memory":   {"search": {}, "read": {}, "write": {}, "--help": {}, "-h": {}},
		"bot":      {"create": {}, "--help": {}, "-h": {}},
		"worktree": {"list": {}, "--help": {}, "-h": {}},
		"swarm":    {"status": {}, "--help": {}, "-h": {}},
		"items":    {"list": {}, "show": {}, "--help": {}, "-h": {}},
		"mail":     {"inbox": {}, "--help": {}, "-h": {}},
	}
	safeElloAskValueFlags = map[string]struct{}{
		"-q":            {},
		"--question":    {},
		"--option":      {},
		"--recommended": {},
		"--note":        {},
		"--item":        {},
		"--timeout":     {},
	}
	safeElloAskListValueFlags = map[string]struct{}{
		"--state":  {},
		"--limit":  {},
		"--cursor": {},
	}
	safeElloAskBoolFlags = map[string]struct{}{
		"--wait": {},
		"--json": {},
		"--text": {},
		"--help": {},
		"-h":     {},
	}
	dangerousElloFlags = map[string]struct{}{
		"-o": {}, "-f": {}, "--on": {}, "--output": {}, "--file": {},
		"--config": {}, "--env": {}, "--exec": {}, "--shell": {}, "--eval": {},
		"--cmd": {}, "--command": {}, "--bridge-url": {}, "--token": {},
		"--run-token": {}, "--api-token": {},
	}
)

// NormalizeExecutableName extracts the executable basename and normalizes
// Windows .exe/.cmd/.bat/.com suffixes and casing across platforms.
func NormalizeExecutableName(rawArgv0 string, windowsMode ...bool) string {
	slash := strings.ReplaceAll(rawArgv0, `\`, "/")
	base := slash
	if idx := strings.LastIndexByte(slash, '/'); idx >= 0 {
		base = slash[idx+1:]
	}
	lower := strings.ToLower(base)
	for _, suffix := range windowsExeSuffixes {
		if strings.HasSuffix(lower, suffix) && len(lower) > len(suffix) {
			return lower[:len(lower)-len(suffix)]
		}
	}
	win := runtime.GOOS == "windows"
	if len(windowsMode) > 0 {
		win = windowsMode[0]
	}
	if win {
		return lower
	}
	return base
}

// IsL3Command blocks password manager, keychain, and OS privacy database CLIs
// after normalizing Windows casing and executable suffixes, scanning past
// leading flags (e.g. `op --format json item get secret`) so flag ordering
// cannot evade subcommand matching.
func IsL3Command(exe string, args []string) (string, bool) {
	normExe := NormalizeExecutableName(exe, true)
	if _, ok := l3CLIExecutables[normExe]; ok {
		return fmt.Sprintf("Hard-blocked L3 credential/privacy CLI '%s'.", normExe), true
	}
	if normExe == "security" {
		if sub, hit := findBlockedSubcommand(args, l3SecuritySubcommands); hit {
			return fmt.Sprintf("Hard-blocked L3 macOS Keychain command 'security %s'.", sub), true
		}
	}
	if subs, ok := l3VaultCLIs[normExe]; ok {
		if sub, hit := findBlockedSubcommand(args, subs); hit {
			return fmt.Sprintf("Hard-blocked L3 password manager CLI '%s %s'.", normExe, sub), true
		}
	}
	if normExe == "rg" {
		for _, pre := range extractRGPreExecutables(args) {
			if reason, hit := isL3PreprocessorExecutable(pre); hit {
				return reason, true
			}
		}
	}
	return "", false
}

func findBlockedSubcommand(args []string, blocked map[string]struct{}) (string, bool) {
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		sub := strings.ToLower(arg)
		if _, ok := blocked[sub]; ok {
			return sub, true
		}
	}
	return "", false
}

func isL3PreprocessorExecutable(rawProg string) (string, bool) {
	fields := strings.Fields(rawProg)
	if len(fields) == 0 {
		return "", false
	}
	if reason, hit := IsL3Command(fields[0], fields[1:]); hit {
		return reason, true
	}
	norm := NormalizeExecutableName(fields[0], true)
	if _, isVault := l3VaultCLIs[norm]; isVault || norm == "security" {
		return fmt.Sprintf("Hard-blocked L3 credential/vault CLI '%s' invoked via ripgrep --pre.", norm), true
	}
	return "", false
}

// EvaluateExecutable evaluates whether a single normalized executable and its
// arguments satisfy the L1 safe allowlist.
func EvaluateExecutable(exe string, args []string, extraSafe map[string]struct{}) (bool, string) {
	if _, isWrap := WrapperExecutables[exe]; isWrap {
		return false, fmt.Sprintf("Shell wrapper/exec command '%s' requires L2 approval.", exe)
	}
	if _, ok := safeReadonlyExecutables[exe]; ok {
		return true, ""
	}
	if _, ok := extraSafe[exe]; ok {
		return true, ""
	}

	switch exe {
	case "git":
		return IsSafeGitCommand(args)
	case "find":
		if bad, hit := firstMatchingFlag(args, dangerousFindFlags, false); hit {
			return false, fmt.Sprintf("Dangerous find flag '%s' requires L2 approval.", bad)
		}
		return true, ""
	case "rg":
		if bad, hit := firstMatchingFlag(args, dangerousRGFlags, true); hit {
			return false, fmt.Sprintf("Dangerous ripgrep flag '%s' can execute arbitrary programs and requires L2 approval.", bad)
		}
		return true, ""
	case "fd":
		if bad, hit := firstMatchingFlag(args, dangerousFDFlags, true); hit {
			return false, fmt.Sprintf("Dangerous fd flag '%s' executes external commands and requires L2 approval.", bad)
		}
		return true, ""
	case "tree":
		for _, a := range args {
			if a == "-o" || strings.HasPrefix(a, "-o") {
				return false, "tree with output file flag requires L2 approval."
			}
		}
		return true, ""
	case "date":
		for _, a := range args {
			f, _, _ := strings.Cut(a, "=")
			if f == "-s" || f == "--set" || (strings.HasPrefix(a, "-s") && len(a) > 2) {
				return false, "Mutating date --set requires L2 approval."
			}
		}
		return true, ""
	case "sort":
		for _, a := range args {
			if strings.HasPrefix(a, "-o") || a == "--output" || strings.HasPrefix(a, "--output=") {
				return false, "sort with output file flag requires L2 approval."
			}
		}
		return true, ""
	case "ruff":
		return isSafeRuffCommand(args)
	case "eslint":
		for _, a := range args {
			if a == "--fix" || strings.HasPrefix(a, "--fix-") {
				return false, "Mutating eslint --fix requires L2 approval."
			}
		}
		return true, ""
	case "uv":
		return isSafeUVCommand(args, extraSafe)
	case "cargo":
		if len(args) > 0 {
			if _, ok := safeCargoSubs[args[0]]; ok {
				return true, ""
			}
		}
		return false, "cargo subcommand requires L2 approval."
	case "go":
		if len(args) > 0 {
			if _, ok := safeGoSubs[args[0]]; ok {
				return true, ""
			}
		}
		return false, "go subcommand requires L2 approval."
	case "pnpm", "npm", "yarn":
		return isSafeJSPkgRunner(exe, args)
	default:
		return false, fmt.Sprintf("Command '%s' is not in the L1 safe allowlist.", exe)
	}
}

func firstMatchingFlag(args []string, denySet map[string]struct{}, splitEq bool) (string, bool) {
	for _, a := range args {
		key := a
		if splitEq {
			key, _, _ = strings.Cut(a, "=")
		}
		if _, bad := denySet[key]; bad {
			return a, true
		}
	}
	return "", false
}

func isSafeRuffCommand(args []string) (bool, string) {
	if len(args) == 0 {
		return false, "Bare ruff invocation requires L2 approval."
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "check":
		for _, f := range rest {
			if f == "--fix" || f == "--unsafe-fixes" || f == "--fix-only" {
				return false, "Mutating ruff --fix requires L2 approval."
			}
		}
		return true, ""
	case "format":
		for _, f := range rest {
			if f == "--check" {
				return true, ""
			}
		}
	case "--version", "version":
		return true, ""
	}
	return false, fmt.Sprintf("ruff subcommand '%s' requires L2 approval.", sub)
}

func isSafeUVCommand(args []string, extraSafe map[string]struct{}) (bool, string) {
	if len(args) >= 2 && args[0] == "run" {
		return EvaluateExecutable(NormalizeExecutableName(args[1]), args[2:], extraSafe)
	}
	if len(args) > 0 && (args[0] == "--version" || args[0] == "version") {
		return true, ""
	}
	if len(args) >= 2 && args[0] == "pip" && args[1] == "list" {
		return true, ""
	}
	return false, "uv subcommand requires L2 approval."
}

func isSafeJSPkgRunner(exe string, args []string) (bool, string) {
	if len(args) > 0 {
		if _, ok := safeJSPkgSubs[args[0]]; ok {
			return true, ""
		}
	}
	if len(args) >= 2 && args[0] == "run" {
		if _, ok := safeJSRunSubs[args[1]]; ok {
			return true, ""
		}
	}
	return false, fmt.Sprintf("%s subcommand requires L2 approval.", exe)
}

// IsSafeGitCommand checks whether a git invocation uses only allowlisted
// read-only global flags, subcommands, and non-mutating subcommand options.
func IsSafeGitCommand(args []string) (bool, string) {
	idx := 0
	for idx < len(args) && strings.HasPrefix(args[idx], "-") {
		flag := args[idx]
		if flag == "--version" || flag == "--help" {
			return true, ""
		}
		if _, safe := safeGitGlobalBoolFlags[flag]; safe {
			idx++
			continue
		}
		if flag == "-C" {
			if idx+1 >= len(args) {
				return false, "Git '-C' option missing path argument."
			}
			idx += 2
			continue
		}
		if strings.HasPrefix(flag, "-C") && len(flag) > 2 {
			idx++
			continue
		}
		return false, fmt.Sprintf("Git global flag '%s' requires L2 approval.", flag)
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

	if _, ok := safeGitSubcommands[sub]; ok {
		return true, ""
	}
	switch sub {
	case "branch":
		for _, arg := range rest {
			if strings.HasPrefix(arg, "--sort=") || strings.HasPrefix(arg, "--format=") {
				continue
			}
			if _, ok := safeGitBranchFlags[arg]; !ok {
				return false, fmt.Sprintf("Git branch argument '%s' may mutate branches and requires L2 approval.", arg)
			}
		}
		return true, ""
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

// IsSafeElloHostPrimitive reports whether the parsed AST is a single strictly
// controlled built-in "ello <subcommand> <action>" command eligible for L0
// automatic allow. Any compound structure, subshell, env override, redirection,
// variable/command substitution, untrusted absolute binary path, destructive
// action, or remote routing flag (--on) escalates to L2.
func IsSafeElloHostPrimitive(cmds []ParsedCommand, ops []string, hasSubshell bool, elloHome string) bool {
	if len(cmds) != 1 || len(ops) > 0 || hasSubshell {
		return false
	}
	cmd := cmds[0]
	if cmd.InSubshell || len(cmd.EnvAssignments) > 0 || len(cmd.Redirections) > 0 ||
		cmd.HasCmdSub || cmd.HasVarExp || cmd.HasProcSub || len(cmd.EmbeddedSnippets) > 0 {
		return false
	}
	if len(cmd.Argv) < 3 || !isControlledElloExecutable(cmd.Argv[0], elloHome) {
		return false
	}
	if cmd.Argv[1] == "ask" {
		return isSafeElloAskInvocation(cmd.Argv[2:])
	}
	allowedActions, ok := safeElloSubcommandActions[cmd.Argv[1]]
	if !ok {
		return false
	}
	if _, actionAllowed := allowedActions[cmd.Argv[2]]; !actionAllowed {
		return false
	}
	return !hasDangerousElloFlag(cmd.Argv[2:])
}

// isSafeElloAskInvocation validates `ello ask ...` and `ello ask list ...`
// invocations against their explicit safe flag sets so structured owner
// decision cards run as L0 primitives without spurious L2 command prompts,
// while rejecting unknown flags, dangerous token/routing flags, or stray args.
func isSafeElloAskInvocation(args []string) bool {
	if len(args) == 0 || hasDangerousElloFlag(args) {
		return false
	}
	valueFlags := safeElloAskValueFlags
	boolFlags := safeElloAskBoolFlags
	idx := 0
	if args[0] == "list" {
		valueFlags = safeElloAskListValueFlags
		idx = 1
	}
	for idx < len(args) {
		arg := args[idx]
		if !strings.HasPrefix(arg, "-") || arg == "-" || arg == "--" {
			return false
		}
		if strings.HasPrefix(arg, "-q") && !strings.HasPrefix(arg, "--") && len(arg) > 2 {
			if _, ok := valueFlags["-q"]; !ok {
				return false
			}
			idx++
			continue
		}
		flagName, _, hasEq := strings.Cut(arg, "=")
		if _, isBool := boolFlags[flagName]; isBool {
			if args[0] == "list" && flagName == "--wait" {
				return false
			}
			idx++
			continue
		}
		if _, isVal := valueFlags[flagName]; isVal {
			if hasEq {
				idx++
				continue
			}
			if idx+1 >= len(args) {
				return false
			}
			idx += 2
			continue
		}
		return false
	}
	return true
}

func isControlledElloExecutable(rawArgv0, elloHome string) bool {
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
	if !strings.ContainsAny(rawArgv0, `/\`) || !IsAbsCrossPlatform(rawArgv0) {
		return false
	}
	base := filepath.Base(strings.ReplaceAll(rawArgv0, `\`, "/"))
	if runtime.GOOS == "windows" {
		base = strings.ToLower(base)
	}
	if _, ok := allowed[base]; !ok {
		return false
	}
	_, trusted := trustedHostElloPaths(elloHome)[NormCasePath(RealpathClean(rawArgv0))]
	return trusted
}

func trustedHostElloPaths(elloHome string) map[string]struct{} {
	candidates := make(map[string]struct{}, 8)
	binNames := []string{"ello"}
	if runtime.GOOS == "windows" {
		binNames = []string{"ello", "ello.exe", "ello.cmd"}
	}
	if exePath, err := os.Executable(); err == nil && exePath != "" {
		dir := filepath.Dir(RealpathClean(exePath))
		for _, name := range binNames {
			candidates[NormCasePath(RealpathClean(filepath.Join(dir, name)))] = struct{}{}
		}
	}
	if whichEllo, err := exec.LookPath("ello"); err == nil && whichEllo != "" {
		candidates[NormCasePath(RealpathClean(whichEllo))] = struct{}{}
	}
	if strings.TrimSpace(elloHome) != "" {
		homeBin := filepath.Join(ExpandHome(safefs.StripExtendedPrefix(elloHome)), "run", "bin")
		for _, name := range binNames {
			candidates[NormCasePath(RealpathClean(filepath.Join(homeBin, name)))] = struct{}{}
		}
	}
	return candidates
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
