"""Antigravity（agy CLI）Harness 的离线单元测试与集成测试。"""

from __future__ import annotations

import asyncio
import json
import os
import sqlite3
import sys
from contextlib import closing
from pathlib import Path
from uuid import uuid4

import pytest
from pydantic import ValidationError

from ello.assembly import Paths, build
from ello.core.antigravity_config import AntigravityConfig
from ello.core.settings import ElloConfig
from ello.harness import ExecutionBoundary, HarnessRequest, RunInput, antigravity
from ello.harness.antigravity import AntigravityRun, resolve_antigravity_bin
from ello.harness.raw import ANTIGRAVITY_FORMAT
from ello.services.boundary import resolve_boundary
from ello.services.recovery import recover
from ello.services.shell import Shell
from ello_agent import AgentDefinition
from ello_agent.messages import Message
from ello_agent.models import ScriptedCompletion, StaticResolver
from ello_agent.session import RunStartedData, SessionHeader
from tests.support import db_exec, db_one, db_query, db_scalar
from tests.test_delegation import delegate, finish, make_shell, until
from tests.test_shell import Clock, client_for, reply


def test_antigravity_config_validation() -> None:
    cfg = AntigravityConfig()
    assert cfg.bin == "agy"
    assert cfg.mode == "auto"
    assert cfg.dangerously_skip_permissions is True
    assert cfg.timeout == -1

    custom = AntigravityConfig(
        bin="/usr/local/bin/agy",
        mode="accept-edits",
        dangerously_skip_permissions=False,
        model="gemini-4-hydrogen-low",
        effort="medium",
        timeout=30.0,
        env_pass=("FOO",),
    )
    assert custom.model == "gemini-4-hydrogen-low"
    assert custom.effort == "medium"

    with pytest.raises(ValidationError):
        AntigravityConfig(timeout=0)
    with pytest.raises(ValidationError):
        AntigravityConfig(timeout=-2)
    with pytest.raises(ValidationError):
        AntigravityConfig.model_validate({"unknown_key": 1})


def test_resolve_antigravity_bin_fallback_to_local_bin(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    fake_home = tmp_path / "home"
    local_bin = fake_home / ".local" / "bin"
    local_bin.mkdir(parents=True)
    agy_path = local_bin / "agy"
    agy_path.write_text("#!/bin/sh\nexit 0\n")
    agy_path.chmod(0o700)
    monkeypatch.setenv("HOME", str(fake_home))

    assert resolve_antigravity_bin("agy", path="/nonexistent") == str(agy_path)
    assert resolve_antigravity_bin("custom-agy", path="/nonexistent") == "custom-agy"

    agy_path.chmod(0o600)
    assert resolve_antigravity_bin("agy", path="/nonexistent") == "agy"


def test_antigravity_safe_redaction(tmp_path: Path) -> None:
    boundary = ExecutionBoundary(
        mode="workspace",
        cwd=tmp_path,
        roots=(tmp_path,),
        env={
            "FLAG_TOKEN": "1",
            "SHORT_KEY": "abc",
            "API_TOKEN": "secret-token",
            "LONG_API_TOKEN": "secret-token-extended",
        },
    )
    req = HarnessRequest(
        session_id="s1",
        run_id="r1",
        harness_ref=None,
        definition=AgentDefinition(name="agy-coder", prompt="p", harness="antigravity"),
        inputs=(RunInput("i1", "hi"),),
        cwd=tmp_path,
        boundary=boundary,
        raw=None,
        model=None,
    )
    run = object.__new__(AntigravityRun)
    run.req = req

    redacted = run._safe("status=1 short=abc key=sk-abc123 val=secret-token-extended and secret-token")
    assert "status=1" in redacted
    assert "short=abc" in redacted
    assert "sk-***" in redacted
    assert "secret-token" not in redacted
    assert "-extended" not in redacted
    assert redacted.endswith("val=*** and ***")


def test_antigravity_boundary_and_env_pass(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    (tmp_path / "workspace").mkdir()
    extra_dir = tmp_path / "extra"
    extra_dir.mkdir()
    monkeypatch.setenv("AGY_PASS", "ok-value")
    monkeypatch.setenv("ELLO_API_TOKEN", "should-strip")
    cfg = ElloConfig.model_validate(
        {
            "execution": {"grants": [str(extra_dir)]},
            "harness": {"antigravity": {"env_pass": ["AGY_PASS", "ELLO_API_TOKEN"]}},
        }
    )
    definition = AgentDefinition(name="agy-coder", harness="antigravity")
    bound = resolve_boundary(tmp_path, cfg, definition)
    assert extra_dir.resolve() in bound.roots
    assert bound.env.get("AGY_PASS") == "ok-value"
    assert "ELLO_API_TOKEN" not in bound.env


async def test_antigravity_roundtrip_multiturn_and_http(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("ELLO_API_TOKEN", uuid4().hex)
    monkeypatch.setenv("CHILD_AUTH", uuid4().hex)
    extra_grant = tmp_path / "extra-root"
    extra_grant.mkdir()
    s = make_shell(
        tmp_path,
        extra=(f'model="gemini-4-hydrogen-low"\neffort="medium"\n[execution]\ngrants=["{extra_grant}"]'),
    )
    parent = await s.inbox.create_session("父")
    child = (await delegate(s, parent, agent="agy-coder", task="-leading dash task"))["child_session_id"]
    async with client_for(s) as c:
        assert (await c.get(f"sessions/{child}/raw")).status_code == 404
        await s.worker.tick()
        await delegate(s, parent, "next", agent="agy-coder", task="follow up", continue_session=child)
        assert db_scalar(s, "SELECT status FROM events WHERE external_id LIKE '%:next'") == "pending"
        await finish(s, child)
        await finish(s, child)

        raw_resp = (await c.get(f"sessions/{child}/raw")).json()
        assert raw_resp["format"] == ANTIGRAVITY_FORMAT
        rows = raw_resp["lines"]
        assert len(rows) == 10
        first, text, step_tool, step_resp, result_row, second = rows[:6]
        init = first["line"]
        assert init["args"][:8] == [
            "--output-format",
            "stream-json",
            "--input-format",
            "text",
            "--dangerously-skip-permissions",
            "--model",
            "gemini-4-hydrogen-low",
            "--effort",
        ]
        assert init["args"][8] == "medium"
        assert "--add-dir" in init["args"] and str(extra_grant.resolve()) in init["args"]
        assert init["args"][-1].startswith("-p=")
        assert "在指定的执行目录内完成分派任务" in init["text"]
        assert "-leading dash task" in init["text"]
        assert "ELLO_API_TOKEN" not in init["env"] and "CHILD_AUTH" in init["env"]
        assert init["sid"] == child and init["rid"] == first["run_id"]
        assert text["format"] == "text" and text["text"] == "not json"
        assert step_tool["format"] == ANTIGRAVITY_FORMAT and step_resp["format"] == ANTIGRAVITY_FORMAT
        assert result_row["line"]["event"] == "result"

        second_init = second["line"]
        assert "--conversation" in second_init["args"]
        conv_idx = second_init["args"].index("--conversation")
        assert second_init["args"][conv_idx + 1] == "agy-persisted"
        assert "follow up" in second_init["text"]
        assert "在指定的执行目录内完成分派任务" not in second_init["text"]

        compact = (await c.get(f"sessions/{child}/records")).json()["records"]
        assert [r["kind"] for r in compact] == ["session.created"] + 2 * ["run.started", "item", "item", "run.ended"]
        # Usage uses per-step usage (5, 6, 1) instead of cumulative result.usage (99, 99, 99)
        assert compact[-1]["data"]["usage"] == dict(
            requests=1, tool_calls=1, prompt_tokens=5, completion_tokens=6, cache_read_tokens=1, cache_write_tokens=0
        )
        [view] = (await c.get(f"sessions?parent={parent}")).json()["items"]
        assert view["raw_format"] == ANTIGRAVITY_FORMAT
    if parent in s.worker.running:
        await finish(s, parent)
    await s.db.close()


async def test_antigravity_mode_flag_when_not_bypass(tmp_path: Path) -> None:
    s = make_shell(tmp_path, extra='dangerously_skip_permissions=false\nmode="accept-edits"')
    parent = await s.inbox.create_session("父")
    child = (await delegate(s, parent, agent="agy-coder", task="check mode"))["child_session_id"]
    await s.worker.tick()
    await finish(s, child)
    async with client_for(s) as c:
        rows = (await c.get(f"sessions/{child}/raw")).json()["lines"]
    args = rows[0]["line"]["args"]
    assert "--dangerously-skip-permissions" not in args
    assert "--mode" in args and args[args.index("--mode") + 1] == "accept-edits"
    if parent in s.worker.running:
        await finish(s, parent)
    await s.db.close()


@pytest.mark.parametrize(
    "mode,expected", [("crash", "B2201"), ("fail-result", "B2201"), ("timeout", "B2004"), ("cancel", None)]
)
async def test_antigravity_terminal_states(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, mode: str, expected: str | None
) -> None:
    monkeypatch.setattr(antigravity, "GRACE", 0.05)
    deadlines: list[asyncio.Timeout] = []

    def deadline(seconds: float | None) -> asyncio.Timeout:
        timer = asyncio.timeout(seconds)
        deadlines.append(timer)
        return timer

    monkeypatch.setattr(antigravity, "_deadline", deadline)
    s = make_shell(tmp_path, extra="timeout=60" if mode == "timeout" else "")
    p = await s.inbox.create_session("父")
    sid = (await delegate(s, p, agent="agy-coder", task="ignore-term" if mode in {"cancel", "timeout"} else mode))[
        "child_session_id"
    ]
    await s.worker.tick()
    if mode in {"timeout", "cancel"}:
        await until(lambda: (tmp_path / "workspace/child.pid").is_file())
    if mode == "timeout":
        deadlines[0].reschedule(asyncio.get_running_loop().time())
    if mode == "cancel":
        await until(lambda: db_scalar(s, "SELECT harness_ref FROM sessions WHERE id=?", (sid,)))
        async with client_for(s) as c:
            assert (await c.post(f"sessions/{sid}/cancel")).json() == {"cancelled": True}
    await finish(s, sid)
    run = db_one(s, "SELECT * FROM runs WHERE session_id=?", (sid,))
    assert run is not None
    assert run["error_code"] == expected
    assert run["status"] == ("cancelled" if mode == "cancel" else "failed")
    if mode == "crash":
        assert "17" in run["error_message"] and "synthetic agy stderr" in run["error_message"]
    if mode in {"cancel", "timeout"}:
        assert (tmp_path / "workspace/term").is_file()
        with pytest.raises(ProcessLookupError):
            os.kill(run["harness_pid"], 0)
        with pytest.raises(ProcessLookupError):
            os.kill(int((tmp_path / "workspace/child.pid").read_text()), 0)
        with pytest.raises(ProcessLookupError):
            os.killpg(run["harness_pid"], 0)
    await finish(s, p)
    await s.db.close()


async def test_antigravity_missing_binary_returns_b2201(tmp_path: Path) -> None:
    (tmp_path / "config.toml").write_text(
        '[models]\nsource="file"\n[worker]\nmerge_window_seconds=0\n'
        '[quiet_hours]\nenabled=false\n[harness.antigravity]\nbin="/nonexistent/agy-missing-bin"\n'
    )
    s = Shell(build(Paths(tmp_path), resolver=StaticResolver(ScriptedCompletion(reply).resolved())), Clock())
    p = await s.inbox.create_session("父")
    sid = (await delegate(s, p, agent="agy-coder", task="run"))["child_session_id"]
    await s.worker.tick()
    await finish(s, sid)
    run = db_one(s, "SELECT status, error_code FROM runs WHERE session_id=?", (sid,))
    assert run is not None and tuple(run) == ("failed", "B2201")
    await finish(s, p)
    await s.db.close()


async def test_antigravity_orphan_recovery_and_shutdown_reap(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    s = make_shell(tmp_path)
    parent = await s.inbox.create_session("父")
    sid = (await delegate(s, parent, agent="agy-coder", task="等待"))["child_session_id"]
    rid = await s.worker.create_run(sid)
    await s.worker.claim(sid, rid)
    script = tmp_path / "fake-agy"
    script.write_text(
        f"#!{sys.executable}\nimport subprocess\n"
        "p = subprocess.Popen(['/bin/sleep', '60'])\nprint(p.pid, flush=True)\np.wait()\n"
    )
    proc = await asyncio.create_subprocess_exec(
        script,
        "等待",
        env={"ELLO_RUN_ID": rid},
        start_new_session=True,
        stdout=asyncio.subprocess.PIPE,
    )
    try:
        assert proc.stdout
        child = int(await asyncio.wait_for(proc.stdout.readline(), 5))
        assert os.getpgid(child) == proc.pid
        db_exec(s, "UPDATE runs SET harness_pid=? WHERE id=?", (proc.pid, rid))
        await recover(s.worker, 2)
        assert db_scalar(s, "SELECT status FROM runs WHERE id=?", (rid,)) == "interrupted"
        assert await asyncio.wait_for(proc.wait(), 2) == -15
        with pytest.raises(ProcessLookupError):
            os.kill(child, 0)
        with pytest.raises(ProcessLookupError):
            os.killpg(proc.pid, 0)
    finally:
        if proc.returncode is None:
            os.killpg(proc.pid, 9)
            await proc.wait()
        await s.db.close()

    monkeypatch.setattr(antigravity, "GRACE", 0.05)
    home2 = tmp_path / "shutdown"
    home2.mkdir()
    s2 = make_shell(home2)
    await s2.start()
    p2 = await s2.inbox.create_session("关服")
    sid2 = (await delegate(s2, p2, agent="agy-coder", task="ignore-term"))["child_session_id"]
    try:
        await until(lambda: (home2 / "workspace/child.pid").is_file())
        child_pid = int((home2 / "workspace/child.pid").read_text())
    finally:
        await asyncio.wait_for(s2.close(), 5)
    with closing(sqlite3.connect(home2 / "ello.db")) as db:
        pid, status = db.execute("SELECT harness_pid,status FROM runs WHERE session_id=?", (sid2,)).fetchone()
        assert status == "cancelled"
    with pytest.raises(ProcessLookupError):
        os.killpg(pid, 0)
    with pytest.raises(ProcessLookupError):
        os.kill(child_pid, 0)


async def test_antigravity_recovery_resumes_after_init(tmp_path: Path) -> None:
    s = make_shell(tmp_path)
    p = await s.inbox.create_session("父")
    sid = (await delegate(s, p, agent="agy-coder", task="一"))["child_session_id"]
    async with s.db.uow():
        rid = await s.worker.create_run(sid)
        events = await s.worker.claim(sid, rid)
    db_exec(s, "UPDATE runs SET harness_pid=0 WHERE id=?", (rid,))
    db_exec(s, "UPDATE sessions SET harness_ref='agy-persisted' WHERE id=?", (sid,))
    writer = await s.assembly.sessions.create(
        SessionHeader(
            id=sid,
            created_at=s.db.clock(),
            agent="agy-coder",
            cwd=str(tmp_path / "workspace"),
            model="antigravity",
            harness="antigravity",
        )
    )
    writer.write(RunStartedData(run_id=rid, at=s.db.clock()))
    for e in events:
        writer.append(Message.user("已交付", input_id=f"event:{e.id}", run_id=rid))
    await writer.close()

    await recover(s.worker, 2)
    await finish(s, sid)
    rows = await s.worker.records(sid)
    assert any(r.kind == "item" and (r.data.input_id or "").startswith("resume:") for r in rows)
    assert db_scalar(s, "SELECT resumed_from FROM runs WHERE session_id=? AND attempt=1", (sid,)) == rid
    await finish(s, p)
    receipts = [json.loads(r[0]) for r in db_query(s, "SELECT payload FROM events WHERE kind='delegation.done'")]
    assert len(receipts) == 1 and receipts[0]["status"] == "completed"
    await s.db.close()
