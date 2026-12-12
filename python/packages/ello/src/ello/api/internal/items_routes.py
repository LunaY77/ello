# pyright: strict
"""Internal Agent Bridge 内部工作项路由（`/internal/v1/items/*`，强绑定 RunToken 跨 Bot 作用域校验）。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Header, Query, status
from pydantic import BaseModel, ConfigDict, Field

from ello.models.enums import WorkItemPriority, WorkItemStatus
from ello.services.items import (
    DEFAULT_ITEMS_PAGE_LIMIT,
    MAX_ITEMS_PAGE_LIMIT,
    CreateWorkItemCommentInput,
    CreateWorkItemInput,
    CreateWorkItemLinkInput,
    UpdateWorkItemInput,
    WorkItemCommentView,
    WorkItemDetailView,
    WorkItemLinkView,
    WorkItemListResponse,
    WorkItemService,
    WorkItemView,
)

from .deps import InternalBridgeHttpError, InternalDepsDep, RunScopeDep

router = APIRouter(prefix="/items", tags=["internal-items"])


class InternalCreateWorkItemRequest(BaseModel):
    """内部 Bot 创建工作项请求体（支持 `owner` 传 Bot ID 或名称，缺省取 `caller_bot_id`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    owner: str | None = Field(default=None, min_length=1)
    owner_bot_id: str | None = Field(default=None, min_length=1)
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


class InternalUpdateWorkItemRequest(BaseModel):
    """内部 Bot 乐观锁更新工作项请求体（兼容 `owner` / `owner_bot_id` 传 Bot ID 或名称）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    expected_revision: int = Field(ge=1)
    title: str | None = Field(default=None, min_length=1, max_length=240)
    description: str | None = Field(default=None, max_length=32000)
    done_means: str | None = Field(default=None, max_length=4000)
    status: WorkItemStatus | None = None
    waiting_note: str | None = Field(default=None, max_length=2000)
    priority: WorkItemPriority | None = None
    owner: str | None = Field(default=None, min_length=1)
    owner_bot_id: str | None = Field(default=None, min_length=1)
    parent_item_id: str | None = None
    project_id: str | None = None
    worktree_id: str | None = None
    session_id: str | None = None
    swarm_task_id: str | None = None


class InternalAddWorkItemCommentRequest(BaseModel):
    """内部 Bot 追加工作项评论请求体（作者身份由 `run_token` 自动绑定）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    body: str = Field(min_length=1, max_length=16000)
    attachments: tuple[str, ...] = ()


def _require_work_items_service(deps: InternalDepsDep) -> WorkItemService:
    service = deps.work_item_service
    if service is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "WORK_ITEMS_UNAVAILABLE",
            "WorkItemService is not configured on internal bridge.",
            retryable=True,
        )
    return service


@router.get("", response_model=WorkItemListResponse)
async def internal_list_work_items(
    scope: RunScopeDep,
    deps: InternalDepsDep,
    item_status: Annotated[WorkItemStatus | None, Query(alias="status")] = None,
    parent_item_id: Annotated[str | None, Query()] = None,
    root_only: Annotated[bool, Query()] = False,
    q: Annotated[str | None, Query(max_length=256)] = None,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=MAX_ITEMS_PAGE_LIMIT)] = DEFAULT_ITEMS_PAGE_LIMIT,
) -> WorkItemListResponse:
    """在调用方 Bot 与同 Swarm 作用域内分页列举工作项。"""
    service = _require_work_items_service(deps)
    return await service.internal_list_items(
        caller_bot_id=scope.bot_id,
        caller_session_id=scope.session_id,
        token_swarm_id=scope.swarm_id,
        status=item_status,
        parent_item_id=parent_item_id,
        root_only=root_only,
        q=q,
        cursor=cursor,
        limit=limit,
    )


@router.post("", response_model=WorkItemView, status_code=201)
async def internal_create_work_item(
    body: InternalCreateWorkItemRequest,
    scope: RunScopeDep,
    deps: InternalDepsDep,
    idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
) -> WorkItemView:
    """由运行中 Bot 创建工作项（支持 `owner`/`owner_bot_id` 传 Bot ID 或精确名称，缺省取 `caller_bot_id`）。"""
    service = _require_work_items_service(deps)
    raw_owner = body.owner or body.owner_bot_id
    resolved_owner_id = await service.resolve_owner_bot_id(raw_owner) if raw_owner is not None else scope.bot_id
    payload = CreateWorkItemInput(
        owner_bot_id=resolved_owner_id,
        origin_bot_id=scope.bot_id,
        parent_item_id=body.parent_item_id,
        project_id=body.project_id,
        worktree_id=body.worktree_id,
        session_id=body.session_id or scope.session_id,
        swarm_task_id=body.swarm_task_id,
        title=body.title,
        description=body.description,
        done_means=body.done_means,
        status=body.status,
        waiting_note=body.waiting_note,
        priority=body.priority,
        depends_on_item_ids=body.depends_on_item_ids,
    )
    return await service.internal_create_item(
        payload,
        caller_bot_id=scope.bot_id,
        caller_session_id=scope.session_id,
        token_swarm_id=scope.swarm_id,
        idempotency_key=idempotency_key,
    )


@router.get("/{item_id}", response_model=WorkItemDetailView)
async def internal_get_work_item(
    item_id: str,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> WorkItemDetailView:
    """内部 Bot 读取工作项详情（越权返回 `403 WORK_ITEM_SCOPE_FORBIDDEN`）。"""
    service = _require_work_items_service(deps)
    return await service.internal_get_item(
        item_id,
        caller_bot_id=scope.bot_id,
        caller_session_id=scope.session_id,
        token_swarm_id=scope.swarm_id,
    )


@router.patch("/{item_id}", response_model=WorkItemView)
async def internal_update_work_item(
    item_id: str,
    body: InternalUpdateWorkItemRequest,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> WorkItemView:
    """内部 Bot 更新自身或协作作用域内工作项（支持 `owner` 按 Bot ID 或名称移交，严禁 force 跳过关单门禁）。"""
    service = _require_work_items_service(deps)
    raw_fields = body.model_dump(mode="python", exclude_unset=True)
    raw_owner = raw_fields.pop("owner", None)
    if raw_owner is not None:
        raw_fields["owner_bot_id"] = await service.resolve_owner_bot_id(str(raw_owner))
    elif "owner_bot_id" in raw_fields and raw_fields["owner_bot_id"] is not None:
        raw_fields["owner_bot_id"] = await service.resolve_owner_bot_id(str(raw_fields["owner_bot_id"]))
    update_input = UpdateWorkItemInput.model_validate(raw_fields)
    return await service.internal_update_item(
        item_id,
        update_input,
        caller_bot_id=scope.bot_id,
        caller_session_id=scope.session_id,
        token_swarm_id=scope.swarm_id,
        force=False,
        force_reason=None,
    )


@router.post("/{item_id}/comments", response_model=WorkItemCommentView, status_code=201)
async def internal_add_work_item_comment(
    item_id: str,
    body: InternalAddWorkItemCommentRequest,
    scope: RunScopeDep,
    deps: InternalDepsDep,
    idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
) -> WorkItemCommentView:
    """内部 Bot 追加工作项评论。"""
    service = _require_work_items_service(deps)
    return await service.internal_add_comment(
        item_id,
        CreateWorkItemCommentInput(
            author_kind="bot",
            author_bot_id=scope.bot_id,
            body=body.body,
            attachments=body.attachments,
        ),
        caller_bot_id=scope.bot_id,
        caller_session_id=scope.session_id,
        token_swarm_id=scope.swarm_id,
        idempotency_key=idempotency_key,
    )


@router.post("/{item_id}/links", response_model=WorkItemLinkView, status_code=201)
async def internal_add_work_item_link(
    item_id: str,
    body: CreateWorkItemLinkInput,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> WorkItemLinkView:
    """内部 Bot 绑定工作项关联资源。"""
    service = _require_work_items_service(deps)
    return await service.internal_add_link(
        item_id,
        body,
        caller_bot_id=scope.bot_id,
        caller_session_id=scope.session_id,
        token_swarm_id=scope.swarm_id,
    )


__all__ = [
    "InternalAddWorkItemCommentRequest",
    "InternalCreateWorkItemRequest",
    "InternalUpdateWorkItemRequest",
    "router",
]
