# pyright: strict
"""受控浏览器 Profile、标签页、动作合批、快照与人工接管 FastAPI 路由（`/v1/browser/*` + `/v1/hosts*`）。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Body, Depends, Path, Query, Response, status

from ello.api.deps import BrowserServiceDep, require_auth, require_not_draining
from ello.models.enums import BrowserProfileScope, SessionPermissionMode
from ello.schemas.browser import (
    BrowserActionResult,
    BrowserBatchResult,
    BrowserProfileListResponse,
    BrowserProfileView,
    BrowserSnapshotResult,
    BrowserTabListResponse,
    BrowserTabView,
    CreateBrowserProfileRequest,
    CreateBrowserTabRequest,
    HandoffResumeRequest,
    HandoffResumeResponse,
    HandoffTakeoverRequest,
    HandoffTakeoverResponse,
    PatchBrowserTabRequest,
    TabActionHttpRequest,
    TabBatchHttpRequest,
)
from ello.services.browser import BrowserExecutionContext, BrowserHandoffActiveError

from .browser_ws import router as host_bridge_router

router = APIRouter(tags=["browser"])
_http_router = APIRouter(
    prefix="/browser",
    dependencies=[Depends(require_auth), Depends(require_not_draining)],
)


@_http_router.get("/profiles", response_model=BrowserProfileListResponse)
async def list_profiles(
    service: BrowserServiceDep,
    scope_kind: Annotated[BrowserProfileScope | None, Query()] = None,
) -> BrowserProfileListResponse:
    """列举浏览器隔离 Profile。"""
    items = await service.list_profiles(scope_kind=scope_kind)
    return BrowserProfileListResponse(items=items)


@_http_router.post("/profiles", response_model=BrowserProfileView, status_code=status.HTTP_201_CREATED)
async def create_profile(
    body: CreateBrowserProfileRequest,
    service: BrowserServiceDep,
) -> BrowserProfileView:
    """创建浏览器隔离 Profile。"""
    return await service.create_profile(
        name=body.name,
        scope_kind=body.scope_kind,
        owner_id=body.owner_id,
        partition_key=body.partition_key,
        profile_id=body.profile_id,
    )


@_http_router.get("/profiles/{profile_id}", response_model=BrowserProfileView)
async def get_profile(
    profile_id: Annotated[str, Path(min_length=1)],
    service: BrowserServiceDep,
) -> BrowserProfileView:
    """查询单个浏览器 Profile 详情。"""
    return await service.get_profile(profile_id)


@_http_router.delete("/profiles/{profile_id}", status_code=status.HTTP_204_NO_CONTENT)
async def delete_profile(
    profile_id: Annotated[str, Path(min_length=1)],
    service: BrowserServiceDep,
) -> Response:
    """删除指定浏览器 Profile。"""
    await service.delete_profile(profile_id)
    return Response(status_code=status.HTTP_204_NO_CONTENT)


@_http_router.get("/tabs", response_model=BrowserTabListResponse)
async def list_tabs(
    service: BrowserServiceDep,
    session_id: Annotated[str | None, Query()] = None,
    project_id: Annotated[str | None, Query()] = None,
) -> BrowserTabListResponse:
    """按可选会话或项目筛选列举浏览器标签页。"""
    items = await service.list_tabs(session_id=session_id, project_id=project_id)
    return BrowserTabListResponse(items=items)


@_http_router.post("/tabs", response_model=BrowserTabView, status_code=status.HTTP_201_CREATED)
async def create_tab(
    body: CreateBrowserTabRequest,
    service: BrowserServiceDep,
) -> BrowserTabView:
    """创建受控浏览器标签页。"""
    return await service.create_tab(
        profile_id=body.profile_id,
        session_id=body.session_id,
        project_id=body.project_id,
        url=body.url,
        title=body.title,
        is_pinned=body.is_pinned,
        opened_by=body.opened_by,
        computer_target=body.computer_target,
        is_background_workflow=body.is_background_workflow,
        preferred_host_id=body.preferred_host_id,
    )


@_http_router.get("/tabs/{browser_tab_id}", response_model=BrowserTabView)
async def get_tab(
    browser_tab_id: Annotated[str, Path(min_length=1)],
    service: BrowserServiceDep,
) -> BrowserTabView:
    """查询单个浏览器标签页详情。"""
    return await service.get_tab(browser_tab_id)


@_http_router.patch("/tabs/{browser_tab_id}", response_model=BrowserTabView)
async def patch_tab(
    browser_tab_id: Annotated[str, Path(min_length=1)],
    body: PatchBrowserTabRequest,
    service: BrowserServiceDep,
) -> BrowserTabView:
    """更新浏览器标签页元数据。"""
    return await service.update_tab(
        browser_tab_id,
        url=body.url,
        title=body.title,
        host_kind=body.host_kind,
        is_pinned=body.is_pinned,
    )


@_http_router.delete("/tabs/{browser_tab_id}", status_code=status.HTTP_204_NO_CONTENT)
async def delete_tab(
    browser_tab_id: Annotated[str, Path(min_length=1)],
    service: BrowserServiceDep,
    actor: Annotated[str, Query(min_length=1)] = "user",
    force: Annotated[bool, Query()] = False,
) -> Response:
    """关闭并移除指定浏览器标签页。"""
    await service.close_tab(browser_tab_id, actor=actor, force=force)
    return Response(status_code=status.HTTP_204_NO_CONTENT)


@_http_router.post("/tabs/{browser_tab_id}/action", response_model=BrowserActionResult)
async def execute_tab_action(
    browser_tab_id: Annotated[str, Path(min_length=1)],
    body: TabActionHttpRequest,
    service: BrowserServiceDep,
) -> BrowserActionResult:
    """在指定浏览器标签页执行单步受控动作（若处于人工接管态返回 409 `BROWSER_HANDOFF_ACTIVE`）。"""
    req, ctx = body.to_domain()
    result = await service.execute_action(browser_tab_id, req, ctx=ctx)
    if result.error_code == "BROWSER_HANDOFF_ACTIVE":
        raise BrowserHandoffActiveError(
            result.error_message or "Tab is paused awaiting human handoff completion.",
            details={
                "browser_tab_id": browser_tab_id,
                "handoff_inbox_item_id": result.handoff_inbox_item_id,
            },
        )
    return result


@_http_router.post("/tabs/{browser_tab_id}/batch", response_model=BrowserBatchResult)
async def execute_tab_batch(
    browser_tab_id: Annotated[str, Path(min_length=1)],
    body: TabBatchHttpRequest,
    service: BrowserServiceDep,
) -> BrowserBatchResult:
    """在指定浏览器标签页执行多步合批动作（若处于人工接管态返回 409 `BROWSER_HANDOFF_ACTIVE`）。"""
    req, ctx = body.to_domain()
    result = await service.execute_batch(browser_tab_id, req, ctx=ctx)
    if result.error_code == "BROWSER_HANDOFF_ACTIVE":
        raise BrowserHandoffActiveError(
            result.error_message or "Tab is paused awaiting human handoff completion.",
            details={
                "browser_tab_id": browser_tab_id,
                "handoff_inbox_item_id": result.handoff_inbox_item_id,
            },
        )
    return result


@_http_router.get("/tabs/{browser_tab_id}/snapshot", response_model=BrowserSnapshotResult)
async def get_tab_snapshot(
    browser_tab_id: Annotated[str, Path(min_length=1)],
    service: BrowserServiceDep,
    delta: Annotated[bool, Query()] = True,
    interactive_only: Annotated[bool, Query()] = True,
    compact: Annotated[bool, Query()] = True,
    selector: Annotated[str | None, Query()] = None,
    bot_id: Annotated[str, Query(min_length=1)] = "bot_system",
    session_id: Annotated[str | None, Query()] = None,
    session_permission_mode: Annotated[SessionPermissionMode, Query()] = "accept_edits",
    computer_target: Annotated[str | None, Query()] = None,
) -> BrowserSnapshotResult:
    """捕获浏览器标签页可交互 DOM 快照（支持增量 delta）。"""
    ctx = BrowserExecutionContext(
        bot_id=bot_id,
        session_id=session_id,
        session_permission_mode=session_permission_mode,
        computer_target=computer_target,
    )
    return await service.capture_snapshot(
        browser_tab_id,
        delta=delta,
        interactive_only=interactive_only,
        compact=compact,
        selector=selector,
        ctx=ctx,
    )


@_http_router.post("/tabs/{browser_tab_id}/handoff/takeover", response_model=HandoffTakeoverResponse)
async def takeover_tab_handoff(
    browser_tab_id: Annotated[str, Path(min_length=1)],
    service: BrowserServiceDep,
    body: Annotated[HandoffTakeoverRequest | None, Body()] = None,
) -> HandoffTakeoverResponse:
    """人类主动原子抢占浏览器标签页控制权（切 `control_owner='human'` 并递增 `control_epoch`）。"""
    req = body or HandoffTakeoverRequest()
    tab = await service.takeover_handoff(browser_tab_id, reason=req.reason, note=req.note)
    return HandoffTakeoverResponse(tab=tab)


@_http_router.post("/tabs/{browser_tab_id}/handoff/resume", response_model=HandoffResumeResponse)
async def resume_tab_handoff(
    browser_tab_id: Annotated[str, Path(min_length=1)],
    body: HandoffResumeRequest,
    service: BrowserServiceDep,
) -> HandoffResumeResponse:
    """人工完成接管后恢复浏览器标签页控制权。"""
    tab, resolved_id = await service.resume_handoff(
        browser_tab_id,
        action=body.action,
        note=body.note,
        expected_args_hash=body.expected_args_hash,
        decided_via=body.decided_via,
    )
    return HandoffResumeResponse(tab=tab, resolved_inbox_item_id=resolved_id)


router.include_router(host_bridge_router)
router.include_router(_http_router)

__all__ = ["router"]
