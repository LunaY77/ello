# pyright: strict
"""Ello v2 多 Harness 统一执行协议、规范化事件、双态上下文统计、错误层级与并发门禁。

本模块严格遵守单向分层约束：零导入 `ello.services.*`，审批与高优告警分别通过
`ApprovalBridge` 与 `AlertSink` 协议由控制面注入。
"""

from __future__ import annotations

import asyncio
import time
from collections import deque
from collections.abc import AsyncGenerator, Mapping, Sequence
from contextlib import asynccontextmanager
from dataclasses import dataclass, field
from datetime import UTC, datetime
from enum import StrEnum, unique
from pathlib import Path
from typing import TYPE_CHECKING, Any, Literal, Protocol, cast

from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.core.errors import (
    DomainError,
    HardBlockedL3Error,
    ModelUnavailableError,
    TosViolationError,
)
from ello.realtime import (
    HARNESS_IDS,
    HarnessId,
    InMemorySecretRegistry,
    RealtimeHub,
    SecretRedactor,
    SessionEventType,
    SessionStreamEvent,
    redact_tool_output,
)
from ello.tracing.context import (
    TRACEPARENT_ENV,
    TRACESTATE_ENV,
    W3CTraceContext,
    get_current_trace_context,
    is_valid_span_id,
    is_valid_trace_id,
    parse_traceparent,
)
from ello_agent.definition import AgentSpec
from ello_agent.images import UserInput
from ello_agent.messages import InputTextPart
from ello_agent.models.profile import ReasoningEffort

if TYPE_CHECKING:
    from ello.tracing.harness import HarnessRunSpan

type PermissionMode = Literal["ask", "accept_edits", "smart_auto", "full_access"]
type AuthMode = Literal["personal_subscription", "api_key", "enterprise_adc", "unknown"]
type RunLifecycleState = Literal["pending", "starting", "streaming", "closing"]
type ContextPrecision = Literal["exact", "estimated"]
type HandoffStrategy = Literal["latest_status", "recent_turns", "full_transcript"]
type AlertPriority = Literal["low", "normal", "high", "critical"]
type ApprovalKind = Literal["cmd", "choice", "browser_write", "browser_handoff", "computer_foreground"]
type RunTerminalStatus = Literal["completed", "failed", "cancelled", "timeout"]

DEFAULT_HARNESS_CONCURRENCY: Mapping[HarnessId, int] = {
    "native": 8,
    "claude": 2,
    "codex": 3,
    "agy": 2,
}

DEFAULT_HARNESS_STAGGER_SECONDS: Mapping[HarnessId, float] = {
    "native": 0.0,
    "claude": 0.3,
    "codex": 0.3,
    "agy": 0.3,
}

RUN_SCOPED_ENV_NAMES: frozenset[str] = frozenset(
    {
        "ELLO_BRIDGE_URL",
        "ELLO_RUN_TOKEN",
        "ELLO_SESSION_ID",
        "ELLO_BOT_ID",
        "ELLO_RUN_ID",
        "ELLO_DISPATCH_ID",
    }
)

TRACE_ENV_NAMES: frozenset[str] = frozenset({TRACEPARENT_ENV, TRACESTATE_ENV})

DEFAULT_DENIED_ENV_NAMES: frozenset[str] = frozenset(
    {
        "ELLO_API_TOKEN",
        "ELLO_AUTH_TOKEN",
        "ELLO_SERVER_TOKEN",
        "ELLO_TOKEN",
        "ELLO_BRIDGE_TOKEN",
        "ELLO_RUN_TOKEN",
        "ELLO_SECRET",
        "ELLO_SECRET_KEY",
        "ELLO_ENCRYPTION_KEY",
        "ELLO_MASTER_KEY",
        "ELLO_KEYRING_SECRET",
        "ELLO_STREAM_TICKET_SECRET",
        "OPENAI_API_KEY",
        "ANTHROPIC_API_KEY",
        "GEMINI_API_KEY",
        "DEEPSEEK_API_KEY",
        "LARK_APP_SECRET",
        "LARK_ENCRYPT_KEY",
        "LARK_VERIFICATION_TOKEN",
        "ONEBOT_ACCESS_TOKEN",
        "CONNECTOR_SECRET",
        "CONNECTOR_TOKEN",
        "LANGFUSE_PUBLIC_KEY",
        "LANGFUSE_SECRET_KEY",
        "AWS_SECRET_ACCESS_KEY",
        "AWS_SESSION_TOKEN",
    }
)

_DENIED_ENV_SUFFIXES: tuple[str, ...] = (
    "_APP_SECRET",
    "_ENCRYPT_KEY",
    "_VERIFICATION_TOKEN",
    "_TENANT_ACCESS_TOKEN",
)


def _is_denied_env_name(upper_key: str, denied_upper: set[str]) -> bool:
    if upper_key in denied_upper:
        return True
    if upper_key.endswith(_DENIED_ENV_SUFFIXES):
        return True
    return upper_key.startswith("ELLO_") and upper_key.endswith("_APP_ID")


def utc_now_iso() -> str:
    """返回精确到毫秒的 UTC ISO 8601 时间戳。"""
    return datetime.now(UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z")


def _empty_str_dict() -> dict[str, str]:
    return {}


def _empty_json_dict() -> dict[str, JsonValue]:
    return {}


def _render_content_part(part: object) -> str:
    if isinstance(part, InputTextPart):
        return part.text
    if isinstance(part, Mapping):
        part_map = cast(Mapping[str, Any], part)
        part_type = str(part_map.get("type", ""))
        if part_type == "input_text":
            return str(part_map.get("text", ""))
        if part_type == "input_image":
            path_val = part_map.get("path") or part_map.get("image_url") or ""
            return f"[image] {path_val}".strip()
        return f"[{part_type or 'part'}]"
    return "[attachment]"


def render_run_inputs(inputs: Sequence[RunInput]) -> str:
    """将结构化 RunInput 序列渲染为发送给外部 CLI stdin 的纯文本提示词。"""
    chunks: list[str] = []
    for item in inputs:
        if isinstance(item.content, str):
            if item.content:
                chunks.append(item.content)
        else:
            rendered = [_render_content_part(part) for part in item.content]
            joined = "\n".join(line for line in rendered if line)
            if joined:
                chunks.append(joined)
        chunks.extend(f"[attachment] {attachment}" for attachment in item.attachments)
    return "\n\n".join(chunks)


@unique
class HarnessErrorCode(StrEnum):
    """外部与原生 Harness 结构化错误码（对齐 `11` §5.2 护栏 3）。"""

    HARNESS_AUTH_REQUIRED = "HARNESS_AUTH_REQUIRED"
    HARNESS_QUOTA_EXCEEDED = "HARNESS_QUOTA_EXCEEDED"
    HARNESS_TOS_SUSPENDED = "HARNESS_TOS_SUSPENDED"
    HARNESS_PROCESS_ERROR = "HARNESS_PROCESS_ERROR"
    HARNESS_FULL_ACCESS_FORBIDDEN = "HARNESS_FULL_ACCESS_FORBIDDEN"


class HarnessError(DomainError):
    """Harness 执行期结构化领域异常基类。"""

    harness_code: HarnessErrorCode = HarnessErrorCode.HARNESS_PROCESS_ERROR
    http_status: int = 502
    retryable: bool = False
    default_message: str = "Harness execution failed."

    def __init__(
        self,
        message: str | None = None,
        *,
        harness: HarnessId | None = None,
        details: dict[str, JsonValue] | None = None,
        retryable: bool | None = None,
    ) -> None:
        payload: dict[str, JsonValue] = dict(details) if details is not None else {}
        if harness is not None:
            payload.setdefault("harness", harness)
        payload["harness_error_code"] = self.harness_code.value
        super().__init__(message or self.default_message, details=payload, retryable=retryable)

    def to_envelope(self) -> dict[str, Any]:
        """构造使用 Harness 细粒度错误码的统一错误信封。"""
        return {
            "error": {
                "code": self.harness_code.value,
                "message": self.message,
                "retryable": self.retryable,
                "details": dict(self.details),
            }
        }


class HarnessAuthRequiredError(HarnessError):
    """外部 CLI 尚未登录或 OAuth/API 凭证失效（401 / -32000 / UNAUTHENTICATED）。"""

    harness_code = HarnessErrorCode.HARNESS_AUTH_REQUIRED
    http_status = 401
    retryable = False
    default_message = "Harness authentication required; sign in with the official CLI."


class HarnessQuotaExceededError(HarnessError):
    """上游限流或配额耗尽（429 / RESOURCE_EXHAUSTED），可触发退避或建议 fallback_model。"""

    harness_code = HarnessErrorCode.HARNESS_QUOTA_EXCEEDED
    http_status = 429
    retryable = True
    default_message = "Harness quota exceeded or rate limited."

    def __init__(
        self,
        message: str | None = None,
        *,
        harness: HarnessId | None = None,
        retry_after_seconds: float | None = None,
        fallback_model: str | None = None,
        details: dict[str, JsonValue] | None = None,
    ) -> None:
        payload: dict[str, JsonValue] = dict(details) if details is not None else {}
        if retry_after_seconds is not None:
            payload["retry_after_seconds"] = retry_after_seconds
        if fallback_model is not None:
            payload["fallback_model"] = fallback_model
        super().__init__(message, harness=harness, details=payload, retryable=True)


class HarnessProcessError(HarnessError):
    """外部 Harness 子进程启动失败、异常退出或协议损坏。"""

    harness_code = HarnessErrorCode.HARNESS_PROCESS_ERROR
    http_status = 502
    retryable = False
    default_message = "Harness subprocess terminated unexpectedly."


class HarnessFullAccessForbiddenError(HarnessError):
    """宿主安全基线未开启 `allow_full_access`，拒绝提权至 `full_access`。"""

    harness_code = HarnessErrorCode.HARNESS_FULL_ACCESS_FORBIDDEN
    http_status = 403
    retryable = False
    default_message = "full_access permission mode is disabled by host security baseline."


class ContextBreakdown(BaseModel):
    """7 行双态上下文构成分解（对齐 `04` §2.3 与 ContextPopover）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    precision: ContextPrecision
    system_prompt: int = Field(default=0, ge=0)
    system_tools: int = Field(default=0, ge=0)
    skills: int = Field(default=0, ge=0)
    memory_files: int = Field(default=0, ge=0)
    messages: int = Field(default=0, ge=0)
    autocompact_buffer: int = Field(default=0, ge=0)
    free_space: int = Field(default=0, ge=0)

    @property
    def used_tokens(self) -> int:
        """不含预留压缩缓冲区与剩余空间的已用 Token 合计。"""
        return self.system_prompt + self.system_tools + self.skills + self.memory_files + self.messages


class ContextSnapshot(BaseModel):
    """会话实时上下文窗口水位快照（运行中不归零，避免 UI 闪烁）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    tokens: int = Field(default=0, ge=0)
    prev_tokens: int = Field(default=0, ge=0)
    window: int = Field(default=0, ge=0)
    breakdown: ContextBreakdown


class UsageSnapshot(BaseModel):
    """单次 Run 的精确整型累计用量（对齐 `04` §2.3，杜绝千分浮点）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    requests: int = Field(default=0, ge=0)
    tool_calls: int = Field(default=0, ge=0)
    prompt_tokens: int = Field(default=0, ge=0)
    completion_tokens: int = Field(default=0, ge=0)
    cache_read_tokens: int = Field(default=0, ge=0)
    cache_write_tokens: int = Field(default=0, ge=0)
    reasoning_tokens: int = Field(default=0, ge=0)

    @property
    def total_tokens(self) -> int:
        """总计费 Token 数。"""
        return self.prompt_tokens + self.completion_tokens


class SlashCommandSpec(BaseModel):
    """按 Provider 动态水合的斜杠命令规格（供 Composer `/` 菜单渲染）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    name: str = Field(min_length=1)
    description: str = ""
    args_hint: str | None = None
    source: Literal["provider", "builtin", "skill"] = "provider"


class HarnessCapabilities(BaseModel):
    """单 Harness 运行时能力声明矩阵（对齐 `04` §2.1）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    streaming_text: bool = True
    streaming_reasoning: bool = False
    streaming_tool_events: bool = True
    live_steer: bool = False
    mid_run_model_switch: bool = False
    native_fork_at_head: bool = False
    native_fork_any_node: bool = False
    native_rewind_any_node: bool = False
    native_compact: bool = False
    inline_tool_approval: bool = False
    exact_context_breakdown: bool = False
    prompt_suggestions: bool = False
    supports_smart_auto: bool = True


class ModelCapabilitySchema(BaseModel):
    """单个模型的动态能力 Schema，驱动前端三列模型选择器按需裁剪参数。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    model_id: str = Field(min_length=1)
    display_name: str = Field(min_length=1)
    routing_group: str | None = None
    context_window: int = Field(ge=1)
    available: bool = True
    effort_levels: tuple[ReasoningEffort, ...] = ()
    fast: bool = False
    ultracode: bool = False
    supports_vision: bool = True
    pricing_per_mtok_usd: dict[str, float] | None = None
    cli_version: str | None = None
    upgrade_hint: str | None = None
    provider_commands: tuple[SlashCommandSpec, ...] = ()

    @property
    def supports_fast(self) -> bool:
        """兼容 `04` §2.1 命名别名：是否支持 Fast 模式。"""
        return self.fast

    @property
    def supports_ultracode(self) -> bool:
        """兼容 `04` §2.1 命名别名：是否支持 Ultracode 模式。"""
        return self.ultracode


class CircuitBreakerSnapshot(BaseModel):
    """按 Harness 维度的熔断器只读状态快照（用于 `/v1/harnesses` 健康态下发）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    state: Literal["closed", "open"] = "closed"
    tripped_at: str | None = None
    reason: str | None = None
    error_code: str | None = None
    appeal_url: str | None = None
    blocked_attempts: int = Field(default=0, ge=0)


class HarnessProbeResult(BaseModel):
    """单个 Harness 的实时探测结果（安装态、版本、能力、模型列表、命令、熔断健康度）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    harness_id: HarnessId
    installed: bool
    healthy: bool
    auth_mode: AuthMode = "unknown"
    cli_version: str | None = None
    latest_version: str | None = None
    upgrade_available: bool = False
    upgrade_hint: str | None = None
    capabilities: HarnessCapabilities
    models: tuple[ModelCapabilitySchema, ...] = ()
    provider_commands: tuple[SlashCommandSpec, ...] = ()
    skill_roots: tuple[str, ...] = ()
    circuit_breaker: CircuitBreakerSnapshot = Field(default_factory=CircuitBreakerSnapshot)
    probed_at: str = Field(default_factory=utc_now_iso)

    @property
    def installed_version(self) -> str | None:
        """兼容 `04` §2.1 命名别名：当前已安装的 CLI 版本号。"""
        return self.cli_version

    @property
    def slash_commands(self) -> tuple[SlashCommandSpec, ...]:
        """兼容 `04` §2.1 命名别名：Provider 级斜杠命令表。"""
        return self.provider_commands


class HarnessEvent(BaseModel):
    """四大 Harness 统一产出的规范化运行事件，与 RealtimeHub Channel 2 完全对齐。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    event: SessionEventType
    session_id: str = Field(min_length=1)
    harness: HarnessId
    run_id: str = Field(min_length=1)
    payload: dict[str, JsonValue] = Field(default_factory=dict)
    at: str = Field(default_factory=utc_now_iso)


@dataclass(frozen=True)
class ExecutionBoundary:
    """由 Project/Worktree 与 Bot 目录动态派生的单次 Run 执行边界。"""

    cwd: Path
    roots: tuple[Path, ...] = ()
    env: Mapping[str, str] = field(default_factory=_empty_str_dict)
    mode: Literal["workspace", "full"] = "workspace"
    allow_full_access: bool = False
    os_sandbox: bool = True


@dataclass(frozen=True)
class RunInput:
    """单条用户输入（支持文本、多模态内容块与附件路径）。"""

    input_id: str
    content: UserInput
    attachments: tuple[Path, ...] = ()


@dataclass(frozen=True)
class HandoffPack:
    """跨 Harness 移交或历史 Rewind 后新外部会话的首轮结构化交接包。"""

    strategy: HandoffStrategy = "latest_status"
    summary_markdown: str = ""
    source_session_id: str | None = None
    source_harness: HarnessId | None = None


@dataclass(frozen=True)
class TraceContext:
    """W3C traceparent 分布式追踪透传上下文。"""

    traceparent: str | None = None
    tracestate: str | None = None
    trace_id: str | None = None
    parent_span_id: str | None = None


@dataclass(frozen=True)
class ApprovalRequest:
    """Harness 向宿主控制面发起的交互式审批/人工决策请求。"""

    request_id: str
    run_id: str
    session_id: str
    bot_id: str
    harness: HarnessId
    tool_name: str
    arguments: dict[str, JsonValue]
    kind: ApprovalKind = "cmd"
    summary: str = ""
    permission_mode: PermissionMode = "accept_edits"
    risk_meta: dict[str, JsonValue] = field(default_factory=_empty_json_dict)


@dataclass(frozen=True)
class ApprovalDecision:
    """宿主控制面对交互式审批请求的决议结果。"""

    approved: bool
    reason: str | None = None
    modified_arguments: dict[str, JsonValue] | None = None
    choice_value: str | None = None


class ApprovalBridge(Protocol):
    """统一工具审批与人工决策桥接协议（零循环依赖 `ello.services.permissions`）。"""

    async def request_approval(self, request: ApprovalRequest) -> ApprovalDecision:
        """将工具审批请求提交至宿主 Inbox 并异步等待放行/拒绝决议。"""
        ...


@dataclass(frozen=True)
class AlertEvent:
    """Harness 触发的高优先级控制面告警（例如 403 TOS_VIOLATION 熔断卡片）。"""

    kind: str
    priority: AlertPriority
    harness: HarnessId
    title: str
    message: str
    session_id: str | None = None
    run_id: str | None = None
    bot_id: str | None = None
    remediation_steps: tuple[str, ...] = ()
    appeal_url: str | None = None
    details: dict[str, JsonValue] = field(default_factory=_empty_json_dict)
    at: str = field(default_factory=utc_now_iso)


class AlertSink(Protocol):
    """高优先级 Inbox 告警写入协议（由控制面注入，避免 Harness 反向依赖 InboxService）。"""

    async def emit_alert(self, alert: AlertEvent) -> None:
        """持久化并广播一条高优先级控制面告警。"""
        ...


class HarnessEventSink(Protocol):
    """统一实时事件接收槽协议。"""

    def emit(self, event: HarnessEvent) -> None:
        """接收一条规范化 HarnessEvent；不得阻塞。"""
        ...


class RealtimeHubEventSink:
    """将 HarnessEvent 直接桥接至 RealtimeHub 通道二（SessionEventBus）的适配器。

    生产环境默认 `max_retained=0` 不在本地保留历史帧，避免长会话内存无界增长；
    测试或诊断场景可显式传入有界 `max_retained > 0` 以保留最近 N 条事件快照。
    """

    def __init__(self, hub: RealtimeHub, *, max_retained: int = 0) -> None:
        if max_retained < 0:
            raise ValueError("max_retained must be >= 0")
        self._hub = hub
        self._max_retained = max_retained
        self._published: deque[SessionStreamEvent] | None = deque(maxlen=max_retained) if max_retained > 0 else None

    @property
    def published(self) -> tuple[SessionStreamEvent, ...]:
        """按 `max_retained` 有界保留的最近已发布事件快照；默认 `max_retained=0` 时为空元组。"""
        if self._published is None:
            return ()
        return tuple(self._published)

    def emit(self, event: HarnessEvent) -> None:
        """将规范化 HarnessEvent 发布到通道二单会话 SSE 总线。"""
        if self._hub.is_closed:
            return
        published = self._hub.publish_session(
            event.session_id,
            event.event,
            harness=event.harness,
            run_id=event.run_id,
            payload=event.payload,
            at=event.at,
        )
        if self._published is not None:
            self._published.append(published)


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
    harness_ref: str | None = None
    cli_resume_command: str | None = None
    usage: UsageSnapshot = field(default_factory=UsageSnapshot)
    context: ContextSnapshot | None = None
    suggestion: str | None = None
    error_code: str | None = None
    error_message: str | None = None
    transport_mode: str | None = None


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


class HarnessConcurrencyGate:
    """按 Harness 维度的并发上限信号量与启动错峰锁（对齐 `11` §5.2 护栏 2）。

    限制共享本机 OAuth Keyring 的外部 CLI 并发度（默认 agy<=2, claude<=2, codex<=3），
    并通过轻量启动间隔错峰避免多进程同毫秒刷新 OAuth Token 引发竞态。
    """

    def __init__(
        self,
        harness_id: HarnessId,
        *,
        max_concurrency: int | None = None,
        stagger_seconds: float | None = None,
    ) -> None:
        limit = DEFAULT_HARNESS_CONCURRENCY[harness_id] if max_concurrency is None else max_concurrency
        stagger = DEFAULT_HARNESS_STAGGER_SECONDS[harness_id] if stagger_seconds is None else stagger_seconds
        if limit < 1:
            raise ValueError("max_concurrency must be >= 1")
        if stagger < 0:
            raise ValueError("stagger_seconds must be >= 0")
        self._harness_id: HarnessId = harness_id
        self._max_concurrency = limit
        self._stagger_seconds = stagger
        self._semaphore = asyncio.Semaphore(limit)
        self._launch_lock = asyncio.Lock()
        self._last_launch_mono: float = 0.0
        self._active_count = 0

    @property
    def harness_id(self) -> HarnessId:
        """门禁绑定的 Harness 标识。"""
        return self._harness_id

    @property
    def max_concurrency(self) -> int:
        """允许同时运行的最大并发数。"""
        return self._max_concurrency

    @property
    def stagger_seconds(self) -> float:
        """连续两次进程启动之间的最小错峰间隔（秒）。"""
        return self._stagger_seconds

    @property
    def active_count(self) -> int:
        """当前占用的并发槽数量。"""
        return self._active_count

    @asynccontextmanager
    async def acquire(self) -> AsyncGenerator[None]:
        """获取该 Harness 的并发槽并执行启动错峰节流，退出时自动释放。"""
        await self._semaphore.acquire()
        try:
            if self._stagger_seconds > 0:
                async with self._launch_lock:
                    now = time.monotonic()
                    elapsed = now - self._last_launch_mono
                    if self._last_launch_mono > 0 and elapsed < self._stagger_seconds:
                        await asyncio.sleep(self._stagger_seconds - elapsed)
                    self._last_launch_mono = time.monotonic()
            self._active_count += 1
            try:
                yield
            finally:
                self._active_count -= 1
        finally:
            self._semaphore.release()


_NEVER_OVERRIDE_ENV_NAMES: frozenset[str] = frozenset(
    {
        "ELLO_API_TOKEN",
        "ELLO_AUTH_TOKEN",
        "ELLO_SERVER_TOKEN",
        "ELLO_TOKEN",
        "ELLO_BRIDGE_TOKEN",
        "ELLO_SECRET",
        "ELLO_SECRET_KEY",
        "ELLO_ENCRYPTION_KEY",
        "ELLO_MASTER_KEY",
        "ELLO_KEYRING_SECRET",
        "ELLO_STREAM_TICKET_SECRET",
        "LANGFUSE_PUBLIC_KEY",
        "LANGFUSE_SECRET_KEY",
    }
)


def resolve_w3c_trace_context(
    request: HarnessRunRequest,
    *,
    active_override: W3CTraceContext | None = None,
) -> W3CTraceContext | None:
    """按优先级解析当前 Run 的 W3C Trace Context：显式覆盖 -> `run_span` -> `request.trace_context` -> 协程上下文。"""
    if active_override is not None:
        return active_override
    if request.run_span is not None and request.run_span.trace_context is not None:
        return request.run_span.trace_context
    tc = request.trace_context
    if tc is not None:
        if tc.traceparent:
            parsed = parse_traceparent(tc.traceparent, tracestate=tc.tracestate)
            if parsed is not None:
                return parsed
        if tc.trace_id and tc.parent_span_id and is_valid_trace_id(tc.trace_id) and is_valid_span_id(tc.parent_span_id):
            return W3CTraceContext(
                trace_id=tc.trace_id,
                span_id=tc.parent_span_id,
                tracestate=tc.tracestate,
            )
    return get_current_trace_context()


def redact_harness_event(event: HarnessEvent, redactor: SecretRedactor) -> HarnessEvent:
    """对规范化 `HarnessEvent.payload` 执行统一凭据脱敏（覆盖单 Run 临时 `ELLO_RUN_TOKEN`）。"""
    if not event.payload:
        return event
    safe_payload = redact_tool_output(event.event.value, event.payload, redactor=redactor)
    return event.model_copy(update={"payload": safe_payload})


def build_run_scoped_env(request: HarnessRunRequest) -> dict[str, str]:
    """构造单次 Run 的最小作用域环境变量集合（仅包含本地桥接与当前 Run 标识，不含宿主主密钥）。"""
    env: dict[str, str] = {
        "ELLO_RUN_ID": request.run_id,
        "ELLO_SESSION_ID": request.session_id,
        "ELLO_BOT_ID": request.bot_id,
    }
    if request.bridge_url:
        env["ELLO_BRIDGE_URL"] = request.bridge_url
    if request.run_token:
        env["ELLO_RUN_TOKEN"] = request.run_token
    if request.dispatch_id:
        env["ELLO_DISPATCH_ID"] = request.dispatch_id
    return env


@dataclass
class CredentialFilter:
    """运行环境变量凭据清洗器：严格剥离宿主主 Token 及模型/连接器密钥，仅允许受控单 Run 覆盖项。"""

    denied_names: frozenset[str] = DEFAULT_DENIED_ENV_NAMES
    denied_values: frozenset[str] = frozenset()
    allow_names: frozenset[str] | None = None
    min_value_length: int = 6

    def _collect_blocked_values(
        self,
        source_env: Mapping[str, str],
        denied_upper: set[str],
    ) -> set[str]:
        blocked = {v for v in self.denied_values if len(v) >= self.min_value_length}
        for key, value in source_env.items():
            if _is_denied_env_name(key.upper(), denied_upper) and len(value) >= self.min_value_length:
                blocked.add(value)
        return blocked

    def sanitize(
        self,
        source_env: Mapping[str, str],
        *,
        extra_pass: Sequence[str] = (),
        explicit_overrides: Mapping[str, str] | None = None,
    ) -> dict[str, str]:
        """构造清洗后的环境变量映射；剥离继承密钥后仅叠加受控显式覆盖项（严禁注入主密钥）。"""
        denied_upper = {name.upper() for name in self.denied_names}
        blocked_values = self._collect_blocked_values(source_env, denied_upper)

        if self.allow_names is not None:
            allowed_keys = set(self.allow_names) | set(extra_pass) | TRACE_ENV_NAMES
            candidates = {k: v for k, v in source_env.items() if k in allowed_keys}
        else:
            candidates = dict(source_env)

        sanitized: dict[str, str] = {}
        for key, value in candidates.items():
            if _is_denied_env_name(key.upper(), denied_upper):
                continue
            if value in blocked_values:
                logger.warning("已剥离与宿主凭据值重合的环境变量 {}", key)
                continue
            sanitized[key] = value

        if explicit_overrides:
            self._apply_overrides(sanitized, explicit_overrides, denied_upper, blocked_values)
        return sanitized

    def _apply_overrides(
        self,
        sanitized: dict[str, str],
        overrides: Mapping[str, str],
        _denied_upper: set[str],
        blocked_values: set[str],
    ) -> None:
        for key, value in overrides.items():
            upper = key.upper()
            if upper in _NEVER_OVERRIDE_ENV_NAMES:
                logger.warning("已拒绝通过覆盖项注入受保护宿主主密钥变量 {}", key)
                continue
            if value in blocked_values:
                logger.warning("已拒绝与宿主密钥值重合的覆盖变量 {}", key)
                continue
            sanitized[key] = value

    def build_redactor(
        self,
        base_redactor: SecretRedactor | None = None,
        *,
        extra_secrets: Sequence[str] = (),
    ) -> SecretRedactor:
        """结合静态脱敏器、动态已知凭据值与单次 Run 临时 Token 构造输出脱敏器。"""
        extras = [v for v in extra_secrets if len(v) >= self.min_value_length]
        if not self.denied_values and not extras and base_redactor is not None:
            return base_redactor
        existing: list[str] = []
        if base_redactor is not None and base_redactor.registry is not None:
            existing.extend(base_redactor.registry.get_secrets())
        existing.extend(v for v in self.denied_values if len(v) >= self.min_value_length)
        existing.extend(extras)
        return SecretRedactor(registry=InMemorySecretRegistry(existing))


__all__ = [
    "DEFAULT_DENIED_ENV_NAMES",
    "DEFAULT_HARNESS_CONCURRENCY",
    "DEFAULT_HARNESS_STAGGER_SECONDS",
    "HARNESS_IDS",
    "RUN_SCOPED_ENV_NAMES",
    "TRACE_ENV_NAMES",
    "AlertEvent",
    "AlertPriority",
    "AlertSink",
    "ApprovalBridge",
    "ApprovalDecision",
    "ApprovalKind",
    "ApprovalRequest",
    "AuthMode",
    "CircuitBreakerSnapshot",
    "ContextBreakdown",
    "ContextPrecision",
    "ContextSnapshot",
    "CredentialFilter",
    "ExecutionBoundary",
    "HandoffPack",
    "HandoffStrategy",
    "HardBlockedL3Error",
    "HarnessAdapter",
    "HarnessAuthRequiredError",
    "HarnessCapabilities",
    "HarnessCompactRequest",
    "HarnessCompactResult",
    "HarnessConcurrencyGate",
    "HarnessError",
    "HarnessErrorCode",
    "HarnessEvent",
    "HarnessEventSink",
    "HarnessForkRequest",
    "HarnessForkResult",
    "HarnessFullAccessForbiddenError",
    "HarnessId",
    "HarnessProbeResult",
    "HarnessProcessError",
    "HarnessQuotaExceededError",
    "HarnessRunHandle",
    "HarnessRunRequest",
    "HarnessRunResult",
    "ModelCapabilitySchema",
    "ModelUnavailableError",
    "PermissionMode",
    "RealtimeHubEventSink",
    "ReasoningEffort",
    "RunInput",
    "RunLifecycleState",
    "RunTerminalStatus",
    "SlashCommandSpec",
    "TosViolationError",
    "TraceContext",
    "UsageSnapshot",
    "build_run_scoped_env",
    "redact_harness_event",
    "render_run_inputs",
    "resolve_w3c_trace_context",
    "utc_now_iso",
]
