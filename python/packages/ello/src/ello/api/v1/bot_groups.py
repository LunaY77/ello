# pyright: strict
"""多 Bot 群聊控制面 HTTP 路由（`/v1/bot-groups/*`）。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Body, Depends, Query, Response

from ello.api.deps import BotGroupServiceDep, require_auth, require_write_not_draining
from ello.services.bot_groups import (
    DEFAULT_BOT_GROUP_MESSAGES_LIMIT,
    MAX_BOT_GROUP_MESSAGES_LIMIT,
    BotGroupListResponse,
    BotGroupMessageListResponse,
    BotGroupView,
    CreateBotGroupInput,
    MarkBotGroupReadInput,
    SendBotGroupMessageInput,
    SendBotGroupMessageResponse,
    UpdateBotGroupInput,
)

router = APIRouter(
    tags=["bot-groups"],
    dependencies=[Depends(require_auth), Depends(require_write_not_draining)],
)


@router.get("/bot-groups", response_model=BotGroupListResponse)
async def list_bot_groups(service: BotGroupServiceDep) -> BotGroupListResponse:
    """列出所有多 Bot 群聊（含成员有序 ID、有效回复策略、最新消息预览、静音与未读态）。"""
    return await service.list_groups()


@router.post("/bot-groups", response_model=BotGroupView, status_code=201)
async def create_bot_group(
    payload: CreateBotGroupInput,
    service: BotGroupServiceDep,
) -> BotGroupView:
    """创建多 Bot 群聊，校验至少 1 个有效未归档成员，默认回复策略取首位有效成员。"""
    return await service.create_group(payload)


@router.get("/bot-groups/{group_id}", response_model=BotGroupView)
async def get_bot_group(
    group_id: str,
    service: BotGroupServiceDep,
) -> BotGroupView:
    """读取指定多 Bot 群聊详情。"""
    return await service.get_group(group_id)


@router.patch("/bot-groups/{group_id}", response_model=BotGroupView)
async def update_bot_group(
    group_id: str,
    payload: UpdateBotGroupInput,
    service: BotGroupServiceDep,
) -> BotGroupView:
    """更新群名、成员列表、回复策略或静音态；策略目标成员被移出或禁用时自动安全回退。"""
    return await service.update_group(group_id, payload)


@router.delete("/bot-groups/{group_id}", status_code=204)
async def delete_bot_group(
    group_id: str,
    service: BotGroupServiceDep,
) -> Response:
    """删除群聊（级联清理群成员与群消息，绝不删除 Bot 本身）。"""
    await service.delete_group(group_id)
    return Response(status_code=204)


@router.get("/bot-groups/{group_id}/messages", response_model=BotGroupMessageListResponse)
async def list_bot_group_messages(
    group_id: str,
    service: BotGroupServiceDep,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=MAX_BOT_GROUP_MESSAGES_LIMIT)] = DEFAULT_BOT_GROUP_MESSAGES_LIMIT,
) -> BotGroupMessageListResponse:
    """按 `(created_at ASC, id ASC)` 稳定顺序键集分页读取群聊消息。"""
    return await service.list_messages(group_id, cursor=cursor, limit=limit)


@router.post("/bot-groups/{group_id}/messages", response_model=SendBotGroupMessageResponse, status_code=201)
async def send_bot_group_message(
    group_id: str,
    payload: SendBotGroupMessageInput,
    service: BotGroupServiceDep,
) -> SendBotGroupMessageResponse:
    """写入用户群消息，按 `@` 提及优先于 `reply_policy` 路由并异步调度真实 Bot 回复。"""
    return await service.send_message(group_id, payload)


@router.post("/bot-groups/{group_id}/read", response_model=BotGroupView)
async def mark_bot_group_read(
    group_id: str,
    service: BotGroupServiceDep,
    payload: Annotated[MarkBotGroupReadInput | None, Body()] = None,
) -> BotGroupView:
    """标记群聊已读或未读（缺省请求体默认标记已读 `unread=false`）。"""
    unread = payload.unread if payload is not None else False
    return await service.mark_read(group_id, unread=unread)


__all__ = ["router"]
