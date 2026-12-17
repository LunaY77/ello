package permission

import (
	"context"
	"strings"
)

const maxNestedShellDepth = 5

// ShellCommandAnalyzer performs POSIX/Windows Shell Token/AST security
// analysis, recursively inspecting nested shell invocations and all referenced
// filesystem paths so L3 guardrails cannot be bypassed.
type ShellCommandAnalyzer struct{}

// NewShellCommandAnalyzer returns a ready-to-use ShellCommandAnalyzer.
func NewShellCommandAnalyzer() *ShellCommandAnalyzer {
	return &ShellCommandAnalyzer{}
}

// Analyze parses and evaluates a single shell command against policy.
func (a *ShellCommandAnalyzer) Analyze(ctx context.Context, command string, policy *Policy) ShellAnalysisResult {
	if ctx != nil && ctx.Err() != nil {
		return ShellAnalysisResult{
			RawCommand: command,
			ParseError: ctx.Err().Error(),
			RiskLevel:  RiskL2,
			IsSafeL1:   false,
			Reasons:    []string{"Shell analysis cancelled before completion; escalating to L2 approval."},
		}
	}
	return a.analyzeDepth(command, policy, 0)
}

func (a *ShellCommandAnalyzer) analyzeDepth(command string, policy *Policy, depth int) ShellAnalysisResult {
	return a.analyzeDepthWithHeredocs(command, nil, policy, depth)
}

func (a *ShellCommandAnalyzer) analyzeDepthWithHeredocs(
	command string,
	inheritedHeredocs []string,
	policy *Policy,
	depth int,
) ShellAnalysisResult {
	if strings.TrimSpace(command) == "" {
		return ShellAnalysisResult{
			RawCommand: command,
			ParseError: "Empty command.",
			RiskLevel:  RiskL2,
			IsSafeL1:   false,
			Reasons:    []string{"Empty command escalates to L2 approval."},
		}
	}
	if strings.ContainsRune(command, '\x00') {
		return ShellAnalysisResult{
			RawCommand: command,
			ParseError: "Null byte in command.",
			RiskLevel:  RiskL3,
			IsSafeL1:   false,
			Reasons:    []string{"Null byte in shell command is hard-blocked (L3)."},
		}
	}

	var preserveWin *bool
	if policy != nil {
		preserveWin = policy.PreserveWinBackslash
	}
	parsed, err := ParseShellAST(command, preserveWin)
	if err != nil {
		return a.parseFailureResult(command, err, policy, depth)
	}
	if len(parsed.Commands) == 0 {
		return ShellAnalysisResult{
			RawCommand: command,
			ParseError: "No executable command found.",
			RiskLevel:  RiskL2,
			IsSafeL1:   false,
			Reasons:    []string{"Command contains no executable subcommands."},
		}
	}
	if len(inheritedHeredocs) > 0 {
		for i := range parsed.Commands {
			if len(parsed.Commands[i].Argv) > 0 {
				parsed.Commands[i].HeredocScripts = append(parsed.Commands[i].HeredocScripts, inheritedHeredocs...)
			}
		}
	}
	return a.evaluateAST(command, parsed, policy, depth)
}

type structuralFlags struct {
	hasCompound    bool
	hasPipe        bool
	hasSubshell    bool
	hasCmdSub      bool
	hasVarExp      bool
	hasProcSub     bool
	hasOutputRedir bool
	hasAnyRedir    bool
	hasBackground  bool
	hasEnvOverride bool
}

func collectStructuralFlags(parsed *ParsedShellAST) structuralFlags {
	flags := structuralFlags{
		hasCompound: parsed.HasCompound || len(parsed.Commands) > 1,
		hasSubshell: parsed.HasSubshell,
	}
	for _, op := range parsed.Operators {
		switch op {
		case "&&", "||", ";", "\n":
			flags.hasCompound = true
		case "|", "|&":
			flags.hasPipe = true
		case "&":
			flags.hasBackground = true
		}
	}
	for _, cmd := range parsed.Commands {
		mergeCommandStructuralFlags(&flags, cmd)
	}
	return flags
}

func mergeCommandStructuralFlags(flags *structuralFlags, cmd ParsedCommand) {
	flags.hasCmdSub = flags.hasCmdSub || cmd.HasCmdSub
	flags.hasVarExp = flags.hasVarExp || cmd.HasVarExp
	flags.hasProcSub = flags.hasProcSub || cmd.HasProcSub
	flags.hasEnvOverride = flags.hasEnvOverride || len(cmd.EnvAssignments) > 0
	if len(cmd.Redirections) > 0 {
		flags.hasAnyRedir = true
		for _, r := range cmd.Redirections {
			if r.IsOutput {
				flags.hasOutputRedir = true
			}
		}
	}
}

func (f structuralFlags) reasons() []string {
	var out []string
	if f.hasSubshell {
		out = append(out, "Subshell/group execution requires L2 approval.")
	}
	if f.hasCmdSub {
		out = append(out, "Command substitution ($() or backticks) requires L2 approval.")
	}
	if f.hasVarExp {
		out = append(out, "Shell variable/parameter expansion requires L2 approval.")
	}
	if f.hasProcSub {
		out = append(out, "Process substitution (<() or >()) requires L2 approval.")
	}
	if f.hasAnyRedir {
		out = append(out, "Shell I/O redirection requires L2 approval.")
	}
	if f.hasBackground {
		out = append(out, "Background execution (&) requires L2 approval.")
	}
	if f.hasEnvOverride {
		out = append(out, "Inline environment variable override requires L2 approval.")
	}
	return out
}

func (a *ShellCommandAnalyzer) evaluateAST(
	rawCommand string,
	parsed *ParsedShellAST,
	policy *Policy,
	depth int,
) ShellAnalysisResult {
	effectivePolicy := Policy{}
	if policy != nil {
		effectivePolicy = *policy
	}
	if !parsed.HasCompound && IsSafeElloHostPrimitive(parsed.Commands, parsed.Operators, parsed.HasSubshell, &effectivePolicy) {
		return ShellAnalysisResult{
			RawCommand: rawCommand,
			Subcommands: []ShellSubcommandInfo{{
				Executable: "ello",
				Argv:       append([]string(nil), parsed.Commands[0].Argv...),
				IsSafe:     true,
			}},
			RiskLevel:           RiskL0,
			IsSafeL1:            true,
			IsElloHostPrimitive: true,
		}
	}

	flags := collectStructuralFlags(parsed)
	reasons := flags.reasons()
	highestRisk := RiskL1
	if len(reasons) > 0 {
		highestRisk = RiskL2
	}

	scanCWD := ResolveCWDForScan(&effectivePolicy)
	subInfos := make([]ShellSubcommandInfo, 0, len(parsed.Commands))
	var refPaths []string
	hasWrapper := false

	for _, cmd := range parsed.Commands {
		info, cmdRisk, isWrap := evaluateSubcommand(cmd, effectivePolicy.ExtraSafeCommands, &reasons)
		subInfos = append(subInfos, info)
		highestRisk = MaxRisk(highestRisk, cmdRisk)
		hasWrapper = hasWrapper || isWrap

		highestRisk = checkCommandPaths(cmd, scanCWD, effectivePolicy, &refPaths, highestRisk, &reasons)
		highestRisk = a.checkNestedScripts(cmd, &effectivePolicy, depth, highestRisk, &reasons)
	}

	return ShellAnalysisResult{
		RawCommand:             rawCommand,
		Subcommands:            subInfos,
		Operators:              append([]string(nil), parsed.Operators...),
		HasCompound:            flags.hasCompound,
		HasPipe:                flags.hasPipe,
		HasSubshell:            flags.hasSubshell,
		HasCommandSubstitution: flags.hasCmdSub,
		HasVariableExpansion:   flags.hasVarExp,
		HasProcessSubstitution: flags.hasProcSub,
		HasOutputRedirection:   flags.hasOutputRedir,
		HasBackground:          flags.hasBackground,
		HasEnvOverride:         flags.hasEnvOverride,
		HasWrapperExec:         hasWrapper,
		ReferencedPaths:        dedupeStrings(refPaths),
		RiskLevel:              highestRisk,
		IsSafeL1:               highestRisk == RiskL0 || highestRisk == RiskL1,
		Reasons:                dedupeStrings(reasons),
	}
}

func evaluateSubcommand(
	cmd ParsedCommand,
	extraSafe map[string]struct{},
	reasons *[]string,
) (ShellSubcommandInfo, RiskLevel, bool) {
	if len(cmd.Argv) == 0 {
		*reasons = append(*reasons, "Assignment-only or empty subcommand requires L2 approval.")
		return ShellSubcommandInfo{
			EnvAssignments: append([]string(nil), cmd.EnvAssignments...),
			Redirections:   append([]ShellRedirectionInfo(nil), cmd.Redirections...),
			InSubshell:     cmd.InSubshell,
			IsSafe:         false,
			Reason:         "No executable in subcommand.",
		}, RiskL2, false
	}

	exe := NormalizeExecutableName(cmd.Argv[0])
	args := cmd.Argv[1:]
	_, isWrap := WrapperExecutables[NormalizeExecutableName(cmd.Argv[0], true)]

	if reason, hit := checkDynamicCommandHeadL3(cmd, args); hit {
		*reasons = append(*reasons, reason)
		return ShellSubcommandInfo{
			Executable:     exe,
			Argv:           append([]string(nil), cmd.Argv...),
			EnvAssignments: append([]string(nil), cmd.EnvAssignments...),
			Redirections:   append([]ShellRedirectionInfo(nil), cmd.Redirections...),
			InSubshell:     cmd.InSubshell,
			IsSafe:         false,
			Reason:         reason,
		}, RiskL3, isWrap
	}

	if l3Reason, hit := IsL3ShellCommand(exe, args); hit {
		*reasons = append(*reasons, l3Reason)
		return ShellSubcommandInfo{
			Executable:     exe,
			Argv:           append([]string(nil), cmd.Argv...),
			EnvAssignments: append([]string(nil), cmd.EnvAssignments...),
			Redirections:   append([]ShellRedirectionInfo(nil), cmd.Redirections...),
			InSubshell:     cmd.InSubshell,
			IsSafe:         false,
			Reason:         l3Reason,
		}, RiskL3, isWrap
	}

	safe, reason := EvaluateExecutable(exe, args, extraSafe)
	if !safe && reason != "" {
		*reasons = append(*reasons, reason)
	}
	risk := RiskL2
	if safe {
		risk = RiskL1
	}
	return ShellSubcommandInfo{
		Executable:     exe,
		Argv:           append([]string(nil), cmd.Argv...),
		EnvAssignments: append([]string(nil), cmd.EnvAssignments...),
		Redirections:   append([]ShellRedirectionInfo(nil), cmd.Redirections...),
		InSubshell:     cmd.InSubshell,
		IsSafe:         safe,
		Reason:         reason,
	}, risk, isWrap
}

func checkCommandPaths(
	cmd ParsedCommand,
	scanCWD string,
	effectivePolicy Policy,
	refPaths *[]string,
	current RiskLevel,
	reasons *[]string,
) RiskLevel {
	highest := current
	for _, cand := range ExtractCandidatePaths(cmd, scanCWD) {
		*refPaths = append(*refPaths, cand.Path)
		chk := InspectPath(cand.Path, effectivePolicy, cand.IsWrite)
		switch chk.RiskLevel {
		case RiskL3:
			*reasons = append(*reasons, chk.Reason)
			highest = RiskL3
		case RiskL2:
			*reasons = append(*reasons, chk.Reason)
			highest = MaxRisk(highest, RiskL2)
		}
	}
	return highest
}

func (a *ShellCommandAnalyzer) analyzeArgv(argv, heredocs []string, policy *Policy, depth int) ShellAnalysisResult {
	if len(argv) == 0 {
		return ShellAnalysisResult{
			ParseError: "Empty wrapped command.",
			RiskLevel:  RiskL2,
			IsSafeL1:   false,
			Reasons:    []string{"Empty wrapped command escalates to L2 approval."},
		}
	}
	for _, arg := range argv {
		if strings.ContainsRune(arg, '\x00') {
			return ShellAnalysisResult{
				RawCommand: strings.Join(argv, " "),
				ParseError: "Null byte in wrapped command.",
				RiskLevel:  RiskL3,
				IsSafeL1:   false,
				Reasons:    []string{"Null byte in shell command is hard-blocked (L3)."},
			}
		}
	}
	parsed := &ParsedShellAST{Commands: []ParsedCommand{{
		Argv:           append([]string(nil), argv...),
		HeredocScripts: append([]string(nil), heredocs...),
	}}}
	return a.evaluateAST(strings.Join(argv, " "), parsed, policy, depth)
}

// checkDynamicCommandHeadL3 conservatively blocks command-substitution
// obfuscation in executable position (e.g. `$(printf op) item get secret`) and
// unresolved variable command heads combined with vault/keychain subcommand
// signatures so dynamic first words cannot evade L3 blocking.
func checkDynamicCommandHeadL3(cmd ParsedCommand, args []string) (string, bool) {
	if cmd.Argv0HasCmdSub {
		return "Hard-blocked L3 dynamic command substitution in executable position.", true
	}
	// Evaluate fallback/alternate words extracted from parameter expansions in
	// argv[0] (e.g. `${UNSET:-op} read secret`, `${UNSET:-op} vault list`).
	for _, cand := range cmd.Argv0Candidates {
		if reason, hit := IsL3ShellCommand(cand, args); hit {
			return reason, true
		}
	}
	if !cmd.Argv0UnresolvedVar {
		return "", false
	}
	positional := make([]string, 0, len(args))
	for _, arg := range args {
		lower := strings.ToLower(arg)
		if strings.HasPrefix(lower, "op://") {
			return "Hard-blocked L3 dynamic executable referencing credential vault URI.", true
		}
		if !strings.HasPrefix(arg, "-") {
			positional = append(positional, lower)
		}
	}
	for i, tok := range positional {
		if _, isSec := l3SecuritySubcommands[tok]; isSec {
			return "Hard-blocked L3 dynamic executable invoking keychain subcommand.", true
		}
		if i+1 < len(positional) && tok == "item" && positional[i+1] == "get" {
			return "Hard-blocked L3 dynamic executable invoking vault item retrieval.", true
		}
		if i+1 < len(positional) && tok == "vault" && (positional[i+1] == "list" || positional[i+1] == "get") {
			return "Hard-blocked L3 dynamic executable invoking vault enumeration.", true
		}
	}
	return "", false
}

func (a *ShellCommandAnalyzer) checkNestedScripts(
	cmd ParsedCommand,
	effectivePolicy *Policy,
	depth int,
	current RiskLevel,
	reasons *[]string,
) RiskLevel {
	targets := extractNestedTargets(cmd)
	if len(targets.scripts) == 0 && len(targets.stdinScripts) == 0 && len(targets.cmdScripts) == 0 && len(targets.argvs) == 0 {
		return current
	}
	// Fail-closed when wrapper/shell nesting exceeds the recursion budget so
	// deeply nested wrappers (e.g. 6x env) can never downgrade an L3 command.
	if depth >= maxNestedShellDepth {
		*reasons = append(*reasons, "Nested shell/wrapper recursion depth exceeded maximum limit; hard-blocked (L3).")
		return RiskL3
	}
	highest := current
	for _, nested := range targets.scripts {
		res := a.analyzeDepth(nested, effectivePolicy, depth+1)
		if res.RiskLevel == RiskL3 {
			highest = RiskL3
			*reasons = append(*reasons, res.Reasons...)
		}
	}
	for _, nested := range targets.stdinScripts {
		res := a.analyzeDepthWithHeredocs(nested, cmd.HeredocScripts, effectivePolicy, depth+1)
		if res.RiskLevel == RiskL3 {
			highest = RiskL3
			*reasons = append(*reasons, res.Reasons...)
		}
	}
	for _, nested := range targets.cmdScripts {
		res := a.analyzeDepth(nested, effectivePolicy, depth+1)
		if res.RiskLevel == RiskL3 {
			highest = RiskL3
			*reasons = append(*reasons, res.Reasons...)
			continue
		}
		// Windows cmd.exe does not treat single quotes as quote delimiters, so
		// paired apostrophes (e.g. `echo it's && op item get secret && echo don't`)
		// can hide compound commands from POSIX lexing while cmd.exe runs them.
		if strings.ContainsRune(nested, '\'') {
			if rawReasons := a.scanRawCommandForL3(nested, effectivePolicy, depth+1); len(rawReasons) > 0 {
				highest = RiskL3
				*reasons = append(*reasons, rawReasons...)
			}
		}
	}
	for _, item := range targets.argvs {
		res := a.analyzeArgv(item.argv, item.heredocs, effectivePolicy, depth+1)
		if res.RiskLevel == RiskL3 {
			highest = RiskL3
			*reasons = append(*reasons, res.Reasons...)
		}
	}
	return highest
}

func dedupeStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}
