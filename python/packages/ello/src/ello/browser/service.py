# pyright: strict
"""统一浏览器控制面服务（BrowserService）：编排 HostBridge/无头降级、权限门禁、Inbox 接力、SecretRef 与脱敏。"""

from __future__ import annotations

import re
from collections.abc import Collection, Sequence
from pathlib import Path
from typing import cast

from loguru import logger
from pydantic import JsonValue

from ello.core.errors import DesktopHostUnavailableError, ResourceNotFoundError
from ello.db.v2_database import V2Database
from ello.db.v2_models import BrowserProfileRow, BrowserTabRow
from ello.db.v2_schema import BrowserHostKind, BrowserProfileScope
from ello.host_bridge import ExecutionHostRouter, ExecutionRouteDecision
from ello.realtime.global_bus import BrowserTabUpdatedPayload
from ello.realtime.hub import RealtimeHub
from ello.realtime.redaction import SecretRedactor, redact_tool_output
from ello.realtime.session_bus import BrowserAgentCursorPayload, BrowserHandoffRequiredPayload
from ello.repositories.v2.browser import BrowserProfileRepository, BrowserTabRepository
from ello.services.inbox_v2 import (
    BrowserHandoffInboxPayload,
    BrowserHandoffResolution,
    BrowserWriteInboxPayload,
    InboxItemView,
    InboxService,
)
from ello.services.permissions_v2 import PermissionAction, PermissionEngine, RiskMetadata
from ello_agent.secrets import ResolvedSecret, SecretRef, SecretResolver

from .driver import AgentBrowserDriver, DriverBatchStepOutput, DriverOutput, driver_output_to_effects
from .errors import ExpectUrlMismatchError, SecretResolutionError
from .handoff import HandoffDetector, extract_origin
from .headless_pool import HeadlessBrowserPool, validate_profile_dir_id
from .ledger import PageLedger, PageLedgerEntry
from .models import (
    BrowserActionEffects,
    BrowserActionKind,
    BrowserActionRequest,
    BrowserActionResult,
    BrowserBatchRequest,
    BrowserBatchResult,
    BrowserBatchStepResult,
    BrowserExecutionContext,
    BrowserProfileView,
    BrowserSnapshotResult,
    BrowserTabView,
    HandoffDetection,
    validate_browser_tab_id,
    validate_opened_by,
)
from .snapshot import SnapshotDeltaTracker, normalize_password_masks

_READONLY_ACTIONS: frozenset[BrowserActionKind] = frozenset({"snapshot", "read", "screenshot"})
_INTERACTIVE_CURSOR_ACTIONS: frozenset[BrowserActionKind] = frozenset(
    {"click", "fill", "type", "hover", "select", "scroll"}
)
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
        last_active_at=row.last_active_at,
        created_at=row.created_at,
    )


def _action_to_permission_tool(action: BrowserActionKind) -> tuple[str, bool]:
    if action in _READONLY_ACTIONS:
        return "browser_snapshot", False
    if action == "goto":
        return "browser_goto", True
    return "browser_act", True


class BrowserService:
    """Ello v2 浏览器控制面统一编排服务（直接复用 `vercel-labs/agent-browser` + 四项核心设计）。"""

    def __init__(
        self,
        *,
        db: V2Database,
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
        self._secret_resolver = secret_resolver
        self._redactor = redactor or (hub.redactor if hub is not None else None)
        self._ledger = ledger if ledger is not None else PageLedger(persist_path=ledger_persist_path)
        self._snapshots = snapshot_tracker if snapshot_tracker is not None else SnapshotDeltaTracker()
        self._handoff_detector = handoff_detector if handoff_detector is not None else HandoffDetector()

    @property
    def db(self) -> V2Database:
        """底层控制面 v2 数据库。"""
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

    # ==================== 1. Browser Profile CRUD ====================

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

    # ==================== 2. Browser Tab CRUD & PageLedger ====================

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
        safe_url = self._redact_url(url)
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
        view = _tab_row_to_view(row, entry)
        self._broadcast_tab_updated(view, op="created")
        return view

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
        safe_url = self._redact_url(url) if url is not None else None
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
        self._broadcast_tab_updated(view, op="updated")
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
        self._broadcast_tab_updated(entry.to_tab_view(), op="deleted", status="closed")

    async def cleanup_bot_tabs(self, bot_id: str, *, keep_tab_ids: Collection[str] = ()) -> list[str]:
        """自动清理指定 Bot 自己打开且未固定的标签页，绝不误关用户或其他 Bot 标签页。"""
        owner = f"bot:{bot_id}" if not bot_id.startswith("bot:") else bot_id
        closable = self._ledger.closable_tabs_for_bot(owner, keep_tab_ids=keep_tab_ids)
        closed: list[str] = []
        for tab_id in closable:
            await self.close_tab(tab_id, actor=owner)
            closed.append(tab_id)
        return closed

    # ==================== 3. Permission, SecretRef & Handoff Helpers ====================

    def _redact_url(self, url: str) -> str:
        # 始终全量运行 redact_tool_output（绝不因已含 `[REDACTED]` 跳过相邻凭据），仅折叠 Wave 0 正则产生的多余右括号
        sentinel = "__ELLO_ALREADY_REDACTED__"
        prepared = _EXTRA_REDACTED_BRACKETS_RE.sub(sentinel, url)
        redacted = redact_tool_output("browser_url", prepared, redactor=self._redactor)
        collapsed = _EXTRA_REDACTED_BRACKETS_RE.sub("[REDACTED]", redacted.replace(sentinel, "[REDACTED]"))
        return normalize_password_masks(collapsed)

    def _broadcast_tab_updated(
        self,
        view: BrowserTabView,
        *,
        op: str = "updated",
        status: str | None = None,
    ) -> None:
        if self._hub is None or self._hub.is_closed:
            return
        delta_op = "created" if op == "created" else ("deleted" if op == "deleted" else "updated")
        payload = BrowserTabUpdatedPayload(
            browser_tab_id=view.browser_tab_id,
            session_id=view.session_id,
            project_id=view.project_id,
            profile_id=view.profile_id,
            url=view.url,
            title=view.title,
            host_kind=view.host_kind,
            is_pinned=view.is_pinned,
            status=status,
        )
        self._hub.publish_browser_tab_updated(payload, op=delta_op)

    def _broadcast_cursor(
        self,
        tab: BrowserTabView,
        req: BrowserActionRequest,
        ctx: BrowserExecutionContext,
    ) -> None:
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

    async def _resolve_secret_at_execution_boundary(self, ref: SecretRef) -> ResolvedSecret:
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

    async def _check_permission(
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
        """执行 A1 四级权限门禁与 L3 硬阻断；需审批时投递 `browser_write` Inbox（严格使用 `browser_tab_id`）。"""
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

        # PermissionAction.ASK -> 投递统一 InboxService(kind="browser_write")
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

    async def _pause_for_handoff(
        self,
        *,
        tab: BrowserTabView,
        detection: HandoffDetection,
        ctx: BrowserExecutionContext,
    ) -> InboxItemView:
        """触发 18 类人工接管：写入 `InboxService(kind='browser_handoff')`、更新账本并确保发射 Session SSE。"""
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
        # 若 InboxService 未挂载同一个 Hub，则补发一次 browser.handoff_required，避免遗漏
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
        refreshed = await self.get_tab(tab.browser_tab_id)
        self._broadcast_tab_updated(refreshed, op="updated", status="handoff_required")
        logger.info(
            "浏览器标签 {} 触发人工接管 category={} inbox_id={}",
            tab.browser_tab_id,
            detection.category.value,
            item.id,
        )
        return item

    # ==================== 4. Single Action, Batch & Delta Snapshot ====================

    async def _run_driver_action(
        self,
        *,
        tab: BrowserTabView,
        req: BrowserActionRequest,
        ctx: BrowserExecutionContext,
        resolved_secret: ResolvedSecret | None,
    ) -> tuple[BrowserHostKind, DriverOutput]:
        route: ExecutionRouteDecision = self._router.resolve_browser_route(
            computer_target=ctx.computer_target,
            is_background_workflow=ctx.is_background_workflow,
            preferred_host_id=ctx.preferred_host_id,
        )
        if route.target == "desktop" and route.host_id is not None:
            if route.cdp_ws_url:
                try:
                    output = await self._driver.execute_action(
                        req,
                        cdp_ws_url=route.cdp_ws_url,
                        headless=False,
                        resolved_secret=resolved_secret,
                    )
                except DesktopHostUnavailableError:
                    output = await self._headless_pool.execute_action(
                        tab.profile_id,
                        req,
                        resolved_secret=resolved_secret,
                    )
                    return "headless", output
                return "desktop", output

            # 桌面宿主未直出 CDP URL 时走 HostBridge JSON-RPC，断连时无缝降级至 HeadlessBrowserPool
            rpc_params: dict[str, JsonValue] = {
                "browser_tab_id": tab.browser_tab_id,
                "profile_id": tab.profile_id,
                "action": req.action,
                "selector": req.selector,
                "ref": req.ref,
                "url": req.url,
                "key": req.key,
                "expect_url": req.expect_url,
                "value": resolved_secret.reveal() if resolved_secret is not None else req.value,
            }
            try:
                raw_rpc = await self._router.bridge.call_host(route.host_id, "browser.action", rpc_params)
            except DesktopHostUnavailableError:
                output = await self._headless_pool.execute_action(
                    tab.profile_id,
                    req,
                    resolved_secret=resolved_secret,
                )
                return "headless", output
            extra_secrets = (resolved_secret.reveal(),) if resolved_secret is not None else ()
            return "desktop", self._rpc_payload_to_driver_output(raw_rpc, extra_secrets=extra_secrets)

        output = await self._headless_pool.execute_action(
            tab.profile_id,
            req,
            resolved_secret=resolved_secret,
        )
        return "headless", output

    def _rpc_payload_to_driver_output(
        self,
        raw_rpc: JsonValue,
        *,
        extra_secrets: Sequence[str] = (),
    ) -> DriverOutput:
        meta: dict[str, object] | None = {"extra_secrets": list(extra_secrets)} if extra_secrets else None
        redacted = redact_tool_output("browser_act", raw_rpc, meta, redactor=self._redactor)
        if not isinstance(redacted, dict):
            return DriverOutput(ok=True, output=normalize_password_masks(str(redacted)))
        raw_snap = redacted.get("snapshot") or redacted.get("delta")
        raw_err = redacted.get("error") or redacted.get("error_message")
        raw_signals = redacted.get("signals")
        signals: dict[str, JsonValue] = dict(raw_signals) if isinstance(raw_signals, dict) else {}
        return DriverOutput(
            ok=bool(redacted.get("ok", True)),
            output=normalize_password_masks(str(redacted.get("output") or "")),
            url=normalize_password_masks(str(redacted.get("url") or "")),
            title=normalize_password_masks(str(redacted.get("title") or "")),
            navigated=bool(redacted.get("navigated", False)),
            snapshot=normalize_password_masks(str(raw_snap)) if raw_snap is not None else None,
            signals=signals,
            error_code=str(redacted["error_code"]) if redacted.get("error_code") else None,
            error_message=normalize_password_masks(str(raw_err)) if raw_err else None,
        )

    async def execute_action(
        self,
        browser_tab_id: str,
        req: BrowserActionRequest,
        *,
        ctx: BrowserExecutionContext | None = None,
    ) -> BrowserActionResult:
        """在指定标签页上执行单步动作：校验权限/L3/TOCTOU/Handoff/SecretRef，更新账本并脱敏返回。"""
        context = ctx or BrowserExecutionContext()
        tab = await self.get_tab(browser_tab_id)

        # 若标签页正处于人工接管挂起态，拒绝后续写动作直至人工 resume
        tool_name, is_write = _action_to_permission_tool(req.action)
        if tab.handoff_active and is_write:
            return BrowserActionResult(
                browser_tab_id=tab.browser_tab_id,
                action=req.action,
                ok=False,
                host_kind=tab.host_kind,
                paused_for_handoff=True,
                handoff_inbox_item_id=tab.handoff_inbox_item_id,
                error_code="BROWSER_HANDOFF_ACTIVE",
                error_message="Tab is paused awaiting human handoff completion.",
            )

        if req.expect_url is not None and tab.url != req.expect_url:
            raise ExpectUrlMismatchError(
                f"Expected tab URL '{req.expect_url}', but current URL is '{tab.url}'.",
                details={"browser_tab_id": tab.browser_tab_id, "expected_url": req.expect_url, "actual_url": tab.url},
            )

        target_url = req.url or tab.url
        allowed, approval_id, deny_reason = await self._check_permission(
            tab=tab,
            tool=tool_name,
            is_write=is_write,
            target_url=target_url,
            safe_args=req.safe_audit_dict(),
            ctx=context,
            action_summary=f"{req.action} on {extract_origin(target_url)}",
            target_selector=req.ref or req.selector,
        )
        if not allowed:
            return BrowserActionResult(
                browser_tab_id=tab.browser_tab_id,
                action=req.action,
                ok=False,
                host_kind=tab.host_kind,
                approval_required=approval_id is not None and not context.wait_for_approval,
                approval_inbox_item_id=approval_id,
                error_code="APPROVAL_REQUIRED" if approval_id is not None else "PERMISSION_DENIED",
                error_message=deny_reason or "Browser action requires approval or was denied.",
            )

        self._broadcast_cursor(tab, req, context)

        # 仅在最终执行点解引用 SecretRef（绝不记录或落库明文）
        resolved_secret: ResolvedSecret | None = None
        if req.secret_ref is not None:
            resolved_secret = await self._resolve_secret_at_execution_boundary(req.secret_ref)

        host_kind, driver_out = await self._run_driver_action(
            tab=tab,
            req=req,
            ctx=context,
            resolved_secret=resolved_secret,
        )

        # 若驱动返回快照则应用 --delta 压缩
        effects = driver_output_to_effects(driver_out)
        if driver_out.snapshot is not None:
            diff = self._snapshots.compute_delta(tab.browser_tab_id, driver_out.snapshot, delta=req.delta)
            effects = effects.model_copy(update={"delta_snapshot": diff.text})

        effective_url = driver_out.url or (self._redact_url(req.url) if req.action == "goto" and req.url else tab.url)
        effective_title = driver_out.title or tab.title
        await self.update_tab(
            tab.browser_tab_id,
            url=effective_url,
            title=effective_title,
            host_kind=host_kind,
        )

        # 18 类人工接管检测
        detection = self._handoff_detector.detect(
            url=effective_url,
            title=effective_title,
            snapshot_text=driver_out.snapshot or "",
            output_text=driver_out.output,
            error_text=driver_out.error_message or "",
            signals=driver_out.signals,
        )
        if detection is not None:
            inbox_item = await self._pause_for_handoff(tab=tab, detection=detection, ctx=context)
            effects = effects.model_copy(update={"handoff_detected": detection})
            return BrowserActionResult(
                browser_tab_id=tab.browser_tab_id,
                action=req.action,
                ok=False,
                host_kind=host_kind,
                output=driver_out.output,
                effects=effects,
                paused_for_handoff=True,
                handoff_inbox_item_id=inbox_item.id,
                error_code="BROWSER_HANDOFF_REQUIRED",
                error_message=detection.instruction,
            )

        return BrowserActionResult(
            browser_tab_id=tab.browser_tab_id,
            action=req.action,
            ok=driver_out.ok,
            host_kind=host_kind,
            output=driver_out.output,
            effects=effects,
            error_code=driver_out.error_code,
            error_message=driver_out.error_message,
        )

    async def _preflight_batch_permissions(
        self,
        tab: BrowserTabView,
        batch_req: BrowserBatchRequest,
        context: BrowserExecutionContext,
    ) -> BrowserBatchResult | None:
        running_url = tab.url
        for idx, step in enumerate(batch_req.steps):
            step_url = step.url or running_url
            tool_name, is_write = _action_to_permission_tool(step.action)
            batch_tool = "browser_batch" if is_write else tool_name
            allowed, approval_id, deny_reason = await self._check_permission(
                tab=tab,
                tool=batch_tool,
                is_write=is_write,
                target_url=step_url,
                safe_args={"step_index": idx, **step.safe_audit_dict()},
                ctx=context,
                action_summary=f"batch[{idx}] {step.action} on {extract_origin(step_url)}",
                target_selector=step.ref or step.selector,
            )
            if not allowed:
                return BrowserBatchResult(
                    browser_tab_id=tab.browser_tab_id,
                    host_kind=tab.host_kind,
                    ok=False,
                    bail=batch_req.bail,
                    completed_steps=0,
                    total_steps=len(batch_req.steps),
                    stopped_at_index=idx,
                    approval_required=approval_id is not None and not context.wait_for_approval,
                    approval_inbox_item_id=approval_id,
                    results=(
                        BrowserBatchStepResult(
                            index=idx,
                            action=step.action,
                            ok=False,
                            error_code="APPROVAL_REQUIRED" if approval_id is not None else "PERMISSION_DENIED",
                            error_message=deny_reason or "Batch step requires approval or was denied.",
                        ),
                    ),
                )
            if step.action == "goto" and step.url:
                running_url = step.url
        return None

    async def _dispatch_batch_driver(
        self,
        tab: BrowserTabView,
        batch_req: BrowserBatchRequest,
        context: BrowserExecutionContext,
        resolved_secrets: dict[int, ResolvedSecret],
    ) -> tuple[BrowserHostKind, list[DriverBatchStepOutput]]:
        route = self._router.resolve_browser_route(
            computer_target=context.computer_target,
            is_background_workflow=context.is_background_workflow,
            preferred_host_id=context.preferred_host_id,
        )
        if route.target == "desktop" and route.cdp_ws_url:
            try:
                raw_steps = await self._driver.execute_batch(
                    batch_req.steps,
                    bail=batch_req.bail,
                    expect_url=batch_req.expect_url,
                    cdp_ws_url=route.cdp_ws_url,
                    headless=False,
                    resolved_secrets=resolved_secrets,
                )
            except DesktopHostUnavailableError:
                pass
            else:
                return "desktop", raw_steps

        raw_steps = await self._headless_pool.execute_batch(
            tab.profile_id,
            batch_req.steps,
            bail=batch_req.bail,
            expect_url=batch_req.expect_url,
            resolved_secrets=resolved_secrets,
        )
        return "headless", raw_steps

    async def _aggregate_batch_results(
        self,
        *,
        tab: BrowserTabView,
        batch_req: BrowserBatchRequest,
        context: BrowserExecutionContext,
        host_kind: BrowserHostKind,
        raw_steps: list[DriverBatchStepOutput],
    ) -> BrowserBatchResult:
        step_results: list[BrowserBatchStepResult] = []
        stopped_at: int | None = None
        paused_handoff = False
        handoff_inbox_id: str | None = None
        latest_url = tab.url
        latest_title = tab.title
        any_navigated = False
        all_console_errors: list[str] = []
        all_dialogs: list[str] = []
        all_downloads: list[str] = []
        blocked_print = False
        last_delta_snapshot: str | None = None
        final_detection: HandoffDetection | None = None

        for raw in raw_steps:
            step_idx = raw.index if 0 <= raw.index < len(batch_req.steps) else len(step_results)
            step_action = batch_req.steps[step_idx].action if step_idx < len(batch_req.steps) else "snapshot"
            step_delta: str | None = None
            if raw.snapshot is not None:
                use_delta = batch_req.steps[step_idx].delta if step_idx < len(batch_req.steps) else True
                diff = self._snapshots.compute_delta(tab.browser_tab_id, raw.snapshot, delta=use_delta)
                step_delta = diff.text
                last_delta_snapshot = diff.text

            latest_url = raw.url or latest_url
            latest_title = raw.title or latest_title
            any_navigated = any_navigated or raw.navigated
            all_console_errors.extend(raw.console_errors)
            all_dialogs.extend(raw.dialogs)
            all_downloads.extend(raw.downloads)
            blocked_print = blocked_print or raw.blocked_print

            detection = self._handoff_detector.detect(
                url=latest_url,
                title=latest_title,
                snapshot_text=raw.snapshot or "",
                output_text=raw.output,
                error_text=raw.error_message or "",
                signals=raw.signals,
            )
            step_effects = BrowserActionEffects(
                url=latest_url,
                title=latest_title,
                navigated=raw.navigated,
                console_errors=raw.console_errors,
                dialogs=raw.dialogs,
                downloads=raw.downloads,
                blocked_print=raw.blocked_print,
                delta_snapshot=step_delta,
                handoff_detected=detection,
            )

            if detection is not None:
                inbox_item = await self._pause_for_handoff(tab=tab, detection=detection, ctx=context)
                paused_handoff = True
                handoff_inbox_id = inbox_item.id
                final_detection = detection
                stopped_at = step_idx
                step_results.append(
                    BrowserBatchStepResult(
                        index=step_idx,
                        action=step_action,
                        ok=False,
                        output=raw.output,
                        effects=step_effects,
                        error_code="BROWSER_HANDOFF_REQUIRED",
                        error_message=detection.instruction,
                    )
                )
                break

            step_results.append(
                BrowserBatchStepResult(
                    index=step_idx,
                    action=step_action,
                    ok=raw.ok,
                    output=raw.output,
                    effects=step_effects,
                    error_code=raw.error_code,
                    error_message=raw.error_message,
                )
            )
            if not raw.ok and stopped_at is None:
                stopped_at = step_idx
                if batch_req.bail:
                    break

        await self.update_tab(tab.browser_tab_id, url=latest_url, title=latest_title, host_kind=host_kind)
        overall_ok = (not paused_handoff) and all(item.ok for item in step_results) and bool(step_results)
        final_effects = BrowserActionEffects(
            url=latest_url,
            title=latest_title,
            navigated=any_navigated,
            console_errors=tuple(all_console_errors),
            dialogs=tuple(all_dialogs),
            downloads=tuple(all_downloads),
            blocked_print=blocked_print,
            delta_snapshot=last_delta_snapshot,
            handoff_detected=final_detection,
        )
        return BrowserBatchResult(
            browser_tab_id=tab.browser_tab_id,
            host_kind=host_kind,
            ok=overall_ok,
            bail=batch_req.bail,
            completed_steps=sum(1 for item in step_results if item.ok),
            total_steps=len(batch_req.steps),
            stopped_at_index=stopped_at,
            paused_for_handoff=paused_handoff,
            handoff_inbox_item_id=handoff_inbox_id,
            results=tuple(step_results),
            final_effects=final_effects,
        )

    async def execute_batch(
        self,
        browser_tab_id: str,
        batch_req: BrowserBatchRequest,
        *,
        ctx: BrowserExecutionContext | None = None,
    ) -> BrowserBatchResult:
        """执行 `browser_batch` 单轮多步合批：统一权限/L3 校验、SecretRef 末点解引用、bail 快速失败与副作用聚合。"""
        context = ctx or BrowserExecutionContext()
        tab = await self.get_tab(browser_tab_id)

        if tab.handoff_active:
            return BrowserBatchResult(
                browser_tab_id=tab.browser_tab_id,
                host_kind=tab.host_kind,
                ok=False,
                bail=batch_req.bail,
                completed_steps=0,
                total_steps=len(batch_req.steps),
                stopped_at_index=0,
                paused_for_handoff=True,
                handoff_inbox_item_id=tab.handoff_inbox_item_id,
                results=(),
            )

        if batch_req.expect_url is not None and tab.url != batch_req.expect_url:
            raise ExpectUrlMismatchError(
                f"Expected tab URL '{batch_req.expect_url}', but current URL is '{tab.url}'.",
                details={
                    "browser_tab_id": tab.browser_tab_id,
                    "expected_url": batch_req.expect_url,
                    "actual_url": tab.url,
                },
            )

        blocked = await self._preflight_batch_permissions(tab, batch_req, context)
        if blocked is not None:
            return blocked

        resolved_secrets: dict[int, ResolvedSecret] = {}
        for idx, step in enumerate(batch_req.steps):
            if step.secret_ref is not None:
                resolved_secrets[idx] = await self._resolve_secret_at_execution_boundary(step.secret_ref)

        host_kind, raw_steps = await self._dispatch_batch_driver(tab, batch_req, context, resolved_secrets)
        return await self._aggregate_batch_results(
            tab=tab,
            batch_req=batch_req,
            context=context,
            host_kind=host_kind,
            raw_steps=raw_steps,
        )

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
        """采集页面 DOM/无障碍树快照并应用增量 `--delta` 压缩、定长密码遮罩与 `redact_tool_output()`。"""
        context = ctx or BrowserExecutionContext()
        tab = await self.get_tab(browser_tab_id)

        # L0 只读操作在全四档模式下放行，但 L3 密码库/凭证页仍会被硬阻断
        await self._permissions.decide(
            context.permission_policy,
            context.session_permission_mode,
            "browser_snapshot",
            {"browser_tab_id": tab.browser_tab_id, "delta": delta},
            RiskMetadata(url_origin=tab.url, is_write_action=False),
            bot_perm=context.bot_permission_mode,
            raise_on_l3=True,
        )

        route = self._router.resolve_browser_route(
            computer_target=context.computer_target,
            is_background_workflow=context.is_background_workflow,
            preferred_host_id=context.preferred_host_id,
        )
        host_kind: BrowserHostKind = route.target
        if route.target == "desktop" and route.cdp_ws_url:
            try:
                out = await self._driver.execute_snapshot(
                    cdp_ws_url=route.cdp_ws_url,
                    headless=False,
                    delta=delta,
                    interactive_only=interactive_only,
                    compact=compact,
                    selector=selector,
                )
            except DesktopHostUnavailableError:
                host_kind = "headless"
                out = await self._headless_pool.execute_snapshot(
                    tab.profile_id,
                    delta=delta,
                    interactive_only=interactive_only,
                    compact=compact,
                    selector=selector,
                )
        else:
            host_kind = "headless"
            out = await self._headless_pool.execute_snapshot(
                tab.profile_id,
                delta=delta,
                interactive_only=interactive_only,
                compact=compact,
                selector=selector,
            )

        raw_snapshot = out.snapshot if out.snapshot is not None else out.output
        diff = self._snapshots.compute_delta(tab.browser_tab_id, raw_snapshot, delta=delta)
        effective_url = out.url or tab.url
        effective_title = out.title or tab.title
        await self.update_tab(
            tab.browser_tab_id,
            url=effective_url,
            title=effective_title,
            host_kind=host_kind,
        )
        return BrowserSnapshotResult(
            browser_tab_id=tab.browser_tab_id,
            host_kind=host_kind,
            url=effective_url,
            title=effective_title,
            snapshot=diff.text,
            is_delta=diff.is_delta,
            changed_lines=diff.changed_lines,
            full_char_count=diff.full_char_count,
            output_char_count=diff.output_char_count,
            savings_ratio=diff.savings_ratio,
            preserved_refs=diff.preserved_refs,
        )

    async def resume_handoff(
        self,
        browser_tab_id: str,
        *,
        action: str = "completed",
        note: str | None = None,
        expected_args_hash: str | None = None,
        decided_via: str = "app",
    ) -> tuple[BrowserTabView, str | None]:
        """人工完成验证/接管后恢复标签页：决议关联 `browser_handoff` Inbox 条目并解除账本挂起态。"""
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
            else:
                resolved_inbox_id = tab.handoff_inbox_item_id

        await self._ledger.set_handoff_state(tab.browser_tab_id, active=False, inbox_item_id=None)
        refreshed = await self.get_tab(tab.browser_tab_id)
        self._broadcast_tab_updated(refreshed, op="updated", status="resumed")
        return refreshed, resolved_inbox_id


__all__ = ["BrowserService"]
