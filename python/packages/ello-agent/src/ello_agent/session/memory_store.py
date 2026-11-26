"""MemorySessionStore：SessionStore 的内存实现；进程退出即丢失。用于测试、嵌入与一次性运行。"""

from collections.abc import Callable

from ello_agent.context import Checkpoint
from ello_agent.errors import SessionLockedError, SessionNotFoundError
from ello_agent.messages import Message

from .records import HeaderRecord, PruneData, SessionHeader, SessionRecord, record_of
from .store import Listeners, WriterData, valid_id
from .summary import Fold, SessionPage, SessionSummary, page

type Data = Message | Checkpoint | PruneData | WriterData


class MemorySessionStore:
    """会话记录保存在进程内的列表中；与文件实现相同地独占 writer、分配 seq 与派生摘要。"""

    def __init__(self) -> None:
        self._records: dict[str, list[SessionRecord]] = {}
        self._folds: dict[str, Fold] = {}
        self._open: set[str] = set()
        self._listeners = Listeners()

    async def create(self, header: SessionHeader) -> "MemoryWriter":
        """写入头记录并独占该会话。

        Raises:
            ValueError: id 不是 32 位小写十六进制。
            FileExistsError: 已存在该 id 的会话。
        """
        if not valid_id(header.id):
            raise ValueError(f"Invalid session id: {header.id!r}")
        if header.id in self._records:
            raise FileExistsError(f"Session {header.id} already exists")
        self._records[header.id] = [HeaderRecord(seq=0, data=header)]
        self._folds[header.id] = Fold.start(header)
        return self._writer(header.id)

    async def open(self, session_id: str) -> tuple["MemoryWriter", list[SessionRecord]]:
        """独占打开已有会话以继续追加。

        Raises:
            SessionNotFoundError: 没有该会话。
            SessionLockedError: 会话已被其他写入者占用。
        """
        records = self._require(session_id)
        if session_id in self._open:
            raise SessionLockedError()
        return self._writer(session_id), list(records)

    async def read(self, session_id: str) -> list[SessionRecord]:
        """全部记录的副本。

        Raises:
            SessionNotFoundError: 没有该会话。
        """
        return list(self._require(session_id))

    async def delete(self, session_id: str) -> None:
        """删除会话。

        Raises:
            SessionNotFoundError: 没有该会话。
            SessionLockedError: 会话被另一个写入者占用；不删除。
        """
        self._require(session_id)
        if session_id in self._open:
            raise SessionLockedError()
        del self._records[session_id], self._folds[session_id]
        self._listeners.notify(session_id)

    async def ids(self) -> list[str]:
        """全部会话 id。"""
        return list(self._records)

    async def get_session(self, session_id: str) -> SessionSummary:
        """一个会话的摘要。

        Raises:
            SessionNotFoundError: 没有该会话。
        """
        self._require(session_id)
        return self._folds[session_id].summary(writer_open=session_id in self._open)

    async def list_sessions(
        self, *, cwd: str | None = None, agent: str | None = None, cursor: str | None = None, limit: int = 50
    ) -> SessionPage:
        """按 updated_at、id 降序分页列出会话。

        Raises:
            ValueError: limit 不在 1..200 之间，或 cursor 不合法。
        """
        summaries = (fold.summary(writer_open=sid in self._open) for sid, fold in self._folds.items())
        return page(summaries, cwd=cwd, agent=agent, cursor=cursor, limit=limit)

    def subscribe(self, listener: Callable[[str], None]) -> Callable[[], None]:
        """登记摘要变化的监听器。"""
        return self._listeners.subscribe(listener)

    def _writer(self, session_id: str) -> "MemoryWriter":
        self._open.add(session_id)
        records, fold = self._records[session_id], self._folds[session_id]

        def append(data: Data) -> None:
            record = record_of(len(records), data)
            records.append(record)
            fold.add(record)

        def closed(notify: bool = True) -> None:
            self._open.discard(session_id)
            if notify:
                self._listeners.notify(session_id)

        return MemoryWriter(append, lambda: self._listeners.notify(session_id), closed)

    def _require(self, session_id: str) -> list[SessionRecord]:
        if (records := self._records.get(session_id)) is None:
            raise SessionNotFoundError(f"Session {session_id} not found")
        return records


class MemoryWriter:
    """一个已打开的内存会话的追加端；记录写入、通知与释放都由 store 提供。"""

    def __init__(
        self, append: Callable[[Data], None], synced: Callable[[], None], closed: Callable[[bool], None]
    ) -> None:
        self._append = append
        self._synced = synced
        self._release = closed
        self._closed = False

    def append(self, message: Message) -> None:
        """追加一条 `item` 记录。"""
        self._write(message)

    def append_compaction(self, checkpoint: Checkpoint) -> None:
        """追加一条 `compaction` 记录。"""
        self._write(checkpoint)

    def append_prune(self, before: int) -> None:
        """追加一条 `prune` 记录。"""
        self._write(PruneData(before=before))

    def write(self, data: WriterData) -> None:
        """追加一条运行记录或会话参数更新。"""
        self._write(data)

    def release(self) -> None:
        """不通知监听器直接释放会话；只用于回滚未完成创建的会话。"""
        if not self._closed:
            self._closed = True
            self._release(False)

    async def sync(self) -> None:
        """记录已在内存中；通知摘要变化。"""
        self._synced()

    async def close(self) -> None:
        """释放会话；可重复调用。"""
        if not self._closed:
            self._closed = True
            self._release(True)

    def _write(self, data: Data) -> None:
        if self._closed:
            raise ValueError("The session writer is closed")
        self._append(data)
