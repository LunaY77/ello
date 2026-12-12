# pyright: strict
"""统一 `SessionManager` 控制面服务门面：CRUD、游标分页、O(k) pread 及入站/回退/移交委托。"""

from __future__ import annotations

from collections.abc import Awaitable, Callable
from typing import TYPE_CHECKING

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError, RevisionConflictError, RunActiveError
from ello.core.logging import log
from ello.models import BotRow, ProjectRow, SessionRow, WorktreeRow
from ello.models.enums import SessionKind
from ello.services.bots.errors import BotArchivedError
from ello.services.bots.repository import BotRepository
from ello.services.inbox.repository import InboxRepository
from ello.services.runs.errors import SessionOperationError
from ello.services.runs.repository import RunRepository

from .bot_offers import BotOfferService, ResolveBotOfferRequest, ResolveBotOfferResponse
from .handover import SessionHandoverService
from .idempotency import IdempotencyGuard
from .ingress import SessionIngressService, as_harness_id
from .models import (
    CompactSessionRequest,
    CompactSessionResponse,
    ForkRequest,
    ForkResponse,
    HandoverRequest,
    HandoverResponse,
    HomeSessionResetRequest,
    HomeSessionResetResponse,
    MergeSideChatRequest,
    MergeSideChatResponse,
    MessageIngressRequest,
    MessageIngressResponse,
    PromoteSessionRequest,
    QueueItemPatchRequest,
    QueueItemResponse,
    QueueListResponse,
    RecordBranchMode,
    RestoreRequest,
    RestoreResponse,
    ResumeSessionRequest,
    ResumeSessionResponse,
    RewindRequest,
    RewindResponse,
    SessionBranchesResponse,
    SessionCreateRequest,
    SessionListResponse,
    SessionPatchRequest,
    SessionRecordsResponse,
    SessionResponse,
    StopSessionResponse,
)
from .node_repository import SessionNodeRepository
from .presenter import (
    build_record_items,
    decode_seq_cursor,
    decode_session_cursor,
    encode_seq_cursor,
    encode_session_cursor,
    hydrate_sessions,
)
from .repository import UNSET, SessionRepository, SessionRewindRepository, Unset
from .rewind import SessionRewindService

if TYPE_CHECKING:
    from ello.services.inbox.service import InboxService
    from ello.services.realtime.hub import RealtimeHub
    from ello.services.runs.journal import SessionJournal
    from ello.services.runs.ports import GitCheckpointPort, HarnessRunnerPort
    from ello.services.runs.scheduler import RunScheduler

_MAX_PAGE_LIMIT = 200
_DEFAULT_PAGE_LIMIT = 50


def _clamp_limit(limit: int) -> int:
    """校验分页条数位于 `[1, 200]` 合法区间。"""
    if limit < 1 or limit > _MAX_PAGE_LIMIT:
        raise SessionOperationError(
            "INVALID_LIMIT",
            f"Pagination limit must be between 1 and {_MAX_PAGE_LIMIT}, got {limit}.",
            http_status=400,
        )
    return limit


class SessionManager:
    """统一会话控制面服务门面，按职责编排 CRUD、入站、Rewind/Restore 与 Fork/Handover。"""

    def __init__(
        self,
        *,
        db: Database,
        journal: SessionJournal,
        scheduler: RunScheduler,
        runner: HarnessRunnerPort,
        git_checkpoint: GitCheckpointPort | None = None,
        inbox_service: InboxService | None = None,
        realtime: RealtimeHub | None = None,
        on_session_closed: Callable[[str, str], Awaitable[object]] | None = None,
    ) -> None:
        self._db = db
        self._journal = journal
        self._scheduler = scheduler
        self._on_session_closed = on_session_closed
        self._bot_offers = BotOfferService(db=db, journal=journal, realtime=realtime)
        self._session_repo = SessionRepository(db)
        self._node_repo = SessionNodeRepository(db)
        self._rewind_repo = SessionRewindRepository(db)
        self._bot_repo = BotRepository(db)
        self._run_repo = RunRepository(db)
        self._inbox_repo = InboxRepository(db)
        self._inbox_service = inbox_service
        self._idempotency = IdempotencyGuard(db)

        self._ingress = SessionIngressService(
            db=db,
            journal=journal,
            scheduler=scheduler,
            node_repo=self._node_repo,
            bot_repo=self._bot_repo,
            idempotency=self._idempotency,
            require_session=self._require_session,
            assert_no_active_run=self._assert_no_active_run,
        )
        self._rewind = SessionRewindService(
            db=db,
            journal=journal,
            scheduler=scheduler,
            runner=runner,
            session_repo=self._session_repo,
            node_repo=self._node_repo,
            rewind_repo=self._rewind_repo,
            require_session=self._require_session,
            assert_no_active_run=self._assert_no_active_run,
            git_checkpoint=git_checkpoint,
            inbox_service=inbox_service,
        )
        self._handover = SessionHandoverService(
            db=db,
            journal=journal,
            scheduler=scheduler,
            session_repo=self._session_repo,
            node_repo=self._node_repo,
            require_session=self._require_session,
            require_bot=self._require_bot,
            hydrate_one=self._hydrate_one,
            get_session=self.get_session,
        )

    # ==================== 1. Unified Session CRUD & Cursor Pagination ====================

    async def create_session(
        self,
        request: SessionCreateRequest,
        *,
        idempotency_key: str | None = None,
    ) -> SessionResponse:
        """创建统一会话并初始化 DAG JSONL v4 文件（支持 `Idempotency-Key` 幂等去重）。"""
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
        """执行会话创建、作用域校验与 `.v4.jsonl` 头记录落盘。"""
        bot = await self._require_bot(request.bot_id)
        project_id, worktree = await self._validate_scope(
            session_kind=request.session_kind,
            bot_id=bot.id,
            project_id=request.project_id,
            worktree_id=request.worktree_id,
        )
        harness_id = request.harness_id or as_harness_id(bot.default_harness_id)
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
            agent=bot.name,
            model=effective_model,
        )
        log.info(
            "创建统一会话",
            event_name="session_created",
            session_id=session_row.id,
            session_kind=session_row.session_kind,
            bot_id=bot.id,
            harness_id=harness_id,
        )
        return await self._hydrate_one(session_row)

    async def get_session(self, session_id: str) -> SessionResponse:
        """读取单个统一 Session 资源（含精确 Context 水位、`last_suggestion` 与外部 CLI 接力命令）。"""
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
        include_home: bool = True,
        unread_only: bool = False,
        q: str | None = None,
        cursor: str | None = None,
        limit: int = _DEFAULT_PAGE_LIMIT,
    ) -> SessionListResponse:
        """多维过滤与严格键集游标分页列举统一会话。"""
        page_limit = _clamp_limit(limit)
        decoded_cursor = decode_session_cursor(cursor)
        rows = await self._session_repo.list_page(
            bot_id=bot_id,
            project_id=project_id,
            worktree_id=worktree_id,
            session_kind=session_kind,
            include_ephemeral=include_ephemeral,
            include_archived=include_archived,
            include_home=include_home,
            unread_only=unread_only,
            q=q,
            cursor=decoded_cursor,
            limit=page_limit,
        )
        has_more = len(rows) > page_limit
        page_rows = rows[:page_limit]
        next_cursor = (
            encode_session_cursor(page_rows[-1].pinned, page_rows[-1].updated_at, page_rows[-1].id)
            if has_more and page_rows
            else None
        )
        hydrated = await hydrate_sessions(self._db, page_rows)
        return SessionListResponse(items=tuple(hydrated), next_cursor=next_cursor, has_more=has_more)

    async def _resolve_workspace_patch(
        self,
        request: SessionPatchRequest,
        fields: set[str],
    ) -> tuple[str | Unset | None, str | Unset | None]:
        """校验 `PATCH /v1/sessions/{sid}` 传入的 `project_id` / `worktree_id` 一致性并反查所属项目。"""
        next_project: str | Unset | None = request.project_id if "project_id" in fields else UNSET
        next_worktree: str | Unset | None = request.worktree_id if "worktree_id" in fields else UNSET

        if "worktree_id" in fields and request.worktree_id is not None:
            worktree = await self._session_repo.get_worktree(request.worktree_id)
            if worktree is None:
                raise ResourceNotFoundError(entity="worktree", entity_id=request.worktree_id)
            if "project_id" not in fields or request.project_id is None:
                next_project = worktree.project_id
            elif request.project_id != worktree.project_id:
                raise SessionOperationError(
                    "WORKTREE_PROJECT_MISMATCH",
                    f"Worktree '{request.worktree_id}' does not belong to project '{request.project_id}'.",
                    http_status=400,
                )
        elif "project_id" in fields and request.project_id is None and "worktree_id" not in fields:
            next_worktree = None

        if isinstance(next_project, str):
            async with self._db.read_session() as db_session:
                project = await db_session.get(ProjectRow, next_project)
            if project is None:
                raise ResourceNotFoundError(entity="project", entity_id=next_project)
        return next_project, next_worktree

    async def patch_session(self, session_id: str, request: SessionPatchRequest) -> SessionResponse:
        """单一统一 `PATCH /v1/sessions/{sid}`，支持绑定/切换工作区并强制乐观锁 `expected_revision`（冲突返回 409）。"""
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

        next_project_id, next_worktree_id = await self._resolve_workspace_patch(request, fields)

        updated = await self._session_repo.update(
            session_id,
            expected_revision=request.expected_revision,
            title=request.title if ("title" in fields and request.title is not None) else UNSET,
            project_id=next_project_id,
            worktree_id=next_worktree_id,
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
        if "archived" in fields and request.archived is True and self._on_session_closed is not None:
            await self._on_session_closed(session_id, "session_archived")
        return await self._hydrate_one(updated)

    async def delete_session(self, session_id: str) -> None:
        """删除指定会话（与调度器共用每会话互斥锁，保护 `home` 会话且禁止删除活跃 Run 会话）。"""
        async with self._scheduler.session_lock(session_id):
            existing = await self._require_session(session_id)
            if existing.session_kind == "home":
                raise SessionOperationError(
                    "HOME_SESSION_PROTECTED",
                    "Bot home session cannot be deleted.",
                    http_status=409,
                )
            await self._assert_no_active_run(session_id)
            await self._session_repo.delete(session_id)
        if self._on_session_closed is not None:
            await self._on_session_closed(session_id, "session_deleted")

    # ==================== 2. DAG Records (O(k) pread) ====================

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
        rows, max_changed_int = await self._node_repo.list_records_page(
            session_id,
            active_only=branch == "active",
            after_seq=effective_after,
            before_seq=before_seq,
            limit=page_limit,
        )
        has_more = len(rows) > page_limit
        page_rows = rows[:page_limit]
        records = await self._journal.pread_rows(session_id, page_rows)

        items = build_record_items(session_id, page_rows, records, max_changed_seq=max_changed_int)
        next_cursor = encode_seq_cursor(page_rows[-1].seq) if has_more and page_rows else None
        return SessionRecordsResponse(items=items, next_cursor=next_cursor, has_more=has_more)

    # ==================== 3. Delegated Operations ====================

    async def send_message(
        self,
        session_id: str,
        request: MessageIngressRequest,
        *,
        idempotency_key: str | None = None,
        source_kind: str = "app",
        source_connector_id: str | None = None,
    ) -> MessageIngressResponse:
        """受理消息入站（支持保序段、`reply_to_node_id` 与幂等回放）。"""
        return await self._ingress.send_message(
            session_id,
            request,
            idempotency_key=idempotency_key,
            source_kind=source_kind,
            source_connector_id=source_connector_id,
        )

    async def rewind_session(self, session_id: str, request: RewindRequest) -> RewindResponse:
        """执行双模式非破坏性 Rewind。"""
        return await self._rewind.rewind_session(session_id, request)

    async def restore_session(self, session_id: str, request: RestoreRequest) -> RestoreResponse:
        """执行服务端原子 Restore。"""
        return await self._rewind.restore_session(session_id, request)

    async def fork_session(self, session_id: str, request: ForkRequest) -> ForkResponse:
        """执行会话分叉（`btw` / `handoff` / `branch` / `edit_fork`）。"""
        return await self._handover.fork_session(session_id, request)

    async def list_branches(self, session_id: str) -> SessionBranchesResponse:
        """按 `forked_at_node_id` 聚合返回同源分支摘要列表。"""
        return await self._handover.list_branches(session_id)

    async def resolve_bot_offer(
        self,
        session_id: str,
        offer_id: str,
        request: ResolveBotOfferRequest,
    ) -> ResolveBotOfferResponse:
        """持久化更新对话内 Bot 创建提议状态（`created` / `dismissed` / `pending`）。"""
        return await self._bot_offers.resolve_offer(
            session_id=session_id,
            offer_id=offer_id,
            request=request,
        )

    async def reset_home_session(
        self,
        bot_id: str,
        request: HomeSessionResetRequest,
        *,
        idempotency_key: str | None = None,
    ) -> HomeSessionResetResponse:
        """原子重置指定 Bot 的 Home Chat（持旧会话锁、支持 `Idempotency-Key` 与 `force_stop`）。"""
        response, _replayed = await self._idempotency.execute(
            idem_key=idempotency_key,
            method="POST",
            route=f"/v1/bots/{bot_id}/home-session/reset",
            payload=request.model_dump(mode="json"),
            status_code=200,
            response_model=HomeSessionResetResponse,
            action=lambda: self._reset_home_session_inner(bot_id, request),
        )
        return response

    async def _reset_home_session_inner(
        self,
        bot_id: str,
        request: HomeSessionResetRequest,
    ) -> HomeSessionResetResponse:
        """持旧 Home Chat 会话锁按序清理活跃 Run、排队项、pending inbox 并单 UoW 轮换会话。"""
        bot = await self._require_bot(bot_id)
        if bot.archived_at is not None:
            raise BotArchivedError(
                f"Archived bot '{bot_id}' cannot reset home session.",
                details={"bot_id": bot_id},
            )
        old_home = await self._session_repo.get_home_for_bot(bot_id)
        if old_home is None:
            raise ResourceNotFoundError(entity="home_session", entity_id=bot_id)

        async with self._scheduler.session_lock(old_home.id):
            await self._prepare_home_reset_locked(old_home, request)
            archived_home, new_home = await self._session_repo.rotate_home_session(
                old_home.id,
                bot_id=bot.id,
                harness_id=as_harness_id(bot.default_harness_id),
                title=bot.name,
                expected_revision=request.expected_revision,
            )
            await self._journal.init_session(
                new_home.id,
                cwd=str(self._db.home / "bots" / bot.id / "workspace"),
                agent=bot.name,
                model=bot.default_model or "default",
            )

        log.info(
            "Bot Home Chat 原子重置完成",
            event_name="bot_home_session_reset",
            bot_id=bot.id,
            archived_session_id=archived_home.id,
            new_session_id=new_home.id,
            force_stop=request.force_stop,
        )
        return HomeSessionResetResponse(
            session=await self._hydrate_one(new_home),
            archived_session_id=archived_home.id,
        )

    async def _prepare_home_reset_locked(
        self,
        old_home: SessionRow,
        request: HomeSessionResetRequest,
    ) -> None:
        """在旧 Home 会话锁内校验乐观锁、忙碌态并在 `force_stop=true` 时按序停 Run/清队/忽略 inbox。"""
        live_old = await self._session_repo.get(old_home.id)
        if live_old is None or live_old.archived_at is not None:
            raise RevisionConflictError(
                entity="session",
                entity_id=old_home.id,
                expected_revision=request.expected_revision or old_home.revision,
                current_revision=live_old.revision if live_old is not None else old_home.revision,
                message=f"Home session '{old_home.id}' was modified concurrently.",
            )
        if request.expected_revision is not None and live_old.revision != request.expected_revision:
            raise RevisionConflictError(
                entity="session",
                entity_id=old_home.id,
                expected_revision=request.expected_revision,
                current_revision=live_old.revision,
            )

        active_run_id = self._scheduler.active_run_id(old_home.id)
        if active_run_id is None:
            active_row = await self._run_repo.get_active_for_session(old_home.id)
            active_run_id = active_row.id if active_row is not None else None
        pending_inbox_rows = await self._inbox_repo.list(state="pending", session_id=old_home.id, limit=200)
        pending_inbox_ids = [item.id for item in pending_inbox_rows]

        if (active_run_id is not None or pending_inbox_ids) and not request.force_stop:
            raise SessionOperationError(
                "HOME_SESSION_BUSY",
                f"Home session '{old_home.id}' has an active run or pending inbox items.",
                http_status=409,
                details={
                    "session_id": old_home.id,
                    "active_run_id": active_run_id,
                    "pending_inbox_ids": list(pending_inbox_ids),
                },
            )
        if not request.force_stop:
            return

        if active_run_id is not None:
            await self._scheduler.stop_session_locked(old_home.id, drain_queue_on_exit=False, wait_exit=True)
            remaining_active = self._scheduler.active_run_id(old_home.id)
            if remaining_active is not None:
                raise SessionOperationError(
                    "RUN_STOP_TIMEOUT",
                    f"Active run '{remaining_active}' is still running; refusing to archive home session.",
                    http_status=409,
                    retryable=True,
                    details={"session_id": old_home.id, "run_id": remaining_active},
                )
        await self._scheduler.cancel_pending_queue_locked(old_home.id)
        if self._inbox_service is not None:
            await self._inbox_service.ignore_pending_for_session(
                old_home.id,
                reason="home_session_reset",
                harness=as_harness_id(live_old.harness_id),
            )
            return
        await self._inbox_repo.ignore_pending_for_session(old_home.id, reason="home_session_reset")

    async def promote_session(self, session_id: str, request: PromoteSessionRequest) -> SessionResponse:
        """将 `btw` 旁路无损转正为独立主列表会话。"""
        return await self._handover.promote_session(session_id, request)

    async def merge_side_chat(
        self,
        main_session_id: str,
        side_chat_id: str,
        request: MergeSideChatRequest,
    ) -> MergeSideChatResponse:
        """将 `btw` 旁路结论结构化追加至主会话尾部。"""
        return await self._handover.merge_side_chat(main_session_id, side_chat_id, request)

    async def handover_session(self, session_id: str, request: HandoverRequest) -> HandoverResponse:
        """执行零中断 `Hand to bot` 移交。"""
        return await self._handover.handover_session(session_id, request)

    async def list_queue(self, session_id: str) -> QueueListResponse:
        """列举指定会话当前待处理的 Steer/Queue 消息项。"""
        return await self._ingress.list_queue(session_id)

    async def patch_queue_item(
        self,
        session_id: str,
        queue_item_id: str,
        request: QueueItemPatchRequest,
    ) -> QueueItemResponse:
        """编辑仍在排队中的消息内容或投递模式。"""
        return await self._ingress.patch_queue_item(session_id, queue_item_id, request)

    async def delete_queue_item(self, session_id: str, queue_item_id: str) -> None:
        """取消指定排队消息项。"""
        await self._ingress.delete_queue_item(session_id, queue_item_id)

    async def promote_queue_item(self, session_id: str, queue_item_id: str) -> QueueItemResponse:
        """提前发射指定排队项。"""
        return await self._ingress.promote_queue_item(session_id, queue_item_id)

    async def stop_session(self, session_id: str) -> StopSessionResponse:
        """优雅停止当前活跃 Run。"""
        return await self._ingress.stop_session(session_id)

    async def resume_session(self, session_id: str, request: ResumeSessionRequest) -> ResumeSessionResponse:
        """一键恢复中断或 `MODEL_UNAVAILABLE` 会话。"""
        return await self._ingress.resume_session(session_id, request)

    async def compact_session(
        self,
        session_id: str,
        request: CompactSessionRequest | None = None,
    ) -> CompactSessionResponse:
        """显式手动压缩会话上下文。"""
        return await self._ingress.compact_session(session_id, request)

    # ==================== 4. Shared Internal Guards ====================

    async def _validate_scope(
        self,
        *,
        session_kind: SessionKind,
        bot_id: str,
        project_id: str | None,
        worktree_id: str | None,
    ) -> tuple[str | None, WorktreeRow | None]:
        """校验 `session_kind` 与 Project/Worktree 归属约束。"""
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
            worktree = await self._session_repo.get_worktree(worktree_id)
            if worktree is None:
                raise ResourceNotFoundError(entity="worktree", entity_id=worktree_id)
            if resolved_project_id is not None and worktree.project_id != resolved_project_id:
                raise SessionOperationError(
                    "INVALID_SESSION_SCOPE",
                    f"Worktree '{worktree_id}' does not belong to project '{resolved_project_id}'.",
                    http_status=400,
                )
            resolved_project_id = worktree.project_id

        if resolved_project_id is not None and not await self._session_repo.project_exists(resolved_project_id):
            raise ResourceNotFoundError(entity="project", entity_id=resolved_project_id)
        return resolved_project_id, worktree

    async def _assert_no_active_run(self, session_id: str) -> None:
        """确认目标会话内存与数据库中均不存在未终态 Run。"""
        if self._scheduler.active_run_id(session_id) is not None:
            raise RunActiveError(f"Session '{session_id}' has an active run.")
        active_row = await self._run_repo.get_active_for_session(session_id)
        if active_row is not None:
            raise RunActiveError(f"Session '{session_id}' has an active run '{active_row.id}'.")

    async def _require_session(self, session_id: str) -> SessionRow:
        """查询会话并在不存在时抛出 `ResourceNotFoundError`。"""
        row = await self._session_repo.get(session_id)
        if row is None:
            raise ResourceNotFoundError(entity="session", entity_id=session_id)
        return row

    async def _require_bot(self, bot_id: str) -> BotRow:
        """查询 Bot 并在不存在时抛出 `ResourceNotFoundError`。"""
        row = await self._bot_repo.get(bot_id)
        if row is None:
            raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
        return row

    async def _hydrate_one(self, row: SessionRow) -> SessionResponse:
        """将单条 `SessionRow` 批量水合为完整 `SessionResponse`。"""
        hydrated = await hydrate_sessions(self._db, (row,))
        return hydrated[0]


__all__ = ["SessionManager"]
