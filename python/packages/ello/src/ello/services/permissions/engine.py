# pyright: strict
"""四级统一权限引擎：实现四档风险决策矩阵、Bot inherit 解析、smart_auto 安全回退与 L3 不可绕过硬阻断。"""

from __future__ import annotations

import asyncio
from collections.abc import Mapping
from typing import Any

from ello.core.errors import DomainErrorCode, HardBlockedL3Error
from ello.core.logging import log
from ello.models import BotPermissionMode, SessionPermissionMode

from .classifier import (
    SHELL_TOOLS,
    apply_permission_matrix,
    classify_action,
    collect_paths,
    extract_command_text,
    infer_is_write,
    resolve_effective_mode,
    resolve_permission_mode,
)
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
from .paths import check_l3_metadata, inspect_path_sync
from .shell_ast import ShellCommandAnalyzer


def _inspect_paths_batch(
    paths: tuple[str, ...],
    policy: PermissionPolicy,
    *,
    is_write: bool,
) -> tuple[PathCheckResult, ...]:
    """在工作线程中批量执行路径 realpath 边界与红线检查。"""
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
        normalized_tool = tool.strip().lower()
        requested_mode = self.resolve_mode(
            policy,
            session_permission_mode=session_perm,
            bot_permission_mode=bot_perm,
        )
        effective_mode, fallback_applied, fallback_code = resolve_effective_mode(requested_mode, policy, meta)
        should_raise = policy.raise_on_l3 if raise_on_l3 is None else raise_on_l3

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

        target_paths = collect_paths(args, meta)
        is_write = infer_is_write(normalized_tool, meta)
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

        shell_analysis: ShellAnalysisResult | None = None
        if normalized_tool in SHELL_TOOLS:
            command_text = extract_command_text(args)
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

        if tool in policy.deny_tools or normalized_tool in policy.deny_tools:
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

        category, risk_level, detail_code, detail_reason = classify_action(
            tool=normalized_tool,
            policy=policy,
            risk_meta=meta,
            path_checks=path_checks,
            shell_analysis=shell_analysis,
        )

        if (tool in policy.ask_tools or normalized_tool in policy.ask_tools) and risk_level != RiskLevel.L3:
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

        action, final_code, final_reason = apply_permission_matrix(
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
        """构造统一的 L3 硬阻断判定结果。"""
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
        """记录 L3 拦截告警并在强制模式下抛出 `HardBlockedL3Error`。"""
        log.warning(
            "权限引擎触发 L3 硬阻断",
            event_name="permission_l3_blocked",
            tool=tool,
            reason_code=decision.reason_code,
            requested_mode=decision.requested_mode,
        )
        if should_raise:
            raise HardBlockedL3Error(
                decision.reason,
                details={"tool": tool, "reason_code": decision.reason_code},
            )
        return decision


__all__ = [
    "PermissionEngine",
    "resolve_permission_mode",
]
