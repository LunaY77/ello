# pyright: strict
"""多 Harness 运行请求/结果契约与协议接口（Adapter / RunHandle / ApprovalBridge / AlertSink）。"""

from __future__ import annotations

from dataclasses import dataclass, field
from pathlib import Path
from typing import TYPE_CHECKING, Literal, Protocol

from pydantic import JsonValue

from ello.services.realtime import HarnessId
from ello_agent.definition import AgentSpec
from ello_agent.models.profile import ReasoningEffort
from ello_agent.session import ChangedFileEntry

from .models import (
    AlertEvent,
    ApprovalDecision,
    ApprovalRequest,
    ContextSnapshot,
    ExecutionBoundary,
    HandoffPack,
    HandoffStrategy,
    HarnessCapabilities,
    HarnessEvent,
    HarnessProbeResult,
    HarnessToolsPolicy,
    PermissionMode,
    RunInput,
    RunLifecycleState,
    RunTerminalStatus,
    TraceContext,
    UsageSnapshot,
)

if TYPE_CHECKING:
    from ello.tracing.harness import HarnessRunSpan


class ApprovalBridge(Protocol):
    """统一工具审批与人工决策桥接协议（零循环依赖权限服务）。"""

    async def request_approval(self, request: ApprovalRequest) -> ApprovalDecision:
        """将工具审批请求提交至宿主 Inbox 并异步等待放行/拒绝决议。"""
        ...


class AlertSink(Protocol):
    """高优先级 Inbox 告警写入协议（由控制面注入，避免 Harness 反向依赖 Inbox）。"""

    async def emit_alert(self, alert: AlertEvent) -> None:
        """持久化并广播一条高优先级控制面告警。"""
        ...


class HarnessEventSink(Protocol):
    """统一实时事件接收槽协议。"""

    def emit(self, event: HarnessEvent) -> None:
        """接收一条规范化 HarnessEvent；不得阻塞。"""
        ...


@dataclass(frozen=True)
class HarnessRunRequest:
    """统一发往任意 HarnessAdapter.start() 的执行请求。"""

    run_id: str
    session_id: str
    bot_id: str
    boundary: ExecutionBoundary
    agent_spec: AgentSpec
    inputs: tuple[RunInput, ...] = ()
    harness_ref: str | None = None
    model: str | None = None
    fallback_model: str | None = None
    auto_fallback: bool = False
    effort: ReasoningEffort | None = None
    fast: bool = False
    permission_mode: PermissionMode = "accept_edits"
    prompt_suggestions: bool = False
    handoff_pack: HandoffPack | None = None
    event_sink: HarnessEventSink | None = None
    approval_bridge: ApprovalBridge | None = None
    alert_sink: AlertSink | None = None
    trace_context: TraceContext | None = None
    bridge_url: str | None = None
    run_token: str | None = None
    ello_home: Path | None = None
    chat_scratch_dir: Path | None = None
    tools_policy: HarnessToolsPolicy = field(default_factory=HarnessToolsPolicy)
    swarm_id: str | None = None
    dispatch_id: str | None = None
    worktree_id: str | None = None
    run_span: HarnessRunSpan | None = None
    raw_log_path: Path | None = None
    timeout_seconds: float | None = None


@dataclass(frozen=True)
class HarnessRunResult:
    """单次 Harness Run 结束后的结构化汇总结果。"""

    run_id: str
    session_id: str
    harness: HarnessId
    status: RunTerminalStatus
    output: str = ""
    thinking: str = ""
    harness_ref: str | None = None
    cli_resume_command: str | None = None
    usage: UsageSnapshot = field(default_factory=UsageSnapshot)
    context: ContextSnapshot | None = None
    suggestion: str | None = None
    error_code: str | None = None
    error_message: str | None = None
    transport_mode: str | None = None
    journal_messages_persisted: bool = False
    last_journal_node_id: str | None = None
    changed_files: tuple[ChangedFileEntry, ...] = ()


class HarnessRunHandle(Protocol):
    """正在运行的单次 Harness 执行句柄（支持显式状态机、Steer 与零死锁取消）。"""

    @property
    def run_id(self) -> str:
        """当前运行 ID。"""
        ...

    @property
    def state(self) -> RunLifecycleState:
        """当前显式生命周期状态：`pending -> starting -> streaming -> closing`。"""
        ...

    async def steer(self, item: RunInput) -> bool:
        """在运行中向活跃 Harness 实时注入新指令；不支持时返回 False。"""
        ...

    async def cancel(self) -> None:
        """优雅取消当前运行并确保清理底层资源或进程组，绝不阻塞死锁。"""
        ...

    async def wait(self) -> HarnessRunResult:
        """等待运行到达终态并返回结构化结果。"""
        ...


@dataclass(frozen=True)
class HarnessForkRequest:
    """请求 Harness 在 HEAD 或指定历史节点分叉会话。"""

    source_session_id: str
    new_session_id: str
    boundary: ExecutionBoundary
    harness_ref: str | None = None
    up_to_node_id: str | None = None
    handoff_strategy: HandoffStrategy = "latest_status"


@dataclass(frozen=True)
class HarnessForkResult:
    """分叉操作的结果，明确区分原生零拷贝分叉与结构化 Handoff 降级。"""

    new_session_id: str
    fork_mode: Literal["native", "handoff"]
    new_harness_ref: str | None = None
    cli_resume_command: str | None = None
    handoff_required: bool = False


@dataclass(frozen=True)
class HarnessCompactRequest:
    """请求 Harness 触发上下文压缩。"""

    session_id: str
    boundary: ExecutionBoundary
    harness_ref: str | None = None
    instructions: str | None = None


@dataclass(frozen=True)
class HarnessCompactResult:
    """上下文压缩结果。"""

    compacted: bool
    tokens_before: int = 0
    tokens_after: int = 0
    summary: str | None = None


class HarnessAdapter(Protocol):
    """四大 Harness（native/claude/codex/agy）共同实现的统一执行协议。"""

    id: HarnessId

    async def probe(self) -> HarnessProbeResult:
        """探测本机安装状态、CLI 版本、模型能力、认证模式、斜杠命令与熔断健康度。"""
        ...

    def capabilities(self) -> HarnessCapabilities:
        """返回该 Harness 静态/当前能力矩阵。"""
        ...

    async def start(self, request: HarnessRunRequest) -> HarnessRunHandle:
        """按请求启动一次异步运行并立即返回可取消、可插话的运行句柄。"""
        ...

    async def fork(self, request: HarnessForkRequest) -> HarnessForkResult:
        """分叉当前会话（支持原生分叉时保留前缀缓存，否则诚实声明降级为 Handoff）。"""
        ...

    async def compact(self, request: HarnessCompactRequest) -> HarnessCompactResult:
        """触发上下文压缩。"""
        ...


__all__ = [
    "AlertSink",
    "ApprovalBridge",
    "HarnessAdapter",
    "HarnessCompactRequest",
    "HarnessCompactResult",
    "HarnessEventSink",
    "HarnessForkRequest",
    "HarnessForkResult",
    "HarnessRunHandle",
    "HarnessRunRequest",
    "HarnessRunResult",
    "JsonValue",
]
