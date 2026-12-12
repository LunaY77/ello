# pyright: strict
"""Internal Agent Bridge 工作台控制路由：`/internal/v1/workbench/*`。

仅面向本机内部 `ello space` CLI 调用，强制校验单 Run `Bearer ELLO_RUN_TOKEN` 并做
Fail-Closed `RunTokenScope` 与 `X-Ello-*` 头部一致性校验，严禁跨 Bot/跨会话越权。
"""

from __future__ import annotations

from fastapi import APIRouter, Request, status

from ello.services.workbench import (
    SpaceBrowserOpenRequest,
    SpaceBrowserOpenResponse,
    SpaceCleanupRequest,
    SpaceCleanupResponse,
    SpaceFileOpenRequest,
    SpaceFileOpenResponse,
    SpaceListResponse,
    SpaceStageRequest,
    SpaceStageResponse,
    SpaceTerminalRunRequest,
    SpaceTerminalRunResponse,
    WorkbenchCallerScope,
    WorkbenchStageService,
)

from .deps import (
    InternalBridgeDependencies,
    InternalBridgeHttpError,
    InternalDepsDep,
    RunScopeDep,
    assert_scope_headers_match,
)
from .tokens import RunTokenScope

router = APIRouter(prefix="/workbench", tags=["internal-workbench"])


def _require_stage_service(deps: InternalBridgeDependencies) -> WorkbenchStageService:
    svc = deps.workbench_stage_service
    if svc is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "WORKBENCH_UNAVAILABLE",
            "WorkbenchStageService is not configured on this internal bridge.",
        )
    return svc


def _to_caller_scope(scope: RunTokenScope) -> WorkbenchCallerScope:
    return WorkbenchCallerScope(
        run_id=scope.run_id,
        session_id=scope.session_id,
        bot_id=scope.bot_id,
        project_id=scope.project_id,
        worktree_id=scope.worktree_id,
        harness=scope.harness,
    )


@router.post("/terminal/run", response_model=SpaceTerminalRunResponse)
async def internal_terminal_run(
    body: SpaceTerminalRunRequest,
    request: Request,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> SpaceTerminalRunResponse:
    """在当前 Bot Space 托管 PTY 中运行命令、执行真实探活并绑定 4 级 PGID 租约。"""
    assert_scope_headers_match(request, scope)
    svc = _require_stage_service(deps)
    return await svc.terminal_run(_to_caller_scope(scope), body)


@router.post("/browser/open", response_model=SpaceBrowserOpenResponse)
async def internal_browser_open(
    body: SpaceBrowserOpenRequest,
    request: Request,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> SpaceBrowserOpenResponse:
    """在当前 Bot Space 右分屏或当前栏打开内置浏览器（支持 `http(s)://` 与安全校验后的本地 `.html`）。"""
    assert_scope_headers_match(request, scope)
    svc = _require_stage_service(deps)
    return await svc.browser_open(_to_caller_scope(scope), body)


@router.post("/file/open", response_model=SpaceFileOpenResponse)
async def internal_file_open(
    body: SpaceFileOpenRequest,
    request: Request,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> SpaceFileOpenResponse:
    """在当前 Bot Space 打开工作区或会话隔离目录文件（支持行号闪烁与源码/Diff/Markdown 视图）。"""
    assert_scope_headers_match(request, scope)
    svc = _require_stage_service(deps)
    return await svc.file_open(_to_caller_scope(scope), body)


@router.post("/stage", response_model=SpaceStageResponse)
async def internal_stage(
    body: SpaceStageRequest,
    request: Request,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> SpaceStageResponse:
    """一键原子铺场：起服务 -> 真实探活 -> 右分屏开内置浏览器，任一步失败自动按 PGID 回滚。"""
    assert_scope_headers_match(request, scope)
    svc = _require_stage_service(deps)
    return await svc.stage(_to_caller_scope(scope), body)


@router.get("/list", response_model=SpaceListResponse)
async def internal_space_list(
    request: Request,
    scope: RunScopeDep,
    deps: InternalDepsDep,
    bot_id: str | None = None,
    session_id: str | None = None,
) -> SpaceListResponse:
    """列举当前 `(bot_id, session_id)` 作用域下的全部活跃租约与托管终端进程。"""
    assert_scope_headers_match(request, scope)
    svc = _require_stage_service(deps)
    return await svc.list_space(
        _to_caller_scope(scope),
        requested_bot_id=bot_id,
        requested_session_id=session_id,
    )


@router.post("/cleanup", response_model=SpaceCleanupResponse)
async def internal_space_cleanup(
    body: SpaceCleanupRequest,
    request: Request,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> SpaceCleanupResponse:
    """按租约或当前归属范围精准按 PGID 回收临时服务进程组并返回 `stop_verdict`。"""
    assert_scope_headers_match(request, scope)
    svc = _require_stage_service(deps)
    return await svc.cleanup(_to_caller_scope(scope), body)


__all__ = ["router"]
