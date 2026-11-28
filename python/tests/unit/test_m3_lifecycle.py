"""M3 生命周期、Supervisor、Typer CLI 与服务领域回归测试。"""

import asyncio
import os
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import Any
from unittest.mock import AsyncMock, MagicMock
from zoneinfo import ZoneInfo

import pytest
from loguru import logger
from typer.testing import CliRunner

from ello.agents import AgentCatalog
from ello.assembly import Paths, build
from ello.cli.serve import app as cli_app
from ello.connectors import ConnectorSender, Delivery, DeliveryError
from ello.core.lock import InstanceLock
from ello.core.settings import ElloConfig, MemoryPolicy, OutboxConfig, PermissionsConfig, QuietHours, TimersConfig
from ello.core.supervisor import Supervisor
from ello.db import Database, utc
from ello.harness import HarnessResult, ModelEvent
from ello.repositories import ApprovalRepository, OutboxRepository, RunRepository, SessionRepository, TimerRepository
from ello.services.boundary import process_env
from ello.services.delegation import Delegate, DelegateArgs
from ello.services.inbox import Inbox
from ello.services.memory.extract import select_window
from ello.services.memory.service import MemoryService
from ello.services.memory.state import read_state
from ello.services.outbox import Outbox
from ello.services.permissions import Approvals
from ello.services.shell import Shell
from ello.services.streams import Drafts
from ello.services.timers import Timers
from ello.services.worker import Worker, should_force_finish
from ello_agent import AgentRuntime, TaskRegistry, UsageTotals
from ello_agent.environment import LocalEnvironment
from ello_agent.errors import ToolError
from ello_agent.memory import MemoryStore
from ello_agent.models import StaticResolver
from ello_agent.session import JsonlSessionStore
from ello_agent.tools import FileReadState, ToolContext
from tests.support import Models


class _FixedClock:
    def __init__(self, current: datetime) -> None:
        self.current = current

    def __call__(self) -> datetime:
        return self.current


class _FakeSender(ConnectorSender):
    name = "feishu"
    dedupe_window = None

    def __init__(self, outcomes: list[str | Exception]) -> None:
        self._outcomes = list(outcomes)

    def split(self, text: str) -> list[str]:
        return [part for part in text.split("|") if part]

    async def send(self, delivery: Delivery) -> str | None:
        outcome = self._outcomes.pop(0)
        if isinstance(outcome, Exception):
            raise outcome
        return outcome


async def test_supervisor_restarts_with_backoff_and_reports_fatal() -> None:
    attempts = 0
    fatal_calls: list[tuple[str, BaseException | None]] = []

    async def flaky() -> None:
        nonlocal attempts
        attempts += 1
        if attempts < 3:
            raise RuntimeError("transient")
        await asyncio.sleep(10)

    async def broken() -> None:
        raise ValueError("fatal boom")

    sup = Supervisor(on_fatal=lambda n, e: fatal_calls.append((n, e)), base_backoff=0.01, max_backoff=0.05)
    sup.add("flaky", flaky, restart="always")
    sup.add("broken", broken, restart="never", fatal=True)
    sup.start()
    try:
        for _ in range(50):
            if attempts >= 3 and fatal_calls:
                break
            await asyncio.sleep(0.02)
        assert attempts >= 3
        assert len(fatal_calls) == 1
        assert fatal_calls[0][0] == "broken"
        assert isinstance(sup.fatal_error, ValueError)
    finally:
        await sup.stop()


def test_typer_cli_commands(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    home = tmp_path / "home"
    home.mkdir()
    (home / "config.toml").write_text(
        '[api]\nhost = "127.0.0.1"\nport = 8765\n'
        '[models.roles]\nprimary = "p"\n'
        '[models.profiles.p]\napi_model = "gpt-4o"\nbase_url = "http://127.0.0.1:1/v1"\napi_key = "k"\n'
    )
    monkeypatch.setenv("ELLO_HOME", str(home))
    runner = CliRunner()

    help_res = runner.invoke(cli_app, ["--help"])
    assert help_res.exit_code == 0
    for cmd in ("serve", "token", "db", "config", "doctor"):
        assert cmd in help_res.output

    assert runner.invoke(cli_app, ["token"]).exit_code == 1
    (home / "run").mkdir()
    (home / "run" / "api.token").write_text("tok-123\n")
    tok_res = runner.invoke(cli_app, ["token"])
    assert tok_res.exit_code == 0 and tok_res.output.strip() == "tok-123"

    cfg_res = runner.invoke(cli_app, ["config", "check"])
    assert cfg_res.exit_code == 0 and "127.0.0.1:8765" in cfg_res.output

    db_res = runner.invoke(cli_app, ["db", "migrate"])
    assert db_res.exit_code == 0 and (home / "ello.db").is_file()

    doc_res = runner.invoke(cli_app, ["doctor"])
    assert doc_res.exit_code in (0, 1)
    assert "[OK] config:" in doc_res.output
    assert "[OK] db:" in doc_res.output


def test_instance_lock_closes_fd_on_pwrite_error(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    lock_path = tmp_path / "serve.lock"
    closed_fds: list[int] = []
    real_close = os.close

    def track_close(fd: int) -> None:
        closed_fds.append(fd)
        real_close(fd)

    def fail_pwrite(_fd: int, _data: bytes, _offset: int) -> int:
        raise OSError("disk full")

    monkeypatch.setattr(os, "close", track_close)
    monkeypatch.setattr(os, "pwrite", fail_pwrite)

    with pytest.raises(OSError, match="disk full"):
        InstanceLock.acquire(lock_path)
    assert len(closed_fds) == 1
    assert InstanceLock.is_free(lock_path)


async def test_worker_stop_external_times_out_without_deadlock(tmp_path: Path) -> None:
    db = Database(tmp_path)
    await db.init()
    try:
        inbox = Inbox(db)
        outbox = Outbox(db, OutboxConfig(), QuietHours(), ZoneInfo("UTC"))
        config = ElloConfig()
        paths = Paths(tmp_path)
        assembly = build(paths, resolver=Models())
        try:
            worker = Worker(
                db,
                inbox,
                outbox,
                {},
                assembly.deps,
                Drafts(),
                0.0,
                ZoneInfo("UTC"),
                config,
                assembly.credentials,
            )
            sid = "ext-session-1"
            await SessionRepository(db).create(sid=sid, agent="claude-coder", harness="claude-code", cwd=str(tmp_path))
            await RunRepository(db).create(sid)
            await asyncio.wait_for(worker.stop_external(timeout=0.05), timeout=1.0)
        finally:
            await assembly.close()
    finally:
        await db.close()


async def test_shell_close_isolates_cleanup_failures(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    (tmp_path / "config.toml").write_text("[memory]\nenabled = false\n")
    assembly = build(Paths(tmp_path), resolver=Models())
    shell = Shell(assembly)
    await shell.start()

    closed = {"assembly": False, "db": False}
    orig_assembly_close = assembly.close
    orig_db_close = shell.db.close

    async def broken_stop_external(*, timeout: float = 10.0) -> None:
        raise RuntimeError(f"boom {timeout}")

    async def tracked_assembly_close() -> None:
        closed["assembly"] = True
        await orig_assembly_close()

    async def tracked_db_close() -> None:
        closed["db"] = True
        await orig_db_close()

    monkeypatch.setattr(shell.worker, "stop_external", broken_stop_external)
    monkeypatch.setattr(assembly, "close", tracked_assembly_close)
    monkeypatch.setattr(shell.db, "close", tracked_db_close)

    await shell.close()
    assert closed == {"assembly": True, "db": True}


async def test_timers_tick_isolates_per_timer_errors(tmp_path: Path) -> None:
    now = datetime(2026, 1, 1, 12, 0, tzinfo=UTC)
    clock = _FixedClock(now)
    db = Database(tmp_path, clock)
    await db.init()
    try:
        inbox = Inbox(db)
        timers = Timers(inbox, TimersConfig(), ZoneInfo("UTC"))
        sid = await inbox.create_session("t")
        repo = TimerRepository(db)
        await repo.create(
            kind="followup",
            name=None,
            prompt="broken",
            session_id=None,
            cron=None,
            timezone=None,
            next_fire_at=utc(now - timedelta(seconds=10)),
            created_by="agent",
        )
        good = await repo.create(
            kind="followup",
            name=None,
            prompt="good",
            session_id=sid,
            cron=None,
            timezone=None,
            next_fire_at=utc(now - timedelta(seconds=5)),
            created_by="agent",
        )
        await timers.tick()
        refreshed = await repo.get(good.id)
        assert refreshed is not None and refreshed.status == "done"
    finally:
        await db.close()


async def test_outbox_send_message_fallback_and_multipart_reset(tmp_path: Path) -> None:
    now = datetime(2026, 1, 1, 12, 0, tzinfo=UTC)
    clock = _FixedClock(now)
    db = Database(tmp_path, clock)
    await db.init()
    try:
        inbox = Inbox(db)
        outbox = Outbox(db, OutboxConfig(), QuietHours(), ZoneInfo("UTC"))
        sender = _FakeSender([DeliveryError("rejected", retryable=True), "ext-0", "ext-1"])
        outbox.senders["feishu"] = sender

        sid = await inbox.create_session("outbox")
        await inbox.write("feishu", "m1", "owner.message", sid, {"text": "hi", "reply_to": "om_1"})
        runs = RunRepository(db)
        rid2 = await runs.create(sid, attempt=1)
        await runs.set_attended(rid2)
        await ApprovalRepository(db).create(
            session_id=sid,
            run_id=rid2,
            call_id="c1",
            tool="send_message",
            arguments="{}",
            args_hash="h",
            summary="s",
            read_version=None,
        )
        sent = await outbox.send_message(rid2, "c1", "part0|part1")
        assert sent["channel"] == "feishu"

        oid = sent["outbox_id"]
        assert await outbox.tick() is True
        row_after_fail = await OutboxRepository(db).get(oid)
        assert row_after_fail is not None and row_after_fail.attempts == 1

        clock.current = now + timedelta(seconds=20)
        assert await outbox.tick() is True
        row_after_part0 = await OutboxRepository(db).get(oid)
        assert row_after_part0 is not None
        assert row_after_part0.attempts == 0
        assert row_after_part0.error is None
        assert row_after_part0.status == "pending"

        assert await outbox.tick() is True
        row_after_part1 = await OutboxRepository(db).get(oid)
        assert row_after_part1 is not None and row_after_part1.status == "sent"
    finally:
        await db.close()


async def test_worker_facade_merge_window_does_not_block_ready_facade_and_cancel_validates_db(tmp_path: Path) -> None:
    now = datetime(2026, 1, 1, 12, 0, tzinfo=UTC)
    clock = _FixedClock(now)
    db = Database(tmp_path, clock)
    await db.init()
    try:
        inbox = Inbox(db)
        outbox = Outbox(db, OutboxConfig(), QuietHours(), ZoneInfo("UTC"))
        assembly = build(Paths(tmp_path), resolver=Models())
        try:
            worker = Worker(
                db,
                inbox,
                outbox,
                {},
                assembly.deps,
                Drafts(),
                2.0,
                UTC,
                ElloConfig(),
                assembly.credentials,
            )
            assert await worker.cancel("nonexistent-run") is False
            assert "nonexistent-run" not in worker.cancel_on_start

            sid1 = await inbox.create_session("s1")
            sid2 = await inbox.create_session("s2")
            await inbox.write("app", "e1", "owner.message", sid1, {"text": "wait merge"})
            await inbox.write("timer", "e2", "timer.due", sid2, {"prompt": "ready now"})

            launched: list[str] = []

            async def fake_launch(sid: str, _rid: str, _rows: list[Any], *, resume: bool = False) -> None:
                launched.append(sid)

            worker.launch = fake_launch  # type: ignore[method-assign]
            await worker.tick()
            assert launched == [sid2]
        finally:
            await assembly.close()
    finally:
        await db.close()


def test_should_force_finish_shared_logic() -> None:
    res_ok = HarnessResult("completed", "ok", None, UsageTotals())
    res_a0004 = HarnessResult("failed", None, None, UsageTotals(), "A0004", "bad model")
    assert should_force_finish(res_ok, [], "r1", external=True) is True
    assert should_force_finish(res_ok, [], "r1", external=False) is False
    assert should_force_finish(res_a0004, [], "r1", external=False) is True


def test_drafts_resets_on_run_id_switch_and_boundary_skips_missing_models_json(tmp_path: Path) -> None:
    drafts = Drafts()
    drafts.publish("s1", "r1", ModelEvent("text", 0, "old "))
    drafts.publish("s1", "r2", ModelEvent("text", 0, "new"))
    full = drafts.full("s1")
    assert full["run_id"] == "r2"
    assert full["items"] == [{"kind": "text", "item_index": 0, "text": "new"}]

    warnings: list[str] = []
    sink_id = logger.add(lambda msg: warnings.append(str(msg)), level="WARNING")
    try:
        process_env(tmp_path, ElloConfig(), "workspace")
    finally:
        logger.remove(sink_id)
    assert not any("models.json" in w for w in warnings)


async def test_approvals_gate_skips_paused_feishu_and_delegate_rejects_missing_call_id(tmp_path: Path) -> None:
    db = Database(tmp_path)
    await db.init()
    try:
        inbox = Inbox(db)
        outbox = Outbox(db, OutboxConfig(), QuietHours(), ZoneInfo("UTC"))
        outbox.senders["feishu"] = _FakeSender([])
        outbox.paused.add("feishu")
        approvals = Approvals(inbox, outbox, PermissionsConfig(ask_tools=("bash",)))
        sid = await inbox.create_session("perm")
        rid = await RunRepository(db).create(sid)
        msg = await approvals.gate(sid, rid, {"name": "bash", "call_id": "c1", "arguments": '{"command":"ls"}'})
        assert msg is not None
        row = await OutboxRepository(db).get_by_idem_key("approval:1")
        assert row is not None and row.channel == "app"

        worker = MagicMock()
        worker.db = db
        catalog = AgentCatalog(tmp_path / "agents")
        tool = Delegate(worker, catalog, sid)
        ctx = ToolContext(
            agent_id="ello",
            task_registry=TaskRegistry(),
            file_state=FileReadState(),
            environment=LocalEnvironment(tmp_path),
            call_id="",
        )
        with pytest.raises(ToolError, match="缺少工具调用 ID"):
            await tool.call(DelegateArgs(action="start", agent="coder", task="hi"), ctx)
    finally:
        await db.close()


async def test_memory_drain_cancels_residual_idle_and_select_window_empty(tmp_path: Path) -> None:
    assert select_window([], 7) == select_window((), 7)
    empty = select_window([], 7)
    assert empty.messages == () and empty.end_seq == 7 and empty.wrote_memory is False

    store = MemoryStore(tmp_path / "memory")
    runtime = AgentRuntime(model_resolver=StaticResolver(AsyncMock()))
    sessions = JsonlSessionStore(tmp_path / "sessions")
    svc = MemoryService(
        store,
        policy=MemoryPolicy(enabled=True, extract=True, extract_idle_minutes=10.0),
        model="primary",
        runtime=runtime,
        sessions=sessions,
        environment=lambda cwd: LocalEnvironment(cwd),
    )

    async def slow_extract(_sid: str) -> None:
        svc.idle("late-session")
        await asyncio.sleep(10)

    svc._extract = slow_extract  # type: ignore[method-assign]
    svc.schedule("running-session")
    await asyncio.sleep(0.02)
    await svc.drain(timeout=0.05)

    assert not svc._idle
    state = await read_state(store)
    assert "late-session" in state.pending
    assert "running-session" in state.pending
