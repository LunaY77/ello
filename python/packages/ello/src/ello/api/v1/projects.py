# pyright: strict
"""受管 Project、异步 Clone/Init、嵌套多仓与项目级 Worktree FastAPI 路由（`/v1/projects/*`）。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Depends, Header, Query, Response

from ello.api.deps import DirectoryBrowserDep, GitServiceDep, IdempotencyRepoDep, require_auth
from ello.api.errors import request_payload_hash
from ello.core.errors import ResourceNotFoundError
from ello.schemas.projects import (
    CloneJob,
    ProjectCloneRequest,
    ProjectCreateRequest,
    ProjectInfo,
    ProjectInitRequest,
    ProjectInitResponse,
    ProjectListResponse,
    ProjectPatchRequest,
)
from ello.services.workspace.repository import UNSET, Unset

from .project_worktrees import router as project_worktrees_router

router = APIRouter(prefix="/projects", tags=["projects"], dependencies=[Depends(require_auth)])


# 静态路径 `/clone` 与 `/init` 优先于动态路径 `/{pid}` 注册。
@router.post("/clone", status_code=202, response_model=CloneJob)
async def clone_project(
    payload: ProjectCloneRequest,
    svc: GitServiceDep,
    dir_browser: DirectoryBrowserDep,
    idem_repo: IdempotencyRepoDep,
    idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
) -> CloneJob:
    """启动异步 `git clone` 作业并在完成后自动注册为受管 Project（返回 `202 Accepted`）。"""
    route_key = "/v1/projects/clone"
    req_hash = request_payload_hash(payload)
    if idempotency_key:
        cached = await idem_repo.lookup(
            idem_key=idempotency_key,
            method="POST",
            route=route_key,
            request_hash=req_hash,
        )
        if cached is not None:
            return CloneJob.model_validate_json(cached.response_json)

    async def _on_cloned(cloned_path: str, cloned_name: str, bot_id: str | None) -> str:
        registered = await svc.register_project(
            root_path=cloned_path,
            name=cloned_name,
            default_bot_id=bot_id,
        )
        return registered.id

    job = await dir_browser.start_clone(
        git_url=payload.git_url,
        parent_dir=payload.parent_dir,
        name=payload.name,
        default_bot_id=payload.default_bot_id,
        on_cloned=_on_cloned,
    )
    if idempotency_key:
        await idem_repo.insert(
            idem_key=idempotency_key,
            method="POST",
            route=route_key,
            request_hash=req_hash,
            status_code=202,
            response=job.model_dump(mode="json"),
        )
    return job


@router.get("/clone/{job_id}", response_model=CloneJob)
async def get_clone_job(job_id: str, dir_browser: DirectoryBrowserDep) -> CloneJob:
    """查询异步 `git clone` 作业的进度与结果。"""
    job = dir_browser.get_clone_job(job_id)
    if job is None:
        raise ResourceNotFoundError(entity="clone_job", entity_id=job_id)
    return job


@router.post("/init", status_code=201, response_model=ProjectInitResponse)
async def init_project(
    payload: ProjectInitRequest,
    svc: GitServiceDep,
    dir_browser: DirectoryBrowserDep,
) -> ProjectInitResponse:
    """创建本地新目录、执行 `git init` 并注册为受管 Project。"""
    init_res = await dir_browser.init_repository(
        parent_dir=payload.parent_dir,
        name=payload.name,
        default_branch=payload.default_branch,
        create_gitignore=payload.create_gitignore,
        gitignore_content=payload.gitignore_content,
        create_readme=payload.create_readme,
        readme_content=payload.readme_content,
    )
    project = await svc.register_project(
        root_path=init_res.path,
        name=init_res.name,
        default_bot_id=payload.default_bot_id,
    )
    return ProjectInitResponse(
        project=project,
        branch=init_res.branch,
        created_files=init_res.created_files,
    )


@router.get("", response_model=ProjectListResponse)
async def list_projects(
    svc: GitServiceDep,
    include_archived: Annotated[bool, Query()] = False,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
) -> ProjectListResponse:
    """游标分页列举受管 Project。"""
    items, next_cursor, has_more = await svc.list_projects(
        include_archived=include_archived,
        cursor=cursor,
        limit=limit,
    )
    return ProjectListResponse(items=items, next_cursor=next_cursor, has_more=has_more)


@router.post("", status_code=201, response_model=ProjectInfo)
async def create_project(
    payload: ProjectCreateRequest,
    svc: GitServiceDep,
    idem_repo: IdempotencyRepoDep,
    idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
) -> ProjectInfo:
    """注册本地目录为受管 Project，自动发现嵌套 Git 子仓并创建主 Worktree。"""
    route_key = "/v1/projects"
    req_hash = request_payload_hash(payload)
    if idempotency_key:
        cached = await idem_repo.lookup(
            idem_key=idempotency_key,
            method="POST",
            route=route_key,
            request_hash=req_hash,
        )
        if cached is not None:
            return ProjectInfo.model_validate_json(cached.response_json)

    info = await svc.register_project(
        root_path=payload.root_path,
        name=payload.name,
        default_bot_id=payload.default_bot_id,
        host_id=payload.host_id,
    )
    if idempotency_key:
        await idem_repo.insert(
            idem_key=idempotency_key,
            method="POST",
            route=route_key,
            request_hash=req_hash,
            status_code=201,
            response=info.model_dump(mode="json"),
        )
    return info


@router.get("/{pid}", response_model=ProjectInfo)
async def get_project(pid: str, svc: GitServiceDep) -> ProjectInfo:
    """查询单个受管 Project 详情。"""
    return await svc.get_project(pid)


@router.patch("/{pid}", response_model=ProjectInfo)
async def patch_project(pid: str, payload: ProjectPatchRequest, svc: GitServiceDep) -> ProjectInfo:
    """按乐观锁 `expected_revision` 更新 Project 名称、默认 Bot、默认分支或项目级 GitHub 账号绑定。"""
    fields = payload.model_fields_set
    gh_account_json: str | Unset | None = UNSET
    if "gh_account" in fields:
        gh_account_json = payload.gh_account.model_dump_json() if payload.gh_account is not None else None
    return await svc.update_project(
        pid,
        expected_revision=payload.expected_revision,
        name=payload.name if ("name" in fields and payload.name is not None) else UNSET,
        default_bot_id=payload.default_bot_id if "default_bot_id" in fields else UNSET,
        default_branch=payload.default_branch if "default_branch" in fields else UNSET,
        gh_account_json=gh_account_json,
    )


@router.delete("/{pid}", status_code=204)
async def delete_project(pid: str, svc: GitServiceDep) -> Response:
    """仅从控制面取消托管指定 Project，绝不删除磁盘目录。"""
    await svc.delete_project(pid)
    return Response(status_code=204)


router.include_router(project_worktrees_router)

__all__ = ["router"]
