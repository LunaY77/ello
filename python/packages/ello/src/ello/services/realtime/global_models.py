# pyright: strict
"""通道一全局增量事件总线的数据模型、实体集合与 SSE 信封定义。"""

from __future__ import annotations

from typing import Literal, Self

from pydantic import BaseModel, ConfigDict, Field, JsonValue, model_validator

from ._sse import format_sse_event
from .redaction import SecretRedactor

type DeltaOp = Literal["created", "updated", "deleted"]
type ResyncReason = Literal["cursor_evicted", "cursor_ahead", "invalid_cursor", "slow_consumer"]

KNOWN_GLOBAL_ENTITIES: frozenset[str] = frozenset(
    {
        "bot",
        "bot_group",
        "bot_group_message",
        "project",
        "worktree",
        "session",
        "run",
        "run_queue",
        "inbox",
        "swarm_task",
        "swarm_dispatch",
        "bot_message",
        "work_item",
        "workflow",
        "workflow_run",
        "connector",
        "outbox",
        "code_comment",
        "memory",
        "memory_tidy",
        "models",
        "harness",
        "fs",
        "git",
        "browser",
        "design",
        "host_bridge",
        "settings",
    }
)

RESERVED_V3_ENTITIES: frozenset[str] = frozenset({"kb", "canvas"})


class BrowserTabUpdatedPayload(BaseModel):
    """`browser.tab_updated` 全局事件载荷；强制使用 `browser_tab_id`。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    browser_tab_id: str = Field(min_length=1)
    session_id: str | None = None
    project_id: str | None = None
    profile_id: str | None = None
    url: str = ""
    title: str = ""
    host_kind: Literal["desktop", "headless"] = "desktop"
    is_pinned: bool = False
    control_owner: Literal["agent", "human"] | None = None
    control_epoch: int | None = None
    status: str | None = None


class DesignAnnotationsChangedPayload(BaseModel):
    """`design.annotations_changed` 全局事件载荷，用于多端同步未发送批注。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    session_id: str = Field(min_length=1)
    browser_tab_id: str | None = None
    annotation_ids: tuple[str, ...] = ()
    draft_count: int = Field(default=0, ge=0)


class SwarmTaskUpdatedPayload(BaseModel):
    """`swarm.task_updated` 全局事件载荷（任务状态、权威 `active_dispatch_id` 与产出摘要）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    task_id: str = Field(min_length=1)
    swarm_id: str = Field(min_length=1)
    coordinator_session_id: str = Field(min_length=1)
    origin_bot_id: str | None = None
    origin_bot_handle: str | None = None
    title: str = Field(min_length=1)
    status: str = Field(min_length=1)
    active_dispatch_id: str | None = None
    assigned_bot_id: str | None = None
    assigned_bot_handle: str | None = None
    assigned_session_id: str | None = None
    worktree_id: str | None = None
    worktree_branch: str | None = None
    result: dict[str, JsonValue] | None = None
    revision: int = Field(default=1, ge=1)


class SwarmDispatchUpdatedPayload(BaseModel):
    """`swarm.dispatch_updated` 全局事件载荷（派发尝试与 Fencing 状态变更）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    dispatch_id: str = Field(min_length=1)
    task_id: str = Field(min_length=1)
    swarm_id: str = Field(min_length=1)
    run_id: str | None = None
    session_id: str = Field(min_length=1)
    bot_id: str = Field(min_length=1)
    attempt: int = Field(ge=1)
    status: str = Field(min_length=1)


class BotMessageEventPayload(BaseModel):
    """`bot.message_created` 与 `bot.message_consumed` 全局事件载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    message_id: str = Field(min_length=1)
    swarm_id: str = Field(min_length=1)
    from_bot_id: str = Field(min_length=1)
    from_session_id: str | None = None
    to_bot_id: str = Field(min_length=1)
    to_session_id: str | None = None
    thread_id: str | None = None
    reply_to_msg_id: str | None = None
    kind: str = Field(min_length=1)
    status: str = Field(min_length=1)
    dispatch_id: str | None = None
    payload: dict[str, JsonValue] = Field(default_factory=dict)


class GlobalDeltaEvent(BaseModel):
    """全局控制面增量事件信封；`entity` 为开放字符串，原生放行全域及扩展实体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    seq: int = Field(ge=1)
    event: str = Field(default="entity.changed", min_length=1)
    entity: str = Field(min_length=1)
    entity_id: str = Field(min_length=1)
    op: DeltaOp
    revision: int | None = Field(default=None, ge=0)
    payload: dict[str, JsonValue] = Field(default_factory=dict)
    scope: dict[str, str] = Field(default_factory=dict)
    at: str = Field(min_length=1)

    @model_validator(mode="after")
    def _enforce_browser_tab_id_contract(self) -> Self:
        is_browser_or_design = (
            self.entity in ("browser", "design")
            or self.event.startswith("browser.")
            or self.event.startswith("design.")
        )
        if is_browser_or_design and "browser_page_id" in self.payload:
            raise ValueError("Use 'browser_tab_id' instead of forbidden 'browser_page_id' (decision A2)")
        if self.event == "browser.tab_updated":
            tab_id = self.payload.get("browser_tab_id")
            if not isinstance(tab_id, str) or not tab_id.strip():
                raise ValueError("browser.tab_updated payload requires non-empty 'browser_tab_id'")
        return self

    def to_sse(self, *, redactor: SecretRedactor | None = None) -> str:
        """编码为标准 SSE 线格式（含 `id:`、`event:`、`data:`），支持可选脱敏。"""
        data: dict[str, JsonValue] = self.model_dump(mode="json")
        return format_sse_event(self.event, data, event_id=self.seq, redactor=redactor)


class ResyncRequiredEvent(BaseModel):
    """当客户端游标落后于环形窗口、超前、非法或消费过慢时下发的重同步指令。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    event: Literal["resync_required"] = "resync_required"
    reason: ResyncReason
    requested_seq: int | None = None
    oldest_available_seq: int | None = None
    latest_seq: int = Field(ge=0)
    at: str = Field(min_length=1)

    def to_sse(self, *, redactor: SecretRedactor | None = None) -> str:
        """编码为 `event: resync_required` SSE 帧（不携带 `id:` 以避免误推进游标）。"""
        data: dict[str, JsonValue] = self.model_dump(mode="json")
        return format_sse_event(self.event, data, redactor=redactor)


type GlobalStreamItem = GlobalDeltaEvent | ResyncRequiredEvent


def build_browser_tab_scope(
    payload: BrowserTabUpdatedPayload,
    scope: dict[str, str],
) -> dict[str, str]:
    """合并 `browser.tab_updated` 的 session/project 作用域标签。"""
    if payload.session_id and "session_id" not in scope:
        scope["session_id"] = payload.session_id
    if payload.project_id and "project_id" not in scope:
        scope["project_id"] = payload.project_id
    return scope


def build_swarm_task_scope(
    payload: SwarmTaskUpdatedPayload,
    scope: dict[str, str],
) -> dict[str, str]:
    """合并 `swarm.task_updated` 的 swarm/bot/session 作用域标签。"""
    scope.setdefault("swarm_id", payload.swarm_id)
    if payload.assigned_bot_id:
        scope.setdefault("bot_id", payload.assigned_bot_id)
    if payload.assigned_session_id:
        scope.setdefault("session_id", payload.assigned_session_id)
    return scope


def build_swarm_dispatch_scope(
    payload: SwarmDispatchUpdatedPayload,
    scope: dict[str, str],
) -> dict[str, str]:
    """合并 `swarm.dispatch_updated` 的 swarm/bot/session 作用域标签。"""
    scope.setdefault("swarm_id", payload.swarm_id)
    scope.setdefault("bot_id", payload.bot_id)
    scope.setdefault("session_id", payload.session_id)
    return scope


def build_bot_message_scope(
    payload: BotMessageEventPayload,
    scope: dict[str, str],
) -> dict[str, str]:
    """合并 `bot.message_*` 的 swarm/bot/session 作用域标签。"""
    scope.setdefault("swarm_id", payload.swarm_id)
    scope.setdefault("bot_id", payload.to_bot_id)
    if payload.to_session_id:
        scope.setdefault("session_id", payload.to_session_id)
    return scope
