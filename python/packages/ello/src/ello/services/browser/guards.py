# pyright: strict
"""浏览器执行守卫：权限门禁、SecretRef 末点解引用、人工接管暂停与虚拟光标广播。"""

from __future__ import annotations

import asyncio
import contextlib
from typing import Protocol
from uuid import uuid4

from pydantic import JsonValue

from ello.core.logging import log
from ello.models.enums import BrowserHostKind
from ello.services.host_bridge import DesktopHostUnavailableError, ExecutionHostRouter
from ello.services.inbox import (
    BrowserHandoffInboxPayload,
    BrowserWriteInboxPayload,
    InboxItemView,
    InboxService,
)
from ello.services.permissions import PermissionAction, PermissionEngine, RiskMetadata
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.session_bus import BrowserAgentCursorPayload, BrowserHandoffRequiredPayload
from ello.services.realtime.session_models import SessionEventType
from ello.services.realtime.ws import JsonRpcCallError
from ello_agent.secrets import ResolvedSecret, SecretRef, SecretResolver

from .errors import SecretResolutionError
from .handoff import extract_origin
from .ledger import PageLedger
from .models import (
    BrowserActionKind,
    BrowserActionRequest,
    BrowserExecutionContext,
    BrowserTabView,
    HandoffDetection,
)

_READONLY_ACTIONS: frozenset[BrowserActionKind] = frozenset({"snapshot", "read", "screenshot"})
_INTERACTIVE_CURSOR_ACTIONS: frozenset[BrowserActionKind] = frozenset(
    {"click", "fill", "type", "hover", "select", "scroll"}
)


def action_to_permission_tool(action: BrowserActionKind) -> tuple[str, bool]:
    """将浏览器动作种类映射为权限工具名与是否写操作标记。"""
    if action in _READONLY_ACTIONS:
        return "browser_snapshot", False
    if action == "goto":
        return "browser_goto", True
    return "browser_act", True


class TabStatePort(Protocol):
    """BrowserService 提供给执行器的标签页读写、每页互斥锁与广播回调契约。"""

    def tab_lock(self, browser_tab_id: str) -> asyncio.Lock:
        """获取按 `browser_tab_id` 隔离的并发控制权互斥锁。"""
        ...

    async def get_tab(self, browser_tab_id: str) -> BrowserTabView:
        """查询标签页详情。"""
        ...

    async def update_tab(
        self,
        browser_tab_id: str,
        *,
        url: str | None = None,
        title: str | None = None,
        host_kind: BrowserHostKind | None = None,
        is_pinned: bool | None = None,
    ) -> BrowserTabView:
        """更新标签页元数据。"""
        ...

    def redact_url(self, url: str) -> str:
        """脱敏 URL。"""
        ...

    def broadcast_tab_updated(
        self,
        view: BrowserTabView,
        *,
        op: str = "updated",
        status: str | None = None,
    ) -> None:
        """广播全局标签页更新事件。"""
        ...


class BrowserExecutionGuards:
    """封装权限门禁、SecretRef 末点解引用、人工接管暂停与虚拟光标广播。"""

    def __init__(
        self,
        *,
        tabs: TabStatePort,
        permissions: PermissionEngine,
        inbox: InboxService,
        ledger: PageLedger,
        router: ExecutionHostRouter | None = None,
        hub: RealtimeHub | None = None,
        secret_resolver: SecretResolver | None = None,
    ) -> None:
        self._tabs = tabs
        self._permissions = permissions
        self._inbox = inbox
        self._ledger = ledger
        self._router = router
        self._hub = hub
        self._secret_resolver = secret_resolver

    def broadcast_cursor(
        self,
        tab: BrowserTabView,
        req: BrowserActionRequest,
        ctx: BrowserExecutionContext,
    ) -> None:
        """向单会话 SSE 广播虚拟光标动作指示。"""
        if self._hub is None or self._hub.is_closed:
            return
        session_id = ctx.session_id or tab.session_id
        if not session_id:
            return
        if req.action not in _INTERACTIVE_CURSOR_ACTIONS and req.cursor is None:
            return
        x = req.cursor.x if req.cursor is not None else 0.0
        y = req.cursor.y if req.cursor is not None else 0.0
        label = req.cursor.label if req.cursor is not None else (req.ref or req.selector or req.action)
        self._hub.publish_browser_agent_cursor(
            session_id,
            BrowserAgentCursorPayload(
                browser_tab_id=tab.browser_tab_id,
                x=x,
                y=y,
                action=req.action,
                label=label,
            ),
            harness=ctx.harness,
            run_id=ctx.run_id,
        )

    async def resolve_secret_at_execution_boundary(self, ref: SecretRef) -> ResolvedSecret:
        """严格在最终 `fill`/`type` 执行点解引用 `SecretRef`；不记日志、不落库。"""
        if self._secret_resolver is None:
            raise SecretResolutionError(
                f"No SecretResolver configured to resolve '{ref.secret_ref}'.",
                details={"secret_ref": ref.secret_ref},
            )
        try:
            return await self._secret_resolver.resolve(ref)
        except KeyError as exc:
            raise SecretResolutionError(
                f"Secret reference '{ref.secret_ref}' could not be resolved.",
                details={"secret_ref": ref.secret_ref},
            ) from exc

    async def check_readonly_l3(self, tab: BrowserTabView, *, delta: bool, ctx: BrowserExecutionContext) -> None:
        """校验只读快照请求的 L3 安全红线。"""
        await self._permissions.decide(
            ctx.permission_policy,
            ctx.session_permission_mode,
            "browser_snapshot",
            {"browser_tab_id": tab.browser_tab_id, "delta": delta},
            RiskMetadata(url_origin=tab.url, is_write_action=False),
            bot_perm=ctx.bot_permission_mode,
            raise_on_l3=True,
        )

    async def check_permission(
        self,
        *,
        tab: BrowserTabView,
        tool: str,
        is_write: bool,
        target_url: str,
        safe_args: dict[str, JsonValue],
        ctx: BrowserExecutionContext,
        action_summary: str,
        target_selector: str | None = None,
    ) -> tuple[bool, str | None, str | None]:
        """执行四级权限门禁与 L3 硬阻断；需审批时投递 `browser_write` Inbox。"""
        origin_url = target_url or tab.url
        decision = await self._permissions.decide(
            ctx.permission_policy,
            ctx.session_permission_mode,
            tool,
            safe_args,
            RiskMetadata(url_origin=origin_url, is_write_action=is_write),
            bot_perm=ctx.bot_permission_mode,
            raise_on_l3=True,
        )
        if decision.action == PermissionAction.ALLOW:
            return True, None, None
        if decision.action == PermissionAction.DENY:
            return False, None, decision.reason

        origin = extract_origin(origin_url)
        inbox_payload = BrowserWriteInboxPayload(
            browser_tab_id=tab.browser_tab_id,
            origin=origin,
            action_summary=action_summary,
            target_selector=target_selector,
            action_args=safe_args,
        )
        session_id = ctx.session_id or tab.session_id
        if ctx.wait_for_approval:
            resolution = await self._inbox.suspend_and_wait(
                kind="browser_write",
                bot_id=ctx.bot_id,
                session_id=session_id,
                run_id=ctx.run_id,
                title=f"Approve browser write on {origin}",
                summary=action_summary,
                payload=inbox_payload,
                harness=ctx.harness,
            )
            if resolution.outcome == "approved":
                return True, resolution.item.id, None
            return False, resolution.item.id, "Browser write approval was denied."

        item = await self._inbox.create_item(
            kind="browser_write",
            bot_id=ctx.bot_id,
            session_id=session_id,
            run_id=ctx.run_id,
            title=f"Approve browser write on {origin}",
            summary=action_summary,
            payload=inbox_payload,
            harness=ctx.harness,
        )
        return False, item.id, decision.reason

    async def pause_for_handoff(
        self,
        *,
        tab: BrowserTabView,
        detection: HandoffDetection,
        ctx: BrowserExecutionContext,
    ) -> InboxItemView:
        """触发 18 类人工接管：写入 `browser_handoff` Inbox、更新账本并确保发射 Session SSE。"""
        session_id = ctx.session_id or tab.session_id
        payload = BrowserHandoffInboxPayload(
            reason=detection.inbox_reason,
            browser_tab_id=tab.browser_tab_id,
            origin=detection.origin,
            instruction=f"[{detection.category.value}] {detection.instruction}",
        )
        item = await self._inbox.create_item(
            kind="browser_handoff",
            bot_id=ctx.bot_id,
            session_id=session_id,
            run_id=ctx.run_id,
            title=f"Human handoff required ({detection.category.value})",
            summary=detection.instruction,
            payload=payload,
            harness=ctx.harness,
        )
        await self._ledger.set_handoff_state(
            tab.browser_tab_id,
            active=True,
            inbox_item_id=item.id,
        )
        if (
            session_id
            and self._hub is not None
            and not self._hub.is_closed
            and getattr(self._inbox, "_hub", None) is not self._hub
        ):
            self._hub.publish_browser_handoff_required(
                session_id,
                BrowserHandoffRequiredPayload(
                    browser_tab_id=tab.browser_tab_id,
                    reason=detection.realtime_reason,
                    origin=detection.origin,
                    inbox_item_id=item.id,
                    message=detection.instruction,
                ),
                harness=ctx.harness,
                run_id=ctx.run_id,
            )
        refreshed = await self._tabs.get_tab(tab.browser_tab_id)
        self._tabs.broadcast_tab_updated(refreshed, op="updated", status="handoff_required")
        if session_id and self._hub is not None and not self._hub.is_closed:
            # 确保触发人工接管时在对应 Bot Space 自动展开/聚焦绑定同一 `btab_` 的右侧分屏
            wb_payload: dict[str, JsonValue] = {
                "command_id": f"cmd_{uuid4().hex[:12]}",
                "action": "open_tab",
                "bot_id": ctx.bot_id,
                "tab_kind": "browser",
                "browser_tab_id": refreshed.browser_tab_id,
                "url": refreshed.url,
                "title": refreshed.title or refreshed.url or "Browser",
                "pane": "secondary",
                "focus": True,
            }
            with contextlib.suppress(RuntimeError):
                self._hub.publish_session(
                    session_id,
                    SessionEventType.WORKBENCH_COMMAND,
                    harness=ctx.harness,
                    run_id=ctx.run_id,
                    payload=wb_payload,
                )
        await self._notify_desktop_handoff_required(tab=refreshed, detection=detection, inbox_item_id=item.id, ctx=ctx)
        log.info(
            "浏览器标签触发人工接管",
            event_name="browser_handoff_triggered",
            browser_tab_id=tab.browser_tab_id,
            category=detection.category.value,
            inbox_item_id=item.id,
        )
        return item

    async def _notify_desktop_handoff_required(
        self,
        *,
        tab: BrowserTabView,
        detection: HandoffDetection,
        inbox_item_id: str,
        ctx: BrowserExecutionContext,
    ) -> None:
        """向在线 Electron 桌面宿主最佳努力推送 `browser.handoff_required` RPC，使内置浏览器即时弹出接力条。"""
        if self._router is None:
            return
        route = self._router.resolve_browser_route(
            computer_target=ctx.computer_target,
            is_background_workflow=ctx.is_background_workflow,
            preferred_host_id=ctx.preferred_host_id,
        )
        if route.target != "desktop" or route.host_id is None:
            return
        with contextlib.suppress(DesktopHostUnavailableError, JsonRpcCallError, OSError):
            await self._router.bridge.call_host(
                route.host_id,
                "browser.handoff_required",
                {
                    "browser_tab_id": tab.browser_tab_id,
                    "reason": detection.realtime_reason,
                    "origin": detection.origin,
                    "inbox_item_id": inbox_item_id,
                    "message": detection.instruction,
                },
                timeout=3.0,
            )
