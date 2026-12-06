# pyright: strict
"""跨 Bot 工作项控制面路由（`/v1/items/*`）。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Depends, Header, Query, Response

from ello.api.deps import WorkItemServiceDep, require_auth, require_write_not_draining
from ello.models.enums import WorkItemStatus
from ello.services.items import (
    DEFAULT_ITEMS_PAGE_LIMIT,
    MAX_ITEMS_PAGE_LIMIT,
    CreateWorkItemCommentInput,
    CreateWorkItemDependencyInput,
    CreateWorkItemInput,
    CreateWorkItemLinkInput,
    UpdateWorkItemInput,
    WorkItemCommentListResponse,
    WorkItemCommentView,
    WorkItemDependencyView,
    WorkItemDetailView,
    WorkItemLinkView,
    WorkItemListResponse,
    WorkItemView,
)

router = APIRouter(
    tags=["items"],
    dependencies=[Depends(require_auth), Depends(require_write_not_draining)],
)


@router.get("/items", response_model=WorkItemListResponse)
async def list_work_items(
    service: WorkItemServiceDep,
    status: Annotated[WorkItemStatus | None, Query()] = None,
    owner_bot_id: Annotated[str | None, Query()] = None,
    origin_bot_id: Annotated[str | None, Query()] = None,
    project_id: Annotated[str | None, Query()] = None,
    parent_item_id: Annotated[str | None, Query()] = None,
    root_only: Annotated[bool, Query()] = False,
    q: Annotated[str | None, Query(max_length=256)] = None,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=MAX_ITEMS_PAGE_LIMIT)] = DEFAULT_ITEMS_PAGE_LIMIT,
) -> WorkItemListResponse:
    """按 `(updated_at DESC, id DESC)` 键集游标分页列举工作项（支持跨 Bot 过滤与搜索）。"""
    return await service.list_items(
        status=status,
        owner_bot_id=owner_bot_id,
        origin_bot_id=origin_bot_id,
        project_id=project_id,
        parent_item_id=parent_item_id,
        root_only=root_only,
        q=q,
        cursor=cursor,
        limit=limit,
    )


@router.post("/items", response_model=WorkItemView, status_code=201)
async def create_work_item(
    payload: CreateWorkItemInput,
    service: WorkItemServiceDep,
    idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
) -> WorkItemView:
    """创建工作项（支持 `Idempotency-Key`、父子树深校验与初始依赖有界环检测）。"""
    return await service.create_item(payload, idempotency_key=idempotency_key)


@router.get("/items/{item_id}", response_model=WorkItemDetailView)
async def get_work_item(item_id: str, service: WorkItemServiceDep) -> WorkItemDetailView:
    """读取工作项完整详情（含子项摘要、依赖列表、外部链接与只读 `pending_inbox_ids` 投影）。"""
    return await service.get_item(item_id)


@router.patch("/items/{item_id}", response_model=WorkItemView)
async def update_work_item(
    item_id: str,
    payload: UpdateWorkItemInput,
    service: WorkItemServiceDep,
) -> WorkItemView:
    """按 `expected_revision` 乐观锁更新工作项属性、状态或父节点。"""
    return await service.update_item(item_id, payload)


@router.delete("/items/{item_id}", status_code=204)
async def delete_work_item(
    item_id: str,
    service: WorkItemServiceDep,
    force: Annotated[bool, Query()] = False,
) -> Response:
    """删除工作项；存在未终态子项或被其他项依赖时需显式 `force=true`，否则返回 409。"""
    await service.delete_item(item_id, force=force)
    return Response(status_code=204)


@router.get("/items/{item_id}/comments", response_model=WorkItemCommentListResponse)
async def list_work_item_comments(
    item_id: str,
    service: WorkItemServiceDep,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=MAX_ITEMS_PAGE_LIMIT)] = DEFAULT_ITEMS_PAGE_LIMIT,
) -> WorkItemCommentListResponse:
    """按 `(created_at ASC, id ASC)` 键集游标分页读取工作项评论。"""
    return await service.list_comments(item_id, cursor=cursor, limit=limit)


@router.post("/items/{item_id}/comments", response_model=WorkItemCommentView, status_code=201)
async def add_work_item_comment(
    item_id: str,
    payload: CreateWorkItemCommentInput,
    service: WorkItemServiceDep,
    idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
) -> WorkItemCommentView:
    """追加工作项评论（支持 `Idempotency-Key`）。"""
    return await service.add_comment(item_id, payload, idempotency_key=idempotency_key)


@router.post("/items/{item_id}/links", response_model=WorkItemLinkView, status_code=201)
async def add_work_item_link(
    item_id: str,
    payload: CreateWorkItemLinkInput,
    service: WorkItemServiceDep,
) -> WorkItemLinkView:
    """绑定工作项外部资源、审批项或会话关联。"""
    return await service.add_link(item_id, payload)


@router.delete("/items/{item_id}/links/{link_id}", status_code=204)
async def delete_work_item_link(
    item_id: str,
    link_id: str,
    service: WorkItemServiceDep,
) -> Response:
    """解除单条工作项资源关联。"""
    await service.delete_link(item_id, link_id)
    return Response(status_code=204)


@router.post("/items/{item_id}/dependencies", response_model=WorkItemDependencyView, status_code=201)
async def add_work_item_dependency(
    item_id: str,
    payload: CreateWorkItemDependencyInput,
    service: WorkItemServiceDep,
) -> WorkItemDependencyView:
    """在 `BEGIN IMMEDIATE` 事务内执行有界环检测并新增工作项依赖边。"""
    return await service.add_dependency(item_id, payload)


@router.delete("/items/{item_id}/dependencies/{depends_on_item_id}", status_code=204)
async def remove_work_item_dependency(
    item_id: str,
    depends_on_item_id: str,
    service: WorkItemServiceDep,
) -> Response:
    """移除工作项依赖边。"""
    await service.remove_dependency(item_id, depends_on_item_id)
    return Response(status_code=204)


__all__ = ["router"]
