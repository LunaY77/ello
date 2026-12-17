package permission

import "strings"

var (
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
)

type nestedArgvTarget struct {
	argv     []string
	heredocs []string
}

// nestedExecTargets separates raw script strings (which require shell lexing)
// from pre-tokenized argv slices (which are evaluated directly without
// shellQuoteJoin round-tripping across POSIX/Windows quote semantics).
type nestedExecTargets struct {
	scripts      []string
	stdinScripts []string
	cmdScripts   []string
	argvs        []nestedArgvTarget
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
		targets.scripts = append(targets.scripts, cmd.HeredocScripts...)
		return targets
	case "cmd":
		targets.cmdScripts = append(targets.cmdScripts, extractCmdNestedScripts(args)...)
		return targets
	case "powershell", "pwsh":
		targets.scripts = append(targets.scripts, extractPowerShellNestedScripts(args)...)
		return targets
	case "find":
		for _, a := range extractFindExecArgvs(args) {
			targets.argvs = append(targets.argvs, nestedArgvTarget{argv: a})
		}
		return targets
	case "fd":
		for _, a := range extractFDExecArgvs(args) {
			targets.argvs = append(targets.argvs, nestedArgvTarget{argv: a})
		}
		return targets
	case "rg":
		rgScripts, rgArgvs := extractRGPreTargets(args)
		targets.scripts = append(targets.scripts, rgScripts...)
		for _, a := range rgArgvs {
			targets.argvs = append(targets.argvs, nestedArgvTarget{argv: a})
		}
		return targets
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
		return targets
	}
}

// ExtractNestedScripts extracts embedded scripts from eval, sh/bash/zsh/csh/tcsh -c,
// cmd /c /k, powershell/pwsh (-Command, -EncodedCommand, positional args),
// find -exec / fd -x / rg --pre, and wrapper executables (env, sudo, timeout, xargs, etc.).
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
