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
	if _, ok := ReadonlyTools[tool]; ok {
		return false
	}
	return true
}

// ClassifyAction combines path inspection, shell AST analysis, and tool sets to
// determine action Category and RiskLevel.
func ClassifyAction(
	tool string,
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
	return CategoryReadOnly
}

// ApplyPermissionMatrix evaluates the 4-tier permission mode matrix against
// action category and risk level.
func ApplyPermissionMatrix(
	effectiveMode Mode,
	category Category,
	riskLevel shell.RiskLevel,
	detailCode string,
	detailReason string,
	fallbackCode string,
) (Action, string, string) {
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
