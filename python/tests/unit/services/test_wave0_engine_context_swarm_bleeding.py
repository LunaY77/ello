# pyright: strict
"""Wave 0 后端止血专项测试：四引擎上下文注入、Native 工具装配与单写者、Swarm 防串台与唤醒、安全与 SQL 降噪。"""

from __future__ import annotations

import asyncio
import io
import logging
import time
from datetime import UTC, datetime
from pathlib import Path
from typing import Any, cast

import pytest
from pydantic import SecretStr
from sqlalchemy import select

from ello.assembly.context_pack import BotContextPackBuilder
from ello.core.database import Database
from ello.core.lifespan import RunTaskRegistry
from ello.core.logging import configure_logging
from ello.core.settings import Settings
from ello.models import BotMessageRow, MailboxDeliveryRow, SessionNodeRow
from ello.services.bots import BotProjectRepository, BotRepository
from ello.services.harness import (
    AgyHarness,
    ClaudeHarness,
    CodexHarness,
    ExecutionBoundary,
    HarnessFullAccessForbiddenError,
    HarnessRunRequest,
    NativeHarness,
    RunInput,
)
from ello.services.harness.native_handle import NativeRunHandle
from ello.services.memory import MemoryCoordinator
from ello.services.realtime.hub import RealtimeHub
from ello.services.runs import (
    HarnessCapabilitiesView,
    HarnessExecutionRequest,
    HarnessRunOutcome,
    RunExecutionContext,
    RunInputItem,
    RunScheduler,
)
from ello.services.runs.journal import SessionJournal, SessionJournalMessageLog
from ello.services.runs.ports import HarnessRunHandle as SchedulerRunHandle
from ello.services.sessions.repository import SessionRepository
from ello.services.swarm import MailboxService, SwarmService
from ello.services.swarm.errors import SwarmError
from ello.services.workspace.repository import ProjectRepository, WorktreeRepository
from ello_agent import AgentSpec, Message
from ello_agent.messages import AssistantMessageItem, ItemMeta, OutputTextPart
from ello_agent.models import CatalogResolver, ModelProfile
from ello_agent.session import DagJsonlSessionStore
from ello_agent.tools import BUILTIN_TOOLS


class _Clock:
    def __init__(self) -> None:
        self.now = datetime(2026, 12, 11, 10, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        return self.now


class _StubRunHandle:
    def __init__(self, outcome: HarnessRunOutcome, *, delay: float = 0.0) -> None:
        self._outcome = outcome
        self._delay = delay
        self.cancelled = False

    @property
    def pid(self) -> int | None:
        return None

    async def wait(self) -> HarnessRunOutcome:
        if self._delay > 0:
            await asyncio.sleep(self._delay)
        return self._outcome

    async def steer(self, item: RunInputItem) -> bool:
        return False

    async def cancel(self) -> None:
        self.cancelled = True

    async def force_kill(self) -> None:
        self.cancelled = True


class _RecordingRunner:
    def __init__(
        self,
        *,
        outcomes: list[HarnessRunOutcome] | None = None,
        delay: float = 0.0,
    ) -> None:
        self.requests: list[HarnessExecutionRequest] = []
        self._outcomes = list(outcomes) if outcomes is not None else []
        self._delay = delay

    def capabilities(self, harness_id: Any) -> HarnessCapabilitiesView:
        return HarnessCapabilitiesView(live_steer=True)

    async def start(
        self,
        request: HarnessExecutionRequest,
        ctx: RunExecutionContext,
    ) -> SchedulerRunHandle:
        self.requests.append(request)
        outcome = (
            self._outcomes.pop(0) if self._outcomes else HarnessRunOutcome(status="completed", assistant_text="ok")
        )
        return _StubRunHandle(outcome, delay=self._delay)


async def _drain_registry_cleanly(task_registry: RunTaskRegistry, *, timeout: float = 5.0) -> None:
    """等待托管任务与后台队列排空协程自然结束，仅在超时后才兜底强制取消，避免打断进行中的 aiosqlite 事务。"""

    async def _drain() -> None:
        while pending := task_registry.active_tasks():
            await asyncio.gather(*pending, return_exceptions=True)

    try:
        await asyncio.wait_for(_drain(), timeout=timeout)
    except TimeoutError:
        await task_registry.drain_with_deadline(time.monotonic() + 2.0)


async def test_unified_context_pack_and_home_cwd_and_four_harnesses(tmp_path: Path) -> None:
    """验证统一上下文包注入 SOUL/MEMORY/Skills/Worktree/团队目录、单主 Worktree 直达及四引擎消费。"""
    home = tmp_path / "ello_home"
    repo_dir = tmp_path / "demo-repo"
    repo_dir.mkdir(parents=True)

    db = Database(home, _Clock())
    try:
        await db.init()
        bot_repo = BotRepository(db)
        bp_repo = BotProjectRepository(db)
        proj_repo = ProjectRepository(db)
        wt_repo = WorktreeRepository(db)
        mem = MemoryCoordinator(db, home)

        lead = await bot_repo.create(
            handle="docs-lead",
            display_name="Docs Lead",
            role="Coordinator for documentation wave",
            default_harness_id="claude",
            allowed_skills=("ello-swarm",),
        )
        await bot_repo.create(
            handle="backend-writer",
            display_name="Backend Writer",
            role="Writes backend architecture docs",
            default_harness_id="claude",
        )
        project = await proj_repo.create(name="ello-demo", root_path=str(repo_dir), is_git_repo=True)
        await wt_repo.create(project_id=project.id, path=str(repo_dir), branch="dev", is_primary=True)
        await bp_repo.grant(lead.id, project.id, access_role="member")

        soul_path = home / "bots" / lead.id / "SOUL.md"
        soul_path.parent.mkdir(parents=True, exist_ok=True)
        soul_path.write_text("# Lead Persona\nCoordinate teammates via ello swarm.\n", encoding="utf-8")
        bot_mem_file = home / "bots" / lead.id / "MEMORY.md"
        bot_mem_file.write_text("- 2026-12-11: Always keep docs concise.\n", encoding="utf-8")

        builder = BotContextPackBuilder(
            home=home,
            memory_coordinator=mem,
            bots=bot_repo,
            bot_projects=bp_repo,
            projects=proj_repo,
            worktrees=wt_repo,
        )
        default_ws = home / "bots" / lead.id / "workspace"
        pack = await builder.build(
            bot_id=lead.id,
            bot=lead,
            run_id="run_test_ctx",
            requested_cwd=str(default_ws),
            explicit_worktree_id=None,
        )

        # Home Session 单主项目自动直达主 Worktree 真实目录
        assert pack.effective_cwd == repo_dir.resolve()
        assert repo_dir.resolve() in pack.roots
        assert pack.project_id == project.id
        assert "Lead Persona" in pack.system_prompt
        assert "Always keep docs concise." in pack.system_prompt
        assert "ello-swarm" in pack.system_prompt
        assert "ello swarm spawn" in pack.system_prompt
        assert str(repo_dir.resolve()) in pack.system_prompt
        assert "@backend-writer" in pack.system_prompt

        # 四引擎消费验证：Claude 走 --append-system-prompt；Codex/Agy 首轮注入 <bot-context>
        boundary = ExecutionBoundary(cwd=pack.effective_cwd, roots=pack.roots)
        req = HarnessRunRequest(
            run_id="run_1",
            session_id="sess_1",
            bot_id=lead.id,
            boundary=boundary,
            agent_spec=AgentSpec(name=lead.handle, prompt=pack.system_prompt, allowed_skills=pack.allowed_skills),
            inputs=(RunInput(input_id="in_1", content="Start work"),),
        )
        claude = ClaudeHarness()
        claude_argv = claude.build_argv(req, executable="claude")
        assert "--append-system-prompt" in claude_argv
        prompt_idx = claude_argv.index("--append-system-prompt")
        assert "Lead Persona" in claude_argv[prompt_idx + 1]
        assert claude.compose_initial_prompt(req) == "Start work"

        agy = AgyHarness()
        agy_prompt = agy.compose_initial_prompt(req)
        assert "<bot-context>" in agy_prompt
        assert "Lead Persona" in agy_prompt
        assert "Start work" in agy_prompt

        codex = CodexHarness()
        codex_prompt = codex.compose_initial_prompt(req)
        assert "<bot-context>" in codex_prompt
        assert "@backend-writer" in codex_prompt
    finally:
        await db.close()


async def test_native_harness_default_15_builtin_tools_and_single_writer_journal(tmp_path: Path) -> None:
    """验证 NativeHarness 默认装配 15 个 BUILTIN_TOOLS 且经 SessionJournal 单写者落盘不重复。"""
    home = tmp_path / "ello_home"
    db = Database(home, _Clock())
    try:
        await db.init()
        store = DagJsonlSessionStore(home / "sessions")
        journal = SessionJournal(db, store)
        bot_repo = BotRepository(db)
        sess_repo = SessionRepository(db)

        bot = await bot_repo.create(handle="native-bot", display_name="Native Bot", default_harness_id="native")
        sess = await sess_repo.create(session_kind="home", bot_id=bot.id, harness_id="native")
        await journal.init_session(sess.id, cwd=str(tmp_path), agent=bot.handle, model="dummy")

        # 1) 验证 spec.tools=None 时默认装配全部 15 个 BUILTIN_TOOLS
        profile = ModelProfile(
            api_model="gpt-4o-mini",
            base_url="http://127.0.0.1:9999/v1",
            api_key=SecretStr("sk-test"),
        )
        resolver = CatalogResolver({"dummy": profile}, {"primary": "dummy"})
        harness = NativeHarness(model_resolver=resolver, session_store=store)
        resolved = await resolver.resolve("dummy")
        req = HarnessRunRequest(
            run_id="run_tools",
            session_id=sess.id,
            bot_id=bot.id,
            boundary=ExecutionBoundary(cwd=tmp_path, roots=(tmp_path,)),
            agent_spec=AgentSpec(name=bot.handle, prompt="Be helpful", tools=None),
        )
        handle = NativeRunHandle(harness, req, effective_model="dummy", resolved_model=resolved)
        await handle.cancel()
        effective_spec, _ = handle.resolve_effective_spec()
        expected_names = {tool.name for tool in BUILTIN_TOOLS}
        assert len(expected_names) == 17
        assert effective_spec.tools is not None
        assert expected_names.issubset(set(effective_spec.tools))

        # 2) 验证 SessionJournalMessageLog 单写者同步写入 .v4.jsonl 和 SQLite session_nodes
        msg_log = SessionJournalMessageLog(journal, session_id=sess.id, run_id="run_single")
        msg_log.append(
            Message(
                item=AssistantMessageItem(content=[OutputTextPart(text="Single writer reply")]),
                meta=ItemMeta(run_id="run_single"),
            )
        )
        await msg_log.sync()
        assert msg_log.last_node_id is not None

        async with db.read_session() as read_db:
            nodes = list(
                (await read_db.execute(select(SessionNodeRow).where(SessionNodeRow.session_id == sess.id)))
                .scalars()
                .all()
            )
        assert any(node.node_id == msg_log.last_node_id and node.run_id == "run_single" for node in nodes)
    finally:
        await db.close()


async def test_swarm_dedicated_sessions_queue_restore_wakeup_and_mailbox_guards(tmp_path: Path) -> None:
    """验证 1 Task = 1 Session、排队上下文恢复、完工/崩溃唤醒主控与 Mailbox 4 道防死循环闸门。"""
    home = tmp_path / "ello_home"
    db = Database(home, _Clock())
    realtime = RealtimeHub()
    task_registry = RunTaskRegistry()
    try:
        await db.init()
        store = DagJsonlSessionStore(home / "sessions")
        journal = SessionJournal(db, store)
        runner = _RecordingRunner()
        scheduler = RunScheduler(
            db=db,
            journal=journal,
            runner=runner,
            realtime=realtime,
            task_registry=task_registry,
            default_run_timeout_seconds=30.0,
        )
        swarm = SwarmService(db=db, scheduler=scheduler, realtime=realtime)
        mailbox = MailboxService(db=db, scheduler=scheduler, realtime=realtime, max_thread_hops=2)

        bot_repo = BotRepository(db)
        sess_repo = SessionRepository(db)
        lead = await bot_repo.create(handle="lead", display_name="Lead")
        worker = await bot_repo.create(handle="worker", display_name="Worker")
        lead_sess = await sess_repo.create(session_kind="home", bot_id=lead.id, harness_id="native")
        await journal.init_session(lead_sess.id, cwd=str(tmp_path), agent=lead.handle, model="dummy")

        # 1) 同 Bot 并发派发 2 任务 -> 必须分配 2 个独立 delegation 会话，零串台
        s1 = await swarm.spawn_task(
            coordinator_session_id=lead_sess.id,
            coordinator_bot_id=lead.id,
            to="@worker",
            title="Task A",
            dispatch_run=False,
        )
        s2 = await swarm.spawn_task(
            coordinator_session_id=lead_sess.id,
            coordinator_bot_id=lead.id,
            to="@worker",
            title="Task B",
            swarm_id=s1.task.swarm_id,
            dispatch_run=False,
        )
        assert s1.target.session_id != s2.target.session_id

        # 2) Worker 完工自动唤醒空闲主控，且写入 mailbox_deliveries
        await swarm.complete_task(
            task_id=s1.task.id,
            dispatch_id=s1.dispatch.id,
            caller_session_id=s1.target.session_id,
            caller_bot_id=worker.id,
            caller_dispatch_id=s1.dispatch.id,
            result={"summary": "Task A done"},
        )

        async def _wait_idle(sched: RunScheduler, session_id: str) -> None:
            for _ in range(100):
                if sched.active_run_id(session_id) is None:
                    return
                await asyncio.sleep(0.02)
            raise AssertionError(f"Session {session_id} did not become idle in time")

        await _wait_idle(scheduler, lead_sess.id)
        assert any(req.session_id == lead_sess.id for req in runner.requests)
        async with db.read_session() as read_db:
            deliveries = list((await read_db.execute(select(MailboxDeliveryRow))).scalars().all())
            assert any(d.session_id == lead_sess.id for d in deliveries)

        # 3) Mailbox 闸门 1：status 静默不唤醒
        before_count = len(runner.requests)
        status_res = await mailbox.send_message(
            from_bot_id=worker.id,
            from_session_id=s1.target.session_id,
            to=lead_sess.id,
            kind="status",
            payload={"body": "still working"},
            swarm_id=s1.task.swarm_id,
            wake_target=True,
        )
        assert status_res.delivery_disposition == "silent_persisted"
        assert status_res.woke_run_id is None
        assert len(runner.requests) == before_count

        # 4) Mailbox 闸门 2：禁止回复 status 消息 (400 REPLY_NOT_ALLOWED)
        with pytest.raises(SwarmError) as exc_reply:
            await mailbox.reply_message(
                from_bot_id=lead.id,
                from_session_id=lead_sess.id,
                reply_to_msg_id=status_res.message.id,
                body="thanks",
            )
        assert exc_reply.value.http_status == 400
        assert exc_reply.value.public_code == "REPLY_NOT_ALLOWED"

        # 5) Mailbox 闸门 4：同 turn dedupe_key 去重不重复唤醒
        handoff_1 = await mailbox.send_message(
            from_bot_id=worker.id,
            from_session_id=s1.target.session_id,
            to=lead_sess.id,
            kind="handoff",
            payload={"body": "exact same handoff"},
            swarm_id=s1.task.swarm_id,
            dispatch_id=s1.dispatch.id,
        )
        handoff_2 = await mailbox.send_message(
            from_bot_id=worker.id,
            from_session_id=s1.target.session_id,
            to=lead_sess.id,
            kind="handoff",
            payload={"body": "exact same handoff"},
            swarm_id=s1.task.swarm_id,
            dispatch_id=s1.dispatch.id,
        )
        assert handoff_2.delivery_disposition == "deduplicated"
        assert handoff_2.message.id == handoff_1.message.id

        # 6) Mailbox 闸门 3：hop_count 超过上限 (max_thread_hops=2) 熔断
        ask_res = await mailbox.ask_peer(
            from_bot_id=lead.id,
            from_session_id=lead_sess.id,
            to=s1.target.session_id,
            question="Q1",
            swarm_id=s1.task.swarm_id,
            wait=False,
        )
        thread_id = ask_res.message.thread_id
        assert thread_id is not None
        await mailbox.reply_message(
            from_bot_id=worker.id,
            from_session_id=s1.target.session_id,
            reply_to_msg_id=ask_res.message.id,
            body="A1",
        )
        # 此时 thread 最大 hop_count = 1；再发一次 hop=2 成功，再发 hop=3 被熔断
        await mailbox.ask_peer(
            from_bot_id=lead.id,
            from_session_id=lead_sess.id,
            to=s1.target.session_id,
            question="Q2",
            swarm_id=s1.task.swarm_id,
            thread_id=thread_id,
            wait=False,
        )
        with pytest.raises(SwarmError) as exc_hop:
            await mailbox.ask_peer(
                from_bot_id=lead.id,
                from_session_id=lead_sess.id,
                to=s1.target.session_id,
                question="Q3",
                swarm_id=s1.task.swarm_id,
                thread_id=thread_id,
                wait=False,
            )
        assert exc_hop.value.http_status == 400
        assert exc_hop.value.public_code == "MAILBOX_HOP_LIMIT_EXCEEDED"

        # 7) Worker Run 超时/失败兜底收敛 swarm_task 并唤醒主控
        slow_runner = _RecordingRunner(delay=5.0)
        timeout_scheduler = RunScheduler(
            db=db,
            journal=journal,
            runner=slow_runner,
            realtime=realtime,
            task_registry=task_registry,
            default_run_timeout_seconds=0.05,
        )
        timeout_swarm = SwarmService(db=db, scheduler=timeout_scheduler, realtime=realtime)
        s3 = await timeout_swarm.spawn_task(
            coordinator_session_id=lead_sess.id,
            coordinator_bot_id=lead.id,
            to="@worker",
            title="Timeout Task",
            swarm_id=s1.task.swarm_id,
            dispatch_run=True,
        )
        await _wait_idle(timeout_scheduler, s3.target.session_id)
        for _ in range(100):
            snap = await timeout_swarm.get_status(swarm_id=s1.task.swarm_id)
            t3 = next(t for t in snap.tasks if t.id == s3.task.id)
            if t3.status == "failed":
                break
            await asyncio.sleep(0.02)
        await _wait_idle(timeout_scheduler, lead_sess.id)
        snap = await timeout_swarm.get_status(swarm_id=s1.task.swarm_id)
        t3 = next(t for t in snap.tasks if t.id == s3.task.id)
        assert t3.status == "failed"
        async with db.read_session() as read_db:
            msgs = list(
                (
                    await read_db.execute(
                        select(BotMessageRow).where(
                            BotMessageRow.to_session_id == lead_sess.id,
                            BotMessageRow.dispatch_id == s3.dispatch.id,
                        )
                    )
                )
                .scalars()
                .all()
            )
        assert len(msgs) >= 1
    finally:
        await _drain_registry_cleanly(task_registry)
        await realtime.close()
        await db.close()


def test_security_allow_full_access_and_sql_logging_level(tmp_path: Path) -> None:
    """验证 [security] allow_full_access 配置、403 友好错误与 sqlalchemy.engine 默认 WARNING。"""
    cfg_path = tmp_path / "config.toml"
    cfg_path.write_text("[security]\nallow_full_access = true\n\n[logging]\nlevel = 'INFO'\n", encoding="utf-8")
    settings = Settings.load(cfg_path, cwd_env=None)
    assert settings.security.allow_full_access is True
    assert settings.logging.sql_debug is False

    err = HarnessFullAccessForbiddenError(harness="claude")
    assert err.http_status == 403
    assert err.public_code == "HARNESS_FULL_ACCESS_FORBIDDEN"
    assert "config.toml" in err.message
    assert "allow_full_access" in err.message

    stream = io.StringIO()
    configure_logging(stream, level="INFO")
    assert logging.getLogger("sqlalchemy.engine").level == logging.WARNING
    assert logging.getLogger("sqlalchemy").level == logging.WARNING

    configure_logging(stream, level="INFO", sql_debug=True)
    assert logging.getLogger("sqlalchemy.engine").level == logging.INFO


async def test_native_single_writer_no_duplicate_user_and_cancel_guard(tmp_path: Path) -> None:
    """回归阻塞项 1 & 2：单写者模式 LLM 仅收 1 条 user、.v4.jsonl/session_nodes 零双写，且取消后 sync 不污染会话头。"""
    import json
    from collections.abc import AsyncGenerator

    from ello.models import RunRow, SessionRow
    from ello.services.runs.consistency import WritebackConsistencyGuard
    from ello.services.runs.outcome import RunOutcomePersister
    from ello.services.runs.repository import RunRepository
    from ello.services.runs.state import ActiveRun
    from ello_agent.messages import JsonObject
    from ello_agent.models import ResolvedModel, StaticResolver
    from ello_agent.models.base import StreamEvent
    from ello_agent.session import RunStartedData

    home = tmp_path / "ello_home"
    db = Database(home, _Clock())
    realtime = RealtimeHub()
    try:
        await db.init()
        store = DagJsonlSessionStore(home / "sessions")
        journal = SessionJournal(db, store)
        bot_repo = BotRepository(db)
        sess_repo = SessionRepository(db)
        run_repo = RunRepository(db)

        bot = await bot_repo.create(handle="native-e2e", display_name="Native E2E", default_harness_id="native")
        sess = await sess_repo.create(session_kind="home", bot_id=bot.id, harness_id="native")
        await journal.init_session(sess.id, cwd=str(tmp_path), agent=bot.handle, model="gpt-5.4")

        run_row = await run_repo.create(
            session_id=sess.id,
            bot_id=bot.id,
            harness_id="native",
            trigger_kind="user",
            status="running",
        )
        # 模拟调度器入站：写 user(input_id="in_native_1") + run.started
        await journal.append_message(
            sess.id,
            Message.user("Hello native single writer", input_id="in_native_1", run_id=run_row.id),
            input_id="in_native_1",
            run_id=run_row.id,
        )
        started_entry = await journal.append_run_started(
            sess.id,
            RunStartedData(run_id=run_row.id, at=datetime.now(UTC)),
        )

        captured_inputs: list[list[dict[str, Any]]] = []

        async def _mock_complete(**kwargs: Any) -> AsyncGenerator[StreamEvent | JsonObject]:
            raw_input: object = kwargs.get("input")
            if isinstance(raw_input, list):
                captured_inputs.append(list(cast(list[dict[str, Any]], raw_input)))
            yield {
                "type": "response.completed",
                "response": {
                    "id": "resp_single_writer",
                    "model": "gpt-5.4",
                    "output": [
                        {
                            "type": "message",
                            "role": "assistant",
                            "status": "completed",
                            "content": [{"type": "output_text", "text": "Single reply"}],
                        }
                    ],
                    "usage": {"input_tokens": 100, "output_tokens": 10},
                },
            }

        resolved = ResolvedModel(
            params={"model": "gpt-5.4", "base_url": "https://example.invalid/v1"},
            context_window=200_000,
            completion=_mock_complete,
        )
        harness = NativeHarness(
            model_resolver=StaticResolver(resolved),
            session_store=store,
            message_log_factory=lambda req: SessionJournalMessageLog(
                journal,
                session_id=req.session_id,
                run_id=req.run_id,
                skip_input_ids=frozenset(i.input_id for i in req.inputs if i.input_id),
            ),
        )
        req = HarnessRunRequest(
            run_id=run_row.id,
            session_id=sess.id,
            bot_id=bot.id,
            boundary=ExecutionBoundary(cwd=tmp_path, roots=(tmp_path,)),
            agent_spec=AgentSpec(name=bot.handle, prompt="Be concise"),
            inputs=(RunInput(input_id="in_native_1", content="Hello native single writer"),),
            model="gpt-5.4",
        )
        handle = await harness.start(req)
        result = await handle.wait()
        assert result.status == "completed"
        assert result.journal_messages_persisted is True

        # 强断言 1：发给 LLM 的 user 消息严格只有 1 条
        assert len(captured_inputs) == 1
        user_items_sent = [item for item in captured_inputs[0] if item.get("role") == "user"]
        assert len(user_items_sent) == 1

        # 强断言 2：RunOutcomePersister 不覆写 expected_head_node_id 仍通过 WritebackConsistencyGuard 落盘
        fresh_sess = await sess_repo.get(sess.id)
        assert fresh_sess is not None
        active = ActiveRun(
            run_id=run_row.id,
            session_id=sess.id,
            bot_id=bot.id,
            harness_id="native",
            priority=100,
            is_background=False,
            expected_head_node_id=started_entry.node_id,
            track_consistency=True,
        )

        def _noop_publish(_sid: str, _hid: Any, _rid: str, _st: str) -> None:
            return None

        persister = RunOutcomePersister(
            db=db,
            journal=journal,
            realtime=realtime,
            consistency=WritebackConsistencyGuard({sess.id: active}),
            publish_run_state=_noop_publish,
        )
        outcome = HarnessRunOutcome(
            status="completed",
            assistant_text=result.output,
            journal_messages_persisted=result.journal_messages_persisted,
            last_journal_node_id=result.last_journal_node_id,
        )
        assert await persister.persist_outcome(active, fresh_sess, outcome) is True

        # 强断言 3：.v4.jsonl 与 SQLite session_nodes 中 user/assistant/run.started/run.ended 各自严格 == 1
        jsonl_lines = [
            json.loads(line) for line in store.path(sess.id).read_text(encoding="utf-8").splitlines() if line.strip()
        ]
        assert sum(1 for r in jsonl_lines if r.get("kind") == "run.started") == 1
        assert sum(1 for r in jsonl_lines if r.get("kind") == "run.ended") == 1
        assert (
            sum(
                1
                for r in jsonl_lines
                if r.get("kind") == "item" and r.get("data", {}).get("item", {}).get("role") == "user"
            )
            == 1
        )
        assert (
            sum(
                1
                for r in jsonl_lines
                if r.get("kind") == "item" and r.get("data", {}).get("item", {}).get("role") == "assistant"
            )
            == 1
        )
        async with db.read_session() as read_db:
            nodes = list(
                (await read_db.execute(select(SessionNodeRow).where(SessionNodeRow.session_id == sess.id)))
                .scalars()
                .all()
            )
            assert sum(1 for n in nodes if n.kind == "run.started") == 1
            assert sum(1 for n in nodes if n.kind == "run.ended") == 1
            assert sum(1 for n in nodes if n.kind == "item" and n.role == "user") == 1
            assert sum(1 for n in nodes if n.kind == "item" and n.role == "assistant") == 1
            head_before_cancel = await read_db.get(SessionRow, sess.id)
            assert head_before_cancel is not None
            saved_head = head_before_cancel.active_head_node_id

        # 强断言 4：Run 取消后 SessionJournalMessageLog.sync() 守卫拒绝写盘且不污染 active_head_node_id
        cancelled_run = await run_repo.create(
            session_id=sess.id,
            bot_id=bot.id,
            harness_id="native",
            trigger_kind="user",
            status="cancelled",
        )
        guarded_log = SessionJournalMessageLog(journal, session_id=sess.id, run_id=cancelled_run.id)
        guarded_log.mark_input_persisted("steer_dup_1")
        guarded_log.append(Message.user("steered", input_id="steer_dup_1", run_id=cancelled_run.id))
        guarded_log.append(
            Message(
                item=AssistantMessageItem(content=[OutputTextPart(text="must not be persisted")]),
                meta=ItemMeta(run_id=cancelled_run.id),
            )
        )
        await guarded_log.sync()
        assert guarded_log.last_node_id is None
        async with db.read_session() as read_db:
            sess_after = await read_db.get(SessionRow, sess.id)
            assert sess_after is not None
            assert sess_after.active_head_node_id == saved_head
            cancelled_row = await read_db.get(RunRow, cancelled_run.id)
            assert cancelled_row is not None and cancelled_row.status == "cancelled"
    finally:
        await realtime.close()
        await db.close()


async def test_mailbox_cross_turn_dedupe_delivery_idempotency_and_repeat_reply_hop_guard(tmp_path: Path) -> None:
    """回归阻塞项 3 & 4：跨轮合法消息不被永久去重、mailbox_deliveries 先读后投防重复唤醒、重复回复受跳数上限熔断。"""
    from ello.services.swarm.message_repository import BotMessageRepository, SwarmPeerDirectory
    from ello.services.swarm.wakeup import deliver_mailbox_via_scheduler

    home = tmp_path / "ello_home"
    db = Database(home, _Clock())
    realtime = RealtimeHub()
    task_registry = RunTaskRegistry()
    scheduler: RunScheduler | None = None
    mailbox: MailboxService | None = None
    try:
        await db.init()
        store = DagJsonlSessionStore(home / "sessions")
        journal = SessionJournal(db, store)
        runner = _RecordingRunner()
        scheduler = RunScheduler(
            db=db,
            journal=journal,
            runner=runner,
            realtime=realtime,
            task_registry=task_registry,
        )
        mailbox = MailboxService(db=db, scheduler=scheduler, realtime=realtime, max_thread_hops=2)
        msg_repo = BotMessageRepository(db)
        peers = SwarmPeerDirectory(db)
        bot_repo = BotRepository(db)
        sess_repo = SessionRepository(db)

        bot_a = await bot_repo.create(handle="bot-a", display_name="Bot A")
        bot_b = await bot_repo.create(handle="bot-b", display_name="Bot B")
        sess_a = await sess_repo.create(session_kind="home", bot_id=bot_a.id, harness_id="native")
        sess_b = await sess_repo.create(session_kind="home", bot_id=bot_b.id, harness_id="native")
        await journal.init_session(sess_a.id, cwd=str(tmp_path), agent=bot_a.handle, model="dummy")
        await journal.init_session(sess_b.id, cwd=str(tmp_path), agent=bot_b.handle, model="dummy")

        # 1) 同 caller_run_id 内重复发送被去重；换新 caller_run_id（下一轮）或原消息被消费后可正常再发
        r1 = await mailbox.send_message(
            from_bot_id=bot_a.id,
            from_session_id=sess_a.id,
            to=sess_b.id,
            kind="handoff",
            payload={"body": "请复审"},
            swarm_id="swm_dedupe",
            caller_run_id="run_turn_1",
        )
        r1_dup = await mailbox.send_message(
            from_bot_id=bot_a.id,
            from_session_id=sess_a.id,
            to=sess_b.id,
            kind="handoff",
            payload={"body": "请复审"},
            swarm_id="swm_dedupe",
            caller_run_id="run_turn_1",
        )
        assert r1_dup.delivery_disposition == "deduplicated"
        assert r1_dup.message.id == r1.message.id

        r2_next_turn = await mailbox.send_message(
            from_bot_id=bot_a.id,
            from_session_id=sess_a.id,
            to=sess_b.id,
            kind="handoff",
            payload={"body": "请复审"},
            swarm_id="swm_dedupe",
            caller_run_id="run_turn_2",
        )
        assert r2_next_turn.delivery_disposition != "deduplicated"
        assert r2_next_turn.message.id != r1.message.id

        # 2) mailbox_deliveries 先读后投：同一 (session_id, message_id) 重复投递只触发 1 次 submit_message
        raw_msg = await msg_repo.create(
            swarm_id="swm_dedupe",
            from_session_id=sess_a.id,
            from_bot_id=bot_a.id,
            to_session_id=sess_b.id,
            to_bot_id=bot_b.id,
            kind="handoff",
            payload={"body": "idempotent delivery check"},
            status="pending",
        )
        before_submits = len(runner.requests)
        _, _, disp_first, _ = await deliver_mailbox_via_scheduler(
            raw_msg,
            peers=peers,
            scheduler=scheduler,
            msg_repo=msg_repo,
        )
        _, _, disp_second, _ = await deliver_mailbox_via_scheduler(
            raw_msg,
            peers=peers,
            scheduler=scheduler,
            msg_repo=msg_repo,
        )
        for _ in range(100):
            if scheduler.active_run_id(sess_b.id) is None:
                break
            await asyncio.sleep(0.02)
        assert disp_first != "already_delivered"
        assert disp_second == "already_delivered"
        assert len(runner.requests) - before_submits == 1

        # 3) 对同一 question 重复调用超过 max_thread_hops 次 reply_message 必须触发 400 MAILBOX_HOP_LIMIT_EXCEEDED
        q = await mailbox.ask_peer(
            from_bot_id=bot_a.id,
            from_session_id=sess_a.id,
            to=sess_b.id,
            question="Repeat reply check",
            swarm_id="swm_dedupe",
            wait=False,
        )
        await mailbox.reply_message(
            from_bot_id=bot_b.id,
            from_session_id=sess_b.id,
            reply_to_msg_id=q.message.id,
            body="reply 1",
        )
        await mailbox.reply_message(
            from_bot_id=bot_b.id,
            from_session_id=sess_b.id,
            reply_to_msg_id=q.message.id,
            body="reply 2",
        )
        with pytest.raises(SwarmError) as exc_repeat:
            await mailbox.reply_message(
                from_bot_id=bot_b.id,
                from_session_id=sess_b.id,
                reply_to_msg_id=q.message.id,
                body="reply 3 must fail",
            )
        assert exc_repeat.value.http_status == 400
        assert exc_repeat.value.public_code == "MAILBOX_HOP_LIMIT_EXCEEDED"
    finally:
        if mailbox is not None:
            mailbox.close()
        if scheduler is not None:
            scheduler.cancel_pending_timers()
        await _drain_registry_cleanly(task_registry)
        await realtime.close()
        await db.close()


async def test_reassign_isolation_cross_dispatch_queue_restore_and_full_access_e2e(tmp_path: Path) -> None:
    """回归阻塞项 5：reassign 独立会话隔离、跨 dispatch 禁 steer 且出队恢复完整上下文、full_access 端到端 403/放行。"""
    from ello.api.internal import RunTokenRegistry
    from ello.assembly.bridges import HarnessRegistryRunner
    from ello.models import RunRow
    from ello.services.harness import HarnessRegistry
    from ello.services.inbox import InboxService
    from ello.services.permissions import PermissionEngine

    home = tmp_path / "ello_home"
    db = Database(home, _Clock())
    realtime = RealtimeHub()
    task_registry = RunTaskRegistry()
    try:
        await db.init()
        store = DagJsonlSessionStore(home / "sessions")
        journal = SessionJournal(db, store)
        runner = _RecordingRunner(delay=0.15)
        scheduler = RunScheduler(
            db=db,
            journal=journal,
            runner=runner,
            realtime=realtime,
            task_registry=task_registry,
        )
        swarm = SwarmService(db=db, scheduler=scheduler, realtime=realtime)
        bot_repo = BotRepository(db)
        sess_repo = SessionRepository(db)

        lead = await bot_repo.create(handle="lead-r5", display_name="Lead R5")
        worker_a = await bot_repo.create(handle="worker-a", display_name="Worker A")
        await bot_repo.create(handle="worker-b", display_name="Worker B")
        lead_sess = await sess_repo.create(session_kind="home", bot_id=lead.id, harness_id="native")
        await journal.init_session(lead_sess.id, cwd=str(tmp_path), agent=lead.handle, model="dummy")

        # 1) reassign_task 给同 Swarm 已有任务的 @worker-b 必须分配全新独立 delegation 会话
        t1 = await swarm.spawn_task(
            coordinator_session_id=lead_sess.id,
            coordinator_bot_id=lead.id,
            to="@worker-b",
            title="Existing Worker B Task",
            dispatch_run=False,
        )
        t2 = await swarm.spawn_task(
            coordinator_session_id=lead_sess.id,
            coordinator_bot_id=lead.id,
            to="@worker-a",
            title="Reassigned Task",
            swarm_id=t1.task.swarm_id,
            dispatch_run=False,
        )
        reassigned = await swarm.reassign_task(
            task_id=t2.task.id,
            to="@worker-b",
            caller_session_id=lead_sess.id,
            caller_bot_id=lead.id,
            dispatch_run=False,
        )
        assert reassigned.target.session_id != t1.target.session_id
        assert reassigned.target.session_id != t2.target.session_id

        # 2) 活跃 Run (dsp_1) 期间以 delivery_mode="steer" 投递 dsp_2 必须禁 steer 转 queued，出队完整恢复上下文
        shared_sess = await sess_repo.create(session_kind="delegation", bot_id=worker_a.id, harness_id="native")
        await journal.init_session(shared_sess.id, cwd=str(tmp_path), agent=worker_a.handle, model="dummy")
        sub1 = await scheduler.submit_message(
            shared_sess.id,
            RunInputItem(input_id="in_dsp_1", text="run 1"),
            delivery_mode="auto",
            trigger_kind="delegation",
            priority=60,
            swarm_id="swm_q",
            dispatch_id="dsp_1",
            traceparent="00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
        )
        assert sub1.disposition == "started"
        sub2 = await scheduler.submit_message(
            shared_sess.id,
            RunInputItem(input_id="in_dsp_2", text="run 2"),
            delivery_mode="steer",
            trigger_kind="delegation",
            priority=75,
            swarm_id="swm_q",
            dispatch_id="dsp_2",
            traceparent="00-11111111111111111111111111111111-2222222222222222-01",
        )
        assert sub2.disposition == "queued"

        for _ in range(150):
            if len([r for r in runner.requests if r.session_id == shared_sess.id]) >= 2 and (
                scheduler.active_run_id(shared_sess.id) is None
            ):
                break
            await asyncio.sleep(0.02)
        shared_reqs = [r for r in runner.requests if r.session_id == shared_sess.id]
        assert len(shared_reqs) == 2
        assert shared_reqs[1].swarm_id == "swm_q"
        assert shared_reqs[1].dispatch_id == "dsp_2"
        assert shared_reqs[1].trace_id == "11111111111111111111111111111111"

        # 3) HarnessRegistryRunner.start(permission_mode="full_access") 端到端 403 落库与开启后放行
        mem = MemoryCoordinator(db, home)
        inbox = InboxService(db, hub=realtime)
        claude = ClaudeHarness()
        registry = HarnessRegistry((claude,), realtime_hub=realtime)
        denied_runner = HarnessRegistryRunner(
            db=db,
            home=home,
            harness_registry=registry,
            token_registry=RunTokenRegistry(),
            permission_engine=PermissionEngine(),
            inbox_service=inbox,
            memory_coordinator=mem,
            bridge_url_provider=lambda: None,
            allow_full_access=False,
        )
        denied_scheduler = RunScheduler(
            db=db,
            journal=journal,
            runner=denied_runner,
            realtime=realtime,
            task_registry=task_registry,
        )
        fa_bot = await bot_repo.create(
            handle="fa-bot",
            display_name="FA Bot",
            default_harness_id="claude",
            default_permission_mode="full_access",
        )
        fa_sess = await sess_repo.create(session_kind="home", bot_id=fa_bot.id, harness_id="claude")
        await journal.init_session(fa_sess.id, cwd=str(tmp_path), agent=fa_bot.handle, model="dummy")
        fa_sub = await denied_scheduler.submit_message(
            fa_sess.id,
            RunInputItem(input_id="in_fa_denied", text="try full access"),
        )
        assert fa_sub.run_id is not None
        for _ in range(100):
            if denied_scheduler.active_run_id(fa_sess.id) is None:
                break
            await asyncio.sleep(0.02)
        async with db.read_session() as read_db:
            fa_run = await read_db.get(RunRow, fa_sub.run_id)
            assert fa_run is not None
            assert fa_run.status == "failed"
            assert fa_run.error_code == "HARNESS_FULL_ACCESS_FORBIDDEN"
            assert fa_run.error_message is not None and "config.toml" in fa_run.error_message
            assert "\\n" not in fa_run.error_message
            fa_nodes = list(
                (
                    await read_db.execute(
                        select(SessionNodeRow).where(
                            SessionNodeRow.session_id == fa_sess.id,
                            SessionNodeRow.run_id == fa_sub.run_id,
                        )
                    )
                )
                .scalars()
                .all()
            )
            assert any(n.kind == "run.started" for n in fa_nodes)
            assert any(n.kind == "run.ended" for n in fa_nodes)
        fa_records = await journal.read_active_records(fa_sess.id)
        ended_recs = [r for r in fa_records if r.kind == "run.ended" and r.data.run_id == fa_sub.run_id]
        assert len(ended_recs) == 1
        assert ended_recs[0].data.status == "failed"
        assert ended_recs[0].data.error_message is not None
        assert "HARNESS_FULL_ACCESS_FORBIDDEN" in ended_recs[0].data.error_message
    finally:
        await _drain_registry_cleanly(task_registry)
        await realtime.close()
        await db.close()


def test_claude_parser_reconciles_result_usage_when_assistant_frames_zero(tmp_path: Path) -> None:
    """回归真机 E1：中间 assistant 帧为全 0 占位 usage 时，末尾 result.usage 必须真实回填总用量与 context.tokens。"""
    from ello.services.harness.claude_parser import translate_claude_ndjson_event
    from ello.services.harness.subprocess_exec import SubprocessStreamState
    from ello.services.realtime import SessionEventType

    req = HarnessRunRequest(
        run_id="run_glm54",
        session_id="sess_glm54",
        bot_id="bot_glm54",
        boundary=ExecutionBoundary(cwd=tmp_path, roots=(tmp_path,)),
        agent_spec=AgentSpec(name="glm-bot", prompt=""),
        model="zai/glm-5.4[1m]",
    )
    state = SubprocessStreamState()

    def _identity_output(_tool: str, content: Any) -> Any:
        return content

    # 模拟 zai/glm-5.4[1m] 中间多帧 assistant 带全 0 占位 usage
    for idx in range(3):
        zero_frame: dict[str, Any] = {
            "type": "assistant",
            "message": {
                "model": "zai/glm-5.4[1m]",
                "content": [{"type": "text", "text": f"chunk-{idx}"}],
                "usage": {"input_tokens": 0, "output_tokens": 0},
            },
        }
        evs = translate_claude_ndjson_event(
            zero_frame,
            req,
            state,
            default_context_window=1_000_000,
            redact_output=_identity_output,
            redact_text=lambda s: s,
        )
        assert not any(e.event == SessionEventType.CONTEXT_UPDATED for e in evs)

    assert state.requests == 0
    assert state.prompt_tokens == 0

    # 末尾 result 帧携带真实 usage 与 modelUsage
    result_frame: dict[str, Any] = {
        "type": "result",
        "subtype": "success",
        "is_error": False,
        "num_turns": 2,
        "result": "done",
        "usage": {
            "input_tokens": 19246,
            "cache_read_input_tokens": 512,
            "output_tokens": 3,
        },
        "modelUsage": {
            "zai/glm-5.4[1m]": {
                "inputTokens": 19246,
                "outputTokens": 3,
                "cacheReadInputTokens": 512,
                "contextWindow": 1_000_000,
            }
        },
    }
    final_evs = translate_claude_ndjson_event(
        result_frame,
        req,
        state,
        default_context_window=1_000_000,
        redact_output=_identity_output,
        redact_text=lambda s: s,
    )
    ctx_evs = [e for e in final_evs if e.event == SessionEventType.CONTEXT_UPDATED]
    assert len(ctx_evs) == 1
    assert state.requests == 1
    assert state.prompt_tokens == 19246
    assert state.cache_read_tokens == 512
    assert state.completion_tokens == 3
    assert state.context is not None
    assert state.context.tokens == 19246 + 512 + 3
    assert state.context.window == 1_000_000
