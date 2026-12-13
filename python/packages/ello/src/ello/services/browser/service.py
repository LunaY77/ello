# pyright: strict
"""统一浏览器控制面服务（BrowserService）：Profile/Tab 生命周期、PageLedger、接管恢复与执行门面。"""

from __future__ import annotations

import asyncio
import contextlib
import re
from collections.abc import Awaitable, Callable, Collection, Mapping
from pathlib import Path
from typing import cast
from uuid import uuid4
from weakref import WeakValueDictionary

from pydantic import JsonValue

from ello.core.database import Database
from ello.core.errors import ForbiddenError, ResourceNotFoundError
from ello.core.logging import log
from ello.models.browser import BrowserProfileRow, BrowserTabRow
from ello.models.enums import BrowserHostKind, BrowserProfileScope
from ello.services.host_bridge import DesktopHostUnavailableError, ExecutionHostRouter
from ello.services.inbox import BrowserHandoffResolution, InboxService
from ello.services.permissions import PermissionEngine
from ello.services.realtime.global_bus import BrowserTabUpdatedPayload, DeltaOp
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.redaction import SecretRedactor, redact_tool_output
from ello.services.realtime.session_models import SessionEventType
from ello.services.realtime.ws import JsonRpcCallError
from ello_agent.secrets import SecretResolver

from .action_executor import BrowserActionExecutor
from .batch_executor import BrowserBatchExecutor
from .devtools_mcp import DevToolsMcpConfig, build_chrome_devtools_mcp_config
from .driver import AgentBrowserDriver
from .guards import BrowserExecutionGuards
from .handoff import HandoffDetector
from .headless_pool import HeadlessBrowserPool, validate_profile_dir_id
from .ledger import PageLedger, PageLedgerEntry
from .models import (
    BrowserActionRequest,
    BrowserActionResult,
    BrowserBatchRequest,
    BrowserBatchResult,
    BrowserExecutionContext,
    BrowserProfileView,
    BrowserSnapshotResult,
    BrowserTabView,
    validate_browser_tab_id,
    validate_opened_by,
)
from .repository import BrowserProfileRepository, BrowserTabRepository
from .snapshot import SnapshotDeltaTracker, normalize_password_masks

_EXTRA_REDACTED_BRACKETS_RE = re.compile(r"\[REDACTED\]+")


def _profile_row_to_view(row: BrowserProfileRow) -> BrowserProfileView:
    return BrowserProfileView(
        id=row.id,
        name=row.name,
        scope_kind=cast(BrowserProfileScope, row.scope_kind),
        owner_id=row.owner_id,
        partition_key=row.partition_key,
        created_at=row.created_at,
    )


def _tab_row_to_view(row: BrowserTabRow, ledger_entry: PageLedgerEntry | None = None) -> BrowserTabView:
    return BrowserTabView(
        browser_tab_id=row.id,
        session_id=row.session_id,
        project_id=row.project_id,
        profile_id=row.profile_id,
        url=row.url,
        title=row.title,
        host_kind=cast(BrowserHostKind, row.host_kind),
        is_pinned=bool(row.is_pinned),
        opened_by=ledger_entry.opened_by if ledger_entry is not None else "user",
        handoff_active=ledger_entry.handoff_active if ledger_entry is not None else False,
        handoff_inbox_item_id=ledger_entry.handoff_inbox_item_id if ledger_entry is not None else None,
        control_owner=ledger_entry.control_owner if ledger_entry is not None else "agent",
        control_epoch=ledger_entry.control_epoch if ledger_entry is not None else 0,
        last_active_at=row.last_active_at,
        created_at=row.created_at,
    )


type HandoffResumedHook = Callable[[BrowserTabView, str, str | None], Awaitable[None]]


class BrowserService:
    """浏览器控制面统一编排服务门面。"""

    def __init__(
        self,
        *,
        db: Database,
        router: ExecutionHostRouter,
        driver: AgentBrowserDriver,
        headless_pool: HeadlessBrowserPool,
        permission_engine: PermissionEngine,
        inbox_service: InboxService,
        hub: RealtimeHub | None = None,
        secret_resolver: SecretResolver | None = None,
        redactor: SecretRedactor | None = None,
        ledger: PageLedger | None = None,
        snapshot_tracker: SnapshotDeltaTracker | None = None,
        handoff_detector: HandoffDetector | None = None,
        ledger_persist_path: Path | None = None,
        on_handoff_resumed: HandoffResumedHook | None = None,
    ) -> None:
        self._db = db
        self._profiles = BrowserProfileRepository(db)
        self._tabs = BrowserTabRepository(db)
        self._router = router
        self._driver = driver
        self._headless_pool = headless_pool
        self._permissions = permission_engine
        self._inbox = inbox_service
        self._hub = hub
        self._redactor = redactor or (hub.redactor if hub is not None else None)
        self._ledger = ledger if ledger is not None else PageLedger(persist_path=ledger_persist_path)
        self._snapshots = snapshot_tracker if snapshot_tracker is not None else SnapshotDeltaTracker()
        self._handoff_detector = handoff_detector if handoff_detector is not None else HandoffDetector()
        self._on_handoff_resumed = on_handoff_resumed
        self._tab_locks: WeakValueDictionary[str, asyncio.Lock] = WeakValueDictionary()
        self._guards = BrowserExecutionGuards(
            tabs=self,
            permissions=permission_engine,
            inbox=inbox_service,
            ledger=self._ledger,
            router=router,
            hub=hub,
            secret_resolver=secret_resolver,
        )
        self._action_executor = BrowserActionExecutor(
            tabs=self,
            guards=self._guards,
            router=router,
            driver=driver,
            headless_pool=headless_pool,
            snapshots=self._snapshots,
            handoff_detector=self._handoff_detector,
            redactor=self._redactor,
        )
        self._batch_executor = BrowserBatchExecutor(
            tabs=self,
            guards=self._guards,
            router=router,
            driver=driver,
            headless_pool=headless_pool,
            snapshots=self._snapshots,
            handoff_detector=self._handoff_detector,
            redactor=self._redactor,
        )

    @property
    def db(self) -> Database:
        """底层控制面数据库。"""
        return self._db

    @property
    def router(self) -> ExecutionHostRouter:
        """执行宿主路由器。"""
        return self._router

    @property
    def ledger(self) -> PageLedger:
        """标签页归属账本（`PageLedger`）。"""
        return self._ledger

    @property
    def snapshot_tracker(self) -> SnapshotDeltaTracker:
        """`--delta` 增量快照追踪器。"""
        return self._snapshots

    @property
    def handoff_detector(self) -> HandoffDetector:
        """18 类人工接管边界检测器。"""
        return self._handoff_detector

    @property
    def headless_pool(self) -> HeadlessBrowserPool:
        """无头浏览器池。"""
        return self._headless_pool

    def tab_lock(self, browser_tab_id: str) -> asyncio.Lock:
        """获取按 `browser_tab_id` 隔离的并发控制权互斥锁。"""
        lock = self._tab_locks.get(browser_tab_id)
        if lock is None:
            lock = asyncio.Lock()
            self._tab_locks[browser_tab_id] = lock
        return lock

    async def list_profiles(self, *, scope_kind: BrowserProfileScope | None = None) -> list[BrowserProfileView]:
        """列举浏览器 Profile 隔离分区。"""
        rows = await self._profiles.list(scope_kind=scope_kind)
        return [_profile_row_to_view(row) for row in rows]

    async def get_profile(self, profile_id: str) -> BrowserProfileView:
        """按主键查询单个浏览器 Profile，不存在时抛出 `ResourceNotFoundError`。"""
        row = await self._profiles.get(profile_id)
        if row is None:
            raise ResourceNotFoundError(entity="browser_profile", entity_id=profile_id)
        return _profile_row_to_view(row)

    async def create_profile(
        self,
        *,
        name: str,
        scope_kind: BrowserProfileScope = "global",
        owner_id: str | None = None,
        partition_key: str | None = None,
        profile_id: str | None = None,
    ) -> BrowserProfileView:
        """创建浏览器 Profile 并初始化无头隔离目录规范。"""
        if profile_id is not None:
            validate_profile_dir_id(profile_id)
        row = await self._profiles.create(
            name=name,
            scope_kind=scope_kind,
            owner_id=owner_id,
            partition_key=partition_key,
            profile_id=profile_id,
        )
        return _profile_row_to_view(row)

    async def delete_profile(self, profile_id: str) -> None:
        """删除浏览器 Profile 并释放对应的无头内存租约。"""
        await self._profiles.delete(profile_id)
        await self._headless_pool.release_profile(profile_id)

    async def _ensure_ledger_entry(self, row: BrowserTabRow, *, default_owner: str = "user") -> PageLedgerEntry:
        existing = self._ledger.get(row.id)
        if existing is not None:
            return existing
        return await self._ledger.record_open(
            browser_tab_id=row.id,
            profile_id=row.profile_id,
            opened_by=default_owner,
            url=row.url,
            title=row.title,
            host_kind=cast(BrowserHostKind, row.host_kind),
            session_id=row.session_id,
            project_id=row.project_id,
            is_pinned=bool(row.is_pinned),
            last_active_at=row.last_active_at,
            created_at=row.created_at,
        )

    async def list_tabs(
        self,
        *,
        session_id: str | None = None,
        project_id: str | None = None,
    ) -> list[BrowserTabView]:
        """按会话或项目列举浏览器标签页（融合 `PageLedger` 归属与接管状态）。"""
        if session_id is not None:
            rows = await self._tabs.list_by_session(session_id)
            views = [_tab_row_to_view(row, self._ledger.get(row.id)) for row in rows]
            if project_id is not None:
                views = [v for v in views if v.project_id == project_id]
            return views
        entries = self._ledger.list_entries(session_id=session_id, project_id=project_id)
        return [entry.to_tab_view() for entry in entries]

    async def get_tab(self, browser_tab_id: str) -> BrowserTabView:
        """按统一 `browser_tab_id`（`btab_...`）查询标签页详情。"""
        validate_browser_tab_id(browser_tab_id)
        row = await self._tabs.get(browser_tab_id)
        if row is None:
            raise ResourceNotFoundError(entity="browser_tab", entity_id=browser_tab_id)
        entry = await self._ensure_ledger_entry(row)
        return _tab_row_to_view(row, entry)

    async def create_tab(
        self,
        *,
        profile_id: str,
        session_id: str | None = None,
        project_id: str | None = None,
        url: str = "about:blank",
        title: str = "",
        is_pinned: bool = False,
        opened_by: str = "user",
        computer_target: str | None = None,
        is_background_workflow: bool = False,
        preferred_host_id: str | None = None,
        browser_tab_id: str | None = None,
    ) -> BrowserTabView:
        """创建浏览器标签页：按路由决定 `desktop|headless`、落库登记 `PageLedger` 并广播 `browser.tab_updated`。"""
        valid_owner = validate_opened_by(opened_by)
        if await self._profiles.get(profile_id) is None:
            raise ResourceNotFoundError(entity="browser_profile", entity_id=profile_id)

        route = self._router.resolve_browser_route(
            computer_target=computer_target,
            is_background_workflow=is_background_workflow,
            preferred_host_id=preferred_host_id,
        )
        safe_url = self.redact_url(url)
        row = await self._tabs.create(
            profile_id=profile_id,
            session_id=session_id,
            project_id=project_id,
            url=safe_url,
            title=title,
            host_kind=route.target,
            is_pinned=is_pinned,
            browser_tab_id=browser_tab_id,
        )
        entry = await self._ledger.record_open(
            browser_tab_id=row.id,
            profile_id=row.profile_id,
            opened_by=valid_owner,
            url=row.url,
            title=row.title,
            host_kind=route.target,
            session_id=row.session_id,
            project_id=row.project_id,
            is_pinned=is_pinned,
            last_active_at=row.last_active_at,
            created_at=row.created_at,
        )
        if route.target == "desktop" and route.host_id is not None:
            try:
                await self._router.bridge.call_host(
                    route.host_id,
                    "browser.tabs.create",
                    {
                        "browser_tab_id": row.id,
                        "profile_id": row.profile_id,
                        "url": url,
                    },
                    timeout=5.0,
                )
            except (JsonRpcCallError, DesktopHostUnavailableError) as exc:
                log.debug(
                    "Desktop host browser.tabs.create deferred",
                    event_name="browser_desktop_tab_create_deferred",
                    browser_tab_id=row.id,
                    host_id=route.host_id,
                    error=str(exc),
                )
        view = _tab_row_to_view(row, entry)
        self.broadcast_tab_updated(view, op="created")
        if route.target == "desktop" and valid_owner.startswith("bot:") and view.session_id:
            self._publish_open_browser_workbench_command(
                view,
                bot_id=valid_owner.removeprefix("bot:"),
            )
        return view

    def _publish_open_browser_workbench_command(
        self,
        view: BrowserTabView,
        *,
        bot_id: str,
    ) -> None:
        """向对应 Bot 会话流广播 `workbench.command(open_tab)`，将 `btab_` 直接绑定至右侧分屏 `BrowserTab` 真共驾。"""
        if self._hub is None or self._hub.is_closed or not view.session_id:
            return
        payload: dict[str, JsonValue] = {
            "command_id": f"cmd_{uuid4().hex[:12]}",
            "action": "open_tab",
            "bot_id": bot_id,
            "tab_kind": "browser",
            "browser_tab_id": view.browser_tab_id,
            "url": view.url,
            "title": view.title or view.url or "Browser",
            "pane": "secondary",
            "focus": True,
        }
        with contextlib.suppress(RuntimeError):
            self._hub.publish_session(
                view.session_id,
                SessionEventType.WORKBENCH_COMMAND,
                harness="native",
                payload=payload,
            )

    async def update_tab(
        self,
        browser_tab_id: str,
        *,
        url: str | None = None,
        title: str | None = None,
        host_kind: BrowserHostKind | None = None,
        is_pinned: bool | None = None,
    ) -> BrowserTabView:
        """更新标签页元数据并向全局 SSE 广播 `browser.tab_updated`。"""
        validate_browser_tab_id(browser_tab_id)
        safe_url = self.redact_url(url) if url is not None else None
        if safe_url is not None and title is not None and host_kind is not None and is_pinned is not None:
            row = await self._tabs.update(
                browser_tab_id,
                url=safe_url,
                title=title,
                host_kind=host_kind,
                is_pinned=is_pinned,
            )
        else:
            existing = await self._tabs.get(browser_tab_id)
            if existing is None:
                raise ResourceNotFoundError(entity="browser_tab", entity_id=browser_tab_id)
            row = await self._tabs.update(
                browser_tab_id,
                url=safe_url if safe_url is not None else existing.url,
                title=title if title is not None else existing.title,
                host_kind=host_kind if host_kind is not None else cast(BrowserHostKind, existing.host_kind),
                is_pinned=is_pinned if is_pinned is not None else bool(existing.is_pinned),
            )
        await self._ensure_ledger_entry(row)
        entry = await self._ledger.update_metadata(
            browser_tab_id,
            url=row.url,
            title=row.title,
            host_kind=cast(BrowserHostKind, row.host_kind),
            is_pinned=bool(row.is_pinned),
            last_active_at=row.last_active_at,
        )
        view = _tab_row_to_view(row, entry)
        self.broadcast_tab_updated(view, op="updated")
        return view

    async def close_tab(self, browser_tab_id: str, *, actor: str = "user", force: bool = False) -> None:
        """受 `PageLedger` 归属守卫保护的标签页关闭操作：禁止 Bot 误关用户或他 Bot 打开的标签页。"""
        validate_browser_tab_id(browser_tab_id)
        row = await self._tabs.get(browser_tab_id)
        if row is None:
            raise ResourceNotFoundError(entity="browser_tab", entity_id=browser_tab_id)
        await self._ensure_ledger_entry(row)
        entry = await self._ledger.record_close(browser_tab_id, actor=actor, force=force)
        self._snapshots.clear(browser_tab_id)
        await self._tabs.delete(browser_tab_id)
        self.broadcast_tab_updated(entry.to_tab_view(), op="deleted", status="closed")

    async def cleanup_bot_tabs(self, bot_id: str, *, keep_tab_ids: Collection[str] = ()) -> list[str]:
        """自动清理指定 Bot 自己打开且未固定的标签页，绝不误关用户或其他 Bot 标签页。"""
        owner = f"bot:{bot_id}" if not bot_id.startswith("bot:") else bot_id
        closable = self._ledger.closable_tabs_for_bot(owner, keep_tab_ids=keep_tab_ids)
        closed: list[str] = []
        for tab_id in closable:
            await self.close_tab(tab_id, actor=owner)
            closed.append(tab_id)
        return closed

    def redact_url(self, url: str) -> str:
        """全量清洗 URL 中的敏感凭据并归一化密码遮罩。"""
        sentinel = "__ELLO_ALREADY_REDACTED__"
        prepared = _EXTRA_REDACTED_BRACKETS_RE.sub(sentinel, url)
        redacted = redact_tool_output("browser_url", prepared, redactor=self._redactor)
        collapsed = _EXTRA_REDACTED_BRACKETS_RE.sub("[REDACTED]", redacted.replace(sentinel, "[REDACTED]"))
        return normalize_password_masks(collapsed)

    def broadcast_tab_updated(
        self,
        view: BrowserTabView,
        *,
        op: str = "updated",
        status: str | None = None,
    ) -> None:
        """向全局 SSE 广播 `browser.tab_updated` 增量事件。"""
        if self._hub is None or self._hub.is_closed:
            return
        delta_op: DeltaOp = "created" if op == "created" else ("deleted" if op == "deleted" else "updated")
        payload = BrowserTabUpdatedPayload(
            browser_tab_id=view.browser_tab_id,
            session_id=view.session_id,
            project_id=view.project_id,
            profile_id=view.profile_id,
            url=view.url,
            title=view.title,
            host_kind=view.host_kind,
            is_pinned=view.is_pinned,
            control_owner=view.control_owner,
            control_epoch=view.control_epoch,
            status=status,
        )
        self._hub.publish_browser_tab_updated(payload, op=delta_op)

    async def execute_action(
        self,
        browser_tab_id: str,
        req: BrowserActionRequest,
        *,
        ctx: BrowserExecutionContext | None = None,
    ) -> BrowserActionResult:
        """在指定标签页上执行单步动作。"""
        return await self._action_executor.execute_action(browser_tab_id, req, ctx=ctx)

    async def execute_batch(
        self,
        browser_tab_id: str,
        batch_req: BrowserBatchRequest,
        *,
        ctx: BrowserExecutionContext | None = None,
    ) -> BrowserBatchResult:
        """执行 `browser_batch` 单轮多步合批。"""
        return await self._batch_executor.execute_batch(browser_tab_id, batch_req, ctx=ctx)

    async def capture_snapshot(
        self,
        browser_tab_id: str,
        *,
        delta: bool = True,
        interactive_only: bool = True,
        compact: bool = True,
        selector: str | None = None,
        ctx: BrowserExecutionContext | None = None,
    ) -> BrowserSnapshotResult:
        """采集页面 DOM/无障碍树快照。"""
        return await self._action_executor.capture_snapshot(
            browser_tab_id,
            delta=delta,
            interactive_only=interactive_only,
            compact=compact,
            selector=selector,
            ctx=ctx,
        )

    async def takeover_handoff(
        self,
        browser_tab_id: str,
        *,
        reason: str | None = None,
        note: str | None = None,
    ) -> BrowserTabView:
        """人类主动原子抢占标签页控制权：持每页锁切 `control_owner='human'` 并递增 `control_epoch`。"""
        validate_browser_tab_id(browser_tab_id)
        async with self.tab_lock(browser_tab_id):
            await self.get_tab(browser_tab_id)
            await self._ledger.set_human_takeover(browser_tab_id)
            refreshed = await self.get_tab(browser_tab_id)
        self.broadcast_tab_updated(refreshed, op="updated", status="human_takeover")
        log.info(
            "人类已原子接管浏览器标签页控制权",
            event_name="browser_handoff_takeover",
            browser_tab_id=browser_tab_id,
            control_owner=refreshed.control_owner,
            control_epoch=refreshed.control_epoch,
            reason=reason,
            has_note=bool(note),
        )
        return refreshed

    async def resume_handoff(
        self,
        browser_tab_id: str,
        *,
        action: str = "completed",
        note: str | None = None,
        expected_args_hash: str | None = None,
        decided_via: str = "app",
    ) -> tuple[BrowserTabView, str | None]:
        """人工完成验证/接管后恢复标签页：持每页锁决议关联 Inbox 条目、交还 `agent` 控制权并唤醒对应 Bot 会话。"""
        inbox_resolved_now = False
        async with self.tab_lock(browser_tab_id):
            tab = await self.get_tab(browser_tab_id)
            resolved_inbox_id: str | None = None
            if tab.handoff_inbox_item_id is not None:
                existing_item = await self._inbox.get_item(tab.handoff_inbox_item_id)
                if existing_item is not None and existing_item.state == "pending":
                    normalized_action = "completed" if action == "completed" else "cancel"
                    res = await self._inbox.resolve(
                        tab.handoff_inbox_item_id,
                        BrowserHandoffResolution(action=normalized_action, note=note),
                        expected_args_hash=expected_args_hash,
                        decided_via=decided_via,
                    )
                    resolved_inbox_id = res.item.id
                    inbox_resolved_now = True
                else:
                    resolved_inbox_id = tab.handoff_inbox_item_id

            await self._ledger.set_handoff_state(tab.browser_tab_id, active=False, inbox_item_id=None)
            refreshed = await self.get_tab(tab.browser_tab_id)
        self.broadcast_tab_updated(refreshed, op="updated", status="resumed")
        if not inbox_resolved_now and action == "completed" and self._on_handoff_resumed is not None:
            await self._on_handoff_resumed(refreshed, action, note)
        return refreshed, resolved_inbox_id

    async def get_devtools_mcp_config(
        self,
        browser_tab_id: str,
        *,
        expected_session_id: str | None = None,
        preferred_host_id: str | None = None,
        server_name: str = "chrome-devtools",
    ) -> DevToolsMcpConfig:
        """基于当前在线桌面宿主 `CdpWsProxy` 单标签作用域调试地址，生成只读 `chrome-devtools-mcp` 配置。

        当传入 `expected_session_id` 时严格校验目标标签页归属当前会话，跨会话请求直接返回 403。
        """
        valid_tab_id = validate_browser_tab_id(browser_tab_id)
        tab_view = await self.get_tab(valid_tab_id)
        if expected_session_id is not None and tab_view.session_id != expected_session_id:
            raise ForbiddenError(
                f"Browser tab '{valid_tab_id}' does not belong to session '{expected_session_id}'.",
                details={
                    "reason_code": "BROWSER_TAB_SESSION_MISMATCH",
                    "browser_tab_id": valid_tab_id,
                    "expected_session_id": expected_session_id,
                },
            )
        route = self._router.resolve_browser_route(preferred_host_id=preferred_host_id)
        if route.target != "desktop" or route.host_id is None:
            raise DesktopHostUnavailableError(
                "chrome-devtools-mcp requires an online Electron desktop host with CdpWsProxy.",
                details={"browser_tab_id": valid_tab_id, "required_capability": "webview_browser"},
            )

        cdp_ws_url: str | None = None
        try:
            rpc_res = await self._router.bridge.call_host(
                route.host_id,
                "browser.tabs.cdp_endpoint",
                {"browser_tab_id": valid_tab_id},
                timeout=5.0,
            )
            if isinstance(rpc_res, Mapping):
                raw_url = rpc_res.get("cdp_ws_url")
                if isinstance(raw_url, str) and raw_url.strip():
                    cdp_ws_url = raw_url.strip()
        except JsonRpcCallError:
            # Lazily materialize the WebContentsView lease on the desktop host if it reconnected.
            try:
                await self._router.bridge.call_host(
                    route.host_id,
                    "browser.tabs.create",
                    {
                        "browser_tab_id": valid_tab_id,
                        "profile_id": tab_view.profile_id,
                        "url": tab_view.url,
                    },
                    timeout=5.0,
                )
                retry_res = await self._router.bridge.call_host(
                    route.host_id,
                    "browser.tabs.cdp_endpoint",
                    {"browser_tab_id": valid_tab_id},
                    timeout=5.0,
                )
                if isinstance(retry_res, Mapping):
                    raw_url = retry_res.get("cdp_ws_url")
                    if isinstance(raw_url, str) and raw_url.strip():
                        cdp_ws_url = raw_url.strip()
            except (JsonRpcCallError, DesktopHostUnavailableError):
                cdp_ws_url = None

        if not cdp_ws_url:
            raise DesktopHostUnavailableError(
                (
                    f"Desktop host '{route.host_id}' did not issue a single-tab scoped "
                    f"CdpWsProxy endpoint for '{valid_tab_id}'."
                ),
                details={"browser_tab_id": valid_tab_id, "host_id": route.host_id},
            )
        return build_chrome_devtools_mcp_config(
            valid_tab_id,
            cdp_ws_url,
            host_id=route.host_id,
            server_name=server_name,
        )


__all__ = ["BrowserService", "HandoffResumedHook"]
