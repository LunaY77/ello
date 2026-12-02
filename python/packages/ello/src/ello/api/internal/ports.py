# pyright: strict
"""Internal Agent Bridge 解耦端口协议（零反向依赖 `scheduler.py` 与具体服务实现）。"""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from typing import Literal, Protocol

from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.browser.models import (
    BrowserActionRequest,
    BrowserActionResult,
    BrowserBatchRequest,
    BrowserBatchResult,
    BrowserExecutionContext,
    BrowserSnapshotResult,
    BrowserTabView,
)

type MemoryScope = Literal["bot", "project", "personal"]
type AskResolutionStatus = Literal["resolved", "timeout", "cancelled"]


class AskCreatedItem(BaseModel):
    """创建 `choice` 类型 `InboxItem` 后的回执信息。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    inbox_item_id: str = Field(min_length=1)
    session_id: str = Field(min_length=1)
    run_id: str = Field(min_length=1)
    question: str = Field(min_length=1)
    options: tuple[str, ...] = ()
    recommended: str | None = None


class AskResolution(BaseModel):
    """等待用户 `choice` 决策后的结构化结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    inbox_item_id: str = Field(min_length=1)
    status: AskResolutionStatus
    approved: bool = False
    choice: str | None = None
    note: str | None = None


class InternalMemoryPort(Protocol):
    """记忆检索/读取/写入内部桥接协议（保留 `scope=bot|project|personal` v3 留口）。"""

    async def search(
        self,
        *,
        bot_id: str,
        project_id: str | None,
        query: str,
        limit: int,
        scope: MemoryScope = "bot",
    ) -> Sequence[Mapping[str, JsonValue]]:
        """按作用域检索记忆条目。"""
        ...

    async def read(
        self,
        *,
        bot_id: str,
        project_id: str | None,
        topic: str,
        scope: MemoryScope = "bot",
    ) -> Mapping[str, JsonValue]:
        """按作用域读取单个记忆主题及当前 revision。"""
        ...

    async def write(
        self,
        *,
        bot_id: str,
        project_id: str | None,
        topic: str,
        content: str,
        expected_revision: str | None = None,
        scope: MemoryScope = "bot",
    ) -> Mapping[str, JsonValue]:
        """按作用域写入记忆主题（支持 `expected_revision` 乐观锁）。"""
        ...


class AskInboxPort(Protocol):
    """`POST /internal/v1/ask` 依赖的 `choice` 类型 Inbox 桥接协议。"""

    async def create_choice_item(
        self,
        *,
        session_id: str,
        bot_id: str,
        run_id: str,
        question: str,
        options: Sequence[str],
        recommended: str | None = None,
        note: str | None = None,
        dispatch_id: str | None = None,
    ) -> AskCreatedItem:
        """创建一条 `choice` 类型 `InboxItem`。"""
        ...

    async def wait_for_resolution(
        self,
        inbox_item_id: str,
        *,
        timeout_seconds: float | None = None,
    ) -> AskResolution:
        """异步阻塞等待该 `choice` 条目的用户决议或超时。"""
        ...


class SlotReleaser(Protocol):
    """`ask --wait` 阻塞期间自动释放并重获 LLM 并发槽的解耦回调协议。"""

    async def release_llm_slot(
        self,
        *,
        run_id: str,
        session_id: str,
        bot_id: str,
        inbox_item_id: str,
    ) -> None:
        """在挂起等待用户决策前释放当前 Run 占用的 LLM 并发槽。"""
        ...

    async def reacquire_llm_slot(
        self,
        *,
        run_id: str,
        session_id: str,
        bot_id: str,
        inbox_item_id: str,
    ) -> None:
        """在决策完成、超时或取消后重新获取 LLM 并发槽。"""
        ...


class InternalBrowserPort(Protocol):
    """对接 W4-1 `ello.browser.BrowserService` 的解耦协议（结构化兼容 `BrowserService`）。"""

    async def list_tabs(
        self,
        *,
        session_id: str | None = None,
        project_id: str | None = None,
    ) -> list[BrowserTabView]:
        """列举会话或项目关联的浏览器标签页。"""
        ...

    async def create_tab(
        self,
        *,
        profile_id: str,
        session_id: str | None = None,
        project_id: str | None = None,
        url: str = "about:blank",
        title: str = "",
        is_pinned: bool = False,
        opened_by: str = "user",
        computer_target: str | None = None,
        is_background_workflow: bool = False,
        preferred_host_id: str | None = None,
    ) -> BrowserTabView:
        """打开新浏览器标签页并登记 `PageLedger`。"""
        ...

    async def capture_snapshot(
        self,
        browser_tab_id: str,
        *,
        delta: bool = True,
        interactive_only: bool = True,
        compact: bool = True,
        selector: str | None = None,
        ctx: BrowserExecutionContext | None = None,
    ) -> BrowserSnapshotResult:
        """采集标签页 DOM/无障碍增量快照。"""
        ...

    async def execute_action(
        self,
        browser_tab_id: str,
        req: BrowserActionRequest,
        *,
        ctx: BrowserExecutionContext | None = None,
    ) -> BrowserActionResult:
        """执行单步浏览器动作（受权限引擎与脱敏守卫保护）。"""
        ...

    async def execute_batch(
        self,
        browser_tab_id: str,
        batch_req: BrowserBatchRequest,
        *,
        ctx: BrowserExecutionContext | None = None,
    ) -> BrowserBatchResult:
        """执行多步合批浏览器动作。"""
        ...

    async def close_tab(
        self,
        browser_tab_id: str,
        *,
        actor: str = "user",
        force: bool = False,
    ) -> None:
        """受 `PageLedger` 归属守卫保护地关闭标签页。"""
        ...

    async def resume_handoff(
        self,
        browser_tab_id: str,
        *,
        action: str = "completed",
        note: str | None = None,
        expected_args_hash: str | None = None,
        decided_via: str = "app",
    ) -> tuple[BrowserTabView, str | None]:
        """在人工完成接管验证后恢复标签页。"""
        ...


__all__ = [
    "AskCreatedItem",
    "AskInboxPort",
    "AskResolution",
    "AskResolutionStatus",
    "InternalBrowserPort",
    "InternalMemoryPort",
    "MemoryScope",
    "SlotReleaser",
]
