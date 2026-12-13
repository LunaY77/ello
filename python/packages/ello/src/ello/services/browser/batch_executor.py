# pyright: strict
"""浏览器合批执行器（`browser_batch`）：预检权限、派发驱动与逐项副作用聚合。"""

from __future__ import annotations

import asyncio
from collections.abc import Sequence
from dataclasses import dataclass, field

from pydantic import JsonValue

from ello.core.logging import log
from ello.models.enums import BrowserHostKind
from ello.services.host_bridge import DesktopHostUnavailableError, ExecutionHostRouter
from ello.services.realtime.redaction import SecretRedactor, redact_tool_output
from ello.services.realtime.ws import JsonRpcCallError
from ello_agent.secrets import ResolvedSecret

from .driver import AgentBrowserDriver, DriverBatchStepOutput
from .errors import ExpectUrlMismatchError
from .guards import BrowserExecutionGuards, TabStatePort, action_to_permission_tool
from .handoff import HandoffDetector, extract_origin
from .headless_pool import HeadlessBrowserPool
from .models import (
    BrowserActionEffects,
    BrowserBatchRequest,
    BrowserBatchResult,
    BrowserBatchStepResult,
    BrowserExecutionContext,
    BrowserTabView,
    HandoffDetection,
)
from .snapshot import SnapshotDeltaTracker, normalize_password_masks


def _empty_step_results() -> list[BrowserBatchStepResult]:
    return []


def _empty_str_list() -> list[str]:
    return []


@dataclass(slots=True)
class _BatchAccumulator:
    """合批执行过程中的可变聚合状态。"""

    latest_url: str
    latest_title: str
    step_results: list[BrowserBatchStepResult] = field(default_factory=_empty_step_results)
    stopped_at: int | None = None
    paused_handoff: bool = False
    handoff_inbox_id: str | None = None
    any_navigated: bool = False
    console_errors: list[str] = field(default_factory=_empty_str_list)
    dialogs: list[str] = field(default_factory=_empty_str_list)
    downloads: list[str] = field(default_factory=_empty_str_list)
    blocked_print: bool = False
    last_delta_snapshot: str | None = None
    final_detection: HandoffDetection | None = None


class BrowserBatchExecutor:
    """执行 `browser_batch` 单轮多步合批：权限预检、SecretRef 解引用、驱动派发与结果聚合。"""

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

    async def _preflight_permissions(
        self,
        tab: BrowserTabView,
        batch_req: BrowserBatchRequest,
        context: BrowserExecutionContext,
    ) -> BrowserBatchResult | None:
        running_url = tab.url
        for idx, step in enumerate(batch_req.steps):
            step_url = step.url or running_url
            tool_name, is_write = action_to_permission_tool(step.action)
            batch_tool = "browser_batch" if is_write else tool_name
            allowed, approval_id, deny_reason = await self._guards.check_permission(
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

    def _rpc_payload_to_batch_step(
        self,
        index: int,
        raw_rpc: JsonValue,
        *,
        extra_secrets: Sequence[str] = (),
    ) -> DriverBatchStepOutput:
        meta: dict[str, object] | None = {"extra_secrets": list(extra_secrets)} if extra_secrets else None
        redacted = redact_tool_output("browser_batch", raw_rpc, meta, redactor=self._redactor)
        if not isinstance(redacted, dict):
            return DriverBatchStepOutput(index=index, ok=True, output=normalize_password_masks(str(redacted)))
        raw_snap = redacted.get("snapshot") or redacted.get("delta")
        raw_err = redacted.get("error") or redacted.get("error_message")
        raw_signals = redacted.get("signals")
        signals: dict[str, JsonValue] = dict(raw_signals) if isinstance(raw_signals, dict) else {}
        return DriverBatchStepOutput(
            index=index,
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

    async def _run_desktop_bridge_batch(
        self,
        host_id: str,
        tab: BrowserTabView,
        batch_req: BrowserBatchRequest,
        resolved_secrets: dict[int, ResolvedSecret],
    ) -> list[DriverBatchStepOutput]:
        """当在线桌面宿主未暴露全局 `cdp_ws_url` 时，按步经 `HostBridge` `browser.action` 顺序执行合批。"""
        outputs: list[DriverBatchStepOutput] = []
        for idx, step in enumerate(batch_req.steps):
            secret = resolved_secrets.get(idx)
            rpc_params: dict[str, JsonValue] = {
                "browser_tab_id": tab.browser_tab_id,
                "profile_id": tab.profile_id,
                "action": step.action,
                "selector": step.selector,
                "ref": step.ref,
                "url": step.url,
                "key": step.key,
                "expect_url": step.expect_url,
                "delta": step.delta,
                "interactive_only": step.interactive_only,
                "compact": step.compact,
                "value": secret.reveal() if secret is not None else step.value,
            }
            try:
                raw_rpc = await self._router.bridge.call_host(host_id, "browser.action", rpc_params)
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
                raw_rpc = await self._router.bridge.call_host(host_id, "browser.action", rpc_params)

            extra_secrets = (secret.reveal(),) if secret is not None else ()
            step_out = self._rpc_payload_to_batch_step(idx, raw_rpc, extra_secrets=extra_secrets)
            outputs.append(step_out)
            if not step_out.ok and batch_req.bail:
                break
        return outputs

    async def _dispatch_driver(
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
        if route.target == "desktop" and route.host_id is not None:
            try:
                if route.cdp_ws_url:
                    return "desktop", await self._driver.execute_batch(
                        batch_req.steps,
                        bail=batch_req.bail,
                        expect_url=batch_req.expect_url,
                        cdp_ws_url=route.cdp_ws_url,
                        headless=False,
                        resolved_secrets=resolved_secrets,
                    )
                return "desktop", await self._run_desktop_bridge_batch(
                    route.host_id,
                    tab,
                    batch_req,
                    resolved_secrets,
                )
            except DesktopHostUnavailableError as exc:
                log.warning(
                    "桌面宿主不可用，浏览器合批动作降级为无头模式执行",
                    event_name="browser_desktop_fallback_headless",
                    operation="batch",
                    browser_tab_id=tab.browser_tab_id,
                    profile_id=tab.profile_id,
                    host_id=route.host_id,
                    step_count=len(batch_req.steps),
                    reason=str(exc),
                )

        raw_steps = await self._headless_pool.execute_batch(
            tab.profile_id,
            batch_req.steps,
            bail=batch_req.bail,
            expect_url=batch_req.expect_url,
            resolved_secrets=resolved_secrets,
        )
        return "headless", raw_steps

    async def _process_step(
        self,
        acc: _BatchAccumulator,
        raw: DriverBatchStepOutput,
        *,
        tab: BrowserTabView,
        batch_req: BrowserBatchRequest,
        context: BrowserExecutionContext,
    ) -> bool:
        """处理单个合批步骤；触发人工接管或 `bail` 中止时返回 True 表示停止后续步骤。"""
        step_idx = raw.index if 0 <= raw.index < len(batch_req.steps) else len(acc.step_results)
        step_action = batch_req.steps[step_idx].action if step_idx < len(batch_req.steps) else "snapshot"
        step_delta: str | None = None
        if raw.snapshot is not None:
            use_delta = batch_req.steps[step_idx].delta if step_idx < len(batch_req.steps) else True
            diff = self._snapshots.compute_delta(tab.browser_tab_id, raw.snapshot, delta=use_delta)
            step_delta = diff.text
            acc.last_delta_snapshot = diff.text

        acc.latest_url = raw.url or acc.latest_url
        acc.latest_title = raw.title or acc.latest_title
        acc.any_navigated = acc.any_navigated or raw.navigated
        acc.console_errors.extend(raw.console_errors)
        acc.dialogs.extend(raw.dialogs)
        acc.downloads.extend(raw.downloads)
        acc.blocked_print = acc.blocked_print or raw.blocked_print

        detection = self._handoff_detector.detect(
            url=acc.latest_url,
            title=acc.latest_title,
            snapshot_text=raw.snapshot or "",
            output_text=raw.output,
            error_text=raw.error_message or "",
            signals=raw.signals,
        )
        step_effects = BrowserActionEffects(
            url=acc.latest_url,
            title=acc.latest_title,
            navigated=raw.navigated,
            console_errors=raw.console_errors,
            dialogs=raw.dialogs,
            downloads=raw.downloads,
            blocked_print=raw.blocked_print,
            delta_snapshot=step_delta,
            handoff_detected=detection,
        )
        if detection is not None:
            inbox_item = await self._guards.pause_for_handoff(tab=tab, detection=detection, ctx=context)
            acc.paused_handoff = True
            acc.handoff_inbox_id = inbox_item.id
            acc.final_detection = detection
            acc.stopped_at = step_idx
            acc.step_results.append(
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
            return True

        acc.step_results.append(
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
        if not raw.ok and acc.stopped_at is None:
            acc.stopped_at = step_idx
            return batch_req.bail
        return False

    @staticmethod
    def _handoff_blocked_batch(
        tab: BrowserTabView,
        batch_req: BrowserBatchRequest,
        *,
        acc: _BatchAccumulator | None = None,
        stopped_at_index: int = 0,
    ) -> BrowserBatchResult:
        """构造因人工接管或 `control_epoch` 变更中止的合批结果（保留已完成步骤明细）。"""
        prior_results = tuple(acc.step_results) if acc is not None else ()
        return BrowserBatchResult(
            browser_tab_id=tab.browser_tab_id,
            host_kind=tab.host_kind,
            ok=False,
            bail=batch_req.bail,
            completed_steps=sum(1 for item in prior_results if item.ok),
            total_steps=len(batch_req.steps),
            stopped_at_index=stopped_at_index,
            paused_for_handoff=True,
            handoff_inbox_item_id=tab.handoff_inbox_item_id,
            error_code="BROWSER_HANDOFF_ACTIVE",
            error_message="Tab is paused awaiting human handoff completion.",
            results=prior_results,
        )

    async def _dispatch_single_step(
        self,
        tab: BrowserTabView,
        step_index: int,
        batch_req: BrowserBatchRequest,
        context: BrowserExecutionContext,
        resolved_secret: ResolvedSecret | None,
    ) -> tuple[BrowserHostKind, DriverBatchStepOutput]:
        """在单步锁边界内派发合批中的单个步骤，返回 `(host_kind, step_output)`。"""
        step = batch_req.steps[step_index]
        single_req = BrowserBatchRequest(
            steps=(step,),
            bail=batch_req.bail,
            expect_url=batch_req.expect_url if step_index == 0 else step.expect_url,
        )
        step_secrets: dict[int, ResolvedSecret] = {0: resolved_secret} if resolved_secret is not None else {}
        host_kind, raw_steps = await self._dispatch_driver(tab, single_req, context, step_secrets)
        if not raw_steps:
            return host_kind, DriverBatchStepOutput(index=step_index, ok=True)
        raw = raw_steps[0]
        return host_kind, DriverBatchStepOutput(
            index=step_index,
            ok=raw.ok,
            output=raw.output,
            url=raw.url,
            title=raw.title,
            navigated=raw.navigated,
            snapshot=raw.snapshot,
            console_errors=raw.console_errors,
            dialogs=raw.dialogs,
            downloads=raw.downloads,
            blocked_print=raw.blocked_print,
            signals=raw.signals,
            error_code=raw.error_code,
            error_message=raw.error_message,
        )

    async def execute_batch(
        self,
        browser_tab_id: str,
        batch_req: BrowserBatchRequest,
        *,
        ctx: BrowserExecutionContext | None = None,
    ) -> BrowserBatchResult:
        """执行 `browser_batch` 单轮合批：逐 step 持锁重检 `control_owner`/`control_epoch`，步间释放锁允许即时抢占。"""
        context = ctx or BrowserExecutionContext()

        async with self._tabs.tab_lock(browser_tab_id):
            tab = await self._tabs.get_tab(browser_tab_id)
            if tab.control_owner != "agent" or tab.handoff_active:
                return self._handoff_blocked_batch(tab, batch_req)
            captured_epoch = tab.control_epoch
            if batch_req.expect_url is not None and tab.url != batch_req.expect_url:
                raise ExpectUrlMismatchError(
                    f"Expected tab URL '{batch_req.expect_url}', but current URL is '{tab.url}'.",
                    details={
                        "browser_tab_id": tab.browser_tab_id,
                        "expected_url": batch_req.expect_url,
                        "actual_url": tab.url,
                    },
                )

        blocked = await self._preflight_permissions(tab, batch_req, context)
        if blocked is not None:
            return blocked

        resolved_secrets: dict[int, ResolvedSecret] = {}
        for idx, step in enumerate(batch_req.steps):
            if step.secret_ref is not None:
                resolved_secrets[idx] = await self._guards.resolve_secret_at_execution_boundary(step.secret_ref)

        acc = _BatchAccumulator(latest_url=tab.url, latest_title=tab.title)
        host_kind: BrowserHostKind = tab.host_kind
        for idx in range(len(batch_req.steps)):
            async with self._tabs.tab_lock(browser_tab_id):
                live_tab = await self._tabs.get_tab(browser_tab_id)
                if (
                    live_tab.control_owner != "agent"
                    or live_tab.handoff_active
                    or live_tab.control_epoch != captured_epoch
                ):
                    return self._handoff_blocked_batch(live_tab, batch_req, acc=acc, stopped_at_index=idx)

                host_kind, step_raw = await self._dispatch_single_step(
                    live_tab,
                    idx,
                    batch_req,
                    context,
                    resolved_secrets.get(idx),
                )
                should_stop = await self._process_step(
                    acc, step_raw, tab=live_tab, batch_req=batch_req, context=context
                )
                await self._tabs.update_tab(
                    live_tab.browser_tab_id,
                    url=acc.latest_url,
                    title=acc.latest_title,
                    host_kind=host_kind,
                )
            if should_stop:
                break
            # 步间主动让出事件循环，确保并发 `handoff/takeover` 可立即获取每页锁抢占
            await asyncio.sleep(0)

        overall_ok = (not acc.paused_handoff) and all(item.ok for item in acc.step_results) and bool(acc.step_results)
        final_effects = BrowserActionEffects(
            url=acc.latest_url,
            title=acc.latest_title,
            navigated=acc.any_navigated,
            console_errors=tuple(acc.console_errors),
            dialogs=tuple(acc.dialogs),
            downloads=tuple(acc.downloads),
            blocked_print=acc.blocked_print,
            delta_snapshot=acc.last_delta_snapshot,
            handoff_detected=acc.final_detection,
        )
        return BrowserBatchResult(
            browser_tab_id=tab.browser_tab_id,
            host_kind=host_kind,
            ok=overall_ok,
            bail=batch_req.bail,
            completed_steps=sum(1 for item in acc.step_results if item.ok),
            total_steps=len(batch_req.steps),
            stopped_at_index=acc.stopped_at,
            paused_for_handoff=acc.paused_handoff,
            handoff_inbox_item_id=acc.handoff_inbox_id,
            results=tuple(acc.step_results),
            final_effects=final_effects,
        )
