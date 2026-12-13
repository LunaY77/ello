# pyright: strict
"""受管 Project 生命周期操作集：注册、查询、游标分页、乐观锁更新与取消托管。"""

from __future__ import annotations

import asyncio
import os

from sqlalchemy import select, tuple_

from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.models.workspace import ProjectRow
from ello.services.workspace._subprocess import decode_pair_cursor, encode_cursor
from ello.services.workspace.dirs import DirectoryBrowser
from ello.services.workspace.errors import InvalidWorkspacePathError, WorkspaceConflictError
from ello.services.workspace.git.models import (
    ProjectInfo,
    exists_and_is_dir_sync,
    expand_and_realpath_sync,
    project_row_to_info,
)
from ello.services.workspace.git.runner import GitCommandRunner
from ello.services.workspace.git.status import GitStatusOps
from ello.services.workspace.repository import UNSET, Unset, UnsetType


class GitProjectOps:
    """受管 Project CRUD 与嵌套多仓注册操作集。"""

    def __init__(
        self,
        ctx: GitCommandRunner,
        status_ops: GitStatusOps,
        *,
        browser: DirectoryBrowser | None = None,
    ) -> None:
        self._ctx = ctx
        self._status = status_ops
        self._browser = browser

    async def register_project(
        self,
        *,
        root_path: str,
        name: str | None = None,
        default_bot_id: str | None = None,
        host_id: str = "local",
    ) -> ProjectInfo:
        """注册本地目录为受管 Project，自动发现嵌套多仓并原子创建主 Worktree。"""
        if self._browser is not None:
            real_root = await self._browser.normalize_dir_path(root_path)
        else:
            real_root = await asyncio.to_thread(expand_and_realpath_sync, root_path)
            exists, is_dir = await asyncio.to_thread(exists_and_is_dir_sync, real_root)
            if not exists:
                raise ResourceNotFoundError(entity="directory", entity_id=real_root)
            if not is_dir:
                raise InvalidWorkspacePathError("Project root_path must be a directory.", details={"path": real_root})

        existing = await self._ctx.projects.get_by_root_path(real_root)
        if existing is not None:
            raise WorkspaceConflictError(
                f"Project already registered for path: {real_root}",
                details={"project_id": existing.id, "root_path": real_root},
            )

        if default_bot_id is not None:
            await self._ctx.require_active_bot(default_bot_id)

        discovered = await self._status.discover_nested_repos(real_root)
        root_repo = next((repo for repo in discovered if repo.rel_path == ""), None)
        nested_rel_paths = [repo.rel_path for repo in discovered if repo.rel_path != ""]
        project_name = (name.strip() if name else "") or os.path.basename(real_root) or real_root

        async with self._ctx.db.uow():
            project_row = await self._ctx.projects.create(
                name=project_name,
                root_path=real_root,
                host_id=host_id,
                is_git_repo=root_repo is not None,
                nested_repos=nested_rel_paths,
                default_branch=root_repo.default_branch if root_repo is not None else None,
                repo_remote=root_repo.remote_url if root_repo is not None else None,
                git_provider=root_repo.git_provider if root_repo is not None else None,
                default_bot_id=default_bot_id,
            )
            wt_row = await self._ctx.worktrees.create(
                project_id=project_row.id,
                repo_rel_path="",
                path=real_root,
                branch=root_repo.branch if root_repo is not None else "",
                base_branch=root_repo.default_branch if root_repo is not None else None,
                is_primary=True,
            )

        info = project_row_to_info(project_row)
        self._ctx.emit_global(
            "project",
            info.id,
            "created",
            revision=info.revision,
            payload={"name": info.name, "nested_repos_count": len(info.nested_repos)},
            scope={"project_id": info.id},
        )
        self._ctx.emit_global(
            "worktree",
            wt_row.id,
            "created",
            revision=wt_row.revision,
            payload={"branch": wt_row.branch, "is_primary": True},
            scope={"project_id": info.id, "worktree_id": wt_row.id},
        )
        log.info(
            "已注册受管 Project",
            event_name="workspace_project_registered",
            project_id=info.id,
            path=info.root_path,
            nested_repos=len(info.nested_repos),
        )
        return info

    async def get_project(self, project_id: str) -> ProjectInfo:
        """查询单个受管 Project，不存在时抛出 404。"""
        row = await self._ctx.require_project_row(project_id)
        return project_row_to_info(row)

    async def list_projects(
        self,
        *,
        include_archived: bool = False,
        cursor: str | None = None,
        limit: int = 50,
    ) -> tuple[list[ProjectInfo], str | None, bool]:
        """按 `(updated_at DESC, id DESC)` 游标分页列举受管 Project。"""
        decoded = decode_pair_cursor(cursor)
        async with self._ctx.db.read_session() as session:
            stmt = select(ProjectRow)
            if not include_archived:
                stmt = stmt.where(ProjectRow.archived_at.is_(None))
            if decoded is not None:
                stmt = stmt.where(tuple_(ProjectRow.updated_at, ProjectRow.id) < (decoded[0], decoded[1]))
            stmt = stmt.order_by(ProjectRow.updated_at.desc(), ProjectRow.id.desc()).limit(limit + 1)
            rows = list((await session.execute(stmt)).scalars().all())
        has_more = len(rows) > limit
        page_rows = rows[:limit]
        next_cursor = encode_cursor(page_rows[-1].updated_at, page_rows[-1].id) if has_more and page_rows else None
        return ([project_row_to_info(r) for r in page_rows], next_cursor, has_more)

    async def update_project(
        self,
        project_id: str,
        *,
        expected_revision: int,
        name: str | Unset = UNSET,
        default_bot_id: str | Unset | None = UNSET,
        default_branch: str | Unset | None = UNSET,
        archived_at: str | Unset | None = UNSET,
        gh_account_json: str | Unset | None = UNSET,
    ) -> ProjectInfo:
        """按乐观锁 `expected_revision` 更新 Project 元数据。"""
        if not isinstance(default_bot_id, UnsetType) and default_bot_id is not None:
            await self._ctx.require_active_bot(default_bot_id)
        row = await self._ctx.projects.update(
            project_id,
            expected_revision=expected_revision,
            name=name,
            default_bot_id=default_bot_id,
            default_branch=default_branch,
            archived_at=archived_at,
            gh_account_json=gh_account_json,
        )
        info = project_row_to_info(row)
        self._ctx.emit_global(
            "project",
            info.id,
            "updated",
            revision=info.revision,
            payload={"name": info.name, "default_bot_id": info.default_bot_id},
            scope={"project_id": info.id},
        )
        return info

    async def delete_project(self, project_id: str) -> None:
        """仅从控制面取消托管指定 Project，绝不删除磁盘上的仓库文件。"""
        await self._ctx.projects.delete(project_id)
        self._ctx.emit_global("project", project_id, "deleted", scope={"project_id": project_id})


__all__ = ["GitProjectOps"]
