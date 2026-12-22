package shell

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode/utf16"

	"github.com/LunaY77/ello/server/pkg/safefs"
)

// KeyFileExts lists credential, key, certificate, and password-vault file
// extensions inspected across both shell candidate extraction and path rules.
var KeyFileExts = map[string]struct{}{
	".pem":         {},
	".key":         {},
	".p12":         {},
	".pfx":         {},
	".kdbx":        {},
	".keychain":    {},
	".keychain-db": {},
}

var (
	ntfsADSTypeRe            = regexp.MustCompile(`^\$[A-Za-z_][A-Za-z0-9_]*$`)
	ntfsExplicitADSSegmentRe = regexp.MustCompile(`^[^:]+::\$[A-Za-z_][A-Za-z0-9_]*$`)
	subTokenRe               = regexp.MustCompile(`[^\s'"` + "`" + `;|&<>()]+`)

	// POSIX wrapper option tables used to skip wrapper flags accurately so
	// wrapped L3 executables cannot hide behind flag arguments (e.g. `env -S`,
	// `sudo -u root`, `xargs -I {}`, `timeout -k 5s 10s`).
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
	findExecFlags = map[string]struct{}{
		"-exec": {}, "-execdir": {}, "-ok": {}, "-okdir": {},
	}

	// PowerShell flag prefix specs match PowerShell's unambiguous-prefix CLI
	// parser (e.g. -ep, -Ex, -Exec, -EncodedCommand, -ec, -c, -cmd) so shortened
	// flags cannot smuggle hidden commands past nested inspection.
	pwshValueFlagSpecs = []struct {
		minPrefix string
		canonical string
	}{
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
	pwshValueFlagAliases = map[string]struct{}{
		"ep": {}, "wd": {}, "if": {}, "of": {}, "ea": {},
	}

	attachedPathShortFlags = map[byte]struct{}{'C': {}, 'f': {}, 'F': {}, 'o': {}, 'O': {}, 'I': {}, 'a': {}}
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

type nestedArgvTarget struct {
	argv     []string
	heredocs []string
}

// nestedExecTargets separates raw script strings (requiring shell lexing) from
// pre-tokenized argv slices (evaluated directly without round-tripping quotes).
type nestedExecTargets struct {
	scripts      []string
	stdinScripts []string
	cmdScripts   []string
	argvs        []nestedArgvTarget
}

// ExtractNestedScripts extracts embedded scripts from eval, sh/bash/zsh/csh/tcsh -c,
// cmd /c /k, powershell/pwsh (-Command, -EncodedCommand, positional args),
// find -exec / fd -x / rg --pre, and wrapper executables (env, sudo, timeout, xargs).
func ExtractNestedScripts(cmd ParsedCommand) []string {
	targets := extractNestedTargets(cmd)
	nested := make([]string, 0, len(targets.scripts)+len(targets.stdinScripts)+len(targets.cmdScripts)+len(targets.argvs))
	nested = append(nested, targets.scripts...)
	nested = append(nested, targets.stdinScripts...)
	nested = append(nested, targets.cmdScripts...)
	for _, item := range targets.argvs {
		nested = append(nested, shellQuoteJoin(item.argv))
	}
	return nested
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
	case "sh", "bash", "zsh", "dash", "fish", "ksh", "csh", "tcsh", "su":
		targets.scripts = append(targets.scripts, extractShellDashC(args)...)
		targets.scripts = append(targets.scripts, cmd.HeredocScripts...)
	case "cmd":
		targets.cmdScripts = append(targets.cmdScripts, extractCmdNestedScripts(args)...)
	case "powershell", "pwsh":
		targets.scripts = append(targets.scripts, extractPowerShellNestedScripts(args)...)
	case "find":
		for _, a := range extractFindExecArgvs(args) {
			targets.argvs = append(targets.argvs, nestedArgvTarget{argv: a})
		}
	case "fd":
		for _, a := range extractFDExecArgvs(args) {
			targets.argvs = append(targets.argvs, nestedArgvTarget{argv: a})
		}
	case "rg":
		rgScripts, rgArgvs := extractRGPreTargets(args)
		targets.scripts = append(targets.scripts, rgScripts...)
		for _, a := range rgArgvs {
			targets.argvs = append(targets.argvs, nestedArgvTarget{argv: a})
		}
	default:
		if _, isWrap := WrapperExecutables[exe]; isWrap {
			wrapped, extra := unwrapWrapperArgv(exe, args)
			if len(cmd.HeredocScripts) > 0 {
				targets.stdinScripts = append(targets.stdinScripts, extra...)
			} else {
				targets.scripts = append(targets.scripts, extra...)
			}
			if len(wrapped) > 0 {
				targets.argvs = append(targets.argvs, nestedArgvTarget{
					argv:     wrapped,
					heredocs: cmd.HeredocScripts,
				})
			}
		}
	}
	return targets
}

// unwrapWrapperArgv strips leading wrapper options and inline NAME=VALUE
// assignments (for env/sudo, including after `--` per GNU/POSIX semantics) to
// expose the true wrapped executable argv plus any `env -S` split-string payloads.
func unwrapWrapperArgv(exe string, args []string) (wrapped []string, extraScripts []string) {
	skipEnv := exe == "env" || exe == "sudo"
	valFlags := wrapperValueFlags[exe]
	idx := 0
	for idx < len(args) {
		arg := args[idx]
		if arg == "--" {
			idx++
			break
		}
		if exe == "env" && arg == "-" {
			idx++
			continue
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			nextIdx, extra := consumeWrapperFlag(exe, args, idx, valFlags)
			if extra != "" {
				trimmed := strings.TrimSpace(extra)
				if strings.HasPrefix(trimmed, "-") {
					extra = "env " + trimmed
				}
				extraScripts = append(extraScripts, extra)
			}
			idx = nextIdx
			continue
		}
		if skipEnv && EnvAssignRe.MatchString(arg) {
			idx++
			continue
		}
		break
	}

	if skipEnv {
		for idx < len(args) && EnvAssignRe.MatchString(args[idx]) {
			idx++
		}
	}
	if exe == "timeout" && idx < len(args) && !strings.HasPrefix(args[idx], "-") {
		idx++
	}
	if idx < len(args) {
		wrapped = args[idx:]
	}
	if exe == "env" && len(extraScripts) > 0 && len(wrapped) > 0 {
		tail := shellQuoteJoin(wrapped)
		baseCount := len(extraScripts)
		for i := 0; i < baseCount; i++ {
			extraScripts = append(extraScripts, extraScripts[i]+" "+tail)
		}
	}
	return wrapped, extraScripts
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
	}
	return "", idx, false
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

func extractFindExecArgvs(args []string) [][]string {
	var out [][]string
	for i := 0; i < len(args); i++ {
		if _, ok := findExecFlags[args[i]]; !ok {
			continue
		}
		start := i + 1
		end := start
		for end < len(args) && args[end] != ";" && args[end] != `\;` && args[end] != "+" {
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
		for end < len(args) && args[end] != ";" && args[end] != `\;` {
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
			if _, val, _ := strings.Cut(arg, "="); val != "" {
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

// extractCmdNestedScripts unwraps Windows cmd.exe `/c` and `/k` invocations
// (including attached forms like `/cdir` or `/k"op item get"`).
func extractCmdNestedScripts(args []string) []string {
	for i, arg := range args {
		lower := strings.ToLower(arg)
		if lower == "/c" || lower == "/k" {
			if i+1 < len(args) {
				return []string{joinTail(args[i+1:])}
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

// extractPowerShellNestedScripts unwraps powershell/pwsh command invocations
// across `-Command` / `-c` / `-cmd`, `-EncodedCommand` / `-ec` (UTF-16LE base64
// with leading BOM stripping), and positional script arguments after skipping
// value-taking flags (such as `-ExecutionPolicy Bypass`).
func extractPowerShellNestedScripts(args []string) []string {
	idx := 0
	for idx < len(args) {
		arg := args[idx]
		if arg == "--" {
			if idx+1 < len(args) {
				return []string{joinTail(args[idx+1:])}
			}
			return nil
		}
		flagName, inlineVal, ok := splitPowerShellFlag(arg)
		if !ok {
			return []string{joinTail(args[idx:])}
		}
		tail := args[idx+1:]
		if flagName == "cmd" || strings.HasPrefix("command", flagName) {
			if inlineVal != nil {
				if *inlineVal != "" {
					return []string{*inlineVal}
				}
				return nil
			}
			if len(tail) > 0 {
				return []string{joinTail(tail)}
			}
			return nil
		}
		if flagName == "ec" || strings.HasPrefix("encodedcommand", flagName) {
			payload := ""
			if inlineVal != nil {
				payload = *inlineVal
			} else if len(tail) > 0 {
				payload = tail[0]
			}
			if decoded := decodePowerShellEncodedCommand(payload); decoded != "" {
				return []string{decoded}
			}
			return nil
		}
		if strings.HasPrefix("file", flagName) {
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

// decodePowerShellEncodedCommand decodes PowerShell's Base64 UTF-16LE payload
// and strips leading U+FEFF BOM runes so BOM-prefixed payloads cannot obscure
// an L3 executable name such as "\ufeffop item get secret".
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
	if sepIdx := strings.IndexAny(body, "=:"); sepIdx >= 0 {
		name = strings.ToLower(body[:sepIdx])
		val := body[sepIdx+1:]
		inlineVal = &val
	} else {
		name = strings.ToLower(body)
	}
	if name == "" || (!safefs.IsASCIIAlpha(name[0]) && name != "?") {
		return "", nil, false
	}
	return name, inlineVal, true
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

func joinTail(args []string) string {
	if len(args) == 1 {
		return args[0]
	}
	return strings.Join(args, " ")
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

// CandidatePath pairs a path token extracted from a shell subcommand with
// whether the command references it as a write target.
type CandidatePath struct {
	Path    string
	IsWrite bool
}

// ExtractCandidatePaths collects redirection targets, path-like arguments, and
// embedded substitution tokens from a parsed subcommand for realpath inspection.
func ExtractCandidatePaths(cmd ParsedCommand, cwd string) []CandidatePath {
	candidates := make([]CandidatePath, 0, len(cmd.Redirections)+len(cmd.Argv))
	for _, r := range cmd.Redirections {
		if (r.Operator == ">&" || r.Operator == "<&") && isAllDigits(r.Target) {
			continue
		}
		candidates = append(candidates, CandidatePath{Path: r.Target, IsWrite: r.IsOutput})
	}
	candidates = appendArgCandidates(candidates, cmd.Argv, cwd)
	for _, snippet := range cmd.EmbeddedSnippets {
		for _, piece := range subTokenRe.FindAllString(snippet, -1) {
			if looksLikePath(piece, cwd) {
				candidates = append(candidates, CandidatePath{Path: piece, IsWrite: false})
			}
		}
	}
	return candidates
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
		if isFileCmd && arg != "" && arg != "-" && (afterDoubleDash || !strings.HasPrefix(arg, "-")) &&
			(HasNTFSADSSyntax(arg) || HasTrailingDotOrSpacePath(arg) || HasWindowsReservedDeviceNamePath(arg)) {
			dst = append(dst, CandidatePath{Path: arg, IsWrite: false})
		}
	}
	return dst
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
	if len(word) >= 2 && safefs.IsASCIIAlpha(word[0]) && word[1] == ':' {
		return true
	}
	if cleanedBase == ".env" || cleanedBase == ".envrc" || cleanedBase == ".git" ||
		strings.HasPrefix(cleanedBase, ".env.") || hasKeyFileExt(cleanedBase) {
		return true
	}
	return strings.Contains(lower, "$ello_home") || strings.Contains(lower, "${ello_home}") ||
		strings.Contains(lower, "ello.db") || HasExplicitNTFSADSType(word)
}

func hasFilenameSmugglingMarker(word string) bool {
	if HasWindowsReservedDeviceNamePath(word) {
		return true
	}
	// Detect OS- and disk-existence-independent filename smuggling (trailing
	// dot/space or named NTFS ADS on a filename-shaped token such as
	// "foo.txt.", "notes.txt ", "nonexistent.txt:stream") without flagging
	// everyday prose or non-path tokens ("done.", "hello ", "key:value").
	if HasTrailingDotOrSpacePath(word) && hasFilenameDotExt(strings.TrimRight(word, ". ")) {
		return true
	}
	if strings.ContainsRune(word, ':') && HasNTFSADSSyntax(word) {
		prefix, _, _ := strings.Cut(word, ":")
		return hasFilenameDotExt(strings.TrimRight(prefix, ". "))
	}
	return false
}

func hasFilenameDotExt(token string) bool {
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return false
	}
	dot := strings.LastIndexByte(token, '.')
	if dot <= 0 || dot >= len(token)-1 {
		return false
	}
	ext := token[dot+1:]
	if len(ext) > 10 || !safefs.IsASCIIAlpha(ext[0]) {
		return false
	}
	for i := 1; i < len(ext); i++ {
		ch := ext[i]
		if !safefs.IsASCIIAlpha(ch) && (ch < '0' || ch > '9') {
			return false
		}
	}
	return true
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

func pathExistsLstat(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// isGitObjectRevspec recognizes read-only git "<rev>:<path>" object references
// (such as "HEAD:README.md" or "origin/main:src/main.py") so they are not
// falsely flagged as Windows NTFS ADS paths.
func isGitObjectRevspec(arg, cwd string) bool {
	if strings.HasPrefix(arg, "-") || strings.ContainsRune(arg, '\\') ||
		!strings.ContainsRune(arg, ':') || strings.Contains(arg, "..") ||
		(len(arg) >= 2 && safefs.IsASCIIAlpha(arg[0]) && arg[1] == ':') ||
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
	revLower, objLower := strings.ToLower(rev), strings.ToLower(objPath)
	revBase := strings.TrimRight(lastSlashSegment(revLower), ". ")
	objBase := strings.TrimRight(lastSlashSegment(objLower), ". ")
	if revBase == ".env" || revBase == ".envrc" || revBase == ".git" || strings.HasPrefix(revBase, ".env.") {
		return false
	}
	if strings.Contains("/"+revLower+"/", "/.git/") || strings.Contains("/"+revLower+"/", "/.ssh/") {
		return false
	}
	if strings.Contains(revLower, "ello.db") || strings.Contains(objLower, "ello.db") {
		return false
	}
	if objBase == ".env" || objBase == ".envrc" || strings.HasPrefix(objBase, ".env.") || hasKeyFileExt(objBase) {
		return false
	}
	return true
}

func hasKeyFileExt(nameLower string) bool {
	for ext := range KeyFileExts {
		if strings.HasSuffix(nameLower, ext) {
			return true
		}
	}
	return false
}

func lastSlashSegment(s string) string {
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 {
		return s[idx+1:]
	}
	return s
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

// ResolveCWDForScan resolves the canonical working directory used by heuristic
// path-existence scanning.
func ResolveCWDForScan(cwd string, allowedRoots []string) string {
	if strings.TrimSpace(cwd) != "" {
		return RealpathClean(ExpandHome(safefs.StripExtendedPrefix(cwd)))
	}
	if len(allowedRoots) > 0 && strings.TrimSpace(allowedRoots[0]) != "" {
		return RealpathClean(ExpandHome(safefs.StripExtendedPrefix(allowedRoots[0])))
	}
	return ""
}

// HasExplicitNTFSADSType reports whether rawPath contains an explicit NTFS
// attribute stream suffix such as ::$DATA or ::$INDEX_ALLOCATION.
func HasExplicitNTFSADSType(rawPath string) bool {
	rem := stripDrivePrefixForADS(rawPath)
	if !strings.Contains(rem, "::$") {
		return false
	}
	for _, seg := range SplitSlashSegments(rem) {
		if ntfsExplicitADSSegmentRe.MatchString(seg) {
			return true
		}
	}
	return false
}

// HasNTFSADSSyntax detects real Windows NTFS Alternate Data Stream syntax
// (file::$TYPE, file:stream, or file:stream:$TYPE) while excluding pytest node
// IDs (a.py::test_b, a.py::TestCls::test_bar) and trailing lone colons (error:).
func HasNTFSADSSyntax(rawPath string) bool {
	rem := stripDrivePrefixForADS(rawPath)
	if !strings.ContainsRune(rem, ':') {
		return false
	}
	segs := SplitSlashSegments(rem)
	if len(segs) == 0 {
		return false
	}
	for _, seg := range segs[:len(segs)-1] {
		if segmentHasNTFSADS(seg, false) {
			return true
		}
	}
	return segmentHasNTFSADS(segs[len(segs)-1], true)
}

func segmentHasNTFSADS(seg string, allowNamedStream bool) bool {
	if !strings.ContainsRune(seg, ':') {
		return false
	}
	if ntfsExplicitADSSegmentRe.MatchString(seg) {
		return true
	}
	if !allowNamedStream {
		return false
	}
	base, rest, _ := strings.Cut(seg, ":")
	if base == "" || rest == "" || strings.HasPrefix(rest, ":") {
		return false
	}
	if !strings.ContainsRune(rest, ':') {
		return true
	}
	streamName, streamType, _ := strings.Cut(rest, ":")
	return streamName != "" && ntfsADSTypeRe.MatchString(streamType)
}

func stripDrivePrefixForADS(raw string) string {
	stripped := safefs.StripExtendedPrefix(raw)
	if len(stripped) >= 2 && safefs.IsASCIIAlpha(stripped[0]) && stripped[1] == ':' {
		return stripped[2:]
	}
	return stripped
}

// SplitSlashSegments splits raw on both '/' and '\' and drops empty segments.
func SplitSlashSegments(raw string) []string {
	parts := strings.Split(strings.ReplaceAll(raw, `\`, "/"), "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// HasTrailingDotOrSpacePath reports whether any non-dot segment of rawPath ends
// with a trailing '.' or ' ' (stripping any NTFS ADS suffix first).
func HasTrailingDotOrSpacePath(rawPath string) bool {
	rem := stripDrivePrefixForADS(rawPath)
	for _, seg := range SplitSlashSegments(rem) {
		if seg == "." || seg == ".." {
			continue
		}
		base, _, _ := strings.Cut(seg, ":")
		if safefs.HasTrailingDotOrSpace(base) {
			return true
		}
	}
	return false
}

// HasWindowsReservedDeviceNamePath reports whether any segment of rawPath names
// a Windows reserved DOS device (CON, PRN, AUX, NUL, COM1-9, LPT1-9).
func HasWindowsReservedDeviceNamePath(rawPath string) bool {
	rem := stripDrivePrefixForADS(rawPath)
	for _, seg := range SplitSlashSegments(rem) {
		if safefs.IsWindowsReservedDeviceName(seg) {
			return true
		}
	}
	return false
}

// ExpandHome expands a leading "~" or "~/" (or "~\") against os.UserHomeDir.
func ExpandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return home + p[1:]
		}
	}
	return p
}

// RealpathClean resolves symlinks on p (or its deepest existing ancestor when p
// does not yet exist) and strips Windows extended prefixes.
func RealpathClean(p string) string {
	cleaned := filepath.Clean(safefs.StripExtendedPrefix(p))
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = safefs.StripExtendedPrefix(abs)
	}
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return filepath.Clean(safefs.StripExtendedPrefix(resolved))
	}
	cur := cleaned
	var tail []string
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			base := filepath.Clean(safefs.StripExtendedPrefix(resolved))
			for i := len(tail) - 1; i >= 0; i-- {
				base = filepath.Join(base, tail[i])
			}
			return filepath.Clean(base)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return cleaned
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

// NormCasePath returns a cleaned path lowercased on Windows for case-insensitive
// containment comparisons.
func NormCasePath(p string) string {
	cleaned := filepath.Clean(safefs.StripExtendedPrefix(p))
	if runtime.GOOS == "windows" {
		return strings.ToLower(cleaned)
	}
	return cleaned
}

// IsAbsCrossPlatform reports whether p is an absolute POSIX or Windows path.
func IsAbsCrossPlatform(p string) bool {
	if filepath.IsAbs(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		return true
	}
	return len(p) >= 3 && safefs.IsASCIIAlpha(p[0]) && p[1] == ':' && (p[2] == '/' || p[2] == '\\')
}
