// Package shell implements POSIX and Windows shell AST security analysis for
// Ello's permission engine.
//
// Commands are parsed with mvdan.cc/sh/v3/syntax (Bash dialect, with optional
// Windows backslash preservation so unquoted Windows paths such as
// C:\Users\alice\.ssh\id_rsa are never mangled) and recursively inspected across
// compound statements, redirections, heredocs, command/process substitutions,
// ANSI-C quotes ($'...'), wrapper executables (env, sudo, xargs, timeout, ...),
// and nested shells (sh -c, cmd /c, powershell -EncodedCommand).
//
// Security invariants enforced fail-closed across L0–L3 in controlled modes:
//   - L3 (HARD_BLOCKED_L3 in ask / accept_edits / smart_auto): NUL bytes,
//     credential/vault/keychain CLIs (op, bw, security, tccutil, keepassxc-cli,
//     secret-tool, kwallet-query), dynamic command substitution in executable
//     position, recursion depth overflow (> maxNestedShellDepth), and any
//     referenced L3-protected filesystem path.
//   - L2 (approval required unless full_access): syntax parse failures (after
//     running a raw fail-closed L3 scan), subshells/pipes/redirections/variable
//     expansions/background jobs/env overrides, wrappers, unknown executables,
//     mutating git/package-runner subcommands, and destructive or remote (--on)
//     ello CLI invocations.
//   - L1 (safe in smart_auto/full_access): allowlisted read-only/verification
//     commands with clean workspace paths and no structural escalations.
//   - L0 (auto-allowed in all modes): strictly controlled single read-only
//     built-in `ello` host primitives without structural complexity or risky flags.
package shell

import (
	"context"
	"strings"
)

const maxNestedShellDepth = 5

// RiskLevel classifies operation impact from read-only (L0) to hard-blocked
// security boundaries (L3, enforced in controlled permission modes).
type RiskLevel string

// Canonical operation risk levels in ascending severity order.
const (
	RiskL0 RiskLevel = "L0"
	RiskL1 RiskLevel = "L1"
	RiskL2 RiskLevel = "L2"
	RiskL3 RiskLevel = "L3"
)

// Severity returns the comparable numeric severity (0..3) of r.
func (r RiskLevel) Severity() int {
	switch r {
	case RiskL0:
		return 0
	case RiskL1:
		return 1
	case RiskL2:
		return 2
	case RiskL3:
		return 3
	default:
		return 2
	}
}

// MaxRisk returns the highest severity RiskLevel from levels, or RiskL0 when empty.
func MaxRisk(levels ...RiskLevel) RiskLevel {
	if len(levels) == 0 {
		return RiskL0
	}
	best := levels[0]
	for _, lv := range levels[1:] {
		if lv.Severity() > best.Severity() {
			best = lv
		}
	}
	return best
}

// RedirectionInfo describes a parsed POSIX shell redirection node.
type RedirectionInfo struct {
	Operator string `json:"operator"`
	FD       string `json:"fd,omitempty"`
	Target   string `json:"target"`
	IsOutput bool   `json:"is_output"`
}

// SubcommandInfo summarizes a single parsed simple shell command.
type SubcommandInfo struct {
	Executable     string            `json:"executable,omitempty"`
	Argv           []string          `json:"argv,omitempty"`
	EnvAssignments []string          `json:"env_assignments,omitempty"`
	Redirections   []RedirectionInfo `json:"redirections,omitempty"`
	InSubshell     bool              `json:"in_subshell"`
	IsSafe         bool              `json:"is_safe"`
	Reason         string            `json:"reason,omitempty"`
}

// AnalysisResult contains the complete Shell Token/AST security verdict.
type AnalysisResult struct {
	RawCommand             string           `json:"raw_command"`
	Subcommands            []SubcommandInfo `json:"subcommands,omitempty"`
	Operators              []string         `json:"operators,omitempty"`
	ParseError             string           `json:"parse_error,omitempty"`
	HasCompound            bool             `json:"has_compound"`
	HasPipe                bool             `json:"has_pipe"`
	HasSubshell            bool             `json:"has_subshell"`
	HasCommandSubstitution bool             `json:"has_command_substitution"`
	HasVariableExpansion   bool             `json:"has_variable_expansion"`
	HasProcessSubstitution bool             `json:"has_process_substitution"`
	HasOutputRedirection   bool             `json:"has_output_redirection"`
	HasBackground          bool             `json:"has_background"`
	HasEnvOverride         bool             `json:"has_env_override"`
	HasWrapperExec         bool             `json:"has_wrapper_exec"`
	ReferencedPaths        []string         `json:"referenced_paths,omitempty"`
	RiskLevel              RiskLevel        `json:"risk_level"`
	IsSafeL1               bool             `json:"is_safe_l1"`
	IsElloHostPrimitive    bool             `json:"is_ello_host_primitive"`
	Reasons                []string         `json:"reasons,omitempty"`
}

// PathInspection carries the narrow risk verdict returned by the parent
// permission package's path inspector for a candidate path referenced in shell.
type PathInspection struct {
	RiskLevel RiskLevel
	Reason    string
}

// AnalyzeOptions carries host policy context and the path inspection callback
// needed by Analyzer.Analyze without coupling shell to permission.Policy.
type AnalyzeOptions struct {
	CWD                  string
	AllowedRoots         []string
	ElloHome             string
	ExtraSafeCommands    map[string]struct{}
	PreserveWinBackslash *bool
	InspectPath          func(rawPath string, isWrite bool) PathInspection
}

// Analyzer performs POSIX/Windows Shell Token/AST security analysis,
// recursively inspecting nested shell invocations and all referenced
// filesystem paths so L3 guardrails cannot be bypassed.
type Analyzer struct{}

// NewAnalyzer returns a ready-to-use shell Analyzer.
func NewAnalyzer() *Analyzer {
	return &Analyzer{}
}

// Analyze parses and evaluates a single shell command against opts.
func (a *Analyzer) Analyze(ctx context.Context, command string, opts AnalyzeOptions) AnalysisResult {
	if ctx != nil && ctx.Err() != nil {
		return AnalysisResult{
			RawCommand: command,
			ParseError: ctx.Err().Error(),
			RiskLevel:  RiskL2,
			IsSafeL1:   false,
			Reasons:    []string{"Shell analysis cancelled before completion; escalating to L2 approval."},
		}
	}
	return a.analyzeDepthWithHeredocs(command, nil, opts, 0)
}

func (a *Analyzer) analyzeDepthWithHeredocs(
	command string,
	inheritedHeredocs []string,
	opts AnalyzeOptions,
	depth int,
) AnalysisResult {
	if strings.TrimSpace(command) == "" {
		return AnalysisResult{
			RawCommand: command,
			ParseError: "Empty command.",
			RiskLevel:  RiskL2,
			IsSafeL1:   false,
			Reasons:    []string{"Empty command escalates to L2 approval."},
		}
	}
	if strings.ContainsRune(command, '\x00') {
		return AnalysisResult{
			RawCommand: command,
			ParseError: "Null byte in command.",
			RiskLevel:  RiskL3,
			IsSafeL1:   false,
			Reasons:    []string{"Null byte in shell command is hard-blocked (L3)."},
		}
	}

	parsed, err := ParseAST(command, opts.PreserveWinBackslash)
	if err != nil {
		return a.parseFailureResult(command, err, opts, depth)
	}
	if len(parsed.Commands) == 0 {
		return AnalysisResult{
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
	return a.evaluateAST(command, parsed, opts, depth)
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

func collectStructuralFlags(parsed *ParsedAST) structuralFlags {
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
	return flags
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

func (a *Analyzer) evaluateAST(
	rawCommand string,
	parsed *ParsedAST,
	opts AnalyzeOptions,
	depth int,
) AnalysisResult {
	if !parsed.HasCompound && IsSafeElloHostPrimitive(parsed.Commands, parsed.Operators, parsed.HasSubshell, opts.ElloHome) {
		return AnalysisResult{
			RawCommand: rawCommand,
			Subcommands: []SubcommandInfo{{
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

	scanCWD := ResolveCWDForScan(opts.CWD, opts.AllowedRoots)
	subInfos := make([]SubcommandInfo, 0, len(parsed.Commands))
	var refPaths []string
	hasWrapper := false

	for _, cmd := range parsed.Commands {
		info, cmdRisk, isWrap := evaluateSubcommand(cmd, opts.ExtraSafeCommands, &reasons)
		subInfos = append(subInfos, info)
		highestRisk = MaxRisk(highestRisk, cmdRisk)
		hasWrapper = hasWrapper || isWrap

		if opts.InspectPath != nil {
			for _, cand := range ExtractCandidatePaths(cmd, scanCWD) {
				refPaths = append(refPaths, cand.Path)
				chk := opts.InspectPath(cand.Path, cand.IsWrite)
				switch chk.RiskLevel {
				case RiskL3:
					reasons = append(reasons, chk.Reason)
					highestRisk = RiskL3
				case RiskL2:
					reasons = append(reasons, chk.Reason)
					highestRisk = MaxRisk(highestRisk, RiskL2)
				}
			}
		}
		highestRisk = a.checkNestedScripts(cmd, opts, depth, highestRisk, &reasons)
	}

	return AnalysisResult{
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
		ReferencedPaths:        DedupeStrings(refPaths),
		RiskLevel:              highestRisk,
		IsSafeL1:               highestRisk == RiskL0 || highestRisk == RiskL1,
		Reasons:                DedupeStrings(reasons),
	}
}

func evaluateSubcommand(
	cmd ParsedCommand,
	extraSafe map[string]struct{},
	reasons *[]string,
) (SubcommandInfo, RiskLevel, bool) {
	if len(cmd.Argv) == 0 {
		*reasons = append(*reasons, "Assignment-only or empty subcommand requires L2 approval.")
		return SubcommandInfo{
			EnvAssignments: append([]string(nil), cmd.EnvAssignments...),
			Redirections:   append([]RedirectionInfo(nil), cmd.Redirections...),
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
		return SubcommandInfo{
			Executable:     exe,
			Argv:           append([]string(nil), cmd.Argv...),
			EnvAssignments: append([]string(nil), cmd.EnvAssignments...),
			Redirections:   append([]RedirectionInfo(nil), cmd.Redirections...),
			InSubshell:     cmd.InSubshell,
			IsSafe:         false,
			Reason:         reason,
		}, RiskL3, isWrap
	}

	if l3Reason, hit := IsL3Command(exe, args); hit {
		*reasons = append(*reasons, l3Reason)
		return SubcommandInfo{
			Executable:     exe,
			Argv:           append([]string(nil), cmd.Argv...),
			EnvAssignments: append([]string(nil), cmd.EnvAssignments...),
			Redirections:   append([]RedirectionInfo(nil), cmd.Redirections...),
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
	return SubcommandInfo{
		Executable:     exe,
		Argv:           append([]string(nil), cmd.Argv...),
		EnvAssignments: append([]string(nil), cmd.EnvAssignments...),
		Redirections:   append([]RedirectionInfo(nil), cmd.Redirections...),
		InSubshell:     cmd.InSubshell,
		IsSafe:         safe,
		Reason:         reason,
	}, risk, isWrap
}

func (a *Analyzer) analyzeArgv(argv, heredocs []string, opts AnalyzeOptions, depth int) AnalysisResult {
	if len(argv) == 0 {
		return AnalysisResult{
			ParseError: "Empty wrapped command.",
			RiskLevel:  RiskL2,
			IsSafeL1:   false,
			Reasons:    []string{"Empty wrapped command escalates to L2 approval."},
		}
	}
	for _, arg := range argv {
		if strings.ContainsRune(arg, '\x00') {
			return AnalysisResult{
				RawCommand: strings.Join(argv, " "),
				ParseError: "Null byte in wrapped command.",
				RiskLevel:  RiskL3,
				IsSafeL1:   false,
				Reasons:    []string{"Null byte in shell command is hard-blocked (L3)."},
			}
		}
	}
	parsed := &ParsedAST{Commands: []ParsedCommand{{
		Argv:           append([]string(nil), argv...),
		HeredocScripts: append([]string(nil), heredocs...),
	}}}
	return a.evaluateAST(strings.Join(argv, " "), parsed, opts, depth)
}

// checkDynamicCommandHeadL3 conservatively blocks command-substitution
// obfuscation in executable position (e.g. `$(printf op) item get secret`),
// parameter-expansion fallbacks naming an L3 CLI (`${UNSET:-op} vault list`),
// and unresolved variable command heads combined with vault/keychain subcommand
// signatures so dynamic first words cannot evade L3 blocking.
func checkDynamicCommandHeadL3(cmd ParsedCommand, args []string) (string, bool) {
	if cmd.Argv0HasCmdSub {
		return "Hard-blocked L3 dynamic command substitution in executable position.", true
	}
	for _, cand := range cmd.Argv0Candidates {
		if reason, hit := IsL3Command(cand, args); hit {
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

// checkNestedScripts recursively inspects embedded scripts, heredocs,
// cmd.exe/PowerShell sub-invocations, and wrapper argv payloads. Exceeding
// maxNestedShellDepth fails closed to RiskL3 so deeply nested wrappers (e.g.
// 6x env) can never downgrade an L3 command.
func (a *Analyzer) checkNestedScripts(
	cmd ParsedCommand,
	opts AnalyzeOptions,
	depth int,
	current RiskLevel,
	reasons *[]string,
) RiskLevel {
	targets := extractNestedTargets(cmd)
	if len(targets.scripts) == 0 && len(targets.stdinScripts) == 0 && len(targets.cmdScripts) == 0 && len(targets.argvs) == 0 {
		return current
	}
	if depth >= maxNestedShellDepth {
		*reasons = append(*reasons, "Nested shell/wrapper recursion depth exceeded maximum limit; hard-blocked (L3).")
		return RiskL3
	}
	highest := current
	for _, nested := range targets.scripts {
		res := a.analyzeDepthWithHeredocs(nested, nil, opts, depth+1)
		if res.RiskLevel == RiskL3 {
			highest = RiskL3
			*reasons = append(*reasons, res.Reasons...)
		}
	}
	for _, nested := range targets.stdinScripts {
		res := a.analyzeDepthWithHeredocs(nested, cmd.HeredocScripts, opts, depth+1)
		if res.RiskLevel == RiskL3 {
			highest = RiskL3
			*reasons = append(*reasons, res.Reasons...)
		}
	}
	for _, nested := range targets.cmdScripts {
		res := a.analyzeDepthWithHeredocs(nested, nil, opts, depth+1)
		if res.RiskLevel == RiskL3 {
			highest = RiskL3
			*reasons = append(*reasons, res.Reasons...)
			continue
		}
		// Windows cmd.exe does not treat single quotes as quote delimiters, so
		// paired apostrophes (e.g. `echo it's && op item get secret && echo don't`)
		// can hide compound commands from POSIX lexing while cmd.exe runs them.
		if strings.ContainsRune(nested, '\'') {
			if rawReasons := a.scanRawCommandForL3(nested, opts, depth+1); len(rawReasons) > 0 {
				highest = RiskL3
				*reasons = append(*reasons, rawReasons...)
			}
		}
	}
	for _, item := range targets.argvs {
		res := a.analyzeArgv(item.argv, item.heredocs, opts, depth+1)
		if res.RiskLevel == RiskL3 {
			highest = RiskL3
			*reasons = append(*reasons, res.Reasons...)
		}
	}
	return highest
}

func (a *Analyzer) parseFailureResult(
	command string,
	err error,
	opts AnalyzeOptions,
	depth int,
) AnalysisResult {
	if l3Reasons := a.scanRawCommandForL3(command, opts, depth); len(l3Reasons) > 0 {
		return AnalysisResult{
			RawCommand: command,
			ParseError: err.Error(),
			RiskLevel:  RiskL3,
			IsSafeL1:   false,
			Reasons:    DedupeStrings(l3Reasons),
		}
	}
	return AnalysisResult{
		RawCommand: command,
		ParseError: err.Error(),
		RiskLevel:  RiskL2,
		IsSafeL1:   false,
		Reasons:    []string{formatParseFailure(err)},
	}
}

// scanRawCommandForL3 performs a fail-closed L3 scan when strict Bash syntax
// parsing fails (for example Windows cmd.exe apostrophes such as
// `echo it's && op item get secret`) so syntax mismatches can never downgrade
// an embedded L3 CLI, nested shell, wrapper, or protected path to L2.
func (a *Analyzer) scanRawCommandForL3(command string, opts AnalyzeOptions, depth int) []string {
	scanCWD := ResolveCWDForScan(opts.CWD, opts.AllowedRoots)
	trimmedCommand := strings.TrimSpace(command)
	var reasons []string
	for _, seg := range splitRawShellSegments(command) {
		if seg != trimmedCommand {
			if depth >= maxNestedShellDepth {
				reasons = append(reasons, "Nested shell/wrapper recursion depth exceeded maximum limit; hard-blocked (L3).")
				continue
			}
			if parsed, err := ParseAST(seg, opts.PreserveWinBackslash); err == nil && len(parsed.Commands) > 0 {
				res := a.evaluateAST(seg, parsed, opts, depth+1)
				if res.RiskLevel == RiskL3 {
					reasons = append(reasons, res.Reasons...)
				}
				continue
			}
		}

		words := stripLeadingEnvAssignments(lenientSplitWords(seg))
		if len(words) == 0 {
			continue
		}
		if reason, hit := IsL3Command(words[0], words[1:]); hit {
			reasons = append(reasons, reason)
		}
		if opts.InspectPath != nil {
			for _, w := range words {
				if !looksLikePath(w, scanCWD) {
					continue
				}
				if chk := opts.InspectPath(w, false); chk.RiskLevel == RiskL3 {
					reasons = append(reasons, chk.Reason)
				}
			}
		}
		var nestedReasons []string
		if a.checkNestedScripts(ParsedCommand{Argv: words}, opts, depth, RiskL2, &nestedReasons) == RiskL3 {
			reasons = append(reasons, nestedReasons...)
		}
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
		switch command[i] {
		case ';', '\n', '|', '&', '(', ')', '{', '}':
			flush()
		default:
			cur.WriteByte(command[i])
		}
	}
	flush()
	return segs
}

func lenientSplitWords(seg string) []string {
	raw := strings.Fields(seg)
	out := make([]string, 0, len(raw))
	for _, w := range raw {
		if cleaned := strings.Trim(w, `"'`); cleaned != "" {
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

// DedupeStrings returns unique strings from in while preserving first-seen order.
func DedupeStrings(in []string) []string {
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
