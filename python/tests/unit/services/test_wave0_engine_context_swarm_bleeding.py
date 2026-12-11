# pyright: strict
"""Wave 0 后端止血专项测试：四引擎上下文注入、Native 工具装配与单写者、Swarm 防串台与唤醒、安全与 SQL 降噪。"""

from __future__ import annotations

import asyncio
import io
import logging
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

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
        assert len(expected_names) == 15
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
        await task_registry.drain_with_deadline(2.0)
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
