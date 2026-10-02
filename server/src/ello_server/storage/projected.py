"""ProjectedSessionStore：委托内层存储保存会话记录，在每次持久化之后提交投影；恢复扫描。"""

import asyncio
from datetime import UTC, datetime

from loguru import logger
from pydantic_ai.messages import ModelMessage

from ello_server.agent import Checkpoint
from ello_server.errors import SessionInvalidError, SessionLockedError, SessionNotFoundError
from ello_server.session import (
    CompactionRecord,
    HeaderRecord,
    MessageRecord,
    PruneData,
    PruneRecord,
    RunEndedData,
    RunEndedRecord,
    RunStartedData,
    RunStartedRecord,
    SessionHeader,
    SessionRecord,
    SessionStore,
    SessionUpdatedData,
    SessionUpdatedRecord,
    SessionWriter,
    interruption_repairs,
)

from .repository import StateRepository

type _WriterData = RunStartedData | RunEndedData | SessionUpdatedData


class ProjectedSessionStore:
    """实现 SessionStore：委托内层存储保存会话记录，在每次持久化之后提交投影。

    提交顺序：记录写入（flush）→ 内层 sync 返回（事实已持久）→ 投影事务提交。投影事务不包含文件 IO。
    """

    def __init__(self, inner: SessionStore, repository: StateRepository) -> None:
        self._inner = inner
        self._repository = repository

    async def create(self, header: SessionHeader) -> SessionWriter:
        """写入头记录并建投影行；投影失败或被取消时删除会话后抛出。

        Raises:
            FileExistsError: 已存在该 id 的会话。
        """
        writer = await self._inner.create(header)
        try:
            await self._repository.apply(header.id, [HeaderRecord(seq=0, data=header)], writer_open=True)
        except BaseException:
            # 没有投影行的会话无法入队，也不会出现在列表中，不能让它存在。
            await writer.close()
            await self._inner.delete(header.id)
            raise
        return _ProjectedWriter(header.id, writer, self._repository, next_seq=1)

    async def open(self, session_id: str) -> tuple[SessionWriter, list[SessionRecord]]:
        """独占打开会话并全量折叠投影，补齐崩溃前已持久、尚未提交的投影与交付标记。

        Raises:
            SessionNotFoundError, SessionInvalidError, SessionLockedError: 同内层存储。
        """
        writer, records = await self._inner.open(session_id)
        try:
            await self._repository.apply(session_id, records, writer_open=True)
        except BaseException:
            await writer.close()
            raise
        return _ProjectedWriter(session_id, writer, self._repository, next_seq=len(records)), records

    async def read(self, session_id: str) -> list[SessionRecord]:
        """只读取全部有效记录；同内层存储。"""
        return await self._inner.read(session_id)

    async def ids(self) -> list[str]:
        """全部会话 id；同内层存储。"""
        return await self._inner.ids()

    async def delete(self, session_id: str) -> None:
        """先删除会话记录，再删除投影；会话记录已不存在时仍删除投影后抛出。

        Raises:
            SessionNotFoundError: 没有该会话的记录（投影行已删除）。
            SessionLockedError: 会话被另一个写入者占用；投影不变。
        """
        try:
            await self._inner.delete(session_id)
        except SessionNotFoundError:
            await self._repository.delete(session_id)
            raise
        await self._repository.delete(session_id)

    async def recover(self) -> None:
        """按会话记录补齐投影并修补崩溃留下的会话。单个会话失败只记日志。

        只读取投影中没有行、或上一次打开后没有正常关闭的会话；不重放任何工具。
        """
        projected = await self._repository.session_ids()
        stored = set(await self._inner.ids())
        for session_id in projected - stored:
            await self._repository.delete(session_id)
        candidates = (stored - projected) | (set(await self._repository.open_writers()) & stored)
        for session_id in sorted(candidates):
            try:
                await self._recover_one(session_id)
            except Exception:
                logger.exception("Failed to recover session {}", session_id)

    async def _recover_one(self, session_id: str) -> None:
        try:
            writer, records = await self.open(session_id)
        except SessionLockedError:
            return  # 有存活的写入者，由它自己提交投影
        except SessionInvalidError:
            logger.warning("Session {} has invalid records; projection left unchanged", session_id)
            return
        except SessionNotFoundError:
            await self._repository.delete(session_id)
            return
        try:
            repairs = interruption_repairs(records, at=datetime.now(UTC))
            if repairs.message is not None:
                writer.append(repairs.message)
            for ended in repairs.runs:
                writer.write(ended)
        finally:
            await writer.close()


class _ProjectedWriter:
    """包装内层 writer：记录按接收顺序编号并缓冲，内层 sync 或 close 之后提交投影。"""

    def __init__(self, session_id: str, inner: SessionWriter, repository: StateRepository, *, next_seq: int) -> None:
        self._id = session_id
        self._inner = inner
        self._repository = repository
        self._next_seq = next_seq
        self._buffer: list[SessionRecord] = []
        self._lock = asyncio.Lock()

    def append(self, message: ModelMessage) -> None:
        self._inner.append(message)
        self._buffer.append(MessageRecord(seq=self._take_seq(), data=message))

    def append_compaction(self, checkpoint: Checkpoint) -> None:
        self._inner.append_compaction(checkpoint)
        self._buffer.append(CompactionRecord(seq=self._take_seq(), data=checkpoint))

    def append_prune(self, before: int) -> None:
        self._inner.append_prune(before)
        self._buffer.append(PruneRecord(seq=self._take_seq(), data=PruneData(before=before)))

    def write(self, data: _WriterData) -> None:
        self._inner.write(data)
        seq = self._take_seq()
        match data:
            case RunStartedData():
                self._buffer.append(RunStartedRecord(seq=seq, data=data))
            case RunEndedData():
                self._buffer.append(RunEndedRecord(seq=seq, data=data))
            case SessionUpdatedData():
                self._buffer.append(SessionUpdatedRecord(seq=seq, data=data))

    async def sync(self) -> None:
        async with self._lock:
            await self._inner.sync()
            await self._commit(writer_open=True)

    async def close(self) -> None:
        async with self._lock:
            await self._inner.close()
            await self._commit(writer_open=False)

    def _take_seq(self) -> int:
        seq = self._next_seq
        self._next_seq += 1
        return seq

    async def _commit(self, *, writer_open: bool) -> None:
        # 事实已持久，投影可由会话记录重建：失败只记日志，缓冲留给下一次重试（apply 按 seq 幂等）。
        records = list(self._buffer)
        try:
            await self._repository.apply(self._id, records, writer_open=writer_open)
        except Exception:
            logger.exception("Failed to commit the projection of session {}", self._id)
            return
        del self._buffer[: len(records)]
