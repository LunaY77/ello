# pyright: strict
"""通道二单会话多类型 SSE 总线的事件枚举、载荷模型与信封定义。"""

from __future__ import annotations

from enum import StrEnum, unique
from typing import Literal, Self

from pydantic import BaseModel, ConfigDict, Field, JsonValue, model_validator

from ._sse import format_sse_event
from .redaction import SecretRedactor

type HarnessId = Literal["native", "claude", "codex", "agy"]
type SessionResyncReason = Literal["cursor_evicted", "cursor_ahead", "invalid_cursor"]

HARNESS_IDS: frozenset[str] = frozenset({"native", "claude", "codex", "agy"})


@unique
class SessionEventType(StrEnum):
    """单会话复用 SSE 流规范事件类型（覆盖 native/claude/codex/agy 四大 Harness）。"""

    RUN_STATE = "run.state"
    TEXT_DELTA = "text.delta"
    THINKING_DELTA = "thinking.delta"
    TOOL_STARTED = "tool.started"
    TOOL_DELTA = "tool.delta"
    TOOL_FINISHED = "tool.finished"
    APPROVAL_REQUESTED = "approval.requested"
    APPROVAL_RESOLVED = "approval.resolved"
    CONTEXT_UPDATED = "context.updated"
    SUBAGENT_STARTED = "subagent.started"
    SUBAGENT_PROGRESS = "subagent.progress"
    SUBAGENT_COMPLETED = "subagent.completed"
    QUEUE_UPDATED = "queue.updated"
    BROWSER_AGENT_CURSOR = "browser.agent_cursor"
    BROWSER_HANDOFF_REQUIRED = "browser.handoff_required"
    WORKBENCH_COMMAND = "workbench.command"
    SUGGESTION_GENERATED = "suggestion.generated"
    SYSTEM_NOTICE = "system.notice"
    ERROR = "error"


class BrowserAgentCursorPayload(BaseModel):
    """`browser.agent_cursor` 单会话事件载荷，驱动右侧栏虚拟光标与动作指示。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    browser_tab_id: str = Field(min_length=1)
    x: float
    y: float
    action: str = Field(default="move", min_length=1)
    label: str | None = None


class BrowserHandoffRequiredPayload(BaseModel):
    """`browser.handoff_required` 单会话事件载荷；强制使用 `browser_tab_id`。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    browser_tab_id: str = Field(min_length=1)
    reason: Literal["passkey", "captcha", "login", "payment", "permission", "other"]
    origin: str = Field(min_length=1)
    inbox_item_id: str | None = None
    message: str | None = None


class SessionStreamEvent(BaseModel):
    """四大 Harness 统一结构化单会话事件信封。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    seq: int = Field(ge=1)
    event: SessionEventType
    session_id: str = Field(min_length=1)
    harness: HarnessId
    run_id: str | None = None
    payload: dict[str, JsonValue] = Field(default_factory=dict)
    at: str = Field(min_length=1)

    @model_validator(mode="after")
    def _enforce_browser_tab_id_contract(self) -> Self:
        if self.event in (SessionEventType.BROWSER_AGENT_CURSOR, SessionEventType.BROWSER_HANDOFF_REQUIRED):
            if "browser_page_id" in self.payload:
                raise ValueError("Use 'browser_tab_id' instead of forbidden 'browser_page_id' (decision A2)")
            tab_id = self.payload.get("browser_tab_id")
            if not isinstance(tab_id, str) or not tab_id.strip():
                raise ValueError(f"{self.event.value} payload requires non-empty 'browser_tab_id'")
        return self

    def to_sse(self, *, redactor: SecretRedactor | None = None) -> str:
        """编码为标准 SSE 线格式（`id:`、`event:`、`data:`），支持可选脱敏。"""
        data: dict[str, JsonValue] = self.model_dump(mode="json")
        return format_sse_event(self.event.value, data, event_id=self.seq, redactor=redactor)


class SessionResyncEvent(BaseModel):
    """单会话续传游标超出 512 帧重放窗口或非法时下发的重同步事件。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    event: Literal["resync_required"] = "resync_required"
    session_id: str = Field(min_length=1)
    reason: SessionResyncReason
    requested_seq: int | None = None
    oldest_available_seq: int | None = None
    latest_seq: int = Field(ge=0)
    at: str = Field(min_length=1)

    def to_sse(self, *, redactor: SecretRedactor | None = None) -> str:
        """编码为 `event: resync_required` SSE 帧。"""
        data: dict[str, JsonValue] = self.model_dump(mode="json")
        return format_sse_event(self.event, data, redactor=redactor)


type SessionStreamItem = SessionStreamEvent | SessionResyncEvent
