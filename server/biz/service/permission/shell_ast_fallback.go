package permission

import (
	"fmt"
	"strings"
)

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
