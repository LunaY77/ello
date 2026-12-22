package permission

import (
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/permission/shell"
)

// ReadonlyTools lists workspace and memory tools that perform strictly read-only operations.
var ReadonlyTools = map[string]struct{}{
	"read": {}, "read_file": {}, "grep": {}, "glob": {}, "list": {}, "list_dir": {},
	"search": {}, "find_files": {}, "memory_search": {}, "memory_read": {},
	"web_search": {}, "web_fetch": {}, "design_inspect_status": {}, "design_read_annotations": {},
}

// WorkspaceWriteTools lists tools that mutate files inside allowed workspace roots.
// Includes Codex ("file_edit", "file_change") and Claude/Native/AGY file write names.
var WorkspaceWriteTools = map[string]struct{}{
	"edit": {}, "edit_file": {}, "file_edit": {}, "file_change": {},
	"write": {}, "write_file": {}, "patch": {}, "apply_patch": {},
	"delete_file": {}, "create_file": {}, "memory_write": {},
	"memory_delete": {}, "design_apply_preview_patch": {},
}

// ShellTools lists tool names whose arguments carry a shell command for AST analysis.
var ShellTools = map[string]struct{}{
	"bash": {}, "shell": {}, "run_command": {}, "exec_command": {}, "terminal_exec": {},
}

var (
	browserReadTools = map[string]struct{}{
		"browser_tabs": {}, "browser_snapshot": {}, "browser_read_markdown": {},
		"browser_screenshot": {}, "browser_logs": {}, "browser_annotations_read": {},
	}
	browserWriteTools = map[string]struct{}{
		"browser_goto": {}, "browser_act": {}, "browser_batch": {}, "browser_write": {},
	}
	browserHandoffTools = map[string]struct{}{
		"browser_handoff": {},
	}
	computerReadTools = map[string]struct{}{
		"computer_capabilities": {}, "computer_apps": {}, "computer_windows": {},
		"computer_state": {}, "computer_wait": {},
	}
	computerWriteTools = map[string]struct{}{
		"computer_act": {}, "computer_foreground": {},
	}
	pathArgKeys    = []string{"file_path", "path", "target_path", "destination", "dest", "src", "source"}
	commandArgKeys = []string{"command", "cmd", "script", "commandline", "command_line"}
)

// ResolvePermissionMode resolves the effective requested mode following the
// 4-layer precedence: session override > bot config > project default > global default.
func ResolvePermissionMode(policy Policy, sessionMode, botMode Mode) Mode {
	if sessionMode != "" && sessionMode != ModeInherit {
		return sessionMode
	}
	if botMode != "" && botMode != ModeInherit {
		return botMode
	}
	if policy.ProjectDefaultMode != "" && policy.ProjectDefaultMode != ModeInherit {
		return policy.ProjectDefaultMode
	}
	return policy.effectiveDefaultMode()
}

// ResolveEffectiveMode applies host policy and harness capability guardrails,
// safely falling back to ModeAsk when smart_auto or full_access is disallowed.
func ResolveEffectiveMode(requested Mode, policy Policy, meta RiskMetadata) (effective Mode, fallback bool, code string) {
	if requested == ModeSmartAuto && !meta.SupportsSmartAuto() {
		return ModeAsk, true, "smart_auto_unsupported_fallback_ask"
	}
	if requested == ModeFullAccess && !policy.AllowFullAccess {
		return ModeAsk, true, "full_access_disabled_by_host"
	}
	return requested, false, ""
}

// CollectPaths extracts all unique target paths from tool arguments (scanning
// all case variants of standard path keys) and RiskMetadata while preserving
// first-seen order.
func CollectPaths(arguments ToolInput, meta RiskMetadata) []string {
	collected := make([]string, 0, len(meta.TargetPaths)+len(arguments.Paths)+2)
	collected = appendNonBlank(collected, meta.TargetPaths...)
	collected = appendNonBlank(collected, arguments.Paths...)
	for _, key := range pathArgKeys {
		collected = appendNonBlank(collected, arguments.StringFieldsFold(key)...)
	}
	collected = appendNonBlank(collected, arguments.StringSliceFieldsFold("paths")...)
	return shell.DedupeStrings(collected)
}

func appendNonBlank(dst []string, vals ...string) []string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			dst = append(dst, v)
		}
	}
	return dst
}

// CollectCommands extracts all unique candidate shell commands from arguments,
// scanning every case variant of standard command keys so shadowed keys (such
// as {"command":"ls","COMMAND":"rm -rf /"}) are all evaluated.
func CollectCommands(arguments ToolInput) []string {
	collected := make([]string, 0, 2)
	if arguments.Command != "" {
		collected = append(collected, arguments.Command)
	}
	for _, key := range commandArgKeys {
		for _, s := range arguments.StringFieldsFold(key) {
			if s != "" {
				collected = append(collected, s)
			}
		}
	}
	return shell.DedupeStrings(collected)
}

// ExtractCommandText extracts the primary shell command string from standard argument keys.
func ExtractCommandText(arguments ToolInput) string {
	cmds := CollectCommands(arguments)
	if len(cmds) == 0 {
		return ""
	}
	return cmds[0]
}

// InferIsWrite infers whether a tool invocation carries write side effects.
func InferIsWrite(tool string, meta RiskMetadata) bool {
	if meta.IsWriteAction != nil {
		return *meta.IsWriteAction
	}
	if _, ok := WorkspaceWriteTools[tool]; ok {
		return true
	}
	if _, ok := browserWriteTools[tool]; ok {
		return true
	}
	if _, ok := computerWriteTools[tool]; ok {
		return true
	}
	if _, ok := ReadonlyTools[tool]; ok {
		return false
	}
	if _, ok := browserReadTools[tool]; ok {
		return false
	}
	if _, ok := computerReadTools[tool]; ok {
		return false
	}
	return true
}

func isWhitelistedApp(policy Policy, meta RiskMetadata) bool {
	if len(policy.WhitelistedComputerApps) == 0 {
		return false
	}
	bundle := strings.ToLower(strings.TrimSpace(meta.AppBundleID))
	name := strings.ToLower(strings.TrimSpace(meta.AppName))
	for item := range policy.WhitelistedComputerApps {
		norm := strings.ToLower(strings.TrimSpace(item))
		if norm == "" {
			continue
		}
		if (bundle != "" && bundle == norm) || (name != "" && name == norm) {
			return true
		}
	}
	return false
}

func classifyBrowser(tool string, meta RiskMetadata) (cat Category, risk shell.RiskLevel, code, reason string, matched bool) {
	if _, isHandoff := browserHandoffTools[tool]; isHandoff || strings.TrimSpace(meta.HandoffReason) != "" {
		return CategoryBrowserHandoff, shell.RiskL2, "browser_handoff_required",
			"Human handoff is required for passkey, 2FA, CAPTCHA, login, or payment.", true
	}
	if _, isRead := browserReadTools[tool]; isRead {
		return CategoryReadOnly, shell.RiskL0, "browser_readonly_l0", "Read-only browser observation.", true
	}
	if _, isWrite := browserWriteTools[tool]; !isWrite {
		return "", "", "", "", false
	}
	if IsLocalhostOrigin(meta.URLOrigin) {
		return CategoryBrowserLocalhostWrite, shell.RiskL1, "browser_localhost_l1",
			fmt.Sprintf("Localhost browser interaction (%s).", meta.URLOrigin), true
	}
	originLabel := meta.URLOrigin
	if strings.TrimSpace(originLabel) == "" {
		originLabel = "unknown origin"
	}
	return CategoryBrowserExternalWrite, shell.RiskL2, "browser_external_write_l2",
		fmt.Sprintf("External-site browser write (%s) requires L2 approval.", originLabel), true
}

func classifyComputer(tool string, policy Policy, meta RiskMetadata) (cat Category, risk shell.RiskLevel, code, reason string, matched bool) {
	if _, isRead := computerReadTools[tool]; isRead {
		if meta.RequiresForeground {
			return CategoryComputerForeground, shell.RiskL2, "computer_foreground_l2",
				"Foreground window restoration requires L2 approval.", true
		}
		if isWhitelistedApp(policy, meta) || (strings.TrimSpace(meta.AppBundleID) == "" && strings.TrimSpace(meta.AppName) == "") {
			return CategoryReadOnly, shell.RiskL0, "computer_readonly_l0", "Read-only computer inspection.", true
		}
		return CategoryComputerForeground, shell.RiskL2, "computer_unlisted_app_l2",
			"Non-whitelisted desktop app access requires L2 approval.", true
	}
	if _, isWrite := computerWriteTools[tool]; !isWrite {
		return "", "", "", "", false
	}
	if meta.RequiresForeground || !isWhitelistedApp(policy, meta) {
		return CategoryComputerForeground, shell.RiskL2, "computer_foreground_l2",
			"Foreground or non-whitelisted computer action requires L2 approval.", true
	}
	return CategoryComputerBackgroundWrite, shell.RiskL1, "computer_background_write_l1",
		"Whitelisted background semantic computer action.", true
}

// ClassifyAction combines path inspection, shell AST analysis, browser/computer
// rules, and tool sets to determine action Category and RiskLevel.
func ClassifyAction(
	tool string,
	policy Policy,
	meta RiskMetadata,
	pathChecks []PathCheckResult,
	shellAnalysis *shell.AnalysisResult,
) (Category, shell.RiskLevel, string, string) {
	for _, chk := range pathChecks {
		if chk.RiskLevel == shell.RiskL2 {
			cat := CategorySensitivePath
			if !chk.WithinAllowedRoots {
				cat = CategoryOutOfRootAccess
			}
			return cat, shell.RiskL2, chk.ReasonCode, chk.Reason
		}
	}

	if shellAnalysis != nil {
		if shellAnalysis.RiskLevel == shell.RiskL0 && shellAnalysis.IsElloHostPrimitive {
			return CategoryReadOnly, shell.RiskL0, "shell_ello_host_primitive_l0",
				"Shell AST verified controlled built-in ello host primitive."
		}
		if shellAnalysis.IsSafeL1 {
			return CategoryShellCommand, shell.RiskL1, "shell_safe_l1",
				"Shell AST verified all subcommands safe."
		}
		reason := "Shell command requires L2 approval."
		if len(shellAnalysis.Reasons) > 0 {
			reason = shellAnalysis.Reasons[0]
		}
		return CategoryShellCommand, shell.RiskL2, "shell_escalated_l2", reason
	}

	if cat, risk, code, reason, ok := classifyBrowser(tool, meta); ok {
		return cat, risk, code, reason
	}
	if cat, risk, code, reason, ok := classifyComputer(tool, policy, meta); ok {
		return cat, risk, code, reason
	}
	if _, ok := ReadonlyTools[tool]; ok {
		return CategoryReadOnly, shell.RiskL0, "readonly_l0", "Read-only workspace operation."
	}
	if _, ok := WorkspaceWriteTools[tool]; ok {
		return CategoryWorkspaceFileEdit, shell.RiskL1, "workspace_file_edit_l1",
			"Workspace file edit contained within allowed roots."
	}
	return CategoryOutOfRootAccess, shell.RiskL2, "unknown_tool_l2",
		fmt.Sprintf("Unclassified tool '%s' escalates to L2.", tool)
}

// classifyFullAccessCategory maps a normalized tool name to its primary
// Category without triggering filesystem or shell AST inspection when
// effectiveMode == ModeFullAccess.
func classifyFullAccessCategory(normalizedTool string) Category {
	if _, ok := ShellTools[normalizedTool]; ok {
		return CategoryShellCommand
	}
	if _, ok := WorkspaceWriteTools[normalizedTool]; ok {
		return CategoryWorkspaceFileEdit
	}
	if _, ok := browserWriteTools[normalizedTool]; ok {
		return CategoryBrowserExternalWrite
	}
	if _, ok := computerWriteTools[normalizedTool]; ok {
		return CategoryComputerForeground
	}
	return CategoryReadOnly
}

// ApplyPermissionMatrix evaluates the 4-tier permission mode matrix against
// action category and risk level. Browser handoffs always require human action
// regardless of effectiveMode.
func ApplyPermissionMatrix(
	effectiveMode Mode,
	category Category,
	riskLevel shell.RiskLevel,
	detailCode string,
	detailReason string,
	fallbackCode string,
) (Action, string, string) {
	if category == CategoryBrowserHandoff {
		return ActionAsk, detailCode, detailReason
	}
	if riskLevel == shell.RiskL0 {
		return ActionAllow, detailCode, detailReason
	}
	if effectiveMode == ModeFullAccess {
		return ActionAllow, "full_access_" + detailCode, detailReason
	}
	if effectiveMode == ModeSmartAuto {
		if riskLevel == shell.RiskL1 {
			return ActionAllow, "smart_auto_" + detailCode, detailReason
		}
		return ActionAsk, detailCode, detailReason
	}
	if effectiveMode == ModeAcceptEdits {
		if category == CategoryWorkspaceFileEdit && riskLevel == shell.RiskL1 {
			return ActionAllow, "accept_edits_workspace_edit", detailReason
		}
		return ActionAsk, detailCode, detailReason
	}
	if fallbackCode != "" {
		return ActionAsk, fallbackCode, detailReason
	}
	return ActionAsk, detailCode, detailReason
}
