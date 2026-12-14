# pyright: strict
"""Internal Agent Bridge 请求/响应强类型 Pydantic 模型与统一错误信封。"""

from __future__ import annotations

from typing import Literal, Self

from pydantic import BaseModel, ConfigDict, Field, JsonValue, model_validator

from ello.services.browser.models import (
    BrowserActionKind,
    BrowserActionRequest,
    CursorPosition,
    reject_browser_page_id,
    validate_browser_tab_id,
)
from ello_agent.secrets import SecretRef

from .ports import AskResolutionStatus, MemoryScope

type InternalBrowserActionRoute = Literal[
    "tabs",
    "open",
    "snapshot",
    "action",
    "batch",
    "close",
    "handoff_resume",
    "devtools_config",
]


class InternalErrorResponse(BaseModel):
    """Internal Agent Bridge 统一结构化错误响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: Literal[False] = False
    error_code: str = Field(min_length=1)
    message: str = Field(min_length=1)
    retryable: bool = False
    details: dict[str, JsonValue] = Field(default_factory=dict)


# ==================== Memory ====================


class InternalMemorySearchRequest(BaseModel):
    """`POST /internal/v1/memory/search` 请求体（保留 `scope=bot|project|personal`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    query: str = Field(min_length=1, max_length=2000)
    limit: int = Field(default=10, ge=1, le=50)
    scope: MemoryScope = "bot"


class InternalMemorySearchResponse(BaseModel):
    """`POST /internal/v1/memory/search` 响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: Literal[True] = True
    scope: MemoryScope
    items: list[dict[str, JsonValue]]


class InternalMemoryReadRequest(BaseModel):
    """`POST /internal/v1/memory/read` 请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    topic: str = Field(min_length=1, max_length=256)
    scope: MemoryScope = "bot"


class InternalMemoryReadResponse(BaseModel):
    """`POST /internal/v1/memory/read` 响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: Literal[True] = True
    scope: MemoryScope
    topic: str
    data: dict[str, JsonValue]


class InternalMemoryWriteRequest(BaseModel):
    """`POST /internal/v1/memory/write` 请求体（支持 `expected_revision` 乐观锁）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    topic: str = Field(min_length=1, max_length=256)
    content: str
    expected_revision: str | None = Field(default=None, min_length=1)
    scope: MemoryScope = "bot"


class InternalMemoryWriteResponse(BaseModel):
    """`POST /internal/v1/memory/write` 响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: Literal[True] = True
    scope: MemoryScope
    topic: str
    data: dict[str, JsonValue]


# ==================== Ask / Inbox Choice ====================


class InternalAskRequest(BaseModel):
    """`POST /internal/v1/ask` 请求体：创建 `choice` 类型 `InboxItem` 并支持可选阻塞等待。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    question: str = Field(min_length=1, max_length=4000)
    options: tuple[str, ...] = Field(default=(), max_length=16)
    recommended: str | None = Field(default=None, min_length=1)
    note: str | None = None
    wait: bool = False
    timeout_seconds: float | None = Field(default=None, gt=0, le=3600)

    @model_validator(mode="after")
    def _validate_options(self) -> Self:
        cleaned = [opt.strip() for opt in self.options]
        if any(not opt for opt in cleaned):
            raise ValueError("options must not contain empty strings.")
        if self.recommended is not None and self.options and self.recommended not in self.options:
            raise ValueError("recommended must match one of the provided options.")
        return self


class InternalAskResponse(BaseModel):
    """`POST /internal/v1/ask` 响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: Literal[True] = True
    inbox_item_id: str = Field(min_length=1)
    status: Literal["pending"] | AskResolutionStatus
    approved: bool | None = None
    choice: str | None = None
    note: str | None = None


# ==================== Browser ====================


class InternalBrowserTabsRequest(BaseModel):
    """`POST /internal/v1/browser/tabs` 请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    session_id: str | None = None
    project_id: str | None = None

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)


class InternalBrowserOpenRequest(BaseModel):
    """`POST /internal/v1/browser/open` 请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    profile_id: str = Field(min_length=1)
    url: str = Field(default="about:blank", min_length=1)
    title: str = ""
    is_pinned: bool = False
    computer_target: str | None = None
    is_background_workflow: bool = False
    preferred_host_id: str | None = None

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)


class InternalBrowserSnapshotRequest(BaseModel):
    """`POST /internal/v1/browser/snapshot` 请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    browser_tab_id: str = Field(min_length=1)
    delta: bool = True
    interactive_only: bool = True
    compact: bool = True
    selector: str | None = None
    computer_target: str | None = None
    is_background_workflow: bool = False
    preferred_host_id: str | None = None

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)

    @model_validator(mode="after")
    def _check_tab_id(self) -> Self:
        validate_browser_tab_id(self.browser_tab_id)
        return self


class InternalBrowserActionRequest(BaseModel):
    """`POST /internal/v1/browser/action` 请求体（统一 `browser_tab_id` 与 `SecretRef`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    browser_tab_id: str = Field(min_length=1)
    action: BrowserActionKind
    url: str | None = None
    selector: str | None = None
    ref: str | None = None
    value: str | None = None
    secret_ref: SecretRef | None = None
    key: str | None = None
    expect_url: str | None = None
    delta: bool = True
    interactive_only: bool = True
    compact: bool = True
    timeout_ms: int = Field(default=15_000, ge=100, le=120_000)
    cursor: CursorPosition | None = None
    extra_args: dict[str, JsonValue] = Field(default_factory=dict)
    computer_target: str | None = None
    is_background_workflow: bool = False
    preferred_host_id: str | None = None

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)

    @model_validator(mode="after")
    def _check_tab_id(self) -> Self:
        validate_browser_tab_id(self.browser_tab_id)
        if self.secret_ref is not None and self.value is not None:
            raise ValueError("Cannot specify both plaintext 'value' and 'secret_ref' in the same action.")
        if self.secret_ref is not None and self.action not in {"fill", "type"}:
            raise ValueError("'secret_ref' is only permitted for 'fill' or 'type' actions.")
        if self.action == "goto" and (not self.url or not self.url.strip()):
            raise ValueError("'goto' action requires non-empty 'url'.")
        return self

    def to_domain_action(self) -> BrowserActionRequest:
        """转换为 `ello.services.browser.BrowserActionRequest`（触发领域参数校验）。"""
        return BrowserActionRequest(
            action=self.action,
            url=self.url,
            selector=self.selector,
            ref=self.ref,
            value=self.value,
            secret_ref=self.secret_ref,
            key=self.key,
            expect_url=self.expect_url,
            delta=self.delta,
            interactive_only=self.interactive_only,
            compact=self.compact,
            timeout_ms=self.timeout_ms,
            cursor=self.cursor,
            extra_args=self.extra_args,
        )


class InternalBrowserBatchRequest(BaseModel):
    """`POST /internal/v1/browser/batch` 请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    browser_tab_id: str = Field(min_length=1)
    steps: tuple[BrowserActionRequest, ...] = Field(min_length=1, max_length=50)
    bail: bool = True
    expect_url: str | None = None
    computer_target: str | None = None
    is_background_workflow: bool = False
    preferred_host_id: str | None = None

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)

    @model_validator(mode="after")
    def _check_tab_id(self) -> Self:
        validate_browser_tab_id(self.browser_tab_id)
        return self


class InternalBrowserCloseRequest(BaseModel):
    """`POST /internal/v1/browser/close` 请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    browser_tab_id: str = Field(min_length=1)
    force: bool = False

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)

    @model_validator(mode="after")
    def _check_tab_id(self) -> Self:
        validate_browser_tab_id(self.browser_tab_id)
        return self


class InternalBrowserHandoffResumeRequest(BaseModel):
    """`POST /internal/v1/browser/handoff_resume` 请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    browser_tab_id: str = Field(min_length=1)
    action: Literal["completed", "cancel"] = "completed"
    note: str | None = None
    expected_args_hash: str | None = Field(default=None, min_length=1)
    decided_via: str = Field(default="agent_cli", min_length=1)

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)

    @model_validator(mode="after")
    def _check_tab_id(self) -> Self:
        validate_browser_tab_id(self.browser_tab_id)
        return self


class InternalBrowserDevToolsConfigRequest(BaseModel):
    """`POST /internal/v1/browser/devtools_config` 请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    browser_tab_id: str = Field(min_length=1)
    preferred_host_id: str | None = None
    server_name: str = Field(default="chrome-devtools", min_length=1, max_length=64)

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)

    @model_validator(mode="after")
    def _check_tab_id(self) -> Self:
        validate_browser_tab_id(self.browser_tab_id)
        return self


class InternalBrowserResponse(BaseModel):
    """`POST /internal/v1/browser/{action}` 统一脱敏响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: Literal[True] = True
    action: InternalBrowserActionRoute
    data: JsonValue


__all__ = [
    "InternalAskRequest",
    "InternalAskResponse",
    "InternalBrowserActionRequest",
    "InternalBrowserActionRoute",
    "InternalBrowserBatchRequest",
    "InternalBrowserCloseRequest",
    "InternalBrowserDevToolsConfigRequest",
    "InternalBrowserHandoffResumeRequest",
    "InternalBrowserOpenRequest",
    "InternalBrowserResponse",
    "InternalBrowserSnapshotRequest",
    "InternalBrowserTabsRequest",
    "InternalErrorResponse",
    "InternalMemoryReadRequest",
    "InternalMemoryReadResponse",
    "InternalMemorySearchRequest",
    "InternalMemorySearchResponse",
    "InternalMemoryWriteRequest",
    "InternalMemoryWriteResponse",
]
