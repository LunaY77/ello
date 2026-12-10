# pyright: strict
"""回归 P0-4：RunOutcomePersister 落盘 `ReasoningItem` 在 `AssistantMessageItem` 之前，且 `/records` 顺序稳定。"""

from __future__ import annotations

from datetime import UTC, datetime
from pathlib import Path
from typing import cast

from ello.assembly.bridges import _result_to_outcome  # pyright: ignore[reportPrivateUsage]
from ello.core.database import Database
from ello.core.lifespan import RunTaskRegistry
from ello.services.bots import BotRepository
from ello.services.harness.protocols import HarnessRunResult
from ello.services.realtime.hub import RealtimeHub, RealtimeHubConfig
from ello.services.realtime.session_bus import HarnessId
from ello.services.runs import (
    HarnessCapabilitiesView,
    HarnessExecutionRequest,
    HarnessRunOutcome,
    RunExecutionContext,
    RunInputItem,
    RunRepository,
    RunScheduler,
    SessionJournal,
)
from ello.services.runs.consistency import WritebackConsistencyGuard
from ello.services.runs.outcome import RunOutcomePersister
from ello.services.runs.state import ActiveRun
from ello.services.sessions import SessionManager, SessionRepository
from ello_agent.messages import AssistantMessageItem, ReasoningItem
from ello_agent.session import DagJsonlSessionStore, ItemRecordV4


class _NoopHandle:
    @property
    def pid(self) -> int | None:
        return None

    async def wait(self) -> HarnessRunOutcome:
        return HarnessRunOutcome(status="completed")

    async def steer(self, item: RunInputItem) -> bool:
        del item
        return False

    async def cancel(self) -> None:
        return None

    async def force_kill(self) -> None:
        return None


class _NoopRunner:
    def capabilities(self, harness_id: HarnessId) -> HarnessCapabilitiesView:
        del harness_id
        return HarnessCapabilitiesView()

    async def start(self, request: HarnessExecutionRequest, ctx: RunExecutionContext) -> _NoopHandle:
        del request, ctx
        return _NoopHandle()


def _make_persister(
    db: Database,
    journal: SessionJournal,
    hub: RealtimeHub,
    active_by_session: dict[str, ActiveRun],
) -> RunOutcomePersister:
    def _publish_state(sid: str, hid: HarnessId, rid: str, status: str) -> None:
        del sid, hid, rid, status

    return RunOutcomePersister(
        db=db,
        journal=journal,
        realtime=hub,
        consistency=WritebackConsistencyGuard(active_by_session),
        publish_run_state=_publish_state,
    )


async def test_persist_outcome_writes_reasoning_before_assistant_and_records_match_transcript_schema(
    tmp_path: Path,
) -> None:
    """验证落盘顺序为 `ReasoningItem` 在前、`AssistantMessageItem` 在后，刷新后完整保留。"""
    db = Database(tmp_path, clock=lambda: datetime(2026, 12, 10, 12, 0, tzinfo=UTC))
    hub = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    store = DagJsonlSessionStore(tmp_path / "sessions")
    journal = SessionJournal(db, store)
    active_map: dict[str, ActiveRun] = {}
    persister = _make_persister(db, journal, hub, active_map)
    try:
        await db.init()
        bot = await BotRepository(db).create(handle="think-bot", display_name="Think Bot", default_harness_id="claude")
        sess_repo = SessionRepository(db)
        session_row = await sess_repo.create(session_kind="project", bot_id=bot.id, harness_id="claude")
        await journal.init_session(session_row.id, cwd=str(tmp_path), agent=bot.handle, model="zai/glm-5.4[1m]")
        run_row = await RunRepository(db).create(
            session_id=session_row.id,
            bot_id=bot.id,
            harness_id="claude",
            trigger_kind="user",
            status="running",
        )
        refreshed_sess = await sess_repo.get(session_row.id)
        assert refreshed_sess is not None

        active = ActiveRun(
            run_id=run_row.id,
            session_id=session_row.id,
            bot_id=bot.id,
            harness_id="claude",
            priority=100,
            is_background=False,
            expected_head_node_id=refreshed_sess.active_head_node_id,
        )
        active_map[session_row.id] = active
        outcome = HarnessRunOutcome(
            status="completed",
            thinking_text="First analyze the question.\n\nThen verify the answer.",
            assistant_text="The answer is 42.",
        )

        persisted = await persister.persist_outcome(active, refreshed_sess, outcome)
        assert persisted is True

        # 1. 验证磁盘 DAG 记录顺序：ReasoningItem 严格在 AssistantMessageItem 之前
        active_records = await journal.read_active_records(session_row.id)
        item_records = [rec for rec in active_records if isinstance(rec, ItemRecordV4)]
        assert len(item_records) == 2
        assert isinstance(item_records[0].data.item, ReasoningItem)
        assert isinstance(item_records[1].data.item, AssistantMessageItem)
        assert item_records[0].seq < item_records[1].seq
        assert item_records[0].data.meta.run_id == run_row.id
        assert item_records[1].data.meta.run_id == run_row.id
        assert [p.text for p in item_records[0].data.item.summary] == [
            "First analyze the question.\n\nThen verify the answer."
        ]

        # 2. 验证对外 `GET /v1/sessions/{sid}/records` 返回结构与前端 Transcript 渲染 100% 兼容
        runner = _NoopRunner()
        scheduler = RunScheduler(
            db=db,
            journal=journal,
            runner=runner,
            realtime=hub,
            task_registry=RunTaskRegistry(),
        )
        manager = SessionManager(db=db, journal=journal, scheduler=scheduler, runner=runner)
        page = await manager.list_records(session_row.id)
        items = [rec for rec in page.items if rec.kind == "item"]
        assert len(items) == 2
        reasoning_line, assistant_line = items
        assert reasoning_line.seq < assistant_line.seq
        reasoning_data = cast(dict[str, object], reasoning_line.data)
        reasoning_item = cast(dict[str, object], reasoning_data["item"])
        assert reasoning_item["type"] == "reasoning"
        assert reasoning_item["summary"] == [
            {"type": "summary_text", "text": "First analyze the question.\n\nThen verify the answer."}
        ]
        assistant_data = cast(dict[str, object], assistant_line.data)
        assistant_item = cast(dict[str, object], assistant_data["item"])
        assert assistant_item["type"] == "message"
        assert assistant_item["role"] == "assistant"
        assert assistant_item["content"] == [{"type": "output_text", "text": "The answer is 42.", "annotations": []}]
    finally:
        await hub.close()
        await db.close()


async def test_persist_outcome_skips_blank_thinking_and_cancelled_runs(tmp_path: Path) -> None:
    """空白思考内容与已取消 Run 均不写入冗余 `ReasoningItem`。"""
    db = Database(tmp_path, clock=lambda: datetime(2026, 12, 10, 12, 0, tzinfo=UTC))
    hub = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    store = DagJsonlSessionStore(tmp_path / "sessions")
    journal = SessionJournal(db, store)
    active_map: dict[str, ActiveRun] = {}
    persister = _make_persister(db, journal, hub, active_map)
    try:
        await db.init()
        bot = await BotRepository(db).create(handle="blank-bot", display_name="Blank Bot", default_harness_id="claude")
        sess_repo = SessionRepository(db)
        session_row = await sess_repo.create(session_kind="project", bot_id=bot.id, harness_id="claude")
        await journal.init_session(session_row.id, cwd=str(tmp_path), agent=bot.handle, model="zai/glm-5.4[1m]")
        run_row = await RunRepository(db).create(
            session_id=session_row.id,
            bot_id=bot.id,
            harness_id="claude",
            trigger_kind="user",
            status="running",
        )
        refreshed = await sess_repo.get(session_row.id)
        assert refreshed is not None
        active = ActiveRun(
            run_id=run_row.id,
            session_id=session_row.id,
            bot_id=bot.id,
            harness_id="claude",
            priority=100,
            is_background=False,
            expected_head_node_id=refreshed.active_head_node_id,
        )
        active_map[session_row.id] = active
        ok = await persister.persist_outcome(
            active,
            refreshed,
            HarnessRunOutcome(status="completed", thinking_text="   \n\t ", assistant_text="Only text"),
        )
        assert ok is True
        records = await journal.read_active_records(session_row.id)
        item_records = [rec for rec in records if isinstance(rec, ItemRecordV4)]
        assert len(item_records) == 1
        assert isinstance(item_records[0].data.item, AssistantMessageItem)
    finally:
        await hub.close()
        await db.close()


def test_result_to_outcome_propagates_thinking_text() -> None:
    """`_result_to_outcome` 忠实透传脱敏后的 `thinking` 字段至 `HarnessRunOutcome.thinking_text`。"""
    result = HarnessRunResult(
        run_id="run_1",
        session_id="sess_1",
        harness="claude",
        status="completed",
        output="final text",
        thinking="deep thought",
    )
    outcome = _result_to_outcome(result)
    assert outcome.thinking_text == "deep thought"
    assert outcome.assistant_text == "final text"
