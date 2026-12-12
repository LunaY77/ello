# pyright: strict
"""公开控制面工作台与视觉卡安全路由（`/v1/workbench/ack`、`/v1/sessions/{sid}/visuals/*`）。

契约对齐前端 `client/packages/app/src/lib/api/workbench-contract.ts` 与 `ElloVisualCard.tsx`：
- `POST /v1/workbench/ack`：接收前端布局生效回执，解除 `ello space` 后端等待竞态；
- `GET /v1/sessions/{sid}/visuals/image`：按魔法字节嗅探 MIME 安全返回本地图片（<= 8 MiB，防 symlink/TOCTOU）；
- `GET /v1/sessions/{sid}/visuals/{filename}`：安全读取会话隔离 `.html`（<= 512 KiB），
  按需内联本地图片并返回 `sha256 revision`。
"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Depends, Query, Response
from pydantic import BaseModel, ConfigDict, Field

from ello.api.deps import SessionManagerDep, WorkbenchStageServiceDep, require_auth
from ello.services.workbench import SessionVisualResponse, WorkbenchAckStatus

router = APIRouter(tags=["workbench"], dependencies=[Depends(require_auth)])


class WorkbenchAckRequest(BaseModel):
    """前端工作台铺场指令生效确认请求体（与 `WorkbenchCommandAckRequest` 严格对齐）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    command_id: str = Field(min_length=1, max_length=128)
    status: WorkbenchAckStatus
    detail: str | None = Field(default=None, max_length=500)


class WorkbenchAckResponse(BaseModel):
    """前端工作台铺场指令生效确认响应体（与 `WorkbenchCommandAckResponse` 严格对齐）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: bool = True


@router.post("/workbench/ack", response_model=WorkbenchAckResponse)
async def ack_workbench_command(
    body: WorkbenchAckRequest,
    stage_service: WorkbenchStageServiceDep,
) -> WorkbenchAckResponse:
    """确认前端已处理指定 `command_id` 的 `workbench.command` SSE 指令。"""
    stage_service.record_ack(
        command_id=body.command_id,
        status=body.status,
        detail=body.detail,
    )
    return WorkbenchAckResponse(ok=True)


@router.get("/sessions/{sid}/visuals/image")
async def get_session_visual_image(
    sid: str,
    path: Annotated[str, Query(min_length=1, max_length=2048, description="会话隔离目录或工作区内的本地图片路径")],
    sessions: SessionManagerDep,
    stage_service: WorkbenchStageServiceDep,
) -> Response:
    """安全读取视觉卡引用的单张本地图片（`O_NOFOLLOW` 防逃逸、魔法字节嗅探真实 MIME、单图 <= 8 MiB）。"""
    await sessions.get_session(sid)
    workspace_roots = await stage_service.resolve_session_workspace_roots(sid)
    img = await stage_service.visual_scratch.read_visual_image(
        sid,
        path,
        workspace_roots=workspace_roots,
    )
    return Response(
        content=img.content,
        media_type=img.media_type,
        headers={
            "X-Content-Type-Options": "nosniff",
            "Cache-Control": "private, no-store",
            "ETag": f'"{img.revision[:32]}"',
        },
    )


@router.get("/sessions/{sid}/visuals/{filename}", response_model=SessionVisualResponse)
async def get_session_visual(
    sid: str,
    filename: str,
    sessions: SessionManagerDep,
    stage_service: WorkbenchStageServiceDep,
) -> SessionVisualResponse:
    """安全读取会话隔离目录内的 `::ello-visual` HTML 视觉卡（<= 512 KiB，防 symlink/TOCTOU）。"""
    await sessions.get_session(sid)
    workspace_roots = await stage_service.resolve_session_workspace_roots(sid)
    return await stage_service.visual_scratch.read_visual_html(
        sid,
        filename,
        workspace_roots=workspace_roots,
    )


__all__ = ["WorkbenchAckRequest", "WorkbenchAckResponse", "router"]
