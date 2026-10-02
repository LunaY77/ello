"""JsonlSessionStore：SessionStore 的本机实现，每个会话一个按 UTC 日期分层的 JSONL 文件。"""

import asyncio
import fcntl
import os
import re
import threading
from collections.abc import Callable
from datetime import UTC, datetime
from functools import partial
from pathlib import Path
from typing import BinaryIO

from loguru import logger
from pydantic_ai.messages import ModelMessage
from pydantic_core import from_json

from ello_server.agent import Checkpoint
from ello_server.errors import SessionInvalidError, SessionLockedError, SessionNotFoundError

from .records import (
    RECORD,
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
    SessionUpdatedData,
    SessionUpdatedRecord,
)
from .store import WriterData

_SESSION_ID = re.compile(r"[0-9a-f]{32}")


class JsonlSessionStore:
    """会话记录保存为 `root` 下按 UTC 日期分层的 JSONL 文件。

    位置是 `<root>/YYYY/MM/DD/session-YYYY-MM-DDThh-mm-ss-<id>.jsonl`，时间取自 ID 前 12 位的
    毫秒时间戳，由 ID 直接算出，不扫描目录。每条记录写入后立即 flush（进程崩溃不丢），`sync`
    执行 fsync（扛断电）。writer 以 `flock` 独占文件，锁随文件关闭或进程退出释放。
    `create`/`open` 在线程中执行时被取消：先等线程跑完并关闭它打开的文件（`create` 还删除文件），
    再传播取消；等待中再次被取消时立即传播，由线程或 executor 在后台清理。
    """

    def __init__(self, root: Path) -> None:
        self._root = root

    async def create(self, header: SessionHeader) -> "JsonlWriter":
        """写入头记录并 fsync，独占该会话。

        Raises:
            ValueError: id 不是 32 位小写十六进制。
            FileExistsError: 已存在该 id 的会话。
        """
        if not _SESSION_ID.fullmatch(header.id):
            raise ValueError(f"Invalid session id: {header.id!r}")
        return await _finish_in_thread(partial(self._create, header), self._discard_created)

    async def open(self, session_id: str) -> tuple["JsonlWriter", list[SessionRecord]]:
        """独占打开已有会话以继续追加，截掉写入中途留下的尾行。

        Raises:
            SessionNotFoundError: 没有该会话（含 id 格式不合法）。
            SessionInvalidError: 缺少头记录、版本不受支持、seq 不连续或记录不合法。
            SessionLockedError: 会话已被其他写入者占用。
        """
        return await _finish_in_thread(partial(self._open, session_id), _discard_opened)

    async def read(self, session_id: str) -> list[SessionRecord]:
        """只读取全部有效记录：不加锁、不截断，忽略写入中途留下的尾行。

        Raises:
            SessionNotFoundError: 没有该会话（含 id 格式不合法）。
            SessionInvalidError: 缺少头记录、版本不受支持、seq 不连续或记录不合法。
        """
        path = self._path(session_id)
        try:
            data = await asyncio.to_thread(path.read_bytes)
        except FileNotFoundError:
            raise _not_found(session_id) from None
        return _parse(data)[0]

    async def delete(self, session_id: str) -> None:
        """删除会话文件，再自下而上删除变空的日期目录（不删除 root）。

        Raises:
            SessionNotFoundError: 没有该会话。
            SessionLockedError: 会话被另一个写入者占用；不删除。
        """
        await asyncio.to_thread(self._delete, session_id)

    async def ids(self) -> list[str]:
        """全部会话 id，无序；位置与 id 算出的位置不一致的文件被忽略，root 不存在时为空。"""
        return await asyncio.to_thread(self._ids)

    def _ids(self) -> list[str]:
        found = ((path, path.stem[-32:]) for path in self._root.glob("*/*/*/session-*.jsonl"))
        return [sid for path, sid in found if _SESSION_ID.fullmatch(sid) and self._path(sid) == path]

    def _path(self, session_id: str) -> Path:
        if not _SESSION_ID.fullmatch(session_id):
            raise _not_found(session_id)
        at = datetime.fromtimestamp(int(session_id[:12], 16) / 1000, UTC)
        return self._root / f"{at:%Y/%m/%d}" / f"session-{at:%Y-%m-%dT%H-%M-%S}-{session_id}.jsonl"

    def _create(self, header: SessionHeader) -> "JsonlWriter":
        path = self._path(header.id)
        path.parent.mkdir(parents=True, exist_ok=True)
        file = path.open("xb")
        try:
            _lock(file)
            writer = JsonlWriter(file, 0)
            writer.write_header(header)
            os.fsync(file.fileno())
        except BaseException:
            file.close()
            self._remove(path)
            raise
        return writer

    def _discard_created(self, writer: "JsonlWriter") -> None:
        self._remove(writer.release())

    def _remove(self, path: Path) -> None:
        path.unlink(missing_ok=True)
        self._prune_dirs(path.parent)

    def _open(self, session_id: str) -> tuple["JsonlWriter", list[SessionRecord]]:
        try:
            file = self._path(session_id).open("r+b")
        except FileNotFoundError:
            raise _not_found(session_id) from None
        try:
            _lock(file)
            if os.fstat(file.fileno()).st_nlink == 0:  # 打开与加锁之间被删除
                raise _not_found(session_id)
            records, valid_bytes = _parse(file.read())
            file.truncate(valid_bytes)
            file.seek(valid_bytes)
        except BaseException:
            file.close()
            raise
        return JsonlWriter(file, len(records)), records

    def _delete(self, session_id: str) -> None:
        path = self._path(session_id)
        try:
            file = path.open("rb")
        except FileNotFoundError:
            raise _not_found(session_id) from None
        with file:
            _lock(file)
            path.unlink()
        self._prune_dirs(path.parent)

    def _prune_dirs(self, directory: Path) -> None:
        while directory != self._root and directory.is_relative_to(self._root):
            try:
                directory.rmdir()
            except OSError:  # 非空或已被删除
                return
            directory = directory.parent


class JsonlWriter:
    """一个已打开会话文件的追加端；按 seq 连续写入，每条记录写入后立即 flush。"""

    def __init__(self, file: BinaryIO, next_seq: int) -> None:
        self._file = file
        self._seq = next_seq

    def write_header(self, header: SessionHeader) -> None:
        """写入头记录；只由 `JsonlSessionStore.create` 调用。"""
        self._write(HeaderRecord(seq=self._seq, data=header))

    def append(self, message: ModelMessage) -> None:
        """写入一条 `message` 记录。"""
        self._write(MessageRecord(seq=self._seq, data=message))

    def append_compaction(self, checkpoint: Checkpoint) -> None:
        """写入一条 `compaction` 记录。"""
        self._write(CompactionRecord(seq=self._seq, data=checkpoint))

    def append_prune(self, before: int) -> None:
        """写入一条 `prune` 记录。"""
        self._write(PruneRecord(seq=self._seq, data=PruneData(before=before)))

    def write(self, data: WriterData) -> None:
        """写入一条 `run.started`、`run.ended` 或 `session.updated` 记录。"""
        match data:
            case RunStartedData():
                self._write(RunStartedRecord(seq=self._seq, data=data))
            case RunEndedData():
                self._write(RunEndedRecord(seq=self._seq, data=data))
            case SessionUpdatedData():
                self._write(SessionUpdatedRecord(seq=self._seq, data=data))

    def release(self) -> Path:
        """不 fsync 直接关闭文件并释放锁，返回文件路径；只用于丢弃被取消的 create/open 打开的会话。"""
        self._file.close()
        return Path(self._file.name)

    async def sync(self) -> None:
        """把已写入的记录 fsync 到磁盘。"""
        await asyncio.to_thread(os.fsync, self._file.fileno())

    async def close(self) -> None:
        """fsync 后关闭文件并释放锁；可重复调用。"""
        if not self._file.closed:
            await asyncio.to_thread(_fsync_and_close, self._file)

    def _write(self, record: SessionRecord) -> None:
        self._file.write(RECORD.dump_json(record, exclude_none=True) + b"\n")
        self._file.flush()
        self._seq += 1


async def _finish_in_thread[T](call: Callable[[], T], discard: Callable[[T], None]) -> T:
    """在线程中执行 call 并返回结果；被取消时丢弃线程的结果后再传播取消。

    线程不能被中断。第一次被取消时，在 shield 下等线程跑完并丢弃结果，然后传播取消，所以调用方
    看到取消时句柄已经关闭。等待中再次被取消（包括 `asyncio.run` 收尾时取消全部任务）就立即
    传播，丢弃交给线程或 executor，不依赖本协程再次被调度。`run_in_executor` 返回的是 Future
    而不是 Task，Runner 收尾时不会取消它。
    """
    loop = asyncio.get_running_loop()
    handoff = _Handoff(discard)
    future = loop.run_in_executor(None, handoff.run, call)
    try:
        return await asyncio.shield(future)
    except asyncio.CancelledError:
        await handoff.settle(loop, future)
        raise


class _Handoff[T]:
    """线程与等待它的协程之间交接结果：恰好一方负责丢弃。"""

    def __init__(self, discard: Callable[[T], None]) -> None:
        self._discard = discard
        self._lock = threading.Lock()
        self._abandoned = False
        self._delivered: list[T] = []

    def run(self, call: Callable[[], T]) -> T:
        """在线程中执行；协程已放弃时由线程自己丢弃结果。"""
        result = call()
        with self._lock:
            keep = not self._abandoned
            if keep:
                self._delivered.append(result)
        if not keep:
            _discard_quietly(self._discard, result)
        return result

    async def settle(self, loop: asyncio.AbstractEventLoop, future: asyncio.Future[T]) -> None:
        """第一次取消之后：等线程跑完并丢弃结果；期间再被取消就放弃，交给后台清理。"""
        try:
            result = await asyncio.shield(future)
        except asyncio.CancelledError:
            self._abandon(loop)
            raise
        except Exception:
            return  # 线程失败，没有需要丢弃的结果
        await asyncio.shield(loop.run_in_executor(None, _discard_quietly, self._discard, result))

    def _abandon(self, loop: asyncio.AbstractEventLoop) -> None:
        with self._lock:
            self._abandoned = True
            ready, self._delivered = self._delivered, []
        if ready:
            future = loop.run_in_executor(None, _discard_quietly, self._discard, ready[0])
            # 没有人等待这个 future；取走结果，避免 "exception was never retrieved"。
            future.add_done_callback(lambda done: done.cancelled() or done.exception())


def _discard_quietly[T](discard: Callable[[T], None], result: T) -> None:
    # 在线程里执行，没有调用方可以接收异常；取消已经在传播，这里只记录。
    try:
        discard(result)
    except Exception:
        logger.exception("Failed to discard a session left by a cancelled create/open")


def _discard_opened(opened: tuple["JsonlWriter", list[SessionRecord]]) -> None:
    opened[0].release()


def _lock(file: BinaryIO) -> None:
    try:
        fcntl.flock(file.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
    except BlockingIOError:
        raise SessionLockedError() from None


def _fsync_and_close(file: BinaryIO) -> None:
    try:
        os.fsync(file.fileno())
    finally:
        file.close()


def _not_found(session_id: str) -> SessionNotFoundError:
    return SessionNotFoundError(f"Session {session_id} not found")


def _parse(data: bytes) -> tuple[list[SessionRecord], int]:
    """解析全部有效记录，返回记录和有效字节数；写入中途留下的尾行不计入。"""
    lines = data.splitlines(keepends=True)
    if lines and _is_partial(lines[-1]):
        lines.pop()
    records = [_record(index, line) for index, line in enumerate(lines)]
    if not records:
        raise SessionInvalidError("Session file has no header")
    return records, sum(map(len, lines))


def _is_partial(line: bytes) -> bool:
    """写入中途退出留下的尾行：每条记录连同换行一次写入，所以缺少换行或 JSON 不完整的只可能是它。"""
    if not line.endswith(b"\n"):
        return True
    try:
        from_json(line)
    except ValueError:
        return True
    return False


def _record(index: int, line: bytes) -> SessionRecord:
    # JSON 完整但校验失败的行（包括新版本写入的未知 kind）不是残行，不能截断。
    try:
        record = RECORD.validate_json(line)
    except ValueError as exc:  # 包括 ValidationError
        raise SessionInvalidError(f"Session file has an invalid record at line {index + 1}") from exc
    if record.seq != index or isinstance(record, HeaderRecord) != (index == 0):
        raise SessionInvalidError(f"Session file has an unexpected record at line {index + 1}")
    return record
