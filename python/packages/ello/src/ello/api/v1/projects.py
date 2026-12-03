# pyright: strict
"""受管 Project、嵌套多仓发现、异步 Clone/Init 与项目级 Worktree 创建 FastAPI 路由。"""

from __future__ import annotations

from collections.abc import Sequence
from typing import Annotated

from fastapi import APIRouter, Depends, Header, Query, Request, Response, params
from pydantic import BaseModel, ConfigDict, Field, field_validator

from ello.api.deps import require_auth
from ello.api.errors import WorkspaceRoute, register_workspace_exception_handlers, request_payload_hash
from ello.core.errors import ResourceNotFoundError
from ello.services.sessions import IdempotencyKeyRepository
from ello.services.workspace._common import (
    WorkspaceServiceUnavailableError,
    reject_null_bytes,
)
from ello.services.workspace.dirs import CloneJob, DirectoryBrowser
from ello.services.workspace.git import (
    GitService,
    GitWorktreeListItem,
    NestedRepoInfo,
    ProjectInfo,
    WorktreeInfo,
)
from ello.services.workspace.repository import UNSET


class ProjectCreateRequest(BaseModel):
    """注册已有本地目录为受管 Project 的请求体。"""

    model_config = ConfigDict(extra="forbid")

    root_path: str = Field(min_length=1)
    name: str | None = None
    default_bot_id: str | None = None
    host_id: str = Field(default="local", min_length=1)

    @field_validator("root_path")
    @classmethod
    def _validate_root_path(cls, value: str) -> str:
        reject_null_bytes(value, label="root_path")
        cleaned = value.strip()
        if not cleaned:
            raise ValueError("root_path must not be blank.")
        return cleaned

    @field_validator("name")
    @classmethod
    def _validate_name(cls, value: str | None) -> str | None:
        if value is None:
            return None
        cleaned = value.strip()
        if not cleaned:
            raise ValueError("name must not be blank when provided.")
        return cleaned


class ProjectPatchRequest(BaseModel):
    """按乐观锁 `expected_revision` 更新 Project 元数据的严格 PATCH 请求体。"""

    model_config = ConfigDict(extra="forbid")

    expected_revision: int = Field(ge=1)
    name: str | None = None
    default_bot_id: str | None = None
    default_branch: str | None = None

    @field_validator("name")
    @classmethod
    def _validate_name(cls, value: str | None) -> str | None:
        if value is None:
            return None
        cleaned = value.strip()
        if not cleaned:
            raise ValueError("name must not be blank.")
        return cleaned


class ProjectListResponse(BaseModel):
    """受管 Project 游标分页响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[ProjectInfo]
    next_cursor: str | None = None
    has_more: bool = False


class ProjectCloneRequest(BaseModel):
    """异步 `git clone` 请求体。"""

    model_config = ConfigDict(extra="forbid")

    git_url: str = Field(min_length=1)
    parent_dir: str = Field(min_length=1)
    name: str | None = None
    default_bot_id: str | None = None

    @field_validator("git_url", "parent_dir")
    @classmethod
    def _validate_non_blank(cls, value: str) -> str:
        cleaned = value.strip()
        if not cleaned:
            raise ValueError("Field must not be blank.")
        return cleaned


class ProjectInitRequest(BaseModel):
    """创建本地新目录并初始化 Git 仓库的请求体。"""

    model_config = ConfigDict(extra="forbid")

    parent_dir: str = Field(min_length=1)
    name: str = Field(min_length=1)
    default_branch: str = Field(default="main", min_length=1)
    create_gitignore: bool = False
    gitignore_content: str | None = None
    create_readme: bool = False
    readme_content: str | None = None
    default_bot_id: str | None = None

    @field_validator("parent_dir", "name", "default_branch")
    @classmethod
    def _validate_non_blank(cls, value: str) -> str:
        cleaned = value.strip()
        if not cleaned:
            raise ValueError("Field must not be blank.")
        return cleaned


class ProjectInitResponse(BaseModel):
    """本地 `git init` 并完成项目注册的响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    project: ProjectInfo
    branch: str = Field(min_length=1)
    created_files: list[str] = Field(default_factory=list)


class ProjectReposResponse(BaseModel):
    """项目目录树下的全部 Git 仓库（根仓与嵌套子仓）视图响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    project_id: str = Field(min_length=1)
    revision: int = Field(ge=1)
    items: list[NestedRepoInfo]


class WorktreeListResponse(BaseModel):
    """项目 Worktree 游标分页响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[WorktreeInfo]
    next_cursor: str | None = None
    has_more: bool = False


class WorktreeCreateRequest(BaseModel):
    """单仓或多仓协调创建 Git Worktree 请求体。"""

    model_config = ConfigDict(extra="forbid")

    branch: str = Field(min_length=1)
    base_branch: str | None = None
    create_branch: bool = True
    start_from_remote: bool = False
    repo_rel_paths: list[str] | None = None
    display_name: str | None = None
    emoji: str | None = None
    owner_bot_id: str | None = None
    parent_worktree_id: str | None = None

    @field_validator("branch")
    @classmethod
    def _validate_branch(cls, value: str) -> str:
        cleaned = value.strip()
        if not cleaned:
            raise ValueError("branch must not be blank.")
        return cleaned


class WorktreeCreateResponse(BaseModel):
    """Worktree 创建响应（单仓便捷字段 + 多仓全量列表）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    worktree: WorktreeInfo
    items: list[WorktreeInfo]


class WorktreePruneRequest(BaseModel):
    """清理项目下失效 Git Worktree 记录请求体。"""

    model_config = ConfigDict(extra="forbid")

    repo_rel_path: str | None = None


class WorktreePruneResponse(BaseModel):
    """`git worktree prune` 执行结果响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    project_id: str = Field(min_length=1)
    pruned_repos: list[str]


class GitWorktreeListResponse(BaseModel):
    """底层 `git worktree list --porcelain` 结构化响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    project_id: str = Field(min_length=1)
    repo_rel_path: str
    items: list[GitWorktreeListItem]


def _resolve_git_service(request: Request, injected: GitService | None) -> GitService:
    if injected is not None:
        return injected
    candidate = getattr(request.app.state, "git_service", None)
    if isinstance(candidate, GitService):
        return candidate
    raise WorkspaceServiceUnavailableError("GitService is not configured on app.state.")


def _resolve_browser(request: Request, injected: DirectoryBrowser | None) -> DirectoryBrowser:
    if injected is not None:
        return injected
    candidate = getattr(request.app.state, "directory_browser", None)
    if isinstance(candidate, DirectoryBrowser):
        return candidate
    raise WorkspaceServiceUnavailableError("DirectoryBrowser is not configured on app.state.")


def _resolve_idem_repo(
    git_service: GitService,
    injected: IdempotencyKeyRepository | None,
) -> IdempotencyKeyRepository:
    return injected if injected is not None else IdempotencyKeyRepository(git_service.db)


def _register_project_clone_and_init_routes(
    api_router: APIRouter,
    *,
    git_service: GitService | None,
    browser: DirectoryBrowser | None,
    idempotency_repo: IdempotencyKeyRepository | None,
) -> None:
    @api_router.post("/clone", status_code=202, response_model=CloneJob)
    async def clone_project(
        request: Request,
        payload: ProjectCloneRequest,
        idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
    ) -> CloneJob:
        """启动异步 `git clone` 作业并在完成后自动注册为受管 Project（返回 `202 Accepted`）。"""
        svc = _resolve_git_service(request, git_service)
        dir_browser = _resolve_browser(request, browser)
        idem_repo = _resolve_idem_repo(svc, idempotency_repo)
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

    @api_router.get("/clone/{job_id}", response_model=CloneJob)
    async def get_clone_job(request: Request, job_id: str) -> CloneJob:
        """查询异步 `git clone` 作业的进度与结果。"""
        dir_browser = _resolve_browser(request, browser)
        job = dir_browser.get_clone_job(job_id)
        if job is None:
            raise ResourceNotFoundError(entity="clone_job", entity_id=job_id)
        return job

    @api_router.post("/init", status_code=201, response_model=ProjectInitResponse)
    async def init_project(
        request: Request,
        payload: ProjectInitRequest,
    ) -> ProjectInitResponse:
        """创建本地新目录、执行 `git init` 并注册为受管 Project。"""
        svc = _resolve_git_service(request, git_service)
        dir_browser = _resolve_browser(request, browser)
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


def _register_project_crud_routes(
    api_router: APIRouter,
    *,
    git_service: GitService | None,
    idempotency_repo: IdempotencyKeyRepository | None,
) -> None:
    @api_router.get("", response_model=ProjectListResponse)
    async def list_projects(
        request: Request,
        include_archived: Annotated[bool, Query()] = False,
        cursor: Annotated[str | None, Query()] = None,
        limit: Annotated[int, Query(ge=1, le=200)] = 50,
    ) -> ProjectListResponse:
        """游标分页列举受管 Project。"""
        svc = _resolve_git_service(request, git_service)
        items, next_cursor, has_more = await svc.list_projects(
            include_archived=include_archived,
            cursor=cursor,
            limit=limit,
        )
        return ProjectListResponse(items=items, next_cursor=next_cursor, has_more=has_more)

    @api_router.post("", status_code=201, response_model=ProjectInfo)
    async def create_project(
        request: Request,
        payload: ProjectCreateRequest,
        idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
    ) -> ProjectInfo:
        """注册本地目录为受管 Project，自动发现嵌套 Git 子仓并创建主 Worktree。"""
        svc = _resolve_git_service(request, git_service)
        idem_repo = _resolve_idem_repo(svc, idempotency_repo)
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

    @api_router.get("/{pid}", response_model=ProjectInfo)
    async def get_project(request: Request, pid: str) -> ProjectInfo:
        """查询单个受管 Project 详情。"""
        svc = _resolve_git_service(request, git_service)
        return await svc.get_project(pid)

    @api_router.patch("/{pid}", response_model=ProjectInfo)
    async def patch_project(
        request: Request,
        pid: str,
        payload: ProjectPatchRequest,
    ) -> ProjectInfo:
        """按乐观锁 `expected_revision` 更新 Project 名称、默认 Bot 或默认分支。"""
        svc = _resolve_git_service(request, git_service)
        fields = payload.model_fields_set
        return await svc.update_project(
            pid,
            expected_revision=payload.expected_revision,
            name=payload.name if ("name" in fields and payload.name is not None) else UNSET,
            default_bot_id=payload.default_bot_id if "default_bot_id" in fields else UNSET,
            default_branch=payload.default_branch if "default_branch" in fields else UNSET,
        )

    @api_router.delete("/{pid}", status_code=204)
    async def delete_project(request: Request, pid: str) -> Response:
        """仅从控制面取消托管指定 Project，绝不删除磁盘目录。"""
        svc = _resolve_git_service(request, git_service)
        await svc.delete_project(pid)
        return Response(status_code=204)


def _register_project_repo_and_worktree_routes(
    api_router: APIRouter,
    *,
    git_service: GitService | None,
    idempotency_repo: IdempotencyKeyRepository | None,
) -> None:
    @api_router.get("/{pid}/repos", response_model=ProjectReposResponse)
    async def list_project_repos(request: Request, pid: str) -> ProjectReposResponse:
        """列出 Project 根仓与嵌套子仓的分支、远端与脏状态。"""
        svc = _resolve_git_service(request, git_service)
        project = await svc.get_project(pid)
        repos = await svc.list_project_repos(pid)
        return ProjectReposResponse(project_id=project.id, revision=project.revision, items=repos)

    @api_router.post("/{pid}/repos/rescan", response_model=ProjectReposResponse)
    async def rescan_project_repos(request: Request, pid: str) -> ProjectReposResponse:
        """重新递归扫描 Project 下的全部嵌套 Git 子仓并持久化 `nested_repos_json`。"""
        svc = _resolve_git_service(request, git_service)
        project, repos = await svc.rescan_project_repos(pid)
        return ProjectReposResponse(project_id=project.id, revision=project.revision, items=repos)

    @api_router.get("/{pid}/worktrees", response_model=WorktreeListResponse)
    async def list_project_worktrees(
        request: Request,
        pid: str,
        hide_bot_workspaces: Annotated[bool, Query()] = False,
        cursor: Annotated[str | None, Query()] = None,
        limit: Annotated[int, Query(ge=1, le=200)] = 50,
    ) -> WorktreeListResponse:
        """游标分页列举 Project 下 Worktree，支持 `hide_bot_workspaces` 去重。"""
        svc = _resolve_git_service(request, git_service)
        items, next_cursor, has_more = await svc.list_worktrees(
            pid,
            hide_bot_workspaces=hide_bot_workspaces,
            cursor=cursor,
            limit=limit,
        )
        return WorktreeListResponse(items=items, next_cursor=next_cursor, has_more=has_more)

    @api_router.post("/{pid}/worktrees", status_code=201, response_model=WorktreeCreateResponse)
    async def create_project_worktree(
        request: Request,
        pid: str,
        payload: WorktreeCreateRequest,
        idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
    ) -> WorktreeCreateResponse:
        """为 Project 创建单仓或多仓协调 Git Worktree（支持 `Idempotency-Key` 幂等键）。"""
        svc = _resolve_git_service(request, git_service)
        idem_repo = _resolve_idem_repo(svc, idempotency_repo)
        route_key = f"/v1/projects/{pid}/worktrees"
        req_hash = request_payload_hash(payload)
        if idempotency_key:
            cached = await idem_repo.lookup(
                idem_key=idempotency_key,
                method="POST",
                route=route_key,
                request_hash=req_hash,
            )
            if cached is not None:
                return WorktreeCreateResponse.model_validate_json(cached.response_json)

        created = await svc.create_worktree(
            pid,
            branch=payload.branch,
            base_branch=payload.base_branch,
            create_branch=payload.create_branch,
            start_from_remote=payload.start_from_remote,
            repo_rel_paths=payload.repo_rel_paths,
            display_name=payload.display_name,
            emoji=payload.emoji,
            owner_bot_id=payload.owner_bot_id,
            parent_worktree_id=payload.parent_worktree_id,
        )
        resp = WorktreeCreateResponse(worktree=created[0], items=created)
        if idempotency_key:
            await idem_repo.insert(
                idem_key=idempotency_key,
                method="POST",
                route=route_key,
                request_hash=req_hash,
                status_code=201,
                response=resp.model_dump(mode="json"),
            )
        return resp

    @api_router.get("/{pid}/worktrees/git", response_model=GitWorktreeListResponse)
    async def list_git_worktrees(
        request: Request,
        pid: str,
        repo_rel_path: Annotated[str, Query()] = "",
    ) -> GitWorktreeListResponse:
        """执行 `git worktree list --porcelain` 返回仓库真实磁盘 Worktree 清单。"""
        svc = _resolve_git_service(request, git_service)
        items = await svc.list_git_worktrees(pid, repo_rel_path=repo_rel_path)
        return GitWorktreeListResponse(project_id=pid, repo_rel_path=repo_rel_path, items=items)

    @api_router.post("/{pid}/worktrees/prune", response_model=WorktreePruneResponse)
    async def prune_project_worktrees(
        request: Request,
        pid: str,
        payload: WorktreePruneRequest | None = None,
    ) -> WorktreePruneResponse:
        """执行 `git worktree prune` 清理已失效 Worktree 管理元数据。"""
        svc = _resolve_git_service(request, git_service)
        rel = payload.repo_rel_path if payload is not None else None
        pruned = await svc.prune_worktrees(pid, repo_rel_path=rel)
        return WorktreePruneResponse(project_id=pid, pruned_repos=pruned)


def create_projects_router(
    *,
    git_service: GitService | None = None,
    browser: DirectoryBrowser | None = None,
    idempotency_repo: IdempotencyKeyRepository | None = None,
    prefix: str = "/projects",
    dependencies: Sequence[params.Depends] | None = None,
) -> APIRouter:
    """构造受管 Project、异步 Clone/Init、嵌套多仓与项目级 Worktree 路由。"""
    api_router = APIRouter(
        prefix=prefix,
        tags=["projects"],
        dependencies=list(dependencies) if dependencies is not None else None,
        route_class=WorkspaceRoute,
    )
    # 静态路径 `/clone` 与 `/init` 优先于动态路径 `/{pid}` 注册。
    _register_project_clone_and_init_routes(
        api_router,
        git_service=git_service,
        browser=browser,
        idempotency_repo=idempotency_repo,
    )
    _register_project_crud_routes(
        api_router,
        git_service=git_service,
        idempotency_repo=idempotency_repo,
    )
    _register_project_repo_and_worktree_routes(
        api_router,
        git_service=git_service,
        idempotency_repo=idempotency_repo,
    )
    return api_router


router = create_projects_router(dependencies=[Depends(require_auth)])

__all__ = [
    "GitWorktreeListResponse",
    "ProjectCloneRequest",
    "ProjectCreateRequest",
    "ProjectInitRequest",
    "ProjectInitResponse",
    "ProjectListResponse",
    "ProjectPatchRequest",
    "ProjectReposResponse",
    "WorktreeCreateRequest",
    "WorktreeCreateResponse",
    "WorktreeListResponse",
    "WorktreePruneRequest",
    "WorktreePruneResponse",
    "create_projects_router",
    "register_workspace_exception_handlers",
    "router",
]
