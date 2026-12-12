# pyright: strict
"""会话消息入站（保序 `segments[]` + `Idempotency-Key`）、排队操作、停止、恢复与手动上下文压缩。"""

from __future__ import annotations

import json
from collections.abc import Awaitable, Callable, Sequence
from typing import TYPE_CHECKING, Literal, cast

from pydantic import JsonValue

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.models import RunQueueItemRow, SessionRow
from ello.models.enums import RunStatus, generate_id
from ello.services.bots.repository import BotRepository
from ello.services.realtime.session_bus import HARNESS_IDS, HarnessId
from ello.services.runs.ports import RunInputItem
from ello_agent.session import CheckpointV4, ItemRecordV4

if TYPE_CHECKING:
    from ello.services.runs.journal import SessionJournal
    from ello.services.runs.scheduler import RunScheduler

from .handoff import compile_handoff_pack
from .idempotency import IdempotencyGuard
from .models import (
    CompactSessionRequest,
    CompactSessionResponse,
    MessageIngressRequest,
    MessageIngressResponse,
    QueueItemPatchRequest,
    QueueItemResponse,
    QueueListResponse,
    ResumeSessionRequest,
    ResumeSessionResponse,
    StopSessionResponse,
)
from .node_repository import SessionNodeRepository
from .segments import compile_message_payload


def as_harness_id(raw: str) -> HarnessId:
    """将数据库存储的 `harness_id` 规范化为合法 `HarnessId` 字面量。"""
    if raw in HARNESS_IDS:
        return cast("HarnessId", raw)
    return "native"


def format_queue_item(row: RunQueueItemRow) -> QueueItemResponse:
    """将 `RunQueueItemRow` 解析为对外只读队列项模型（含 `source_kind` 来源标记）。"""
    raw = json.loads(row.payload_json)
    text = ""
    source_kind = "app"
    parts: tuple[dict[str, JsonValue], ...] = ()
    segments: tuple[dict[str, JsonValue], ...] = ()
    if isinstance(raw, dict):
        parsed = RunInputItem.model_validate(raw)
        text = parsed.text
        source_kind = parsed.source_kind or "app"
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
        source_kind=source_kind,
        text=text,
        parts=parts,
        segments=segments,
        position=row.position,
        created_at=row.created_at,
        updated_at=row.updated_at,
    )


def estimate_records_tokens(records: Sequence[ItemRecordV4]) -> int:
    """按 4 字符约等于 1 Token 粗估消息记录集合体积。"""
    total_chars = sum(len(rec.model_dump_json()) for rec in records)
    return max(0, (total_chars + 3) // 4)


def build_compaction_summary(
    session_id: str,
    records: Sequence[ItemRecordV4],
    *,
    instructions: str | None,
) -> str:
    """结合可选用户聚焦指令与结构化交接摘要构造压缩检查点正文。"""
    handoff_text = compile_handoff_pack(records, strategy="latest_status", source_session_id=session_id)
    if instructions and instructions.strip():
        return f"Compaction focus: {instructions.strip()}\n\n{handoff_text}".strip()
    return handoff_text.strip() or f"Compacted {len(records)} conversation records."


class SessionIngressService:
    """处理消息入站、运行中队列操控、停机、恢复与手动上下文压缩。"""

    def __init__(
        self,
        *,
        db: Database,
        journal: SessionJournal,
        scheduler: RunScheduler,
        node_repo: SessionNodeRepository,
        bot_repo: BotRepository,
        idempotency: IdempotencyGuard,
        require_session: Callable[[str], Awaitable[SessionRow]],
        assert_no_active_run: Callable[[str], Awaitable[None]],
    ) -> None:
        self._db = db
        self._journal = journal
        self._scheduler = scheduler
        self._node_repo = node_repo
        self._bot_repo = bot_repo
        self._idempotency = idempotency
        self._require_session = require_session
        self._assert_no_active_run = assert_no_active_run

    async def send_message(
        self,
        session_id: str,
        request: MessageIngressRequest,
        *,
        idempotency_key: str | None = None,
        source_kind: str = "app",
        source_connector_id: str | None = None,
    ) -> MessageIngressResponse:
        """受理消息入站：解析保序 `segments[]` / `parts[]`、`reply_to_node_id` 与 `Idempotency-Key` 去重。"""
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
        """执行未命中幂等缓存的实际入站编译与调度投递。"""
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
            text=compiled.full_text,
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

    async def list_queue(self, session_id: str) -> QueueListResponse:
        """列举指定会话当前待处理的 Steer/Queue 消息项。"""
        rows = await self._scheduler.list_queue(session_id)
        return QueueListResponse(items=tuple(format_queue_item(row) for row in rows))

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
                text=compiled.full_text,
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
        return format_queue_item(updated)

    async def delete_queue_item(self, session_id: str, queue_item_id: str) -> None:
        """取消指定排队消息项。"""
        await self._scheduler.delete_queue_item(session_id, queue_item_id)

    async def promote_queue_item(self, session_id: str, queue_item_id: str) -> QueueItemResponse:
        """提前发射指定排队项（队首提升 + 实时 Steer 尝试）。"""
        promoted = await self._scheduler.promote_queue_item(session_id, queue_item_id)
        return format_queue_item(promoted)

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
        """在会话互斥锁保护下写入压缩检查点并更新精确上下文水位。"""
        session_row = await self._require_session(session_id)
        await self._assert_no_active_run(session_id)
        harness_id = as_harness_id(session_row.harness_id)

        records = await self._journal.read_active_records(session_id)
        item_records = [rec for rec in records if isinstance(rec, ItemRecordV4)]
        estimated_tokens = estimate_records_tokens(item_records)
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

        summary = build_compaction_summary(session_id, item_records, instructions=request.instructions)
        checkpoint = CheckpointV4(
            summary=summary,
            first_kept_node_id=item_records[-1].node_id,
            tokens_before=tokens_before,
        )
        checkpoint_entry = await self._journal.append_compaction(session_id, checkpoint)

        kept_tail_tokens = estimate_records_tokens(item_records[-1:])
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

        log.info(
            "手动压缩会话上下文完成",
            event_name="session_compacted",
            session_id=session_id,
            harness_id=harness_id,
            tokens_before=tokens_before,
            tokens_after=tokens_after,
            saved_tokens=saved_tokens,
            checkpoint_node_id=checkpoint_entry.node_id,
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


__all__ = [
    "SessionIngressService",
    "as_harness_id",
    "build_compaction_summary",
    "estimate_records_tokens",
    "format_queue_item",
]
