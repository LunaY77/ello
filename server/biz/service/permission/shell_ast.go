package permission

import (
	"context"
	"fmt"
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
	_ = ctx
	return a.analyzeDepth(command, policy, 0)
}

func (a *ShellCommandAnalyzer) analyzeDepth(command string, policy *Policy, depth int) ShellAnalysisResult {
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
	tokens, err := TokenizePOSIX(command, preserveWin)
	if err != nil {
		return a.parseFailureResult(command, err, policy, depth)
	}
	parsedCmds, operators, hasSubshell, err := ParseTokens(tokens)
	if err != nil {
		return a.parseFailureResult(command, err, policy, depth)
	}
	if len(parsedCmds) == 0 {
		return ShellAnalysisResult{
			RawCommand: command,
			ParseError: "No executable command found.",
			RiskLevel:  RiskL2,
			IsSafeL1:   false,
			Reasons:    []string{"Command contains no executable subcommands."},
		}
	}
	return a.evaluateAST(command, parsedCmds, operators, hasSubshell, policy, depth)
}

func (a *ShellCommandAnalyzer) parseFailureResult(
	command string,
	err error,
	policy *Policy,
	depth int,
) ShellAnalysisResult {
	if l3Reasons := a.scanRawCommandForL3(command, policy, depth); len(l3Reasons) > 0 {
		return ShellAnalysisResult{
			RawCommand: command,
			ParseError: err.Error(),
			RiskLevel:  RiskL3,
			IsSafeL1:   false,
			Reasons:    dedupeStrings(l3Reasons),
		}
	}
	return ShellAnalysisResult{
		RawCommand: command,
		ParseError: err.Error(),
		RiskLevel:  RiskL2,
		IsSafeL1:   false,
		Reasons:    []string{fmt.Sprintf("Shell parse failure escalates to L2 approval: %s", err.Error())},
	}
}

// scanRawCommandForL3 performs a best-effort fail-closed L3 scan on shell text
// that failed strict POSIX tokenization (for example an apostrophe inside a
// cmd/bash snippet such as `echo it's && op item get secret`) so syntax
// mismatches can never downgrade an embedded L3 CLI, nested shell, wrapper, or
// protected path to L2.
func (a *ShellCommandAnalyzer) scanRawCommandForL3(command string, policy *Policy, depth int) []string {
	effectivePolicy := Policy{}
	if policy != nil {
		effectivePolicy = *policy
	}
	scanCWD := ResolveCWDForScan(&effectivePolicy)
	trimmedCommand := strings.TrimSpace(command)
	var reasons []string
	for _, seg := range splitRawShellSegments(command) {
		reasons = append(reasons, a.scanRawSegmentForL3(seg, trimmedCommand, scanCWD, effectivePolicy, depth)...)
	}
	return reasons
}

func (a *ShellCommandAnalyzer) tryStrictSegmentL3(
	seg string,
	effectivePolicy *Policy,
	depth int,
) ([]string, bool) {
	if depth >= maxNestedShellDepth {
		return []string{"Nested shell/wrapper recursion depth exceeded maximum limit; hard-blocked (L3)."}, true
	}
	tokens, tokErr := TokenizePOSIX(seg, effectivePolicy.PreserveWinBackslash)
	if tokErr != nil {
		return nil, false
	}
	parsedCmds, operators, hasSubshell, parseErr := ParseTokens(tokens)
	if parseErr != nil || len(parsedCmds) == 0 {
		return nil, false
	}
	res := a.evaluateAST(seg, parsedCmds, operators, hasSubshell, effectivePolicy, depth+1)
	if res.RiskLevel == RiskL3 {
		return res.Reasons, true
	}
	return nil, true
}

func (a *ShellCommandAnalyzer) scanRawSegmentForL3(
	seg, trimmedCommand, scanCWD string,
	effectivePolicy Policy,
	depth int,
) []string {
	// If the split segment is strictly smaller than the failing input and parses
	// cleanly, delegate to the full AST/nested analyzer so multi-layer wrappers,
	// -enc payloads, find -exec, and nested shells cannot bypass L3.
	if seg != trimmedCommand {
		if strictReasons, parsed := a.tryStrictSegmentL3(seg, &effectivePolicy, depth); parsed {
			return strictReasons
		}
	}

	words := stripLeadingEnvAssignments(lenientSplitWords(seg))
	if len(words) == 0 {
		return nil
	}
	var reasons []string
	if reason, hit := IsL3ShellCommand(words[0], words[1:]); hit {
		reasons = append(reasons, reason)
	}
	for _, w := range words {
		if !looksLikePath(w, scanCWD) {
			continue
		}
		if chk := InspectPath(w, effectivePolicy, false); chk.RiskLevel == RiskL3 {
			reasons = append(reasons, chk.Reason)
		}
	}
	var nestedReasons []string
	if a.checkNestedScripts(ParsedCommand{Argv: words}, &effectivePolicy, depth, RiskL2, &nestedReasons) == RiskL3 {
		reasons = append(reasons, nestedReasons...)
	}
	return reasons
}

func splitRawShellSegments(command string) []string {
	var segs []string
	var cur strings.Builder
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			segs = append(segs, s)
		}
		cur.Reset()
	}
	for i := 0; i < len(command); i++ {
		ch := command[i]
		if ch == ';' || ch == '\n' || ch == '|' || ch == '&' || ch == '(' || ch == ')' {
			flush()
			continue
		}
		cur.WriteByte(ch)
	}
	flush()
	return segs
}

func lenientSplitWords(seg string) []string {
	raw := strings.Fields(seg)
	out := make([]string, 0, len(raw))
	for _, w := range raw {
		cleaned := strings.Trim(w, `"'`)
		if cleaned != "" {
			out = append(out, cleaned)
		}
	}
	return out
}

func stripLeadingEnvAssignments(words []string) []string {
	idx := 0
	for idx < len(words) && EnvAssignRe.MatchString(words[idx]) {
		idx++
	}
	return words[idx:]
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

func collectStructuralFlags(parsedCmds []ParsedCommand, operators []string, hasSubshell bool) structuralFlags {
	flags := structuralFlags{
		hasCompound: len(parsedCmds) > 1,
		hasSubshell: hasSubshell,
	}
	for _, op := range operators {
		switch op {
		case "&&", "||", ";", "\n":
			flags.hasCompound = true
		case "|", "|&":
			flags.hasPipe = true
		case "&":
			flags.hasBackground = true
		}
	}
	for _, cmd := range parsedCmds {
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
	parsedCmds []ParsedCommand,
	operators []string,
	hasSubshell bool,
	policy *Policy,
	depth int,
) ShellAnalysisResult {
	effectivePolicy := Policy{}
	if policy != nil {
		effectivePolicy = *policy
	}
	if IsSafeElloHostPrimitive(parsedCmds, operators, hasSubshell, &effectivePolicy) {
		return ShellAnalysisResult{
			RawCommand: rawCommand,
			Subcommands: []ShellSubcommandInfo{{
				Executable: "ello",
				Argv:       append([]string(nil), parsedCmds[0].Argv...),
				IsSafe:     true,
			}},
			RiskLevel:           RiskL0,
			IsSafeL1:            true,
			IsElloHostPrimitive: true,
		}
	}

	flags := collectStructuralFlags(parsedCmds, operators, hasSubshell)
	reasons := flags.reasons()
	highestRisk := RiskL1
	if len(reasons) > 0 {
		highestRisk = RiskL2
	}

	scanCWD := ResolveCWDForScan(&effectivePolicy)
	subInfos := make([]ShellSubcommandInfo, 0, len(parsedCmds))
	var refPaths []string
	hasWrapper := false

	for _, cmd := range parsedCmds {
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
		Operators:              append([]string(nil), operators...),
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

func (a *ShellCommandAnalyzer) analyzeArgv(argv []string, policy *Policy, depth int) ShellAnalysisResult {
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
	parsedCmds := []ParsedCommand{{Argv: append([]string(nil), argv...)}}
	return a.evaluateAST(strings.Join(argv, " "), parsedCmds, nil, false, policy, depth)
}

func (a *ShellCommandAnalyzer) checkNestedScripts(
	cmd ParsedCommand,
	effectivePolicy *Policy,
	depth int,
	current RiskLevel,
	reasons *[]string,
) RiskLevel {
	targets := extractNestedTargets(cmd)
	if len(targets.scripts) == 0 && len(targets.cmdScripts) == 0 && len(targets.argvs) == 0 {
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
	for _, argv := range targets.argvs {
		res := a.analyzeArgv(argv, effectivePolicy, depth+1)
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
