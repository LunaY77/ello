package orchestrate

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// CLI subscription compliance constants and precheck bounds.
const (
	CLIMinCadenceSeconds        = 900
	DefaultPrecheckTimeoutS     = 15
	DefaultPrecheckMaxOutBytes  = 8192
	MaxUntrustedEventFieldChars = 8192
	precheckKillGrace           = 2 * time.Second
	precheckTruncatedSuffix     = "\n...[truncated]"
	eventFieldTruncatedSuffix   = "...[truncated]"
)

var cliSubscriptionHarnesses = map[string]struct{}{
	"agy":         {},
	"antigravity": {},
	"claude":      {},
	"codex":       {},
}

var executableSuffixes = []string{".exe", ".cmd", ".bat", ".com", ".sh", ".ps1"}

var forbiddenShellOperators = map[string]struct{}{
	";": {}, "&": {}, "&&": {}, "||": {}, ">": {}, ">>": {}, "<": {}, "<<": {}, "<>": {},
}

var forbiddenPrecheckShells = map[string]struct{}{
	"sh": {}, "bash": {}, "zsh": {}, "dash": {}, "ash": {}, "ksh": {},
	"csh": {}, "tcsh": {}, "fish": {}, "cmd": {}, "powershell": {}, "pwsh": {},
	"env": {}, "eval": {}, "exec": {}, "su": {}, "sudo": {}, "xargs": {},
}

var scriptInterpreterNames = map[string]struct{}{
	"python": {}, "python2": {}, "python3": {}, "py": {},
	"node": {}, "nodejs": {}, "deno": {}, "bun": {},
	"perl": {}, "ruby": {}, "php": {}, "lua": {},
	"awk": {}, "gawk": {}, "nawk": {},
}

var inlineExecFlags = map[string]struct{}{
	"-c": {}, "/c": {}, "-e": {}, "--eval": {}, "-r": {}, "-p": {},
	"--command": {}, "-command": {}, "-encodedcommand": {}, "-enc": {},
}

// IsPersonalSubscriptionCLI reports whether harnessID with authMode falls under
// personal-subscription CLI anti-ban guardrails (fail-closed on unknown auth).
func IsPersonalSubscriptionCLI(harnessID string, authMode AuthMode) bool {
	base := normalizeExecutableBasename(extractFirstCommandToken(harnessID))
	if _, ok := cliSubscriptionHarnesses[base]; !ok {
		return false
	}
	return authMode != AuthModeAPIKey && authMode != AuthModeEnterpriseADC
}

func extractFirstCommandToken(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if trimmed[0] == '"' || trimmed[0] == '\'' {
		quote := trimmed[0]
		if end := strings.IndexByte(trimmed[1:], quote); end >= 0 {
			return trimmed[1 : 1+end]
		}
		return strings.Trim(trimmed, `"'`)
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] == ' ' || trimmed[i] == '\t' || trimmed[i] == '\r' || trimmed[i] == '\n' {
			return trimmed[:i]
		}
	}
	return trimmed
}

func normalizeExecutableBasename(token string) string {
	cleaned := strings.TrimSpace(strings.Trim(token, `"'`))
	if cleaned == "" {
		return ""
	}
	if idx := strings.LastIndexAny(cleaned, `/\`); idx >= 0 {
		cleaned = cleaned[idx+1:]
	}
	cleaned = strings.ToLower(cleaned)
	for {
		stripped := false
		for _, suffix := range executableSuffixes {
			if strings.HasSuffix(cleaned, suffix) {
				cleaned = strings.TrimSuffix(cleaned, suffix)
				stripped = true
				break
			}
		}
		if !stripped {
			break
		}
	}
	return cleaned
}

// EnforceWorkflowCLICompliance enforces personal-subscription CLI safety
// guardrails, returning 422 WORKFLOW_CLI_COMPLIANCE_VIOLATION on violation.
func EnforceWorkflowCLICompliance(
	harnessID string,
	authMode AuthMode,
	triggerKind WorkflowTriggerKind,
	scheduleExpr *string,
	overlapPolicy WorkflowOverlapPolicy,
) error {
	if !IsPersonalSubscriptionCLI(harnessID, authMode) {
		return nil
	}
	if overlapPolicy == WorkflowOverlapParallel {
		return errno.WorkflowCLIComplianceViolation.WithMessage(
			fmt.Sprintf("Personal-subscription CLI harness %q forbids overlap_policy='parallel'.", harnessID),
		).WithDetails(map[string]string{
			"harness_id": harnessID,
			"auth_mode":  string(authMode),
			"violation":  "parallel_overlap_forbidden",
		})
	}
	expr := ""
	if scheduleExpr != nil {
		expr = strings.TrimSpace(*scheduleExpr)
	}
	if triggerKind == WorkflowTriggerInterval && expr != "" {
		sec, err := ParseIntervalSeconds(expr)
		if err != nil {
			return err
		}
		if sec < CLIMinCadenceSeconds {
			return errno.WorkflowCLIComplianceViolation.WithMessage(
				fmt.Sprintf("Personal-subscription CLI harness %q rejects interval %ds (< %ds).", harnessID, sec, CLIMinCadenceSeconds),
			).WithDetails(map[string]string{
				"harness_id":                harnessID,
				"auth_mode":                 string(authMode),
				"violation":                 "cadence_too_frequent",
				"min_interval_seconds":      strconv.Itoa(CLIMinCadenceSeconds),
				"observed_interval_seconds": strconv.Itoa(sec),
			})
		}
	}
	if triggerKind == WorkflowTriggerCron && expr != "" {
		minGap, ok, err := MinCronIntervalSeconds(expr, CLIMinCadenceSeconds)
		if err != nil {
			return err
		}
		if ok && minGap < CLIMinCadenceSeconds {
			return errno.WorkflowCLIComplianceViolation.WithMessage(
				fmt.Sprintf("Personal-subscription CLI harness %q rejects cron %q whose minimum interval is %ds (< %ds).", harnessID, expr, minGap, CLIMinCadenceSeconds),
			).WithDetails(map[string]string{
				"harness_id":                harnessID,
				"auth_mode":                 string(authMode),
				"violation":                 "cadence_too_frequent",
				"min_interval_seconds":      strconv.Itoa(CLIMinCadenceSeconds),
				"observed_interval_seconds": strconv.Itoa(minGap),
			})
		}
	}
	return nil
}

// ParsePrecheckPipeline strictly lexes a precheck command into pure-argv
// pipeline stages connected only by '|', rejecting control characters, command
// substitution, variable expansion, env prefixes, shell wrappers, and shell
// operators with 422 WORKFLOW_VALIDATION_ERROR.
func ParsePrecheckPipeline(cmd string) ([][]string, error) {
	if err := rejectForbiddenPrecheckSyntax(cmd); err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return nil, errno.WorkflowValidationError.WithMessage("precheck_cmd must not be empty.")
	}
	tokens, err := tokenizePrecheck(trimmed)
	if err != nil {
		return nil, errno.WorkflowValidationError.WithMessage("Invalid precheck_cmd quoting: " + err.Error())
	}
	if len(tokens) == 0 {
		return nil, errno.WorkflowValidationError.WithMessage("precheck_cmd must not be empty.")
	}
	stages, err := splitAndValidatePrecheckStages(tokens)
	if err != nil {
		return nil, err
	}
	return stages, nil
}

func rejectForbiddenPrecheckSyntax(cmd string) error {
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if ch == '\n' || ch == '\r' || ch == 0 || (ch < 0x20 && ch != '\t') {
			return errno.WorkflowValidationError.WithMessage("Control characters and newlines are forbidden in precheck_cmd.")
		}
		if ch == '`' {
			return errno.WorkflowValidationError.WithMessage("Backtick command substitution is forbidden in precheck_cmd.")
		}
		if ch == '$' && i+1 < len(cmd) && isShellExpansionNext(cmd[i+1]) {
			return errno.WorkflowValidationError.WithMessage("Command substitution and shell variable expansion are forbidden in precheck_cmd.")
		}
	}
	return nil
}

func isShellExpansionNext(b byte) bool {
	return b == '(' || b == '{' || b == '_' || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func splitAndValidatePrecheckStages(tokens []string) ([][]string, error) {
	var (
		stages [][]string
		cur    []string
	)
	for _, tok := range tokens {
		if tok == "|" {
			if len(cur) == 0 {
				return nil, errno.WorkflowValidationError.WithMessage("Invalid precheck_cmd pipeline: empty command stage around '|'.")
			}
			if err := validatePrecheckStage(cur); err != nil {
				return nil, err
			}
			stages = append(stages, cur)
			cur = nil
			continue
		}
		if isForbiddenPrecheckToken(tok) {
			return nil, errno.WorkflowValidationError.WithMessage(
				fmt.Sprintf("Forbidden shell operator %q in precheck_cmd; use direct executable args or '|' pipes only.", tok),
			).WithDetails(map[string]string{"operator": tok})
		}
		cur = append(cur, tok)
	}
	if len(cur) == 0 {
		return nil, errno.WorkflowValidationError.WithMessage("Invalid precheck_cmd pipeline: trailing '|'.")
	}
	if err := validatePrecheckStage(cur); err != nil {
		return nil, err
	}
	stages = append(stages, cur)
	return stages, nil
}

func validatePrecheckStage(argv []string) error {
	exe := argv[0]
	if isEnvAssignmentToken(exe) {
		return errno.WorkflowValidationError.WithMessage(
			fmt.Sprintf("Environment variable prefix %q is forbidden in precheck_cmd.", exe),
		)
	}
	base := normalizeExecutableBasename(exe)
	if _, bad := forbiddenPrecheckShells[base]; bad {
		return errno.WorkflowValidationError.WithMessage(
			fmt.Sprintf("Shell wrapper %q is forbidden in precheck_cmd.", exe),
		)
	}
	if _, interp := scriptInterpreterNames[base]; interp {
		for _, arg := range argv[1:] {
			if _, badFlag := inlineExecFlags[strings.ToLower(strings.TrimSpace(arg))]; badFlag {
				return errno.WorkflowValidationError.WithMessage(
					fmt.Sprintf("Inline script execution flag %q for %q is forbidden in precheck_cmd.", arg, exe),
				)
			}
		}
	}
	return nil
}

func isEnvAssignmentToken(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	name := tok[:eq]
	for i := 0; i < len(name); i++ {
		ch := name[i]
		isLetter := (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || ch == '_'
		isDigit := ch >= '0' && ch <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

func isForbiddenPrecheckToken(tok string) bool {
	if _, bad := forbiddenShellOperators[tok]; bad {
		return true
	}
	return strings.HasPrefix(tok, ">") || strings.HasPrefix(tok, "<") ||
		strings.HasPrefix(tok, ";") || strings.HasPrefix(tok, "&")
}

type precheckLexer struct {
	tokens   []string
	cur      strings.Builder
	hasToken bool
	inSingle bool
	inDouble bool
	escaped  bool
}

func (lx *precheckLexer) flush() {
	if !lx.hasToken {
		return
	}
	lx.tokens = append(lx.tokens, lx.cur.String())
	lx.cur.Reset()
	lx.hasToken = false
}

func (lx *precheckLexer) step(cmd string, i int) int {
	ch := cmd[i]
	if lx.escaped {
		lx.cur.WriteByte(ch)
		lx.escaped = false
		lx.hasToken = true
		return i
	}
	if lx.inSingle {
		if ch == '\'' {
			lx.inSingle = false
		} else {
			lx.cur.WriteByte(ch)
		}
		lx.hasToken = true
		return i
	}
	if lx.inDouble {
		return lx.stepDouble(cmd, i)
	}
	return lx.stepUnquoted(cmd, i)
}

func (lx *precheckLexer) stepDouble(cmd string, i int) int {
	ch := cmd[i]
	if ch == '\\' && i+1 < len(cmd) && (cmd[i+1] == '"' || cmd[i+1] == '\\') {
		lx.escaped = true
		return i
	}
	if ch == '"' {
		lx.inDouble = false
	} else {
		lx.cur.WriteByte(ch)
	}
	lx.hasToken = true
	return i
}

func (lx *precheckLexer) stepUnquoted(cmd string, i int) int {
	ch := cmd[i]
	switch ch {
	case '\\':
		lx.escaped = true
		lx.hasToken = true
	case '\'':
		lx.inSingle = true
		lx.hasToken = true
	case '"':
		lx.inDouble = true
		lx.hasToken = true
	case ' ', '\t':
		lx.flush()
	case '|', ';', '&', '<', '>':
		lx.flush()
		if i+1 < len(cmd) && isDoubleOperator(ch, cmd[i+1]) {
			lx.tokens = append(lx.tokens, cmd[i:i+2])
			return i + 1
		}
		lx.tokens = append(lx.tokens, string(ch))
	default:
		lx.cur.WriteByte(ch)
		lx.hasToken = true
	}
	return i
}

func tokenizePrecheck(cmd string) ([]string, error) {
	var lx precheckLexer
	for i := 0; i < len(cmd); i++ {
		i = lx.step(cmd, i)
	}
	if lx.escaped || lx.inSingle || lx.inDouble {
		return nil, errors.New("unterminated quote or escape")
	}
	lx.flush()
	return lx.tokens, nil
}

func isDoubleOperator(a, b byte) bool {
	return (a == '|' && b == '|') || (a == '&' && b == '&') ||
		(a == '>' && b == '>') || (a == '<' && (b == '<' || b == '>'))
}
