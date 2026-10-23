"""SqlSessionStore：SessionStore 的 SQL 实现；记录与摘要在同一个库中、同一个事务里更新。"""

import asyncio
from collections.abc import Callable
from typing import Any

from pydantic import TypeAdapter
from sqlalchemy import RowMapping, and_, delete, insert, or_, select
from sqlalchemy.dialects.sqlite import insert as upsert
from sqlalchemy.exc import IntegrityError
from sqlalchemy.ext.asyncio import AsyncConnection

from ello_agent.context import Checkpoint
from ello_agent.errors import SessionInvalidError, SessionLockedError, SessionNotFoundError
from ello_agent.messages import Message, UsageTotals
from ello_agent.session import SessionHeader, SessionPage, SessionRecord, SessionSummary
from ello_agent.session.records import RECORD, HeaderRecord, PruneData, record_of
from ello_agent.session.store import Listeners, WriterData
from ello_agent.session.summary import Fold, check_limit, decode_cursor, encode_cursor, from_millis, to_millis

from .database import Database
from .schema import session_records, sessions

_USAGE = TypeAdapter(UsageTotals)

type Data = Message | Checkpoint | PruneData | WriterData


class SqlSessionStore:
    """会话记录存 `session_records`，摘要存 `sessions`；writer 的独占只在本进程内（同一个库同时只有一个进程写）。

    writer 的 `append`/`write` 是同步的：每条记录排入一条有序的写任务链，`sync`/`close` 等待链上全部写入完成，
    写入失败在那里抛出。记录在 sync 之前不保证持久。
    """

    def __init__(self, database: Database) -> None:
        self._database = database
        self._writers: dict[str, Fold] = {}
        self._listeners = Listeners()

    async def create(self, header: SessionHeader) -> "SqlWriter":
        """写入头记录与摘要行并提交，独占该会话。

        Raises:
            FileExistsError: 已存在该 id 的会话。
        """
        record = HeaderRecord(seq=0, data=header)
        fold = Fold.start(header)
        try:
            async with self._database.write() as connection:
                await connection.execute(insert(session_records).values(_record_row(header.id, record)))
                await connection.execute(insert(sessions).values(_summary_row(fold)))
        except IntegrityError:
            raise FileExistsError(f"Session {header.id} already exists") from None
        return self._writer(header.id, fold, next_seq=1)

    async def open(self, session_id: str) -> tuple["SqlWriter", list[SessionRecord]]:
        """独占打开已有会话以继续追加。

        Raises:
            SessionNotFoundError: 没有该会话。
            SessionInvalidError: 记录不合法。
            SessionLockedError: 会话已被本进程中的另一个 writer 占用。
        """
        if session_id in self._writers:
            raise SessionLockedError()
        records = await self.read(session_id)
        if session_id in self._writers:  # 读取期间被另一个 open 抢先
            raise SessionLockedError()
        return self._writer(session_id, Fold.of(records), next_seq=len(records)), records

    async def read(self, session_id: str) -> list[SessionRecord]:
        """全部记录，按 seq。

        Raises:
            SessionNotFoundError: 没有该会话。
            SessionInvalidError: 记录不合法或 seq 不连续。
        """
        query = select(session_records.c.data).where(session_records.c.session_id == session_id)
        async with self._database.read() as connection:
            rows = (await connection.scalars(query.order_by(session_records.c.seq))).all()
        if not rows:
            raise SessionNotFoundError(f"Session {session_id} not found")
        try:
            records = [RECORD.validate_json(row) for row in rows]
        except ValueError as exc:
            raise SessionInvalidError(f"Session {session_id} has an invalid record") from exc
        if [record.seq for record in records] != list(range(len(records))) or not isinstance(records[0], HeaderRecord):
            raise SessionInvalidError(f"Session {session_id} has an unexpected record")
        return records

    async def delete(self, session_id: str) -> None:
        """删除会话的记录与摘要。

        Raises:
            SessionNotFoundError: 没有该会话。
            SessionLockedError: 会话被 writer 占用；不删除。
        """
        if session_id in self._writers:
            raise SessionLockedError()
        async with self._database.write() as connection:
            deleted = await connection.execute(delete(sessions).where(sessions.c.id == session_id))
            await connection.execute(delete(session_records).where(session_records.c.session_id == session_id))
        if not deleted.rowcount:
            raise SessionNotFoundError(f"Session {session_id} not found")
        self._listeners.notify(session_id)

    async def ids(self) -> list[str]:
        """全部会话 id。"""
        async with self._database.read() as connection:
            return list((await connection.scalars(select(sessions.c.id))).all())

    async def get_session(self, session_id: str) -> SessionSummary:
        """一个会话的摘要；本进程打开的会话取 writer 的折叠（库中的行可能还在写任务链上）。

        Raises:
            SessionNotFoundError: 没有该会话。
        """
        if (fold := self._writers.get(session_id)) is not None:
            return fold.summary(writer_open=True)
        async with self._database.read() as connection:
            row = (await connection.execute(select(sessions).where(sessions.c.id == session_id))).mappings().first()
        if row is None:
            raise SessionNotFoundError(f"Session {session_id} not found")
        return self._summary(row)

    async def list_sessions(
        self, *, cwd: str | None = None, agent: str | None = None, cursor: str | None = None, limit: int = 50
    ) -> SessionPage:
        """按 updated_at、id 降序分页列出会话。

        Raises:
            ValueError: limit 不在 1..200 之间，或 cursor 不合法。
        """
        check_limit(limit)
        query = select(sessions).order_by(sessions.c.updated_at.desc(), sessions.c.id.desc()).limit(limit + 1)
        if cwd is not None:
            query = query.where(sessions.c.cwd == cwd)
        if agent is not None:
            query = query.where(sessions.c.agent == agent)
        if cursor is not None:
            at, last = decode_cursor(cursor)
            query = query.where(
                or_(sessions.c.updated_at < at, and_(sessions.c.updated_at == at, sessions.c.id < last))
            )
        async with self._database.read() as connection:
            rows = (await connection.execute(query)).mappings().all()
        items = [self._summary(row) for row in rows[:limit]]
        return SessionPage(items=items, next_cursor=encode_cursor(items[-1]) if len(rows) > limit else None)

    def subscribe(self, listener: Callable[[str], None]) -> Callable[[], None]:
        """登记摘要变化的监听器。"""
        return self._listeners.subscribe(listener)

    def _summary(self, row: RowMapping) -> SessionSummary:
        if (fold := self._writers.get(row["id"])) is not None:
            return fold.summary(writer_open=True)
        status = row["run_status"]
        return SessionSummary(
            id=row["id"],
            cwd=row["cwd"],
            agent=row["agent"],
            title=row["title"],
            run_status="interrupted" if status == "running" else status,
            usage=_USAGE.validate_json(row["usage"]),
            updated_at=from_millis(row["updated_at"]),
        )

    def _writer(self, session_id: str, fold: Fold, *, next_seq: int) -> "SqlWriter":
        self._writers[session_id] = fold

        def closed() -> None:
            self._writers.pop(session_id, None)
            self._listeners.notify(session_id)

        return SqlWriter(self._database, session_id, fold, next_seq, lambda: self._listeners.notify(session_id), closed)


class SqlWriter:
    """一个已打开会话的追加端：同步接收记录，按序在后台写入。"""

    def __init__(
        self,
        database: Database,
        session_id: str,
        fold: Fold,
        next_seq: int,
        synced: Callable[[], None],
        closed: Callable[[], None],
    ) -> None:
        self._database = database
        self._session_id = session_id
        self._fold = fold
        self._seq = next_seq
        self._synced = synced
        self._release = closed
        self._tail: asyncio.Task[None] | None = None
        self._error: BaseException | None = None
        self._closed = False

    def append(self, message: Message) -> None:
        """接收一条 `message` 记录。"""
        self._write(message)

    def append_compaction(self, checkpoint: Checkpoint) -> None:
        """接收一条 `compaction` 记录。"""
        self._write(checkpoint)

    def append_prune(self, before: int) -> None:
        """接收一条 `prune` 记录。"""
        self._write(PruneData(before=before))

    def write(self, data: WriterData) -> None:
        """接收一条运行记录或会话参数更新。"""
        self._write(data)

    async def sync(self) -> None:
        """等待此前接收的记录全部写入；写入失败时抛出。然后通知摘要变化。

        Raises:
            Exception: 某条记录的写入失败；之后的记录不再写入。
        """
        await self._drain()
        self._synced()

    async def close(self) -> None:
        """等待写入完成并释放会话；可重复调用。

        Raises:
            Exception: 某条记录的写入失败；会话仍被释放。
        """
        if self._closed:
            return
        self._closed = True
        try:
            await self._drain()
        finally:
            self._release()

    def _write(self, data: Data) -> None:
        if self._closed:
            raise ValueError("The session writer is closed")
        record = record_of(self._seq, data)
        self._seq += 1
        self._fold.add(record)
        row, summary = _record_row(self._session_id, record), _summary_row(self._fold)
        previous = self._tail
        self._tail = asyncio.get_running_loop().create_task(self._commit(previous, row, summary))

    async def _commit(self, previous: asyncio.Task[None] | None, row: dict[str, Any], summary: dict[str, Any]) -> None:
        if previous is not None:
            await asyncio.gather(previous, return_exceptions=True)
        if self._error is not None:
            return  # 链已断：之后的记录不写，避免 seq 出现空洞
        try:
            async with self._database.write() as connection:
                await connection.execute(insert(session_records).values(row))
                await _upsert_summary(connection, summary)
        except BaseException as exc:
            self._error = exc
            raise

    async def _drain(self) -> None:
        if self._tail is not None:
            # shield：调用方被取消时写入仍完成，链不被打断。
            await asyncio.gather(asyncio.shield(self._tail), return_exceptions=True)
        if self._error is not None:
            raise self._error


def _record_row(session_id: str, record: SessionRecord) -> dict[str, Any]:
    data = RECORD.dump_json(record, exclude_none=True).decode()
    return {"session_id": session_id, "seq": record.seq, "kind": record.kind, "data": data}


def _summary_row(fold: Fold) -> dict[str, Any]:
    return {
        "id": fold.id,
        "cwd": fold.cwd,
        "agent": fold.agent,
        "title": fold.title,
        "run_status": fold.run_status,
        "usage": _USAGE.dump_json(fold.usage).decode(),
        "updated_at": to_millis(fold.updated_at),
    }


async def _upsert_summary(connection: AsyncConnection, row: dict[str, Any]) -> None:
    statement = upsert(sessions).values(row)
    await connection.execute(statement.on_conflict_do_update(index_elements=[sessions.c.id], set_=row))
