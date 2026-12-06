# pyright: strict
"""多 Bot 控制面 HTTP 路由（`/v1/bots/*`）。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Body, Depends, Header, Query, Response

from ello.api.deps import BotRegistryDep, SessionManagerDep, require_auth
from ello.models.enums import ProjectAccessRole
from ello.schemas.bots import (
    BotActionRequest,
    BotDeleteMode,
    BotDetailView,
    BotPage,
    BotProjectGrant,
    BotProjectGrantRequest,
    BotProjectListResponse,
    BotView,
    CreateBotInput,
    DeleteBotResult,
    HomeSessionResetRequest,
    HomeSessionResetResponse,
    UpdateBotInput,
)

router = APIRouter(tags=["bots"], dependencies=[Depends(require_auth)])


@router.get("/bots", response_model=BotPage)
async def list_bots(
    registry: BotRegistryDep,
    include_archived: Annotated[bool, Query()] = False,
    include_paused: Annotated[bool, Query()] = True,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
) -> BotPage:
    """游标分页列出 Bot 及只读 `runtime_summary`。"""
    return await registry.list(
        include_archived=include_archived,
        include_paused=include_paused,
        cursor=cursor,
        limit=limit,
    )


@router.post("/bots", response_model=BotView, status_code=201)
async def create_bot(payload: CreateBotInput, registry: BotRegistryDep) -> BotView:
    """创建新 Bot，初始化目录与 `SOUL.md` 并自动建立唯一 `Home Chat`。"""
    return await registry.create(payload)


@router.get("/bots/{bot_id}", response_model=BotDetailView)
async def get_bot(bot_id: str, registry: BotRegistryDep) -> BotDetailView:
    """读取 Bot 完整详情（含只读 `runtime_summary` 与轻量 `memory_stats`）。"""
    return await registry.get_detail(bot_id)


@router.patch("/bots/{bot_id}", response_model=BotView)
async def update_bot(bot_id: str, payload: UpdateBotInput, registry: BotRegistryDep) -> BotView:
    """按乐观锁 `expected_revision` 更新 Bot 配置态与可变唯一 `handle`。"""
    return await registry.update(bot_id, payload)


@router.delete("/bots/{bot_id}", response_model=DeleteBotResult)
async def delete_bot(
    bot_id: str,
    registry: BotRegistryDep,
    mode: Annotated[BotDeleteMode, Query()] = "archive",
    reassign_to_bot_id: Annotated[str | None, Query()] = None,
    allow_orphan_archive: Annotated[bool, Query()] = False,
    expected_revision: Annotated[int | None, Query(ge=1)] = None,
) -> DeleteBotResult:
    """按 D6 策略删除 Bot：默认软归档 `archive`，硬删必须显式移交或开启 `allow_orphan_archive=true`。"""
    return await registry.delete(
        bot_id,
        mode=mode,
        reassign_to_bot_id=reassign_to_bot_id,
        allow_orphan_archive=allow_orphan_archive,
        expected_revision=expected_revision,
    )


@router.post("/bots/{bot_id}/pause", response_model=BotView)
async def pause_bot(
    bot_id: str,
    registry: BotRegistryDep,
    payload: Annotated[BotActionRequest | None, Body()] = None,
) -> BotView:
    """暂停 Bot 定时巡检与自动接活。"""
    expected = payload.expected_revision if payload is not None else None
    return await registry.pause(bot_id, expected_revision=expected)


@router.post("/bots/{bot_id}/resume", response_model=BotView)
async def resume_bot(
    bot_id: str,
    registry: BotRegistryDep,
    payload: Annotated[BotActionRequest | None, Body()] = None,
) -> BotView:
    """恢复已暂停 Bot 的自动巡检与接活。"""
    expected = payload.expected_revision if payload is not None else None
    return await registry.resume(bot_id, expected_revision=expected)


@router.post("/bots/{bot_id}/mute", response_model=BotView)
async def mute_bot(
    bot_id: str,
    registry: BotRegistryDep,
    payload: Annotated[BotActionRequest | None, Body()] = None,
) -> BotView:
    """静音 Bot 系统通知。"""
    expected = payload.expected_revision if payload is not None else None
    return await registry.mute(bot_id, expected_revision=expected)


@router.post("/bots/{bot_id}/unmute", response_model=BotView)
async def unmute_bot(
    bot_id: str,
    registry: BotRegistryDep,
    payload: Annotated[BotActionRequest | None, Body()] = None,
) -> BotView:
    """取消 Bot 系统通知静音。"""
    expected = payload.expected_revision if payload is not None else None
    return await registry.unmute(bot_id, expected_revision=expected)


@router.get("/bots/{bot_id}/projects", response_model=BotProjectListResponse)
async def list_bot_projects(bot_id: str, registry: BotRegistryDep) -> BotProjectListResponse:
    """列举指定 Bot 获权访问的项目列表。"""
    items = await registry.list_projects(bot_id)
    return BotProjectListResponse(items=items)


@router.put("/bots/{bot_id}/projects/{project_id}", response_model=BotProjectGrant)
async def grant_bot_project(
    bot_id: str,
    project_id: str,
    registry: BotRegistryDep,
    payload: Annotated[BotProjectGrantRequest | None, Body()] = None,
) -> BotProjectGrant:
    """为 Bot 授予或更新对指定 Project 的访问角色。"""
    role: ProjectAccessRole = payload.access_role if payload is not None else "member"
    return await registry.grant_project(bot_id, project_id, access_role=role)


@router.delete("/bots/{bot_id}/projects/{project_id}", status_code=204)
async def revoke_bot_project(bot_id: str, project_id: str, registry: BotRegistryDep) -> Response:
    """撤销 Bot 对指定 Project 的访问权限。"""
    await registry.revoke_project(bot_id, project_id)
    return Response(status_code=204)


@router.post("/bots/{bot_id}/home-session/reset", response_model=HomeSessionResetResponse)
async def reset_bot_home_session(
    bot_id: str,
    manager: SessionManagerDep,
    payload: Annotated[HomeSessionResetRequest | None, Body()] = None,
    idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
) -> HomeSessionResetResponse:
    """原子重置指定 Bot 的 Home Chat（支持 `Idempotency-Key`、乐观锁与 `force_stop`）。"""
    return await manager.reset_home_session(
        bot_id,
        payload or HomeSessionResetRequest(),
        idempotency_key=idempotency_key,
    )


__all__ = ["router"]
