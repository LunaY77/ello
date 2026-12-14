# pyright: strict
"""执行宿主路由器（ExecutionHostRouter）：支持 `--on <host>` 路由、browser_* 无头降级与通用跨机执行。"""

from __future__ import annotations

from collections.abc import Awaitable, Callable, Mapping

from pydantic import JsonValue

from ello.core.logging import log
from ello.services.realtime.session_bus import HarnessId

from .bridge import ExecChunkHook, HostBridge
from .errors import DesktopHostUnavailableError
from .models import (
    DEFAULT_MAX_INLINE_ARTIFACT_BYTES,
    DesktopHostInfo,
    ExecutionRouteDecision,
    HostCapability,
    HostExecOutcome,
)
from .registry import ExecutionHostRegistry

type HeadlessExecutor[T] = Callable[[str, dict[str, JsonValue]], Awaitable[T]]


class ExecutionHostRouter:
    """按能力与 `--on <host>`（`preferred_host_id`）统一路由 `browser_*`、`computer_*` 与 `host.exec.*`。"""

    def __init__(self, bridge: HostBridge) -> None:
        self._bridge = bridge

    @property
    def bridge(self) -> HostBridge:
        """底层 `HostBridge` 实例。"""
        return self._bridge

    @property
    def registry(self) -> ExecutionHostRegistry:
        """底层执行宿主注册表。"""
        return self._bridge.registry

    def resolve_browser_route(
        self,
        *,
        computer_target: str | None = None,
        is_background_workflow: bool = False,
        preferred_host_id: str | None = None,
    ) -> ExecutionRouteDecision:
        """决定 `browser_*` 执行落点：桌面 `webview_browser` 在线优先，否则无缝降级至 `headless`。"""
        normalized_target = (computer_target or "local").strip().lower()
        if is_background_workflow:
            return ExecutionRouteDecision(
                target="headless",
                reason="background_workflow_headless",
            )
        if normalized_target in {"headless", "cloud"}:
            return ExecutionRouteDecision(
                target="headless",
                reason=f"session_target_{normalized_target}",
            )

        match = self.registry.find_capable_host(
            "webview_browser",
            preferred_host_id=preferred_host_id,
            strict_preferred=preferred_host_id is not None,
        )
        if match is not None:
            info, _ = match
            return ExecutionRouteDecision(
                target="desktop",
                host_id=info.host_id,
                cdp_ws_url=info.cdp_ws_url,
                reason="desktop_webview_browser_online",
            )

        return ExecutionRouteDecision(
            target="headless",
            reason="desktop_offline_headless_degrade",
        )

    async def dispatch_browser(
        self,
        method: str,
        params: dict[str, JsonValue],
        *,
        headless_executor: HeadlessExecutor[JsonValue],
        computer_target: str | None = None,
        is_background_workflow: bool = False,
        preferred_host_id: str | None = None,
        timeout: float | None = None,
    ) -> tuple[ExecutionRouteDecision, JsonValue]:
        """派发 `browser_*` 方法：桌面优先，若桌面在途断连则自动同构降级至 `HeadlessBrowserPool`。"""
        decision = self.resolve_browser_route(
            computer_target=computer_target,
            is_background_workflow=is_background_workflow,
            preferred_host_id=preferred_host_id,
        )
        if decision.target == "desktop" and decision.host_id is not None:
            try:
                result = await self._bridge.call_host(decision.host_id, method, params, timeout=timeout)
            except DesktopHostUnavailableError as exc:
                log.warning(
                    "桌面宿主执行期间断线，自动降级至 HeadlessBrowserPool",
                    event_name="host_router_headless_degrade",
                    host_id=decision.host_id,
                    method=method,
                    error=exc.message,
                )
                degraded = ExecutionRouteDecision(
                    target="headless",
                    reason="desktop_disconnected_headless_degrade",
                )
                headless_result = await headless_executor(method, params)
                return degraded, headless_result
            return decision, result

        headless_result = await headless_executor(method, params)
        return decision, headless_result

    def resolve_computer_route(self, *, preferred_host_id: str | None = None) -> DesktopHostInfo:
        """解析 `computer_*` 目标桌面宿主；指定 `--on <host>` 时严格匹配该宿主，不可用时诚实报 503。"""
        match = self.registry.find_capable_host(
            "macos_computer_use",
            preferred_host_id=preferred_host_id,
            strict_preferred=preferred_host_id is not None,
        )
        if match is None:
            raise DesktopHostUnavailableError(
                "Computer Use requires an online desktop host with 'macos_computer_use' capability.",
                details={
                    "required_capability": "macos_computer_use",
                    "preferred_host_id": preferred_host_id,
                },
            )
        return match[0]

    async def dispatch_computer(
        self,
        method: str,
        params: dict[str, JsonValue],
        *,
        preferred_host_id: str | None = None,
        timeout: float | None = None,
    ) -> tuple[DesktopHostInfo, JsonValue]:
        """严格将 `computer_*` 调用路由至具备 `macos_computer_use` 能力的在线桌面宿主，绝不伪造成功。"""
        info = self.resolve_computer_route(preferred_host_id=preferred_host_id)
        result = await self._bridge.call_host(info.host_id, method, params, timeout=timeout)
        return info, result

    def resolve_exec_route(
        self,
        capability: HostCapability,
        *,
        preferred_host_id: str | None = None,
    ) -> DesktopHostInfo:
        """解析通用跨机执行目标宿主；当显式传入 `--on <host>`（`preferred_host_id`）时严禁越权回退到其他节点。"""
        match = self.registry.find_capable_host(
            capability,
            preferred_host_id=preferred_host_id,
            strict_preferred=preferred_host_id is not None,
        )
        if match is None:
            if preferred_host_id is not None:
                raise DesktopHostUnavailableError(
                    f"Target host '{preferred_host_id}' is offline or lacks required capability '{capability}'.",
                    details={
                        "required_capability": capability,
                        "preferred_host_id": preferred_host_id,
                    },
                )
            raise DesktopHostUnavailableError(
                f"No online execution host advertises required capability '{capability}'.",
                details={"required_capability": capability},
            )
        return match[0]

    async def dispatch_exec(
        self,
        *,
        capability: HostCapability,
        action: str,
        args: Mapping[str, JsonValue] | None = None,
        preferred_host_id: str | None = None,
        call_id: str | None = None,
        idempotency_key: str | None = None,
        cwd: str | None = None,
        env_overrides: Mapping[str, str] | None = None,
        timeout_sec: float = 60.0,
        stream: bool = True,
        max_inline_bytes: int = DEFAULT_MAX_INLINE_ARTIFACT_BYTES,
        session_id: str | None = None,
        run_id: str | None = None,
        harness: HarnessId = "native",
        on_chunk: ExecChunkHook | None = None,
    ) -> tuple[DesktopHostInfo, HostExecOutcome]:
        """按能力与 `--on <host>` 路由并执行跨机通用任务，流式回传脱敏输出并支持幂等取消。"""
        info = self.resolve_exec_route(capability, preferred_host_id=preferred_host_id)
        outcome = await self._bridge.exec_on_host(
            info.host_id,
            capability=capability,
            action=action,
            args=args,
            call_id=call_id,
            idempotency_key=idempotency_key,
            cwd=cwd,
            env_overrides=env_overrides,
            timeout_sec=timeout_sec,
            stream=stream,
            max_inline_bytes=max_inline_bytes,
            session_id=session_id,
            run_id=run_id,
            harness=harness,
            on_chunk=on_chunk,
        )
        return info, outcome


__all__ = ["ExecutionHostRouter", "HeadlessExecutor"]
