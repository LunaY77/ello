# pyright: strict
"""受控浏览器与 Desktop HostBridge HTTP DTO（`/v1/hosts`、`/v1/browser/*`）。"""

from __future__ import annotations

from typing import Literal

from pydantic import BaseModel, ConfigDict, Field, JsonValue, model_validator

from ello.models.enums import (
    BotPermissionMode,
    BrowserHostKind,
    BrowserProfileScope,
    SessionPermissionMode,
)
from ello.services.browser import (
    BrowserActionKind,
    BrowserActionRequest,
    BrowserActionResult,
    BrowserBatchRequest,
    BrowserBatchResult,
    BrowserExecutionContext,
    BrowserProfileView,
    BrowserSnapshotResult,
    BrowserTabView,
    CursorPosition,
    reject_browser_page_id,
)
from ello.services.host_bridge import DesktopHostInfo
from ello.services.inbox import InboxDecidedVia
from ello.services.permissions import PermissionPolicy
from ello.services.realtime.session_bus import HarnessId
from ello_agent.secrets import SecretRef


class CreateBrowserProfileRequest(BaseModel):
    """创建浏览器隔离 Profile 的请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    name: str = Field(min_length=1, max_length=128)
    scope_kind: BrowserProfileScope = "global"
    owner_id: str | None = None
    partition_key: str | None = Field(default=None, min_length=1)
    profile_id: str | None = Field(default=None, min_length=1)


class BrowserProfileListResponse(BaseModel):
    """浏览器 Profile 列表响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[BrowserProfileView]


class CreateBrowserTabRequest(BaseModel):
    """创建浏览器标签页的请求体（强制 `browser_tab_id`、拒绝 `browser_page_id`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    profile_id: str = Field(min_length=1)
    session_id: str | None = None
    project_id: str | None = None
    url: str = Field(default="about:blank", min_length=1)
    title: str = ""
    is_pinned: bool = False
    opened_by: str = Field(default="user", min_length=1)
    computer_target: str | None = None
    is_background_workflow: bool = False
    preferred_host_id: str | None = None

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)


class PatchBrowserTabRequest(BaseModel):
    """更新浏览器标签页元数据的严格请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    url: str | None = Field(default=None, min_length=1)
    title: str | None = None
    host_kind: BrowserHostKind | None = None
    is_pinned: bool | None = None

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)


class BrowserTabListResponse(BaseModel):
    """浏览器标签页列表响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[BrowserTabView]


class TabActionHttpRequest(BaseModel):
    """执行单步浏览器动作的 HTTP 入参（支持权限上下文与 `SecretRef`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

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
    bot_id: str = Field(default="bot_system", min_length=1)
    session_id: str | None = None
    run_id: str | None = None
    session_permission_mode: SessionPermissionMode = "accept_edits"
    bot_permission_mode: BotPermissionMode = "inherit"
    allow_full_access: bool = False
    computer_target: str | None = None
    is_background_workflow: bool = False
    preferred_host_id: str | None = None
    harness: HarnessId = "native"
    actor: str = Field(default="user", min_length=1)

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)

    def to_domain(self) -> tuple[BrowserActionRequest, BrowserExecutionContext]:
        """转换为领域 `BrowserActionRequest` 与 `BrowserExecutionContext`。"""
        req = BrowserActionRequest(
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
        ctx = BrowserExecutionContext(
            bot_id=self.bot_id,
            session_id=self.session_id,
            run_id=self.run_id,
            session_permission_mode=self.session_permission_mode,
            bot_permission_mode=self.bot_permission_mode,
            permission_policy=PermissionPolicy(allow_full_access=self.allow_full_access),
            computer_target=self.computer_target,
            is_background_workflow=self.is_background_workflow,
            preferred_host_id=self.preferred_host_id,
            harness=self.harness,
            actor=self.actor,
        )
        return req, ctx


class TabBatchHttpRequest(BaseModel):
    """执行 `browser_batch` 多步合批动作的 HTTP 入参。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    steps: tuple[BrowserActionRequest, ...] = Field(min_length=1, max_length=50)
    bail: bool = True
    expect_url: str | None = None
    bot_id: str = Field(default="bot_system", min_length=1)
    session_id: str | None = None
    run_id: str | None = None
    session_permission_mode: SessionPermissionMode = "accept_edits"
    bot_permission_mode: BotPermissionMode = "inherit"
    allow_full_access: bool = False
    computer_target: str | None = None
    is_background_workflow: bool = False
    preferred_host_id: str | None = None
    harness: HarnessId = "native"
    actor: str = Field(default="user", min_length=1)

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)

    def to_domain(self) -> tuple[BrowserBatchRequest, BrowserExecutionContext]:
        """转换为领域 `BrowserBatchRequest` 与 `BrowserExecutionContext`。"""
        req = BrowserBatchRequest(steps=self.steps, bail=self.bail, expect_url=self.expect_url)
        ctx = BrowserExecutionContext(
            bot_id=self.bot_id,
            session_id=self.session_id,
            run_id=self.run_id,
            session_permission_mode=self.session_permission_mode,
            bot_permission_mode=self.bot_permission_mode,
            permission_policy=PermissionPolicy(allow_full_access=self.allow_full_access),
            computer_target=self.computer_target,
            is_background_workflow=self.is_background_workflow,
            preferred_host_id=self.preferred_host_id,
            harness=self.harness,
            actor=self.actor,
        )
        return req, ctx


class HandoffResumeRequest(BaseModel):
    """人工完成接管后恢复标签页的请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    action: Literal["completed", "cancel"] = "completed"
    note: str | None = None
    expected_args_hash: str | None = Field(default=None, min_length=1)
    decided_via: InboxDecidedVia = "app"


class HandoffResumeResponse(BaseModel):
    """人工接管恢复后的响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    tab: BrowserTabView
    resolved_inbox_item_id: str | None = None


class HandoffTakeoverRequest(BaseModel):
    """人类主动原子抢占浏览器标签页控制权的请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    reason: str | None = Field(default=None, max_length=200)
    note: str | None = Field(default=None, max_length=1000)


class HandoffTakeoverResponse(BaseModel):
    """人类主动抢占浏览器标签页控制权后的响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    tab: BrowserTabView


class HostListResponse(BaseModel):
    """在线桌面宿主列表响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[DesktopHostInfo]


__all__ = [
    "BrowserActionResult",
    "BrowserBatchResult",
    "BrowserProfileListResponse",
    "BrowserProfileScope",
    "BrowserProfileView",
    "BrowserSnapshotResult",
    "BrowserTabListResponse",
    "BrowserTabView",
    "CreateBrowserProfileRequest",
    "CreateBrowserTabRequest",
    "HandoffResumeRequest",
    "HandoffResumeResponse",
    "HandoffTakeoverRequest",
    "HandoffTakeoverResponse",
    "HostListResponse",
    "PatchBrowserTabRequest",
    "SessionPermissionMode",
    "TabActionHttpRequest",
    "TabBatchHttpRequest",
]
