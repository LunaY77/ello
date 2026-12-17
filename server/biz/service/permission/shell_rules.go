package permission

import (
	"fmt"
	"runtime"
	"strings"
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

var l3CLIExecutables = map[string]struct{}{
	"tccutil":       {},
	"keepassxc-cli": {},
	"secret-tool":   {},
	"kwallet-query": {},
}

var l3SecuritySubcommands = map[string]struct{}{
	"find-generic-password":    {},
	"find-internet-password":   {},
	"dump-keychain":            {},
	"export":                   {},
	"delete-generic-password":  {},
	"delete-internet-password": {},
	"unlock-keychain":          {},
	"show-keychain-info":       {},
}

var l3VaultCLIs = map[string]map[string]struct{}{
	"op": {"item": {}, "read": {}, "inject": {}, "run": {}, "signin": {}, "vault": {}, "document": {}},
	"bw": {"get": {}, "list": {}, "unlock": {}, "export": {}, "encode": {}, "sync": {}},
}

var safeReadonlyExecutables = map[string]struct{}{
	"ls": {}, "pwd": {}, "wc": {}, "head": {}, "tail": {}, "cat": {}, "nl": {},
	"stat": {}, "file": {}, "which": {}, "type": {}, "dirname": {}, "basename": {},
	"realpath": {}, "readlink": {}, "uname": {}, "id": {}, "whoami": {}, "echo": {},
	"printf": {}, "true": {}, "false": {}, "test": {}, "[": {}, "grep": {},
	"egrep": {}, "fgrep": {}, "ag": {}, "diff": {}, "cmp": {}, "comm": {},
	"uniq": {}, "cut": {}, "tr": {}, "jq": {}, "du": {}, "df": {}, "ps": {},
	"pytest": {}, "pyright": {}, "mypy": {}, "tsc": {}, "vitest": {}, "jest": {},
}

var (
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

func isSafeRuffCommand(args []string) (bool, string) {
	if len(args) == 0 {
		return false, "Bare ruff invocation requires L2 approval."
	}
	sub, rest := args[0], args[1:]
	if sub == "check" {
		for _, f := range rest {
			if f == "--fix" || f == "--unsafe-fixes" || f == "--fix-only" {
				return false, "Mutating ruff --fix requires L2 approval."
			}
		}
		return true, ""
	}
	if sub == "format" {
		for _, f := range rest {
			if f == "--check" {
				return true, ""
			}
		}
	}
	if sub == "--version" || sub == "version" {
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

func isSafePkgRunner(exe string, args []string, extraSafe map[string]struct{}) (bool, string) {
	switch exe {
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

func hasAnyArgMatch(args []string, pred func(string) bool) bool {
	for _, a := range args {
		if pred(a) {
			return true
		}
	}
	return false
}

func evaluateSpecialExecutable(exe string, args []string) (safe bool, reason string, handled bool) {
	switch exe {
	case "git":
		ok, r := IsSafeGitCommand(args)
		return ok, r, true
	case "find":
		if bad, hit := firstMatchingFlag(args, dangerousFindFlags, false); hit {
			return false, fmt.Sprintf("Dangerous find flag '%s' requires L2 approval.", bad), true
		}
		return true, "", true
	case "rg":
		if bad, hit := firstMatchingFlag(args, dangerousRGFlags, true); hit {
			return false, fmt.Sprintf("Dangerous ripgrep flag '%s' can execute arbitrary programs and requires L2 approval.", bad), true
		}
		return true, "", true
	case "fd":
		if bad, hit := firstMatchingFlag(args, dangerousFDFlags, true); hit {
			return false, fmt.Sprintf("Dangerous fd flag '%s' executes external commands and requires L2 approval.", bad), true
		}
		return true, "", true
	case "tree":
		if hasAnyArgMatch(args, func(a string) bool { return a == "-o" || strings.HasPrefix(a, "-o") }) {
			return false, "tree with output file flag requires L2 approval.", true
		}
		return true, "", true
	case "date":
		if hasAnyArgMatch(args, isMutatingDateFlag) {
			return false, "Mutating date --set requires L2 approval.", true
		}
		return true, "", true
	case "sort":
		if hasAnyArgMatch(args, isSortOutputFlag) {
			return false, "sort with output file flag requires L2 approval.", true
		}
		return true, "", true
	case "ruff":
		ok, r := isSafeRuffCommand(args)
		return ok, r, true
	case "eslint":
		if hasAnyArgMatch(args, func(a string) bool { return a == "--fix" || strings.HasPrefix(a, "--fix-") }) {
			return false, "Mutating eslint --fix requires L2 approval.", true
		}
		return true, "", true
	default:
		return false, "", false
	}
}

func isMutatingDateFlag(a string) bool {
	f, _, _ := strings.Cut(a, "=")
	return f == "-s" || f == "--set" || (strings.HasPrefix(a, "-s") && len(a) > 2)
}

func isSortOutputFlag(a string) bool {
	return strings.HasPrefix(a, "-o") || a == "--output" || strings.HasPrefix(a, "--output=")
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
	if safe, reason, handled := evaluateSpecialExecutable(exe, args); handled {
		return safe, reason
	}
	if exe == "uv" || exe == "cargo" || exe == "go" || exe == "pnpm" || exe == "npm" || exe == "yarn" {
		return isSafePkgRunner(exe, args, extraSafe)
	}
	return false, fmt.Sprintf("Command '%s' is not in the L1 safe allowlist.", exe)
}

// IsL3ShellCommand blocks password manager, keychain, and OS privacy database
// CLIs after normalizing Windows casing and executable suffixes, scanning past
// leading flags (e.g. `op --format json item get secret`) so flag ordering
// cannot evade subcommand matching.
func IsL3ShellCommand(exe string, args []string) (string, bool) {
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
	if reason, hit := IsL3ShellCommand(fields[0], fields[1:]); hit {
		return reason, true
	}
	norm := NormalizeExecutableName(fields[0], true)
	if _, isVault := l3VaultCLIs[norm]; isVault || norm == "security" {
		return fmt.Sprintf("Hard-blocked L3 credential/vault CLI '%s' invoked via ripgrep --pre.", norm), true
	}
	return "", false
}
