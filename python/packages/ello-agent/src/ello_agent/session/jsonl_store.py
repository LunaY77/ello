"""JsonlSessionStore：SessionStore 的本机实现，每个会话一个按 UTC 日期分层的 JSONL 文件。"""

import asyncio
import os
import sys
import threading
import time
from collections import OrderedDict
from collections.abc import Callable
from dataclasses import dataclass
from datetime import UTC, datetime
from functools import partial
from pathlib import Path
from typing import BinaryIO

from loguru import logger
from pydantic_core import from_json

from ello_agent.context import Checkpoint
from ello_agent.errors import SessionInvalidError, SessionLockedError, SessionNotFoundError
from ello_agent.messages import Message

from ._file_lock import is_same_file_identity, try_lock_fd, unlock_fd
from .records import RECORD, HeaderRecord, PruneData, SessionHeader, SessionRecord, record_of
from .store import Listeners, WriterData, valid_id
from .summary import Fold, SessionPage, SessionSummary, page

DEFAULT_CACHE_SIZE = 1024
DEFAULT_CACHE_TTL_SECONDS = 300.0
_LOCK_VERIFY_ATTEMPTS = 5


class _FileReplacedError(Exception):
    """加锁后发现文件已被删除或替换。"""


class JsonlSessionStore:
    """会话记录保存为 `root` 下按 UTC 日期分层的 JSONL 文件。

    位置是 `<root>/YYYY/MM/DD/session-YYYY-MM-DDThh-mm-ss-<id>.jsonl`，时间取自 ID 前 12 位的
    毫秒时间戳，由 ID 直接算出，不扫描目录。每条记录编码后进入待写缓冲，`sync`/`close` 在线程中
    写入、flush 并执行 fsync（扛断电）。writer 以 `flock` 独占文件，锁随文件关闭或进程退出释放。
    `create`/`open` 在线程中执行时被取消：先等线程跑完并关闭它打开的文件（`create` 还删除文件），
    再传播取消；等待中再次被取消时立即传播，由线程或 executor 在后台清理。

    列表的摘要缓存在进程内：本进程打开的会话由 writer 逐条折叠；其余会话按文件的 `(长度, mtime)`
    判断缓存是否有效，失效时重读该文件，并按 LRU 与 TTL 淘汰。
    """

    def __init__(
        self,
        root: Path,
        *,
        cache_size: int = DEFAULT_CACHE_SIZE,
        cache_ttl: float = DEFAULT_CACHE_TTL_SECONDS,
    ) -> None:
        self._root = root
        self._cache_size = max(0, cache_size)
        self._cache_ttl = max(0.0, cache_ttl)
        self._state_lock = threading.Lock()
        self._writers: dict[str, Fold] = {}
        self._cache: OrderedDict[str, _Cached] = OrderedDict()
        self._listeners = Listeners()

    async def create(self, header: SessionHeader) -> "JsonlWriter":
        """写入头记录并 fsync，独占该会话。

        Raises:
            ValueError: id 不是 32 位小写十六进制。
            FileExistsError: 已存在该 id 的会话。
        """
        if not valid_id(header.id):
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
        path = self.path(session_id)
        try:
            data = await asyncio.to_thread(path.read_bytes)
        except FileNotFoundError as exc:
            raise _not_found(session_id) from exc
        return _parse(data)[0]

    async def delete(self, session_id: str) -> None:
        """删除会话文件，再自下而上删除变空的日期目录（不删除 root）。

        Raises:
            SessionNotFoundError: 没有该会话。
            SessionLockedError: 会话被另一个写入者占用；不删除。
        """
        await asyncio.to_thread(self._delete, session_id)
        self._listeners.notify(session_id)

    async def ids(self) -> list[str]:
        """全部会话 id，无序；位置与 id 算出的位置不一致的文件被忽略，root 不存在时为空。"""
        return await asyncio.to_thread(self._ids)

    async def get_session(self, session_id: str) -> SessionSummary:
        """一个会话的摘要；本进程打开的会话取 writer 的折叠，其余按缓存或重读文件。

        Raises:
            SessionNotFoundError: 没有该会话。
            SessionInvalidError: 会话记录不合法。
        """
        with self._state_lock:
            fold = self._writers.get(session_id)
        if fold is not None:
            return fold.summary(writer_open=True)
        fold = await asyncio.to_thread(self._fold, session_id)
        return fold.summary(writer_open=False)

    async def list_sessions(
        self, *, cwd: str | None = None, agent: str | None = None, cursor: str | None = None, limit: int = 50
    ) -> SessionPage:
        """按 updated_at、id 降序分页列出会话；记录不合法的会话不列出。

        Raises:
            ValueError: limit 不在 1..200 之间，或 cursor 不合法。
        """
        with self._state_lock:
            live = {sid: fold.summary(writer_open=True) for sid, fold in self._writers.items()}
        closed = await asyncio.to_thread(self._closed_summaries, set(live))
        return page([*live.values(), *closed], cwd=cwd, agent=agent, cursor=cursor, limit=limit)

    def subscribe(self, listener: Callable[[str], None]) -> Callable[[], None]:
        """登记摘要变化的监听器。"""
        return self._listeners.subscribe(listener)

    def _closed_summaries(self, skip: set[str]) -> list[SessionSummary]:
        scanned = self._ids()
        scanned_set = set(scanned)
        summaries: list[SessionSummary] = []
        for session_id in scanned:
            if session_id in skip:
                continue
            try:
                summaries.append(self._fold(session_id).summary(writer_open=False))
            except (SessionNotFoundError, SessionInvalidError):
                continue  # 扫描与读取之间被删除，或记录不合法
        self._prune_cache(scanned_set)
        return summaries

    def _prune_cache(self, valid_ids: set[str]) -> None:
        now = time.monotonic()
        with self._state_lock:
            stale = [
                sid
                for sid, entry in self._cache.items()
                if sid not in valid_ids or (now - entry.cached_at > self._cache_ttl)
            ]
            for sid in stale:
                del self._cache[sid]

    def _fold(self, session_id: str) -> Fold:
        """没有打开的 writer 时的摘要：文件的长度与 mtime 未变时取缓存，否则重读折叠。在线程中调用。"""
        path = self.path(session_id)
        try:
            stat = path.stat()
        except FileNotFoundError as exc:
            with self._state_lock:
                self._cache.pop(session_id, None)
            raise _not_found(session_id) from exc
        key = (stat.st_size, stat.st_mtime_ns)
        now = time.monotonic()
        with self._state_lock:
            cached = self._cache.get(session_id)
            if cached is not None and cached.key == key and (now - cached.cached_at <= self._cache_ttl):
                self._cache.move_to_end(session_id)
                return cached.fold
            if cached is not None:
                self._cache.pop(session_id, None)
        try:
            fold = Fold.of(_parse(path.read_bytes())[0])
        except FileNotFoundError as exc:
            raise _not_found(session_id) from exc
        if self._cache_size > 0:
            with self._state_lock:
                self._cache[session_id] = _Cached(key, fold, time.monotonic())
                self._cache.move_to_end(session_id)
                while len(self._cache) > self._cache_size:
                    self._cache.popitem(last=False)
        return fold

    def _track(self, session_id: str, fold: Fold) -> Callable[[bool], None]:
        """登记一个打开的 writer，返回它的释放回调：参数为是否通知摘要变化（被取消的 create/open 不通知）。"""
        with self._state_lock:
            self._writers[session_id] = fold
            self._cache.pop(session_id, None)

        def release(notify: bool) -> None:
            with self._state_lock:
                if self._writers.get(session_id) is fold:
                    del self._writers[session_id]
            if notify:
                self._listeners.notify(session_id)

        return release

    def _ids(self) -> list[str]:
        found = ((path, path.stem[-32:]) for path in self._root.glob("*/*/*/session-*.jsonl"))
        return [sid for path, sid in found if valid_id(sid) and self.path(sid) == path]

    def path(self, session_id: str) -> Path:
        """从会话 ID 计算记录文件的绝对位置。"""
        if not valid_id(session_id):
            raise _not_found(session_id)
        # 48 位毫秒时间戳可超过 datetime 的最大年份；公历每 400 年重复一次。
        cycles, ms = divmod(int(session_id[:12], 16), 146097 * 86400000)
        at = datetime.fromtimestamp(ms // 1000, UTC)
        year = at.year + 400 * cycles
        return self._root / f"{year}/{at:%m/%d}" / f"session-{year}-{at:%m-%dT%H-%M-%S}-{session_id}.jsonl"

    def _create(self, header: SessionHeader) -> "JsonlWriter":
        path = self.path(header.id)
        path.parent.mkdir(parents=True, exist_ok=True)
        file = _open_and_lock_for_create(path)
        writer: JsonlWriter | None = None
        try:
            file.truncate(0)
            fold = Fold.start(header)
            writer = JsonlWriter(file, 0, fold, self._listeners, self._track(header.id, fold))
            writer.write_header(header)
            os.fsync(file.fileno())
        except BaseException:
            if writer is not None:
                writer.release()
            else:
                unlock_fd(file.fileno())
                file.close()
            self._remove(path)
            raise
        logger.debug("Created session file for session_id={}", header.id)
        return writer

    def _discard_created(self, writer: "JsonlWriter") -> None:
        self._remove(writer.release())

    def _remove(self, path: Path) -> None:
        path.unlink(missing_ok=True)
        self._prune_dirs(path.parent)

    def _open(self, session_id: str) -> tuple["JsonlWriter", list[SessionRecord]]:
        path = self.path(session_id)
        try:
            file = path.open("r+b")
        except FileNotFoundError as exc:
            raise _not_found(session_id) from exc
        try:
            _lock_and_verify(file, path)
            raw = file.read()
            records, valid_bytes = _parse(raw)
            if valid_bytes < len(raw):
                logger.warning(
                    "Truncated {} trailing partial bytes in session_id={}",
                    len(raw) - valid_bytes,
                    session_id,
                )
            file.truncate(valid_bytes)
            file.seek(valid_bytes)
        except _FileReplacedError as exc:
            file.close()
            raise _not_found(session_id) from exc
        except BaseException:
            file.close()
            raise
        fold = Fold.of(records)
        logger.debug("Opened session_id={} with {} records", session_id, len(records))
        return JsonlWriter(file, len(records), fold, self._listeners, self._track(session_id, fold)), records

    def _delete(self, session_id: str) -> None:
        path = self.path(session_id)
        try:
            file = path.open("rb")
        except FileNotFoundError as exc:
            raise _not_found(session_id) from exc
        try:
            if sys.platform != "win32":
                with file:
                    _lock_and_verify(file, path)
                    path.unlink()
            else:
                # Windows 不允许删除已被打开的文件句柄，先验锁再解锁关闭句柄后 unlink。
                with file:
                    _lock_and_verify(file, path)
                    unlock_fd(file.fileno())
                try:
                    path.unlink()
                except FileNotFoundError as exc:
                    raise _not_found(session_id) from exc
        except _FileReplacedError as exc:
            raise _not_found(session_id) from exc
        with self._state_lock:
            self._cache.pop(session_id, None)
        self._prune_dirs(path.parent)
        logger.debug("Deleted session_id={}", session_id)

    def _prune_dirs(self, directory: Path) -> None:
        while directory != self._root and directory.is_relative_to(self._root):
            try:
                directory.rmdir()
            except OSError:  # 非空或已被删除
                return
            directory = directory.parent


class JsonlWriter:
    """一个已打开会话文件的追加端；按 seq 连续写入，每条记录写入后立即 flush，并折叠进会话摘要。"""

    def __init__(
        self, file: BinaryIO, next_seq: int, fold: Fold, listeners: Listeners, release: Callable[[bool], None]
    ) -> None:
        self._file = file
        self._seq = next_seq
        self._fold = fold
        self._listeners = listeners
        self._release = release
        self._session_id = Path(file.name).stem[-32:]
        self._closed = False
        self._io_lock = asyncio.Lock()

    def write_header(self, header: SessionHeader) -> None:
        """写入头记录；只由 `JsonlSessionStore.create` 在工作线程中调用。"""
        line = RECORD.dump_json(HeaderRecord(seq=self._seq, data=header), exclude_none=True) + b"\n"
        self._file.write(line)
        self._file.flush()
        self._seq += 1

    def append(self, message: Message) -> None:
        """写入一条 `item` 记录。"""
        self._write(record_of(self._seq, message))

    def append_compaction(self, checkpoint: Checkpoint) -> None:
        """写入一条 `compaction` 记录。"""
        self._write(record_of(self._seq, checkpoint))

    def append_prune(self, before: int) -> None:
        """写入一条 `prune` 记录。"""
        self._write(record_of(self._seq, PruneData(before=before)))

    def write(self, data: WriterData) -> None:
        """写入一条 `run.started`、`run.ended` 或 `session.updated` 记录。"""
        self._write(record_of(self._seq, data))

    def release(self) -> Path:
        """不 fsync 直接关闭文件并释放锁，返回文件路径；只用于丢弃被取消的 create/open 打开的会话。"""
        self._closed = True
        unlock_fd(self._file.fileno())
        self._file.close()
        self._release(False)
        return Path(self._file.name)

    async def sync(self) -> None:
        """把已写入的记录在线程中 fsync 到磁盘，然后通知摘要变化。"""
        async with self._io_lock:
            if self._closed:
                return
            await asyncio.to_thread(os.fsync, self._file.fileno())
        self._listeners.notify(self._session_id)

    async def close(self) -> None:
        """fsync 后关闭文件释放锁，然后通知摘要变化；可重复调用。"""
        async with self._io_lock:
            if self._closed:
                return
            self._closed = True
            try:
                await asyncio.to_thread(_fsync_and_close, self._file)
            finally:
                self._release(True)

    def _write(self, record: SessionRecord) -> None:
        if self._closed:
            raise ValueError("The session writer is closed")
        self._file.write(RECORD.dump_json(record, exclude_none=True) + b"\n")
        self._file.flush()
        self._seq += 1
        if not isinstance(record, HeaderRecord):
            self._fold.add(record)


@dataclass(frozen=True)
class _Cached:
    """一个没有打开 writer 的会话的摘要缓存；`key` 是折叠时文件的 `(长度, mtime_ns)`。"""

    key: tuple[int, int]
    fold: Fold
    cached_at: float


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
        except Exception:  # noqa: BLE001  # 后台线程已失败，无需再丢弃结果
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
    except Exception:  # noqa: BLE001  # 后台线程清理失败仅记录日志，避免覆盖取消传播
        logger.exception("Failed to discard a session left by a cancelled create/open")


def _discard_opened(opened: tuple["JsonlWriter", list[SessionRecord]]) -> None:
    opened[0].release()


def _lock_and_verify(file: BinaryIO, path: Path) -> None:
    if not try_lock_fd(file.fileno()):
        raise SessionLockedError()
    if not is_same_file_identity(file, path):
        unlock_fd(file.fileno())
        raise _FileReplacedError()


def _open_and_lock_for_create(path: Path) -> BinaryIO:
    for _ in range(_LOCK_VERIFY_ATTEMPTS):
        file = path.open("a+b")
        try:
            _lock_and_verify(file, path)
        except _FileReplacedError:
            file.close()
            continue
        except SessionLockedError as exc:
            has_rec = _has_record(file)
            file.close()
            if has_rec:
                raise FileExistsError(path) from exc
            raise
        except BaseException:
            file.close()
            raise
        if _has_record(file):
            file.close()
            raise FileExistsError(path)
        return file
    raise SessionLockedError()


def _fsync_and_close(file: BinaryIO) -> None:
    try:
        os.fsync(file.fileno())
    finally:
        unlock_fd(file.fileno())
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
        raise SessionInvalidError("Session file has no complete header")
    return records, sum(map(len, lines))


def _has_record(file: BinaryIO) -> bool:
    file.seek(0)
    first = file.readline()
    return bool(first) and (not _is_partial(first) or bool(file.read(1)))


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
    if isinstance(record, HeaderRecord) and not {"v", "harness"}.issubset(record.data.model_fields_set):
        raise SessionInvalidError("Session header is missing its version or harness")
    if record.seq != index or isinstance(record, HeaderRecord) != (index == 0):
        raise SessionInvalidError(f"Session file has an unexpected record at line {index + 1}")
    return record
