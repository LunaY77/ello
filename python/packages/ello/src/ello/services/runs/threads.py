# pyright: strict
"""同会话跨 Harness 原生线程映射、增量/LCA/全量交接规划与切换提交引擎。"""

from __future__ import annotations

from collections.abc import Sequence

from ello.core.database import Database, UnitOfWork
from ello.core.logging import log
from ello.models import SessionHarnessThreadRow, SessionRow
from ello.services.sessions.node_repository import SessionHarnessThreadRepository
from ello.services.sessions.repository import SessionRepository
from ello_agent.messages import (
    AssistantMessageItem,
    FunctionCallItem,
    FunctionCallOutputItem,
    ReasoningItem,
    UserMessageItem,
    content_text,
)
from ello_agent.session import (
    ItemRecordV4,
    SessionDagIndex,
    SessionRecordV4,
    SystemNoticeData,
    SystemNoticeRecordV4,
)

from .journal import SessionJournal
from .ports import HarnessRunnerPort
from .state import HarnessSwitchPlan, as_harness_id


def _truncate_text(text: str, limit: int) -> str:
    """截断过长摘要片段并附加省略号。"""
    cleaned = text.strip()
    if len(cleaned) <= limit:
        return cleaned
    return f"{cleaned[: limit - 1].rstrip()}…"


def _project_item_turn(record: ItemRecordV4) -> tuple[str, str] | None:
    """将单条消息记录投影为跨厂商可移植角色文本对，严格剥离 `ReasoningItem`。"""
    item = record.data.item
    if isinstance(item, ReasoningItem):
        return None
    if isinstance(item, UserMessageItem):
        text = content_text(item.content).strip()
        return ("user", text) if text else None
    if isinstance(item, AssistantMessageItem):
        text = content_text(item.content).strip()
        return ("assistant", text) if text else None
    if isinstance(item, FunctionCallItem):
        return ("tool_call", f"{item.name}({_truncate_text(item.arguments, 160)})")
    if isinstance(item, FunctionCallOutputItem):
        return ("tool_result", _truncate_text(content_text(item.output), 200))
    return None


def project_portable_turns(records: Sequence[SessionRecordV4]) -> list[tuple[str, str]]:
    """投影跨 Harness 可移植对话轮次，严格剥离厂商私有 `ReasoningItem` 与加密思维块。"""
    turns: list[tuple[str, str]] = []
    for record in records:
        if isinstance(record, ItemRecordV4):
            projected = _project_item_turn(record)
            if projected is not None:
                turns.append(projected)
        elif (
            isinstance(record, SystemNoticeRecordV4)
            and record.data.code != "harness.epoch"
            and record.data.text.strip()
        ):
            turns.append(("notice", record.data.text.strip()))
    return turns


def strip_current_run_tail(
    records: Sequence[SessionRecordV4],
    current_run_id: str | None,
) -> list[SessionRecordV4]:
    """剔除属于当前尚未开跑的 `current_run_id` 的尾部记录，仅保留历史前缀。"""
    trimmed = list(records)
    if current_run_id is None:
        return trimmed
    while trimmed and trimmed[-1].run_id == current_run_id:
        trimmed.pop()
    return trimmed


def find_lca_index(
    index: SessionDagIndex,
    anchor_node_id: str,
    pre_turn_records: Sequence[SessionRecordV4],
) -> int | None:
    """在 `pre_turn_records` 中定位 `anchor_node_id` 祖先链的最近共同祖先索引。"""
    if anchor_node_id not in index.nodes_by_id:
        return None
    anchor_chain_ids = {entry.node_id for entry in index.chain_to(anchor_node_id)}
    for idx in range(len(pre_turn_records) - 1, -1, -1):
        if pre_turn_records[idx].node_id in anchor_chain_ids:
            return idx
    return None


def render_delta_handoff_context(
    *,
    previous_harness: str,
    next_harness: str,
    anchor_node_id: str,
    head_node_id: str | None,
    records: Sequence[SessionRecordV4],
    from_lca: bool = False,
) -> str:
    """渲染复用原生线程时的增量同步交接上下文。"""
    turns = project_portable_turns(records)
    mode = "delta_lca" if from_lca else "delta"
    header = [
        f"## Harness Delta Sync ({mode})",
        f"- Switched from `{previous_harness}` back to `{next_harness}` (reusing native thread).",
        f"- Synced anchor: `{anchor_node_id}` -> `{head_node_id or 'none'}`",
        f"- Delta turns projected: {len(turns)}",
    ]
    if not turns:
        return "\n".join([*header, "- Status: No intermediate dialogue turns occurred since last sync."])
    body = [f"### [{role}]\n{text}" for role, text in turns]
    return "\n\n".join(["\n".join(header), *body])


def render_full_handoff_context(
    *,
    previous_harness: str,
    next_harness: str,
    head_node_id: str | None,
    records: Sequence[SessionRecordV4],
    reason: str,
) -> str:
    """渲染新建目标 Harness 线程时的全量可移植交接上下文。"""
    turns = project_portable_turns(records)
    header = [
        "## Harness Handoff Context (full)",
        f"- Switched from `{previous_harness}` to `{next_harness}` ({reason}).",
        f"- Head node: `{head_node_id or 'none'}`",
        f"- Portable turns projected: {len(turns)}",
    ]
    if not turns:
        return "\n".join([*header, "- Status: No prior dialogue turns recorded."])
    body = [f"### [{role}]\n{text}" for role, text in turns]
    return "\n\n".join(["\n".join(header), *body])


async def upsert_thread_in_uow(
    uow: UnitOfWork,
    *,
    session_id: str,
    harness_id: str,
    native_ref: str,
    synced_up_to_node_id: str | None,
    now: str,
) -> None:
    """在既有写事务内原子维护 `(session_id, harness_id)` 的原生线程引用与同步水位。"""
    cleaned_ref = native_ref.strip()
    cleaned_harness = harness_id.strip()
    if not cleaned_ref or not cleaned_harness:
        return
    existing = await uow.session.get(SessionHarnessThreadRow, (session_id, cleaned_harness))
    if existing is not None:
        existing.native_ref = cleaned_ref
        existing.synced_up_to_node_id = synced_up_to_node_id
        existing.updated_at = now
    else:
        uow.session.add(
            SessionHarnessThreadRow(
                session_id=session_id,
                harness_id=cleaned_harness,
                native_ref=cleaned_ref,
                synced_up_to_node_id=synced_up_to_node_id,
                updated_at=now,
            )
        )
    await uow.session.flush()


class HarnessThreadManager:
    """协调同会话跨 Harness 切换时的原生线程保存、增量/LCA/全量交接计算与状态提交。"""

    def __init__(
        self,
        *,
        db: Database,
        journal: SessionJournal,
        runner: HarnessRunnerPort,
        session_repo: SessionRepository,
        thread_repo: SessionHarnessThreadRepository,
    ) -> None:
        self._db = db
        self._journal = journal
        self._runner = runner
        self._session_repo = session_repo
        self._thread_repo = thread_repo

    async def apply_pending_harness_switch(
        self,
        session_row: SessionRow,
        *,
        current_run_id: str | None = None,
    ) -> tuple[SessionRow, str | None]:
        """在下一轮启动前原子消费 `pending_harness_switch` 并返回最新会话行与交接上下文。"""
        for _ in range(2):
            current = await self._session_repo.get(session_row.id)
            if current is None or not current.pending_harness_switch:
                return (current or session_row), None
            previous_harness = current.harness_id
            target_harness = current.pending_harness_switch
            if target_harness == previous_harness:
                return await self._clear_noop_harness_switch(current), None

            active_records = await self._journal.read_active_records(current.id)
            pre_turn_records = strip_current_run_tail(active_records, current_run_id)
            target_thread = await self._thread_repo.get(current.id, target_harness)
            plan = await self._resolve_harness_switch_plan(
                session_id=current.id,
                previous_harness=previous_harness,
                next_harness=target_harness,
                pre_turn_records=pre_turn_records,
                target_thread=target_thread,
            )
            committed, updated = await self._commit_harness_switch_in_uow(
                session_id=current.id,
                previous_harness=previous_harness,
                target_harness=target_harness,
                plan=plan,
            )
            if not committed or updated is None:
                if updated is not None and not updated.pending_harness_switch:
                    return updated, None
                continue
            await self._journal.append_notice(
                session_row.id,
                SystemNoticeData(
                    code="harness.epoch",
                    text=f"Switched harness from {previous_harness} to {target_harness} for new turn.",
                    metadata={
                        "from_harness": previous_harness,
                        "to_harness": target_harness,
                        "sync_mode": plan.sync_mode,
                        "reused_native_ref": plan.reused_native_ref,
                    },
                ),
            )
            log.info(
                "同会话 Harness 切换完成",
                event_name="run_harness_switched",
                session_id=session_row.id,
                from_harness=previous_harness,
                to_harness=target_harness,
                sync_mode=plan.sync_mode,
                reused_native_ref=plan.reused_native_ref,
            )
            return updated, plan.handoff_context

        latest = await self._session_repo.get(session_row.id)
        return (latest or session_row), None

    async def _commit_harness_switch_in_uow(
        self,
        *,
        session_id: str,
        previous_harness: str,
        target_harness: str,
        plan: HarnessSwitchPlan,
    ) -> tuple[bool, SessionRow | None]:
        """在单次写事务中保存旧 Harness 线程水位并切换 `sessions.harness_id`。"""
        now = self._db.now()
        async with self._db.uow() as uow:
            live = await uow.session.get(SessionRow, session_id)
            if live is None or not live.pending_harness_switch:
                return False, live
            if live.harness_id != previous_harness or live.pending_harness_switch != target_harness:
                return False, live
            if live.harness_ref and live.harness_ref.strip() and not live.harness_ref_stale:
                await upsert_thread_in_uow(
                    uow,
                    session_id=live.id,
                    harness_id=previous_harness,
                    native_ref=live.harness_ref,
                    synced_up_to_node_id=plan.outgoing_head_node_id,
                    now=now,
                )
            live.harness_id = target_harness
            live.harness_ref = plan.native_ref
            live.harness_ref_stale = 0
            live.pending_harness_switch = None
            live.revision += 1
            live.updated_at = now
            await uow.session.flush()
            uow.track(
                "session",
                "updated",
                live.id,
                scope={
                    "bot_id": live.bot_id,
                    "project_id": live.project_id,
                    "worktree_id": live.worktree_id,
                    "session_id": live.id,
                },
                revision=live.revision,
                patch={
                    "harness_id": target_harness,
                    "harness_ref": plan.native_ref,
                    "pending_harness_switch": None,
                },
            )
            return True, live

    async def _clear_noop_harness_switch(self, current: SessionRow) -> SessionRow:
        """当目标 Harness 与当前一致时，幂等清空冗余的 `pending_harness_switch` 标记。"""
        now = self._db.now()
        async with self._db.uow() as uow:
            live = await uow.session.get(SessionRow, current.id)
            if live is None:
                return current
            live.pending_harness_switch = None
            live.revision += 1
            live.updated_at = now
            await uow.session.flush()
            uow.track(
                "session",
                "updated",
                live.id,
                scope={
                    "bot_id": live.bot_id,
                    "project_id": live.project_id,
                    "worktree_id": live.worktree_id,
                    "session_id": live.id,
                },
                revision=live.revision,
                patch={"pending_harness_switch": None},
            )
            return live

    async def _resolve_harness_switch_plan(
        self,
        *,
        session_id: str,
        previous_harness: str,
        next_harness: str,
        pre_turn_records: Sequence[SessionRecordV4],
        target_thread: SessionHarnessThreadRow | None,
    ) -> HarnessSwitchPlan:
        """依据目标 Harness 既有线程水位与活跃 DAG 链选择增量、LCA 或全量交接策略。"""
        head_node_id = pre_turn_records[-1].node_id if pre_turn_records else None
        if target_thread is None or not target_thread.native_ref.strip():
            context = render_full_handoff_context(
                previous_harness=previous_harness,
                next_harness=next_harness,
                head_node_id=head_node_id,
                records=pre_turn_records,
                reason="no prior native thread",
            )
            return HarnessSwitchPlan(
                next_harness=next_harness,
                native_ref=None,
                handoff_context=context,
                sync_mode="full_new",
                outgoing_head_node_id=head_node_id,
                reused_native_ref=False,
            )

        anchor_id = target_thread.synced_up_to_node_id
        anchor_idx = (
            next((idx for idx, rec in enumerate(pre_turn_records) if rec.node_id == anchor_id), None)
            if anchor_id is not None
            else None
        )
        if anchor_id is not None and anchor_idx is not None:
            context = render_delta_handoff_context(
                previous_harness=previous_harness,
                next_harness=next_harness,
                anchor_node_id=anchor_id,
                head_node_id=head_node_id,
                records=pre_turn_records[anchor_idx + 1 :],
                from_lca=False,
            )
            return HarnessSwitchPlan(
                next_harness=next_harness,
                native_ref=target_thread.native_ref,
                handoff_context=context,
                sync_mode="delta",
                outgoing_head_node_id=head_node_id,
                reused_native_ref=True,
            )

        dag_index = await self._journal.store.get_index(session_id)
        lca_idx = find_lca_index(dag_index, anchor_id, pre_turn_records) if anchor_id is not None else None
        lca_node_id = pre_turn_records[lca_idx].node_id if lca_idx is not None else None
        caps = self._runner.capabilities(as_harness_id(next_harness))

        if caps.native_rewind_any_node and lca_idx is not None and lca_node_id is not None:
            log.warning(
                "Harness 同步基准不在活跃链，回退至最近共同祖先增量投影",
                event_name="run_harness_sync_lca_fallback",
                session_id=session_id,
                harness_id=next_harness,
                anchor_node_id=anchor_id,
                lca_node_id=lca_node_id,
            )
            context = render_delta_handoff_context(
                previous_harness=previous_harness,
                next_harness=next_harness,
                anchor_node_id=lca_node_id,
                head_node_id=head_node_id,
                records=pre_turn_records[lca_idx + 1 :],
                from_lca=True,
            )
            return HarnessSwitchPlan(
                next_harness=next_harness,
                native_ref=target_thread.native_ref,
                handoff_context=context,
                sync_mode="delta_lca",
                outgoing_head_node_id=head_node_id,
                reused_native_ref=True,
                lca_node_id=lca_node_id,
            )

        log.warning(
            "Harness 同步基准被 Rewind 截断，安全回退为全量交接包",
            event_name="run_harness_sync_full_fallback",
            session_id=session_id,
            harness_id=next_harness,
            anchor_node_id=anchor_id,
            lca_node_id=lca_node_id,
        )
        context = render_full_handoff_context(
            previous_harness=previous_harness,
            next_harness=next_harness,
            head_node_id=head_node_id,
            records=pre_turn_records,
            reason="synced anchor truncated by rewind; falling back to full handoff",
        )
        return HarnessSwitchPlan(
            next_harness=next_harness,
            native_ref=None,
            handoff_context=context,
            sync_mode="full_rewind_fallback",
            outgoing_head_node_id=head_node_id,
            reused_native_ref=False,
            lca_node_id=lca_node_id,
        )


__all__ = [
    "HarnessThreadManager",
    "find_lca_index",
    "project_portable_turns",
    "render_delta_handoff_context",
    "render_full_handoff_context",
    "strip_current_run_tail",
    "upsert_thread_in_uow",
]
