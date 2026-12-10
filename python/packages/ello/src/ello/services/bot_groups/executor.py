# pyright: strict
"""多 Bot 群聊真实回复执行器：将群近期上下文注入目标 Bot，经 `RunScheduler` 调度真实 Harness 执行。"""

from __future__ import annotations

import asyncio
from collections.abc import Sequence
from dataclasses import dataclass
from typing import Protocol, cast

from sqlalchemy import select

from ello.core.database import Database
from ello.core.logging import log
from ello.models import (
    ID_PREFIX_BOT_GROUP_MESSAGE,
    ID_PREFIX_SESSION,
    BotRow,
    RunRow,
    SessionRow,
    generate_id,
)
from ello.services.realtime.session_bus import HARNESS_IDS, HarnessId
from ello.services.runs import RunInputItem, RunScheduler, SessionJournal
from ello_agent.messages import AssistantMessageItem, OutputTextPart
from ello_agent.session import ItemRecordV4

from .models import BotGroupMessageView
from .routing import bot_display_label

_GROUP_CONTEXT_MAX_MESSAGES = 20
_DEFAULT_POLL_INTERVAL_S = 0.05
_DEFAULT_REPLY_TIMEOUT_S = 300.0


@dataclass(frozen=True, slots=True)
class BotGroupReplyRequest:
    """单次群聊 Bot 回复执行请求上下文。"""

    group_id: str
    group_name: str
    target_bot: BotRow
    all_members: tuple[BotRow, ...]
    trigger_message: BotGroupMessageView
    recent_messages: tuple[BotGroupMessageView, ...]


class BotGroupReplyExecutor(Protocol):
    """群聊 Bot 回复执行器抽象端口（生产走 `RunScheduler`，测试可注入轻量桩）。"""

    async def generate_reply(self, request: BotGroupReplyRequest) -> str:
        """为目标 Bot 生成一条群聊回复正文。"""
        ...


def build_group_reply_prompt(request: BotGroupReplyRequest) -> str:
    """将群元信息、成员列表、近期上下文与触发消息组装为清晰的 Bot 回复提示词。"""
    target_name = bot_display_label(request.target_bot)
    member_lines = [
        f"- {bot_display_label(m)} (@{m.handle})" + (" [you]" if m.id == request.target_bot.id else "")
        for m in request.all_members
    ]
    history_lines: list[str] = []
    for msg in request.recent_messages[-_GROUP_CONTEXT_MAX_MESSAGES:]:
        if msg.status == "failed" or msg.id == request.trigger_message.id:
            continue
        role_tag = f"Bot {msg.sender_name}" if msg.sender_kind == "bot" else f"User {msg.sender_name}"
        history_lines.append(f"[{role_tag}]: {msg.content}")

    history_block = "\n".join(history_lines) if history_lines else "(No prior messages)"
    return (
        f"You are {target_name} (@{request.target_bot.handle}) participating in a multi-bot group chat.\n"
        f"Group name: {request.group_name}\n"
        f"Group members:\n"
        f"{'\n'.join(member_lines)}\n\n"
        f"Recent group conversation:\n"
        f"{history_block}\n\n"
        f"Latest message from {request.trigger_message.sender_name}:\n"
        f"{request.trigger_message.content}\n\n"
        "Respond directly and concisely as yourself in this group chat. "
        "Output only your reply text without wrapping it in quotes or meta commentary."
    )


class SchedulerBotGroupReplyExecutor:
    """复用 `RunScheduler` + `SessionJournal` 的真实群聊 Bot 回复执行器。"""

    def __init__(
        self,
        *,
        db: Database,
        scheduler: RunScheduler,
        journal: SessionJournal,
        poll_interval_s: float = _DEFAULT_POLL_INTERVAL_S,
        timeout_s: float = _DEFAULT_REPLY_TIMEOUT_S,
    ) -> None:
        self._db = db
        self._scheduler = scheduler
        self._journal = journal
        self._poll_interval_s = max(0.01, poll_interval_s)
        self._timeout_s = max(1.0, timeout_s)

    def _resolve_harness(self, bot: BotRow) -> HarnessId:
        if bot.default_harness_id in HARNESS_IDS:
            return cast(HarnessId, bot.default_harness_id)
        return "native"

    async def _create_ephemeral_session(self, group_id: str, bot: BotRow) -> SessionRow:
        # 每次群聊回复隔离在独立 ephemeral btw 会话中执行：
        # 1) 避免多人群聊上下文污染该 Bot 的主私聊/home 会话历史与原生线程；
        # 2) 消除群内并发触发与用户私聊之间在 RunScheduler 每会话互斥锁上的争用。
        harness = self._resolve_harness(bot)
        now = self._db.now()
        session_id = generate_id(ID_PREFIX_SESSION)
        workspace_dir = self._db.home / "bots" / bot.id / "workspace"
        await asyncio.to_thread(workspace_dir.mkdir, parents=True, exist_ok=True)

        async with self._db.uow() as uow:
            row = SessionRow(
                id=session_id,
                session_kind="btw",
                bot_id=bot.id,
                harness_id=harness,
                ephemeral=1,
                title=f"Group {group_id} · {bot.handle}",
                model_override=bot.default_model,
                effort_override=bot.default_effort,
                fast_override=int(bot.default_fast),
                revision=1,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()

        await self._journal.init_session(
            session_id,
            cwd=str(workspace_dir),
            agent=bot.id,
            model=bot.default_model or harness,
        )
        return row

    async def _read_assistant_reply(self, session_id: str) -> str:
        records = await self._journal.read_active_records(session_id)
        for rec in reversed(records):
            if isinstance(rec, ItemRecordV4) and isinstance(rec.data.item, AssistantMessageItem):
                parts = [part.text for part in rec.data.item.content if isinstance(part, OutputTextPart)]
                joined = "\n".join(parts).strip()
                if joined:
                    return joined
        return ""

    async def _get_run(self, run_id: str) -> RunRow | None:
        async with self._db.read_session() as session:
            stmt = select(RunRow).where(RunRow.id == run_id)
            return (await session.execute(stmt)).scalar_one_or_none()

    async def _wait_for_run(self, session_id: str, run_id: str) -> str:
        loop = asyncio.get_running_loop()
        deadline = loop.time() + self._timeout_s
        while True:
            run_row = await self._get_run(run_id)
            if run_row is None:
                raise RuntimeError(f"Group reply run '{run_id}' disappeared before completion.")
            if run_row.status == "completed":
                text = await self._read_assistant_reply(session_id)
                if not text:
                    raise RuntimeError(f"Group reply run '{run_id}' completed with empty output.")
                return text
            if run_row.status in ("failed", "cancelled", "interrupted"):
                detail = run_row.error_message or run_row.error_code or run_row.status
                raise RuntimeError(f"Group reply run '{run_id}' ended with status '{run_row.status}': {detail}")
            if loop.time() >= deadline:
                await self._scheduler.stop_session(session_id)
                raise TimeoutError(f"Group reply run '{run_id}' timed out after {self._timeout_s}s.")
            await asyncio.sleep(self._poll_interval_s)

    async def generate_reply(self, request: BotGroupReplyRequest) -> str:
        """创建临时群聊执行会话、通过 `RunScheduler` 调度真实 Bot 运行并提取回复文本。"""
        session_row = await self._create_ephemeral_session(request.group_id, request.target_bot)
        prompt = build_group_reply_prompt(request)
        log.info(
            "调度群聊 Bot 真实回复",
            event_name="bot_group_reply_dispatched",
            group_id=request.group_id,
            bot_id=request.target_bot.id,
            bot_handle=request.target_bot.handle,
            harness_id=session_row.harness_id,
            session_id=session_row.id,
            trigger_message_id=request.trigger_message.id,
        )
        submission = await self._scheduler.submit_message(
            session_row.id,
            RunInputItem(
                input_id=generate_id(ID_PREFIX_BOT_GROUP_MESSAGE),
                text=prompt,
                source_kind="user",
            ),
            delivery_mode="queue",
            trigger_kind="user",
        )
        if submission.run_id is None:
            raise RuntimeError("RunScheduler did not allocate a run_id for group reply.")
        return await self._wait_for_run(session_row.id, submission.run_id)


def make_recent_tuple(messages: Sequence[BotGroupMessageView]) -> tuple[BotGroupMessageView, ...]:
    """裁剪并冻结群近期消息快照。"""
    return tuple(messages[-_GROUP_CONTEXT_MAX_MESSAGES:])


__all__ = [
    "BotGroupReplyExecutor",
    "BotGroupReplyRequest",
    "SchedulerBotGroupReplyExecutor",
    "build_group_reply_prompt",
    "make_recent_tuple",
]
