# pyright: strict
"""执行宿主路由器（ExecutionHostRouter）：browser_* 桌面优先/无头同构降级，computer_* 诚实报错。"""

from __future__ import annotations

from collections.abc import Awaitable, Callable

from pydantic import JsonValue

from ello.core.errors import DesktopHostUnavailableError
from ello.core.logging import log

from .bridge import HostBridge
from .models import DesktopHostInfo, ExecutionRouteDecision
from .registry import ExecutionHostRegistry

type HeadlessExecutor[T] = Callable[[str, dict[str, JsonValue]], Awaitable[T]]


class ExecutionHostRouter:
    """按能力与会话目标统一路由 `browser_*`（可降级无头）与 `computer_*`（离线诚实报 503）。"""

    def __init__(self, bridge: HostBridge) -> None:
        self._bridge = bridge

    @property
    def bridge(self) -> HostBridge:
        """底层 `HostBridge` 实例。"""
        return self._bridge

    @property
    def registry(self) -> ExecutionHostRegistry:
        """底层桌面宿主注册表。"""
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

        match = self.registry.find_capable_host("webview_browser", preferred_host_id=preferred_host_id)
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
        """解析 `computer_*` 目标桌面宿主；无在线 `macos_computer_use` 宿主时诚实抛出 `DesktopHostUnavailableError`。"""
        match = self.registry.find_capable_host("macos_computer_use", preferred_host_id=preferred_host_id)
        if match is None:
            raise DesktopHostUnavailableError(
                "Computer Use requires an online desktop host with 'macos_computer_use' capability.",
                details={"required_capability": "macos_computer_use"},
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


__all__ = ["ExecutionHostRouter", "HeadlessExecutor"]
