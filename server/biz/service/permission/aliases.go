package permission

import (
	"context"

	"github.com/LunaY77/ello/server/biz/service/permission/shell"
)

// Re-exported risk and shell AST types from permission/shell so sibling domains
// and biz/app continue to compile seamlessly while importing root permission.
type (
	// RiskLevel classifies operation impact from L0 (read-only) to L3 (hard-blocked).
	RiskLevel = shell.RiskLevel
	// ShellRedirectionInfo describes a parsed POSIX shell redirection node.
	ShellRedirectionInfo = shell.RedirectionInfo
	// ShellSubcommandInfo summarizes a single parsed simple shell command.
	ShellSubcommandInfo = shell.SubcommandInfo
	// ShellAnalysisResult contains the complete Shell Token/AST security verdict.
	ShellAnalysisResult = shell.AnalysisResult
	// ShellParseError represents a lexical or grammatical shell parse error.
	ShellParseError = shell.ParseError
	// ParsedCommand represents a single simple command extracted from a shell AST.
	ParsedCommand = shell.ParsedCommand
	// ParsedShellAST holds commands and structural flags extracted from a shell AST.
	ParsedShellAST = shell.ParsedAST
	// CandidatePath pairs a path token extracted from shell with its write flag.
	CandidatePath = shell.CandidatePath
)

// Canonical operation risk levels re-exported from permission/shell.
const (
	RiskL0 = shell.RiskL0
	RiskL1 = shell.RiskL1
	RiskL2 = shell.RiskL2
	RiskL3 = shell.RiskL3
)

// WrapperExecutables re-exports the shell wrapper allow/escalate table.
var WrapperExecutables = shell.WrapperExecutables

// MaxRisk returns the highest severity RiskLevel from levels, or RiskL0 when empty.
func MaxRisk(levels ...RiskLevel) RiskLevel {
	return shell.MaxRisk(levels...)
}

// ShellCommandAnalyzer adapts permission/shell.Analyzer to accept permission.Policy
// and delegate candidate path checks back into InspectPath.
type ShellCommandAnalyzer struct {
	inner *shell.Analyzer
}

// NewShellCommandAnalyzer returns a ready-to-use ShellCommandAnalyzer.
func NewShellCommandAnalyzer() *ShellCommandAnalyzer {
	return &ShellCommandAnalyzer{inner: shell.NewAnalyzer()}
}

// Analyze parses and evaluates a single shell command against policy.
func (a *ShellCommandAnalyzer) Analyze(ctx context.Context, command string, policy *Policy) ShellAnalysisResult {
	inner := a.inner
	if inner == nil {
		inner = shell.NewAnalyzer()
	}
	return inner.Analyze(ctx, command, buildShellAnalyzeOptions(policy))
}

// ParseShellAST parses command using mvdan.cc/sh/v3/syntax via permission/shell.
func ParseShellAST(command string, preserveWinBackslash *bool) (*ParsedShellAST, error) {
	return shell.ParseAST(command, preserveWinBackslash)
}

// NormalizeExecutableName normalizes executable basenames and Windows suffixes.
func NormalizeExecutableName(rawArgv0 string, windowsMode ...bool) string {
	return shell.NormalizeExecutableName(rawArgv0, windowsMode...)
}

// EvaluateExecutable evaluates whether a normalized executable satisfies L1.
func EvaluateExecutable(exe string, args []string, extraSafe map[string]struct{}) (bool, string) {
	return shell.EvaluateExecutable(exe, args, extraSafe)
}

// IsL3ShellCommand checks whether exe/args invoke an L3-blocked credential CLI.
func IsL3ShellCommand(exe string, args []string) (string, bool) {
	return shell.IsL3Command(exe, args)
}

// IsSafeGitCommand checks whether a git invocation is strictly read-only.
func IsSafeGitCommand(args []string) (bool, string) {
	return shell.IsSafeGitCommand(args)
}

// IsSafeElloHostPrimitive checks whether a parsed AST is a safe L0 ello CLI call.
func IsSafeElloHostPrimitive(cmds []ParsedCommand, ops []string, hasSubshell bool, policy *Policy) bool {
	elloHome := ""
	if policy != nil {
		elloHome = policy.ElloHome
	}
	return shell.IsSafeElloHostPrimitive(cmds, ops, hasSubshell, elloHome)
}

// ExtractNestedScripts extracts nested scripts from wrappers and sub-shells.
func ExtractNestedScripts(cmd ParsedCommand) []string {
	return shell.ExtractNestedScripts(cmd)
}

// ExtractCandidatePaths collects path-like arguments and redirections from cmd.
func ExtractCandidatePaths(cmd ParsedCommand, cwd string) []CandidatePath {
	return shell.ExtractCandidatePaths(cmd, cwd)
}

// HasExplicitNTFSADSType reports whether rawPath has an explicit NTFS ::$TYPE suffix.
func HasExplicitNTFSADSType(rawPath string) bool {
	return shell.HasExplicitNTFSADSType(rawPath)
}

// HasNTFSADSSyntax reports whether rawPath contains NTFS ADS syntax.
func HasNTFSADSSyntax(rawPath string) bool {
	return shell.HasNTFSADSSyntax(rawPath)
}

// ResolveCWDForScan resolves the canonical working directory used by shell path scanning.
func ResolveCWDForScan(policy *Policy) string {
	if policy == nil {
		return ""
	}
	return shell.ResolveCWDForScan(policy.CWD, policy.AllowedRoots)
}
