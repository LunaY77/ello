# pyright: strict
"""会话分叉（`btw` / `handoff` / `branch`）、`btw` 双出口与零中断 `Hand to bot` 移交服务。"""

from __future__ import annotations

from collections.abc import Awaitable, Callable, Sequence
from itertools import pairwise
from typing import TYPE_CHECKING, Literal, cast

from sqlalchemy import or_, select

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError, RevisionConflictError
from ello.core.logging import log
from ello.models import BotRow, ProjectRow, SessionRow, WorkItemRow, WorktreeRow
from ello.models.enums import (
    ID_PREFIX_SESSION,
    ComputerTarget,
    SessionKind,
    SessionPermissionMode,
    generate_id,
)
from ello.services.runs.errors import SessionOperationError
from ello.services.runs.ports import RunInputItem
from ello_agent.session import SessionRecordV4, SystemNoticeData, SystemNoticeRecordV4

if TYPE_CHECKING:
    from ello.services.runs.journal import SessionJournal
    from ello.services.runs.scheduler import RunScheduler

from .handoff import compile_handoff_pack, compile_side_chat_merge
from .ingress import as_harness_id
from .models import (
    ForkRequest,
    ForkResponse,
    HandoverRequest,
    HandoverResponse,
    MergeSideChatRequest,
    MergeSideChatResponse,
    PromoteSessionRequest,
    SessionBranchesResponse,
    SessionBranchGroup,
    SessionBranchSummary,
    SessionResponse,
)
from .node_repository import SessionNodeRepository
from .repository import UNSET, SessionRepository


def _is_handoff_pack_from(record: SessionRecordV4, main_session_id: str) -> bool:
    """判断记录是否为来自指定主会话的交接摘要节点（兼容旧 `handoff.pack` 与新 `handoff.received`）。"""
    if not isinstance(record, SystemNoticeRecordV4) or record.data.code not in {"handoff.pack", "handoff.received"}:
        return False
    meta = record.data.metadata
    return isinstance(meta, dict) and meta.get("source_session_id") == main_session_id


_ACTIVE_HANDOFF_ITEM_STATUSES = ("needs_you", "in_progress", "waiting", "planned")
_MAX_HANDOFF_ACTIVE_ITEMS = 5


def _build_handover_title(source: SessionRow, source_bot: BotRow, target_bot: BotRow) -> str:
    """生成目标接力会话标题，保留源会话上下文并标明接手 Bot。"""
    base = source.title.strip() or source_bot.name
    return f"{base} → {target_bot.name}"[:200]


def _build_handover_kickoff_text(source_bot_name: str, note: str | None) -> str:
    """构造交接后自动触发目标 Bot 首轮接力 Run 的首条指令。

    - 若用户填写了交接备注，直接以用户备注驱动接力；
    - 若用户留空备注，使用明确的中性接力引导语，促使目标引擎读取 `handoff_context`
      并向用户总结上一会话成果及下一步行动，避免落入空会话。
    """
    cleaned = note.strip() if note else ""
    if cleaned:
        return cleaned
    return (
        f"已接手来自「{source_bot_name}」的移交会话。"
        "请基于交接上下文简明总结上一会话已完成的工作与当前状态，并说明下一步如何继续。"
    )


def _default_fork_title(source: SessionRow, mode: str) -> str:
    """按分叉模式生成默认标题。"""
    base = source.title.strip() or source.id
    if mode == "btw":
        return f"btw: {base}"[:200]
    if mode == "handoff":
        return f"Handoff: {base}"[:200]
    return f"Branch: {base}"[:200]


_MAX_BRANCH_ANCESTOR_HOPS = 64


def _build_branch_group(
    *,
    anchor_node_id: str,
    rows: Sequence[SessionRow],
    current_session_id: str,
    active_branch_session_id: str,
) -> SessionBranchGroup:
    """将同一分叉锚点下的分支行列表转换为 `SessionBranchGroup` 并精确计算 `current_index`。"""
    summaries = tuple(
        SessionBranchSummary(
            session_id=row.id,
            title=row.title,
            forked_from_session_id=row.forked_from_session_id,
            forked_at_node_id=row.forked_at_node_id,
            is_current=(row.id == current_session_id),
            latest_seq=row.latest_seq,
            created_at=row.created_at,
            updated_at=row.updated_at,
        )
        for row in rows
    )
    active_idx = next(
        (idx for idx, item in enumerate(summaries) if item.session_id == active_branch_session_id),
        0,
    )
    return SessionBranchGroup(
        forked_at_node_id=anchor_node_id,
        branches=summaries,
        total=len(summaries),
        current_index=active_idx,
    )


class SessionHandoverService:
    """协调会话分叉、`btw` 转正/回并与零中断 `Hand to bot` 移交。"""

    def __init__(
        self,
        *,
        db: Database,
        journal: SessionJournal,
        scheduler: RunScheduler,
        session_repo: SessionRepository,
        node_repo: SessionNodeRepository,
        require_session: Callable[[str], Awaitable[SessionRow]],
        require_bot: Callable[[str], Awaitable[BotRow]],
        hydrate_one: Callable[[SessionRow], Awaitable[SessionResponse]],
        get_session: Callable[[str], Awaitable[SessionResponse]],
    ) -> None:
        self._db = db
        self._journal = journal
        self._scheduler = scheduler
        self._session_repo = session_repo
        self._node_repo = node_repo
        self._require_session = require_session
        self._require_bot = require_bot
        self._hydrate_one = hydrate_one
        self._get_session = get_session

    async def fork_session(self, session_id: str, request: ForkRequest) -> ForkResponse:
        """分叉会话：`btw` 创建真实临时旁路、`handoff` 结构化交接、`branch`/`edit_fork` 无损分支（持源会话锁）。"""
        async with self._scheduler.session_lock(session_id):
            return await self._fork_session_locked(session_id, request)

    async def _fork_session_locked(self, session_id: str, request: ForkRequest) -> ForkResponse:
        """在源会话锁保护下读取稳定快照并创建分叉会话。"""
        source = await self._require_session(session_id)
        target_bot = await self._require_bot(request.target_bot_id or source.bot_id)
        if request.up_to_node_id is not None:
            fork_node = await self._node_repo.get(request.up_to_node_id)
            if fork_node is None or fork_node.session_id != session_id:
                raise ResourceNotFoundError(entity="session_node", entity_id=request.up_to_node_id)

        target_harness = request.target_harness or as_harness_id(
            target_bot.default_harness_id if request.target_bot_id else source.harness_id
        )
        new_kind: SessionKind = "btw" if request.mode == "btw" else "project"
        is_ephemeral = request.mode == "btw"
        fork_point = request.up_to_node_id if request.up_to_node_id is not None else source.active_head_node_id
        new_title = request.title if request.title is not None else _default_fork_title(source, request.mode)
        new_sid = generate_id(ID_PREFIX_SESSION)

        worktree = await self._session_repo.get_worktree(source.worktree_id) if source.worktree_id else None
        cwd = worktree.path if worktree is not None else str(self._db.home / "bots" / target_bot.id / "workspace")
        effective_model = source.model_override or target_bot.default_model or "default"

        use_handoff = request.mode == "handoff" or (request.mode != "edit_fork" and target_harness != source.harness_id)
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
                agent=target_bot.name,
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
            agent=target_bot.name,
            model=effective_model,
        )
        await self._node_repo.bulk_index_forked_nodes(new_sid, entries, active_ids, fork_res.active_head_node_id)
        refreshed = await self._require_session(new_sid)
        return ForkResponse(
            session=await self._hydrate_one(refreshed),
            forked_from_session_id=source.id,
            forked_at_node_id=fork_res.forked_from_node_id,
            copied_nodes=fork_res.copied_nodes,
            handoff_strategy=None,
            handoff_summary=None,
        )

    async def _resolve_ancestor_lineage(self, current: SessionRow) -> list[SessionRow]:
        """沿 `forked_from_session_id` 有界循环上溯至真正根会话（带环检测），返回 `[root, ..., current]`。"""
        chain: list[SessionRow] = [current]
        visited: set[str] = {current.id}
        cursor = current
        for _ in range(_MAX_BRANCH_ANCESTOR_HOPS):
            parent_id = cursor.forked_from_session_id
            if parent_id is None or parent_id in visited:
                break
            parent = await self._session_repo.get(parent_id)
            if parent is None:
                break
            visited.add(parent.id)
            chain.append(parent)
            cursor = parent
        chain.reverse()
        return chain

    async def list_branches(self, session_id: str) -> SessionBranchesResponse:
        """沿祖先链回溯真正根会话，按当前会话所属分叉锚点精准聚合分支组并计算 `current_index`。"""
        current = await self._require_session(session_id)
        lineage = await self._resolve_ancestor_lineage(current)
        root = lineage[0]

        groups: list[SessionBranchGroup] = []
        seen_anchors: set[tuple[str, str]] = set()

        # 1. 沿 `[root -> ... -> current]` 每跳分叉锚点收集同源兄弟分支（绝不混入祖先无关分叉点）
        for parent_row, child_row in pairwise(lineage):
            anchor_node_id = child_row.forked_at_node_id
            if anchor_node_id is None or (parent_row.id, anchor_node_id) in seen_anchors:
                continue
            seen_anchors.add((parent_row.id, anchor_node_id))
            siblings = [
                row
                for row in await self._session_repo.list_forked_from(parent_row.id)
                if row.forked_at_node_id == anchor_node_id
            ]
            branch_rows: list[SessionRow] = [parent_row, *siblings]
            if all(row.id != child_row.id for row in branch_rows):
                branch_rows.append(child_row)
            groups.append(
                _build_branch_group(
                    anchor_node_id=anchor_node_id,
                    rows=branch_rows,
                    current_session_id=current.id,
                    active_branch_session_id=child_row.id,
                )
            )

        # 2. 追加从当前会话直接分叉出的子分支组（当前会话位于索引 0）
        direct_by_anchor: dict[str, list[SessionRow]] = {}
        for child in await self._session_repo.list_forked_from(current.id):
            if child.forked_at_node_id is None:
                continue
            direct_by_anchor.setdefault(child.forked_at_node_id, []).append(child)
        for anchor_node_id, children in direct_by_anchor.items():
            if (current.id, anchor_node_id) in seen_anchors:
                continue
            seen_anchors.add((current.id, anchor_node_id))
            groups.append(
                _build_branch_group(
                    anchor_node_id=anchor_node_id,
                    rows=[current, *children],
                    current_session_id=current.id,
                    active_branch_session_id=current.id,
                )
            )

        return SessionBranchesResponse(
            session_id=current.id,
            root_session_id=root.id,
            groups=tuple(groups),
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
        log.info(
            "btw 会话无损转正完成",
            event_name="session_btw_promoted",
            session_id=session_id,
            revision=updated.revision,
        )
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
        await self._session_repo.archive_side_chat_if_open(side_row.id)
        log.info(
            "btw 旁路回并主会话完成",
            event_name="session_side_chat_merged",
            main_session_id=main_row.id,
            side_chat_id=side_row.id,
            merged_node_id=merged_entry.node_id,
            turns_merged=turns_merged,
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
            return await self._handover_via_fork(source, target_bot, previous_bot_id, request)

        pending_switch: str | None = None
        if request.harness_policy == "switch_on_next_turn" and target_bot.default_harness_id != source.harness_id:
            pending_switch = target_bot.default_harness_id

        worktree_updated = await self._apply_handover_in_db(
            source.id,
            target_bot_id=target_bot.id,
            pending_switch=pending_switch,
            expected_revision=request.expected_revision,
        )

        notice_text = f"Handed session ownership to {target_bot.name}."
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
                    "to_bot_name": target_bot.name,
                    "harness_policy": request.harness_policy,
                    "pending_harness_switch": pending_switch,
                },
            ),
        )

        instruction_run_id, instruction_qid = await self._submit_handover_instruction(source.id, request.instruction)
        log.info(
            "零中断 Hand to bot 完成",
            event_name="session_handover_completed",
            session_id=source.id,
            from_bot_id=previous_bot_id,
            to_bot_id=target_bot.id,
            harness_policy=request.harness_policy,
            worktree_updated=worktree_updated,
        )
        return HandoverResponse(
            mode=request.harness_policy,
            session=await self._get_session(source.id),
            source_session_id=source.id,
            previous_bot_id=previous_bot_id,
            target_bot_id=target_bot.id,
            worktree_owner_updated=worktree_updated,
            pending_harness_switch=pending_switch,
            instruction_run_id=instruction_run_id,
            instruction_queue_item_id=instruction_qid,
            active_run_interrupted=False,
        )

    async def _handover_via_fork(
        self,
        source: SessionRow,
        target_bot: BotRow,
        previous_bot_id: str,
        request: HandoverRequest,
    ) -> HandoverResponse:
        """统一会话交接主路径：新建目标 Bot 接力会话、转移 Worktree 归属、落盘双向持久化回执并自动启动首轮接力 Run。"""
        if request.expected_revision is not None and source.revision != request.expected_revision:
            raise RevisionConflictError(
                entity="session",
                entity_id=source.id,
                expected_revision=request.expected_revision,
                current_revision=source.revision,
            )

        async with self._scheduler.session_lock(source.id):
            live_source = await self._require_session(source.id)
            source_bot = await self._require_bot(live_source.bot_id)
            project, worktree, active_items = await self._load_handover_context_metadata(live_source)
            fork_point = live_source.active_head_node_id
            target_harness = as_harness_id(target_bot.default_harness_id)
            new_sid = generate_id(ID_PREFIX_SESSION)
            new_title = _build_handover_title(live_source, source_bot, target_bot)
            cwd = worktree.path if worktree is not None else str(self._db.home / "bots" / target_bot.id / "workspace")
            effective_model = target_bot.default_model or "default"
            cleaned_note = request.instruction.strip() if request.instruction and request.instruction.strip() else None

            # 目标会话始终使用目标 Bot 自己的默认引擎与默认模型（model_override=None 避免把源引擎模型串给目标引擎）
            new_row = await self._session_repo.create(
                session_id=new_sid,
                session_kind="project",
                bot_id=target_bot.id,
                harness_id=target_harness,
                project_id=live_source.project_id,
                worktree_id=live_source.worktree_id,
                forked_from_session_id=live_source.id,
                forked_at_node_id=fork_point,
                ephemeral=False,
                title=new_title,
                model_override=None,
                effort_override=live_source.effort_override,
                fast_override=bool(live_source.fast_override) if live_source.fast_override is not None else None,
                permission_mode_override=cast("SessionPermissionMode | None", live_source.permission_mode_override),
                computer_target_override=cast("ComputerTarget | None", live_source.computer_target_override),
                context_window=live_source.context_window,
            )

            worktree_owner_updated = False
            if request.transfer_worktree and live_source.worktree_id is not None:
                worktree_owner_updated = await self._transfer_worktree_owner(live_source.worktree_id, target_bot.id)

            handoff_summary = await self._write_bidirectional_handover_notices(
                source=live_source,
                source_bot=source_bot,
                target=new_row,
                target_bot=target_bot,
                fork_point=fork_point,
                strategy=request.handoff_strategy,
                cwd=cwd,
                model=effective_model,
                project=project,
                worktree=worktree,
                active_items=active_items,
                note=cleaned_note,
            )

        inst_run_id: str | None = None
        inst_qid: str | None = None
        if request.auto_start_run:
            # 无论是否填写备注，均自动触发目标会话首轮接力 Run（不阻断源会话既有运行）
            kickoff_text = _build_handover_kickoff_text(source_bot.name, cleaned_note)
            submitted = await self._scheduler.submit_message(
                new_sid,
                RunInputItem(input_id=generate_id("inp_"), text=kickoff_text),
                delivery_mode="auto",
            )
            inst_run_id = submitted.run_id
            inst_qid = submitted.queue_item_id

        log.info(
            "统一会话交接完成（新建目标 Bot 接力会话 + 双向回执）",
            event_name="session_handover_fork_completed",
            source_session_id=live_source.id,
            target_session_id=new_sid,
            from_bot_id=previous_bot_id,
            to_bot_id=target_bot.id,
            strategy=request.handoff_strategy,
            worktree_owner_updated=worktree_owner_updated,
            auto_start_run=request.auto_start_run,
            instruction_run_id=inst_run_id,
        )
        return HandoverResponse(
            mode="fork_new_session",
            session=await self._get_session(new_sid),
            source_session_id=live_source.id,
            previous_bot_id=previous_bot_id,
            target_bot_id=target_bot.id,
            worktree_owner_updated=worktree_owner_updated,
            pending_harness_switch=None,
            instruction_run_id=inst_run_id,
            instruction_queue_item_id=inst_qid,
            handoff_summary=handoff_summary,
            active_run_interrupted=False,
        )

    async def _load_handover_context_metadata(
        self,
        source: SessionRow,
    ) -> tuple[ProjectRow | None, WorktreeRow | None, list[tuple[str, str, str]]]:
        """读取交接包所需的项目、Worktree 与关联活跃工作项摘要（最多 5 条）。"""
        async with self._db.read_session() as db_session:
            project = await db_session.get(ProjectRow, source.project_id) if source.project_id else None
            worktree = await db_session.get(WorktreeRow, source.worktree_id) if source.worktree_id else None
            conditions = [WorkItemRow.session_id == source.id, WorkItemRow.owner_bot_id == source.bot_id]
            if source.worktree_id is not None:
                conditions.append(WorkItemRow.worktree_id == source.worktree_id)
            stmt = (
                select(WorkItemRow)
                .where(WorkItemRow.status.in_(_ACTIVE_HANDOFF_ITEM_STATUSES), or_(*conditions))
                .order_by(WorkItemRow.updated_at.desc(), WorkItemRow.id.desc())
                .limit(_MAX_HANDOFF_ACTIVE_ITEMS)
            )
            rows = (await db_session.execute(stmt)).scalars().all()
            items = [(row.id, row.status, row.title) for row in rows]
        return project, worktree, items

    async def _transfer_worktree_owner(self, worktree_id: str, target_bot_id: str) -> bool:
        """在独立写事务内同步转移 Worktree 的 `owner_bot_id` 并广播变更事件。"""
        async with self._db.uow() as uow:
            worktree = await uow.session.get(WorktreeRow, worktree_id)
            if worktree is None:
                return False
            if worktree.owner_bot_id == target_bot_id:
                return False
            await self._session_repo.update_worktree_owner_in_tx(
                uow.session,
                worktree.id,
                expected_revision=worktree.revision,
                owner_bot_id=target_bot_id,
            )
            uow.track(
                "worktree",
                "updated",
                worktree.id,
                scope={"project_id": worktree.project_id, "worktree_id": worktree.id},
                revision=worktree.revision + 1,
                patch={"owner_bot_id": target_bot_id},
            )
        return True

    async def _write_bidirectional_handover_notices(
        self,
        *,
        source: SessionRow,
        source_bot: BotRow,
        target: SessionRow,
        target_bot: BotRow,
        fork_point: str | None,
        strategy: Literal["latest_status", "recent_turns", "full_transcript"],
        cwd: str,
        model: str,
        project: ProjectRow | None,
        worktree: WorktreeRow | None,
        active_items: Sequence[tuple[str, str, str]],
        note: str | None,
    ) -> str:
        """初始化目标会话账本并向目标/源会话双向落盘 `handoff.received` 与 `handoff.sent` 持久化回执。"""
        await self._journal.init_session(
            target.id,
            cwd=cwd,
            agent=target_bot.name,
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
            source_bot_name=source_bot.name,
            source_session_title=source.title.strip() or None,
            project_name=project.name if project is not None else None,
            project_root=project.root_path if project is not None else None,
            worktree_branch=worktree.branch if worktree is not None else None,
            worktree_path=worktree.path if worktree is not None else None,
            active_items=active_items,
            note=note,
        )
        source_title = source.title.strip() or source_bot.name
        await self._journal.append_notice(
            target.id,
            SystemNoticeData(
                code="handoff.received",
                text=summary,
                metadata={
                    "source_session_id": source.id,
                    "source_session_title": source_title,
                    "source_bot_id": source_bot.id,
                    "source_bot_name": source_bot.name,
                    "target_session_id": target.id,
                    "target_session_title": target.title,
                    "target_bot_id": target_bot.id,
                    "target_bot_name": target_bot.name,
                    "forked_at_node_id": fork_point,
                    "strategy": strategy,
                    "note": note,
                },
            ),
        )
        sent_text = (
            f"Handed over to {target_bot.name}." if note is None else f"Handed over to {target_bot.name}: {note}"
        )
        await self._journal.append_notice(
            source.id,
            SystemNoticeData(
                code="handoff.sent",
                text=sent_text,
                metadata={
                    "source_session_id": source.id,
                    "source_session_title": source_title,
                    "source_bot_id": source_bot.id,
                    "source_bot_name": source_bot.name,
                    "target_session_id": target.id,
                    "target_session_title": target.title,
                    "target_bot_id": target_bot.id,
                    "target_bot_name": target_bot.name,
                    "forked_at_node_id": fork_point,
                    "strategy": strategy,
                    "note": note,
                },
            ),
        )
        return summary

    async def _apply_handover_in_db(
        self,
        session_id: str,
        *,
        target_bot_id: str,
        pending_switch: str | None,
        expected_revision: int | None,
    ) -> bool:
        """在单一写事务内原子移交会话 `bot_id` 及关联 Worktree 的 `owner_bot_id`。"""
        worktree_updated = False
        async with self._db.uow() as uow:
            live_source = await uow.session.get(SessionRow, session_id)
            if live_source is None:
                raise ResourceNotFoundError(entity="session", entity_id=session_id)
            rev = expected_revision if expected_revision is not None else live_source.revision
            updated_session = await self._session_repo.update(
                session_id,
                expected_revision=rev,
                bot_id=target_bot_id,
                pending_harness_switch=pending_switch,
            )
            if updated_session.worktree_id is not None:
                worktree = await uow.session.get(WorktreeRow, updated_session.worktree_id)
                if worktree is not None:
                    await self._session_repo.update_worktree_owner_in_tx(
                        uow.session,
                        worktree.id,
                        expected_revision=worktree.revision,
                        owner_bot_id=target_bot_id,
                    )
                    uow.track(
                        "worktree",
                        "updated",
                        worktree.id,
                        scope={"project_id": worktree.project_id, "worktree_id": worktree.id},
                        revision=worktree.revision + 1,
                        patch={"owner_bot_id": target_bot_id},
                    )
                    worktree_updated = True
        return worktree_updated

    async def _submit_handover_instruction(
        self,
        session_id: str,
        instruction: str | None,
    ) -> tuple[str | None, str | None]:
        """若有附带移交指令则向目标会话自动投递消息。"""
        if not instruction or not instruction.strip():
            return None, None
        submitted = await self._scheduler.submit_message(
            session_id,
            RunInputItem(input_id=generate_id("inp_"), text=instruction.strip()),
            delivery_mode="auto",
        )
        return submitted.run_id, submitted.queue_item_id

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
        """初始化跨引擎交接会话并追加剥离私有推理块后的 `handoff.pack` 通知。"""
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
        """定位 `btw` 旁路会话继承自主会话的前缀记录数量，仅抽取新增探索轮次。"""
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


__all__ = ["SessionHandoverService"]
