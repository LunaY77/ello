# pyright: strict
"""四级统一权限引擎：实现 D1/A1 矩阵、Bot inherit 解析、smart_auto 安全回退与 L3 不可绕过硬阻断。"""

from __future__ import annotations

import asyncio
from collections.abc import Mapping, Sequence
from typing import Any, cast

from loguru import logger

from ello.core.errors import DomainErrorCode, HardBlockedL3Error
from ello.db.v2_schema import BotPermissionMode, SessionPermissionMode

from .models import (
    ActionCategory,
    PathCheckResult,
    PermissionAction,
    PermissionDecision,
    PermissionPolicy,
    RiskLevel,
    RiskMetadata,
    ShellAnalysisResult,
    max_risk,
)
from .paths import check_l3_metadata, inspect_path_sync, is_localhost_origin
from .shell_ast import ShellCommandAnalyzer

_READONLY_TOOLS: frozenset[str] = frozenset(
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

_WORKSPACE_WRITE_TOOLS: frozenset[str] = frozenset(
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

_SHELL_TOOLS: frozenset[str] = frozenset({"bash", "shell", "run_command", "exec_command", "terminal_exec"})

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


def _resolve_effective_mode(
    requested: SessionPermissionMode,
    policy: PermissionPolicy,
    risk_meta: RiskMetadata,
) -> tuple[SessionPermissionMode, bool, str | None]:
    if requested == "smart_auto" and not risk_meta.harness_supports_smart_auto:
        return "ask", True, "smart_auto_unsupported_fallback_ask"
    if requested == "full_access" and not policy.allow_full_access:
        return "ask", True, "full_access_disabled_by_host"
    return requested, False, None


def _collect_paths(arguments: Mapping[str, Any], risk_meta: RiskMetadata) -> tuple[str, ...]:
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


def _is_whitelisted_app(policy: PermissionPolicy, risk_meta: RiskMetadata) -> bool:
    if not policy.whitelisted_computer_apps:
        return False
    allowed = {item.strip().lower() for item in policy.whitelisted_computer_apps}
    bundle = (risk_meta.app_bundle_id or "").strip().lower()
    name = (risk_meta.app_name or "").strip().lower()
    return (bool(bundle) and bundle in allowed) or (bool(name) and name in allowed)


def _extract_command_text(arguments: Mapping[str, Any]) -> str:
    for key in ("command", "cmd", "script"):
        val = arguments.get(key)
        if isinstance(val, str):
            return val
    return ""


def _infer_is_write(tool: str, risk_meta: RiskMetadata) -> bool:
    if risk_meta.is_write_action is not None:
        return risk_meta.is_write_action
    if tool in _WORKSPACE_WRITE_TOOLS or tool in _BROWSER_WRITE_TOOLS or tool in _COMPUTER_WRITE_TOOLS:
        return True
    return not (tool in _READONLY_TOOLS or tool in _BROWSER_READ_TOOLS or tool in _COMPUTER_READ_TOOLS)


def _inspect_paths_batch(
    paths: tuple[str, ...],
    policy: PermissionPolicy,
    *,
    is_write: bool,
) -> tuple[PathCheckResult, ...]:
    return tuple(inspect_path_sync(raw, policy, is_write=is_write) for raw in paths)


class PermissionEngine:
    """统一四级权限策略引擎（ask / accept_edits / smart_auto / full_access + L0–L3 + Shell AST）。"""

    def __init__(self, *, shell_analyzer: ShellCommandAnalyzer | None = None) -> None:
        self._shell_analyzer = shell_analyzer or ShellCommandAnalyzer()

    @property
    def shell_analyzer(self) -> ShellCommandAnalyzer:
        """内置 POSIX Shell AST 安全分析器。"""
        return self._shell_analyzer

    def resolve_mode(
        self,
        policy: PermissionPolicy,
        *,
        session_permission_mode: SessionPermissionMode | BotPermissionMode | None = None,
        bot_permission_mode: BotPermissionMode = "inherit",
    ) -> SessionPermissionMode:
        """解析会话、Bot（含 inherit）、项目与全局四层默认权限模式。"""
        return resolve_permission_mode(
            policy,
            session_permission_mode=session_permission_mode,
            bot_permission_mode=bot_permission_mode,
        )

    async def decide(
        self,
        policy: PermissionPolicy,
        session_perm: SessionPermissionMode | BotPermissionMode | None,
        tool: str,
        arguments: Mapping[str, Any] | None = None,
        risk_meta: RiskMetadata | None = None,
        *,
        bot_perm: BotPermissionMode = "inherit",
        raise_on_l3: bool | None = None,
    ) -> PermissionDecision:
        """异步评估工具调用风险分级与执行动作（所有路径 realpath 检查均在线程中异步执行）。"""
        args = arguments or {}
        meta = risk_meta or RiskMetadata()
        requested_mode = self.resolve_mode(
            policy,
            session_permission_mode=session_perm,
            bot_permission_mode=bot_perm,
        )
        effective_mode, fallback_applied, fallback_code = _resolve_effective_mode(requested_mode, policy, meta)
        should_raise = policy.raise_on_l3 if raise_on_l3 is None else raise_on_l3

        # 1. 元数据级 L3 硬阻断（密码管理器 / 钥匙串 / 系统隐私设置 / 凭证页）—— 绝对优先，不可绕过
        l3_meta = check_l3_metadata(meta)
        if l3_meta is not None:
            decision = self._build_l3_decision(
                requested_mode=requested_mode,
                effective_mode=effective_mode,
                reason_code=l3_meta[0],
                reason=l3_meta[1],
                fallback_applied=fallback_applied,
            )
            return self._finalize_l3(decision, should_raise=should_raise, tool=tool)

        # 2. 目标路径 realpath 边界、符号链接逃逸与敏感路径检查
        target_paths = _collect_paths(args, meta)
        is_write = _infer_is_write(tool, meta)
        path_checks = (
            await asyncio.to_thread(_inspect_paths_batch, target_paths, policy, is_write=is_write)
            if target_paths
            else ()
        )
        l3_path = next((chk for chk in path_checks if chk.risk_level == RiskLevel.L3), None)
        if l3_path is not None:
            decision = self._build_l3_decision(
                requested_mode=requested_mode,
                effective_mode=effective_mode,
                reason_code=l3_path.reason_code,
                reason=l3_path.reason,
                path_checks=path_checks,
                fallback_applied=fallback_applied,
            )
            return self._finalize_l3(decision, should_raise=should_raise, tool=tool)

        # 3. Shell 工具走 POSIX Shell AST 深度解析（先检测 L3，再判定 L1/L2）
        shell_analysis: ShellAnalysisResult | None = None
        if tool in _SHELL_TOOLS:
            command_text = _extract_command_text(args)
            shell_analysis = await self._shell_analyzer.analyze_async(command_text, policy=policy)
            if shell_analysis.risk_level == RiskLevel.L3:
                reason = shell_analysis.reasons[0] if shell_analysis.reasons else "Shell command hit L3 guardrail."
                decision = self._build_l3_decision(
                    requested_mode=requested_mode,
                    effective_mode=effective_mode,
                    reason_code="l3_shell_blocked",
                    reason=reason,
                    shell_analysis=shell_analysis,
                    path_checks=path_checks,
                    fallback_applied=fallback_applied,
                )
                return self._finalize_l3(decision, should_raise=should_raise, tool=tool)

        # 4. 显式工具级 deny / ask 规则
        if tool in policy.deny_tools:
            return PermissionDecision(
                action=PermissionAction.DENY,
                risk_level=RiskLevel.L2,
                effective_mode=effective_mode,
                requested_mode=requested_mode,
                category=ActionCategory.HARD_BLOCKED,
                reason=f"Tool '{tool}' is explicitly denied by policy.",
                reason_code="policy_deny_tool",
                shell_analysis=shell_analysis,
                path_checks=path_checks,
                fallback_applied=fallback_applied,
            )

        category, risk_level, detail_code, detail_reason = self._classify_action(
            tool=tool,
            policy=policy,
            risk_meta=meta,
            path_checks=path_checks,
            shell_analysis=shell_analysis,
        )

        if tool in policy.ask_tools and risk_level != RiskLevel.L3:
            return PermissionDecision(
                action=PermissionAction.ASK,
                risk_level=max_risk(risk_level, RiskLevel.L1),
                effective_mode=effective_mode,
                requested_mode=requested_mode,
                category=category,
                reason=f"Tool '{tool}' requires explicit user approval by policy.",
                reason_code="policy_ask_tool",
                shell_analysis=shell_analysis,
                path_checks=path_checks,
                fallback_applied=fallback_applied,
            )

        action, final_code, final_reason = self._apply_matrix(
            effective_mode=effective_mode,
            category=category,
            risk_level=risk_level,
            detail_code=detail_code,
            detail_reason=detail_reason,
            fallback_code=fallback_code,
        )

        return PermissionDecision(
            action=action,
            risk_level=risk_level,
            effective_mode=effective_mode,
            requested_mode=requested_mode,
            category=category,
            reason=final_reason,
            reason_code=final_code,
            shell_analysis=shell_analysis,
            path_checks=path_checks,
            fallback_applied=fallback_applied,
        )

    async def enforce(
        self,
        policy: PermissionPolicy,
        session_perm: SessionPermissionMode | BotPermissionMode | None,
        tool: str,
        arguments: Mapping[str, Any] | None = None,
        risk_meta: RiskMetadata | None = None,
        *,
        bot_perm: BotPermissionMode = "inherit",
    ) -> PermissionDecision:
        """执行权限判定并在命中 L3 红线时直接抛出 `HardBlockedL3Error`。"""
        return await self.decide(
            policy,
            session_perm,
            tool,
            arguments,
            risk_meta,
            bot_perm=bot_perm,
            raise_on_l3=True,
        )

    @staticmethod
    def _build_l3_decision(
        *,
        requested_mode: SessionPermissionMode,
        effective_mode: SessionPermissionMode,
        reason_code: str,
        reason: str,
        shell_analysis: ShellAnalysisResult | None = None,
        path_checks: tuple[PathCheckResult, ...] = (),
        fallback_applied: bool = False,
    ) -> PermissionDecision:
        return PermissionDecision(
            action=PermissionAction.HARD_BLOCKED_L3,
            risk_level=RiskLevel.L3,
            effective_mode=effective_mode,
            requested_mode=requested_mode,
            category=ActionCategory.HARD_BLOCKED,
            reason=reason,
            reason_code=reason_code,
            error_code=DomainErrorCode.HARD_BLOCKED_L3,
            shell_analysis=shell_analysis,
            path_checks=path_checks,
            fallback_applied=fallback_applied,
        )

    @staticmethod
    def _finalize_l3(decision: PermissionDecision, *, should_raise: bool, tool: str) -> PermissionDecision:
        logger.warning(
            "权限引擎触发 L3 硬阻断 tool={} reason_code={} requested_mode={}",
            tool,
            decision.reason_code,
            decision.requested_mode,
        )
        if should_raise:
            raise HardBlockedL3Error(
                decision.reason,
                details={"tool": tool, "reason_code": decision.reason_code},
            )
        return decision

    @staticmethod
    def _classify_browser(
        tool: str,
        risk_meta: RiskMetadata,
    ) -> tuple[ActionCategory, RiskLevel, str, str] | None:
        if tool in _BROWSER_HANDOFF_TOOLS or risk_meta.handoff_reason is not None:
            return (
                ActionCategory.BROWSER_HANDOFF,
                RiskLevel.L2,
                "browser_handoff_required",
                "Human handoff is required for passkey, 2FA, CAPTCHA, login, or payment.",
            )
        if tool in _BROWSER_READ_TOOLS:
            return ActionCategory.READ_ONLY, RiskLevel.L0, "browser_readonly_l0", "Read-only browser observation."
        if tool in _BROWSER_WRITE_TOOLS:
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
        return None

    @staticmethod
    def _classify_computer(
        tool: str,
        policy: PermissionPolicy,
        risk_meta: RiskMetadata,
    ) -> tuple[ActionCategory, RiskLevel, str, str] | None:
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
        if tool in _COMPUTER_WRITE_TOOLS:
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
        return None

    def _classify_action(
        self,
        *,
        tool: str,
        policy: PermissionPolicy,
        risk_meta: RiskMetadata,
        path_checks: tuple[PathCheckResult, ...],
        shell_analysis: ShellAnalysisResult | None,
    ) -> tuple[ActionCategory, RiskLevel, str, str]:
        l2_path = next((chk for chk in path_checks if chk.risk_level == RiskLevel.L2), None)
        if l2_path is not None:
            cat = (
                ActionCategory.OUT_OF_ROOT_ACCESS if not l2_path.within_allowed_roots else ActionCategory.SENSITIVE_PATH
            )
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

        browser_cls = self._classify_browser(tool, risk_meta)
        if browser_cls is not None:
            return browser_cls

        computer_cls = self._classify_computer(tool, policy, risk_meta)
        if computer_cls is not None:
            return computer_cls

        if tool in _READONLY_TOOLS:
            return ActionCategory.READ_ONLY, RiskLevel.L0, "readonly_l0", "Read-only workspace operation."

        if tool in _WORKSPACE_WRITE_TOOLS:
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

    @staticmethod
    def _apply_matrix(
        *,
        effective_mode: SessionPermissionMode,
        category: ActionCategory,
        risk_level: RiskLevel,
        detail_code: str,
        detail_reason: str,
        fallback_code: str | None,
    ) -> tuple[PermissionAction, str, str]:
        # 人工接力（Passkey/2FA/CAPTCHA/支付）永远走审批，无法自动完成
        if category == ActionCategory.BROWSER_HANDOFF:
            return PermissionAction.ASK, detail_code, detail_reason

        # L0 只读观察在全部四档模式下均放行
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

        # ask 模式（含 smart_auto 不支持回退 / full_access 宿主关闭回退）
        code = fallback_code or detail_code
        return PermissionAction.ASK, code, detail_reason


__all__ = [
    "PermissionEngine",
    "resolve_permission_mode",
]
