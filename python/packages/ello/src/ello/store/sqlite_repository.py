"""SqliteStateRepository：会话投影的折叠、持久化输入队列、会话列表与游标。"""

import base64
import hashlib
from collections.abc import Callable, Sequence
from typing import Any

from loguru import logger
from pydantic import TypeAdapter
from sqlalchemy import RowMapping, Update, and_, delete, func, insert, or_, select, update
from sqlalchemy.exc import IntegrityError
from sqlalchemy.ext.asyncio import AsyncConnection

from ello.runtime import QueuedInput
from ello_agent.errors import SessionNotFoundError
from ello_agent.messages import UsageTotals
from ello_agent.session import HeaderRecord, SessionRecord

from .database import Database
from .projection import Projection, delivered_inputs, from_millis, full_fold, to_millis
from .repository import SessionPage, SessionSummary
from .schema import session_queue, sessions

_USAGE = TypeAdapter(UsageTotals)
_MAX_LIMIT = 200


class SqliteStateRepository:
    """StateRepository 的本机实现：sessions 投影与 session_queue 都在同一个 SQLite 文件中。"""

    def __init__(self, database: Database) -> None:
        self._database = database
        self._listeners: list[Callable[[str], None]] = []

    async def apply(self, session_id: str, records: Sequence[SessionRecord], *, writer_open: bool) -> None:
        """把会话记录折叠进投影并标记交付，在同一事务里设置 writer_open。

        records 以头记录开始时全量折叠；否则增量折叠，seq 不大于已投影位置的记录被跳过。

        Raises:
            SessionNotFoundError: 投影中没有该会话，且 records 不以头记录开始。
        """
        async with self._database.write() as connection:
            row = await _session_row(connection, session_id)
            if not records:
                await connection.execute(_update(session_id, writer_open=writer_open))
                return
            projection, delivered_after = _fold(session_id, row, records)
            await _save(connection, session_id, projection, writer_open, exists=row is not None)
            for seq, input_id in delivered_inputs(records, after=delivered_after):
                await connection.execute(_deliver(session_id, input_id, seq))
        self._notify(session_id)

    async def delete(self, session_id: str) -> None:
        """删除会话投影及其全部队列行；没有该会话时什么也不做。"""
        async with self._database.write() as connection:
            deleted = await connection.execute(delete(sessions).where(sessions.c.id == session_id))
        if deleted.rowcount:
            self._notify(session_id)

    async def get_session(self, session_id: str) -> SessionSummary:
        """返回一个会话的摘要。

        Raises:
            SessionNotFoundError: 投影中没有该会话。
        """
        async with self._database.read() as connection:
            row = await _session_row(connection, session_id)
        if row is None:
            raise SessionNotFoundError(f"Session {session_id} not found")
        return _summary(row)

    async def list_sessions(
        self, *, cwd: str | None = None, agent: str | None = None, cursor: str | None = None, limit: int = 50
    ) -> SessionPage:
        """按 updated_at、id 降序分页列出会话；cwd、agent 为可选的精确匹配过滤。

        Raises:
            ValueError: limit 不在 1..200 之间，或 cursor 不是本方法返回的值。
        """
        if not 1 <= limit <= _MAX_LIMIT:
            raise ValueError(f"limit must be between 1 and {_MAX_LIMIT}")
        query = select(sessions).order_by(sessions.c.updated_at.desc(), sessions.c.id.desc()).limit(limit + 1)
        if cwd is not None:
            query = query.where(sessions.c.cwd == cwd)
        if agent is not None:
            query = query.where(sessions.c.agent == agent)
        if cursor is not None:
            at, last = _decode_cursor(cursor)
            older = and_(sessions.c.updated_at == at, sessions.c.id < last)
            query = query.where(or_(sessions.c.updated_at < at, older))
        async with self._database.read() as connection:
            rows = (await connection.execute(query)).mappings().all()
        items = [_summary(row) for row in rows[:limit]]
        more = len(rows) > limit
        return SessionPage(items=items, next_cursor=_encode_cursor(rows[limit - 1]) if more else None)

    async def enqueue(self, session_id: str, item: QueuedInput) -> bool:
        """持久化一条输入；同一 id 已接收过（含已交付）时返回 False，不重复入队。

        Raises:
            ValueError: 同一 id 已用于 kind 或 content 不同的输入。
            SessionNotFoundError: 投影中没有该会话。
        """
        data = item.model_dump_json()
        digest = hashlib.sha256(data.encode()).hexdigest()
        async with self._database.write() as connection:
            existing = await connection.scalar(
                select(session_queue.c.digest).where(
                    session_queue.c.session_id == session_id, session_queue.c.input_id == item.id
                )
            )
            if existing is not None:
                if existing != digest:
                    raise ValueError(f"Input id {item.id!r} was already used for a different input")
                return False
            try:
                await connection.execute(
                    insert(session_queue).values(session_id=session_id, input_id=item.id, digest=digest, item=data)
                )
            except IntegrityError as exc:  # 外键失败：投影中没有该会话
                raise SessionNotFoundError(f"Session {session_id} not found") from exc
        return True

    async def pending(self, session_id: str) -> list[QueuedInput]:
        """尚未交付的输入，按接收顺序。"""
        query = (
            select(session_queue.c.item)
            .where(session_queue.c.session_id == session_id, session_queue.c.delivered_seq.is_(None))
            .order_by(session_queue.c.id)
        )
        async with self._database.read() as connection:
            items = (await connection.scalars(query)).all()
        return [QueuedInput.model_validate_json(item) for item in items]

    async def sessions_with_pending(self) -> list[str]:
        """有未交付输入的会话 id，按其最早一条未交付输入的接收顺序。"""
        query = (
            select(session_queue.c.session_id)
            .where(session_queue.c.delivered_seq.is_(None))
            .group_by(session_queue.c.session_id)
            .order_by(func.min(session_queue.c.id))
        )
        async with self._database.read() as connection:
            return list((await connection.scalars(query)).all())

    async def withdraw(self, session_id: str) -> list[QueuedInput]:
        """删除该会话全部未交付的输入并按接收顺序返回；已交付的行不变。"""
        statement = (
            delete(session_queue)
            .where(session_queue.c.session_id == session_id, session_queue.c.delivered_seq.is_(None))
            .returning(session_queue.c.id, session_queue.c.item)
        )
        async with self._database.write() as connection:
            rows = (await connection.execute(statement)).all()
        return [QueuedInput.model_validate_json(item) for _, item in sorted(rows)]

    def subscribe(self, listener: Callable[[str], None]) -> Callable[[], None]:
        """登记投影提交监听器，返回取消函数；apply 与 delete 提交后以 session_id 调用。"""
        self._listeners.append(listener)
        return lambda: self._listeners.remove(listener)

    async def session_ids(self) -> set[str]:
        """投影中全部会话 id。只供恢复扫描使用。"""
        async with self._database.read() as connection:
            return set((await connection.scalars(select(sessions.c.id))).all())

    async def open_writers(self) -> list[str]:
        """投影中 writer_open 为真的会话 id。只供恢复扫描使用。"""
        async with self._database.read() as connection:
            return list((await connection.scalars(select(sessions.c.id).where(sessions.c.writer_open))).all())

    def _notify(self, session_id: str) -> None:
        for listener in list(self._listeners):
            try:
                listener(session_id)
            except Exception:
                logger.exception("Session change listener failed")


def _fold(session_id: str, row: RowMapping | None, records: Sequence[SessionRecord]) -> tuple[Projection, int]:
    """返回折叠后的投影，以及交付标记的起点（只处理 seq 大于它的记录）。"""
    if isinstance(records[0], HeaderRecord):
        projection = full_fold(records)
        if row is None:
            return projection, -1
        if row["projected_seq"] > records[-1].seq:
            logger.warning(
                "Projection of session {} is ahead of its records ({} > {}); rebuilding from records",
                session_id,
                row["projected_seq"],
                records[-1].seq,
            )
            return projection, -1
        return projection, row["projected_seq"]
    if row is None:
        raise SessionNotFoundError(f"Session {session_id} not found")
    projection = _restore(row)
    for record in records:
        if record.seq > row["projected_seq"]:
            projection.fold(record)
    return projection, row["projected_seq"]


def _restore(row: RowMapping) -> Projection:
    return Projection(
        cwd=row["cwd"],
        agent=row["agent"],
        updated_at=from_millis(row["updated_at"]),
        projected_seq=row["projected_seq"],
        title=row["title"],
        run_status=row["run_status"],
        usage=_USAGE.validate_json(row["usage"]),
    )


async def _session_row(connection: AsyncConnection, session_id: str) -> RowMapping | None:
    return (await connection.execute(select(sessions).where(sessions.c.id == session_id))).mappings().first()


async def _save(
    connection: AsyncConnection, session_id: str, projection: Projection, writer_open: bool, *, exists: bool
) -> None:
    values = {
        "cwd": projection.cwd,
        "agent": projection.agent,
        "title": projection.title,
        "run_status": projection.run_status,
        "usage": _USAGE.dump_json(projection.usage).decode(),
        "updated_at": to_millis(projection.updated_at),
        "projected_seq": projection.projected_seq,
        "writer_open": writer_open,
    }
    if exists:
        await connection.execute(_update(session_id, **values))
    else:
        await connection.execute(insert(sessions).values(id=session_id, **values))


def _update(session_id: str, **values: Any) -> Update:
    return update(sessions).where(sessions.c.id == session_id).values(**values)


def _deliver(session_id: str, input_id: str, seq: int) -> Update:
    return (
        update(session_queue)
        .where(
            session_queue.c.session_id == session_id,
            session_queue.c.input_id == input_id,
            session_queue.c.delivered_seq.is_(None),
        )
        .values(delivered_seq=seq, item=None)
    )


def _summary(row: RowMapping) -> SessionSummary:
    return SessionSummary(
        id=row["id"],
        cwd=row["cwd"],
        agent=row["agent"],
        title=row["title"],
        run_status=row["run_status"],
        usage=_USAGE.validate_json(row["usage"]),
        updated_at=from_millis(row["updated_at"]),
    )


def _encode_cursor(row: RowMapping) -> str:
    return base64.urlsafe_b64encode(f"{row['updated_at']}:{row['id']}".encode()).decode()


def _decode_cursor(cursor: str) -> tuple[int, str]:
    try:
        millis, session_id = base64.urlsafe_b64decode(cursor.encode()).decode().split(":")
        return int(millis), session_id
    except ValueError as exc:  # 包括 binascii.Error 与 UnicodeDecodeError
        raise ValueError(f"Invalid cursor: {cursor!r}") from exc
