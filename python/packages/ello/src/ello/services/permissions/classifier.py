# pyright: strict
"""权限动作分类器与权限决策矩阵：模式解析、工具风险归类与四档模式矩阵求值。"""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from typing import Any, cast

from ello.models import BotPermissionMode, SessionPermissionMode

from .models import (
    ActionCategory,
    PathCheckResult,
    PermissionAction,
    PermissionPolicy,
    RiskLevel,
    RiskMetadata,
    ShellAnalysisResult,
)
from .paths import is_localhost_origin

READONLY_TOOLS: frozenset[str] = frozenset(
    {
        "read",
        "read_file",
        "grep",
        "glob",
        "list",
        "list_dir",
        "search",
        "find_files",
        "memory_search",
        "memory_read",
        "web_search",
        "web_fetch",
        "design_inspect_status",
        "design_read_annotations",
    }
)

WORKSPACE_WRITE_TOOLS: frozenset[str] = frozenset(
    {
        "edit",
        "edit_file",
        "write",
        "write_file",
        "patch",
        "apply_patch",
        "delete_file",
        "create_file",
        "memory_write",
        "memory_delete",
        "design_apply_preview_patch",
    }
)

SHELL_TOOLS: frozenset[str] = frozenset({"bash", "shell", "run_command", "exec_command", "terminal_exec"})

_BROWSER_READ_TOOLS: frozenset[str] = frozenset(
    {
        "browser_tabs",
        "browser_snapshot",
        "browser_read_markdown",
        "browser_screenshot",
        "browser_logs",
        "browser_annotations_read",
    }
)

_BROWSER_WRITE_TOOLS: frozenset[str] = frozenset({"browser_goto", "browser_act", "browser_batch", "browser_write"})
_BROWSER_HANDOFF_TOOLS: frozenset[str] = frozenset({"browser_handoff"})
BROWSER_ALL_TOOLS: frozenset[str] = _BROWSER_READ_TOOLS | _BROWSER_WRITE_TOOLS | _BROWSER_HANDOFF_TOOLS
_COMPUTER_READ_TOOLS: frozenset[str] = frozenset(
    {"computer_capabilities", "computer_apps", "computer_windows", "computer_state", "computer_wait"}
)
_COMPUTER_WRITE_TOOLS: frozenset[str] = frozenset({"computer_act", "computer_foreground"})
_PATH_ARG_KEYS: tuple[str, ...] = ("file_path", "path", "target_path", "destination", "dest", "src", "source")


def resolve_permission_mode(
    policy: PermissionPolicy,
    *,
    session_permission_mode: SessionPermissionMode | BotPermissionMode | None = None,
    bot_permission_mode: BotPermissionMode = "inherit",
) -> SessionPermissionMode:
    """按 会话覆写 > Bot 配置 > 项目默认 > 全局默认 解析最终规范四档权限模式。"""
    if session_permission_mode is not None and session_permission_mode != "inherit":
        return session_permission_mode
    if bot_permission_mode != "inherit":
        return bot_permission_mode
    if policy.project_default_mode is not None:
        return policy.project_default_mode
    return policy.default_mode


def resolve_effective_mode(
    requested: SessionPermissionMode,
    policy: PermissionPolicy,
    risk_meta: RiskMetadata,
) -> tuple[SessionPermissionMode, bool, str | None]:
    """结合宿主策略与 Harness 能力计算实际生效模式，不支持时安全回退至 `ask`。"""
    if requested == "smart_auto" and not risk_meta.harness_supports_smart_auto:
        return "ask", True, "smart_auto_unsupported_fallback_ask"
    if requested == "full_access" and not policy.allow_full_access:
        return "ask", True, "full_access_disabled_by_host"
    return requested, False, None


def collect_paths(arguments: Mapping[str, Any], risk_meta: RiskMetadata) -> tuple[str, ...]:
    """汇总工具参数与风险元数据中声明的全部目标路径（去重保序）。"""
    collected: list[str] = list(risk_meta.target_paths)
    for key in _PATH_ARG_KEYS:
        val = arguments.get(key)
        if isinstance(val, str) and val.strip():
            collected.append(val)
    paths_val: object = arguments.get("paths")
    if isinstance(paths_val, list | tuple):
        typed_items = cast(Sequence[object], paths_val)
        collected.extend(item for item in typed_items if isinstance(item, str) and item.strip())
    return tuple(dict.fromkeys(collected))


def extract_command_text(arguments: Mapping[str, Any]) -> str:
    """从 Shell 类工具参数中提取待执行的命令字符串。"""
    for key in ("command", "cmd", "script", "CommandLine", "command_line", "commandLine"):
        val = arguments.get(key)
        if isinstance(val, str):
            return val
    return ""


def infer_is_write(tool: str, risk_meta: RiskMetadata) -> bool:
    """推断目标工具调用是否产生写副作用。"""
    if risk_meta.is_write_action is not None:
        return risk_meta.is_write_action
    if tool in WORKSPACE_WRITE_TOOLS or tool in _BROWSER_WRITE_TOOLS or tool in _COMPUTER_WRITE_TOOLS:
        return True
    return not (tool in READONLY_TOOLS or tool in _BROWSER_READ_TOOLS or tool in _COMPUTER_READ_TOOLS)


def _is_whitelisted_app(policy: PermissionPolicy, risk_meta: RiskMetadata) -> bool:
    """判断桌面应用是否在策略白名单内。"""
    if not policy.whitelisted_computer_apps:
        return False
    allowed = {item.strip().lower() for item in policy.whitelisted_computer_apps}
    bundle = (risk_meta.app_bundle_id or "").strip().lower()
    name = (risk_meta.app_name or "").strip().lower()
    return (bool(bundle) and bundle in allowed) or (bool(name) and name in allowed)


def _classify_browser(
    tool: str,
    risk_meta: RiskMetadata,
) -> tuple[ActionCategory, RiskLevel, str, str] | None:
    """归类浏览器只读、本机写、外站写与人工接力操作。"""
    if tool in _BROWSER_HANDOFF_TOOLS or risk_meta.handoff_reason is not None:
        return (
            ActionCategory.BROWSER_HANDOFF,
            RiskLevel.L2,
            "browser_handoff_required",
            "Human handoff is required for passkey, 2FA, CAPTCHA, login, or payment.",
        )
    if tool in _BROWSER_READ_TOOLS:
        return ActionCategory.READ_ONLY, RiskLevel.L0, "browser_readonly_l0", "Read-only browser observation."
    if tool not in _BROWSER_WRITE_TOOLS:
        return None
    if is_localhost_origin(risk_meta.url_origin):
        return (
            ActionCategory.BROWSER_LOCALHOST_WRITE,
            RiskLevel.L1,
            "browser_localhost_l1",
            f"Localhost browser interaction ({risk_meta.url_origin}).",
        )
    return (
        ActionCategory.BROWSER_EXTERNAL_WRITE,
        RiskLevel.L2,
        "browser_external_write_l2",
        f"External-site browser write ({risk_meta.url_origin or 'unknown origin'}) requires L2 approval.",
    )


def _classify_computer(
    tool: str,
    policy: PermissionPolicy,
    risk_meta: RiskMetadata,
) -> tuple[ActionCategory, RiskLevel, str, str] | None:
    """归类桌面 GUI 后台语义读写、前台接管与非白名单应用操作。"""
    if tool in _COMPUTER_READ_TOOLS:
        if risk_meta.requires_foreground:
            return (
                ActionCategory.COMPUTER_FOREGROUND,
                RiskLevel.L2,
                "computer_foreground_l2",
                "Foreground window restoration requires L2 approval.",
            )
        if _is_whitelisted_app(policy, risk_meta) or (not risk_meta.app_bundle_id and not risk_meta.app_name):
            return ActionCategory.READ_ONLY, RiskLevel.L0, "computer_readonly_l0", "Read-only computer inspection."
        return (
            ActionCategory.COMPUTER_FOREGROUND,
            RiskLevel.L2,
            "computer_unlisted_app_l2",
            "Non-whitelisted desktop app access requires L2 approval.",
        )
    if tool not in _COMPUTER_WRITE_TOOLS:
        return None
    if risk_meta.requires_foreground or not _is_whitelisted_app(policy, risk_meta):
        return (
            ActionCategory.COMPUTER_FOREGROUND,
            RiskLevel.L2,
            "computer_foreground_l2",
            "Foreground or non-whitelisted computer action requires L2 approval.",
        )
    return (
        ActionCategory.COMPUTER_BACKGROUND_WRITE,
        RiskLevel.L1,
        "computer_background_write_l1",
        "Whitelisted background semantic computer action.",
    )


def classify_action(
    *,
    tool: str,
    policy: PermissionPolicy,
    risk_meta: RiskMetadata,
    path_checks: tuple[PathCheckResult, ...],
    shell_analysis: ShellAnalysisResult | None,
) -> tuple[ActionCategory, RiskLevel, str, str]:
    """综合路径检查、Shell AST、浏览器、桌面与工作区工具类型确定操作类别与风险等级。"""
    l2_path = next((chk for chk in path_checks if chk.risk_level == RiskLevel.L2), None)
    if l2_path is not None:
        cat = ActionCategory.OUT_OF_ROOT_ACCESS if not l2_path.within_allowed_roots else ActionCategory.SENSITIVE_PATH
        return cat, RiskLevel.L2, l2_path.reason_code, l2_path.reason

    if shell_analysis is not None:
        if shell_analysis.risk_level == RiskLevel.L0 and shell_analysis.is_ello_host_primitive:
            return (
                ActionCategory.READ_ONLY,
                RiskLevel.L0,
                "shell_ello_host_primitive_l0",
                "Shell AST verified controlled built-in ello host primitive.",
            )
        if shell_analysis.is_safe_l1:
            return (
                ActionCategory.SHELL_COMMAND,
                RiskLevel.L1,
                "shell_safe_l1",
                "Shell AST verified all subcommands safe.",
            )
        reason = shell_analysis.reasons[0] if shell_analysis.reasons else "Shell command requires L2 approval."
        return ActionCategory.SHELL_COMMAND, RiskLevel.L2, "shell_escalated_l2", reason

    browser_cls = _classify_browser(tool, risk_meta)
    if browser_cls is not None:
        return browser_cls

    computer_cls = _classify_computer(tool, policy, risk_meta)
    if computer_cls is not None:
        return computer_cls

    if tool in READONLY_TOOLS:
        return ActionCategory.READ_ONLY, RiskLevel.L0, "readonly_l0", "Read-only workspace operation."

    if tool in WORKSPACE_WRITE_TOOLS:
        return (
            ActionCategory.WORKSPACE_FILE_EDIT,
            RiskLevel.L1,
            "workspace_file_edit_l1",
            "Workspace file edit contained within allowed roots.",
        )

    return (
        ActionCategory.OUT_OF_ROOT_ACCESS,
        RiskLevel.L2,
        "unknown_tool_l2",
        f"Unclassified tool '{tool}' escalates to L2.",
    )


def apply_permission_matrix(
    *,
    effective_mode: SessionPermissionMode,
    category: ActionCategory,
    risk_level: RiskLevel,
    detail_code: str,
    detail_reason: str,
    fallback_code: str | None,
) -> tuple[PermissionAction, str, str]:
    """按四档权限矩阵结合生效模式与操作风险计算最终执行动作。"""
    if category == ActionCategory.BROWSER_HANDOFF:
        return PermissionAction.ASK, detail_code, detail_reason
    if risk_level == RiskLevel.L0:
        return PermissionAction.ALLOW, detail_code, detail_reason
    if effective_mode == "full_access":
        return PermissionAction.ALLOW, f"full_access_{detail_code}", detail_reason
    if effective_mode == "smart_auto":
        if risk_level == RiskLevel.L1:
            return PermissionAction.ALLOW, f"smart_auto_{detail_code}", detail_reason
        return PermissionAction.ASK, detail_code, detail_reason
    if effective_mode == "accept_edits":
        if category == ActionCategory.WORKSPACE_FILE_EDIT and risk_level == RiskLevel.L1:
            return PermissionAction.ALLOW, "accept_edits_workspace_edit", detail_reason
        return PermissionAction.ASK, detail_code, detail_reason
    return PermissionAction.ASK, fallback_code or detail_code, detail_reason


__all__ = [
    "READONLY_TOOLS",
    "SHELL_TOOLS",
    "WORKSPACE_WRITE_TOOLS",
    "apply_permission_matrix",
    "classify_action",
    "collect_paths",
    "extract_command_text",
    "infer_is_write",
    "resolve_effective_mode",
    "resolve_permission_mode",
]
