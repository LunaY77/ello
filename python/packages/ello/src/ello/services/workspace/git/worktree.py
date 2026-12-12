# pyright: strict
"""Worktree 生命周期管理操作集：创建、更新、脏检查删除、休眠/唤醒与零中断 Bot 移交。"""

from __future__ import annotations

import asyncio
import os
from collections.abc import Sequence
from pathlib import Path
from typing import Any, cast

from sqlalchemy import CursorResult, delete, select, tuple_

from ello.core.errors import ResourceNotFoundError, RevisionConflictError
from ello.models.enums import KanbanStatus, WorktreeLeaseMode
from ello.models.session import RunRow, SessionRow
from ello.models.workspace import RetiredWorktreeNameRow, WorktreeLeaseRow, WorktreeRow
from ello.services.workspace._subprocess import (
    decode_cursor_parts,
    encode_cursor,
    validate_git_ref_arg,
)
from ello.services.workspace.errors import (
    InvalidWorkspacePathError,
    WorkspaceConflictError,
)
from ello.services.workspace.git.models import (
    GitWorktreeListItem,
    HandoverHarnessPolicy,
    LinkedRef,
    OnWorktreeSleepCallback,
    WorktreeHandoverResult,
    WorktreeInfo,
    decode_json_list_str,
    decode_linked_refs,
    json_str_list,
    merge_pr_url_into_refs,
    worktree_row_to_info,
)
from ello.services.workspace.git.runner import GitCommandRunner
from ello.services.workspace.git.status import parse_worktree_porcelain
from ello.services.workspace.git.worktree_helpers import (
    assert_worktree_clean,
    create_disk_worktrees,
    resolve_create_targets,
)
from ello.services.workspace.repository import UNSET, Unset, UnsetType


class GitWorktreeOps:
    """Git Worktree 创建、分页查询、清理、休眠/唤醒与零中断移交操作集。"""

    def __init__(
        self,
        ctx: GitCommandRunner,
        *,
        worktrees_base_dir: Path | None = None,
        on_worktree_sleep: OnWorktreeSleepCallback | None = None,
    ) -> None:
        self._ctx = ctx
        self._worktrees_base_dir = worktrees_base_dir
        self._on_worktree_sleep = on_worktree_sleep

    async def list_worktrees(
        self,
        project_id: str,
        *,
        hide_bot_workspaces: bool = False,
        cursor: str | None = None,
        limit: int = 50,
    ) -> tuple[list[WorktreeInfo], str | None, bool]:
        """按 Project 游标分页查询 Worktree 列表，支持 `hide_bot_workspaces` 去重。"""
        await self._ctx.require_project_row(project_id)
        cursor_parts = decode_cursor_parts(cursor, 3)
        decoded_key: tuple[int, str, str] | None = None
        if cursor_parts is not None:
            if cursor_parts[0] not in ("0", "1"):
                raise InvalidWorkspacePathError("Invalid worktree pagination cursor.")
            decoded_key = (int(cursor_parts[0]), cursor_parts[1], cursor_parts[2])
        async with self._ctx.db.read_session() as session:
            stmt = select(WorktreeRow).where(WorktreeRow.project_id == project_id)
            if hide_bot_workspaces:
                stmt = stmt.where(WorktreeRow.owner_bot_id.is_(None))
            if decoded_key is not None:
                stmt = stmt.where(tuple_(WorktreeRow.is_primary, WorktreeRow.updated_at, WorktreeRow.id) < decoded_key)
            stmt = stmt.order_by(
                WorktreeRow.is_primary.desc(),
                WorktreeRow.updated_at.desc(),
                WorktreeRow.id.desc(),
            ).limit(limit + 1)
            rows = list((await session.execute(stmt)).scalars().all())
        has_more = len(rows) > limit
        page_rows = rows[:limit]
        next_cursor = (
            encode_cursor(page_rows[-1].is_primary, page_rows[-1].updated_at, page_rows[-1].id)
            if has_more and page_rows
            else None
        )
        return ([worktree_row_to_info(r) for r in page_rows], next_cursor, has_more)

    async def get_worktree(self, worktree_id: str) -> WorktreeInfo:
        """查询单个 Worktree 详情。"""
        row = await self._ctx.require_worktree_row(worktree_id)
        return worktree_row_to_info(row)

    async def list_git_worktrees(self, project_id: str, *, repo_rel_path: str = "") -> list[GitWorktreeListItem]:
        """执行 `git worktree list --porcelain` 返回底层 Git Worktree 列表。"""
        project = await self._ctx.require_project_row(project_id)
        repo_dir = await self._ctx.resolve_project_repo_dir(project, repo_rel_path)
        res = await self._ctx.run_git(repo_dir, ["worktree", "list", "--porcelain"])
        return parse_worktree_porcelain(res.stdout_text)

    async def prune_worktrees(self, project_id: str, *, repo_rel_path: str | None = None) -> list[str]:
        """对单仓或项目内全部仓库执行 `git worktree prune`，返回已清理的仓库相对路径列表。"""
        project = await self._ctx.require_project_row(project_id)
        if repo_rel_path is not None:
            targets = [repo_rel_path]
        else:
            targets = [""] if project.is_git_repo else []
            targets.extend(decode_json_list_str(project.nested_repos_json))
        pruned: list[str] = []
        for rel in targets:
            repo_dir = await self._ctx.resolve_project_repo_dir(project, rel)
            await self._ctx.run_git(repo_dir, ["worktree", "prune"])
            pruned.append(rel)
        return pruned

    async def create_worktree(
        self,
        project_id: str,
        *,
        branch: str,
        base_branch: str | None = None,
        create_branch: bool = True,
        start_from_remote: bool = False,
        repo_rel_paths: Sequence[str] | None = None,
        display_name: str | None = None,
        emoji: str | None = None,
        owner_bot_id: str | None = None,
        parent_worktree_id: str | None = None,
    ) -> list[WorktreeInfo]:
        """单仓或多仓协调创建 Git Worktree，失败时自动回滚磁盘半成品并原子写库。"""
        project = await self._ctx.require_project_row(project_id)
        safe_branch = validate_git_ref_arg(branch, label="branch")
        safe_base = validate_git_ref_arg(base_branch, label="base_branch") if base_branch else None
        if owner_bot_id is not None:
            await self._ctx.require_active_bot(owner_bot_id)
        if parent_worktree_id is not None:
            await self._ctx.require_worktree_row(parent_worktree_id)

        targets = resolve_create_targets(project, repo_rel_paths)
        retired_names = await self._list_retired_names(project_id)
        created_on_disk = await create_disk_worktrees(
            self._ctx,
            project,
            targets,
            branch=safe_branch,
            base_branch=safe_base,
            create_branch=create_branch,
            start_from_remote=start_from_remote,
            worktrees_base_dir=self._worktrees_base_dir,
            retired_names=retired_names,
        )

        created_rows: list[WorktreeRow] = []
        async with self._ctx.db.uow():
            for rel_path, _repo_dir, real_wt_path, start_point in created_on_disk:
                wt_name = (
                    f"{display_name} ({rel_path})"
                    if display_name and len(created_on_disk) > 1 and rel_path
                    else display_name
                )
                row = await self._ctx.worktrees.create(
                    project_id=project_id,
                    repo_rel_path=rel_path,
                    path=real_wt_path,
                    branch=safe_branch,
                    base_branch=safe_base or start_point,
                    is_primary=False,
                    owner_bot_id=owner_bot_id,
                    parent_worktree_id=parent_worktree_id,
                    display_name=wt_name,
                    emoji=emoji,
                )
                created_rows.append(row)

        infos = [worktree_row_to_info(row) for row in created_rows]
        for info in infos:
            scope: dict[str, str] = {"project_id": project_id, "worktree_id": info.id}
            if info.owner_bot_id is not None:
                scope["bot_id"] = info.owner_bot_id
            self._ctx.emit_global(
                "worktree",
                info.id,
                "created",
                revision=info.revision,
                payload={"branch": info.branch, "repo_rel_path": info.repo_rel_path},
                scope=scope,
            )
        return infos

    async def update_worktree(
        self,
        worktree_id: str,
        *,
        expected_revision: int,
        display_name: str | Unset | None = UNSET,
        emoji: str | Unset | None = UNSET,
        kanban_status: KanbanStatus | Unset = UNSET,
        notes_md: str | Unset = UNSET,
        pr_url: str | Unset | None = UNSET,
        linked_refs: Sequence[LinkedRef] | Unset = UNSET,
        parent_worktree_id: str | Unset | None = UNSET,
    ) -> WorktreeInfo:
        """按乐观锁 `expected_revision` 更新 Worktree 元数据（支持 `pr_url` 便捷写入 `linked_refs`）。"""
        if not isinstance(parent_worktree_id, UnsetType) and parent_worktree_id is not None:
            if parent_worktree_id == worktree_id:
                raise InvalidWorkspacePathError("Worktree cannot be its own parent.")
            await self._ctx.require_worktree_row(parent_worktree_id)

        resolved_refs: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(linked_refs, UnsetType):
            resolved_refs = [ref.model_dump(exclude_none=True) for ref in linked_refs]
            if not isinstance(pr_url, UnsetType):
                existing_models = [LinkedRef.model_validate(item) for item in resolved_refs]
                resolved_refs = merge_pr_url_into_refs(existing_models, pr_url)
        elif not isinstance(pr_url, UnsetType):
            current = await self._ctx.require_worktree_row(worktree_id)
            resolved_refs = merge_pr_url_into_refs(decode_linked_refs(current.linked_refs_json), pr_url)

        row = await self._ctx.worktrees.update(
            worktree_id,
            expected_revision=expected_revision,
            display_name=display_name,
            emoji=emoji,
            kanban_status=kanban_status,
            notes_md=notes_md,
            linked_refs=resolved_refs,
            parent_worktree_id=parent_worktree_id,
        )
        info = worktree_row_to_info(row)
        self._ctx.emit_global(
            "worktree",
            info.id,
            "updated",
            revision=info.revision,
            payload={"display_name": info.display_name, "kanban_status": info.kanban_status, "pr_url": info.pr_url},
            scope={"project_id": info.project_id, "worktree_id": info.id},
        )
        return info

    async def delete_worktree(
        self,
        worktree_id: str,
        *,
        force: bool = False,
        delete_branch: bool = False,
    ) -> None:
        """移除非主 Git Worktree；删除前执行脏工作区检查（除非显式 `force=True`）。"""
        wt = await self._ctx.require_worktree_row(worktree_id)
        if wt.is_primary:
            raise WorkspaceConflictError(
                "Primary project worktree cannot be deleted directly; unregister the project instead.",
                details={"worktree_id": worktree_id},
            )
        project = await self._ctx.require_project_row(wt.project_id)
        repo_dir = await self._ctx.resolve_project_repo_dir(project, wt.repo_rel_path)

        await self._assert_no_active_lease_or_run(worktree_id, allow_force_lease=force)

        async with self._ctx.repo_lock(repo_dir):
            wt_exists = await asyncio.to_thread(os.path.isdir, wt.path)
            if wt_exists and not force:
                await assert_worktree_clean(self._ctx, worktree_id, wt.path)

            if wt_exists:
                remove_args = ["worktree", "remove"]
                if force:
                    remove_args.append("--force")
                remove_args.extend(["--", wt.path])
                await self._ctx.run_git(repo_dir, remove_args)
            await self._ctx.run_git(repo_dir, ["worktree", "prune"], check=False)

            if delete_branch and wt.branch:
                flag = "-D" if force else "-d"
                await self._ctx.run_git(repo_dir, ["branch", flag, "--", wt.branch], check=False)

        dir_basename = Path(wt.path).name
        now = self._ctx.db.now()
        async with self._ctx.db.uow() as uow:
            await self._ctx.worktrees.delete(worktree_id)
            if dir_basename:
                existing_retired = await uow.session.get(
                    RetiredWorktreeNameRow,
                    {"project_id": wt.project_id, "dir_basename": dir_basename},
                )
                if existing_retired is None:
                    uow.session.add(
                        RetiredWorktreeNameRow(
                            project_id=wt.project_id,
                            dir_basename=dir_basename,
                            retired_at=now,
                        )
                    )
        self._ctx.emit_global(
            "worktree",
            worktree_id,
            "deleted",
            scope={"project_id": wt.project_id, "worktree_id": worktree_id},
        )

    async def _list_retired_names(self, project_id: str) -> frozenset[str]:
        """读取指定项目已删除 Worktree 的永久避让目录名集合。"""
        async with self._ctx.db.read_session() as session:
            rows = (
                (
                    await session.execute(
                        select(RetiredWorktreeNameRow.dir_basename).where(
                            RetiredWorktreeNameRow.project_id == project_id
                        )
                    )
                )
                .scalars()
                .all()
            )
        return frozenset(rows)

    async def _assert_no_active_lease_or_run(self, worktree_id: str, *, allow_force_lease: bool) -> None:
        """删除 Worktree 前强检活跃租约与运行中 Run，杜绝误删正在使用的工作区。"""
        now = self._ctx.db.now()
        async with self._ctx.db.read_session() as session:
            active_run_ids = list(
                (
                    await session.execute(
                        select(RunRow.id)
                        .join(SessionRow, RunRow.session_id == SessionRow.id)
                        .where(
                            SessionRow.worktree_id == worktree_id,
                            RunRow.status.in_(("queued", "running", "waiting_for_user", "waiting_for_peer")),
                        )
                        .limit(5)
                    )
                )
                .scalars()
                .all()
            )
            if active_run_ids:
                raise WorkspaceConflictError(
                    f"Worktree '{worktree_id}' has active run(s) and cannot be deleted.",
                    details={"worktree_id": worktree_id, "active_run_ids": list(active_run_ids)},
                )
            active_leases = [
                row
                for row in (
                    await session.execute(select(WorktreeLeaseRow).where(WorktreeLeaseRow.worktree_id == worktree_id))
                )
                .scalars()
                .all()
                if row.expires_at is None or row.expires_at > now
            ]
            if active_leases and not allow_force_lease:
                first_lease = active_leases[0]
                raise WorkspaceConflictError(
                    f"Worktree '{worktree_id}' holds {len(active_leases)} active '{first_lease.mode}' lease(s).",
                    details={
                        "worktree_id": worktree_id,
                        "lease_mode": first_lease.mode,
                        "active_lease_count": len(active_leases),
                        "holder_dispatch_id": first_lease.holder_dispatch_id,
                        "holder_session_id": first_lease.holder_session_id,
                    },
                )

    @staticmethod
    def _build_holder_key(holder_dispatch_id: str | None, holder_session_id: str | None) -> str:
        if holder_dispatch_id:
            return f"dispatch:{holder_dispatch_id}"
        if holder_session_id:
            return f"session:{holder_session_id}"
        return "anonymous"

    async def acquire_lease(
        self,
        worktree_id: str,
        *,
        holder_dispatch_id: str | None = None,
        holder_session_id: str | None = None,
        mode: WorktreeLeaseMode = "exclusive",
        expires_at: str | None = None,
    ) -> WorktreeLeaseRow:
        """在原子事务内申请 Worktree 排他/共享只读租约；支持多持有者 `shared_readonly`，写租约冲突抛 409。"""
        await self._ctx.require_worktree_row(worktree_id)
        now = self._ctx.db.now()
        holder_key = self._build_holder_key(holder_dispatch_id, holder_session_id)
        async with self._ctx.db.uow() as uow:
            existing_rows = list(
                (await uow.session.execute(select(WorktreeLeaseRow).where(WorktreeLeaseRow.worktree_id == worktree_id)))
                .scalars()
                .all()
            )
            own_row: WorktreeLeaseRow | None = None
            for row in existing_rows:
                is_expired = row.expires_at is not None and row.expires_at <= now
                if is_expired:
                    await uow.session.delete(row)
                    continue
                if row.holder_key == holder_key:
                    own_row = row
                    continue
                if row.mode == "exclusive" or mode == "exclusive":
                    raise WorkspaceConflictError(
                        f"Worktree '{worktree_id}' already has an active '{row.mode}' lease.",
                        details={
                            "worktree_id": worktree_id,
                            "existing_mode": row.mode,
                            "requested_mode": mode,
                            "holder_dispatch_id": row.holder_dispatch_id,
                            "holder_session_id": row.holder_session_id,
                        },
                    )
            if own_row is not None:
                own_row.holder_dispatch_id = holder_dispatch_id
                own_row.holder_session_id = holder_session_id
                own_row.mode = mode
                own_row.acquired_at = now
                own_row.expires_at = expires_at
                await uow.session.flush()
                return own_row

            lease = WorktreeLeaseRow(
                worktree_id=worktree_id,
                holder_key=holder_key,
                holder_dispatch_id=holder_dispatch_id,
                holder_session_id=holder_session_id,
                mode=mode,
                acquired_at=now,
                expires_at=expires_at,
            )
            uow.session.add(lease)
            await uow.session.flush()
            return lease

    async def get_lease(self, worktree_id: str) -> WorktreeLeaseRow | None:
        """查询指定 Worktree 当前有效主租约（若存在多条只读租约返回最早一条，无有效租约返回 None）。"""
        leases = await self.list_leases(worktree_id)
        return leases[0] if leases else None

    async def list_leases(self, worktree_id: str) -> list[WorktreeLeaseRow]:
        """查询指定 Worktree 全部有效租约（自动过滤已过期租约）。"""
        batch = await self.get_leases_for_worktrees([worktree_id])
        return batch.get(worktree_id, [])

    async def get_leases_for_worktrees(self, worktree_ids: Sequence[str]) -> dict[str, list[WorktreeLeaseRow]]:
        """批量查询多个 Worktree 的有效租约映射（单次 `IN` 查询，消除 N+1）。"""
        if not worktree_ids:
            return {}
        now = self._ctx.db.now()
        async with self._ctx.db.read_session() as session:
            rows = list(
                (
                    await session.execute(
                        select(WorktreeLeaseRow)
                        .where(WorktreeLeaseRow.worktree_id.in_(list(worktree_ids)))
                        .order_by(WorktreeLeaseRow.acquired_at.asc(), WorktreeLeaseRow.holder_key.asc())
                    )
                )
                .scalars()
                .all()
            )
        grouped: dict[str, list[WorktreeLeaseRow]] = {}
        for row in rows:
            if row.expires_at is not None and row.expires_at <= now:
                continue
            grouped.setdefault(row.worktree_id, []).append(row)
        return grouped

    async def release_lease(
        self,
        worktree_id: str,
        *,
        holder_dispatch_id: str | None = None,
        holder_session_id: str | None = None,
        force: bool = False,
    ) -> bool:
        """释放指定 Worktree 租约；非持有方或无 holder 标识且未传 `force=True` 时拒绝释放。"""
        async with self._ctx.db.uow() as uow:
            existing_rows = list(
                (await uow.session.execute(select(WorktreeLeaseRow).where(WorktreeLeaseRow.worktree_id == worktree_id)))
                .scalars()
                .all()
            )
            if not existing_rows:
                return False
            if force:
                for row in existing_rows:
                    await uow.session.delete(row)
                return True
            if holder_dispatch_id is None and holder_session_id is None:
                raise WorkspaceConflictError(
                    f"Releasing lease for worktree '{worktree_id}' requires holder_dispatch_id or holder_session_id.",
                    details={"worktree_id": worktree_id},
                )
            matched = [
                row
                for row in existing_rows
                if (holder_dispatch_id is not None and row.holder_dispatch_id == holder_dispatch_id)
                or (
                    holder_dispatch_id is None
                    and holder_session_id is not None
                    and row.holder_session_id == holder_session_id
                )
            ]
            if not matched:
                first_row = existing_rows[0]
                raise WorkspaceConflictError(
                    f"Worktree '{worktree_id}' lease is held by another holder.",
                    details={
                        "worktree_id": worktree_id,
                        "holder_dispatch_id": first_row.holder_dispatch_id,
                        "holder_session_id": first_row.holder_session_id,
                    },
                )
            for row in matched:
                await uow.session.delete(row)
            return True

    async def release_leases_for_dispatch(self, dispatch_id: str) -> int:
        """按 `dispatch_id` 批量释放关联的 Worktree 租约（用于任务终态/熔断/改派清理）。"""
        async with self._ctx.db.uow() as uow:
            res = cast(
                CursorResult[object],
                await uow.session.execute(
                    delete(WorktreeLeaseRow).where(WorktreeLeaseRow.holder_dispatch_id == dispatch_id)
                ),
            )
            return int(res.rowcount or 0)

    async def sleep_worktree(self, worktree_id: str, *, expected_revision: int | None = None) -> WorktreeInfo:
        """休眠 Worktree（调用可选停机钩子清理空闲 PTY/Watcher，完整保留磁盘目录）。"""
        wt = await self._ctx.require_worktree_row(worktree_id)
        rev = wt.revision if expected_revision is None else expected_revision
        if wt.sleep_state != "sleeping" and self._on_worktree_sleep is not None:
            await self._on_worktree_sleep(worktree_id)
        row = await self._ctx.worktrees.update(worktree_id, expected_revision=rev, sleep_state="sleeping")
        info = worktree_row_to_info(row)
        self._ctx.emit_global(
            "worktree",
            info.id,
            "updated",
            revision=info.revision,
            payload={"sleep_state": info.sleep_state},
            scope={"project_id": info.project_id, "worktree_id": info.id},
        )
        return info

    async def wake_worktree(self, worktree_id: str, *, expected_revision: int | None = None) -> WorktreeInfo:
        """唤醒处于休眠态的 Worktree。"""
        wt = await self._ctx.require_worktree_row(worktree_id)
        rev = wt.revision if expected_revision is None else expected_revision
        row = await self._ctx.worktrees.update(worktree_id, expected_revision=rev, sleep_state="active")
        info = worktree_row_to_info(row)
        self._ctx.emit_global(
            "worktree",
            info.id,
            "updated",
            revision=info.revision,
            payload={"sleep_state": info.sleep_state},
            scope={"project_id": info.project_id, "worktree_id": info.id},
        )
        return info

    async def handover_worktree(
        self,
        worktree_id: str,
        *,
        target_bot_id: str,
        instruction: str | None = None,
        harness_policy: HandoverHarnessPolicy = "keep_current",
        expected_revision: int | None = None,
    ) -> WorktreeHandoverResult:
        """零中断移交 Worktree 及其绑定活跃会话至目标 Bot（单短事务原子更新，不中断运行中 Run）。"""
        target_bot = await self._ctx.require_active_bot(target_bot_id)
        now = self._ctx.db.now()
        transferred_ids: list[str] = []

        async with self._ctx.db.uow() as uow:
            wt = await uow.session.get(WorktreeRow, worktree_id)
            if wt is None:
                raise ResourceNotFoundError(entity="worktree", entity_id=worktree_id)
            if expected_revision is not None and wt.revision != expected_revision:
                raise RevisionConflictError(
                    entity="worktree",
                    entity_id=worktree_id,
                    expected_revision=expected_revision,
                    current_revision=wt.revision,
                )
            wt.owner_bot_id = target_bot_id
            wt.revision += 1
            wt.updated_at = now

            sess_stmt = select(SessionRow).where(
                SessionRow.worktree_id == worktree_id,
                SessionRow.archived_at.is_(None),
                SessionRow.session_kind != "home",
            )
            sessions = list((await uow.session.execute(sess_stmt)).scalars().all())
            for sess in sessions:
                sess.bot_id = target_bot_id
                if harness_policy == "switch_on_next_turn" and target_bot.default_harness_id != sess.harness_id:
                    sess.pending_harness_switch = target_bot.default_harness_id
                sess.revision += 1
                sess.updated_at = now
                transferred_ids.append(sess.id)
                uow.track(
                    "session",
                    "updated",
                    sess.id,
                    scope={
                        "bot_id": target_bot_id,
                        "project_id": wt.project_id,
                        "worktree_id": worktree_id,
                        "session_id": sess.id,
                    },
                    revision=sess.revision,
                    patch={"bot_id": target_bot_id, "harness_policy": harness_policy},
                )
            await uow.session.flush()
            uow.track(
                "worktree",
                "updated",
                worktree_id,
                scope={"project_id": wt.project_id, "worktree_id": worktree_id, "bot_id": target_bot_id},
                revision=wt.revision,
                patch={"owner_bot_id": target_bot_id, "transferred_session_ids": transferred_ids},
            )
            wt_info = worktree_row_to_info(wt)

        self._ctx.emit_global(
            "worktree",
            wt_info.id,
            "updated",
            revision=wt_info.revision,
            payload={
                "owner_bot_id": target_bot_id,
                "transferred_session_ids": json_str_list(transferred_ids),
            },
            scope={"project_id": wt_info.project_id, "worktree_id": wt_info.id, "bot_id": target_bot_id},
        )
        return WorktreeHandoverResult(
            worktree=wt_info,
            target_bot_id=target_bot_id,
            transferred_session_ids=transferred_ids,
            harness_policy=harness_policy,
            instruction=instruction,
        )


__all__ = ["GitWorktreeOps"]
