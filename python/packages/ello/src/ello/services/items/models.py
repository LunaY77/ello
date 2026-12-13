# pyright: strict
"""工作项域 Pydantic 请求与响应 DTO（严格对齐 `docs/openapi.json` 与 `docs/backend/bots-swarm-and-workflows.md`）。"""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field, field_validator

from ello.models.enums import (
    WorkItemCommentAuthorKind,
    WorkItemLinkKind,
    WorkItemPriority,
    WorkItemStatus,
)
from ello.services.github.models import GitHubLinkSnapshotView

MAX_ITEM_TREE_DEPTH = 3
MAX_ITEM_DEPENDENCIES_PER_NODE = 32
MAX_DAG_TRAVERSAL_NODES = 512
DEFAULT_ITEMS_PAGE_LIMIT = 50
MAX_ITEMS_PAGE_LIMIT = 200


class WorkItemProgressSummary(BaseModel):
    """工作项子项聚合进度摘要（`cancelled` 不计入完成率分母 `total - cancelled`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    total: int = Field(default=0, ge=0)
    done: int = Field(default=0, ge=0)
    in_progress: int = Field(default=0, ge=0)
    needs_you: int = Field(default=0, ge=0)
    waiting: int = Field(default=0, ge=0)
    cancelled: int = Field(default=0, ge=0)


class WorkItemView(BaseModel):
    """工作项列表与基础视图（含 `inbox_items` 只读投影与上游阻塞列表）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str = Field(min_length=1)
    parent_item_id: str | None = None
    depth: int = Field(ge=1, le=MAX_ITEM_TREE_DEPTH)
    owner_bot_id: str = Field(min_length=1)
    owner_bot_name: str = Field(min_length=1)
    origin_bot_id: str | None = None
    origin_bot_name: str | None = None
    project_id: str | None = None
    worktree_id: str | None = None
    worktree_branch: str | None = None
    session_id: str | None = None
    swarm_task_id: str | None = None
    title: str = Field(min_length=1, max_length=240)
    description: str = ""
    done_means: str = ""
    status: WorkItemStatus
    waiting_note: str | None = None
    priority: WorkItemPriority
    pending_inbox_count: int = Field(default=0, ge=0)
    pending_inbox_ids: tuple[str, ...] = ()
    blocked_by_item_ids: tuple[str, ...] = ()
    progress: WorkItemProgressSummary = Field(default_factory=WorkItemProgressSummary)
    github_pr_snapshot: GitHubLinkSnapshotView | None = None
    revision: int = Field(ge=1)
    created_at: str = Field(min_length=1)
    updated_at: str = Field(min_length=1)
    closed_at: str | None = None


class WorkItemCommentView(BaseModel):
    """工作项单条评论视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str = Field(min_length=1)
    item_id: str = Field(min_length=1)
    author_kind: WorkItemCommentAuthorKind
    author_bot_id: str | None = None
    body: str = Field(min_length=1, max_length=16000)
    attachments: tuple[str, ...] = ()
    created_at: str = Field(min_length=1)


class WorkItemLinkView(BaseModel):
    """工作项单条外部资源/审批/会话关联视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str = Field(min_length=1)
    item_id: str = Field(min_length=1)
    link_kind: WorkItemLinkKind
    target_ref: str = Field(min_length=1)
    inbox_item_id: str | None = None
    label: str = ""
    github_snapshot: GitHubLinkSnapshotView | None = None
    created_at: str = Field(min_length=1)


class WorkItemDependencyView(BaseModel):
    """工作项单条依赖边视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    item_id: str = Field(min_length=1)
    depends_on_item_id: str = Field(min_length=1)
    created_at: str = Field(min_length=1)


class WorkItemDetailView(WorkItemView):
    """工作项详情视图（附加子项摘要、依赖列表与资源链接）。"""

    children: tuple[WorkItemView, ...] = ()
    dependencies: tuple[WorkItemDependencyView, ...] = ()
    links: tuple[WorkItemLinkView, ...] = ()


class WorkItemListResponse(BaseModel):
    """键集游标分页工作项列表响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: tuple[WorkItemView, ...] = ()
    next_cursor: str | None = None
    has_more: bool = False


class WorkItemCommentListResponse(BaseModel):
    """键集游标分页工作项评论列表响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: tuple[WorkItemCommentView, ...] = ()
    next_cursor: str | None = None
    has_more: bool = False


class CreateWorkItemInput(BaseModel):
    """创建工作项请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    owner_bot_id: str = Field(min_length=1)
    origin_bot_id: str | None = None
    parent_item_id: str | None = None
    project_id: str | None = None
    worktree_id: str | None = None
    session_id: str | None = None
    swarm_task_id: str | None = None
    title: str = Field(min_length=1, max_length=240)
    description: str = Field(default="", max_length=32000)
    done_means: str = Field(default="", max_length=4000)
    status: WorkItemStatus = "planned"
    waiting_note: str | None = Field(default=None, max_length=2000)
    priority: WorkItemPriority = "p2"
    depends_on_item_ids: tuple[str, ...] = ()

    @field_validator("title")
    @classmethod
    def _validate_non_blank_title(cls, value: str) -> str:
        cleaned = value.strip()
        if not cleaned:
            raise ValueError("title must not be blank.")
        return cleaned


class UpdateWorkItemInput(BaseModel):
    """乐观锁更新工作项请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    expected_revision: int = Field(ge=1)
    title: str | None = Field(default=None, min_length=1, max_length=240)
    description: str | None = Field(default=None, max_length=32000)
    done_means: str | None = Field(default=None, max_length=4000)
    status: WorkItemStatus | None = None
    waiting_note: str | None = Field(default=None, max_length=2000)
    priority: WorkItemPriority | None = None
    owner_bot_id: str | None = Field(default=None, min_length=1)
    parent_item_id: str | None = None
    project_id: str | None = None
    worktree_id: str | None = None
    session_id: str | None = None
    swarm_task_id: str | None = None

    @field_validator("title")
    @classmethod
    def _validate_optional_non_blank_title(cls, value: str | None) -> str | None:
        if value is None:
            return None
        cleaned = value.strip()
        if not cleaned:
            raise ValueError("title must not be blank.")
        return cleaned


class CreateWorkItemCommentInput(BaseModel):
    """追加工作项评论请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    author_kind: WorkItemCommentAuthorKind = "user"
    author_bot_id: str | None = None
    body: str = Field(min_length=1, max_length=16000)
    attachments: tuple[str, ...] = ()


class CreateWorkItemLinkInput(BaseModel):
    """绑定工作项外部资源/审批/会话链接请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    link_kind: WorkItemLinkKind
    target_ref: str = Field(min_length=1, max_length=2048)
    inbox_item_id: str | None = None
    label: str = Field(default="", max_length=240)


class CreateWorkItemDependencyInput(BaseModel):
    """新增工作项依赖边请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    depends_on_item_id: str = Field(min_length=1)


__all__ = [
    "DEFAULT_ITEMS_PAGE_LIMIT",
    "MAX_DAG_TRAVERSAL_NODES",
    "MAX_ITEMS_PAGE_LIMIT",
    "MAX_ITEM_DEPENDENCIES_PER_NODE",
    "MAX_ITEM_TREE_DEPTH",
    "CreateWorkItemCommentInput",
    "CreateWorkItemDependencyInput",
    "CreateWorkItemInput",
    "CreateWorkItemLinkInput",
    "GitHubLinkSnapshotView",
    "UpdateWorkItemInput",
    "WorkItemCommentListResponse",
    "WorkItemCommentView",
    "WorkItemDependencyView",
    "WorkItemDetailView",
    "WorkItemLinkView",
    "WorkItemListResponse",
    "WorkItemProgressSummary",
    "WorkItemView",
]
