# pyright: strict
"""多 Harness 统一数据模型、事件结构与环境变量常量定义。"""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from dataclasses import dataclass, field
from datetime import UTC, datetime
from pathlib import Path
from typing import Any, Literal, cast

from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.services.realtime import HARNESS_IDS, HarnessId, SessionEventType
from ello.tracing.context import TRACEPARENT_ENV, TRACESTATE_ENV
from ello_agent.images import UserInput
from ello_agent.messages import InputImagePart, InputTextPart
from ello_agent.models.profile import ReasoningEffort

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
        "ELLO_RUN_AUTH_FILE",
        "ELLO_SESSION_ID",
        "ELLO_BOT_ID",
        "ELLO_RUN_ID",
        "ELLO_DISPATCH_ID",
        "ELLO_CHAT_SCRATCH_DIR",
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


def utc_now_iso() -> str:
    """返回精确到毫秒的 UTC ISO 8601 时间戳。"""
    return datetime.now(UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z")


def _empty_str_dict() -> dict[str, str]:
    return {}


def _empty_json_dict() -> dict[str, JsonValue]:
    return {}


def _format_image_summary(raw_url: str, *, staged_path: str | None = None) -> str:
    if staged_path:
        return f"[image: {staged_path}]"
    if raw_url.startswith("data:"):
        header, _, b64 = raw_url.partition(",")
        mime = header[len("data:") :].split(";", 1)[0] or "image/*"
        approx_bytes = max(1, (len(b64.strip()) * 3) // 4) if b64 else 0
        return f"[image: {mime}, ~{approx_bytes}B]"
    return f"[image] {raw_url}".strip()


def _render_content_part(part: object) -> str:
    if isinstance(part, InputTextPart):
        return part.text
    if isinstance(part, InputImagePart):
        return _format_image_summary(part.image_url)
    if isinstance(part, Mapping):
        part_map = cast(Mapping[str, Any], part)
        part_type = str(part_map.get("type", ""))
        if part_type in {"input_text", "text"}:
            return str(part_map.get("text", ""))
        if part_type == "input_image":
            staged = part_map.get("staged_path") or part_map.get("path")
            raw_url = str(part_map.get("image_url") or "")
            return _format_image_summary(raw_url, staged_path=str(staged) if staged else None)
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


class ContextBreakdown(BaseModel):
    """7 行双态上下文构成分解。"""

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
    """单次 Run 的精确整型累计用量。"""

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
    """单 Harness 运行时能力声明矩阵。"""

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
        """兼容命名别名：是否支持 Fast 模式。"""
        return self.fast

    @property
    def supports_ultracode(self) -> bool:
        """兼容命名别名：是否支持 Ultracode 模式。"""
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
    authenticated: bool | None = None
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
        """兼容命名别名：当前已安装的 CLI 版本号。"""
        return self.cli_version

    @property
    def slash_commands(self) -> tuple[SlashCommandSpec, ...]:
        """兼容命名别名：Provider 级斜杠命令表。"""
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
class HarnessToolsPolicy:
    """下发至四大 Harness 的单次 Run 工具开关与独立技能挂载点配置。"""

    web: bool = True
    browser: bool = True
    terminal: bool = True
    computer_use: bool = False
    skill_mount_root: Path | None = None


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


__all__ = [
    "DEFAULT_DENIED_ENV_NAMES",
    "DEFAULT_HARNESS_CONCURRENCY",
    "DEFAULT_HARNESS_STAGGER_SECONDS",
    "HARNESS_IDS",
    "RUN_SCOPED_ENV_NAMES",
    "TRACE_ENV_NAMES",
    "AlertEvent",
    "AlertPriority",
    "ApprovalDecision",
    "ApprovalKind",
    "ApprovalRequest",
    "AuthMode",
    "CircuitBreakerSnapshot",
    "ContextBreakdown",
    "ContextPrecision",
    "ContextSnapshot",
    "ExecutionBoundary",
    "HandoffPack",
    "HandoffStrategy",
    "HarnessCapabilities",
    "HarnessEvent",
    "HarnessId",
    "HarnessProbeResult",
    "HarnessToolsPolicy",
    "ModelCapabilitySchema",
    "PermissionMode",
    "ReasoningEffort",
    "RunInput",
    "RunLifecycleState",
    "RunTerminalStatus",
    "SlashCommandSpec",
    "TraceContext",
    "UsageSnapshot",
    "render_run_inputs",
    "utc_now_iso",
]
