# pyright: strict
"""Project 与 Worktree 表异步数据访问仓储（内聚于 `services/workspace`）。"""

from __future__ import annotations

import json
from collections.abc import Sequence
from enum import Enum
from typing import Any

from sqlalchemy import delete, select, update
from sqlalchemy.ext.asyncio import AsyncSession
from sqlalchemy.orm import InstrumentedAttribute

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError, RevisionConflictError
from ello.models.base import Base
from ello.models.enums import (
    ID_PREFIX_PROJECT,
    ID_PREFIX_WORKTREE,
    KanbanStatus,
    SleepState,
    generate_id,
)
from ello.models.workspace import ProjectRow, WorktreeRow


class UnsetType(Enum):
    """区分字段未传入（保持原值）与显式传入 None（清空）的哨兵枚举。"""

    UNSET = "UNSET"


UNSET = UnsetType.UNSET
type Unset = UnsetType


def dumps_json(value: Any) -> str:
    """将结构化对象序列化为紧凑 UTF-8 JSON 字符串。"""
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


def rowcount_of(result: Any) -> int:
    """安全提取 SQLAlchemy Result 的受影响行数。"""
    raw = getattr(result, "rowcount", 0)
    return int(raw) if isinstance(raw, int) and raw > 0 else 0


async def update_with_revision[ModelT: Base](
    session: AsyncSession,
    *,
    model: type[ModelT],
    pk_attr: InstrumentedAttribute[str],
    rev_attr: InstrumentedAttribute[int],
    entity_name: str,
    entity_id: str,
    expected_revision: int,
    values: dict[str, Any],
) -> ModelT:
    """执行带乐观锁版本号 CAS 的原子更新，冲突时精准区分 404 与 409。"""
    next_revision = expected_revision + 1
    stmt = (
        update(model)
        .where(pk_attr == entity_id, rev_attr == expected_revision)
        .values(**values, revision=next_revision)
    )
    result = await session.execute(stmt)
    if rowcount_of(result) == 0:
        current_rev = (await session.execute(select(rev_attr).where(pk_attr == entity_id))).scalar_one_or_none()
        if current_rev is None:
            raise ResourceNotFoundError(entity=entity_name, entity_id=entity_id)
        raise RevisionConflictError(
            entity=entity_name,
            entity_id=entity_id,
            expected_revision=expected_revision,
            current_revision=int(current_rev),
        )
    row = await session.get(model, entity_id, populate_existing=True)
    if row is None:
        raise ResourceNotFoundError(entity=entity_name, entity_id=entity_id)
    return row


class ProjectRepository:
    """封装 `projects` 表的强类型异步读写、嵌套多仓清单与乐观锁更新。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get(self, project_id: str) -> ProjectRow | None:
        """按主键查询 Project。"""
        async with self.db.read_session() as session:
            return await session.get(ProjectRow, project_id)

    async def get_by_root_path(self, root_path: str) -> ProjectRow | None:
        """按规范绝对路径查询 Project。"""
        async with self.db.read_session() as session:
            stmt = select(ProjectRow).where(ProjectRow.root_path == root_path)
            return (await session.execute(stmt)).scalar_one_or_none()

    async def list(self, *, include_archived: bool = False, limit: int = 50) -> list[ProjectRow]:
        """列举受管 Project。"""
        async with self.db.read_session() as session:
            stmt = select(ProjectRow)
            if not include_archived:
                stmt = stmt.where(ProjectRow.archived_at.is_(None))
            stmt = stmt.order_by(ProjectRow.updated_at.desc(), ProjectRow.id.desc()).limit(limit)
            return list((await session.execute(stmt)).scalars().all())

    async def create(
        self,
        *,
        name: str,
        root_path: str,
        project_id: str | None = None,
        host_id: str = "local",
        is_git_repo: bool = False,
        nested_repos: Sequence[str] = (),
        default_branch: str | None = None,
        repo_remote: str | None = None,
        git_provider: str | None = None,
        default_bot_id: str | None = None,
        gh_account_json: str | None = None,
    ) -> ProjectRow:
        """注册新 Project 并登记增量变更。"""
        now = self.db.now()
        pid = project_id or generate_id(ID_PREFIX_PROJECT)
        async with self.db.uow() as uow:
            row = ProjectRow(
                id=pid,
                name=name,
                root_path=root_path,
                host_id=host_id,
                is_git_repo=int(is_git_repo),
                nested_repos_json=dumps_json(list(nested_repos)),
                default_branch=default_branch,
                repo_remote=repo_remote,
                git_provider=git_provider,
                default_bot_id=default_bot_id,
                gh_account_json=gh_account_json,
                revision=1,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track("project", "created", pid, scope={"project_id": pid}, revision=1, patch={"name": name})
            return row

    async def update(
        self,
        project_id: str,
        *,
        expected_revision: int,
        name: str | Unset = UNSET,
        is_git_repo: bool | Unset = UNSET,
        nested_repos: Sequence[str] | Unset = UNSET,
        default_branch: str | Unset | None = UNSET,
        repo_remote: str | Unset | None = UNSET,
        git_provider: str | Unset | None = UNSET,
        default_bot_id: str | Unset | None = UNSET,
        archived_at: str | Unset | None = UNSET,
        gh_account_json: str | Unset | None = UNSET,
    ) -> ProjectRow:
        """按乐观锁 `expected_revision` 更新 Project 元数据。"""
        values: dict[str, Any] = {"updated_at": self.db.now()}
        patch: dict[str, Any] = {}
        for key, val in (
            ("name", name),
            ("default_branch", default_branch),
            ("repo_remote", repo_remote),
            ("git_provider", git_provider),
            ("default_bot_id", default_bot_id),
            ("archived_at", archived_at),
            ("gh_account_json", gh_account_json),
        ):
            if not isinstance(val, UnsetType):
                values[key] = val
                patch[key] = val
        if not isinstance(is_git_repo, UnsetType):
            values["is_git_repo"] = int(is_git_repo)
            patch["is_git_repo"] = is_git_repo
        if not isinstance(nested_repos, UnsetType):
            repos_list = list(nested_repos)
            values["nested_repos_json"] = dumps_json(repos_list)
            patch["nested_repos"] = repos_list

        async with self.db.uow() as uow:
            row = await update_with_revision(
                uow.session,
                model=ProjectRow,
                pk_attr=ProjectRow.id,
                rev_attr=ProjectRow.revision,
                entity_name="project",
                entity_id=project_id,
                expected_revision=expected_revision,
                values=values,
            )
            uow.track(
                "project",
                "updated",
                project_id,
                scope={"project_id": project_id},
                revision=row.revision,
                patch=patch,
            )
            return row

    async def delete(self, project_id: str) -> None:
        """从控制面取消托管指定 Project（不触碰用户磁盘仓库）。"""
        async with self.db.uow() as uow:
            result = await uow.session.execute(delete(ProjectRow).where(ProjectRow.id == project_id))
            if rowcount_of(result) == 0:
                raise ResourceNotFoundError(entity="project", entity_id=project_id)
            uow.track("project", "deleted", project_id, scope={"project_id": project_id})


class WorktreeRepository:
    """封装 `worktrees` 表的强类型异步读写、Bot 归属移交与休眠状态更新。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get(self, worktree_id: str) -> WorktreeRow | None:
        """按主键查询 Worktree。"""
        async with self.db.read_session() as session:
            return await session.get(WorktreeRow, worktree_id)

    async def get_by_path(self, path: str) -> WorktreeRow | None:
        """按规范绝对路径查询 Worktree。"""
        async with self.db.read_session() as session:
            stmt = select(WorktreeRow).where(WorktreeRow.path == path)
            return (await session.execute(stmt)).scalar_one_or_none()

    async def list_by_project(
        self,
        project_id: str,
        *,
        hide_bot_workspaces: bool = False,
        limit: int = 100,
    ) -> list[WorktreeRow]:
        """按 Project 查询 Worktree 列表，支持按 `owner_bot_id` 去重。"""
        async with self.db.read_session() as session:
            stmt = select(WorktreeRow).where(WorktreeRow.project_id == project_id)
            if hide_bot_workspaces:
                stmt = stmt.where(WorktreeRow.owner_bot_id.is_(None))
            stmt = stmt.order_by(WorktreeRow.is_primary.desc(), WorktreeRow.updated_at.desc()).limit(limit)
            return list((await session.execute(stmt)).scalars().all())

    async def list_by_owner_bot(self, bot_id: str, *, limit: int = 100) -> list[WorktreeRow]:
        """查询归属指定 Bot 的 Worktree 列表。"""
        async with self.db.read_session() as session:
            stmt = (
                select(WorktreeRow)
                .where(WorktreeRow.owner_bot_id == bot_id)
                .order_by(WorktreeRow.updated_at.desc())
                .limit(limit)
            )
            return list((await session.execute(stmt)).scalars().all())

    async def create(
        self,
        *,
        project_id: str,
        path: str,
        worktree_id: str | None = None,
        repo_rel_path: str = "",
        branch: str = "",
        base_branch: str | None = None,
        is_primary: bool = False,
        owner_bot_id: str | None = None,
        parent_worktree_id: str | None = None,
        display_name: str | None = None,
        emoji: str | None = None,
        kanban_status: KanbanStatus = "in_progress",
        sleep_state: SleepState = "active",
        notes_md: str = "",
        linked_refs: Sequence[dict[str, Any]] = (),
    ) -> WorktreeRow:
        """创建 Worktree 记录并登记变更。"""
        now = self.db.now()
        wid = worktree_id or generate_id(ID_PREFIX_WORKTREE)
        async with self.db.uow() as uow:
            row = WorktreeRow(
                id=wid,
                project_id=project_id,
                repo_rel_path=repo_rel_path,
                path=path,
                branch=branch,
                base_branch=base_branch,
                is_primary=int(is_primary),
                owner_bot_id=owner_bot_id,
                parent_worktree_id=parent_worktree_id,
                display_name=display_name,
                emoji=emoji,
                kanban_status=kanban_status,
                sleep_state=sleep_state,
                notes_md=notes_md,
                linked_refs_json=dumps_json(list(linked_refs)),
                revision=1,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            scope: dict[str, Any] = {"project_id": project_id, "worktree_id": wid}
            if owner_bot_id is not None:
                scope["bot_id"] = owner_bot_id
            uow.track("worktree", "created", wid, scope=scope, revision=1, patch={"branch": branch})
            return row

    async def update(
        self,
        worktree_id: str,
        *,
        expected_revision: int,
        branch: str | Unset = UNSET,
        base_branch: str | Unset | None = UNSET,
        owner_bot_id: str | Unset | None = UNSET,
        parent_worktree_id: str | Unset | None = UNSET,
        display_name: str | Unset | None = UNSET,
        emoji: str | Unset | None = UNSET,
        kanban_status: KanbanStatus | Unset = UNSET,
        sleep_state: SleepState | Unset = UNSET,
        notes_md: str | Unset = UNSET,
        linked_refs: Sequence[dict[str, Any]] | Unset = UNSET,
    ) -> WorktreeRow:
        """按乐观锁 `expected_revision` 更新 Worktree 元数据、归属 Bot 或休眠状态。"""
        values: dict[str, Any] = {"updated_at": self.db.now()}
        patch: dict[str, Any] = {}
        for key, val in (
            ("branch", branch),
            ("base_branch", base_branch),
            ("owner_bot_id", owner_bot_id),
            ("parent_worktree_id", parent_worktree_id),
            ("display_name", display_name),
            ("emoji", emoji),
            ("kanban_status", kanban_status),
            ("sleep_state", sleep_state),
            ("notes_md", notes_md),
        ):
            if not isinstance(val, UnsetType):
                values[key] = val
                patch[key] = val
        if not isinstance(linked_refs, UnsetType):
            refs_list = list(linked_refs)
            values["linked_refs_json"] = dumps_json(refs_list)
            patch["linked_refs"] = refs_list

        async with self.db.uow() as uow:
            row = await update_with_revision(
                uow.session,
                model=WorktreeRow,
                pk_attr=WorktreeRow.id,
                rev_attr=WorktreeRow.revision,
                entity_name="worktree",
                entity_id=worktree_id,
                expected_revision=expected_revision,
                values=values,
            )
            scope: dict[str, Any] = {"project_id": row.project_id, "worktree_id": worktree_id}
            if row.owner_bot_id is not None:
                scope["bot_id"] = row.owner_bot_id
            uow.track("worktree", "updated", worktree_id, scope=scope, revision=row.revision, patch=patch)
            return row

    async def delete(self, worktree_id: str) -> None:
        """删除指定 Worktree 记录。"""
        async with self.db.uow() as uow:
            existing = await uow.session.get(WorktreeRow, worktree_id)
            if existing is None:
                raise ResourceNotFoundError(entity="worktree", entity_id=worktree_id)
            project_id = existing.project_id
            await uow.session.execute(delete(WorktreeRow).where(WorktreeRow.id == worktree_id))
            uow.track("worktree", "deleted", worktree_id, scope={"project_id": project_id, "worktree_id": worktree_id})


__all__ = [
    "UNSET",
    "ProjectRepository",
    "Unset",
    "UnsetType",
    "WorktreeRepository",
    "dumps_json",
    "rowcount_of",
    "update_with_revision",
]
