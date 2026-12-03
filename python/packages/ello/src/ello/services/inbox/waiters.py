# pyright: strict
"""收件箱在线内联等待器注册表、视图映射与审批追踪/并发槽辅助封装。"""

from __future__ import annotations

import asyncio
import inspect
from collections.abc import Awaitable, Callable, Mapping, Sequence
from dataclasses import dataclass
from typing import Literal, cast

from pydantic import JsonValue

from ello.models import InboxItemRow, InboxKind, InboxState

from .models import InboxItemView, InboxResolutionOutcome, InboxResolutionResult
from .ports import ApprovalTraceObserver, SlotReleasePort
from .repository import parse_json_object

type OnCreatedHook = Callable[[InboxItemView], Awaitable[None] | None]

_VALID_OUTCOMES: frozenset[str] = frozenset({"approved", "denied", "selected", "dismissed"})


@dataclass(slots=True)
class PendingWaiter:
    """热路径在线内联等待器的内存注册记录。"""

    item_id: str
    future: asyncio.Future[InboxResolutionResult]
    bot_id: str
    session_id: str | None
    run_id: str | None
    expires_at: str | None = None


def infer_outcome(state: InboxState, resolution: dict[str, JsonValue] | None) -> InboxResolutionOutcome | None:
    """结合持久化状态与决议载荷推断统一语义结果。"""
    if resolution is not None:
        raw = resolution.get("outcome")
        if isinstance(raw, str) and raw in _VALID_OUTCOMES:
            return cast(InboxResolutionOutcome, raw)
    if state == "resolved":
        return "approved"
    if state == "rejected":
        return "denied"
    if state == "ignored":
        return "dismissed"
    return None


def row_to_view(row: InboxItemRow) -> InboxItemView:
    """将数据库 ORM 行转换为不可变收件箱领域视图。"""
    kind = cast(InboxKind, row.kind)
    state = cast(InboxState, row.state)
    payload = parse_json_object(row.payload_json)
    resolution = parse_json_object(row.resolution_json) if row.resolution_json is not None else None
    outcome = infer_outcome(state, resolution)
    return InboxItemView(
        id=row.id,
        kind=kind,
        state=state,
        outcome=outcome,
        bot_id=row.bot_id,
        session_id=row.session_id,
        run_id=row.run_id,
        call_id=row.call_id,
        title=row.title,
        summary=row.summary,
        payload=payload,
        args_hash=row.args_hash,
        resolution=resolution,
        decided_via=row.decided_via,
        expires_at=row.expires_at,
        revision=row.revision,
        created_at=row.created_at,
        resolved_at=row.resolved_at,
    )


def extract_read_version(payload: Mapping[str, JsonValue]) -> str | None:
    """从载荷中提取冷路径文件编辑乐观校验所需的 `read_version`。"""
    val = payload.get("read_version")
    return val if isinstance(val, str) and val else None


def extract_approval_tool_name(kind: InboxKind, payload: Mapping[str, JsonValue]) -> str:
    """从载荷中提取审批追踪用的工具或命令名，缺失时退回条目类别。"""
    for key in ("tool_name", "tool", "command"):
        val = payload.get(key)
        if isinstance(val, str) and val.strip():
            return val.strip()
    return kind


async def invoke_on_created(on_created: OnCreatedHook | None, view: InboxItemView) -> None:
    """触发可选的条目创建回调钩子（兼容同步与异步实现）。"""
    if on_created is None:
        return
    hook_result = on_created(view)
    if inspect.isawaitable(hook_result):
        await hook_result


class InboxWaiterCoordinator:
    """管理在线挂起 Future、并发槽释放/重获以及审批追踪上报。"""

    def __init__(
        self,
        *,
        slot_release: SlotReleasePort | None = None,
        trace_observer: ApprovalTraceObserver | None = None,
    ) -> None:
        self._slot_release = slot_release
        self._trace_observer = trace_observer
        self._waiters: dict[str, PendingWaiter] = {}

    @property
    def active_count(self) -> int:
        """当前处于挂起状态的等待器数量。"""
        return len(self._waiters)

    def has_active(self, item_id: str) -> bool:
        """判断指定条目是否存在未完成的内存挂起 Future。"""
        waiter = self._waiters.get(item_id)
        return waiter is not None and not waiter.future.done()

    def get(self, item_id: str) -> PendingWaiter | None:
        """查询指定条目的挂起等待器记录。"""
        return self._waiters.get(item_id)

    def register(self, view: InboxItemView) -> asyncio.Future[InboxResolutionResult]:
        """为挂起条目幂等注册 `asyncio.Future` 并返回句柄。"""
        existing = self._waiters.get(view.id)
        if existing is not None and not existing.future.done():
            return existing.future
        loop = asyncio.get_running_loop()
        future: asyncio.Future[InboxResolutionResult] = loop.create_future()
        self._waiters[view.id] = PendingWaiter(
            item_id=view.id,
            future=future,
            bot_id=view.bot_id,
            session_id=view.session_id,
            run_id=view.run_id,
            expires_at=view.expires_at,
        )
        return future

    def pop(self, item_id: str) -> PendingWaiter | None:
        """取出并移除指定条目的挂起等待器。"""
        return self._waiters.pop(item_id, None)

    def wake_expired(
        self,
        *,
        item_ids: Sequence[str] | None = None,
        cutoff: str | None = None,
    ) -> None:
        """唤醒并移除已过期的内存挂起等待器，驱动挂起协程释放并归还并发槽。"""
        targets: list[PendingWaiter] = []
        target_ids: list[str] = list(item_ids) if item_ids is not None else []
        if cutoff is not None:
            target_ids.extend(
                wid
                for wid, waiter in self._waiters.items()
                if waiter.expires_at is not None and waiter.expires_at <= cutoff
            )
        for wid in target_ids:
            waiter = self._waiters.pop(wid, None)
            if waiter is not None:
                targets.append(waiter)
        for waiter in targets:
            if not waiter.future.done():
                waiter.future.set_exception(TimeoutError(f"Inbox item '{waiter.item_id}' expired."))

    def cancel_all(self) -> None:
        """取消并清空全部挂起中的 Future。"""
        pending = list(self._waiters.values())
        self._waiters.clear()
        for waiter in pending:
            if not waiter.future.done():
                waiter.future.cancel()

    async def release_slot(
        self,
        *,
        run_id: str | None,
        session_id: str | None,
        bot_id: str,
        item_id: str,
    ) -> bool:
        """若配置了并发槽释放端口则释放当前 Run 的 LLM 并发槽。"""
        if self._slot_release is None:
            return False
        await self._slot_release.release_slot(
            run_id=run_id or "",
            session_id=session_id or "",
            bot_id=bot_id,
            inbox_item_id=item_id,
        )
        return True

    async def reacquire_slot(
        self,
        *,
        slot_released: bool,
        run_id: str | None,
        session_id: str | None,
        bot_id: str,
        item_id: str,
    ) -> None:
        """若先前释放了 LLM 并发槽则在恢复前重新申请并发槽。"""
        if not slot_released or self._slot_release is None:
            return
        await self._slot_release.reacquire_slot(
            run_id=run_id or "",
            session_id=session_id or "",
            bot_id=bot_id,
            inbox_item_id=item_id,
        )

    def record_approval_trace(
        self,
        run_id: str | None,
        status: Literal["requested", "answered"],
        *,
        approval_id: str,
        tool_name: str | None = None,
        decision: str | None = None,
        wait_ms: float | None = None,
        attributes: Mapping[str, object] | None = None,
    ) -> None:
        """向关联 Run 的追踪观测器记录审批挂起或响应事件。"""
        if self._trace_observer is None or not run_id:
            return
        self._trace_observer.record_approval_event(
            run_id,
            status,
            approval_id=approval_id,
            tool_name=tool_name,
            decision=decision,
            wait_ms=wait_ms,
            attributes=attributes,
        )


__all__ = [
    "InboxWaiterCoordinator",
    "OnCreatedHook",
    "PendingWaiter",
    "extract_approval_tool_name",
    "extract_read_version",
    "infer_outcome",
    "invoke_on_created",
    "row_to_view",
]
