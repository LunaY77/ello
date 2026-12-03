# pyright: strict
"""`session_nodes` DAG 索引表与 `session_harness_threads` 原生线程映射仓储。"""

from __future__ import annotations

from collections.abc import Sequence
from typing import Any

from sqlalchemy import delete, func, select, update

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.models import SessionHarnessThreadRow, SessionNodeRow, SessionRewindRow, SessionRow
from ello.models.enums import ID_PREFIX_SESSION_NODE, ID_PREFIX_SESSION_REWIND, generate_id
from ello_agent.session import NodeIndexEntry


def _rowcount_of(result: Any) -> int:
    """安全提取 SQLAlchemy 执行结果的受影响行数。"""
    raw = getattr(result, "rowcount", 0)
    return int(raw) if isinstance(raw, int) and raw > 0 else 0


def node_row_from_entry(
    session_id: str,
    entry: NodeIndexEntry,
    *,
    is_on_active_branch: bool,
    now: str,
) -> SessionNodeRow:
    """将 DAG 节点偏移条目映射为 `SessionNodeRow` ORM 实例。"""
    return SessionNodeRow(
        node_id=entry.node_id,
        session_id=session_id,
        parent_node_id=entry.parent_node_id,
        seq=entry.seq,
        kind=entry.kind,
        role=entry.role,
        reply_to_node_id=entry.reply_to_node_id,
        run_id=entry.run_id,
        input_id=entry.input_id,
        source_kind=entry.source_kind,
        source_connector_id=entry.source_connector_id,
        git_checkpoint_ref=entry.git_checkpoint_ref,
        has_file_changes=int(entry.has_file_changes),
        byte_offset=entry.byte_offset,
        byte_length=entry.byte_length,
        has_images=int(entry.has_images),
        token_estimate=entry.token_estimate,
        is_on_active_branch=int(is_on_active_branch),
        created_at=now,
    )


class SessionNodeRepository:
    """封装 `session_nodes` 表的 DAG 索引追加、活跃分支分页、文件改动聚合与批量分叉索引。"""

    def __init__(self, db: Database) -> None:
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

    async def list_records_page(
        self,
        session_id: str,
        *,
        active_only: bool,
        after_seq: int | None,
        before_seq: int | None,
        limit: int,
    ) -> tuple[list[SessionNodeRow], int | None]:
        """一次快照读返回 `limit + 1` 条节点偏移索引与活跃分支最大改动序号。"""
        async with self.db.read_session() as session:
            stmt = select(SessionNodeRow).where(SessionNodeRow.session_id == session_id)
            if active_only:
                stmt = stmt.where(
                    SessionNodeRow.is_on_active_branch == 1,
                    SessionNodeRow.kind != "session.created",
                )
            if after_seq is not None:
                stmt = stmt.where(SessionNodeRow.seq > after_seq)
            if before_seq is not None:
                stmt = stmt.where(SessionNodeRow.seq < before_seq)
            stmt = stmt.order_by(SessionNodeRow.seq.asc()).limit(limit + 1)
            rows = list((await session.execute(stmt)).scalars().all())

            max_changed = (
                await session.execute(
                    select(func.max(SessionNodeRow.seq)).where(
                        SessionNodeRow.session_id == session_id,
                        SessionNodeRow.is_on_active_branch == 1,
                        SessionNodeRow.has_file_changes == 1,
                    )
                )
            ).scalar_one_or_none()
            return rows, (int(max_changed) if max_changed is not None else None)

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
            return _rowcount_of(result)

    async def bulk_index_forked_nodes(
        self,
        session_id: str,
        entries: Sequence[NodeIndexEntry],
        active_ids: frozenset[str],
        active_head_node_id: str | None,
    ) -> None:
        """在单一事务内批量落库分叉会话的全部节点索引并推进 `active_head_node_id` 与 `latest_seq`。"""
        now = self.db.now()
        max_seq = max((entry.seq for entry in entries), default=0)
        async with self.db.uow() as uow:
            for entry in entries:
                uow.session.add(
                    node_row_from_entry(
                        session_id,
                        entry,
                        is_on_active_branch=entry.node_id in active_ids,
                        now=now,
                    )
                )
            row = await uow.session.get(SessionRow, session_id)
            if row is not None:
                row.active_head_node_id = active_head_node_id
                row.latest_seq = max_seq
                row.updated_at = now
            await uow.session.flush()


class SessionHarnessThreadRepository:
    """封装 `session_harness_threads` 表的双层原生线程引用与增量同步水位读写。"""

    def __init__(self, db: Database) -> None:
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
            return _rowcount_of(result) > 0

    async def delete_for_session(self, session_id: str) -> int:
        """清空指定会话下的全部 Harness 线程映射记录，返回删除行数。"""
        async with self.db.uow() as uow:
            result = await uow.session.execute(
                delete(SessionHarnessThreadRow).where(SessionHarnessThreadRow.session_id == session_id)
            )
            return _rowcount_of(result)


class SessionRewindRepository:
    """封装 `session_rewinds` 表的非破坏性回退与服务端 Restore 审计读写。"""

    def __init__(self, db: Database) -> None:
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


__all__ = [
    "SessionHarnessThreadRepository",
    "SessionNodeRepository",
    "SessionRewindRepository",
    "node_row_from_entry",
]
