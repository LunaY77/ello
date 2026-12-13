"""Append-Only DAG JSONL v4 存储引擎：字节偏移索引、O(k) pread、非破坏性 Rewind/Restore/Fork 与崩溃尾部恢复。"""

from __future__ import annotations

import asyncio
import os
import sys
import threading
from collections import OrderedDict
from collections.abc import Collection, Mapping, Sequence
from dataclasses import dataclass
from datetime import UTC, datetime
from functools import partial
from pathlib import Path
from typing import BinaryIO

from loguru import logger
from pydantic_core import from_json

from ello_agent.context import Checkpoint, estimate_tokens
from ello_agent.errors import InvalidParameterError, SessionInvalidError, SessionLockedError, SessionNotFoundError
from ello_agent.messages import (
    BrowserPageRefPart,
    ComputerSnapshotRefPart,
    DesignAnnotationBatchPart,
    FunctionCallItem,
    FunctionCallOutputItem,
    JsonObject,
    Message,
    SourceCitation,
    is_image_part,
)

from ._file_lock import is_same_file_identity, try_lock_fd, unlock_fd
from .records import RunEndedData, RunStartedData
from .records_v4 import (
    CONTROL_RECORD_KINDS,
    FORMAT_VERSION_V4,
    RECORD_V4,
    CheckpointV4,
    CompactionRecordV4,
    HeaderRecordV4,
    ItemDataV4,
    ItemRecordV4,
    PruneDataV4,
    PruneRecordV4,
    RewindAppliedData,
    RewindAppliedRecordV4,
    RewindRestoredData,
    RewindRestoredRecordV4,
    RunEndedRecordV4,
    RunStartedRecordV4,
    SessionHeaderV4,
    SessionParamsV4,
    SessionRecordV4,
    SessionUpdatedDataV4,
    SessionUpdatedRecordV4,
    SystemNoticeData,
    SystemNoticeRecordV4,
    extract_prefill,
)
from .ulid import new_node_id, new_rewind_id, new_v4_session_id, valid_v4_session_id

DEFAULT_MAX_CACHED_INDEXES = 256
_LOCK_ATTEMPTS = 5


class _FileReplacedError(Exception):
    """加锁后发现文件已被替换或删除。"""


@dataclass(frozen=True)
class NodeIndexEntry:
    """单条 v4 记录的轻量拓扑与字节偏移索引，可直接映射至 SQLite `session_nodes`。"""

    node_id: str
    parent_node_id: str | None
    seq: int
    kind: str
    role: str | None
    reply_to_node_id: str | None
    run_id: str | None
    input_id: str | None
    source_kind: str | None
    source_connector_id: str | None
    git_checkpoint_ref: str | None
    has_file_changes: bool
    has_images: bool
    token_estimate: int
    byte_offset: int
    byte_length: int
    created_at: datetime


@dataclass(frozen=True)
class DagContextState:
    """沿 `[root -> active_head_node_id]` 活跃链重建出的完整上下文状态。"""

    messages: tuple[Message, ...]
    message_node_ids: tuple[str, ...]
    checkpoint: Checkpoint | None
    pruned_before: int
    checkpoint_v4: CheckpointV4 | None
    pruned_before_node_id: str | None
    active_head_node_id: str | None
    params: SessionParamsV4


@dataclass(frozen=True)
class RewindResult:
    """非破坏性 Rewind 的结果载荷，用于服务端持久化与前端回填 Composer。"""

    rewind_id: str
    before_node_id: str
    prev_head_node_id: str
    new_head_node_id: str | None
    discarded_count: int
    discarded_node_ids: tuple[str, ...]
    prefill_text: str
    prefill_attachments: tuple[JsonObject, ...]
    disk_changes_kept: bool
    git_checkpoint_ref: str | None
    pre_rewind_git_ref: str | None


@dataclass(frozen=True)
class RestoreResult:
    """服务端原子 Restore 的结果载荷。"""

    rewind_id: str
    restored_head_node_id: str
    previous_head_node_id: str | None
    restored_git_ref: str | None


@dataclass(frozen=True)
class ForkResult:
    """非破坏性 Fork 的结果载荷，含新会话 ID 与全局唯一节点映射。"""

    session_id: str
    parent_session_id: str
    forked_from_node_id: str | None
    active_head_node_id: str | None
    copied_nodes: int
    node_id_map: Mapping[str, str]


@dataclass(frozen=True)
class TailRecoveryResult:
    """崩溃尾部扫描恢复结果。"""

    session_id: str
    from_offset: int
    valid_bytes: int
    truncated_bytes: int
    recovered_entries: tuple[NodeIndexEntry, ...]
    active_head_node_id: str | None
    latest_seq: int


class SessionDagIndex:
    """单个 v4 会话的内存 DAG 拓扑与字节偏移索引。"""

    def __init__(self, session_id: str) -> None:
        self.session_id = session_id
        self.header: SessionHeaderV4 | None = None
        self.nodes_by_id: dict[str, NodeIndexEntry] = {}
        self.entries_by_seq: list[NodeIndexEntry] = []
        self.active_head_node_id: str | None = None
        self.rewinds: dict[str, RewindAppliedData] = {}
        self.restored_rewind_ids: set[str] = set()
        self.latest_seq: int = -1
        self.valid_bytes: int = 0

    @property
    def next_seq(self) -> int:
        """下一条待写入记录的递增序号。"""
        return self.latest_seq + 1

    def clone(self) -> SessionDagIndex:
        """返回隔离开容器引用的浅克隆快照，供并发只读与写时复制扫描使用。"""
        copy = SessionDagIndex(self.session_id)
        copy.header = self.header
        copy.nodes_by_id = dict(self.nodes_by_id)
        copy.entries_by_seq = list(self.entries_by_seq)
        copy.active_head_node_id = self.active_head_node_id
        copy.rewinds = dict(self.rewinds)
        copy.restored_rewind_ids = set(self.restored_rewind_ids)
        copy.latest_seq = self.latest_seq
        copy.valid_bytes = self.valid_bytes
        return copy

    def apply(self, record: SessionRecordV4, *, byte_offset: int, byte_length: int) -> NodeIndexEntry:
        """把一条已校验的 v4 记录合入索引并推进活跃头指针。"""
        if record.seq != self.next_seq:
            raise SessionInvalidError(f"Session {self.session_id} expected seq {self.next_seq}, got {record.seq}")
        if record.node_id in self.nodes_by_id:
            raise SessionInvalidError(f"Duplicate node_id {record.node_id!r} in session {self.session_id}")
        entry = _index_entry(record, byte_offset=byte_offset, byte_length=byte_length)
        self._apply_record_state(record, entry)
        self.nodes_by_id[entry.node_id] = entry
        self.entries_by_seq.append(entry)
        self.latest_seq = record.seq
        self.valid_bytes = byte_offset + byte_length
        return entry

    def _apply_record_state(self, record: SessionRecordV4, entry: NodeIndexEntry) -> None:
        if isinstance(record, HeaderRecordV4):
            if record.seq != 0:
                raise SessionInvalidError("Session header record must appear at seq 0")
            self.header = record.data
            return
        if self.header is None:
            raise SessionInvalidError("Session record 0 must be a v4 header")
        if isinstance(record, RewindAppliedRecordV4):
            self.rewinds[record.data.rewind_id] = record.data
            self.active_head_node_id = record.data.new_head_node_id
            return
        if isinstance(record, RewindRestoredRecordV4):
            self.restored_rewind_ids.add(record.data.rewind_id)
            self.active_head_node_id = record.data.restored_head_node_id
            return
        self.active_head_node_id = entry.node_id

    def chain_to(self, head_node_id: str | None) -> list[NodeIndexEntry]:
        """沿 `parent_node_id` 回溯至根，返回正序 `[root -> head_node_id]` 链。"""
        if head_node_id is None:
            return []
        chain: list[NodeIndexEntry] = []
        seen: set[str] = set()
        cursor: str | None = head_node_id
        while cursor is not None:
            if cursor in seen:
                raise SessionInvalidError(f"Cycle detected at node {cursor!r} in session {self.session_id}")
            entry = self.nodes_by_id.get(cursor)
            if entry is None:
                raise SessionInvalidError(f"Missing parent node {cursor!r} in session {self.session_id}")
            seen.add(cursor)
            chain.append(entry)
            cursor = entry.parent_node_id
        chain.reverse()
        return chain

    def active_branch(self) -> list[NodeIndexEntry]:
        """返回当前活跃分支上的全部节点（正序）。"""
        return self.chain_to(self.active_head_node_id)

    def active_item_node_ids(self) -> list[str]:
        """返回当前活跃分支上所有 `item` 节点的 ID 列表。"""
        return [entry.node_id for entry in self.active_branch() if entry.kind == "item"]

    def file_changes_after_map(self) -> dict[str, bool]:
        """O(N) 反向扫描计算活跃分支每个节点及其后续节点是否存在文件变更。"""
        branch = self.active_branch()
        flags: dict[str, bool] = {}
        seen_change = False
        for entry in reversed(branch):
            seen_change = seen_change or entry.has_file_changes
            flags[entry.node_id] = seen_change
        return flags

    def has_file_changes_after(self, node_id: str) -> bool:
        """判断给定活跃分支节点（含）之后是否存在文件写变更。"""
        return self.file_changes_after_map().get(node_id, False)


class DagJsonlSessionStore:
    """Append-Only DAG JSONL v4 会话存储。

    每个会话保存在 `<root>/<session_id>.v4.jsonl` 中，严守严格追加语义（永不删改已提交历史字节），
    维护有界 LRU 字节偏移索引以支撑 `O(k) pread` 尾部读取、非破坏性 `rewind`/`restore`/`fork`
    以及崩溃后的增量尾部扫描恢复。
    """

    def __init__(self, root: Path, *, max_cached_indexes: int = DEFAULT_MAX_CACHED_INDEXES) -> None:
        if max_cached_indexes < 0:
            raise ValueError("max_cached_indexes must be non-negative")
        self._root = root
        self._max_cached = max_cached_indexes
        self._lock = threading.Lock()
        self._open_writers: dict[str, SessionDagIndex] = {}
        self._index_cache: OrderedDict[str, SessionDagIndex] = OrderedDict()

    @property
    def root(self) -> Path:
        """会话存储根目录。"""
        return self._root

    def path(self, session_id: str) -> Path:
        """返回指定会话的 `.v4.jsonl` 文件路径。"""
        if not valid_v4_session_id(session_id):
            raise SessionNotFoundError(f"Session {session_id} not found")
        return self._root / f"{session_id}.v4.jsonl"

    async def create(self, header: SessionHeaderV4) -> DagSessionWriter:
        """创建新 v4 会话文件、写入头记录并 fsync，返回独占写入句柄。"""
        if not valid_v4_session_id(header.id):
            raise ValueError(f"Invalid v4 session id: {header.id!r}")
        return await asyncio.to_thread(self._create_sync, header)

    async def open(self, session_id: str) -> tuple[DagSessionWriter, SessionDagIndex]:
        """独占打开已有 v4 会话并清理可能残留的崩溃半行，返回写入句柄与最新索引。"""
        return await asyncio.to_thread(self._open_sync, session_id)

    async def get_index(self, session_id: str) -> SessionDagIndex:
        """获取会话的字节偏移与 DAG 索引（增量尾部扫描，不重写文件）。"""
        return await asyncio.to_thread(self._load_index_sync, session_id)

    async def read_node(self, session_id: str, node_id: str) -> SessionRecordV4:
        """按索引以单次 O(1) `os.pread` 读取指定节点。"""
        records = await self.read_nodes(session_id, (node_id,))
        return records[0]

    async def read_nodes(self, session_id: str, node_ids: Sequence[str]) -> list[SessionRecordV4]:
        """按索引以 O(k) `os.pread` 读取指定节点列表。"""
        return await asyncio.to_thread(self._read_nodes_sync, session_id, tuple(node_ids))

    async def read_tail(
        self,
        session_id: str,
        limit: int,
        *,
        active_only: bool = True,
        before_seq: int | None = None,
        kinds: Collection[str] | None = None,
    ) -> list[SessionRecordV4]:
        """按字节偏移索引执行 O(k) `os.pread` 尾部读取，绝不整文件反序列化。"""
        if limit < 1:
            raise ValueError("limit must be at least 1")
        return await asyncio.to_thread(
            self._read_tail_sync,
            session_id,
            limit,
            active_only=active_only,
            before_seq=before_seq,
            kinds=frozenset(kinds) if kinds is not None else None,
        )

    async def active_records(self, session_id: str) -> list[SessionRecordV4]:
        """仅沿 `[root -> active_head_node_id]` 活跃链以 `os.pread` 读取记录。"""
        return await asyncio.to_thread(self._active_records_sync, session_id)

    async def active_branch(self, session_id: str) -> list[NodeIndexEntry]:
        """返回会话当前活跃分支的节点索引列表。"""
        index = await self.get_index(session_id)
        return index.active_branch()

    async def has_file_changes_after(self, session_id: str, node_id: str) -> bool:
        """判断活跃分支上 `node_id` 及其后续节点是否存在工作区文件变更。"""
        index = await self.get_index(session_id)
        return index.has_file_changes_after(node_id)

    async def build_context_state(self, session_id: str) -> DagContextState:
        """沿当前活跃链重建上下文消息、`node_id` 锚定 Compaction/Prune 水位与会话参数。"""
        return await asyncio.to_thread(self._build_context_state_sync, session_id)

    async def recover_tail(
        self,
        session_id: str,
        *,
        from_offset: int = 0,
        truncate_partial: bool = False,
    ) -> TailRecoveryResult:
        """从指定字节偏移执行崩溃尾部扫描恢复，仅读取 `[from_offset, EOF]`。"""
        if from_offset < 0:
            raise ValueError("from_offset must be non-negative")
        return await asyncio.to_thread(
            self._recover_tail_sync, session_id, from_offset=from_offset, truncate_partial=truncate_partial
        )

    async def rewind(
        self,
        session_id: str,
        before_node_id: str,
        *,
        revert_files: bool = False,
        pre_rewind_git_ref: str | None = None,
    ) -> RewindResult:
        """对未打开写入者的会话执行非破坏性 Rewind 并持久化。"""
        writer, _ = await self.open(session_id)
        try:
            result = await writer.rewind(
                before_node_id, revert_files=revert_files, pre_rewind_git_ref=pre_rewind_git_ref
            )
            await writer.sync()
            return result
        finally:
            await writer.close()

    async def restore(
        self,
        session_id: str,
        rewind_id: str,
        *,
        restored_git_ref: str | None = None,
    ) -> RestoreResult:
        """对未打开写入者的会话执行非破坏性 Restore 并持久化。"""
        writer, _ = await self.open(session_id)
        try:
            result = await writer.restore(rewind_id, restored_git_ref=restored_git_ref)
            await writer.sync()
            return result
        finally:
            await writer.close()

    async def fork(
        self,
        source_session_id: str,
        *,
        new_session_id: str | None = None,
        up_to_node_id: str | None = None,
        cwd: str | None = None,
        agent: str | None = None,
        model: str | None = None,
    ) -> ForkResult:
        """从源会话任意节点非破坏性分叉出新会话，重新分配全局唯一 `node_id` 并重映射水位锚点。"""
        return await asyncio.to_thread(
            self._fork_sync,
            source_session_id,
            new_session_id=new_session_id,
            up_to_node_id=up_to_node_id,
            cwd=cwd,
            agent=agent,
            model=model,
        )

    def _create_sync(self, header: SessionHeaderV4) -> DagSessionWriter:
        path = self.path(header.id)
        path.parent.mkdir(parents=True, exist_ok=True)
        file = _open_and_lock_new(path)
        index = SessionDagIndex(header.id)
        try:
            file.truncate(0)
            record = HeaderRecordV4(
                node_id=new_node_id(header.created_at),
                parent_node_id=None,
                seq=0,
                created_at=header.created_at,
                data=header,
            )
            offset, length = _append_line(file, record)
            index.apply(record, byte_offset=offset, byte_length=length)
            os.fsync(file.fileno())
        except BaseException:
            file.close()
            path.unlink(missing_ok=True)
            raise
        writer = DagSessionWriter(file, path, index, self._track_writer(header.id, index), self._lock)
        logger.debug("Created DAG v4 session_id={} path={}", header.id, path)
        return writer

    def _open_sync(self, session_id: str) -> tuple[DagSessionWriter, SessionDagIndex]:
        path = self.path(session_id)
        try:
            file = path.open("r+b")
        except FileNotFoundError as exc:
            raise SessionNotFoundError(f"Session {session_id} not found") from exc
        try:
            _lock_and_verify(file, path)
            index, truncated = _scan_file_into_index(file, session_id)
            if truncated > 0:
                logger.warning("Truncated {} partial trailing bytes in v4 session_id={}", truncated, session_id)
                file.truncate(index.valid_bytes)
                os.fsync(file.fileno())
            file.seek(index.valid_bytes)
        except _FileReplacedError as exc:
            file.close()
            raise SessionNotFoundError(f"Session {session_id} not found") from exc
        except BaseException:
            file.close()
            raise
        writer = DagSessionWriter(file, path, index, self._track_writer(session_id, index), self._lock)
        logger.debug("Opened DAG v4 session_id={} seq={}", session_id, index.latest_seq)
        return writer, index

    def _load_index_sync(self, session_id: str) -> SessionDagIndex:
        snapshot: SessionDagIndex | None = None
        with self._lock:
            live = self._open_writers.get(session_id)
            if live is not None:
                return live.clone()
            cached = self._index_cache.get(session_id)
            if cached is not None:
                self._index_cache.move_to_end(session_id)
                snapshot = cached.clone()
        path = self.path(session_id)
        try:
            size = path.stat().st_size
        except FileNotFoundError as exc:
            self._evict_cache(session_id)
            raise SessionNotFoundError(f"Session {session_id} not found") from exc
        if snapshot is not None and size >= snapshot.valid_bytes:
            if size == snapshot.valid_bytes:
                return snapshot
            _tail_scan_path(path, snapshot, from_offset=snapshot.valid_bytes)
            self._store_cache(session_id, snapshot)
            return snapshot
        fresh = SessionDagIndex(session_id)
        _tail_scan_path(path, fresh, from_offset=0)
        self._store_cache(session_id, fresh)
        return fresh

    def _read_nodes_sync(self, session_id: str, node_ids: tuple[str, ...]) -> list[SessionRecordV4]:
        index = self._load_index_sync(session_id)
        entries: list[NodeIndexEntry] = []
        for node_id in node_ids:
            entry = index.nodes_by_id.get(node_id)
            if entry is None:
                raise InvalidParameterError(f"Node {node_id!r} not found in session {session_id}")
            entries.append(entry)
        return _pread_entries(self.path(session_id), entries)

    def _read_tail_sync(
        self,
        session_id: str,
        limit: int,
        *,
        active_only: bool,
        before_seq: int | None,
        kinds: frozenset[str] | None,
    ) -> list[SessionRecordV4]:
        index = self._load_index_sync(session_id)
        candidates = index.active_branch() if active_only else index.entries_by_seq
        selected: list[NodeIndexEntry] = []
        for entry in reversed(candidates):
            if before_seq is not None and entry.seq >= before_seq:
                continue
            if kinds is not None and entry.kind not in kinds:
                continue
            selected.append(entry)
            if len(selected) >= limit:
                break
        selected.reverse()
        return _pread_entries(self.path(session_id), selected)

    def _active_records_sync(self, session_id: str) -> list[SessionRecordV4]:
        index = self._load_index_sync(session_id)
        return _pread_entries(self.path(session_id), index.active_branch())

    def _build_context_state_sync(self, session_id: str) -> DagContextState:
        index = self._load_index_sync(session_id)
        if index.header is None:
            raise SessionInvalidError(f"Session {session_id} has no v4 header")
        records = _pread_entries(self.path(session_id), index.active_branch())
        messages: list[Message] = []
        message_node_ids: list[str] = []
        node_to_index: dict[str, int] = {}
        latest_compaction: CheckpointV4 | None = None
        latest_prune: PruneDataV4 | None = None
        params = SessionParamsV4(model=index.header.model)
        for record in records:
            if isinstance(record, ItemRecordV4):
                node_to_index[record.node_id] = len(messages)
                messages.append(record.data.to_message())
                message_node_ids.append(record.node_id)
            elif isinstance(record, CompactionRecordV4):
                latest_compaction = record.data
            elif isinstance(record, PruneRecordV4):
                latest_prune = record.data
            elif isinstance(record, SessionUpdatedRecordV4):
                params = SessionParamsV4(
                    model=record.data.model,
                    model_settings=record.data.model_settings,
                    title=record.data.title,
                )
        checkpoint = latest_compaction.to_checkpoint(node_to_index) if latest_compaction is not None else None
        pruned_index = latest_prune.resolve_index(node_to_index) if latest_prune is not None else None
        repaired = _repair_dangling_tool_calls(messages)
        if repaired:
            logger.warning(
                "Repaired {} dangling function_call item(s) in v4 session_id={}",
                len(repaired),
                session_id,
            )
            messages.extend(repaired)
            message_node_ids.extend("" for _ in repaired)
        return DagContextState(
            messages=tuple(messages),
            message_node_ids=tuple(message_node_ids),
            checkpoint=checkpoint,
            pruned_before=pruned_index if pruned_index is not None else 0,
            checkpoint_v4=latest_compaction if checkpoint is not None else None,
            pruned_before_node_id=latest_prune.before_node_id if pruned_index is not None and latest_prune else None,
            active_head_node_id=index.active_head_node_id,
            params=params,
        )

    def _recover_tail_sync(self, session_id: str, *, from_offset: int, truncate_partial: bool) -> TailRecoveryResult:
        path = self.path(session_id)
        mode = "r+b" if truncate_partial else "rb"
        try:
            file = path.open(mode)
        except FileNotFoundError as exc:
            raise SessionNotFoundError(f"Session {session_id} not found") from exc
        try:
            if truncate_partial:
                _lock_and_verify(file, path)
            file_size = os.fstat(file.fileno()).st_size
            if from_offset > file_size:
                raise SessionInvalidError(f"from_offset {from_offset} exceeds file size {file_size}")
            if from_offset == 0:
                index, truncated = _scan_file_into_index(file, session_id)
                entries = list(index.entries_by_seq)
                valid_bytes = index.valid_bytes
                active_head = index.active_head_node_id
                latest_seq = index.latest_seq
                self._store_cache(session_id, index)
            else:
                entries, valid_bytes, truncated, active_head, latest_seq = _scan_tail_from_offset(
                    file, session_id, from_offset=from_offset
                )
                self._evict_cache(session_id)
            if truncate_partial and truncated > 0:
                logger.warning("Recovered and truncated {} partial bytes in session_id={}", truncated, session_id)
                file.truncate(valid_bytes)
                os.fsync(file.fileno())
            return TailRecoveryResult(
                session_id=session_id,
                from_offset=from_offset,
                valid_bytes=valid_bytes,
                truncated_bytes=truncated,
                recovered_entries=tuple(entries),
                active_head_node_id=active_head,
                latest_seq=latest_seq,
            )
        except _FileReplacedError as exc:
            raise SessionNotFoundError(f"Session {session_id} not found") from exc
        finally:
            file.close()

    def _fork_sync(
        self,
        source_session_id: str,
        *,
        new_session_id: str | None,
        up_to_node_id: str | None,
        cwd: str | None,
        agent: str | None,
        model: str | None,
    ) -> ForkResult:
        source_index = self._load_index_sync(source_session_id)
        if source_index.header is None:
            raise SessionInvalidError(f"Session {source_session_id} has no v4 header")
        fork_point = _resolve_fork_point(source_index, source_session_id, up_to_node_id)
        chain_entries = source_index.chain_to(fork_point)
        chain_records = _pread_entries(self.path(source_session_id), chain_entries)
        _ensure_paired_tool_calls(chain_records, operation="fork")
        now = datetime.now(UTC)
        target_id = new_session_id if new_session_id is not None else new_v4_session_id(now)
        if not valid_v4_session_id(target_id):
            raise ValueError(f"Invalid v4 session id: {target_id!r}")
        header = SessionHeaderV4(
            id=target_id,
            created_at=now,
            cwd=cwd if cwd is not None else source_index.header.cwd,
            agent=agent if agent is not None else source_index.header.agent,
            model=model if model is not None else source_index.header.model,
            parent_session_id=source_session_id,
            forked_from_node_id=fork_point,
        )
        target_path = self.path(target_id)
        writer = self._create_sync(header)
        id_map: dict[str, str] = {}
        try:
            for record in chain_records:
                remapped = _remap_record_for_fork(record, id_map, writer.next_seq, writer.active_head_node_id)
                if remapped is None:
                    continue
                entry = writer.write_record(remapped)
                id_map[record.node_id] = entry.node_id
            writer.fsync_sync()
            active_head = writer.active_head_node_id
            writer.close_sync()
        except BaseException:
            writer.close_sync()
            target_path.unlink(missing_ok=True)
            self._evict_cache(target_id)
            raise
        logger.info(
            "Forked DAG v4 session source={} target={} fork_point={} copied={}",
            source_session_id,
            target_id,
            fork_point,
            len(id_map),
        )
        return ForkResult(
            session_id=target_id,
            parent_session_id=source_session_id,
            forked_from_node_id=fork_point,
            active_head_node_id=active_head,
            copied_nodes=len(id_map),
            node_id_map=id_map,
        )

    def _track_writer(self, session_id: str, index: SessionDagIndex) -> partial[None]:
        with self._lock:
            self._open_writers[session_id] = index
            self._index_cache.pop(session_id, None)
        return partial(self._release_writer, session_id, index)

    def _release_writer(self, session_id: str, index: SessionDagIndex) -> None:
        with self._lock:
            if self._open_writers.get(session_id) is index:
                del self._open_writers[session_id]
        self._store_cache(session_id, index.clone())

    def _store_cache(self, session_id: str, index: SessionDagIndex) -> None:
        if self._max_cached <= 0:
            return
        with self._lock:
            if session_id in self._open_writers:
                return
            existing = self._index_cache.get(session_id)
            if existing is not None and existing.valid_bytes > index.valid_bytes:
                return
            self._index_cache[session_id] = index.clone()
            self._index_cache.move_to_end(session_id)
            while len(self._index_cache) > self._max_cached:
                self._index_cache.popitem(last=False)

    def _evict_cache(self, session_id: str) -> None:
        with self._lock:
            self._index_cache.pop(session_id, None)


class DagSessionWriter:
    """v4 会话的独占追加端，同时实现 `MessageLog` 供 `ContextManager` 直接挂载。"""

    def __init__(
        self,
        file: BinaryIO,
        path: Path,
        index: SessionDagIndex,
        release: partial[None],
        state_lock: threading.Lock | None = None,
    ) -> None:
        self._file = file
        self._path = path
        self._index = index
        self._release = release
        self._state_lock = state_lock if state_lock is not None else threading.Lock()
        self._write_lock = threading.RLock()
        self._closed = False
        self._io_lock = asyncio.Lock()

    @property
    def session_id(self) -> str:
        """当前打开的会话 ID。"""
        return self._index.session_id

    @property
    def active_head_node_id(self) -> str | None:
        """当前活跃分支的头节点 ID。"""
        return self._index.active_head_node_id

    @property
    def next_seq(self) -> int:
        """下一条记录将分配的序号。"""
        return self._index.next_seq

    @property
    def index(self) -> SessionDagIndex:
        """当前会话的实时内存 DAG 索引。"""
        return self._index

    def append(self, message: Message) -> None:
        """实现 `MessageLog.append`：写入一条消息节点并推进活跃头指针。"""
        self.append_item(message, input_id=message.input_id, run_id=message.meta.run_id or None)

    def append_compaction(self, checkpoint: Checkpoint) -> None:
        """实现 `MessageLog.append_compaction`：将切点转为 `first_kept_node_id` 锚定写入。"""
        node_id = checkpoint.first_kept_node_id
        if node_id is None:
            item_ids = self._index.active_item_node_ids()
            if not 0 <= checkpoint.first_kept < len(item_ids):
                raise InvalidParameterError(
                    f"Cannot anchor compaction first_kept={checkpoint.first_kept} for {len(item_ids)} active items"
                )
            node_id = item_ids[checkpoint.first_kept]
        self.append_compaction_v4(
            CheckpointV4(
                summary=checkpoint.summary,
                first_kept_node_id=node_id,
                read_files=checkpoint.read_files,
                modified_files=checkpoint.modified_files,
                tokens_before=checkpoint.tokens_before,
                usage=checkpoint.usage,
                git_head_sha=checkpoint.git_head_sha,
                ledger_snapshot=checkpoint.ledger_snapshot,
            )
        )

    def append_prune(self, before: int) -> None:
        """实现 `MessageLog.append_prune`：将裁剪水位转为 `before_node_id` 锚定写入。"""
        item_ids = self._index.active_item_node_ids()
        if 0 <= before < len(item_ids):
            self.append_prune_v4(PruneDataV4(before_node_id=item_ids[before], inclusive=False))
            return
        if before == len(item_ids) and item_ids:
            self.append_prune_v4(PruneDataV4(before_node_id=item_ids[-1], inclusive=True))
            return
        raise InvalidParameterError(f"Cannot anchor prune mark {before} for {len(item_ids)} active items")

    def append_item(
        self,
        message: Message,
        *,
        reply_to_node_id: str | None = None,
        git_checkpoint_ref: str | None = None,
        has_file_changes: bool = False,
        source_citations: Sequence[SourceCitation] | None = None,
        source_kind: str | None = None,
        source_connector_id: str | None = None,
        input_id: str | None = None,
        run_id: str | None = None,
        parent_node_id: str | None = None,
    ) -> NodeIndexEntry:
        """追加一条带 DAG 拓扑与扩展元数据的 `item` 记录。"""
        parent = self._index.active_head_node_id if parent_node_id is None else parent_node_id
        record = ItemRecordV4(
            node_id=new_node_id(),
            parent_node_id=parent,
            seq=self._index.next_seq,
            run_id=run_id if run_id is not None else (message.meta.run_id or None),
            reply_to_node_id=reply_to_node_id,
            git_checkpoint_ref=git_checkpoint_ref,
            has_file_changes=has_file_changes,
            input_id=input_id if input_id is not None else message.input_id,
            source_kind=source_kind,
            source_connector_id=source_connector_id,
            data=ItemDataV4.from_message(message, source_citations=source_citations),
        )
        return self.write_record(record)

    def append_compaction_v4(self, checkpoint: CheckpointV4, *, run_id: str | None = None) -> NodeIndexEntry:
        """写入以 `first_kept_node_id` 锚定的 `compaction` 记录。"""
        record = CompactionRecordV4(
            node_id=new_node_id(),
            parent_node_id=self._index.active_head_node_id,
            seq=self._index.next_seq,
            run_id=run_id,
            data=checkpoint,
        )
        return self.write_record(record)

    def append_prune_v4(self, prune: PruneDataV4, *, run_id: str | None = None) -> NodeIndexEntry:
        """写入以 `before_node_id` 锚定的 `prune` 记录。"""
        record = PruneRecordV4(
            node_id=new_node_id(),
            parent_node_id=self._index.active_head_node_id,
            seq=self._index.next_seq,
            run_id=run_id,
            data=prune,
        )
        return self.write_record(record)

    def append_run_started(self, data: RunStartedData) -> NodeIndexEntry:
        """追加 `run.started` 记录。"""
        record = RunStartedRecordV4(
            node_id=new_node_id(data.at),
            parent_node_id=self._index.active_head_node_id,
            seq=self._index.next_seq,
            created_at=data.at,
            run_id=data.run_id,
            data=data,
        )
        return self.write_record(record)

    def append_run_ended(self, data: RunEndedData, *, has_file_changes: bool = False) -> NodeIndexEntry:
        """追加 `run.ended` 记录。"""
        record = RunEndedRecordV4(
            node_id=new_node_id(data.at),
            parent_node_id=self._index.active_head_node_id,
            seq=self._index.next_seq,
            created_at=data.at,
            run_id=data.run_id,
            has_file_changes=has_file_changes,
            data=data,
        )
        return self.write_record(record)

    def append_session_updated(self, data: SessionUpdatedDataV4) -> NodeIndexEntry:
        """追加 `session.updated` 参数快照记录。"""
        record = SessionUpdatedRecordV4(
            node_id=new_node_id(),
            parent_node_id=self._index.active_head_node_id,
            seq=self._index.next_seq,
            data=data,
        )
        return self.write_record(record)

    def append_notice(self, data: SystemNoticeData, *, run_id: str | None = None) -> NodeIndexEntry:
        """追加 `system.notice` 记录。"""
        record = SystemNoticeRecordV4(
            node_id=new_node_id(),
            parent_node_id=self._index.active_head_node_id,
            seq=self._index.next_seq,
            run_id=run_id,
            data=data,
        )
        return self.write_record(record)

    async def rewind(
        self,
        before_node_id: str,
        *,
        revert_files: bool = False,
        pre_rewind_git_ref: str | None = None,
    ) -> RewindResult:
        """执行非破坏性 Rewind：追加 `rewind.applied` 标记并将活跃头切换至 `target.parent_node_id`。"""
        async with self._io_lock:
            self._ensure_open()
            branch = self._index.active_branch()
            target_pos = next((i for i, entry in enumerate(branch) if entry.node_id == before_node_id), None)
            if target_pos is None or self._index.active_head_node_id is None:
                raise InvalidParameterError(f"Node {before_node_id!r} is not on the active branch")
            target_entry = branch[target_pos]
            kept_records = await asyncio.to_thread(_pread_entries, self._path, branch[:target_pos])
            _ensure_paired_tool_calls(kept_records, operation="rewind")
            [target_record] = await asyncio.to_thread(_pread_entries, self._path, (target_entry,))
            prefill_text, prefill_attachments = extract_prefill(target_record)
            discarded_slice = branch[target_pos:]
            discarded_node_ids = tuple(entry.node_id for entry in discarded_slice)
            item_count = sum(1 for entry in discarded_slice if entry.kind == "item")
            discarded_count = item_count if target_entry.kind == "item" else len(discarded_slice)
            rewind_id = new_rewind_id()
            prev_head = self._index.active_head_node_id
            data = RewindAppliedData(
                rewind_id=rewind_id,
                before_node_id=before_node_id,
                prev_head_node_id=prev_head,
                new_head_node_id=target_entry.parent_node_id,
                discarded_count=discarded_count,
                prefill_text=prefill_text,
                prefill_attachments=prefill_attachments,
                revert_files=revert_files,
                git_checkpoint_ref=target_entry.git_checkpoint_ref,
                pre_rewind_git_ref=pre_rewind_git_ref,
            )
            record = RewindAppliedRecordV4(
                node_id=new_node_id(),
                parent_node_id=prev_head,
                seq=self._index.next_seq,
                data=data,
            )
            await asyncio.to_thread(self.write_record, record)
            logger.info(
                "Applied non-destructive rewind session_id={} rewind_id={} before={} new_head={} discarded={}",
                self.session_id,
                rewind_id,
                before_node_id,
                target_entry.parent_node_id,
                discarded_count,
            )
            return RewindResult(
                rewind_id=rewind_id,
                before_node_id=before_node_id,
                prev_head_node_id=prev_head,
                new_head_node_id=target_entry.parent_node_id,
                discarded_count=discarded_count,
                discarded_node_ids=discarded_node_ids,
                prefill_text=prefill_text,
                prefill_attachments=prefill_attachments,
                disk_changes_kept=not revert_files,
                git_checkpoint_ref=target_entry.git_checkpoint_ref,
                pre_rewind_git_ref=pre_rewind_git_ref,
            )

    async def restore(self, rewind_id: str, *, restored_git_ref: str | None = None) -> RestoreResult:
        """执行服务端原子 Restore：追加 `rewind.restored` 标记并恢复原活跃分支头指针。"""
        async with self._io_lock:
            self._ensure_open()
            applied = self._index.rewinds.get(rewind_id)
            if applied is None:
                raise InvalidParameterError(f"Rewind {rewind_id!r} not found in session {self.session_id}")
            if rewind_id in self._index.restored_rewind_ids:
                raise InvalidParameterError(f"Rewind {rewind_id!r} has already been restored")
            previous_head = self._index.active_head_node_id
            data = RewindRestoredData(
                rewind_id=rewind_id,
                restored_head_node_id=applied.prev_head_node_id,
                previous_head_node_id=previous_head,
                restored_git_ref=restored_git_ref,
            )
            record = RewindRestoredRecordV4(
                node_id=new_node_id(),
                parent_node_id=previous_head,
                seq=self._index.next_seq,
                data=data,
            )
            await asyncio.to_thread(self.write_record, record)
            logger.info(
                "Restored rewind session_id={} rewind_id={} head={}",
                self.session_id,
                rewind_id,
                applied.prev_head_node_id,
            )
            return RestoreResult(
                rewind_id=rewind_id,
                restored_head_node_id=applied.prev_head_node_id,
                previous_head_node_id=previous_head,
                restored_git_ref=restored_git_ref,
            )

    def write_record(self, record: SessionRecordV4) -> NodeIndexEntry:
        """底层追加单条 v4 记录并在状态锁内原子更新字节偏移索引。"""
        with self._write_lock:
            self._ensure_open()
            offset, length = _append_line(self._file, record)
            with self._state_lock:
                return self._index.apply(record, byte_offset=offset, byte_length=length)

    def fsync_sync(self) -> None:
        """在工作线程中将缓冲刷盘。"""
        with self._write_lock:
            if not self._closed:
                os.fsync(self._file.fileno())

    def close_sync(self) -> None:
        """在工作线程中 fsync 并关闭文件句柄，幂等。"""
        with self._write_lock:
            if self._closed:
                return
            self._closed = True
            try:
                _fsync_and_close(self._file)
            finally:
                self._release()

    async def sync(self) -> None:
        """异步在工作线程中 fsync 已写入记录。"""
        async with self._io_lock:
            await asyncio.to_thread(self.fsync_sync)

    async def close(self) -> None:
        """幂等刷盘、关闭文件句柄并释放独占锁。"""
        async with self._io_lock:
            await asyncio.to_thread(self.close_sync)

    def _ensure_open(self) -> None:
        if self._closed:
            raise ValueError("The v4 session writer is closed")


def _append_line(file: BinaryIO, record: SessionRecordV4) -> tuple[int, int]:
    line = RECORD_V4.dump_json(record, exclude_none=True) + b"\n"
    offset = file.tell()
    file.write(line)
    file.flush()
    return offset, len(line)


_INTERRUPTED_TOOL_OUTPUT = "[Session interrupted before tool finished]"


def _repair_dangling_tool_calls(messages: Sequence[Message]) -> list[Message]:
    """为崩溃残留的未配对 `function_call` 合成失败结果，避免恢复后上游 400 死锁。"""
    pending: dict[str, Message] = {}
    for message in messages:
        if isinstance(message.item, FunctionCallItem):
            pending[message.item.call_id] = message
        elif message.tool_call_id is not None:
            pending.pop(message.tool_call_id, None)
    return [
        Message.tool(call_id, _INTERRUPTED_TOOL_OUTPUT, outcome="failed", run_id=call_msg.meta.run_id)
        for call_id, call_msg in pending.items()
    ]


def _ensure_paired_tool_calls(records: Sequence[SessionRecordV4], *, operation: str) -> None:
    """禁止 rewind/fork 切在 `function_call` 与 `function_call_output` 之间。"""
    pending: set[str] = set()
    for record in records:
        if not isinstance(record, ItemRecordV4):
            continue
        item = record.data.item
        if isinstance(item, FunctionCallItem):
            pending.add(item.call_id)
        elif isinstance(item, FunctionCallOutputItem):
            pending.discard(item.call_id)
    if pending:
        raise InvalidParameterError(
            f"Cannot {operation} between a function_call and its function_call_output "
            f"(unpaired call_id(s): {', '.join(sorted(pending))})"
        )


def _index_entry(record: SessionRecordV4, *, byte_offset: int, byte_length: int) -> NodeIndexEntry:
    role: str | None = None
    has_images = False
    tokens = 0
    if isinstance(record, ItemRecordV4):
        message = record.data.to_message()
        role = message.role
        has_images = _message_has_images(message)
        tokens = estimate_tokens([message])
    return NodeIndexEntry(
        node_id=record.node_id,
        parent_node_id=record.parent_node_id,
        seq=record.seq,
        kind=record.kind,
        role=role,
        reply_to_node_id=record.reply_to_node_id,
        run_id=record.run_id,
        input_id=record.input_id,
        source_kind=record.source_kind,
        source_connector_id=record.source_connector_id,
        git_checkpoint_ref=record.git_checkpoint_ref,
        has_file_changes=record.has_file_changes,
        has_images=has_images,
        token_estimate=tokens,
        byte_offset=byte_offset,
        byte_length=byte_length,
        created_at=record.created_at,
    )


def _message_has_images(message: Message) -> bool:
    content = message.content
    if not isinstance(content, list):
        return False
    for part in content:
        if is_image_part(part):
            return True
        if isinstance(part, DesignAnnotationBatchPart) and part.images:
            return True
        if isinstance(part, (BrowserPageRefPart, ComputerSnapshotRefPart)) and part.image_url:
            return True
    return False


def _pread_entries(path: Path, entries: Sequence[NodeIndexEntry]) -> list[SessionRecordV4]:
    if not entries:
        return []
    if sys.platform != "win32":
        fd = os.open(path, os.O_RDONLY)
        try:
            records: list[SessionRecordV4] = []
            for entry in entries:
                raw = os.pread(fd, entry.byte_length, entry.byte_offset)
                if len(raw) != entry.byte_length:
                    raise SessionInvalidError(f"Short pread at offset {entry.byte_offset} for node {entry.node_id}")
                records.append(_parse_record_line(raw, entry.seq))
            return records
        finally:
            os.close(fd)

    # Windows 无 os.pread；以独立只读二进制句柄定位读取，与高偏移哨兵锁互不阻塞。
    with path.open("rb") as file:
        win_records: list[SessionRecordV4] = []
        for entry in entries:
            file.seek(entry.byte_offset)
            raw = file.read(entry.byte_length)
            if len(raw) != entry.byte_length:
                raise SessionInvalidError(f"Short pread at offset {entry.byte_offset} for node {entry.node_id}")
            win_records.append(_parse_record_line(raw, entry.seq))
        return win_records


def _tail_scan_path(path: Path, index: SessionDagIndex, *, from_offset: int) -> int:
    with path.open("rb") as file:
        file.seek(from_offset)
        raw = file.read()
    return _consume_raw_bytes(raw, index, start_offset=from_offset)[1]


def _scan_file_into_index(file: BinaryIO, session_id: str) -> tuple[SessionDagIndex, int]:
    file.seek(0)
    raw = file.read()
    index = SessionDagIndex(session_id)
    _, truncated = _consume_raw_bytes(raw, index, start_offset=0)
    if index.header is None:
        raise SessionInvalidError(f"Session {session_id} has no complete v4 header")
    return index, truncated


def _scan_tail_from_offset(
    file: BinaryIO, session_id: str, *, from_offset: int
) -> tuple[list[NodeIndexEntry], int, int, str | None, int]:
    """仅读取 `[from_offset, EOF]` 的增量崩溃恢复扫描，不触碰前缀历史字节。"""
    file.seek(from_offset)
    raw = file.read()
    if not raw:
        return [], from_offset, 0, None, -1
    lines = raw.splitlines(keepends=True)
    truncated = len(lines.pop()) if lines and _is_partial_line(lines[-1]) else 0
    entries: list[NodeIndexEntry] = []
    offset = from_offset
    expected_seq: int | None = None
    active_head: str | None = None
    latest_seq = -1
    seen_ids: set[str] = set()
    for line in lines:
        record = _parse_record_line(line, expected_seq if expected_seq is not None else -1)
        if expected_seq is not None and record.seq != expected_seq:
            raise SessionInvalidError(
                f"Session {session_id} expected seq {expected_seq}, got {record.seq} during tail recovery"
            )
        if record.node_id in seen_ids:
            raise SessionInvalidError(f"Duplicate node_id {record.node_id!r} in session {session_id}")
        seen_ids.add(record.node_id)
        entry = _index_entry(record, byte_offset=offset, byte_length=len(line))
        entries.append(entry)
        expected_seq = record.seq + 1
        latest_seq = record.seq
        active_head = _head_after_record(record, active_head)
        offset += len(line)
    return entries, offset, truncated, active_head, latest_seq


def _head_after_record(record: SessionRecordV4, current_head: str | None) -> str | None:
    if isinstance(record, HeaderRecordV4):
        return current_head
    if isinstance(record, RewindAppliedRecordV4):
        return record.data.new_head_node_id
    if isinstance(record, RewindRestoredRecordV4):
        return record.data.restored_head_node_id
    return record.node_id


def _consume_raw_bytes(raw: bytes, index: SessionDagIndex, *, start_offset: int) -> tuple[list[NodeIndexEntry], int]:
    if not raw:
        return [], 0
    lines = raw.splitlines(keepends=True)
    truncated = 0
    if lines and _is_partial_line(lines[-1]):
        truncated = len(lines.pop())
    entries: list[NodeIndexEntry] = []
    offset = start_offset
    for line in lines:
        record = _parse_record_line(line, index.next_seq)
        entry = index.apply(record, byte_offset=offset, byte_length=len(line))
        entries.append(entry)
        offset += len(line)
    return entries, truncated


def _is_partial_line(line: bytes) -> bool:
    if not line.endswith(b"\n"):
        return True
    try:
        from_json(line)
    except ValueError:
        return True
    return False


def _parse_record_line(line: bytes, expected_seq: int) -> SessionRecordV4:
    try:
        record = RECORD_V4.validate_json(line)
    except ValueError as exc:
        raise SessionInvalidError(f"Invalid v4 session record at seq {expected_seq}") from exc
    if record.v != FORMAT_VERSION_V4:
        raise SessionInvalidError(f"Unsupported session record version: {record.v}")
    return record


def _resolve_fork_point(source_index: SessionDagIndex, source_session_id: str, up_to_node_id: str | None) -> str | None:
    fork_point = up_to_node_id if up_to_node_id is not None else source_index.active_head_node_id
    if fork_point is None:
        return None
    target_entry = source_index.nodes_by_id.get(fork_point)
    if target_entry is None:
        raise InvalidParameterError(f"Node {fork_point!r} does not exist in session {source_session_id}")
    if target_entry.kind in CONTROL_RECORD_KINDS:
        raise InvalidParameterError(f"Cannot fork from control record {fork_point!r} (kind={target_entry.kind!r})")
    return fork_point


def _remap_record_for_fork(
    record: SessionRecordV4,
    id_map: Mapping[str, str],
    seq: int,
    parent_node_id: str | None,
) -> SessionRecordV4 | None:
    reply_to = id_map.get(record.reply_to_node_id) if record.reply_to_node_id is not None else None
    common = {
        "node_id": new_node_id(record.created_at),
        "parent_node_id": parent_node_id,
        "seq": seq,
        "reply_to_node_id": reply_to,
    }
    if isinstance(record, CompactionRecordV4):
        mapped_kept = id_map.get(record.data.first_kept_node_id)
        if mapped_kept is None:
            return None
        return record.model_copy(
            update={**common, "data": record.data.model_copy(update={"first_kept_node_id": mapped_kept})}
        )
    if isinstance(record, PruneRecordV4):
        mapped_before = id_map.get(record.data.before_node_id)
        if mapped_before is None:
            return None
        return record.model_copy(
            update={**common, "data": record.data.model_copy(update={"before_node_id": mapped_before})}
        )
    return record.model_copy(update=common)


def _lock_and_verify(file: BinaryIO, path: Path) -> None:
    if not try_lock_fd(file.fileno()):
        raise SessionLockedError()
    if not is_same_file_identity(file, path):
        unlock_fd(file.fileno())
        raise _FileReplacedError()


def _open_and_lock_new(path: Path) -> BinaryIO:
    for _ in range(_LOCK_ATTEMPTS):
        file = path.open("a+b")
        try:
            _lock_and_verify(file, path)
        except _FileReplacedError:
            file.close()
            continue
        except SessionLockedError as exc:
            has_content = _has_any_record(file)
            file.close()
            if has_content:
                raise FileExistsError(path) from exc
            raise
        except BaseException:
            file.close()
            raise
        if _has_any_record(file):
            file.close()
            raise FileExistsError(path)
        return file
    raise SessionLockedError()


def _has_any_record(file: BinaryIO) -> bool:
    file.seek(0)
    first = file.readline()
    return bool(first) and (not _is_partial_line(first) or bool(file.read(1)))


def _fsync_and_close(file: BinaryIO) -> None:
    try:
        os.fsync(file.fileno())
    finally:
        unlock_fd(file.fileno())
        file.close()


__all__ = [
    "DEFAULT_MAX_CACHED_INDEXES",
    "DagContextState",
    "DagJsonlSessionStore",
    "DagSessionWriter",
    "ForkResult",
    "NodeIndexEntry",
    "RestoreResult",
    "RewindResult",
    "SessionDagIndex",
    "TailRecoveryResult",
]
