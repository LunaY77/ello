package permission

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode/utf16"
)

var (
	subTokenRe = regexp.MustCompile(`[^\s'"` + "`" + `;|&<>()]+`)

	windowsExeSuffixes = []string{".exe", ".cmd", ".bat", ".com"}
)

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
	"find-generic-password":   {},
	"find-internet-password":  {},
	"dump-keychain":           {},
	"export":                  {},
	"delete-generic-password": {},
	"delete-internet-password": {},
	"unlock-keychain":         {},
	"show-keychain-info":      {},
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
	attachedPathShortFlags = map[byte]struct{}{'C': {}, 'f': {}, 'F': {}, 'o': {}, 'O': {}, 'I': {}, 'a': {}}
	wrapperValueFlags = map[string]map[string]struct{}{
		"env":  {"-u": {}, "-C": {}, "-P": {}, "-S": {}, "--unset": {}, "--chdir": {}, "--split-string": {}},
		"exec": {"-a": {}},
		"sudo": {
			"-u": {}, "-g": {}, "-C": {}, "-h": {}, "-p": {}, "-r": {}, "-t": {}, "-T": {}, "-U": {}, "-D": {}, "-R": {},
			"--user": {}, "--group": {}, "--close-from": {}, "--host": {}, "--prompt": {}, "--role": {}, "--type": {},
			"--other-user": {}, "--chdir": {}, "--chroot": {},
		},
		"doas": {"-u": {}, "-C": {}},
		"xargs": {
			"-I": {}, "-J": {}, "-L": {}, "-n": {}, "-P": {}, "-s": {}, "-d": {}, "-E": {}, "-a": {},
			"--max-args": {}, "--max-lines": {}, "--max-procs": {}, "--max-chars": {},
			"--delimiter": {}, "--arg-file": {}, "--process-slot-var": {},
		},
		"timeout": {"-k": {}, "-s": {}, "--kill-after": {}, "--signal": {}},
		"nice":    {"-n": {}, "--adjustment": {}},
		"stdbuf":  {"-i": {}, "-o": {}, "-e": {}, "--input": {}, "--output": {}, "--error": {}},
		"ionice":  {"-c": {}, "-n": {}, "-p": {}, "-P": {}, "-u": {}, "--class": {}, "--classdata": {}, "--pid": {}, "--pgid": {}, "--uid": {}},
	}
	xargsOptionalValueFlags = map[string]struct{}{
		"--replace": {}, "--eof": {}, "-i": {}, "-e": {},
	}
	filePathArgExecutables = map[string]struct{}{
		"cat": {}, "head": {}, "tail": {}, "nl": {}, "stat": {}, "file": {},
		"ls": {}, "wc": {}, "realpath": {}, "readlink": {}, "diff": {}, "cmp": {},
		"comm": {}, "du": {},
	}
	fileArgValueFlags = map[string]map[string]struct{}{
		"head": {"-n": {}, "-c": {}, "--lines": {}, "--bytes": {}},
		"tail": {"-n": {}, "-c": {}, "--lines": {}, "--bytes": {}},
		"stat": {"-c": {}, "-f": {}, "--format": {}, "--printf": {}},
		"diff": {"-U": {}, "-C": {}, "--unified": {}, "--context": {}},
		"du":   {"-d": {}, "--max-depth": {}, "--threshold": {}},
		"ls":   {"--color": {}, "--sort": {}, "--time-style": {}, "-I": {}, "--ignore": {}},
	}
)

type pwshValueFlagSpec struct {
	minPrefix string
	canonical string
}

var pwshValueFlagSpecs = []pwshValueFlagSpec{
	{"ex", "executionpolicy"},
	{"w", "windowstyle"},
	{"wo", "workingdirectory"},
	{"inp", "inputformat"},
	{"o", "outputformat"},
	{"v", "version"},
	{"con", "configurationname"},
	{"configurationf", "configurationfile"},
	{"se", "settingsfile"},
	{"cu", "custompipename"},
	{"ps", "psconsolefile"},
	{"encodeda", "encodedarguments"},
}

var pwshValueFlagAliases = map[string]struct{}{
	"ep": {}, "wd": {}, "if": {}, "of": {}, "ea": {},
}

// CandidatePath pairs a path token extracted from a shell subcommand with
// whether the command references it as a write target.
type CandidatePath struct {
	Path    string
	IsWrite bool
}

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

var (
	safeCargoSubs = map[string]struct{}{"test": {}, "check": {}, "clippy": {}, "metadata": {}, "--version": {}}
	safeGoSubs    = map[string]struct{}{"test": {}, "vet": {}, "version": {}, "list": {}}
	safeJSPkgSubs = map[string]struct{}{"test": {}, "list": {}, "--version": {}}
	safeJSRunSubs = map[string]struct{}{"test": {}, "lint": {}, "typecheck": {}, "check": {}}
)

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
// CLIs after normalizing Windows casing and executable suffixes.
func IsL3ShellCommand(exe string, args []string) (string, bool) {
	normExe := NormalizeExecutableName(exe, true)
	sub := ""
	if len(args) > 0 {
		sub = strings.ToLower(args[0])
	}
	if _, ok := l3CLIExecutables[normExe]; ok {
		return fmt.Sprintf("Hard-blocked L3 credential/privacy CLI '%s'.", normExe), true
	}
	if normExe == "security" {
		if _, ok := l3SecuritySubcommands[sub]; ok {
			return fmt.Sprintf("Hard-blocked L3 macOS Keychain command 'security %s'.", sub), true
		}
	}
	if subs, ok := l3VaultCLIs[normExe]; ok {
		if _, blocked := subs[sub]; blocked {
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

func pathExistsLstat(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// hasFilenameDotExt reports whether token looks like a filename with an ASCII
// alphabetic extension (e.g. "foo.txt", "notes.md", "id_rsa.pem") while
// excluding prose endings ("done."), version numbers ("v1.2"), and whitespace.
func hasFilenameDotExt(token string) bool {
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return false
	}
	dot := strings.LastIndexByte(token, '.')
	if dot <= 0 || dot >= len(token)-1 {
		return false
	}
	ext := token[dot+1:]
	if len(ext) > 10 || !isASCIIAlpha(ext[0]) {
		return false
	}
	for i := 1; i < len(ext); i++ {
		ch := ext[i]
		if !isASCIIAlpha(ch) && (ch < '0' || ch > '9') {
			return false
		}
	}
	return true
}

func hasFilenameSmugglingMarker(word string) bool {
	if hasWindowsReservedDeviceName(word) {
		return true
	}
	// Detect OS- and disk-existence-independent filename smuggling (trailing
	// dot/space or named NTFS ADS on a filename-shaped token such as
	// "foo.txt.", "notes.txt ", "nonexistent.txt:stream") without flagging
	// everyday prose or non-path tokens ("done.", "hello ", "key:value").
	if hasTrailingDotOrSpace(word) && hasFilenameDotExt(strings.TrimRight(word, ". ")) {
		return true
	}
	if strings.ContainsRune(word, ':') && HasNTFSADSSyntax(word) {
		prefix, _, _ := strings.Cut(word, ":")
		return hasFilenameDotExt(strings.TrimRight(prefix, ". "))
	}
	return false
}

func existsInCWDWithSmuggling(word, cwd string) bool {
	if pathExistsLstat(filepath.Join(cwd, word)) {
		return true
	}
	if trimmed := strings.TrimRight(word, ". "); trimmed != "" && trimmed != word {
		if pathExistsLstat(filepath.Join(cwd, trimmed)) {
			return true
		}
	}
	if strings.ContainsRune(word, ':') && HasNTFSADSSyntax(word) {
		prefix, _, _ := strings.Cut(word, ":")
		prefix = strings.TrimRight(prefix, ". ")
		return prefix != "" && pathExistsLstat(filepath.Join(cwd, prefix))
	}
	return false
}

func looksLikePath(word, cwd string) bool {
	if word == "" || word == "-" || word == "--" {
		return false
	}
	lower := strings.ToLower(word)
	basePart, _, _ := strings.Cut(lower, ":")
	cleanedBase := strings.TrimRight(basePart, ". ")
	if hasPathPrefixOrMarker(word, lower, cleanedBase) {
		return true
	}
	if strings.HasPrefix(word, "-") {
		return false
	}
	if hasFilenameSmugglingMarker(word) {
		return true
	}
	return cwd != "" && existsInCWDWithSmuggling(word, cwd)
}

func hasPathPrefixOrMarker(word, lower, cleanedBase string) bool {
	if strings.HasPrefix(word, "/") || strings.HasPrefix(word, "~") ||
		strings.HasPrefix(word, "./") || strings.HasPrefix(word, "../") ||
		strings.HasPrefix(word, `\`) || strings.HasPrefix(word, `.\`) || strings.HasPrefix(word, `..\`) ||
		strings.ContainsRune(word, '/') || strings.ContainsRune(word, '\\') ||
		word == ".." {
		return true
	}
	if len(word) >= 2 && isASCIIAlpha(word[0]) && word[1] == ':' {
		return true
	}
	if cleanedBase == ".env" || cleanedBase == ".envrc" || cleanedBase == ".git" ||
		strings.HasPrefix(cleanedBase, ".env.") || hasKeyFileExt(cleanedBase) {
		return true
	}
	if strings.Contains(lower, "$ello_home") || strings.Contains(lower, "${ello_home}") ||
		strings.Contains(lower, "ello.db") || HasExplicitNTFSADSType(word) {
		return true
	}
	return false
}

func hasKeyFileExt(nameLower string) bool {
	for ext := range keyFileExts {
		if strings.HasSuffix(nameLower, ext) {
			return true
		}
	}
	return false
}

// isGitObjectRevspec recognizes read-only git "<rev>:<path>" object references
// (such as "HEAD:README.md" or "origin/main:src/main.py") so they are not
// falsely flagged as Windows NTFS ADS paths.
func isGitObjectRevspec(arg, cwd string) bool {
	if strings.HasPrefix(arg, "-") || strings.ContainsRune(arg, '\\') ||
		!strings.ContainsRune(arg, ':') || strings.Contains(arg, "..") ||
		(len(arg) >= 2 && isASCIIAlpha(arg[0]) && arg[1] == ':') ||
		HasExplicitNTFSADSType(arg) {
		return false
	}
	rev, objPath, _ := strings.Cut(arg, ":")
	if rev == "" || objPath == "" || strings.HasPrefix(objPath, ":") {
		return false
	}
	if cwd != "" && pathExistsLstat(filepath.Join(cwd, rev)) {
		return false
	}
	return !isSensitiveGitRevOrObj(strings.ToLower(rev), strings.ToLower(objPath))
}

func isSensitiveGitRevOrObj(revLower, objLower string) bool {
	revTail := lastSlashSegment(revLower)
	revBase := strings.TrimRight(revTail, ". ")
	objTail := lastSlashSegment(objLower)
	objBase := strings.TrimRight(objTail, ". ")
	if revBase == ".env" || revBase == ".envrc" || revBase == ".git" || strings.HasPrefix(revBase, ".env.") {
		return true
	}
	if strings.Contains("/"+revLower+"/", "/.git/") || strings.Contains("/"+revLower+"/", "/.ssh/") {
		return true
	}
	if strings.Contains(revLower, "ello.db") || strings.Contains(objLower, "ello.db") {
		return true
	}
	if objBase == ".env" || objBase == ".envrc" || strings.HasPrefix(objBase, ".env.") || hasKeyFileExt(objBase) {
		return true
	}
	return false
}

func lastSlashSegment(s string) string {
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 {
		return s[idx+1:]
	}
	return s
}

func extractArgPathValue(arg, cwd string) (string, bool) {
	if strings.HasPrefix(arg, "--") && strings.ContainsRune(arg, '=') {
		_, val, _ := strings.Cut(arg, "=")
		if looksLikePath(val, cwd) {
			return val, true
		}
		return "", false
	}
	if len(arg) > 2 && arg[0] == '-' && !strings.HasPrefix(arg, "--") {
		if _, ok := attachedPathShortFlags[arg[1]]; ok {
			attached := arg[2:]
			if looksLikePath(attached, cwd) {
				return attached, true
			}
		}
	}
	if looksLikePath(arg, cwd) {
		return arg, true
	}
	return "", false
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// ExtractCandidatePaths collects redirection targets, path-like arguments, and
// embedded substitution tokens from a parsed subcommand for realpath inspection.
func ExtractCandidatePaths(cmd ParsedCommand, cwd string) []CandidatePath {
	candidates := make([]CandidatePath, 0, len(cmd.Redirections)+len(cmd.Argv))
	candidates = appendRedirCandidates(candidates, cmd.Redirections)
	candidates = appendArgCandidates(candidates, cmd.Argv, cwd)
	return appendEmbeddedCandidates(candidates, cmd.EmbeddedSnippets, cwd)
}

func appendRedirCandidates(dst []CandidatePath, redirs []ShellRedirectionInfo) []CandidatePath {
	for _, r := range redirs {
		if (r.Operator == ">&" || r.Operator == "<&") && isAllDigits(r.Target) {
			continue
		}
		dst = append(dst, CandidatePath{Path: r.Target, IsWrite: r.IsOutput})
	}
	return dst
}

func isFileCmdSmugglingArg(arg string, isFileCmd, afterDoubleDash bool) bool {
	if !isFileCmd || arg == "" || arg == "-" {
		return false
	}
	if !afterDoubleDash && strings.HasPrefix(arg, "-") {
		return false
	}
	return HasNTFSADSSyntax(arg) || hasTrailingDotOrSpace(arg) || hasWindowsReservedDeviceName(arg)
}

func appendArgCandidates(dst []CandidatePath, argv []string, cwd string) []CandidatePath {
	if len(argv) <= 1 {
		return dst
	}
	normExe := NormalizeExecutableName(argv[0], true)
	isGit := normExe == "git"
	_, isFileCmd := filePathArgExecutables[normExe]
	valFlags := fileArgValueFlags[normExe]
	afterDoubleDash := false
	skipNextValue := false

	for _, arg := range argv[1:] {
		if skipNextValue {
			skipNextValue = false
			continue
		}
		if !afterDoubleDash && arg == "--" {
			afterDoubleDash = true
			continue
		}
		if !afterDoubleDash && isFileCmd {
			if _, takesVal := valFlags[arg]; takesVal {
				skipNextValue = true
				continue
			}
		}
		if isGit && isGitObjectRevspec(arg, cwd) {
			continue
		}
		if extracted, ok := extractArgPathValue(arg, cwd); ok {
			dst = append(dst, CandidatePath{Path: extracted, IsWrite: false})
			continue
		}
		if isFileCmdSmugglingArg(arg, isFileCmd, afterDoubleDash) {
			dst = append(dst, CandidatePath{Path: arg, IsWrite: false})
		}
	}
	return dst
}

func appendEmbeddedCandidates(dst []CandidatePath, snippets []string, cwd string) []CandidatePath {
	for _, snippet := range snippets {
		for _, piece := range subTokenRe.FindAllString(snippet, -1) {
			if looksLikePath(piece, cwd) {
				dst = append(dst, CandidatePath{Path: piece, IsWrite: false})
			}
		}
	}
	return dst
}

// ResolveCWDForScan resolves the canonical working directory used by heuristic
// path-existence scanning.
func ResolveCWDForScan(policy *Policy) string {
	if policy == nil {
		return ""
	}
	if strings.TrimSpace(policy.CWD) != "" {
		return realpathClean(expandHome(stripWindowsExtendedPrefix(policy.CWD)))
	}
	if len(policy.AllowedRoots) > 0 && strings.TrimSpace(policy.AllowedRoots[0]) != "" {
		return realpathClean(expandHome(stripWindowsExtendedPrefix(policy.AllowedRoots[0])))
	}
	return ""
}

func extractEnvSplitString(args []string, idx int) (string, int, bool) {
	arg := args[idx]
	if (arg == "-S" || arg == "--split-string") && idx+1 < len(args) {
		return args[idx+1], idx + 2, true
	}
	if strings.HasPrefix(arg, "--split-string=") {
		_, val, _ := strings.Cut(arg, "=")
		return val, idx + 1, true
	}
	if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && len(arg) > 2 {
		return extractCombinedEnvSplitString(args, idx)
	}
	return "", idx, false
}

func extractCombinedEnvSplitString(args []string, idx int) (string, int, bool) {
	arg := args[idx]
	for i := 1; i < len(arg); i++ {
		switch arg[i] {
		case 'u', 'C', 'P':
			return "", idx, false
		case 'S':
			if i+1 < len(arg) {
				return arg[i+1:], idx + 1, true
			}
			if idx+1 < len(args) {
				return args[idx+1], idx + 2, true
			}
			return "", idx, false
		}
	}
	return "", idx, false
}

func normalizeEnvSplitScript(split string) string {
	trimmed := strings.TrimSpace(split)
	if strings.HasPrefix(trimmed, "-") {
		return "env " + trimmed
	}
	return split
}

func isLikelyWrapperOrL3Command(token string) bool {
	norm := NormalizeExecutableName(token, true)
	if _, ok := WrapperExecutables[norm]; ok {
		return true
	}
	if _, ok := l3CLIExecutables[norm]; ok {
		return true
	}
	if _, ok := l3VaultCLIs[norm]; ok {
		return true
	}
	return norm == "security"
}

func consumeWrapperFlag(exe string, args []string, idx int, valFlags map[string]struct{}) (nextIdx int, extra string) {
	if exe == "env" {
		if splitVal, nIdx, ok := extractEnvSplitString(args, idx); ok {
			return nIdx, splitVal
		}
	}
	if exe == "xargs" {
		if _, optVal := xargsOptionalValueFlags[args[idx]]; optVal {
			if idx+1 < len(args) && !strings.HasPrefix(args[idx+1], "-") && !isLikelyWrapperOrL3Command(args[idx+1]) {
				return idx + 2, ""
			}
			return idx + 1, ""
		}
	}
	if _, takesVal := valFlags[args[idx]]; takesVal && idx+1 < len(args) {
		return idx + 2, ""
	}
	return idx + 1, ""
}

func appendEnvSplitTailScripts(extraScripts, wrapped []string) []string {
	if len(extraScripts) == 0 || len(wrapped) == 0 {
		return extraScripts
	}
	tail := shellQuoteJoin(wrapped)
	baseCount := len(extraScripts)
	for i := 0; i < baseCount; i++ {
		extraScripts = append(extraScripts, extraScripts[i]+" "+tail)
	}
	return extraScripts
}

func skipWrapperEnvAssignments(args []string, idx int) int {
	for idx < len(args) && EnvAssignRe.MatchString(args[idx]) {
		idx++
	}
	return idx
}

func consumeWrapperLeadingOptions(exe string, args []string, valFlags map[string]struct{}, skipEnv bool) (idx int, extraScripts []string) {
	for idx < len(args) {
		arg := args[idx]
		switch {
		case arg == "--":
			return idx + 1, extraScripts
		case exe == "env" && arg == "-":
			idx++
		case strings.HasPrefix(arg, "-") && arg != "-":
			nextIdx, extra := consumeWrapperFlag(exe, args, idx, valFlags)
			if extra != "" {
				extraScripts = append(extraScripts, normalizeEnvSplitScript(extra))
			}
			idx = nextIdx
		case skipEnv && EnvAssignRe.MatchString(arg):
			idx++
		default:
			return idx, extraScripts
		}
	}
	return idx, extraScripts
}

func unwrapWrapperArgv(exe string, args []string) (wrapped []string, extraScripts []string) {
	skipEnv := exe == "env" || exe == "sudo"
	idx, extraScripts := consumeWrapperLeadingOptions(exe, args, wrapperValueFlags[exe], skipEnv)
	// GNU/POSIX env and sudo continue parsing NAME=VALUE assignments after `--`.
	if skipEnv {
		idx = skipWrapperEnvAssignments(args, idx)
	}
	if exe == "timeout" && idx < len(args) && !strings.HasPrefix(args[idx], "-") {
		idx++
	}
	if idx < len(args) {
		wrapped = args[idx:]
	}
	if exe == "env" {
		extraScripts = appendEnvSplitTailScripts(extraScripts, wrapped)
	}
	return wrapped, extraScripts
}

func extractShellDashC(args []string) []string {
	var scripts []string
	for i, arg := range args {
		if strings.HasPrefix(arg, "--command=") {
			_, val, _ := strings.Cut(arg, "=")
			scripts = append(scripts, val)
			continue
		}
		isCFlag := arg == "-c" || arg == "--command" ||
			(strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.ContainsRune(arg[1:], 'c'))
		if isCFlag && i+1 < len(args) {
			scripts = append(scripts, args[i+1])
		}
	}
	return scripts
}

func extractCmdNestedScripts(args []string) []string {
	for i, arg := range args {
		lower := strings.ToLower(arg)
		if lower == "/c" || lower == "/k" {
			if i+1 < len(args) {
				rem := args[i+1:]
				if len(rem) == 1 {
					return []string{rem[0]}
				}
				return []string{strings.Join(rem, " ")}
			}
			return nil
		}
		if (strings.HasPrefix(lower, "/c") || strings.HasPrefix(lower, "/k")) && len(arg) > 2 {
			tail := make([]string, 0, len(args)-i)
			tail = append(tail, arg[2:])
			tail = append(tail, args[i+1:]...)
			return []string{strings.Join(tail, " ")}
		}
	}
	return nil
}

func decodePowerShellEncodedCommand(payload string) string {
	trimmed := strings.TrimSpace(payload)
	if trimmed == "" {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(trimmed, "="))
		if err != nil {
			return ""
		}
	}
	if len(raw) < 2 {
		return ""
	}
	n := len(raw) / 2
	u16 := make([]uint16, n)
	for i := 0; i < n; i++ {
		u16[i] = uint16(raw[2*i]) | uint16(raw[2*i+1])<<8
	}
	// Strip leading UTF-16LE BOM (U+FEFF) so BOM-prefixed payloads cannot hide
	// an L3 executable name such as "\ufeffop item get secret".
	for len(u16) > 0 && u16[0] == 0xFEFF {
		u16 = u16[1:]
	}
	decoded := strings.TrimLeft(string(utf16.Decode(u16)), "\ufeff")
	return strings.TrimSpace(decoded)
}

func splitPowerShellFlag(arg string) (name string, inlineVal *string, ok bool) {
	if arg == "-" || arg == "--" || arg == "/" {
		return "", nil, false
	}
	var body string
	switch {
	case strings.HasPrefix(arg, "--"):
		body = arg[2:]
	case strings.HasPrefix(arg, "-"):
		body = arg[1:]
	case strings.HasPrefix(arg, "/") && !strings.ContainsRune(arg[1:], '/'):
		body = arg[1:]
	default:
		return "", nil, false
	}
	if body == "" {
		return "", nil, false
	}
	sepIdx := strings.IndexAny(body, "=:")
	if sepIdx >= 0 {
		name = strings.ToLower(body[:sepIdx])
		val := body[sepIdx+1:]
		inlineVal = &val
	} else {
		name = strings.ToLower(body)
	}
	if name == "" || (!isASCIIAlpha(name[0]) && name != "?") {
		return "", nil, false
	}
	return name, inlineVal, true
}

func isPwshCommandFlag(name string) bool {
	return name == "cmd" || (name != "" && strings.HasPrefix("command", name))
}

func isPwshEncodedCommandFlag(name string) bool {
	return name == "ec" || (name != "" && strings.HasPrefix("encodedcommand", name))
}

func isPwshFileFlag(name string) bool {
	return name != "" && strings.HasPrefix("file", name)
}

func isPwshValueFlag(name string) bool {
	if _, ok := pwshValueFlagAliases[name]; ok {
		return true
	}
	for _, spec := range pwshValueFlagSpecs {
		if strings.HasPrefix(name, spec.minPrefix) && strings.HasPrefix(spec.canonical, name) {
			return true
		}
	}
	return false
}

func joinPowerShellTail(args []string) string {
	if len(args) == 1 {
		return args[0]
	}
	return strings.Join(args, " ")
}

func extractPwshExplicitScript(flagName string, inlineVal *string, tail []string) (stop bool, script string) {
	if isPwshCommandFlag(flagName) {
		if inlineVal != nil {
			return true, *inlineVal
		}
		if len(tail) > 0 {
			return true, joinPowerShellTail(tail)
		}
		return true, ""
	}
	if isPwshEncodedCommandFlag(flagName) {
		payload := ""
		if inlineVal != nil {
			payload = *inlineVal
		} else if len(tail) > 0 {
			payload = tail[0]
		}
		return true, decodePowerShellEncodedCommand(payload)
	}
	if isPwshFileFlag(flagName) {
		return true, ""
	}
	return false, ""
}

func extractPowerShellNestedScripts(args []string) []string {
	idx := 0
	for idx < len(args) {
		arg := args[idx]
		if arg == "--" {
			if idx+1 < len(args) {
				return []string{joinPowerShellTail(args[idx+1:])}
			}
			return nil
		}
		flagName, inlineVal, ok := splitPowerShellFlag(arg)
		if !ok {
			return []string{joinPowerShellTail(args[idx:])}
		}
		stop, script := extractPwshExplicitScript(flagName, inlineVal, args[idx+1:])
		if stop {
			if script != "" {
				return []string{script}
			}
			return nil
		}
		if inlineVal == nil && isPwshValueFlag(flagName) && idx+1 < len(args) {
			idx += 2
		} else {
			idx++
		}
	}
	return nil
}

func shellQuoteJoin(argv []string) string {
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		if arg == "" {
			quoted[i] = "''"
			continue
		}
		if !strings.ContainsAny(arg, " \t\r\n'\"\\$`|&;<>()") {
			quoted[i] = arg
			continue
		}
		quoted[i] = "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}

// nestedExecTargets separates raw script strings (which require shell lexing)
// from pre-tokenized argv slices (which are evaluated directly without
// shellQuoteJoin round-tripping across POSIX/Windows quote semantics).
type nestedExecTargets struct {
	scripts    []string
	cmdScripts []string
	argvs      [][]string
}

var findExecFlags = map[string]struct{}{
	"-exec": {}, "-execdir": {}, "-ok": {}, "-okdir": {},
}

func extractFindExecArgvs(args []string) [][]string {
	var out [][]string
	for i := 0; i < len(args); i++ {
		if _, ok := findExecFlags[args[i]]; !ok {
			continue
		}
		start := i + 1
		end := start
		for end < len(args) {
			if args[end] == ";" || args[end] == `\;` || args[end] == "+" {
				break
			}
			end++
		}
		if end > start {
			out = append(out, args[start:end])
		}
		i = end
	}
	return out
}

func extractFDExecArgvs(args []string) [][]string {
	var out [][]string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		var prefix []string
		matched := false
		switch {
		case arg == "-x" || arg == "-X" || arg == "--exec" || arg == "--exec-batch":
			matched = true
		case strings.HasPrefix(arg, "--exec="):
			_, val, _ := strings.Cut(arg, "=")
			if val != "" {
				prefix = []string{val}
			}
			matched = true
		case strings.HasPrefix(arg, "--exec-batch="):
			_, val, _ := strings.Cut(arg, "=")
			if val != "" {
				prefix = []string{val}
			}
			matched = true
		}
		if !matched {
			continue
		}
		start := i + 1
		end := start
		for end < len(args) {
			if args[end] == ";" || args[end] == `\;` {
				break
			}
			end++
		}
		sub := make([]string, 0, len(prefix)+(end-start))
		sub = append(sub, prefix...)
		sub = append(sub, args[start:end]...)
		if len(sub) > 0 {
			out = append(out, sub)
		}
		i = end
	}
	return out
}

func extractRGPreExecutables(args []string) []string {
	var progs []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--pre" && i+1 < len(args) {
			progs = append(progs, args[i+1])
			i++
			continue
		}
		if strings.HasPrefix(arg, "--pre=") {
			_, val, _ := strings.Cut(arg, "=")
			if val != "" {
				progs = append(progs, val)
			}
		}
	}
	return progs
}

func extractRGPreTargets(args []string) (scripts []string, argvs [][]string) {
	progs := extractRGPreExecutables(args)
	if len(progs) == 0 {
		return nil, nil
	}
	var positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--pre" {
			i++
			continue
		}
		if strings.HasPrefix(arg, "--pre=") || strings.HasPrefix(arg, "-") {
			continue
		}
		positional = append(positional, arg)
	}
	for _, prog := range progs {
		if strings.ContainsAny(prog, " \t") {
			scripts = append(scripts, prog)
			continue
		}
		sub := make([]string, 0, 1+len(positional))
		sub = append(sub, prog)
		sub = append(sub, positional...)
		argvs = append(argvs, sub)
	}
	return scripts, argvs
}

func extractNestedTargets(cmd ParsedCommand) nestedExecTargets {
	targets := nestedExecTargets{
		scripts: make([]string, 0, len(cmd.EmbeddedSnippets)+2),
	}
	targets.scripts = append(targets.scripts, cmd.EmbeddedSnippets...)
	if len(cmd.Argv) == 0 {
		return targets
	}
	exe := NormalizeExecutableName(cmd.Argv[0], true)
	args := cmd.Argv[1:]
	switch exe {
	case "eval":
		if len(args) > 0 {
			targets.scripts = append(targets.scripts, strings.Join(args, " "))
		}
		return targets
	case "sh", "bash", "zsh", "dash", "fish", "ksh", "csh", "tcsh", "su":
		targets.scripts = append(targets.scripts, extractShellDashC(args)...)
		return targets
	case "cmd":
		targets.cmdScripts = append(targets.cmdScripts, extractCmdNestedScripts(args)...)
		return targets
	case "powershell", "pwsh":
		targets.scripts = append(targets.scripts, extractPowerShellNestedScripts(args)...)
		return targets
	case "find":
		targets.argvs = append(targets.argvs, extractFindExecArgvs(args)...)
		return targets
	case "fd":
		targets.argvs = append(targets.argvs, extractFDExecArgvs(args)...)
		return targets
	case "rg":
		rgScripts, rgArgvs := extractRGPreTargets(args)
		targets.scripts = append(targets.scripts, rgScripts...)
		targets.argvs = append(targets.argvs, rgArgvs...)
		return targets
	default:
		if _, isWrap := WrapperExecutables[exe]; isWrap {
			wrapped, extra := unwrapWrapperArgv(exe, args)
			targets.scripts = append(targets.scripts, extra...)
			if len(wrapped) > 0 {
				targets.argvs = append(targets.argvs, wrapped)
			}
		}
		return targets
	}
}

// ExtractNestedScripts extracts embedded scripts from eval, sh/bash/zsh/csh/tcsh -c,
// cmd /c /k, powershell/pwsh (-Command, -EncodedCommand, positional args),
// find -exec / fd -x / rg --pre, and wrapper executables (env, sudo, timeout, xargs, etc.).
func ExtractNestedScripts(cmd ParsedCommand) []string {
	targets := extractNestedTargets(cmd)
	nested := make([]string, 0, len(targets.scripts)+len(targets.cmdScripts)+len(targets.argvs))
	nested = append(nested, targets.scripts...)
	nested = append(nested, targets.cmdScripts...)
	for _, argv := range targets.argvs {
		nested = append(nested, shellQuoteJoin(argv))
	}
	return nested
}
