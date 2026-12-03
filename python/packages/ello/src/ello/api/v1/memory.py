# pyright: strict
"""`SOUL.md`、Bot/Project 记忆与可撤回 `memTidy` HTTP 路由。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, BackgroundTasks, Body, Depends, Query, Response

from ello.api.deps import MemoryCoordinatorDep, require_auth
from ello.schemas.memory import (
    BotMemoryListView,
    MemoryTidyRunPage,
    MemoryTidyRunView,
    MemoryTidyTriggerRequest,
    MemoryTidyTriggerResponse,
    MemoryTidyUndoRequest,
    MemoryTopicDetail,
    MemoryTopicPutRequest,
    ProjectMemoryListView,
    SoulDocument,
    SoulPutRequest,
    UndoScope,
    UndoTidyResult,
)

router = APIRouter(tags=["memory"], dependencies=[Depends(require_auth)])


@router.get("/bots/{bot_id}/soul", response_model=SoulDocument)
async def get_bot_soul(bot_id: str, coord: MemoryCoordinatorDep) -> SoulDocument:
    """读取指定 Bot 的 `SOUL.md` 正文与强 ETag。"""
    return await coord.read_soul(bot_id)


@router.put("/bots/{bot_id}/soul", response_model=SoulDocument)
async def put_bot_soul(bot_id: str, payload: SoulPutRequest, coord: MemoryCoordinatorDep) -> SoulDocument:
    """按强 ETag 乐观锁原子更新 `SOUL.md`（冲突返回 409 `ETAG_CONFLICT`）。"""
    return await coord.write_soul(
        bot_id,
        content=payload.content,
        expected_etag=payload.expected_etag,
    )


@router.get("/bots/{bot_id}/memory", response_model=BotMemoryListView)
async def list_bot_memory(
    bot_id: str,
    coord: MemoryCoordinatorDep,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
    include_manual: Annotated[bool, Query()] = True,
) -> BotMemoryListView:
    """游标分页列出 Bot 记忆主题、待审 `inferred` 数量与最近 `tidy_run` 摘要。"""
    return await coord.list_bot_memory(
        bot_id,
        cursor=cursor,
        limit=limit,
        include_manual=include_manual,
    )


# 固定路径 /tidy 与 /tidy-runs 必须在动态路径 /{topic} 之前注册
@router.post("/bots/{bot_id}/memory/tidy", response_model=MemoryTidyTriggerResponse, status_code=202)
async def trigger_bot_memory_tidy(
    bot_id: str,
    background_tasks: BackgroundTasks,
    coord: MemoryCoordinatorDep,
    payload: Annotated[MemoryTidyTriggerRequest | None, Body()] = None,
) -> MemoryTidyTriggerResponse:
    """手动异步触发 Bot 记忆整理，返回 `202 Accepted` 与 `tidy_run_id`。"""
    session_id = payload.session_id if payload is not None else None
    prepared = await coord.prepare_tidy(bot_id, session_id=session_id)
    background_tasks.add_task(coord.execute_prepared_tidy, prepared.id)
    return MemoryTidyTriggerResponse(
        tidy_run_id=prepared.id,
        bot_id=prepared.bot_id,
        status=prepared.status,
    )


@router.get("/bots/{bot_id}/memory/tidy-runs", response_model=MemoryTidyRunPage)
async def list_bot_tidy_runs(
    bot_id: str,
    coord: MemoryCoordinatorDep,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 20,
) -> MemoryTidyRunPage:
    """游标分页查询 Bot 记忆整理审计历史。"""
    return await coord.list_tidy_runs(bot_id, cursor=cursor, limit=limit)


@router.get("/bots/{bot_id}/memory/tidy-runs/{run_id}", response_model=MemoryTidyRunView)
async def get_bot_tidy_run(bot_id: str, run_id: str, coord: MemoryCoordinatorDep) -> MemoryTidyRunView:
    """查询单次记忆整理审计详情。"""
    return await coord.get_tidy_run(bot_id, run_id)


@router.post("/bots/{bot_id}/memory/tidy-runs/{run_id}/undo", response_model=UndoTidyResult)
async def undo_bot_tidy_run(
    bot_id: str,
    run_id: str,
    coord: MemoryCoordinatorDep,
    payload: Annotated[MemoryTidyUndoRequest | None, Body()] = None,
) -> UndoTidyResult:
    """一键撤回指定记忆整理运行（支持 `index_only` 与 `full` 两种范围）。"""
    scope: UndoScope = payload.scope if payload is not None else "index_only"
    return await coord.undo_tidy_run(bot_id, run_id, scope=scope)


@router.get("/bots/{bot_id}/memory/{topic}", response_model=MemoryTopicDetail)
async def get_bot_memory_topic(bot_id: str, topic: str, coord: MemoryCoordinatorDep) -> MemoryTopicDetail:
    """读取指定 Bot 的单个记忆主题详情。"""
    return await coord.get_bot_topic(bot_id, topic)


@router.put("/bots/{bot_id}/memory/{topic}", response_model=MemoryTopicDetail)
async def put_bot_memory_topic(
    bot_id: str,
    topic: str,
    payload: MemoryTopicPutRequest,
    coord: MemoryCoordinatorDep,
) -> MemoryTopicDetail:
    """创建或更新指定 Bot 的单个记忆主题（支持 `maintenance: manual` 与乐观锁）。"""
    return await coord.put_bot_topic(
        bot_id,
        topic,
        description=payload.description,
        memory_type=payload.type,
        body=payload.body,
        expected_revision=payload.expected_revision,
        maintenance=payload.maintenance,
    )


@router.delete("/bots/{bot_id}/memory/{topic}", status_code=204)
async def delete_bot_memory_topic(
    bot_id: str,
    topic: str,
    coord: MemoryCoordinatorDep,
    expected_revision: Annotated[str, Query(min_length=1)],
) -> Response:
    """按 `expected_revision` 删除指定 Bot 的单个记忆主题。"""
    await coord.delete_bot_topic(bot_id, topic, expected_revision=expected_revision)
    return Response(status_code=204)


@router.get("/projects/{project_id}/memory", response_model=ProjectMemoryListView)
async def list_project_memory(
    project_id: str,
    coord: MemoryCoordinatorDep,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
    include_manual: Annotated[bool, Query()] = True,
) -> ProjectMemoryListView:
    """游标分页列出项目共享记忆主题（严守 `$ELLO_HOME/projects/<pid>/memory/` 目录层次）。"""
    return await coord.list_project_memory(
        project_id,
        cursor=cursor,
        limit=limit,
        include_manual=include_manual,
    )


@router.get("/projects/{project_id}/memory/{topic}", response_model=MemoryTopicDetail)
async def get_project_memory_topic(project_id: str, topic: str, coord: MemoryCoordinatorDep) -> MemoryTopicDetail:
    """读取项目共享记忆单个主题详情。"""
    return await coord.get_project_topic(project_id, topic)


@router.put("/projects/{project_id}/memory/{topic}", response_model=MemoryTopicDetail)
async def put_project_memory_topic(
    project_id: str,
    topic: str,
    payload: MemoryTopicPutRequest,
    coord: MemoryCoordinatorDep,
) -> MemoryTopicDetail:
    """创建或更新项目共享记忆单个主题。"""
    return await coord.put_project_topic(
        project_id,
        topic,
        description=payload.description,
        memory_type=payload.type,
        body=payload.body,
        expected_revision=payload.expected_revision,
        maintenance=payload.maintenance,
    )


@router.delete("/projects/{project_id}/memory/{topic}", status_code=204)
async def delete_project_memory_topic(
    project_id: str,
    topic: str,
    coord: MemoryCoordinatorDep,
    expected_revision: Annotated[str, Query(min_length=1)],
) -> Response:
    """按 `expected_revision` 删除项目共享记忆单个主题。"""
    await coord.delete_project_topic(project_id, topic, expected_revision=expected_revision)
    return Response(status_code=204)


__all__ = ["router"]
