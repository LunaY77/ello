# pyright: strict
"""NativeHarness 进程内强类型控制面工具（免 bash / 免 HTTP 回环直调 Swarm、Mailbox、Items）。"""

from __future__ import annotations

from collections.abc import Awaitable, Callable, Mapping
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from pydantic import BaseModel, Field

from ello_agent.errors import ToolError
from ello_agent.tools import AnyTool, Tool, ToolContext, ToolDisplay

type AsyncControlCall = Callable[[dict[str, Any], ToolContext], Awaitable[dict[str, Any]]]


@dataclass(frozen=True)
class NativeControlPlanePorts:
    """进程内控制面直连回调集合；由 NativeHarness 宿主可选注入，零反向依赖 assembly 层。"""

    swarm_dispatch: AsyncControlCall | None = None
    swarm_status: AsyncControlCall | None = None
    mail_ask: AsyncControlCall | None = None
    item_read: AsyncControlCall | None = None
    item_create: AsyncControlCall | None = None
    item_update: AsyncControlCall | None = None
    item_comment: AsyncControlCall | None = None


class SwarmDispatchArgs(BaseModel):
    """swarm_dispatch 参数：派发跨 Worktree / 跨角色子任务。"""

    target_bot: str = Field(min_length=1, description="Target bot name or bot_id to execute the dispatched work")
    title: str = Field(min_length=1, description="Short imperative title for the dispatched task")
    prompt: str = Field(min_length=1, description="Complete self-contained specification and done criteria")
    worktree_mode: str = Field(default="new-child", description="Worktree isolation mode (e.g. new-child, inherit)")
    item_id: str | None = Field(default=None, description="Optional parent work item id to link")


class SwarmDispatchOutput(BaseModel):
    """swarm_dispatch 回执。"""

    dispatch_id: str
    status: str
    summary: str = ""


class SwarmStatusArgs(BaseModel):
    """swarm_status 参数：查询派发任务或 Swarm 当前状态。"""

    dispatch_id: str | None = Field(default=None, description="Specific dispatch id; omit to list active dispatches")


class SwarmStatusOutput(BaseModel):
    """swarm_status 回执。"""

    status: str
    details: dict[str, Any] = Field(default_factory=dict)


class MailAskArgs(BaseModel):
    """mail_ask 参数：向其他 Bot 或负责人发送问题/交接消息。"""

    to: str = Field(min_length=1, description="Recipient bot name or bot_id")
    subject: str = Field(min_length=1, description="Message subject line")
    body: str = Field(min_length=1, description="Message body")
    kind: str = Field(default="question", description="Message kind: question or handoff")


class MailAskOutput(BaseModel):
    """mail_ask 回执。"""

    message_id: str
    status: str


class ItemReadArgs(BaseModel):
    """item_read 参数：读取工作项详情与评论。"""

    item_id: str = Field(min_length=1, description="Work item identifier")


class ItemReadOutput(BaseModel):
    """item_read 回执。"""

    item_id: str
    title: str
    status: str
    details: dict[str, Any] = Field(default_factory=dict)


class ItemCreateArgs(BaseModel):
    """item_create 参数：创建新工作项（支持按 Bot ID 或名称显式指派 `owner`）。"""

    title: str = Field(min_length=1, description="Short imperative work item title")
    description: str = Field(default="", description="Detailed background or scope")
    done_means: str = Field(default="", description="Clear acceptance criteria for completion")
    owner: str | None = Field(default=None, description="Owner bot name or bot_id; defaults to caller bot")
    parent_item_id: str | None = Field(default=None, description="Optional parent work item id")
    status: str = Field(default="planned", description="Initial status: planned or in_progress")
    priority: str = Field(default="p2", description="Priority: p0, p1, p2, or p3")
    worktree_id: str | None = Field(default=None, description="Optional associated worktree id")
    swarm_task_id: str | None = Field(default=None, description="Optional associated swarm task id")


class ItemCreateOutput(BaseModel):
    """item_create 回执。"""

    item_id: str
    title: str
    status: str
    owner_bot_id: str
    revision: int
    details: dict[str, Any] = Field(default_factory=dict)


class ItemUpdateArgs(BaseModel):
    """item_update 参数：更新工作项状态、字段或负责人 `owner`。"""

    item_id: str = Field(min_length=1, description="Work item identifier")
    expected_revision: int | None = Field(
        default=None,
        ge=1,
        description="Optimistic-lock revision; omit to automatically use current revision",
    )
    status: str | None = Field(
        default=None,
        description="Target status: planned, in_progress, needs_you, waiting, done, cancelled",
    )
    owner: str | None = Field(default=None, description="New owner bot name or bot_id")
    title: str | None = Field(default=None, description="Updated title")
    description: str | None = Field(default=None, description="Updated description")
    waiting_note: str | None = Field(default=None, description="Reason when status is waiting")
    priority: str | None = Field(default=None, description="Updated priority: p0, p1, p2, or p3")


class ItemUpdateOutput(BaseModel):
    """item_update 回执。"""

    item_id: str
    title: str
    status: str
    owner_bot_id: str
    revision: int
    details: dict[str, Any] = Field(default_factory=dict)


class ItemCommentArgs(BaseModel):
    """item_comment 参数：在工作项上追加进度或结论评论。"""

    item_id: str = Field(min_length=1, description="Work item identifier")
    text: str = Field(min_length=1, description="Markdown comment body")


class ItemCommentOutput(BaseModel):
    """item_comment 回执。"""

    item_id: str
    comment_id: str
    status: str


class SwarmDispatchTool(Tool[SwarmDispatchArgs, SwarmDispatchOutput]):
    """进程内直调 SwarmService 派发跨 Worktree / 跨角色任务。"""

    name = "swarm_dispatch"
    description = (
        "Dispatch code work or cross-role handoff to another bot in an isolated worktree via Ello SwarmService "
        "in-process (no bash or HTTP loopback)."
    )
    args_type = SwarmDispatchArgs
    output_type = SwarmDispatchOutput

    def __init__(self, handler: AsyncControlCall) -> None:
        self._handler = handler

    async def call(self, args: SwarmDispatchArgs, ctx: ToolContext) -> SwarmDispatchOutput:
        """执行进程内 Swarm 派发并返回结构化回执。"""
        result = await _invoke_port(self._handler, args.model_dump(mode="json"), ctx, label=self.name)
        return SwarmDispatchOutput(
            dispatch_id=str(result.get("dispatch_id", "")),
            status=str(result.get("status", "dispatched")),
            summary=str(result.get("summary", "")),
        )

    def display(self, args: SwarmDispatchArgs, cwd: Path | None) -> ToolDisplay:
        """派发目标与标题。"""
        return ToolDisplay(title="Swarm Dispatch", summary=f"{args.target_bot}: {args.title}")


class SwarmStatusTool(Tool[SwarmStatusArgs, SwarmStatusOutput]):
    """进程内直调查询 Swarm 派发状态。"""

    name = "swarm_status"
    description = "Inspect the status of active or completed Swarm dispatches in-process."
    args_type = SwarmStatusArgs
    output_type = SwarmStatusOutput
    read_only = True
    concurrent_safe = True

    def __init__(self, handler: AsyncControlCall) -> None:
        self._handler = handler

    async def call(self, args: SwarmStatusArgs, ctx: ToolContext) -> SwarmStatusOutput:
        """查询 Swarm 状态并返回结构化详情。"""
        result = await _invoke_port(self._handler, args.model_dump(mode="json"), ctx, label=self.name)
        return SwarmStatusOutput(status=str(result.get("status", "ok")), details=dict(result))

    def display(self, args: SwarmStatusArgs, cwd: Path | None) -> ToolDisplay:
        """目标 dispatch_id。"""
        return ToolDisplay(title="Swarm Status", summary=args.dispatch_id or "all")


class MailAskTool(Tool[MailAskArgs, MailAskOutput]):
    """进程内直调 MailboxService 向其他 Bot 提问或交接。"""

    name = "mail_ask"
    description = "Send a structured question or handoff to another bot via Ello MailboxService in-process."
    args_type = MailAskArgs
    output_type = MailAskOutput

    def __init__(self, handler: AsyncControlCall) -> None:
        self._handler = handler

    async def call(self, args: MailAskArgs, ctx: ToolContext) -> MailAskOutput:
        """投递控制面消息并返回消息 ID。"""
        result = await _invoke_port(self._handler, args.model_dump(mode="json"), ctx, label=self.name)
        return MailAskOutput(
            message_id=str(result.get("message_id", "")),
            status=str(result.get("status", "sent")),
        )

    def display(self, args: MailAskArgs, cwd: Path | None) -> ToolDisplay:
        """收件人与主题。"""
        return ToolDisplay(title="Mail Ask", summary=f"to {args.to}: {args.subject}")


class ItemReadTool(Tool[ItemReadArgs, ItemReadOutput]):
    """进程内直调 WorkItemService 读取工作项详情。"""

    name = "item_read"
    description = "Read a work item's status, description, and comments from Ello WorkItemService in-process."
    args_type = ItemReadArgs
    output_type = ItemReadOutput
    read_only = True
    concurrent_safe = True

    def __init__(self, handler: AsyncControlCall) -> None:
        self._handler = handler

    async def call(self, args: ItemReadArgs, ctx: ToolContext) -> ItemReadOutput:
        """读取工作项并返回结构化字段。"""
        result = await _invoke_port(self._handler, args.model_dump(mode="json"), ctx, label=self.name)
        return ItemReadOutput(
            item_id=str(result.get("item_id", args.item_id)),
            title=str(result.get("title", "")),
            status=str(result.get("status", "")),
            details=dict(result),
        )

    def display(self, args: ItemReadArgs, cwd: Path | None) -> ToolDisplay:
        """工作项 ID。"""
        return ToolDisplay(title="Item Read", summary=args.item_id)


class ItemCreateTool(Tool[ItemCreateArgs, ItemCreateOutput]):
    """进程内直调 WorkItemService 创建工作项并支持指定 `owner`。"""

    name = "item_create"
    description = (
        "Create a work item in Ello WorkItemService in-process. Pass `owner` (bot name or bot_id) "
        "and optional `parent_item_id` when delegating child work items to another bot."
    )
    args_type = ItemCreateArgs
    output_type = ItemCreateOutput

    def __init__(self, handler: AsyncControlCall) -> None:
        self._handler = handler

    async def call(self, args: ItemCreateArgs, ctx: ToolContext) -> ItemCreateOutput:
        """创建工作项并返回结构化回执。"""
        payload = args.model_dump(mode="json", exclude_none=True)
        result = await _invoke_port(self._handler, payload, ctx, label=self.name)
        return ItemCreateOutput(
            item_id=str(result.get("item_id", "")),
            title=str(result.get("title", args.title)),
            status=str(result.get("status", args.status)),
            owner_bot_id=str(result.get("owner_bot_id", "")),
            revision=int(result.get("revision", 1)),
            details=dict(result),
        )

    def display(self, args: ItemCreateArgs, cwd: Path | None) -> ToolDisplay:
        """工作项标题与负责人。"""
        summary = f"{args.title} -> {args.owner}" if args.owner else args.title
        return ToolDisplay(title="Item Create", summary=summary)


class ItemUpdateTool(Tool[ItemUpdateArgs, ItemUpdateOutput]):
    """进程内直调 WorkItemService 更新工作项状态、字段或负责人。"""

    name = "item_update"
    description = (
        "Update a work item's status, fields, or owner (bot name or bot_id) in Ello WorkItemService in-process."
    )
    args_type = ItemUpdateArgs
    output_type = ItemUpdateOutput

    def __init__(self, handler: AsyncControlCall) -> None:
        self._handler = handler

    async def call(self, args: ItemUpdateArgs, ctx: ToolContext) -> ItemUpdateOutput:
        """更新工作项并返回最新版本号与归属。"""
        payload = args.model_dump(mode="json", exclude_none=True)
        result = await _invoke_port(self._handler, payload, ctx, label=self.name)
        return ItemUpdateOutput(
            item_id=str(result.get("item_id", args.item_id)),
            title=str(result.get("title", "")),
            status=str(result.get("status", "")),
            owner_bot_id=str(result.get("owner_bot_id", "")),
            revision=int(result.get("revision", 1)),
            details=dict(result),
        )

    def display(self, args: ItemUpdateArgs, cwd: Path | None) -> ToolDisplay:
        """目标工作项 ID 与状态。"""
        parts = [args.item_id]
        if args.status:
            parts.append(args.status)
        if args.owner:
            parts.append(f"owner={args.owner}")
        return ToolDisplay(title="Item Update", summary=" ".join(parts))


class ItemCommentTool(Tool[ItemCommentArgs, ItemCommentOutput]):
    """进程内直调 WorkItemService 追加工作项评论。"""

    name = "item_comment"
    description = "Post a progress or verdict comment onto an Ello work item in-process."
    args_type = ItemCommentArgs
    output_type = ItemCommentOutput

    def __init__(self, handler: AsyncControlCall) -> None:
        self._handler = handler

    async def call(self, args: ItemCommentArgs, ctx: ToolContext) -> ItemCommentOutput:
        """向工作项追加评论并返回评论 ID。"""
        result = await _invoke_port(self._handler, args.model_dump(mode="json"), ctx, label=self.name)
        return ItemCommentOutput(
            item_id=str(result.get("item_id", args.item_id)),
            comment_id=str(result.get("comment_id", "")),
            status=str(result.get("status", "commented")),
        )

    def display(self, args: ItemCommentArgs, cwd: Path | None) -> ToolDisplay:
        """目标工作项 ID。"""
        return ToolDisplay(title="Item Comment", summary=args.item_id)


def build_native_control_tools(ports: NativeControlPlanePorts) -> tuple[AnyTool, ...]:
    """根据已注入的控制面直连回调构建进程内原生工具集；未提供的回调自动省略。"""
    tools: list[AnyTool] = []
    if ports.swarm_dispatch is not None:
        tools.append(SwarmDispatchTool(ports.swarm_dispatch))
    if ports.swarm_status is not None:
        tools.append(SwarmStatusTool(ports.swarm_status))
    if ports.mail_ask is not None:
        tools.append(MailAskTool(ports.mail_ask))
    if ports.item_read is not None:
        tools.append(ItemReadTool(ports.item_read))
    if ports.item_create is not None:
        tools.append(ItemCreateTool(ports.item_create))
    if ports.item_update is not None:
        tools.append(ItemUpdateTool(ports.item_update))
    if ports.item_comment is not None:
        tools.append(ItemCommentTool(ports.item_comment))
    return tuple(tools)


async def _invoke_port(
    handler: AsyncControlCall,
    payload: Mapping[str, Any],
    ctx: ToolContext,
    *,
    label: str,
) -> dict[str, Any]:
    try:
        return await handler(dict(payload), ctx)
    except ToolError:
        raise
    except Exception as exc:  # 控制面直调边界统一包装为可恢复 ToolError
        raise ToolError(f"{label} failed: {exc}") from exc


__all__ = [
    "AsyncControlCall",
    "ItemCommentArgs",
    "ItemCommentOutput",
    "ItemCommentTool",
    "ItemCreateArgs",
    "ItemCreateOutput",
    "ItemCreateTool",
    "ItemReadArgs",
    "ItemReadOutput",
    "ItemReadTool",
    "ItemUpdateArgs",
    "ItemUpdateOutput",
    "ItemUpdateTool",
    "MailAskArgs",
    "MailAskOutput",
    "MailAskTool",
    "NativeControlPlanePorts",
    "SwarmDispatchArgs",
    "SwarmDispatchOutput",
    "SwarmDispatchTool",
    "SwarmStatusArgs",
    "SwarmStatusOutput",
    "SwarmStatusTool",
    "build_native_control_tools",
]
