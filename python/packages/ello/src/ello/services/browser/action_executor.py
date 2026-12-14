# pyright: strict
"""浏览器单步动作与增量快照执行器（含桌面 HostBridge/CDP 优先与无头池降级）。"""

from __future__ import annotations

from collections.abc import Mapping, Sequence

from pydantic import JsonValue

from ello.core.logging import log
from ello.models.enums import BrowserHostKind
from ello.services.host_bridge import DesktopHostUnavailableError, ExecutionHostRouter, ExecutionRouteDecision
from ello.services.realtime.redaction import SecretRedactor, redact_tool_output
from ello.services.realtime.ws import JsonRpcCallError
from ello_agent.secrets import ResolvedSecret

from .driver import AgentBrowserDriver, DriverOutput, driver_output_to_effects
from .errors import ExpectUrlMismatchError
from .guards import BrowserExecutionGuards, TabStatePort, action_to_permission_tool
from .handoff import HandoffDetector, extract_origin
from .headless_pool import HeadlessBrowserPool
from .models import (
    BrowserActionKind,
    BrowserActionRequest,
    BrowserActionResult,
    BrowserExecutionContext,
    BrowserSnapshotResult,
    BrowserTabView,
)
from .snapshot import SnapshotDeltaTracker, normalize_password_masks

_INPUT_SENSITIVE_ACTIONS: frozenset[BrowserActionKind] = frozenset(
    {"click", "fill", "type", "select", "press", "hover", "scroll", "eval"}
)


class BrowserActionExecutor:
    """编排单步浏览器动作、桌面/无头执行路由与增量快照采集。"""

    def __init__(
        self,
        *,
        tabs: TabStatePort,
        guards: BrowserExecutionGuards,
        router: ExecutionHostRouter,
        driver: AgentBrowserDriver,
        headless_pool: HeadlessBrowserPool,
        snapshots: SnapshotDeltaTracker,
        handoff_detector: HandoffDetector,
        redactor: SecretRedactor | None = None,
    ) -> None:
        self._tabs = tabs
        self._guards = guards
        self._router = router
        self._driver = driver
        self._headless_pool = headless_pool
        self._snapshots = snapshots
        self._handoff_detector = handoff_detector
        self._redactor = redactor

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

    async def _call_desktop_browser_action(
        self,
        host_id: str,
        tab: BrowserTabView,
        rpc_params: dict[str, JsonValue],
    ) -> JsonValue:
        """通过在线桌面 `HostBridge` 派发 `browser.action`，若宿主重连后尚未物化该标签则懒创建并重试一次。"""
        try:
            return await self._router.bridge.call_host(host_id, "browser.action", rpc_params)
        except JsonRpcCallError as exc:
            if "unknown browser_tab_id" not in str(exc).lower():
                raise
            await self._router.bridge.call_host(
                host_id,
                "browser.tabs.create",
                {
                    "browser_tab_id": tab.browser_tab_id,
                    "profile_id": tab.profile_id,
                    "url": tab.url,
                },
                timeout=5.0,
            )
            return await self._router.bridge.call_host(host_id, "browser.action", rpc_params)

    async def _run_desktop_action(
        self,
        host_id: str,
        cdp_ws_url: str | None,
        tab: BrowserTabView,
        req: BrowserActionRequest,
        resolved_secret: ResolvedSecret | None,
    ) -> DriverOutput:
        if cdp_ws_url:
            return await self._driver.execute_action(
                req,
                cdp_ws_url=cdp_ws_url,
                headless=False,
                resolved_secret=resolved_secret,
            )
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
        raw_rpc = await self._call_desktop_browser_action(host_id, tab, rpc_params)
        extra_secrets = (resolved_secret.reveal(),) if resolved_secret is not None else ()
        return self._rpc_payload_to_driver_output(raw_rpc, extra_secrets=extra_secrets)

    async def _check_desktop_typing_busy(
        self,
        host_id: str,
        browser_tab_id: str,
    ) -> tuple[bool, int, str | None]:
        """向在线桌面宿主探测 `AgentInputFocusGuard` 输入法组词与打字活跃状态，遇忙主动避让不抢焦点。"""
        try:
            raw = await self._router.bridge.call_host(
                host_id,
                "browser.tabs.input_state",
                {"browser_tab_id": browser_tab_id},
                timeout=2.0,
            )
        except (DesktopHostUnavailableError, JsonRpcCallError, OSError):
            return False, 0, None
        if not isinstance(raw, Mapping) or not bool(raw.get("busy", False)):
            return False, 0, None
        retry_raw = raw.get("retry_after_ms")
        retry_ms = int(retry_raw) if isinstance(retry_raw, (int, float)) and retry_raw > 0 else 1500
        reason_raw = raw.get("reason")
        reason = str(reason_raw) if isinstance(reason_raw, str) and reason_raw else "user_typing"
        return True, retry_ms, reason

    async def _run_driver_action(
        self,
        *,
        tab: BrowserTabView,
        req: BrowserActionRequest,
        ctx: BrowserExecutionContext,
        resolved_secret: ResolvedSecret | None,
    ) -> tuple[BrowserHostKind, DriverOutput]:
        route = self._router.resolve_browser_route(
            computer_target=ctx.computer_target,
            is_background_workflow=ctx.is_background_workflow,
            preferred_host_id=ctx.preferred_host_id,
        )
        if route.target == "desktop" and route.host_id is not None:
            if req.action in _INPUT_SENSITIVE_ACTIONS:
                busy, retry_ms, reason = await self._check_desktop_typing_busy(route.host_id, tab.browser_tab_id)
                if busy:
                    return (
                        "desktop",
                        DriverOutput(
                            ok=False,
                            error_code="USER_TYPING_BUSY",
                            error_message=(
                                f"USER_TYPING_BUSY: User is currently typing or composing IME input ({reason}). "
                                f"Back off {retry_ms}ms before retrying without stealing focus."
                            ),
                            signals={
                                "user_typing_busy": True,
                                "reason": reason or "user_typing",
                                "retry_after_ms": retry_ms,
                            },
                        ),
                    )
            try:
                return "desktop", await self._run_desktop_action(
                    route.host_id, route.cdp_ws_url, tab, req, resolved_secret
                )
            except DesktopHostUnavailableError as exc:
                log.warning(
                    "桌面宿主不可用，单步浏览器动作降级为无头模式执行",
                    event_name="browser_desktop_fallback_headless",
                    operation="action",
                    browser_tab_id=tab.browser_tab_id,
                    profile_id=tab.profile_id,
                    host_id=route.host_id,
                    action=req.action,
                    reason=str(exc),
                )
        output = await self._headless_pool.execute_action(
            tab.profile_id,
            req,
            resolved_secret=resolved_secret,
        )
        return "headless", output

    async def execute_action(
        self,
        browser_tab_id: str,
        req: BrowserActionRequest,
        *,
        ctx: BrowserExecutionContext | None = None,
    ) -> BrowserActionResult:
        """在指定标签页上执行单步动作：持每页锁校验 `control_owner`/`control_epoch`、权限/L3/TOCTOU 与审批后重检。"""
        context = ctx or BrowserExecutionContext()
        tool_name, is_write = action_to_permission_tool(req.action)

        async with self._tabs.tab_lock(browser_tab_id):
            tab = await self._tabs.get_tab(browser_tab_id)
            if tab.control_owner != "agent" or (tab.handoff_active and is_write):
                return self._handoff_blocked_result(tab, req.action)
            captured_epoch = tab.control_epoch
            if req.expect_url is not None and tab.url != req.expect_url:
                raise ExpectUrlMismatchError(
                    f"Expected tab URL '{req.expect_url}', but current URL is '{tab.url}'.",
                    details={
                        "browser_tab_id": tab.browser_tab_id,
                        "expected_url": req.expect_url,
                        "actual_url": tab.url,
                    },
                )

        target_url = req.url or tab.url
        allowed, approval_id, deny_reason = await self._guards.check_permission(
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

        async with self._tabs.tab_lock(browser_tab_id):
            live_tab = await self._tabs.get_tab(browser_tab_id)
            if live_tab.control_owner != "agent" or live_tab.handoff_active or live_tab.control_epoch != captured_epoch:
                return self._handoff_blocked_result(live_tab, req.action)
            return await self._execute_action_under_lock(live_tab, req, context)

    @staticmethod
    def _handoff_blocked_result(tab: BrowserTabView, action: BrowserActionKind) -> BrowserActionResult:
        """构造因人工接管或 `control_epoch` 变更被阻断的动作结果。"""
        return BrowserActionResult(
            browser_tab_id=tab.browser_tab_id,
            action=action,
            ok=False,
            host_kind=tab.host_kind,
            paused_for_handoff=True,
            handoff_inbox_item_id=tab.handoff_inbox_item_id,
            error_code="BROWSER_HANDOFF_ACTIVE",
            error_message="Tab is paused awaiting human handoff completion.",
        )

    async def _execute_action_under_lock(
        self,
        tab: BrowserTabView,
        req: BrowserActionRequest,
        context: BrowserExecutionContext,
    ) -> BrowserActionResult:
        """在确认控制权仍归属 `agent` 且 `control_epoch` 未变后持锁执行驱动动作并更新账本。"""
        self._guards.broadcast_cursor(tab, req, context)
        resolved_secret = (
            await self._guards.resolve_secret_at_execution_boundary(req.secret_ref)
            if req.secret_ref is not None
            else None
        )
        host_kind, driver_out = await self._run_driver_action(
            tab=tab,
            req=req,
            ctx=context,
            resolved_secret=resolved_secret,
        )
        if driver_out.error_code == "USER_TYPING_BUSY" or (
            driver_out.error_message is not None and "USER_TYPING_BUSY" in driver_out.error_message
        ):
            return BrowserActionResult(
                browser_tab_id=tab.browser_tab_id,
                action=req.action,
                ok=False,
                host_kind=host_kind,
                output="",
                error_code="USER_TYPING_BUSY",
                error_message=(
                    driver_out.error_message
                    or "USER_TYPING_BUSY: User is actively typing or composing IME input. Back off 1500ms and retry."
                ),
            )

        effects = driver_output_to_effects(driver_out)
        if driver_out.snapshot is not None:
            diff = self._snapshots.compute_delta(tab.browser_tab_id, driver_out.snapshot, delta=req.delta)
            effects = effects.model_copy(update={"delta_snapshot": diff.text})

        effective_url = driver_out.url or (
            self._tabs.redact_url(req.url) if req.action == "goto" and req.url else tab.url
        )
        effective_title = driver_out.title or tab.title
        await self._tabs.update_tab(
            tab.browser_tab_id,
            url=effective_url,
            title=effective_title,
            host_kind=host_kind,
        )

        detection = self._handoff_detector.detect(
            url=effective_url,
            title=effective_title,
            snapshot_text=driver_out.snapshot or "",
            output_text=driver_out.output,
            error_text=driver_out.error_message or "",
            signals=driver_out.signals,
        )
        if detection is not None:
            inbox_item = await self._guards.pause_for_handoff(tab=tab, detection=detection, ctx=context)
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
        """采集页面 DOM/无障碍树快照并应用增量 `--delta` 压缩、定长密码遮罩与脱敏。"""
        context = ctx or BrowserExecutionContext()
        tab = await self._tabs.get_tab(browser_tab_id)
        await self._guards.check_readonly_l3(tab, delta=delta, ctx=context)

        route = self._router.resolve_browser_route(
            computer_target=context.computer_target,
            is_background_workflow=context.is_background_workflow,
            preferred_host_id=context.preferred_host_id,
        )
        host_kind, out = await self._execute_snapshot_route(
            route,
            tab,
            delta=delta,
            interactive_only=interactive_only,
            compact=compact,
            selector=selector,
        )

        raw_snapshot = out.snapshot if out.snapshot is not None else out.output
        diff = self._snapshots.compute_delta(tab.browser_tab_id, raw_snapshot, delta=delta)
        effective_url = out.url or tab.url
        effective_title = out.title or tab.title
        await self._tabs.update_tab(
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

    async def _execute_snapshot_route(
        self,
        route: ExecutionRouteDecision,
        tab: BrowserTabView,
        *,
        delta: bool,
        interactive_only: bool,
        compact: bool,
        selector: str | None,
    ) -> tuple[BrowserHostKind, DriverOutput]:
        if route.target == "desktop" and route.host_id is not None:
            try:
                if route.cdp_ws_url:
                    return "desktop", await self._driver.execute_snapshot(
                        cdp_ws_url=route.cdp_ws_url,
                        headless=False,
                        delta=delta,
                        interactive_only=interactive_only,
                        compact=compact,
                        selector=selector,
                    )
                rpc_params: dict[str, JsonValue] = {
                    "browser_tab_id": tab.browser_tab_id,
                    "profile_id": tab.profile_id,
                    "action": "snapshot",
                    "delta": delta,
                    "interactive_only": interactive_only,
                    "compact": compact,
                    "selector": selector,
                }
                raw_rpc = await self._call_desktop_browser_action(route.host_id, tab, rpc_params)
                return "desktop", self._rpc_payload_to_driver_output(raw_rpc)
            except DesktopHostUnavailableError as exc:
                log.warning(
                    "桌面宿主不可用，浏览器快照采集降级为无头模式执行",
                    event_name="browser_desktop_fallback_headless",
                    operation="snapshot",
                    browser_tab_id=tab.browser_tab_id,
                    profile_id=tab.profile_id,
                    host_id=route.host_id,
                    reason=str(exc),
                )

        out = await self._headless_pool.execute_snapshot(
            tab.profile_id,
            delta=delta,
            interactive_only=interactive_only,
            compact=compact,
            selector=selector,
        )
        return "headless", out
