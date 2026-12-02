# pyright: strict
"""统一收件箱外部协作端口协议：LLM 并发槽释放端口与冷路径持久续跑端口。"""

from __future__ import annotations

from collections.abc import Mapping
from typing import Literal, Protocol

from .models import DurableResumeEvent


class ApprovalTraceObserver(Protocol):
    """审批等待/响应结构化 Span 事件记录端口（与 `RunScheduler` 解耦，零循环依赖）。"""

    def record_approval_event(
        self,
        run_id: str,
        status: Literal["requested", "answered"],
        *,
        approval_id: str,
        tool_name: str | None = None,
        decision: str | None = None,
        wait_ms: float | None = None,
        attributes: Mapping[str, object] | None = None,
    ) -> bool:
        """在指定 Run 的活跃 `harness.run` Span 上记录 `approval.requested` 或 `approval.answered` 事件。"""
        ...


class SlotReleasePort(Protocol):
    """挂起等待人工介入时释放/重新申请全局与 Harness LLM 并发槽的端口协议（保持单会话互斥锁）。"""

    async def release_slot(
        self,
        *,
        run_id: str,
        session_id: str,
        bot_id: str,
        inbox_item_id: str,
    ) -> None:
        """在协程进入 `waiting_for_user` 挂起前释放 LLM 并发槽。"""
        ...

    async def reacquire_slot(
        self,
        *,
        run_id: str,
        session_id: str,
        bot_id: str,
        inbox_item_id: str,
    ) -> None:
        """在收到决议唤醒或超时后重新申请 LLM 并发槽再继续当前 Run。"""
        ...


class DurableResumePort(Protocol):
    """冷路径持久续跑端口：守护进程重启后将决议转化为高优 `approval_resume` 事件投递调度器。"""

    async def dispatch_approval_resume(self, event: DurableResumeEvent) -> None:
        """派发高优 `approval_resume` 续跑事件（保留文件编辑 `read_version` 元数据）。"""
        ...


__all__ = [
    "ApprovalTraceObserver",
    "DurableResumePort",
    "SlotReleasePort",
]
