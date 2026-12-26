// Package permission implements Ello's 4-tier execution permission engine
// (ask / accept_edits / smart_auto / full_access):
//   - full_access: when permitted by host policy (AllowFullAccess=true),
//     unconditionally auto-allows all tool, path, and shell executions with zero
//     approval prompts and zero secondary host L3 blocks (only explicit
//     policy.DenyTools and interactive human browser handoffs for 2FA/CAPTCHA
//     take precedence).
//   - Controlled modes (ask / accept_edits / smart_auto) enforce four ascending
//     risk tiers (L0–L3) and AllowedRoots containment:
//   - L0: strictly read-only workspace/browser/computer queries and allowlisted
//     built-in `ello` host primitives (auto-allowed in all modes).
//   - L1: workspace-contained file edits, localhost browser actions, whitelisted
//     background computer actions, and allowlisted read-only/verification shell
//     commands (auto-allowed in accept_edits for file edits, or smart_auto).
//   - L2: out-of-root paths, sensitive worktree files (.env*, .git/hooks,
//     .git/config, key/cert files), Windows path smuggling, non-allowlisted or
//     structurally complex shell commands, external browser writes, and
//     foreground/unlisted desktop actions (require approval in controlled modes).
//   - L3 (HARD_BLOCKED_L3): hard security boundaries enforced across all
//     controlled modes (ask / accept_edits / smart_auto) — credential vaults,
//     OS keychains/DPAPI/privacy settings, SSH/GPG private keys, Ello
//     control-plane SQLite DB, symlink or NTFS Directory Junction escapes, NUL
//     bytes, and vault/keychain CLIs.
package permission

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/permission/shell"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ShellCommandAnalyzer adapts permission/shell.Analyzer to accept
// permission.Policy and delegate candidate path checks back into InspectPath.
type ShellCommandAnalyzer struct {
	inner *shell.Analyzer
}

// NewShellCommandAnalyzer returns a ready-to-use ShellCommandAnalyzer.
func NewShellCommandAnalyzer() *ShellCommandAnalyzer {
	return &ShellCommandAnalyzer{inner: shell.NewAnalyzer()}
}

// Analyze parses and evaluates a single shell command against policy.
func (a *ShellCommandAnalyzer) Analyze(ctx context.Context, command string, policy *Policy) shell.AnalysisResult {
	inner := a.inner
	if inner == nil {
		inner = shell.NewAnalyzer()
	}
	return inner.Analyze(ctx, command, buildShellAnalyzeOptions(policy))
}

// Engine is the unified 4-level permission policy engine combining L3 metadata
// guardrails, realpath/symlink/NTFS-junction containment, POSIX/Windows Shell
// AST analysis (permission/shell), and the 4-tier mode matrix.
type Engine struct {
	analyzer *ShellCommandAnalyzer
	logger   *slog.Logger
}

// NewEngine constructs an Engine with an optional ShellCommandAnalyzer and logger.
func NewEngine(analyzer *ShellCommandAnalyzer, logger *slog.Logger) *Engine {
	if analyzer == nil {
		analyzer = NewShellCommandAnalyzer()
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Engine{
		analyzer: analyzer,
		logger:   logger,
	}
}

// ShellAnalyzer returns the underlying ShellCommandAnalyzer instance.
func (e *Engine) ShellAnalyzer() *ShellCommandAnalyzer {
	return e.analyzer
}

// ResolveMode resolves the 4-layer permission mode precedence.
func (e *Engine) ResolveMode(policy Policy, sessionMode, botMode Mode) Mode {
	return ResolvePermissionMode(policy, sessionMode, botMode)
}

// Decide evaluates a tool invocation and returns the resulting Decision.
// Under effective ModeFullAccess, Stages 1-3 (L3 guardrails) are bypassed and
// only explicit policy.DenyTools and interactive browser handoffs apply.
// In controlled modes (ask / accept_edits / smart_auto), when policy.RaiseOnL3
// is true and an L3 guardrail is triggered, Decide also returns
// errno.PolicyBlocked (HTTP 403).
func (e *Engine) Decide(
	ctx context.Context,
	policy Policy,
	sessionPerm Mode,
	tool string,
	arguments ToolInput,
	riskMeta *RiskMetadata,
	botPerm Mode,
) (Decision, error) {
	return e.decideInternal(ctx, policy, sessionPerm, tool, arguments, riskMeta, botPerm, policy.RaiseOnL3)
}

// Enforce evaluates a tool invocation and returns errno.PolicyBlocked (HTTP
// 403) when an L3 guardrail is triggered in controlled modes (ask /
// accept_edits / smart_auto). Under effective ModeFullAccess, L3 guardrails
// are skipped and only explicit policy.DenyTools and browser handoffs apply.
func (e *Engine) Enforce(
	ctx context.Context,
	policy Policy,
	sessionPerm Mode,
	tool string,
	arguments ToolInput,
	riskMeta *RiskMetadata,
	botPerm Mode,
) (Decision, error) {
	return e.decideInternal(ctx, policy, sessionPerm, tool, arguments, riskMeta, botPerm, true)
}

func (e *Engine) decideInternal(
	ctx context.Context,
	policy Policy,
	sessionPerm Mode,
	tool string,
	arguments ToolInput,
	riskMeta *RiskMetadata,
	botPerm Mode,
	raiseOnL3 bool,
) (Decision, error) {
	if err := ctx.Err(); err != nil {
		return Decision{}, err
	}
	meta := RiskMetadata{}
	if riskMeta != nil {
		meta = *riskMeta
	}
	normalizedTool := strings.ToLower(strings.TrimSpace(tool))
	requestedMode := e.ResolveMode(policy, sessionPerm, botPerm)
	effectiveMode, fallbackApplied, fallbackCode := ResolveEffectiveMode(requestedMode, policy, meta)

	// True full_access fast path: when full_access is active and permitted by
	// host policy, auto-allow all tool, path, and shell executions without
	// secondary host L3 blocks or approval prompts (preserving only explicit
	// policy.DenyTools and interactive human browser handoffs for 2FA/CAPTCHA).
	if effectiveMode == ModeFullAccess {
		if isToolInSet(tool, normalizedTool, policy.DenyTools) {
			return Decision{
				Action:          ActionDeny,
				RiskLevel:       shell.RiskL2,
				EffectiveMode:   effectiveMode,
				RequestedMode:   requestedMode,
				Category:        CategoryHardBlocked,
				Reason:          fmt.Sprintf("Tool '%s' is explicitly denied by policy.", tool),
				ReasonCode:      "policy_deny_tool",
				FallbackApplied: fallbackApplied,
			}, nil
		}
		if cat, risk, code, reason, ok := classifyBrowser(normalizedTool, meta); ok && cat == CategoryBrowserHandoff {
			return Decision{
				Action:          ActionAsk,
				RiskLevel:       risk,
				EffectiveMode:   effectiveMode,
				RequestedMode:   requestedMode,
				Category:        cat,
				Reason:          reason,
				ReasonCode:      code,
				FallbackApplied: fallbackApplied,
			}, nil
		}
		return Decision{
			Action:          ActionAllow,
			RiskLevel:       shell.RiskL0,
			EffectiveMode:   effectiveMode,
			RequestedMode:   requestedMode,
			Category:        classifyFullAccessCategory(normalizedTool),
			Reason:          "Auto-allowed under full_access permission mode.",
			ReasonCode:      "full_access_auto_allow",
			FallbackApplied: fallbackApplied,
		}, nil
	}

	// Controlled modes (ask / accept_edits / smart_auto) enforce Stages 1–4.
	// Stage 1: L3 metadata guardrails (vault apps, keychains, browser vaults).
	if code, reason, hit := CheckL3Metadata(meta); hit {
		d := buildL3Decision(requestedMode, effectiveMode, code, reason, nil, nil, fallbackApplied)
		return e.finalizeL3(ctx, d, raiseOnL3, tool)
	}

	// Stage 2: Target path inspection (symlink/junction escape, L3 protected paths, L2 sensitivity).
	pathChecks := inspectTargetPaths(arguments, meta, normalizedTool, policy)
	for _, chk := range pathChecks {
		if chk.RiskLevel == shell.RiskL3 {
			d := buildL3Decision(requestedMode, effectiveMode, chk.ReasonCode, chk.Reason, nil, pathChecks, fallbackApplied)
			return e.finalizeL3(ctx, d, raiseOnL3, tool)
		}
	}

	// Stage 3: Shell AST analysis across all case-variant command fields.
	var shellAnalysis *shell.AnalysisResult
	if _, isShell := ShellTools[normalizedTool]; isShell {
		analyzed := e.analyzeShellCandidates(ctx, arguments, &policy)
		shellAnalysis = &analyzed
		if analyzed.RiskLevel == shell.RiskL3 {
			reason := "Shell command hit L3 guardrail."
			if len(analyzed.Reasons) > 0 {
				reason = analyzed.Reasons[0]
			}
			d := buildL3Decision(requestedMode, effectiveMode, "l3_shell_blocked", reason, shellAnalysis, pathChecks, fallbackApplied)
			return e.finalizeL3(ctx, d, raiseOnL3, tool)
		}
	}

	// Stage 4: Explicit deny/ask overrides and 4-tier permission matrix.
	return decidePostL3(tool, normalizedTool, policy, meta, requestedMode, effectiveMode, fallbackApplied, fallbackCode, pathChecks, shellAnalysis), nil
}

// analyzeShellCandidates evaluates every candidate shell command extracted from
// arguments (including case-variant shadowed keys) and returns the highest-risk
// analysis result, short-circuiting immediately on L3.
func (e *Engine) analyzeShellCandidates(ctx context.Context, arguments ToolInput, policy *Policy) shell.AnalysisResult {
	cmds := CollectCommands(arguments)
	if len(cmds) == 0 {
		return e.analyzer.Analyze(ctx, "", policy)
	}
	worst := e.analyzer.Analyze(ctx, cmds[0], policy)
	if worst.RiskLevel == shell.RiskL3 {
		return worst
	}
	for _, cmd := range cmds[1:] {
		cur := e.analyzer.Analyze(ctx, cmd, policy)
		if cur.RiskLevel == shell.RiskL3 {
			return cur
		}
		if cur.RiskLevel.Severity() > worst.RiskLevel.Severity() ||
			(cur.RiskLevel == worst.RiskLevel && !cur.IsSafeL1 && worst.IsSafeL1) {
			worst = cur
		}
	}
	return worst
}

func inspectTargetPaths(arguments ToolInput, meta RiskMetadata, normalizedTool string, policy Policy) []PathCheckResult {
	paths := CollectPaths(arguments, meta)
	if len(paths) == 0 {
		return nil
	}
	isWrite := InferIsWrite(normalizedTool, meta)
	checks := make([]PathCheckResult, len(paths))
	for i, raw := range paths {
		checks[i] = InspectPath(raw, policy, isWrite)
	}
	return checks
}

func decidePostL3(
	tool, normalizedTool string,
	policy Policy,
	meta RiskMetadata,
	requestedMode, effectiveMode Mode,
	fallbackApplied bool,
	fallbackCode string,
	pathChecks []PathCheckResult,
	shellAnalysis *shell.AnalysisResult,
) Decision {
	if isToolInSet(tool, normalizedTool, policy.DenyTools) {
		return Decision{
			Action:          ActionDeny,
			RiskLevel:       shell.RiskL2,
			EffectiveMode:   effectiveMode,
			RequestedMode:   requestedMode,
			Category:        CategoryHardBlocked,
			Reason:          fmt.Sprintf("Tool '%s' is explicitly denied by policy.", tool),
			ReasonCode:      "policy_deny_tool",
			ShellAnalysis:   shellAnalysis,
			PathChecks:      pathChecks,
			FallbackApplied: fallbackApplied,
		}
	}

	category, riskLevel, detailCode, detailReason := ClassifyAction(
		normalizedTool, policy, meta, pathChecks, shellAnalysis,
	)

	if isToolInSet(tool, normalizedTool, policy.AskTools) && riskLevel != shell.RiskL3 {
		return Decision{
			Action:          ActionAsk,
			RiskLevel:       shell.MaxRisk(riskLevel, shell.RiskL1),
			EffectiveMode:   effectiveMode,
			RequestedMode:   requestedMode,
			Category:        category,
			Reason:          fmt.Sprintf("Tool '%s' requires explicit user approval by policy.", tool),
			ReasonCode:      "policy_ask_tool",
			ShellAnalysis:   shellAnalysis,
			PathChecks:      pathChecks,
			FallbackApplied: fallbackApplied,
		}
	}

	action, finalCode, finalReason := ApplyPermissionMatrix(
		effectiveMode, category, riskLevel, detailCode, detailReason, fallbackCode,
	)
	return Decision{
		Action:          action,
		RiskLevel:       riskLevel,
		EffectiveMode:   effectiveMode,
		RequestedMode:   requestedMode,
		Category:        category,
		Reason:          finalReason,
		ReasonCode:      finalCode,
		ShellAnalysis:   shellAnalysis,
		PathChecks:      pathChecks,
		FallbackApplied: fallbackApplied,
	}
}

func isToolInSet(tool, normalizedTool string, set map[string]struct{}) bool {
	if len(set) == 0 {
		return false
	}
	if _, ok := set[tool]; ok {
		return true
	}
	_, ok := set[normalizedTool]
	return ok
}

func buildL3Decision(
	requestedMode, effectiveMode Mode,
	reasonCode, reason string,
	shellAnalysis *shell.AnalysisResult,
	pathChecks []PathCheckResult,
	fallbackApplied bool,
) Decision {
	errCode := errno.PolicyBlocked.WithMessage(reason)
	return Decision{
		Action:          ActionHardBlockedL3,
		RiskLevel:       shell.RiskL3,
		EffectiveMode:   effectiveMode,
		RequestedMode:   requestedMode,
		Category:        CategoryHardBlocked,
		Reason:          reason,
		ReasonCode:      reasonCode,
		ErrorCode:       errCode,
		ShellAnalysis:   shellAnalysis,
		PathChecks:      pathChecks,
		FallbackApplied: fallbackApplied,
	}
}

func (e *Engine) finalizeL3(ctx context.Context, d Decision, raiseOnL3 bool, tool string) (Decision, error) {
	if e.logger != nil {
		e.logger.WarnContext(
			ctx,
			"permission engine triggered L3 hard block",
			"event_name", "permission_l3_blocked",
			"tool", tool,
			"reason_code", d.ReasonCode,
			"requested_mode", string(d.RequestedMode),
		)
	}
	if raiseOnL3 {
		return d, errno.PolicyBlocked.WithMessage(d.Reason).WithDetails(map[string]string{
			"tool":        tool,
			"reason_code": d.ReasonCode,
		})
	}
	return d, nil
}

func buildShellAnalyzeOptions(policy *Policy) shell.AnalyzeOptions {
	eff := Policy{}
	if policy != nil {
		eff = *policy
	}
	return shell.AnalyzeOptions{
		CWD:                  eff.CWD,
		AllowedRoots:         eff.AllowedRoots,
		ElloHome:             eff.ElloHome,
		ExtraSafeCommands:    eff.ExtraSafeCommands,
		PreserveWinBackslash: eff.PreserveWinBackslash,
		InspectPath: func(rawPath string, isWrite bool) shell.PathInspection {
			chk := InspectPath(rawPath, eff, isWrite)
			return shell.PathInspection{
				RiskLevel: chk.RiskLevel,
				Reason:    chk.Reason,
			}
		},
	}
}
