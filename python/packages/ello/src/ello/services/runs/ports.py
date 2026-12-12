# pyright: strict
"""RunScheduler 执行端口契约、生命周期状态机枚举与强类型输入/输出模型。

本模块仅定义抽象 Protocol 与不可变数据结构，与具体 Harness 实现和 Git Workspace 服务完全解耦。
"""

from __future__ import annotations

from collections.abc import AsyncGenerator, Awaitable, Callable, Mapping
from contextlib import asynccontextmanager
from dataclasses import dataclass
from enum import StrEnum, unique
from typing import TYPE_CHECKING, Literal, Protocol

from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.models.enums import ContextBreakdown, RunTriggerKind
from ello.services.realtime.session_bus import HarnessId, SessionEventType
from ello.tracing.context import W3CTraceContext
from ello_agent.session import ChangedFileEntry

if TYPE_CHECKING:
    from ello.tracing.harness import HarnessRunSpan

PRIORITY_INTERACTIVE = 100
PRIORITY_APPROVAL_RESUME = 90
PRIORITY_MAILBOX_WAKE = 80
PRIORITY_DELEGATION = 60
PRIORITY_WORKFLOW_MANUAL = 50
PRIORITY_WORKFLOW_SCHEDULED = 30
PRIORITY_MEMORY_TIDY = 10

BACKGROUND_TRIGGER_KINDS: frozenset[RunTriggerKind] = frozenset({"workflow", "memory_tidy"})

type DeliveryMode = Literal["auto", "steer", "queue", "interrupt"]
type SubmissionDisposition = Literal["started", "steered", "queued", "interrupting"]
type RunTerminalStatus = Literal["completed", "failed", "cancelled"]
type WaitSlotStatus = Literal["waiting_for_user", "waiting_for_peer"]


def default_priority_for_trigger(trigger_kind: RunTriggerKind) -> int:
    """按触发来源返回默认调度优先级。"""
    mapping: dict[RunTriggerKind, int] = {
        "user": PRIORITY_INTERACTIVE,
        "connector": PRIORITY_INTERACTIVE,
        "approval_resume": PRIORITY_APPROVAL_RESUME,
        "mailbox_wake": PRIORITY_MAILBOX_WAKE,
        "delegation": PRIORITY_DELEGATION,
        "workflow": PRIORITY_WORKFLOW_SCHEDULED,
        "memory_tidy": PRIORITY_MEMORY_TIDY,
    }
    return mapping[trigger_kind]


@unique
class RunLifecycleState(StrEnum):
    """单次 Run 的显式取消安全状态机（彻底消除 `started.wait()` 阻塞窗口）。"""

    PENDING = "pending"
    STARTING = "starting"
    STREAMING = "streaming"
    CLOSING = "closing"
    CLOSED = "closed"


class HarnessCapabilitiesView(BaseModel):
    """调度器消费的 Harness 运行时能力只读视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    live_steer: bool = False
    mid_run_model_switch: bool = False
    native_fork_at_head: bool = False
    native_fork_any_node: bool = False
    native_rewind_any_node: bool = False
    native_compact: bool = False
    inline_tool_approval: bool = False
    exact_context_breakdown: bool = False
    prompt_suggestions: bool = False


class RunInputItem(BaseModel):
    """投递给 Harness 执行引擎的规范化用户输入载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    input_id: str = Field(min_length=1)
    text: str = ""
    parts: tuple[dict[str, JsonValue], ...] = ()
    segments: tuple[dict[str, JsonValue], ...] = ()
    mentioned_bot_ids: tuple[str, ...] = ()
    reply_to_node_id: str | None = None
    source_kind: str = "app"
    source_connector_id: str | None = None
    event: dict[str, JsonValue] | None = None


class HarnessUsage(BaseModel):
    """单次 Harness 执行累计用量与 FinOps 费用估算。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    requests: int = Field(default=0, ge=0)
    tool_calls: int = Field(default=0, ge=0)
    prompt_tokens: int = Field(default=0, ge=0)
    completion_tokens: int = Field(default=0, ge=0)
    cache_read_tokens: int = Field(default=0, ge=0)
    cache_write_tokens: int = Field(default=0, ge=0)
    reasoning_tokens: int = Field(default=0, ge=0)
    cost_usd_est: float = Field(default=0.0, ge=0.0)
    cache_savings_usd_est: float = Field(default=0.0, ge=0.0)


class HarnessRunOutcome(BaseModel):
    """Harness Run 结束后的规范化结果，由调度器统一落盘并更新会话水位。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    status: RunTerminalStatus
    assistant_text: str = ""
    thinking_text: str = ""
    harness_ref: str | None = None
    usage: HarnessUsage | None = None
    context_tokens: int | None = Field(default=None, ge=0)
    context_window: int | None = Field(default=None, ge=0)
    context_breakdown: ContextBreakdown | None = None
    has_file_changes: bool = False
    changed_files: tuple[ChangedFileEntry, ...] = ()
    last_suggestion: str | None = None
    error_code: str | None = None
    error_message: str | None = None
    fallback_model: str | None = None
    journal_messages_persisted: bool = False
    last_journal_node_id: str | None = None


@dataclass(frozen=True, slots=True)
class HarnessExecutionRequest:
    """调度器下发给 `HarnessRunnerPort.start` 的单次运行请求上下文。"""

    run_id: str
    session_id: str
    bot_id: str
    harness_id: HarnessId
    harness_ref: str | None
    model: str | None
    fallback_model: str | None
    effort: str | None
    fast: bool
    permission_mode: str
    cwd: str
    inputs: tuple[RunInputItem, ...]
    handoff_context: str | None = None
    resume_from_interrupted: bool = False
    traceparent: str | None = None
    tracestate: str | None = None
    trace_id: str | None = None
    parent_span_id: str | None = None
    swarm_id: str | None = None
    dispatch_id: str | None = None
    worktree_id: str | None = None
    run_span: HarnessRunSpan | None = None


class RunSubmissionResult(BaseModel):
    """消息入站后的调度结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    disposition: SubmissionDisposition
    session_id: str
    run_id: str | None = None
    node_id: str | None = None
    queue_item_id: str | None = None
    delivery_mode: DeliveryMode


class StartupRecoveryReport(BaseModel):
    """服务重启恢复审计报告（中断清理、Swarm 轨道 A 续跑、Pending 邮件去重补投与队列排水统计）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    interrupted_run_ids: tuple[str, ...]
    interrupted_session_ids: tuple[str, ...]
    auto_resumed_session_ids: tuple[str, ...]
    continue_threads_after_restart: bool
    recovered_dispatch_ids: tuple[str, ...] = ()
    redelivered_message_ids: tuple[str, ...] = ()
    drained_queue_session_ids: tuple[str, ...] = ()


class RunExecutionContext:
    """注入给运行中 Harness 的回调桥接，提供事件发送、Tracing Span 与审批/对等协作槽位释放与重获能力。"""

    def __init__(
        self,
        *,
        run_id: str,
        session_id: str,
        harness_id: HarnessId,
        emit_event: Callable[[SessionEventType, Mapping[str, JsonValue] | None], None],
        release_slot: Callable[[], Awaitable[None]],
        reacquire_slot: Callable[[], Awaitable[None]],
        is_cancelling: Callable[[], bool],
        release_peer_slot: Callable[[], Awaitable[None]] | None = None,
        trace_context: W3CTraceContext | None = None,
        run_span: HarnessRunSpan | None = None,
    ) -> None:
        self.run_id = run_id
        self.session_id = session_id
        self.harness_id = harness_id
        self._emit_event = emit_event
        self._release_slot = release_slot
        self._release_peer_slot = release_peer_slot
        self._reacquire_slot = reacquire_slot
        self._is_cancelling = is_cancelling
        self._trace_context = trace_context
        self._run_span = run_span

    @property
    def trace_context(self) -> W3CTraceContext | None:
        """当前 Run 绑定的 W3C Trace Context。"""
        return self._trace_context

    @property
    def run_span(self) -> HarnessRunSpan | None:
        """当前 Run 关联的 `HarnessRunSpan`（未启用 tracing 时为 None）。"""
        return self._run_span

    def record_approval_event(
        self,
        status: Literal["requested", "answered"],
        *,
        approval_id: str,
        tool_name: str | None = None,
        decision: str | None = None,
        wait_ms: float | None = None,
        attributes: Mapping[str, object] | None = None,
    ) -> None:
        """在当前活跃 `harness.run` Span 上记录审批等待/响应事件。"""
        if self._run_span is not None:
            self._run_span.record_approval_event(
                status,
                approval_id=approval_id,
                tool_name=tool_name,
                decision=decision,
                wait_ms=wait_ms,
                attributes=attributes,
            )

    def record_mailbox_event(
        self,
        status: Literal["waiting", "resumed"],
        *,
        mailbox_id: str | None = None,
        sender: str | None = None,
        message_count: int | None = None,
        wait_ms: float | None = None,
        attributes: Mapping[str, object] | None = None,
    ) -> None:
        """在当前活跃 `harness.run` Span 上记录 Mailbox 等待/唤醒事件。"""
        if self._run_span is not None:
            self._run_span.record_mailbox_event(
                status,
                mailbox_id=mailbox_id,
                sender=sender,
                message_count=message_count,
                wait_ms=wait_ms,
                attributes=attributes,
            )

    def record_prompt_cache_break(
        self,
        *,
        reason: str,
        expected_prefix_hash: str | None = None,
        actual_prefix_hash: str | None = None,
        cached_tokens_before: int | None = None,
        cached_tokens_after: int | None = None,
        attributes: Mapping[str, object] | None = None,
    ) -> None:
        """在当前活跃 `harness.run` Span 上记录 `PromptCacheBreak` 事件。"""
        if self._run_span is not None:
            self._run_span.record_prompt_cache_break(
                reason=reason,
                expected_prefix_hash=expected_prefix_hash,
                actual_prefix_hash=actual_prefix_hash,
                cached_tokens_before=cached_tokens_before,
                cached_tokens_after=cached_tokens_after,
                attributes=attributes,
            )

    @property
    def is_cancelling(self) -> bool:
        """当前 Run 是否已收到取消指令。"""
        return self._is_cancelling()

    def emit(self, event: SessionEventType, payload: Mapping[str, JsonValue] | None = None) -> None:
        """向单会话 SSE 总线发布实时事件。"""
        self._emit_event(event, payload)

    async def release_llm_slot(self, *, status: WaitSlotStatus = "waiting_for_user") -> None:
        """进入挂起等待态（`waiting_for_user` 或 `waiting_for_peer`）：保持会话互斥锁并释放 LLM 并发槽。"""
        if status == "waiting_for_peer" and self._release_peer_slot is not None:
            await self._release_peer_slot()
            return
        await self._release_slot()

    async def reacquire_llm_slot(self) -> None:
        """离开挂起等待态：重新获取并发槽并恢复为 `running`。"""
        await self._reacquire_slot()

    @asynccontextmanager
    async def waiting_for_user_slot(self) -> AsyncGenerator[None]:
        """内联审批挂起上下文管理器：进入时释放 LLM 并发槽，退出时自动重新获取。"""
        await self.release_llm_slot(status="waiting_for_user")
        try:
            yield
        finally:
            if not self.is_cancelling:
                await self.reacquire_llm_slot()

    @asynccontextmanager
    async def waiting_for_peer_slot(self) -> AsyncGenerator[None]:
        """对等 Bot 协作挂起上下文管理器：进入 `waiting_for_peer` 释放 LLM 槽，退出时自动重获。"""
        await self.release_llm_slot(status="waiting_for_peer")
        try:
            yield
        finally:
            if not self.is_cancelling:
                await self.reacquire_llm_slot()


class HarnessRunHandle(Protocol):
    """运行中 Harness 实例的控制句柄协议。"""

    @property
    def pid(self) -> int | None:
        """关联子进程 PID（进程内 native 引擎返回 None）。"""
        ...

    async def wait(self) -> HarnessRunOutcome:
        """等待运行结束并返回结构化结果。"""
        ...

    async def steer(self, item: RunInputItem) -> bool:
        """尝试向运行中引擎实时注入追问；返回 False 时调度器自动退化为队列持久化。"""
        ...

    async def cancel(self) -> None:
        """幂等发起优雅取消。"""
        ...

    async def force_kill(self) -> None:
        """停机宽限期耗尽后的强制终止兜底。"""
        ...


class HarnessRunnerPort(Protocol):
    """RunScheduler 与多 Harness 执行层之间的解耦端口协议。"""

    def capabilities(self, harness_id: HarnessId) -> HarnessCapabilitiesView:
        """查询目标 Harness 当前支持的能力矩阵。"""
        ...

    async def start(
        self,
        request: HarnessExecutionRequest,
        ctx: RunExecutionContext,
    ) -> HarnessRunHandle:
        """启动一次 Harness 执行并返回可等待、可 Steer、可取消的句柄。"""
        ...


class GitCheckpointPort(Protocol):
    """会话轮次与双模式 Rewind/Restore 依赖的非侵入 Git 快照解耦端口协议。"""

    async def create_checkpoint(self, worktree_path: str, *, label: str) -> str | None:
        """创建轻量非侵入工作区快照（如 `git stash create`），无改动或非仓库时返回 None。"""
        ...

    async def restore_checkpoint(self, worktree_path: str, checkpoint_ref: str) -> None:
        """将工作区文件状态精确还原至指定快照引用。"""
        ...


__all__ = [
    "BACKGROUND_TRIGGER_KINDS",
    "PRIORITY_APPROVAL_RESUME",
    "PRIORITY_DELEGATION",
    "PRIORITY_INTERACTIVE",
    "PRIORITY_MAILBOX_WAKE",
    "PRIORITY_MEMORY_TIDY",
    "PRIORITY_WORKFLOW_MANUAL",
    "PRIORITY_WORKFLOW_SCHEDULED",
    "DeliveryMode",
    "GitCheckpointPort",
    "HarnessCapabilitiesView",
    "HarnessExecutionRequest",
    "HarnessRunHandle",
    "HarnessRunOutcome",
    "HarnessRunnerPort",
    "HarnessUsage",
    "RunExecutionContext",
    "RunInputItem",
    "RunLifecycleState",
    "RunSubmissionResult",
    "RunTerminalStatus",
    "StartupRecoveryReport",
    "SubmissionDisposition",
    "WaitSlotStatus",
    "default_priority_for_trigger",
]
