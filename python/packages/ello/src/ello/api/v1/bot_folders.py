# pyright: strict
"""左侧栏 Bot 文件夹分类控制面 HTTP 路由（`/v1/bot-folders/*`）。"""

from __future__ import annotations

from fastapi import APIRouter, Depends, Response

from ello.api.deps import BotFolderServiceDep, require_auth, require_write_not_draining
from ello.services.bot_folders import (
    BotFolderListResponse,
    BotFolderView,
    CreateBotFolderInput,
    MarkBotFolderReadResponse,
    ReorderBotFoldersInput,
    UpdateBotFolderInput,
)

router = APIRouter(
    tags=["bot-folders"],
    dependencies=[Depends(require_auth), Depends(require_write_not_draining)],
)


@router.get("/bot-folders", response_model=BotFolderListResponse)
async def list_bot_folders(service: BotFolderServiceDep) -> BotFolderListResponse:
    """列出全部 Bot 文件夹（按 `position ASC` 稳定排序）。"""
    return await service.list_folders()


@router.post("/bot-folders", response_model=BotFolderView, status_code=201)
async def create_bot_folder(
    payload: CreateBotFolderInput,
    service: BotFolderServiceDep,
) -> BotFolderView:
    """创建 Bot 文件夹，支持可选位序与原子归入 `bot_ids`。"""
    return await service.create_folder(payload)


@router.post("/bot-folders/reorder", response_model=BotFolderListResponse)
async def reorder_bot_folders(
    payload: ReorderBotFoldersInput,
    service: BotFolderServiceDep,
) -> BotFolderListResponse:
    """按给定 `ordered_ids` 批量重排文件夹顺序。"""
    return await service.reorder_folders(payload)


@router.patch("/bot-folders/{folder_id}", response_model=BotFolderView)
async def update_bot_folder(
    folder_id: str,
    payload: UpdateBotFolderInput,
    service: BotFolderServiceDep,
) -> BotFolderView:
    """重命名文件夹或调整其位序（支持可选 `expected_revision` 乐观锁）。"""
    return await service.update_folder(folder_id, payload)


@router.delete("/bot-folders/{folder_id}", status_code=204)
async def delete_bot_folder(
    folder_id: str,
    service: BotFolderServiceDep,
) -> Response:
    """解散文件夹并将组内 Bot 释放回未分组（绝不删除任何 Bot 或会话）。"""
    await service.delete_folder(folder_id)
    return Response(status_code=204)


@router.post("/bot-folders/{folder_id}/mark-read", response_model=MarkBotFolderReadResponse)
async def mark_bot_folder_read(
    folder_id: str,
    service: BotFolderServiceDep,
) -> MarkBotFolderReadResponse:
    """将指定文件夹下全部 Bot 的未读会话批量标记为已读。"""
    return await service.mark_all_read(folder_id)


__all__ = ["router"]
