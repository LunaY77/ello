# pyright: strict
"""P1-1 回归：Native 进程内 `mail_ask` 完整保留 `question` / `handoff` / `status`，不静默降级为 `status`。"""

from __future__ import annotations

from datetime import UTC, datetime
from pathlib import Path
from types import SimpleNamespace
from typing import Any
from unittest.mock import AsyncMock, MagicMock

from ello.assembly.modules import _bind_native_control_ports  # pyright: ignore[reportPrivateUsage]
from ello.core.database import Database
from ello.core.settings import FileResolver
from ello.services.bots import BotRepository
from ello.services.harness import HarnessRegistry, JsonlSessionStoreV4, NativeHarness
from ello.services.harness.native_control_tools import MailAskArgs, MailAskTool
from ello.services.realtime.hub import RealtimeHub
from ello.services.sessions.repository import SessionRepository
from ello.services.swarm.mailbox import MailboxService
from ello.services.swarm.message_repository import BotMessageRepository
from ello_agent.tasks.registry import TaskRegistry
from ello_agent.tools import ToolContext
from ello_agent.tools.file_state import FileReadState


async def test_native_mail_ask_preserves_question_handoff_and_status(tmp_path: Path) -> None:
    db = Database(tmp_path, clock=lambda: datetime(2026, 12, 12, 10, 0, tzinfo=UTC))
    await db.init()
    try:
        bot_repo = BotRepository(db)
        session_repo = SessionRepository(db)
        sender_bot = await bot_repo.create(name="native-lead", default_harness_id="native")
        target_bot = await bot_repo.create(name="claude-peer", default_harness_id="claude")
        sender_session = await session_repo.create(
            bot_id=sender_bot.id,
            harness_id="native",
            session_kind="home",
            title="lead home",
        )
        await session_repo.create(
            bot_id=target_bot.id,
            harness_id="claude",
            session_kind="home",
            title="peer home",
        )

        scheduler = MagicMock()
        scheduler.journal = None
        scheduler.active_run_id = MagicMock(return_value=None)
        scheduler.submit_message = AsyncMock(
            return_value=SimpleNamespace(run_id="run_wake_1", disposition="enqueued", queue_item_id=None)
        )

        mailbox = MailboxService(
            db=db,
            scheduler=scheduler,
            realtime=RealtimeHub(),
        )

        harness = NativeHarness(
            model_resolver=FileResolver(tmp_path / "models.json", None),
            session_store=JsonlSessionStoreV4(tmp_path / "sessions"),
        )
        registry = HarnessRegistry()
        registry.register(harness)
        base_registries: Any = SimpleNamespace(harness_registry=registry)

        _bind_native_control_ports(
            base_registries,
            swarm_service=MagicMock(),
            mailbox_service=mailbox,
            work_item_service=MagicMock(),
        )

        extra_tools = harness._extra_tools  # pyright: ignore[reportPrivateUsage]
        mail_tool = next(tool for tool in extra_tools if isinstance(tool, MailAskTool))
        ctx = ToolContext(
            agent_id=sender_bot.id,
            task_registry=TaskRegistry(),
            file_state=FileReadState(),
            session_id=sender_session.id,
        )
        msg_repo = BotMessageRepository(db)

        # 1. MailAskArgs 默认 kind="question"：必须落盘 kind='question', awaits_answer=True 且唤醒目标 Bot
        q_out = await mail_tool.call(
            MailAskArgs(to=target_bot.name, subject="Ping", body="请确认状态"),
            ctx,
        )
        q_row = await msg_repo.get(q_out.message_id)
        assert q_row is not None
        assert q_row.kind == "question"
        assert bool(q_row.awaits_answer) is True
        assert scheduler.submit_message.await_count == 1

        # 2. 显式 handoff 保留 handoff + awaits_answer=True 且唤醒目标 Bot
        h_out = await mail_tool.call(
            MailAskArgs(to=target_bot.name, subject="Handoff", body="交接任务", kind="handoff"),
            ctx,
        )
        h_row = await msg_repo.get(h_out.message_id)
        assert h_row is not None
        assert h_row.kind == "handoff"
        assert bool(h_row.awaits_answer) is True
        assert scheduler.submit_message.await_count == 2

        # 3. 显式 status 保留 status + awaits_answer=False 且不唤醒目标 Bot
        s_out = await mail_tool.call(
            MailAskArgs(to=target_bot.name, subject="FYI", body="同步进展", kind="status"),
            ctx,
        )
        s_row = await msg_repo.get(s_out.message_id)
        assert s_row is not None
        assert s_row.kind == "status"
        assert bool(s_row.awaits_answer) is False
        assert scheduler.submit_message.await_count == 2

        await harness.aclose()
    finally:
        await db.close()
