# pyright: strict
"""统一 SessionManager 控制面服务：CRUD、游标分页、O(k) pread、D8 入站、D4 Rewind/Restore、D3 btw 与零中断 Handover。"""

from __future__ import annotations

import json
from collections.abc import Sequence
from typing import Literal, cast

from loguru import logger
from pydantic import JsonValue
from sqlalchemy import func, select, tuple_, update

from ello.core.errors import ResourceNotFoundError, RunActiveError
from ello.core.uris import session_uri
from ello.db.v2_database import V2Database
from ello.db.v2_models import BotRow, RunQueueItemRow, SessionNodeRow, SessionRewindRow, SessionRow, WorktreeRow
from ello.db.v2_schema import (
    ID_PREFIX_SESSION,
    ComputerTarget,
    RunStatus,
    SessionKind,
    SessionPermissionMode,
    generate_id,
)
from ello.realtime.session_bus import HARNESS_IDS, HarnessId
from ello.repositories.v2 import (
    UNSET,
    BotRepository,
    ProjectRepository,
    RunV2Repository,
    SessionNodeRepository,
    SessionRewindRepository,
    SessionV2Repository,
    WorktreeRepository,
)
from ello.services.runs import (
    GitCheckpointPort,
    HarnessRunnerPort,
    RunInputItem,
    RunScheduler,
    SessionJournal,
    SessionOperationError,
)
from ello_agent.session import (
    CheckpointV4,
    ItemRecordV4,
    NodeIndexEntry,
    SessionRecordV4,
    SystemNoticeData,
    SystemNoticeRecordV4,
)

from .handoff import compile_handoff_pack, compile_side_chat_merge
from .idempotency import IdempotencyGuard
from .models import (
    CompactSessionRequest,
    CompactSessionResponse,
    ForkRequest,
    ForkResponse,
    HandoverRequest,
    HandoverResponse,
    MergeSideChatRequest,
    MergeSideChatResponse,
    MessageIngressRequest,
    MessageIngressResponse,
    PromoteSessionRequest,
    QueueItemPatchRequest,
    QueueItemResponse,
    QueueListResponse,
    RecordBranchMode,
    RecordItemResponse,
    RestoreRequest,
    RestoreResponse,
    ResumeSessionRequest,
    ResumeSessionResponse,
    RewindRequest,
    RewindResponse,
    SessionCreateRequest,
    SessionListResponse,
    SessionPatchRequest,
    SessionRecordsResponse,
    SessionResponse,
    StopSessionResponse,
)
from .presenter import (
    decode_seq_cursor,
    decode_session_cursor,
    encode_seq_cursor,
    encode_session_cursor,
    hydrate_sessions,
)
from .segments import compile_message_payload

_MAX_PAGE_LIMIT = 200
_DEFAULT_PAGE_LIMIT = 50


def _clamp_limit(limit: int) -> int:
    if limit < 1 or limit > _MAX_PAGE_LIMIT:
        raise SessionOperationError(
            "INVALID_LIMIT",
            f"Pagination limit must be between 1 and {_MAX_PAGE_LIMIT}, got {limit}.",
            http_status=400,
        )
    return limit


def _as_harness_id(raw: str) -> HarnessId:
    if raw in HARNESS_IDS:
        return cast("HarnessId", raw)
    return "native"


def _is_handoff_pack_from(record: SessionRecordV4, main_session_id: str) -> bool:
    if not isinstance(record, SystemNoticeRecordV4) or record.data.code != "handoff.pack":
        return False
    meta = record.data.metadata
    return isinstance(meta, dict) and meta.get("source_session_id") == main_session_id


def _format_queue_item(row: RunQueueItemRow) -> QueueItemResponse:
    raw = json.loads(row.payload_json)
    text = ""
    parts: tuple[dict[str, JsonValue], ...] = ()
    segments: tuple[dict[str, JsonValue], ...] = ()
    if isinstance(raw, dict):
        parsed = RunInputItem.model_validate(raw)
        text = parsed.text
        parts = parsed.parts
        segments = parsed.segments
    else:
        text = str(raw)
    return QueueItemResponse(
        id=row.id,
        session_id=row.session_id,
        delivery_mode=cast("Literal['auto', 'steer', 'queue']", row.delivery_mode),
        status=cast("Literal['queued', 'steering', 'injected', 'consumed', 'cancelled']", row.status),
        input_id=row.input_id,
        text=text,
        parts=parts,
        segments=segments,
        position=row.position,
        created_at=row.created_at,
        updated_at=row.updated_at,
    )


class SessionManager:
    """Ello v2 统一会话控制面服务。"""

    def __init__(
        self,
        *,
        db: V2Database,
        journal: SessionJournal,
        scheduler: RunScheduler,
        runner: HarnessRunnerPort,
        git_checkpoint: GitCheckpointPort | None = None,
    ) -> None:
        self._db = db
        self._journal = journal
        self._scheduler = scheduler
        self._runner = runner
        self._git_checkpoint = git_checkpoint
        self._session_repo = SessionV2Repository(db)
        self._node_repo = SessionNodeRepository(db)
        self._rewind_repo = SessionRewindRepository(db)
        self._bot_repo = BotRepository(db)
        self._project_repo = ProjectRepository(db)
        self._worktree_repo = WorktreeRepository(db)
        self._run_repo = RunV2Repository(db)
        self._idempotency = IdempotencyGuard(db)

    # ==================== 1. Unified Session CRUD & Cursor Pagination ====================

    async def create_session(
        self,
        request: SessionCreateRequest,
        *,
        idempotency_key: str | None = None,
    ) -> SessionResponse:
        """创建统一 v2 会话并初始化 DAG JSONL v4 文件（支持 `Idempotency-Key` 幂等去重）。"""
        response, _replayed = await self._idempotency.execute(
            idem_key=idempotency_key,
            method="POST",
            route="/v1/sessions",
            payload=request.model_dump(mode="json"),
            status_code=201,
            response_model=SessionResponse,
            action=lambda: self._create_session_inner(request),
        )
        return response

    async def _create_session_inner(self, request: SessionCreateRequest) -> SessionResponse:
        bot = await self._require_bot(request.bot_id)
        project_id, worktree = await self._validate_scope(
            session_kind=request.session_kind,
            bot_id=bot.id,
            project_id=request.project_id,
            worktree_id=request.worktree_id,
        )
        harness_id = request.harness_id or _as_harness_id(bot.default_harness_id)
        session_row = await self._session_repo.create(
            session_kind=request.session_kind,
            bot_id=bot.id,
            harness_id=harness_id,
            project_id=project_id,
            worktree_id=worktree.id if worktree is not None else None,
            ephemeral=request.ephemeral,
            title=request.title,
            model_override=request.model_override,
            effort_override=request.effort_override,
            fast_override=request.fast_override,
            permission_mode_override=request.permission_mode_override,
            computer_target_override=request.computer_target_override,
        )
        cwd = worktree.path if worktree is not None else str(self._db.home / "bots" / bot.id / "workspace")
        effective_model = request.model_override or bot.default_model or "default"
        await self._journal.init_session(
            session_row.id,
            cwd=cwd,
            agent=bot.handle,
            model=effective_model,
        )
        logger.info(
            "创建统一会话 session_id={} kind={} bot_id={} harness={}",
            session_row.id,
            session_row.session_kind,
            bot.id,
            harness_id,
        )
        return await self._hydrate_one(session_row)

    async def get_session(self, session_id: str) -> SessionResponse:
        """读取单个统一 Session 资源（含精确 Context 水位、`last_suggestion` 与 A9 `cli_resume_command`）。"""
        row = await self._require_session(session_id)
        return await self._hydrate_one(row)

    async def list_sessions(
        self,
        *,
        bot_id: str | None = None,
        project_id: str | None = None,
        worktree_id: str | None = None,
        session_kind: SessionKind | None = None,
        include_ephemeral: bool = False,
        include_archived: bool = False,
        unread_only: bool = False,
        q: str | None = None,
        cursor: str | None = None,
        limit: int = _DEFAULT_PAGE_LIMIT,
    ) -> SessionListResponse:
        """多维过滤与严格键集游标分页列举统一会话。"""
        page_limit = _clamp_limit(limit)
        decoded_cursor = decode_session_cursor(cursor)

        async with self._db.read_session() as db_session:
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
            if unread_only:
                stmt = stmt.where(SessionRow.latest_seq > SessionRow.last_read_seq)
            if q and q.strip():
                stmt = stmt.where(SessionRow.title.ilike(f"%{q.strip()}%"))
            if decoded_cursor is not None:
                c_pinned, c_updated_at, c_id = decoded_cursor
                stmt = stmt.where(
                    tuple_(SessionRow.pinned, SessionRow.updated_at, SessionRow.id) < (c_pinned, c_updated_at, c_id)
                )
            stmt = stmt.order_by(SessionRow.pinned.desc(), SessionRow.updated_at.desc(), SessionRow.id.desc()).limit(
                page_limit + 1
            )
            rows = list((await db_session.execute(stmt)).scalars().all())

        has_more = len(rows) > page_limit
        page_rows = rows[:page_limit]
        next_cursor = (
            encode_session_cursor(page_rows[-1].pinned, page_rows[-1].updated_at, page_rows[-1].id)
            if has_more and page_rows
            else None
        )
        hydrated = await hydrate_sessions(self._db, page_rows)
        return SessionListResponse(items=tuple(hydrated), next_cursor=next_cursor, has_more=has_more)

    async def patch_session(self, session_id: str, request: SessionPatchRequest) -> SessionResponse:
        """单一统一 `PATCH /v1/sessions/{sid}`，强制乐观锁 `expected_revision`（冲突返回 409）。"""
        existing = await self._require_session(session_id)
        fields = request.model_fields_set
        archived_at = UNSET
        if "archived" in fields:
            if request.archived is True and existing.session_kind == "home":
                raise SessionOperationError(
                    "HOME_SESSION_PROTECTED",
                    "Bot home session cannot be archived.",
                    http_status=409,
                )
            archived_at = self._db.now() if request.archived else None

        updated = await self._session_repo.update(
            session_id,
            expected_revision=request.expected_revision,
            title=request.title if ("title" in fields and request.title is not None) else UNSET,
            pinned=request.pinned if ("pinned" in fields and request.pinned is not None) else UNSET,
            muted=request.muted if ("muted" in fields and request.muted is not None) else UNSET,
            archived_at=archived_at,
            last_read_seq=request.mark_read_seq
            if ("mark_read_seq" in fields and request.mark_read_seq is not None)
            else UNSET,
            model_override=request.model_override if "model_override" in fields else UNSET,
            effort_override=request.effort_override if "effort_override" in fields else UNSET,
            fast_override=request.fast_override if "fast_override" in fields else UNSET,
            permission_mode_override=request.permission_mode_override
            if "permission_mode_override" in fields
            else UNSET,
            computer_target_override=request.computer_target_override
            if "computer_target_override" in fields
            else UNSET,
        )
        return await self._hydrate_one(updated)

    async def delete_session(self, session_id: str) -> None:
        """删除指定会话（与调度器共用每会话互斥锁，保护 `home` 会话且禁止删除活跃 Run 会话）。"""
        async with self._scheduler.session_lock(session_id):
            await self._delete_session_locked(session_id)

    async def _delete_session_locked(self, session_id: str) -> None:
        existing = await self._require_session(session_id)
        if existing.session_kind == "home":
            raise SessionOperationError(
                "HOME_SESSION_PROTECTED",
                "Bot home session cannot be deleted.",
                http_status=409,
            )
        await self._assert_no_active_run(session_id)
        await self._session_repo.delete(session_id)

    # ==================== 2. DAG Records (session_nodes + O(k) pread) ====================

    async def list_records(
        self,
        session_id: str,
        *,
        after_seq: int | None = None,
        before_seq: int | None = None,
        cursor: str | None = None,
        limit: int = _DEFAULT_PAGE_LIMIT,
        branch: RecordBranchMode = "active",
    ) -> SessionRecordsResponse:
        """通过 `session_nodes` 索引与 `O(k) pread` 分页读取记录，并为每条节点计算 `has_file_changes_after`。"""
        await self._require_session(session_id)
        page_limit = _clamp_limit(limit)
        effective_after = after_seq if after_seq is not None else decode_seq_cursor(cursor)

        async with self._db.read_session() as db_session:
            stmt = select(SessionNodeRow).where(SessionNodeRow.session_id == session_id)
            if branch == "active":
                stmt = stmt.where(
                    SessionNodeRow.is_on_active_branch == 1,
                    SessionNodeRow.kind != "session.created",
                )
            if effective_after is not None:
                stmt = stmt.where(SessionNodeRow.seq > effective_after)
            if before_seq is not None:
                stmt = stmt.where(SessionNodeRow.seq < before_seq)
            stmt = stmt.order_by(SessionNodeRow.seq.asc()).limit(page_limit + 1)
            rows = list((await db_session.execute(stmt)).scalars().all())

            max_changed_seq = (
                await db_session.execute(
                    select(func.max(SessionNodeRow.seq)).where(
                        SessionNodeRow.session_id == session_id,
                        SessionNodeRow.is_on_active_branch == 1,
                        SessionNodeRow.has_file_changes == 1,
                    )
                )
            ).scalar_one_or_none()

        has_more = len(rows) > page_limit
        page_rows = rows[:page_limit]
        records = await self._journal.pread_rows(session_id, page_rows)

        max_changed_int = int(max_changed_seq) if max_changed_seq is not None else None
        items = tuple(
            RecordItemResponse(
                node_id=row.node_id,
                parent_node_id=row.parent_node_id,
                seq=row.seq,
                kind=row.kind,
                role=row.role,
                uri=session_uri(session_id, row.node_id),
                reply_to_node_id=row.reply_to_node_id,
                run_id=row.run_id,
                input_id=row.input_id,
                source_kind=row.source_kind,
                source_connector_id=row.source_connector_id,
                git_checkpoint_ref=row.git_checkpoint_ref,
                has_file_changes=bool(row.has_file_changes),
                has_file_changes_after=bool(
                    row.is_on_active_branch and max_changed_int is not None and max_changed_int >= row.seq
                ),
                has_images=bool(row.has_images),
                token_estimate=row.token_estimate,
                is_on_active_branch=bool(row.is_on_active_branch),
                created_at=row.created_at,
                data=record.data.model_dump(mode="json", exclude_none=True),
            )
            for row, record in zip(page_rows, records, strict=True)
        )
        next_cursor = encode_seq_cursor(page_rows[-1].seq) if has_more and page_rows else None
        return SessionRecordsResponse(items=items, next_cursor=next_cursor, has_more=has_more)

    # ==================== 3. D8 Message Ingress + Idempotency-Key ====================

    async def send_message(
        self,
        session_id: str,
        request: MessageIngressRequest,
        *,
        idempotency_key: str | None = None,
        source_kind: str = "app",
        source_connector_id: str | None = None,
    ) -> MessageIngressResponse:
        """受理消息入站：解析 D8 保序 `segments[]` / `parts[]`、`reply_to_node_id` 与 `Idempotency-Key` 去重。"""
        response, replayed = await self._idempotency.execute(
            idem_key=idempotency_key,
            method="POST",
            route=f"/v1/sessions/{session_id}/messages",
            payload=request.model_dump(mode="json"),
            status_code=202,
            response_model=MessageIngressResponse,
            action=lambda: self._send_message_inner(
                session_id,
                request,
                source_kind=source_kind,
                source_connector_id=source_connector_id,
            ),
        )
        if replayed:
            return response.model_copy(update={"replayed": True})
        return response

    async def _send_message_inner(
        self,
        session_id: str,
        request: MessageIngressRequest,
        *,
        source_kind: str,
        source_connector_id: str | None,
    ) -> MessageIngressResponse:
        session_row = await self._require_session(session_id)
        if request.reply_to_node_id is not None:
            reply_node = await self._node_repo.get(request.reply_to_node_id)
            if reply_node is None or reply_node.session_id != session_id:
                raise ResourceNotFoundError(entity="session_node", entity_id=request.reply_to_node_id)

        compiled = await compile_message_payload(
            segments=request.segments,
            parts=request.parts,
            session_row=session_row,
            bot_repo=self._bot_repo,
        )
        input_id = generate_id("inp_")
        run_input = RunInputItem(
            input_id=input_id,
            text=compiled.rendered_text,
            parts=compiled.parts,
            segments=compiled.serialized_segments,
            mentioned_bot_ids=tuple(item.bot_id for item in compiled.mentioned_bots),
            reply_to_node_id=request.reply_to_node_id,
            source_kind=source_kind,
            source_connector_id=source_connector_id,
        )
        submitted = await self._scheduler.submit_message(
            session_id,
            run_input,
            delivery_mode=request.delivery_mode,
        )
        return MessageIngressResponse(
            session_id=session_id,
            disposition=submitted.disposition,
            delivery_mode=submitted.delivery_mode,
            input_id=input_id,
            run_id=submitted.run_id,
            node_id=submitted.node_id,
            queue_item_id=submitted.queue_item_id,
            rendered_text=compiled.rendered_text,
            mentioned_bots=compiled.mentioned_bots,
            file_mentions=compiled.file_mentions,
            chat_mentions=compiled.chat_mentions,
            commands=compiled.commands,
            skills=compiled.skills,
            replayed=False,
        )

    # ==================== 4. Dual-Mode Non-Destructive Rewind & Restore (D4) ====================

    async def rewind_session(self, session_id: str, request: RewindRequest) -> RewindResponse:
        """双模式非破坏性 Rewind（D4）：共用调度器每会话锁，保留全部 JSONL 字节，可选还原代码。"""
        async with self._scheduler.session_lock(session_id):
            return await self._rewind_session_locked(session_id, request)

    async def _rewind_session_locked(self, session_id: str, request: RewindRequest) -> RewindResponse:
        session_row = await self._require_session(session_id)
        await self._assert_no_active_run(session_id)
        target_node = await self._node_repo.get(request.before_node_id)
        if target_node is None or target_node.session_id != session_id or not target_node.is_on_active_branch:
            raise SessionOperationError(
                "INVALID_REWIND_NODE",
                f"Node '{request.before_node_id}' is not on the active branch of session '{session_id}'.",
                http_status=400,
            )

        pre_rewind_git_ref: str | None = None
        if request.revert_files:
            pre_rewind_git_ref = await self._revert_workspace_for_rewind(session_row, target_node)

        rewind_result, control_entry = await self._journal.rewind_file(
            session_id,
            request.before_node_id,
            revert_files=request.revert_files,
            pre_rewind_git_ref=pre_rewind_git_ref,
        )
        caps = self._runner.capabilities(_as_harness_id(session_row.harness_id))
        harness_reset_required = bool(
            session_row.harness_ref and not session_row.harness_ref_stale and not caps.native_rewind_any_node
        )

        now = self._db.now()
        async with self._db.uow() as uow:
            if rewind_result.discarded_node_ids:
                await uow.session.execute(
                    update(SessionNodeRow)
                    .where(
                        SessionNodeRow.session_id == session_id,
                        SessionNodeRow.node_id.in_(list(rewind_result.discarded_node_ids)),
                    )
                    .values(is_on_active_branch=0)
                )
            uow.session.add(self._node_row_from_entry(session_id, control_entry, is_on_active_branch=False, now=now))
            uow.session.add(
                SessionRewindRow(
                    rewind_id=rewind_result.rewind_id,
                    session_id=session_id,
                    prev_head_node_id=rewind_result.prev_head_node_id,
                    new_head_node_id=rewind_result.new_head_node_id,
                    prev_harness_ref=session_row.harness_ref,
                    discarded_count=rewind_result.discarded_count,
                    prefill_text=rewind_result.prefill_text,
                    git_checkpoint_ref=pre_rewind_git_ref,
                    created_at=now,
                )
            )
            live_session = await uow.session.get(SessionRow, session_id)
            if live_session is None:
                raise ResourceNotFoundError(entity="session", entity_id=session_id)
            live_session.active_head_node_id = rewind_result.new_head_node_id
            live_session.latest_seq = max(live_session.latest_seq, control_entry.seq)
            if harness_reset_required:
                live_session.harness_ref_stale = 1
            live_session.revision += 1
            live_session.updated_at = now
            await uow.session.flush()
            uow.track(
                "session",
                "state_changed",
                session_id,
                scope={"bot_id": live_session.bot_id, "session_id": session_id},
                revision=live_session.revision,
                patch={
                    "rewind_id": rewind_result.rewind_id,
                    "new_head_node_id": rewind_result.new_head_node_id,
                    "disk_changes_kept": rewind_result.disk_changes_kept,
                },
            )

        logger.info(
            "非破坏性 Rewind 完成 session_id={} rewind_id={} revert_files={} discarded={}",
            session_id,
            rewind_result.rewind_id,
            request.revert_files,
            rewind_result.discarded_count,
        )
        return RewindResponse(
            rewind_id=rewind_result.rewind_id,
            new_head_node_id=rewind_result.new_head_node_id,
            discarded_count=rewind_result.discarded_count,
            prefill_text=rewind_result.prefill_text,
            prefill_attachments=rewind_result.prefill_attachments,
            disk_changes_kept=rewind_result.disk_changes_kept,
            harness_context_reset_required=harness_reset_required,
        )

    async def restore_session(self, session_id: str, request: RestoreRequest) -> RestoreResponse:
        """服务端原子 Restore：共用每会话锁，仅接收 `rewind_id`，无损恢复 DAG 活跃头、`harness_ref` 与代码快照。"""
        async with self._scheduler.session_lock(session_id):
            return await self._restore_session_locked(session_id, request)

    async def _restore_session_locked(self, session_id: str, request: RestoreRequest) -> RestoreResponse:
        session_row = await self._require_session(session_id)
        await self._assert_no_active_run(session_id)
        rewind_row = await self._rewind_repo.get(request.rewind_id)
        if rewind_row is None or rewind_row.session_id != session_id:
            raise ResourceNotFoundError(entity="session_rewind", entity_id=request.rewind_id)
        if rewind_row.restored_at is not None:
            raise SessionOperationError(
                "REWIND_ALREADY_RESTORED",
                f"Rewind '{request.rewind_id}' has already been restored.",
                http_status=409,
            )

        files_restored = False
        if rewind_row.git_checkpoint_ref is not None and session_row.worktree_id and self._git_checkpoint is not None:
            worktree = await self._worktree_repo.get(session_row.worktree_id)
            if worktree is not None:
                await self._git_checkpoint.restore_checkpoint(worktree.path, rewind_row.git_checkpoint_ref)
                files_restored = True

        restore_result, control_entry, active_node_ids = await self._journal.restore_file(
            session_id,
            request.rewind_id,
            restored_git_ref=rewind_row.git_checkpoint_ref,
        )
        now = self._db.now()
        harness_ref_restored = False
        async with self._db.uow() as uow:
            await uow.session.execute(
                update(SessionNodeRow).where(SessionNodeRow.session_id == session_id).values(is_on_active_branch=0)
            )
            if active_node_ids:
                await uow.session.execute(
                    update(SessionNodeRow)
                    .where(
                        SessionNodeRow.session_id == session_id,
                        SessionNodeRow.node_id.in_(active_node_ids),
                    )
                    .values(is_on_active_branch=1)
                )
            uow.session.add(self._node_row_from_entry(session_id, control_entry, is_on_active_branch=False, now=now))
            live_rewind = await uow.session.get(SessionRewindRow, request.rewind_id)
            if live_rewind is None:
                raise ResourceNotFoundError(entity="session_rewind", entity_id=request.rewind_id)
            if live_rewind.restored_at is not None:
                raise SessionOperationError(
                    "REWIND_ALREADY_RESTORED",
                    f"Rewind '{request.rewind_id}' has already been restored.",
                    http_status=409,
                )
            live_rewind.restored_at = now
            live_session = await uow.session.get(SessionRow, session_id)
            if live_session is None:
                raise ResourceNotFoundError(entity="session", entity_id=session_id)
            live_session.active_head_node_id = restore_result.restored_head_node_id
            live_session.latest_seq = max(live_session.latest_seq, control_entry.seq)
            if rewind_row.prev_harness_ref is not None:
                live_session.harness_ref = rewind_row.prev_harness_ref
                live_session.harness_ref_stale = 0
                harness_ref_restored = True
            live_session.revision += 1
            live_session.updated_at = now
            new_revision = live_session.revision
            await uow.session.flush()
            uow.track(
                "session",
                "state_changed",
                session_id,
                scope={"bot_id": live_session.bot_id, "session_id": session_id},
                revision=new_revision,
                patch={
                    "restored_rewind_id": request.rewind_id,
                    "restored_head_node_id": restore_result.restored_head_node_id,
                },
            )

        logger.info(
            "服务端 Restore 完成 session_id={} rewind_id={} head={} files_restored={}",
            session_id,
            request.rewind_id,
            restore_result.restored_head_node_id,
            files_restored,
        )
        return RestoreResponse(
            rewind_id=request.rewind_id,
            restored_head_node_id=restore_result.restored_head_node_id,
            harness_ref_restored=harness_ref_restored,
            files_restored=files_restored,
            revision=new_revision,
        )

    # ==================== 5. Fork / btw Dual Exits / Zero-Interrupt Handover (D3) ====================

    async def fork_session(self, session_id: str, request: ForkRequest) -> ForkResponse:
        """分叉会话：`btw` 创建真实临时旁路会话，`handoff` 创建结构化交接新会话（原会话零修改），`branch` 无损分支。"""
        source = await self._require_session(session_id)
        target_bot = await self._require_bot(request.target_bot_id or source.bot_id)
        if request.up_to_node_id is not None:
            fork_node = await self._node_repo.get(request.up_to_node_id)
            if fork_node is None or fork_node.session_id != session_id:
                raise ResourceNotFoundError(entity="session_node", entity_id=request.up_to_node_id)

        target_harness = request.target_harness or _as_harness_id(
            target_bot.default_harness_id if request.target_bot_id else source.harness_id
        )
        new_kind: SessionKind = "btw" if request.mode == "btw" else "project"
        is_ephemeral = request.mode == "btw"
        fork_point = request.up_to_node_id if request.up_to_node_id is not None else source.active_head_node_id
        new_title = request.title if request.title is not None else self._default_fork_title(source, request.mode)
        new_sid = generate_id(ID_PREFIX_SESSION)

        worktree = await self._worktree_repo.get(source.worktree_id) if source.worktree_id else None
        cwd = worktree.path if worktree is not None else str(self._db.home / "bots" / target_bot.id / "workspace")
        effective_model = source.model_override or target_bot.default_model or "default"

        use_handoff = request.mode == "handoff" or (target_harness != source.harness_id)
        new_row = await self._session_repo.create(
            session_id=new_sid,
            session_kind=new_kind,
            bot_id=target_bot.id,
            harness_id=target_harness,
            project_id=source.project_id,
            worktree_id=source.worktree_id,
            forked_from_session_id=source.id,
            forked_at_node_id=fork_point,
            ephemeral=is_ephemeral,
            title=new_title,
            model_override=source.model_override if not use_handoff else None,
            effort_override=source.effort_override,
            fast_override=bool(source.fast_override) if source.fast_override is not None else None,
            permission_mode_override=cast("SessionPermissionMode | None", source.permission_mode_override),
            computer_target_override=cast("ComputerTarget | None", source.computer_target_override),
            context_window=source.context_window,
        )

        if use_handoff:
            handoff_summary, copied_nodes = await self._init_handoff_session(
                source=source,
                target=new_row,
                fork_point=fork_point,
                strategy=request.handoff_strategy,
                cwd=cwd,
                agent=target_bot.handle,
                model=effective_model,
            )
            refreshed = await self._require_session(new_sid)
            return ForkResponse(
                session=await self._hydrate_one(refreshed),
                forked_from_session_id=source.id,
                forked_at_node_id=fork_point,
                copied_nodes=copied_nodes,
                handoff_strategy=request.handoff_strategy,
                handoff_summary=handoff_summary,
            )

        fork_res, entries, active_ids = await self._journal.fork_file(
            source.id,
            new_session_id=new_sid,
            up_to_node_id=fork_point,
            cwd=cwd,
            agent=target_bot.handle,
            model=effective_model,
        )
        await self._bulk_index_forked_nodes(new_sid, entries, active_ids, fork_res.active_head_node_id)
        refreshed = await self._require_session(new_sid)
        return ForkResponse(
            session=await self._hydrate_one(refreshed),
            forked_from_session_id=source.id,
            forked_at_node_id=fork_res.forked_from_node_id,
            copied_nodes=fork_res.copied_nodes,
            handoff_strategy=None,
            handoff_summary=None,
        )

    async def promote_session(self, session_id: str, request: PromoteSessionRequest) -> SessionResponse:
        """出口 1：将 `btw` 临时旁路会话 100% 无损转正为独立主列表会话（完整保留全部轮次）。"""
        existing = await self._require_session(session_id)
        if existing.session_kind != "btw" and not existing.ephemeral:
            raise SessionOperationError(
                "SESSION_NOT_EPHEMERAL",
                f"Session '{session_id}' is already a standalone session.",
                http_status=409,
            )
        expected_rev = request.expected_revision if request.expected_revision is not None else existing.revision
        updated = await self._session_repo.update(
            session_id,
            expected_revision=expected_rev,
            session_kind="project",
            ephemeral=False,
            title=request.title if request.title is not None else UNSET,
        )
        logger.info("btw 会话无损转正完成 session_id={} revision={}", session_id, updated.revision)
        return await self._hydrate_one(updated)

    async def merge_side_chat(
        self,
        main_session_id: str,
        side_chat_id: str,
        request: MergeSideChatRequest,
    ) -> MergeSideChatResponse:
        """出口 2（`Add to chat`）：将 `btw` 旁路结论结构化追加至主会话尾部，完整保护主会话前缀 KV Cache。"""
        main_row = await self._require_session(main_session_id)
        side_row = await self._require_session(side_chat_id)
        if side_row.forked_from_session_id != main_row.id or side_row.session_kind != "btw":
            raise SessionOperationError(
                "INVALID_SIDE_CHAT",
                f"Session '{side_chat_id}' is not a btw side-chat forked from '{main_session_id}'.",
                http_status=400,
            )

        side_records = await self._journal.read_active_records(side_row.id)
        prefix_node_count = await self._resolve_side_chat_prefix_count(main_row, side_row, side_records)
        summary, turns_merged = compile_side_chat_merge(
            side_records,
            side_session_id=side_row.id,
            prefix_node_count=prefix_node_count,
            mode=request.mode,
            conclusion=request.conclusion,
        )
        merged_entry = await self._journal.append_notice(
            main_row.id,
            SystemNoticeData(
                code="side_chat.merged",
                text=summary,
                metadata={
                    "side_chat_session_id": side_row.id,
                    "mode": request.mode,
                    "turns_merged": turns_merged,
                },
            ),
        )
        await self._archive_side_chat_if_open(side_row.id)
        logger.info(
            "btw 旁路回并主会话完成 main={} side={} merged_node={} turns={}",
            main_row.id,
            side_row.id,
            merged_entry.node_id,
            turns_merged,
        )
        return MergeSideChatResponse(
            main_session_id=main_row.id,
            side_chat_id=side_row.id,
            merged_node_id=merged_entry.node_id,
            merged_seq=merged_entry.seq,
            summary=summary,
            turns_merged=turns_merged,
            kv_cache_preserved=True,
        )

    async def handover_session(self, session_id: str, request: HandoverRequest) -> HandoverResponse:
        """零中断 `Hand to bot` 移交：原子更新 `bot_id`（及关联 Worktree 归属），绝不中断运行中的 Run。"""
        source = await self._require_session(session_id)
        target_bot = await self._require_bot(request.target_bot_id)
        previous_bot_id = source.bot_id

        if request.harness_policy == "fork_new_session":
            forked = await self.fork_session(
                session_id,
                ForkRequest(
                    mode="handoff",
                    target_bot_id=target_bot.id,
                    target_harness=_as_harness_id(target_bot.default_harness_id),
                    handoff_strategy=request.handoff_strategy,
                ),
            )
            inst_run_id: str | None = None
            inst_qid: str | None = None
            if request.instruction and request.instruction.strip():
                submitted = await self._scheduler.submit_message(
                    forked.session.id,
                    RunInputItem(input_id=generate_id("inp_"), text=request.instruction.strip()),
                    delivery_mode="auto",
                )
                inst_run_id = submitted.run_id
                inst_qid = submitted.queue_item_id
            return HandoverResponse(
                mode="fork_new_session",
                session=await self.get_session(forked.session.id),
                source_session_id=source.id,
                previous_bot_id=previous_bot_id,
                target_bot_id=target_bot.id,
                worktree_owner_updated=False,
                pending_harness_switch=None,
                instruction_run_id=inst_run_id,
                instruction_queue_item_id=inst_qid,
                active_run_interrupted=False,
            )

        pending_switch: str | None = None
        if request.harness_policy == "switch_on_next_turn" and target_bot.default_harness_id != source.harness_id:
            pending_switch = target_bot.default_harness_id

        worktree_updated = False
        async with self._db.uow() as uow:
            live_source = await uow.session.get(SessionRow, source.id)
            if live_source is None:
                raise ResourceNotFoundError(entity="session", entity_id=source.id)
            expected_rev = request.expected_revision if request.expected_revision is not None else live_source.revision
            updated_session = await self._session_repo.update(
                source.id,
                expected_revision=expected_rev,
                bot_id=target_bot.id,
                pending_harness_switch=pending_switch,
            )
            if updated_session.worktree_id is not None:
                worktree = await uow.session.get(WorktreeRow, updated_session.worktree_id)
                if worktree is not None:
                    await self._worktree_repo.update(
                        worktree.id,
                        expected_revision=worktree.revision,
                        owner_bot_id=target_bot.id,
                    )
                    worktree_updated = True

        notice_text = f"Handed session ownership to @{target_bot.handle}."
        if request.instruction and request.instruction.strip():
            notice_text = f"{notice_text} Instruction: {request.instruction.strip()}"
        await self._journal.append_notice(
            source.id,
            SystemNoticeData(
                code="session.handover",
                text=notice_text,
                metadata={
                    "from_bot_id": previous_bot_id,
                    "to_bot_id": target_bot.id,
                    "to_bot_handle": target_bot.handle,
                    "harness_policy": request.harness_policy,
                    "pending_harness_switch": pending_switch,
                },
            ),
        )

        instruction_run_id: str | None = None
        instruction_qid: str | None = None
        if request.instruction and request.instruction.strip():
            submitted = await self._scheduler.submit_message(
                source.id,
                RunInputItem(input_id=generate_id("inp_"), text=request.instruction.strip()),
                delivery_mode="auto",
            )
            instruction_run_id = submitted.run_id
            instruction_qid = submitted.queue_item_id

        logger.info(
            "零中断 Hand to bot 完成 session_id={} from={} to={} policy={} worktree_updated={}",
            source.id,
            previous_bot_id,
            target_bot.id,
            request.harness_policy,
            worktree_updated,
        )
        return HandoverResponse(
            mode=request.harness_policy,
            session=await self.get_session(source.id),
            source_session_id=source.id,
            previous_bot_id=previous_bot_id,
            target_bot_id=target_bot.id,
            worktree_owner_updated=worktree_updated,
            pending_harness_switch=pending_switch,
            instruction_run_id=instruction_run_id,
            instruction_queue_item_id=instruction_qid,
            active_run_interrupted=False,
        )

    # ==================== 6. Queue / Stop / Resume Facade ====================

    async def list_queue(self, session_id: str) -> QueueListResponse:
        """列举指定会话当前待处理的 Steer/Queue 消息项。"""
        rows = await self._scheduler.list_queue(session_id)
        return QueueListResponse(items=tuple(_format_queue_item(row) for row in rows))

    async def patch_queue_item(
        self,
        session_id: str,
        queue_item_id: str,
        request: QueueItemPatchRequest,
    ) -> QueueItemResponse:
        """编辑仍在排队中的消息内容或投递模式。"""
        session_row = await self._require_session(session_id)
        compiled_item: RunInputItem | None = None
        if request.segments is not None or request.parts is not None:
            compiled = await compile_message_payload(
                segments=request.segments,
                parts=request.parts,
                session_row=session_row,
                bot_repo=self._bot_repo,
            )
            compiled_item = RunInputItem(
                input_id=generate_id("inp_"),
                text=compiled.rendered_text,
                parts=compiled.parts,
                segments=compiled.serialized_segments,
                mentioned_bot_ids=tuple(item.bot_id for item in compiled.mentioned_bots),
            )
        updated = await self._scheduler.update_queue_item(
            session_id,
            queue_item_id,
            item=compiled_item,
            delivery_mode=request.delivery_mode,
        )
        return _format_queue_item(updated)

    async def delete_queue_item(self, session_id: str, queue_item_id: str) -> None:
        """取消指定排队消息项。"""
        await self._scheduler.delete_queue_item(session_id, queue_item_id)

    async def promote_queue_item(self, session_id: str, queue_item_id: str) -> QueueItemResponse:
        """提前发射指定排队项（队首提升 + 实时 Steer 尝试）。"""
        promoted = await self._scheduler.promote_queue_item(session_id, queue_item_id)
        return _format_queue_item(promoted)

    async def stop_session(self, session_id: str) -> StopSessionResponse:
        """优雅停止当前活跃 Run。"""
        run_row = await self._scheduler.stop_session(session_id)
        return StopSessionResponse(
            session_id=session_id,
            run_id=run_row.id if run_row is not None else None,
            status=cast("RunStatus | None", run_row.status) if run_row is not None else None,
            stopped=run_row is not None,
        )

    async def resume_session(self, session_id: str, request: ResumeSessionRequest) -> ResumeSessionResponse:
        """一键恢复中断或 `MODEL_UNAVAILABLE` 会话。"""
        run_row = await self._scheduler.resume_session(
            session_id,
            fallback_model=request.fallback_model,
            allow_in_place_handoff=request.allow_in_place_handoff,
        )
        updated_session = await self._require_session(session_id)
        return ResumeSessionResponse(
            session_id=session_id,
            run_id=run_row.id,
            status=cast("RunStatus", run_row.status),
            model_override=updated_session.model_override,
        )

    async def compact_session(
        self,
        session_id: str,
        request: CompactSessionRequest | None = None,
    ) -> CompactSessionResponse:
        """显式手动压缩会话上下文，落盘 DAG v4 检查点并返回压缩前后精确整型 Token 统计。"""
        effective_req = request or CompactSessionRequest()
        async with self._scheduler.session_lock(session_id):
            return await self._compact_session_locked(session_id, effective_req)

    async def _compact_session_locked(
        self,
        session_id: str,
        request: CompactSessionRequest,
    ) -> CompactSessionResponse:
        session_row = await self._require_session(session_id)
        await self._assert_no_active_run(session_id)
        harness_id = _as_harness_id(session_row.harness_id)

        records = await self._journal.read_active_records(session_id)
        item_records = [rec for rec in records if isinstance(rec, ItemRecordV4)]
        estimated_tokens = self._estimate_records_tokens(item_records)
        tokens_before = max(int(session_row.context_tokens or 0), estimated_tokens)

        if not item_records:
            return CompactSessionResponse(
                session_id=session_id,
                harness_id=harness_id,
                compacted=False,
                tokens_before=tokens_before,
                tokens_after=tokens_before,
                saved_tokens=0,
                checkpoint_node_id=None,
                summary_preview="",
                revision=session_row.revision,
            )

        summary = self._build_compaction_summary(
            session_id,
            item_records,
            instructions=request.instructions,
        )
        first_kept_node_id = item_records[-1].node_id
        checkpoint = CheckpointV4(
            summary=summary,
            first_kept_node_id=first_kept_node_id,
            tokens_before=tokens_before,
        )
        checkpoint_entry = await self._journal.append_compaction(session_id, checkpoint)

        kept_tail_tokens = self._estimate_records_tokens(item_records[-1:])
        summary_tokens = max(1, (len(summary) + 3) // 4)
        tokens_after = min(tokens_before, summary_tokens + kept_tail_tokens)
        saved_tokens = max(0, tokens_before - tokens_after)

        async with self._db.uow() as uow:
            live = await uow.session.get(SessionRow, session_id)
            if live is None:
                raise ResourceNotFoundError(entity="session", entity_id=session_id)
            live.context_prev_tokens = tokens_before
            live.context_tokens = tokens_after
            live.revision += 1
            live.updated_at = self._db.now()
            await uow.session.flush()
            uow.track(
                "session",
                "updated",
                session_id,
                scope={"bot_id": live.bot_id, "session_id": session_id},
                revision=live.revision,
                patch={
                    "context_tokens": tokens_after,
                    "context_prev_tokens": tokens_before,
                    "checkpoint_node_id": checkpoint_entry.node_id,
                },
            )
            new_revision = live.revision

        logger.info(
            "Compacted session_id={} harness={} tokens_before={} tokens_after={} saved={} checkpoint={}",
            session_id,
            harness_id,
            tokens_before,
            tokens_after,
            saved_tokens,
            checkpoint_entry.node_id,
        )
        return CompactSessionResponse(
            session_id=session_id,
            harness_id=harness_id,
            compacted=True,
            tokens_before=tokens_before,
            tokens_after=tokens_after,
            saved_tokens=saved_tokens,
            checkpoint_node_id=checkpoint_entry.node_id,
            summary_preview=summary[:280],
            revision=new_revision,
        )

    @staticmethod
    def _estimate_records_tokens(records: Sequence[ItemRecordV4]) -> int:
        total_chars = sum(len(rec.model_dump_json()) for rec in records)
        return max(0, (total_chars + 3) // 4)

    @staticmethod
    def _build_compaction_summary(
        session_id: str,
        records: Sequence[ItemRecordV4],
        *,
        instructions: str | None,
    ) -> str:
        handoff_text = compile_handoff_pack(records, strategy="latest_status", source_session_id=session_id)
        if instructions and instructions.strip():
            return f"Compaction focus: {instructions.strip()}\n\n{handoff_text}".strip()
        return handoff_text.strip() or f"Compacted {len(records)} conversation records."

    # ==================== Internal Helpers ====================

    async def _revert_workspace_for_rewind(
        self,
        session_row: SessionRow,
        target_node: SessionNodeRow,
    ) -> str | None:
        if target_node.git_checkpoint_ref is None:
            raise SessionOperationError(
                "GIT_CHECKPOINT_MISSING",
                f"Node '{target_node.node_id}' has no recorded git checkpoint to revert files.",
                http_status=400,
            )
        if session_row.worktree_id is None or self._git_checkpoint is None:
            raise SessionOperationError(
                "GIT_CHECKPOINT_MISSING",
                "File rollback requires a worktree-bound session with GitCheckpointPort configured.",
                http_status=400,
            )
        worktree = await self._worktree_repo.get(session_row.worktree_id)
        if worktree is None:
            raise ResourceNotFoundError(entity="worktree", entity_id=session_row.worktree_id)
        pre_rewind_ref = await self._git_checkpoint.create_checkpoint(
            worktree.path,
            label=f"pre-rewind:{session_row.id}:{target_node.node_id}",
        )
        await self._git_checkpoint.restore_checkpoint(worktree.path, target_node.git_checkpoint_ref)
        return pre_rewind_ref

    async def _init_handoff_session(
        self,
        *,
        source: SessionRow,
        target: SessionRow,
        fork_point: str | None,
        strategy: Literal["latest_status", "recent_turns", "full_transcript"],
        cwd: str,
        agent: str,
        model: str,
    ) -> tuple[str, int]:
        await self._journal.init_session(
            target.id,
            cwd=cwd,
            agent=agent,
            model=model,
            parent_session_id=source.id,
            forked_from_node_id=fork_point,
        )
        source_index = await self._journal.store.get_index(source.id)
        chain_entries = source_index.chain_to(fork_point)
        source_records = await self._journal.store.read_nodes(
            source.id,
            [entry.node_id for entry in chain_entries],
        )
        summary = compile_handoff_pack(
            source_records,
            strategy=strategy,
            source_session_id=source.id,
            forked_at_node_id=fork_point,
        )
        await self._journal.append_notice(
            target.id,
            SystemNoticeData(
                code="handoff.pack",
                text=summary,
                metadata={
                    "source_session_id": source.id,
                    "forked_at_node_id": fork_point,
                    "strategy": strategy,
                },
            ),
        )
        return summary, len(chain_entries)

    async def _resolve_side_chat_prefix_count(
        self,
        main_row: SessionRow,
        side_row: SessionRow,
        side_records: Sequence[SessionRecordV4],
    ) -> int:
        if side_records and _is_handoff_pack_from(side_records[0], main_row.id):
            return 1
        side_index = await self._journal.store.get_index(side_row.id)
        if len(side_index.entries_by_seq) > 1 and side_index.entries_by_seq[1].kind == "system.notice":
            first_rec = (await self._journal.store.read_nodes(side_row.id, [side_index.entries_by_seq[1].node_id]))[0]
            if _is_handoff_pack_from(first_rec, main_row.id):
                return 0
        if side_row.forked_at_node_id is None:
            return 0
        main_index = await self._journal.store.get_index(main_row.id)
        return len(main_index.chain_to(side_row.forked_at_node_id))

    async def _archive_side_chat_if_open(self, side_session_id: str) -> None:
        now = self._db.now()
        async with self._db.uow() as uow:
            live_side = await uow.session.get(SessionRow, side_session_id)
            if live_side is None or live_side.archived_at is not None:
                return
            live_side.archived_at = now
            live_side.revision += 1
            live_side.updated_at = now
            await uow.session.flush()
            uow.track(
                "session",
                "updated",
                live_side.id,
                scope={
                    "bot_id": live_side.bot_id,
                    "project_id": live_side.project_id,
                    "worktree_id": live_side.worktree_id,
                    "session_id": live_side.id,
                },
                revision=live_side.revision,
                patch={"archived_at": now},
            )

    async def _bulk_index_forked_nodes(
        self,
        session_id: str,
        entries: Sequence[NodeIndexEntry],
        active_ids: frozenset[str],
        active_head_node_id: str | None,
    ) -> None:
        now = self._db.now()
        max_seq = max((entry.seq for entry in entries), default=0)
        async with self._db.uow() as uow:
            for entry in entries:
                uow.session.add(
                    self._node_row_from_entry(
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

    async def _validate_scope(
        self,
        *,
        session_kind: SessionKind,
        bot_id: str,
        project_id: str | None,
        worktree_id: str | None,
    ) -> tuple[str | None, WorktreeRow | None]:
        if session_kind == "home":
            if project_id is not None or worktree_id is not None:
                raise SessionOperationError(
                    "INVALID_SESSION_SCOPE",
                    "Home session must not bind a project_id or worktree_id.",
                    http_status=400,
                )
            existing_home = await self._session_repo.get_home_for_bot(bot_id)
            if existing_home is not None:
                raise SessionOperationError(
                    "HOME_SESSION_EXISTS",
                    f"Bot '{bot_id}' already has an active home session '{existing_home.id}'.",
                    http_status=409,
                )
            return None, None

        resolved_project_id = project_id
        worktree: WorktreeRow | None = None
        if worktree_id is not None:
            worktree = await self._worktree_repo.get(worktree_id)
            if worktree is None:
                raise ResourceNotFoundError(entity="worktree", entity_id=worktree_id)
            if resolved_project_id is not None and worktree.project_id != resolved_project_id:
                raise SessionOperationError(
                    "INVALID_SESSION_SCOPE",
                    f"Worktree '{worktree_id}' does not belong to project '{resolved_project_id}'.",
                    http_status=400,
                )
            resolved_project_id = worktree.project_id

        if resolved_project_id is not None:
            project = await self._project_repo.get(resolved_project_id)
            if project is None:
                raise ResourceNotFoundError(entity="project", entity_id=resolved_project_id)
        return resolved_project_id, worktree

    async def _assert_no_active_run(self, session_id: str) -> None:
        if self._scheduler.active_run_id(session_id) is not None:
            raise RunActiveError(f"Session '{session_id}' has an active run.")
        active_row = await self._run_repo.get_active_for_session(session_id)
        if active_row is not None:
            raise RunActiveError(f"Session '{session_id}' has an active run '{active_row.id}'.")

    async def _require_session(self, session_id: str) -> SessionRow:
        row = await self._session_repo.get(session_id)
        if row is None:
            raise ResourceNotFoundError(entity="session", entity_id=session_id)
        return row

    async def _require_bot(self, bot_id: str) -> BotRow:
        row = await self._bot_repo.get(bot_id)
        if row is None:
            raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
        return row

    async def _hydrate_one(self, row: SessionRow) -> SessionResponse:
        hydrated = await hydrate_sessions(self._db, (row,))
        return hydrated[0]

    @staticmethod
    def _default_fork_title(source: SessionRow, mode: str) -> str:
        base = source.title.strip() or source.id
        if mode == "btw":
            return f"btw: {base}"[:200]
        if mode == "handoff":
            return f"Handoff: {base}"[:200]
        return f"Branch: {base}"[:200]

    @staticmethod
    def _node_row_from_entry(
        session_id: str,
        entry: NodeIndexEntry,
        *,
        is_on_active_branch: bool,
        now: str,
    ) -> SessionNodeRow:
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


__all__ = ["SessionManager"]
