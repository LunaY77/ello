# pyright: strict
"""CLI 防封号合规硬门禁（`11-agy-integration-and-ban-risk-study.md` 硬红线）。

针对使用个人订阅制外部 CLI Harness（`agy` / `claude` / `codex`）的目标 Bot：
1. 硬拒绝最小触发间隔 `< 15 分钟`（`900s`）的 `interval` 与 `cron` 调度；
2. 硬拒绝 `overlap_policy == "parallel"`；
3. 返回结构化验证错误，明确引导用户将高频或并发 7×24 自动化 Bot 切换为官方按量 API Key 的 `native` Harness。
"""

from __future__ import annotations

from typing import Protocol, cast

from ello.db.v2_schema import WorkflowOverlapPolicy, WorkflowTriggerKind
from ello.harness.v2.base import AuthMode
from ello.harness.v2.registry import HarnessRegistry
from ello.realtime.session_bus import HARNESS_IDS, HarnessId

from .errors import WorkflowComplianceError
from .schedule import min_cron_interval_seconds, parse_interval_seconds

CLI_SUBSCRIPTION_HARNESSES: frozenset[str] = frozenset({"agy", "claude", "codex"})
CLI_MIN_CADENCE_SECONDS: int = 900  # 15 分钟硬红线
_NON_SUBSCRIPTION_AUTH_MODES: frozenset[AuthMode] = frozenset({"api_key", "enterprise_adc"})


class AuthModeResolver(Protocol):
    """按 `harness_id` 解析当前认证模式的抽象协议（未确认时按 fail-closed 视为个人订阅）。"""

    async def resolve_auth_mode(self, harness_id: str) -> AuthMode:
        """返回目标 Harness 的认证模式。"""
        ...


class HarnessRegistryAuthModeResolver:
    """基于 `HarnessRegistry` 探测结果解析外部 CLI 认证模式的默认实现。"""

    def __init__(self, registry: HarnessRegistry, *, allow_probe: bool = False) -> None:
        self._registry = registry
        self._allow_probe = allow_probe

    async def resolve_auth_mode(self, harness_id: str) -> AuthMode:
        """查询目标 Harness 的 `auth_mode`；`native` 直接返回 `api_key`，外部 CLI 未命中缓存时保守返回 `unknown`。"""
        if harness_id == "native":
            return "api_key"
        for cached in self._registry.cached_results():
            if cached.harness_id == harness_id:
                return cached.auth_mode
        if self._allow_probe and harness_id in HARNESS_IDS:
            typed_id = cast(HarnessId, harness_id)
            if typed_id in self._registry.registered_ids():
                probed = await self._registry.probe_one(typed_id, force=False)
                return probed.auth_mode
        return "unknown"


def is_personal_subscription_cli(harness_id: str, auth_mode: AuthMode = "unknown") -> bool:
    """判断目标 Harness 是否落入个人订阅制外部 CLI 管控范围（fail-closed：未知认证模式按个人订阅处理）。"""
    if harness_id not in CLI_SUBSCRIPTION_HARNESSES:
        return False
    return auth_mode not in _NON_SUBSCRIPTION_AUTH_MODES


def enforce_workflow_cli_compliance(
    *,
    harness_id: str,
    auth_mode: AuthMode = "unknown",
    trigger_kind: WorkflowTriggerKind,
    schedule_expr: str | None,
    overlap_policy: WorkflowOverlapPolicy,
) -> None:
    """校验工作流配置是否满足个人订阅制 CLI 防封号红线，违规时抛出 `WorkflowComplianceError`。"""
    if not is_personal_subscription_cli(harness_id, auth_mode):
        return

    if overlap_policy == "parallel":
        raise WorkflowComplianceError(
            harness_id=harness_id,
            auth_mode=auth_mode,
            violation="parallel_overlap_forbidden",
            message=(
                f"Personal-subscription CLI harness '{harness_id}' forbids overlap_policy='parallel' "
                "to prevent provider ToS violations and account suspension. "
                "Switch the bot to the official API-key 'native' harness for parallel 24/7 automation, "
                "or use overlap_policy='skip' or 'queue'."
            ),
            guidance=(
                "Switch the target bot's default_harness_id to 'native' (official API key) for parallel runs, "
                "or change overlap_policy to 'skip' or 'queue'."
            ),
        )

    if trigger_kind == "interval" and schedule_expr:
        seconds = parse_interval_seconds(schedule_expr)
        if seconds < CLI_MIN_CADENCE_SECONDS:
            raise WorkflowComplianceError(
                harness_id=harness_id,
                auth_mode=auth_mode,
                violation="cadence_too_frequent",
                min_interval_seconds=CLI_MIN_CADENCE_SECONDS,
                observed_interval_seconds=seconds,
                message=(
                    f"Personal-subscription CLI harness '{harness_id}' rejects interval {seconds}s "
                    f"(< {CLI_MIN_CADENCE_SECONDS}s / 15 minutes) to avoid ToS ban risk. "
                    "Switch the bot to the official API-key 'native' harness for high-frequency automation, "
                    "or increase the interval to >= 900s and pair with a zero-token precheck_cmd."
                ),
                guidance=(
                    "Switch the target bot's default_harness_id to 'native' (official API key) for <15 min "
                    "schedules, or set interval >= 900s (15 minutes)."
                ),
            )

    if trigger_kind == "cron" and schedule_expr:
        min_gap = min_cron_interval_seconds(schedule_expr, early_stop_below=CLI_MIN_CADENCE_SECONDS)
        if min_gap is not None and min_gap < CLI_MIN_CADENCE_SECONDS:
            raise WorkflowComplianceError(
                harness_id=harness_id,
                auth_mode=auth_mode,
                violation="cadence_too_frequent",
                min_interval_seconds=CLI_MIN_CADENCE_SECONDS,
                observed_interval_seconds=min_gap,
                message=(
                    f"Personal-subscription CLI harness '{harness_id}' rejects cron '{schedule_expr}' "
                    f"whose minimum consecutive interval is {min_gap}s (< {CLI_MIN_CADENCE_SECONDS}s / 15 minutes). "
                    "Switch the bot to the official API-key 'native' harness for high-frequency 24/7 automation, "
                    "or widen the cron cadence to >= 15 minutes."
                ),
                guidance=(
                    "Switch the target bot's default_harness_id to 'native' (official API key) for <15 min "
                    "cron schedules, or widen the cron cadence to at least 15 minutes."
                ),
            )


__all__ = [
    "CLI_MIN_CADENCE_SECONDS",
    "CLI_SUBSCRIPTION_HARNESSES",
    "AuthModeResolver",
    "HarnessRegistryAuthModeResolver",
    "enforce_workflow_cli_compliance",
    "is_personal_subscription_cli",
]
