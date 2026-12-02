# pyright: strict
"""Sessions、DAG session_nodes、session_rewinds 与 session_harness_threads 表 v2 数据访问仓储。"""

from __future__ import annotations

from typing import Any

from sqlalchemy import delete, func, select, update

from ello.core.errors import ResourceNotFoundError
from ello.db.v2_database import V2Database
from ello.db.v2_models import SessionHarnessThreadRow, SessionNodeRow, SessionRewindRow, SessionRow
from ello.db.v2_schema import (
    ID_PREFIX_SESSION,
    ID_PREFIX_SESSION_NODE,
    ID_PREFIX_SESSION_REWIND,
    ComputerTarget,
    ContextBreakdown,
    SessionKind,
    SessionPermissionMode,
    generate_id,
)

from ._base import UNSET, Unset, UnsetType, dumps_json, rowcount_of, update_with_revision


class SessionV2Repository:
    """封装 v2 `sessions` 表的统一读写、乐观锁更新、上下文水位与 btw 转正。"""

    def __init__(self, db: V2Database) -> None:
        self.db = db

    async def get(self, session_id: str) -> SessionRow | None:
        """按主键查询会话。"""
        async with self.db.read_session() as session:
            return await session.get(SessionRow, session_id)

    async def get_home_for_bot(self, bot_id: str) -> SessionRow | None:
        """查询指定 Bot 当前唯一的活跃 Home Chat 会话。"""
        async with self.db.read_session() as session:
            stmt = select(SessionRow).where(
                SessionRow.bot_id == bot_id,
                SessionRow.session_kind == "home",
                SessionRow.archived_at.is_(None),
            )
            return (await session.execute(stmt)).scalar_one_or_none()

    async def list(
        self,
        *,
        bot_id: str | None = None,
        project_id: str | None = None,
        worktree_id: str | None = None,
        session_kind: SessionKind | None = None,
        include_ephemeral: bool = False,
        include_archived: bool = False,
        limit: int = 50,
    ) -> list[SessionRow]:
        """按多维过滤条件查询会话列表。"""
        async with self.db.read_session() as session:
            stmt = select(SessionRow)
            if bot_id is not None:
                stmt = stmt.where(SessionRow.bot_id == bot_id)
            if project_id is not None:
                stmt = stmt.where(SessionRow.project_id == project_id)
            if worktree_id is not None:
                stmt = stmt.where(SessionRow.worktree_id == worktree_id)
            if session_kind is not None:
                stmt = stmt.where(SessionRow.session_kind == session_kind)
            if not include_ephemeral:
                stmt = stmt.where(SessionRow.ephemeral == 0)
            if not include_archived:
                stmt = stmt.where(SessionRow.archived_at.is_(None))
            stmt = stmt.order_by(SessionRow.pinned.desc(), SessionRow.updated_at.desc(), SessionRow.id.desc()).limit(
                limit
            )
            return list((await session.execute(stmt)).scalars().all())

    async def create(
        self,
        *,
        session_kind: SessionKind,
        bot_id: str,
        harness_id: str,
        session_id: str | None = None,
        project_id: str | None = None,
        worktree_id: str | None = None,
        harness_ref: str | None = None,
        parent_session_id: str | None = None,
        parent_call_id: str | None = None,
        forked_from_session_id: str | None = None,
        forked_at_node_id: str | None = None,
        fork_anchor: dict[str, Any] | None = None,
        ephemeral: bool | None = None,
        title: str = "",
        model_override: str | None = None,
        effort_override: str | None = None,
        fast_override: bool | None = None,
        permission_mode_override: SessionPermissionMode | None = None,
        computer_target_override: ComputerTarget | None = None,
        context_window: int = 0,
    ) -> SessionRow:
        """创建统一 v2 会话并登记变更事件。"""
        now = self.db.now()
        sid = session_id or generate_id(ID_PREFIX_SESSION)
        is_ephemeral = (session_kind == "btw") if ephemeral is None else ephemeral
        async with self.db.uow() as uow:
            row = SessionRow(
                id=sid,
                session_kind=session_kind,
                bot_id=bot_id,
                project_id=project_id,
                worktree_id=worktree_id,
                harness_id=harness_id,
                harness_ref=harness_ref,
                parent_session_id=parent_session_id,
                parent_call_id=parent_call_id,
                forked_from_session_id=forked_from_session_id,
                forked_at_node_id=forked_at_node_id,
                fork_anchor_json=dumps_json(fork_anchor) if fork_anchor is not None else None,
                ephemeral=int(is_ephemeral),
                title=title,
                model_override=model_override,
                effort_override=effort_override,
                fast_override=int(fast_override) if fast_override is not None else None,
                permission_mode_override=permission_mode_override,
                computer_target_override=computer_target_override,
                context_window=context_window,
                revision=1,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track(
                "session",
                "created",
                sid,
                scope={"bot_id": bot_id, "project_id": project_id, "worktree_id": worktree_id, "session_id": sid},
                revision=1,
                patch={"session_kind": session_kind, "title": title},
            )
            return row

    async def update(
        self,
        session_id: str,
        *,
        expected_revision: int,
        bot_id: str | Unset = UNSET,
        session_kind: SessionKind | Unset = UNSET,
        ephemeral: bool | Unset = UNSET,
        title: str | Unset = UNSET,
        pinned: bool | Unset = UNSET,
        muted: bool | Unset = UNSET,
        archived_at: str | Unset | None = UNSET,
        last_read_seq: int | Unset = UNSET,
        harness_id: str | Unset = UNSET,
        harness_ref: str | Unset | None = UNSET,
        harness_ref_stale: bool | Unset = UNSET,
        pending_harness_switch: str | Unset | None = UNSET,
        model_override: str | Unset | None = UNSET,
        effort_override: str | Unset | None = UNSET,
        fast_override: bool | Unset | None = UNSET,
        permission_mode_override: SessionPermissionMode | Unset | None = UNSET,
        computer_target_override: ComputerTarget | Unset | None = UNSET,
        last_suggestion: str | Unset | None = UNSET,
    ) -> SessionRow:
        """按乐观锁 `expected_revision` 更新会话属性、覆写配置或执行移交/转正。"""
        values: dict[str, Any] = {"updated_at": self.db.now()}
        patch: dict[str, Any] = {}
        for key, val in (
            ("bot_id", bot_id),
            ("session_kind", session_kind),
            ("title", title),
            ("archived_at", archived_at),
            ("last_read_seq", last_read_seq),
            ("harness_id", harness_id),
            ("harness_ref", harness_ref),
            ("pending_harness_switch", pending_harness_switch),
            ("model_override", model_override),
            ("effort_override", effort_override),
            ("permission_mode_override", permission_mode_override),
            ("computer_target_override", computer_target_override),
            ("last_suggestion", last_suggestion),
        ):
            if not isinstance(val, UnsetType):
                values[key] = val
                patch[key] = val
        for key, bval in (
            ("ephemeral", ephemeral),
            ("pinned", pinned),
            ("muted", muted),
            ("harness_ref_stale", harness_ref_stale),
        ):
            if not isinstance(bval, UnsetType):
                values[key] = int(bval)
                patch[key] = bval
        if not isinstance(fast_override, UnsetType):
            values["fast_override"] = int(fast_override) if fast_override is not None else None
            patch["fast_override"] = fast_override

        async with self.db.uow() as uow:
            row = await update_with_revision(
                uow.session,
                model=SessionRow,
                pk_attr=SessionRow.id,
                rev_attr=SessionRow.revision,
                entity_name="session",
                entity_id=session_id,
                expected_revision=expected_revision,
                values=values,
            )
            uow.track(
                "session",
                "updated",
                session_id,
                scope={
                    "bot_id": row.bot_id,
                    "project_id": row.project_id,
                    "worktree_id": row.worktree_id,
                    "session_id": session_id,
                },
                revision=row.revision,
                patch=patch,
            )
            return row

    async def update_context_stats(
        self,
        session_id: str,
        *,
        context_tokens: int,
        context_prev_tokens: int,
        context_window: int,
        breakdown: ContextBreakdown | None = None,
    ) -> SessionRow:
        """更新精确整型上下文窗口实时水位与 7 行明细。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            existing = await uow.session.get(SessionRow, session_id)
            if existing is None:
                raise ResourceNotFoundError(entity="session", entity_id=session_id)
            existing.context_tokens = context_tokens
            existing.context_prev_tokens = context_prev_tokens
            existing.context_window = context_window
            if breakdown is not None:
                existing.context_breakdown_json = breakdown.model_dump_json()
            existing.revision += 1
            existing.updated_at = now
            await uow.session.flush()
            uow.track(
                "session",
                "updated",
                session_id,
                scope={"bot_id": existing.bot_id, "session_id": session_id},
                revision=existing.revision,
                patch={"context_tokens": context_tokens, "context_window": context_window},
            )
            return existing

    async def delete(self, session_id: str) -> None:
        """物理删除指定会话。"""
        async with self.db.uow() as uow:
            existing = await uow.session.get(SessionRow, session_id)
            if existing is None:
                raise ResourceNotFoundError(entity="session", entity_id=session_id)
            bot_id = existing.bot_id
            await uow.session.execute(delete(SessionRow).where(SessionRow.id == session_id))
            uow.track("session", "deleted", session_id, scope={"bot_id": bot_id, "session_id": session_id})


class SessionNodeRepository:
    """封装 `session_nodes` 表的 DAG 索引追加、活跃分支查询与文件改动聚合。"""

    def __init__(self, db: V2Database) -> None:
        self.db = db

    async def get(self, node_id: str) -> SessionNodeRow | None:
        """按 node_id 查询节点索引。"""
        async with self.db.read_session() as session:
            return await session.get(SessionNodeRow, node_id)

    async def append(
        self,
        *,
        session_id: str,
        seq: int,
        kind: str,
        byte_offset: int,
        byte_length: int,
        node_id: str | None = None,
        parent_node_id: str | None = None,
        role: str | None = None,
        reply_to_node_id: str | None = None,
        run_id: str | None = None,
        input_id: str | None = None,
        source_kind: str | None = None,
        source_connector_id: str | None = None,
        git_checkpoint_ref: str | None = None,
        has_file_changes: bool = False,
        has_images: bool = False,
        token_estimate: int = 0,
        is_on_active_branch: bool = True,
        advance_session_head: bool = True,
    ) -> SessionNodeRow:
        """追加单个 DAG 节点索引，并可选原子推进 `sessions.active_head_node_id` 与 `latest_seq`。"""
        now = self.db.now()
        nid = node_id or generate_id(ID_PREFIX_SESSION_NODE)
        async with self.db.uow() as uow:
            row = SessionNodeRow(
                node_id=nid,
                session_id=session_id,
                parent_node_id=parent_node_id,
                seq=seq,
                kind=kind,
                role=role,
                reply_to_node_id=reply_to_node_id,
                run_id=run_id,
                input_id=input_id,
                source_kind=source_kind,
                source_connector_id=source_connector_id,
                git_checkpoint_ref=git_checkpoint_ref,
                has_file_changes=int(has_file_changes),
                byte_offset=byte_offset,
                byte_length=byte_length,
                has_images=int(has_images),
                token_estimate=token_estimate,
                is_on_active_branch=int(is_on_active_branch),
                created_at=now,
            )
            uow.session.add(row)
            if advance_session_head:
                await uow.session.execute(
                    update(SessionRow)
                    .where(SessionRow.id == session_id)
                    .values(
                        active_head_node_id=nid,
                        latest_seq=func.max(SessionRow.latest_seq, seq),
                        updated_at=now,
                    )
                )
            await uow.session.flush()
            return row

    async def list_active_branch(
        self,
        session_id: str,
        *,
        after_seq: int | None = None,
        before_seq: int | None = None,
        limit: int = 50,
    ) -> list[SessionNodeRow]:
        """按活跃分支顺序分页查询节点偏移索引，驱动 `O(k) pread`。"""
        async with self.db.read_session() as session:
            stmt = select(SessionNodeRow).where(
                SessionNodeRow.session_id == session_id,
                SessionNodeRow.is_on_active_branch == 1,
            )
            if after_seq is not None:
                stmt = stmt.where(SessionNodeRow.seq > after_seq)
            if before_seq is not None:
                stmt = stmt.where(SessionNodeRow.seq < before_seq)
            stmt = stmt.order_by(SessionNodeRow.seq.asc()).limit(limit)
            return list((await session.execute(stmt)).scalars().all())

    async def has_file_changes_after(self, session_id: str, *, seq: int) -> bool:
        """判断活跃分支上指定 seq 之后是否存在工作区文件改动。"""
        async with self.db.read_session() as session:
            stmt = (
                select(SessionNodeRow.node_id)
                .where(
                    SessionNodeRow.session_id == session_id,
                    SessionNodeRow.is_on_active_branch == 1,
                    SessionNodeRow.seq > seq,
                    SessionNodeRow.has_file_changes == 1,
                )
                .limit(1)
            )
            return (await session.execute(stmt)).scalar_one_or_none() is not None

    async def set_nodes_active(self, session_id: str, node_ids: list[str], *, active: bool) -> int:
        """批量更新指定节点集合的 `is_on_active_branch` 标志。"""
        if not node_ids:
            return 0
        async with self.db.uow() as uow:
            result = await uow.session.execute(
                update(SessionNodeRow)
                .where(SessionNodeRow.session_id == session_id, SessionNodeRow.node_id.in_(node_ids))
                .values(is_on_active_branch=int(active))
            )
            return rowcount_of(result)


class SessionRewindRepository:
    """封装 `session_rewinds` 表的非破坏性回退与服务端 Restore 审计读写。"""

    def __init__(self, db: V2Database) -> None:
        self.db = db

    async def get(self, rewind_id: str) -> SessionRewindRow | None:
        """按主键查询回退记录。"""
        async with self.db.read_session() as session:
            return await session.get(SessionRewindRow, rewind_id)

    async def list_for_session(self, session_id: str, *, limit: int = 20) -> list[SessionRewindRow]:
        """按时间倒序查询会话的回退审计历史。"""
        async with self.db.read_session() as session:
            stmt = (
                select(SessionRewindRow)
                .where(SessionRewindRow.session_id == session_id)
                .order_by(SessionRewindRow.created_at.desc())
                .limit(limit)
            )
            return list((await session.execute(stmt)).scalars().all())

    async def create(
        self,
        *,
        session_id: str,
        prev_head_node_id: str,
        new_head_node_id: str | None,
        discarded_count: int,
        rewind_id: str | None = None,
        prev_harness_ref: str | None = None,
        prefill_text: str = "",
        git_checkpoint_ref: str | None = None,
    ) -> SessionRewindRow:
        """写入一条非破坏性回退记录。"""
        now = self.db.now()
        rid = rewind_id or generate_id(ID_PREFIX_SESSION_REWIND)
        async with self.db.uow() as uow:
            row = SessionRewindRow(
                rewind_id=rid,
                session_id=session_id,
                prev_head_node_id=prev_head_node_id,
                new_head_node_id=new_head_node_id,
                prev_harness_ref=prev_harness_ref,
                discarded_count=discarded_count,
                prefill_text=prefill_text,
                git_checkpoint_ref=git_checkpoint_ref,
                created_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track(
                "session",
                "state_changed",
                session_id,
                scope={"session_id": session_id},
                patch={"rewind_id": rid, "new_head_node_id": new_head_node_id},
            )
            return row

    async def mark_restored(self, rewind_id: str) -> SessionRewindRow:
        """标记回退已被服务端 Restore 撤销。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = await uow.session.get(SessionRewindRow, rewind_id)
            if row is None:
                raise ResourceNotFoundError(entity="session_rewind", entity_id=rewind_id)
            row.restored_at = now
            await uow.session.flush()
            uow.track(
                "session",
                "state_changed",
                row.session_id,
                scope={"session_id": row.session_id},
                patch={"restored_rewind_id": rewind_id},
            )
            return row


class SessionHarnessThreadRepository:
    """封装 `session_harness_threads` 表的双层原生线程引用与增量同步水位读写。"""

    def __init__(self, db: V2Database) -> None:
        self.db = db

    async def get(self, session_id: str, harness_id: str) -> SessionHarnessThreadRow | None:
        """按 `(session_id, harness_id)` 联合主键查询既有原生线程记录。"""
        async with self.db.read_session() as session:
            return await session.get(SessionHarnessThreadRow, (session_id, harness_id))

    async def upsert(
        self,
        session_id: str,
        harness_id: str,
        *,
        native_ref: str,
        synced_up_to_node_id: str | None,
    ) -> SessionHarnessThreadRow:
        """原子新增或更新指定会话与 Harness 的原生线程引用及同步水位节点。"""
        cleaned_ref = native_ref.strip()
        if not cleaned_ref:
            raise ValueError("native_ref must be a non-empty string")
        cleaned_harness = harness_id.strip()
        if not cleaned_harness:
            raise ValueError("harness_id must be a non-empty string")

        now = self.db.now()
        async with self.db.uow() as uow:
            existing = await uow.session.get(SessionHarnessThreadRow, (session_id, cleaned_harness))
            if existing is not None:
                existing.native_ref = cleaned_ref
                existing.synced_up_to_node_id = synced_up_to_node_id
                existing.updated_at = now
                row = existing
            else:
                row = SessionHarnessThreadRow(
                    session_id=session_id,
                    harness_id=cleaned_harness,
                    native_ref=cleaned_ref,
                    synced_up_to_node_id=synced_up_to_node_id,
                    updated_at=now,
                )
                uow.session.add(row)
            await uow.session.flush()
            return row

    async def list_for_session(self, session_id: str) -> list[SessionHarnessThreadRow]:
        """按最近更新时间倒序列出指定会话已绑定的全部 Harness 线程记录。"""
        async with self.db.read_session() as session:
            stmt = (
                select(SessionHarnessThreadRow)
                .where(SessionHarnessThreadRow.session_id == session_id)
                .order_by(SessionHarnessThreadRow.updated_at.desc(), SessionHarnessThreadRow.harness_id.asc())
            )
            return list((await session.execute(stmt)).scalars().all())

    async def delete(self, session_id: str, harness_id: str) -> bool:
        """删除单条 `(session_id, harness_id)` 线程映射记录。"""
        async with self.db.uow() as uow:
            result = await uow.session.execute(
                delete(SessionHarnessThreadRow).where(
                    SessionHarnessThreadRow.session_id == session_id,
                    SessionHarnessThreadRow.harness_id == harness_id,
                )
            )
            return rowcount_of(result) > 0

    async def delete_for_session(self, session_id: str) -> int:
        """清空指定会话下的全部 Harness 线程映射记录，返回删除行数。"""
        async with self.db.uow() as uow:
            result = await uow.session.execute(
                delete(SessionHarnessThreadRow).where(SessionHarnessThreadRow.session_id == session_id)
            )
            return rowcount_of(result)


__all__ = [
    "SessionHarnessThreadRepository",
    "SessionNodeRepository",
    "SessionRewindRepository",
    "SessionV2Repository",
]
