# pyright: strict
"""DAG JSONL v4 写日志与 SQLite `session_nodes` 索引协同引擎（短锁原子落盘 + O(k) pread）。"""

from __future__ import annotations

import asyncio
import os
import sys
from collections.abc import Callable, Sequence
from datetime import UTC, datetime
from pathlib import Path
from weakref import WeakValueDictionary

from sqlalchemy import Integer, column, select
from sqlalchemy.exc import IntegrityError

from ello.core.database import Database
from ello.core.logging import log
from ello.models import BotRow, RunRow, SessionNodeRow, SessionRewindRow, SessionRow, WorktreeRow
from ello.services.sessions.node_repository import SessionNodeRepository
from ello.services.workbench.artifact_collector import CollectedToolEvent, collect_run_artifacts_sync
from ello.services.workbench.visual_scratch import snapshot_dir_mtimes_sync
from ello_agent.context import Checkpoint
from ello_agent.errors import InvalidParameterError, SessionInvalidError, SessionNotFoundError
from ello_agent.messages import (
    AssistantMessageItem,
    FunctionCallItem,
    FunctionCallOutputItem,
    Message,
    OutputTextPart,
    SourceCitation,
)
from ello_agent.session import (
    CheckpointV4,
    DagJsonlSessionStore,
    DagSessionWriter,
    ForkResult,
    NodeIndexEntry,
    PruneDataV4,
    RestoreResult,
    RewindResult,
    RunEndedData,
    RunStartedData,
    SessionDagIndex,
    SessionHeaderV4,
    SessionRecordV4,
    SystemNoticeData,
)
from ello_agent.session.records_v4 import RECORD_V4


def _pread_rows_sync(path: Path, rows: Sequence[SessionNodeRow]) -> list[SessionRecordV4]:
    """按 `session_nodes` 偏移以 `O(k)` 随机读取 JSONL v4 记录（POSIX 走 `os.pread`，Windows 走独立只读句柄）。"""
    if not rows:
        return []
    for row in rows:
        if row.byte_offset < 0 or row.byte_length < 0:
            raise SessionInvalidError(
                f"Invalid negative pread bounds (offset={row.byte_offset}, length={row.byte_length}) "
                f"for node {row.node_id}"
            )
    if sys.platform != "win32":
        fd = os.open(path, os.O_RDONLY)
        try:
            records: list[SessionRecordV4] = []
            for row in rows:
                raw = os.pread(fd, row.byte_length, row.byte_offset)
                if len(raw) != row.byte_length:
                    raise SessionInvalidError(
                        f"Short pread at offset {row.byte_offset} (expected {row.byte_length}, got {len(raw)}) "
                        f"for node {row.node_id}"
                    )
                records.append(RECORD_V4.validate_json(raw))
            return records
        finally:
            os.close(fd)

    # Windows 无 os.pread；每次调用打开独立只读二进制句柄按精确偏移 seek + read 后立即关闭，
    # 保证零共享文件指针竞态且与高偏移哨兵文件锁互不阻塞。
    with path.open("rb") as file:
        win_records: list[SessionRecordV4] = []
        for row in rows:
            file.seek(row.byte_offset)
            raw = file.read(row.byte_length)
            if len(raw) != row.byte_length:
                raise SessionInvalidError(
                    f"Short pread at offset {row.byte_offset} (expected {row.byte_length}, got {len(raw)}) "
                    f"for node {row.node_id}"
                )
            win_records.append(RECORD_V4.validate_json(raw))
        return win_records


class SessionJournal:
    """协调 `<sid>.v4.jsonl` 严格追加落盘、SQLite `session_nodes` 索引同步与 `O(k) pread`。

    先 `write + flush + fsync` 拿到精确 `(byte_offset, byte_length)`，再进入短 `BEGIN IMMEDIATE`
    事务写入 `session_nodes`，确保零慢盘 I/O 持数据库锁且不在长 Run 期间常驻 `flock`。
    """

    def __init__(self, db: Database, store: DagJsonlSessionStore) -> None:
        self._db = db
        self._store = store
        self._node_repo = SessionNodeRepository(db)
        self._locks: WeakValueDictionary[str, asyncio.Lock] = WeakValueDictionary()

    @property
    def store(self) -> DagJsonlSessionStore:
        """底层 DAG JSONL v4 文件存储实例。"""
        return self._store

    def _lock_for(self, session_id: str) -> asyncio.Lock:
        lock = self._locks.get(session_id)
        if lock is None:
            lock = asyncio.Lock()
            self._locks[session_id] = lock
        return lock

    async def init_session(
        self,
        session_id: str,
        *,
        cwd: str,
        agent: str,
        model: str,
        parent_session_id: str | None = None,
        forked_from_node_id: str | None = None,
    ) -> NodeIndexEntry:
        """创建会话初始 `.v4.jsonl` 头记录并在 SQLite 登记 seq=0 偏移索引。"""
        header = SessionHeaderV4(
            id=session_id,
            created_at=datetime.now(UTC),
            cwd=cwd,
            agent=agent,
            model=model,
            parent_session_id=parent_session_id,
            forked_from_node_id=forked_from_node_id,
        )
        async with self._lock_for(session_id):
            writer = await self._store.create(header)
            try:
                entry = writer.index.entries_by_seq[0]
            finally:
                await writer.close()
        try:
            await self._record_entry(session_id, entry, is_on_active_branch=False, advance_head=False)
        except BaseException:
            await asyncio.to_thread(self._store.path(session_id).unlink, True)
            raise
        return entry

    async def _load_bootstrap_header(self, session_id: str) -> SessionHeaderV4 | None:
        """若 SQLite 存在有效 `SessionRow`，构造用于补建缺失 `.v4.jsonl` 的头记录。"""
        async with self._db.read_session() as session:
            session_row = await session.get(SessionRow, session_id)
            if session_row is None:
                return None
            bot_row = await session.get(BotRow, session_row.bot_id)
            worktree_row = (
                await session.get(WorktreeRow, session_row.worktree_id) if session_row.worktree_id is not None else None
            )
        cwd = (
            worktree_row.path
            if worktree_row is not None
            else str(self._db.home / "bots" / session_row.bot_id / "workspace")
        )
        agent = bot_row.name if bot_row is not None else session_row.bot_id
        model = session_row.model_override or (bot_row.default_model if bot_row is not None else None) or "default"
        return SessionHeaderV4(
            id=session_id,
            created_at=datetime.now(UTC),
            cwd=cwd,
            agent=agent,
            model=model,
            parent_session_id=session_row.parent_session_id or session_row.forked_from_session_id,
            forked_from_node_id=session_row.forked_at_node_id,
        )

    async def _record_header_if_absent(self, session_id: str, entry: NodeIndexEntry) -> None:
        """幂等补录 `seq=0` 头节点偏移索引（若 SQLite 已存在则跳过）。"""
        async with self._db.read_session() as session:
            existing = (
                await session.execute(
                    select(SessionNodeRow.node_id).where(
                        SessionNodeRow.session_id == session_id,
                        SessionNodeRow.seq == 0,
                    )
                )
            ).scalar_one_or_none()
        if existing is not None:
            return
        try:
            await self._record_entry(session_id, entry, is_on_active_branch=False, advance_head=False)
        except IntegrityError:
            return

    async def _bootstrap_missing_file_locked(self, session_id: str) -> bool:
        """在已持会话锁前提下，对 SQLite 已存在但磁盘缺失的 `.v4.jsonl` 执行幂等补建。"""
        header = await self._load_bootstrap_header(session_id)
        if header is None:
            return False
        try:
            writer = await self._store.create(header)
        except FileExistsError:
            return True
        try:
            entry = writer.index.entries_by_seq[0]
        finally:
            await writer.close()
        await self._record_header_if_absent(session_id, entry)
        log.warning(
            "为既有会话补建缺失的 v4 日志文件",
            event_name="session_journal_bootstrapped",
            session_id=session_id,
        )
        return True

    async def _open_writer_locked(self, session_id: str) -> tuple[DagSessionWriter, SessionDagIndex]:
        """打开 `.v4.jsonl` 写入句柄；若 SQLite 存在该会话但磁盘文件缺失，则幂等补建后再打开。"""
        try:
            return await self._store.open(session_id)
        except SessionNotFoundError:
            if not await self._bootstrap_missing_file_locked(session_id):
                raise
            return await self._store.open(session_id)

    async def append_message(
        self,
        session_id: str,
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
    ) -> NodeIndexEntry:
        """追加消息节点至 DAG v4 并同步写入 `session_nodes` 索引。"""
        async with self._lock_for(session_id):
            writer, _ = await self._open_writer_locked(session_id)
            try:
                entry = await asyncio.to_thread(
                    writer.append_item,
                    message,
                    reply_to_node_id=reply_to_node_id,
                    git_checkpoint_ref=git_checkpoint_ref,
                    has_file_changes=has_file_changes,
                    source_citations=source_citations,
                    source_kind=source_kind,
                    source_connector_id=source_connector_id,
                    input_id=input_id,
                    run_id=run_id,
                )
                await writer.sync()
            finally:
                await writer.close()
        await self._record_entry(session_id, entry, is_on_active_branch=True, advance_head=True)
        return entry

    async def append_notice(
        self,
        session_id: str,
        data: SystemNoticeData,
        *,
        run_id: str | None = None,
    ) -> NodeIndexEntry:
        """在会话尾部追加轻量 `system.notice`（如 handover / side_chat.merged / harness.epoch）。"""
        async with self._lock_for(session_id):
            writer, _ = await self._open_writer_locked(session_id)
            try:
                entry = await asyncio.to_thread(writer.append_notice, data, run_id=run_id)
                await writer.sync()
            finally:
                await writer.close()
        await self._record_entry(session_id, entry, is_on_active_branch=True, advance_head=True)
        return entry

    async def append_compaction(
        self,
        session_id: str,
        checkpoint: CheckpointV4,
        *,
        run_id: str | None = None,
    ) -> NodeIndexEntry:
        """在会话尾部追加以 `first_kept_node_id` 锚定的 `compaction` 检查点并同步索引。"""
        async with self._lock_for(session_id):
            writer, _ = await self._open_writer_locked(session_id)
            try:
                entry = await asyncio.to_thread(writer.append_compaction_v4, checkpoint, run_id=run_id)
                await writer.sync()
            finally:
                await writer.close()
        await self._record_entry(session_id, entry, is_on_active_branch=True, advance_head=True)
        return entry

    async def append_prune(
        self,
        session_id: str,
        before: int,
        *,
        run_id: str | None = None,
    ) -> NodeIndexEntry:
        """在会话尾部追加裁剪水位前移记录并同步索引（按活跃链节点锚定）。"""
        async with self._lock_for(session_id):
            writer, _ = await self._open_writer_locked(session_id)
            try:
                item_ids = writer.index.active_item_node_ids()
                if 0 <= before < len(item_ids):
                    prune_data = PruneDataV4(before_node_id=item_ids[before], inclusive=False)
                elif before == len(item_ids) and item_ids:
                    prune_data = PruneDataV4(before_node_id=item_ids[-1], inclusive=True)
                else:
                    raise InvalidParameterError(f"Cannot anchor prune mark {before} for {len(item_ids)} active items")
                entry = await asyncio.to_thread(writer.append_prune_v4, prune_data, run_id=run_id)
                await writer.sync()
            finally:
                await writer.close()
        await self._record_entry(session_id, entry, is_on_active_branch=True, advance_head=True)
        return entry

    async def append_compaction_checkpoint(
        self,
        session_id: str,
        checkpoint: Checkpoint,
        *,
        run_id: str | None = None,
    ) -> NodeIndexEntry:
        """将内核 `Checkpoint` 转为 `CheckpointV4` 并经单写者锁落盘与同步索引。"""
        async with self._lock_for(session_id):
            writer, _ = await self._open_writer_locked(session_id)
            try:
                node_id = checkpoint.first_kept_node_id
                if node_id is None:
                    item_ids = writer.index.active_item_node_ids()
                    if not 0 <= checkpoint.first_kept < len(item_ids):
                        raise InvalidParameterError(
                            f"Cannot anchor compaction first_kept={checkpoint.first_kept} "
                            f"for {len(item_ids)} active items"
                        )
                    node_id = item_ids[checkpoint.first_kept]
                cp_v4 = CheckpointV4(
                    summary=checkpoint.summary,
                    first_kept_node_id=node_id,
                    read_files=checkpoint.read_files,
                    modified_files=checkpoint.modified_files,
                    tokens_before=checkpoint.tokens_before,
                    usage=checkpoint.usage,
                )
                entry = await asyncio.to_thread(writer.append_compaction_v4, cp_v4, run_id=run_id)
                await writer.sync()
            finally:
                await writer.close()
        await self._record_entry(session_id, entry, is_on_active_branch=True, advance_head=True)
        return entry

    async def append_run_started(self, session_id: str, data: RunStartedData) -> NodeIndexEntry:
        """追加 `run.started` 记录并同步索引。"""
        async with self._lock_for(session_id):
            writer, _ = await self._open_writer_locked(session_id)
            try:
                entry = await asyncio.to_thread(writer.append_run_started, data)
                await writer.sync()
            finally:
                await writer.close()
        await self._record_entry(session_id, entry, is_on_active_branch=True, advance_head=True)
        return entry

    async def append_run_ended(
        self,
        session_id: str,
        data: RunEndedData,
        *,
        has_file_changes: bool = False,
    ) -> NodeIndexEntry:
        """追加 `run.ended` 记录并同步索引。"""
        async with self._lock_for(session_id):
            writer, _ = await self._open_writer_locked(session_id)
            try:
                entry = await asyncio.to_thread(writer.append_run_ended, data, has_file_changes=has_file_changes)
                await writer.sync()
            finally:
                await writer.close()
        await self._record_entry(session_id, entry, is_on_active_branch=True, advance_head=True)
        return entry

    async def rewind_file(
        self,
        session_id: str,
        before_node_id: str,
        *,
        revert_files: bool,
        pre_rewind_git_ref: str | None,
    ) -> tuple[RewindResult, NodeIndexEntry]:
        """向 `.v4.jsonl` 追加非破坏性 `rewind.applied` 控制记录，返回结果与控制节点偏移。"""
        async with self._lock_for(session_id):
            writer, _ = await self._open_writer_locked(session_id)
            try:
                result = await writer.rewind(
                    before_node_id,
                    revert_files=revert_files,
                    pre_rewind_git_ref=pre_rewind_git_ref,
                )
                control_entry = writer.index.entries_by_seq[-1]
                await writer.sync()
            finally:
                await writer.close()
        return result, control_entry

    async def restore_file(
        self,
        session_id: str,
        rewind_id: str,
        *,
        restored_git_ref: str | None,
    ) -> tuple[RestoreResult, NodeIndexEntry, list[str]]:
        """向 `.v4.jsonl` 追加 `rewind.restored` 控制记录，返回结果、控制节点偏移与恢复后活跃分支 ID 列表。"""
        async with self._lock_for(session_id):
            writer, _ = await self._open_writer_locked(session_id)
            try:
                result = await writer.restore(rewind_id, restored_git_ref=restored_git_ref)
                control_entry = writer.index.entries_by_seq[-1]
                active_node_ids = [entry.node_id for entry in writer.index.active_branch()]
                await writer.sync()
            finally:
                await writer.close()
        return result, control_entry, active_node_ids

    async def fork_file(
        self,
        source_session_id: str,
        *,
        new_session_id: str,
        up_to_node_id: str | None,
        cwd: str,
        agent: str,
        model: str,
    ) -> tuple[ForkResult, list[NodeIndexEntry], frozenset[str]]:
        """非破坏性分叉 DAG v4 文件并返回新会话全部节点索引及活跃分支集合。"""
        async with self._lock_for(source_session_id):
            try:
                fork_result = await self._store.fork(
                    source_session_id,
                    new_session_id=new_session_id,
                    up_to_node_id=up_to_node_id,
                    cwd=cwd,
                    agent=agent,
                    model=model,
                )
            except SessionNotFoundError:
                if not await self._bootstrap_missing_file_locked(source_session_id):
                    raise
                fork_result = await self._store.fork(
                    source_session_id,
                    new_session_id=new_session_id,
                    up_to_node_id=up_to_node_id,
                    cwd=cwd,
                    agent=agent,
                    model=model,
                )
            new_index = await self._store.get_index(new_session_id)
        active_ids = frozenset(entry.node_id for entry in new_index.active_branch())
        return fork_result, list(new_index.entries_by_seq), active_ids

    async def pread_rows(self, session_id: str, rows: Sequence[SessionNodeRow]) -> list[SessionRecordV4]:
        """直接依据 SQLite `session_nodes` 偏移以 `O(k) os.pread` 读取记录，绝不整文件扫描。"""
        if not rows:
            return []
        path = self._store.path(session_id)
        return await asyncio.to_thread(_pread_rows_sync, path, tuple(rows))

    async def read_active_records(self, session_id: str) -> list[SessionRecordV4]:
        """沿当前活跃链读取完整记录（用于 Handoff 编译与旁路回并总结）。"""
        try:
            return await self._store.active_records(session_id)
        except SessionNotFoundError:
            async with self._lock_for(session_id):
                if not await self._bootstrap_missing_file_locked(session_id):
                    raise
            return await self._store.active_records(session_id)

    async def is_run_writable(self, *, session_id: str, run_id: str, initial_rewind_id: str | None) -> bool:
        """校验目标 Run 尚未被取消/终态且会话未在 Run 期间发生回退，防止污染已取消或已回退会话。"""
        async with self._db.read_session() as session:
            run_row = await session.get(RunRow, run_id)
            if run_row is not None and run_row.status in ("cancelled", "failed", "interrupted"):
                return False
            rowid_col = column("rowid", Integer)
            stmt = (
                select(SessionRewindRow.rewind_id)
                .where(SessionRewindRow.session_id == session_id)
                .order_by(SessionRewindRow.created_at.desc(), rowid_col.desc())
                .limit(1)
            )
            latest_rewind = (await session.execute(stmt)).scalar_one_or_none()
            return latest_rewind == initial_rewind_id

    async def latest_rewind_id(self, session_id: str) -> str | None:
        """读取会话最新一次回退 ID（用于单写者日志记录初始回退水位）。"""
        async with self._db.read_session() as session:
            rowid_col = column("rowid", Integer)
            stmt = (
                select(SessionRewindRow.rewind_id)
                .where(SessionRewindRow.session_id == session_id)
                .order_by(SessionRewindRow.created_at.desc(), rowid_col.desc())
                .limit(1)
            )
            return (await session.execute(stmt)).scalar_one_or_none()

    async def _record_entry(
        self,
        session_id: str,
        entry: NodeIndexEntry,
        *,
        is_on_active_branch: bool,
        advance_head: bool,
    ) -> SessionNodeRow:
        return await self._node_repo.append(
            session_id=session_id,
            node_id=entry.node_id,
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
            has_file_changes=entry.has_file_changes,
            byte_offset=entry.byte_offset,
            byte_length=entry.byte_length,
            has_images=entry.has_images,
            token_estimate=entry.token_estimate,
            is_on_active_branch=is_on_active_branch,
            advance_session_head=advance_head,
        )


class SessionJournalMessageLog:
    """将 `ello_agent.context.MessageLog` 协议桥接至 `SessionJournal` 单写者管线。

    同步 `append*` 方法按顺序缓冲待落盘操作，在 `await sync()` 时经由 `SessionJournal`
    统一持会话锁写入 `.v4.jsonl` 并同步 SQLite `session_nodes` 索引，彻底消除三重写盘。
    """

    def __init__(
        self,
        journal: SessionJournal,
        *,
        session_id: str,
        run_id: str,
        skip_input_ids: frozenset[str] = frozenset(),
        write_guard: Callable[[], bool] | None = None,
        workspace_root: Path | None = None,
        scratch_dir: Path | None = None,
    ) -> None:
        self._journal = journal
        self._session_id = session_id
        self._run_id = run_id
        self._skip_input_ids = set(skip_input_ids)
        self._write_guard = write_guard
        self._workspace_root = workspace_root
        self._scratch_dir = scratch_dir
        self._scratch_baseline_mtimes: dict[str, int] = (
            snapshot_dir_mtimes_sync(scratch_dir) if scratch_dir is not None and scratch_dir.is_dir() else {}
        )
        self._recorded_calls: dict[str, tuple[str, str]] = {}
        self._completed_tool_events: list[CollectedToolEvent] = []
        self._initial_rewind_id: str | None = None
        self._rewind_initialized = False
        self._pending: list[tuple[str, Message | Checkpoint | int]] = []
        self._last_node_id: str | None = None

    @property
    def last_node_id(self) -> str | None:
        """最近一次经 `SessionJournal` 成功落盘的节点 ID。"""
        return self._last_node_id

    def set_write_guard(self, guard: Callable[[], bool] | None) -> None:
        """绑定内存取消/失效守卫，返回 False 时跳过 `sync()` 落盘。"""
        self._write_guard = guard

    def mark_input_persisted(self, input_id: str) -> None:
        """登记已由外层调度器落盘的输入 ID（用于 live-steer 防双写）。"""
        if input_id:
            self._skip_input_ids.add(input_id)

    def append(self, message: Message) -> None:
        """缓存待落盘消息节点（跳过已在入站/steer 阶段写入的重复用户消息，并采集工具调用以自动汇总产物）。"""
        if message.input_id and message.input_id in self._skip_input_ids:
            self._skip_input_ids.discard(message.input_id)
            return
        if isinstance(message.item, FunctionCallItem):
            self._recorded_calls[message.item.call_id] = (message.item.name, message.item.arguments)
        elif isinstance(message.item, FunctionCallOutputItem):
            recorded = self._recorded_calls.get(message.item.call_id)
            if recorded is not None:
                self._completed_tool_events.append(
                    CollectedToolEvent(
                        name=recorded[0],
                        arguments_json=recorded[1],
                        failed=(message.meta.outcome == "failed"),
                    )
                )
        self._pending.append(("message", message))

    async def _enrich_assistant_deliverables(self, message: Message) -> Message:
        """为 NativeHarness 助手正文消息自动补齐 `metadata.deliverables`，与其他三大外部引擎保持 100% 一致。"""
        if not isinstance(message.item, AssistantMessageItem):
            return message
        text_parts = (
            [message.item.content]
            if isinstance(message.item.content, str)
            else [part.text for part in message.item.content if isinstance(part, OutputTextPart) and part.text]
        )
        assistant_text = "\n".join(text_parts).strip()
        if not assistant_text and not self._completed_tool_events:
            return message
        try:
            deliverables = await asyncio.to_thread(
                collect_run_artifacts_sync,
                tool_events=tuple(self._completed_tool_events),
                scratch_dir=self._scratch_dir,
                scratch_baseline_mtimes=self._scratch_baseline_mtimes,
                assistant_text=assistant_text,
                workspace_root=self._workspace_root,
            )
        except Exception as exc:  # noqa: BLE001 — 旁路产物采集失败必须降级跳过，绝不阻断回复落盘
            # 旁路产物采集降级保护：任何文件系统异常绝不能阻断 NativeHarness 助手回复落盘。
            log.warning(
                "NativeHarness 产物采集失败，已降级跳过 metadata.deliverables",
                event_name="run_artifact_collect_failed",
                session_id=self._session_id,
                run_id=self._run_id,
                error=str(exc),
            )
            return message
        if not deliverables:
            return message
        existing_meta = dict(message.meta.metadata) if isinstance(message.meta.metadata, dict) else {}
        existing_meta["deliverables"] = [item.to_metadata_dict() for item in deliverables]
        return message.model_copy(update={"meta": message.meta.model_copy(update={"metadata": existing_meta})})

    def append_compaction(self, checkpoint: Checkpoint) -> None:
        """缓存待落盘的上下文压缩检查点。"""
        self._pending.append(("compaction", checkpoint))

    def append_prune(self, before: int) -> None:
        """缓存待落盘的裁剪水位前移事件。"""
        self._pending.append(("prune", before))

    async def sync(self) -> None:
        """在取消与回退守卫通过前提下，将已缓冲操作经 `SessionJournal` 落盘并同步 `session_nodes`。"""
        if not self._pending:
            return
        batch = self._pending
        self._pending = []
        if self._write_guard is not None and not self._write_guard():
            log.debug(
                "跳过已取消/失效 Native Run 的单写者日志落盘",
                event_name="native_journal_sync_skipped_guard",
                session_id=self._session_id,
                run_id=self._run_id,
                dropped_count=len(batch),
            )
            return
        if not self._rewind_initialized:
            self._initial_rewind_id = await self._journal.latest_rewind_id(self._session_id)
            self._rewind_initialized = True
        if not await self._journal.is_run_writable(
            session_id=self._session_id,
            run_id=self._run_id,
            initial_rewind_id=self._initial_rewind_id,
        ):
            log.warning(
                "检测到 Run 已取消或会话已回退，拒绝 Native 单写者日志落盘",
                event_name="native_journal_sync_rejected_stale",
                session_id=self._session_id,
                run_id=self._run_id,
                dropped_count=len(batch),
            )
            return
        for kind, payload in batch:
            if self._write_guard is not None and not self._write_guard():
                break
            if kind == "message" and isinstance(payload, Message):
                enriched = await self._enrich_assistant_deliverables(payload)
                entry = await self._journal.append_message(
                    self._session_id,
                    enriched,
                    input_id=enriched.input_id,
                    run_id=enriched.meta.run_id or self._run_id,
                )
                self._last_node_id = entry.node_id
            elif kind == "compaction" and isinstance(payload, Checkpoint):
                entry = await self._journal.append_compaction_checkpoint(
                    self._session_id,
                    payload,
                    run_id=self._run_id,
                )
                self._last_node_id = entry.node_id
            elif kind == "prune" and isinstance(payload, int):
                entry = await self._journal.append_prune(
                    self._session_id,
                    payload,
                    run_id=self._run_id,
                )
                self._last_node_id = entry.node_id


__all__ = ["SessionJournal", "SessionJournalMessageLog"]
