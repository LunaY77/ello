"""从工具、HTTP 和持久化记录观察分派、边界及恢复。"""

import asyncio
import json
import os
import sys
from pathlib import Path
from uuid import uuid4

import pytest

from ello.agents import AgentCatalog
from ello.assembly import Paths, build
from ello.harness import claude_code
from ello.harness.process import stop_orphan
from ello.services.boundary import resolve_boundary
from ello.services.delegation import Delegate, DelegateArgs
from ello.services.recovery import recover
from ello.services.shell import Shell
from ello_agent import TaskRegistry
from ello_agent.environment import LocalEnvironment
from ello_agent.errors import ToolError
from ello_agent.messages import Message
from ello_agent.models import ScriptedCompletion, StaticResolver
from ello_agent.models.scripted import tool_call
from ello_agent.session import RunEndedData, RunStartedData, SessionHeader
from ello_agent.tools import BUILTIN_TOOLS, FileReadState, ToolContext
from tests.support import db_exec, db_one, db_query, db_scalar
from tests.test_shell import Clock, client_for, reply


@pytest.mark.parametrize(
    "name,fields",
    [
        ("coder", "name: different"),
        ("coder", "grants: [relative]"),
        ("coder", "harness: other"),
        ("coder", "boundary: unknown"),
        ("coder", "boundary: full\ngrants: [/tmp]"),
        ("coder", "delegable: unknown"),
        *(
            ("coder", f"tools: [{x}]")
            for x in ("delegate", "timer", "send_message", "memory_write", "memory_delete", "request_user_input")
        ),
        *(
            ("claude-coder", f"harness: claude-code\n{x}")
            for x in ("model: primary", "model_settings: {}", "tools: []", "max_turns: 2")
        ),
        *(
            ("agy-coder", f"harness: antigravity\n{x}")
            for x in ("model: primary", "model_settings: {}", "tools: []", "max_turns: 2")
        ),
        ("ello", "delegable: false\ntools: [send_message,timer]"),
        ("ello", "tools: [delegate,timer,send_message]"),
        ("ello", "harness: claude-code\ndelegable: false\ntools: [delegate,timer,send_message]"),
        ("ello", "harness: antigravity\ndelegable: false\ntools: [delegate,timer,send_message]"),
    ],
)
def test_reject_whole_catalog(tmp_path, name, fields):
    path = tmp_path / f"{name}.md"
    path.write_text(f"---\ndescription: 测试\n{fields}\n---\n提示")
    with pytest.raises(ValueError) as error:
        AgentCatalog(tmp_path)
    assert str(error.value).startswith(str(path) + ":")


def test_delegate_args_cross_field_validation():
    from pydantic import ValidationError

    for invalid in [
        dict(action="start", agent="coder"),
        dict(action="start", task="做点事"),
        dict(action="start", agent="coder", task="   "),
        dict(action="start", agent="   ", task="做点事"),
        dict(action="start", agent="coder", task="做点事", session_id="s1"),
        dict(action="cancel"),
        dict(action="cancel", session_id="   "),
        dict(action="cancel", session_id="s1", agent="coder"),
        dict(action="cancel", session_id="s1", task="做点事"),
        dict(action="cancel", session_id="s1", cwd="/tmp"),
        dict(action="cancel", session_id="s1", continue_session="s1"),
    ]:
        with pytest.raises(ValidationError):
            DelegateArgs.model_validate(invalid)
    assert DelegateArgs.model_validate({"action": "start", "agent": "coder", "task": "执行"}).agent == "coder"
    assert DelegateArgs.model_validate({"action": "cancel", "session_id": "s1"}).session_id == "s1"


FAKE = """import json, os, signal, sys, subprocess
from pathlib import Path
args=sys.argv[1:]
text=sys.stdin.read()
def emit(**d): print(json.dumps(d),flush=True)
if "ignore-term" in text:
    signal.signal(signal.SIGTERM, lambda *_: Path("term").touch())
    code = ('import os,signal; from pathlib import Path; signal.signal(signal.SIGTERM,signal.SIG_IGN); '
            'Path("child.pid").write_text(str(os.getpid())); signal.pause()')
    subprocess.Popen([sys.executable, "-c", code])
emit(type="system",subtype="init",session_id="persisted",args=args,text=text,cwd=os.getcwd(),
     env=list(os.environ), rid=os.environ["ELLO_RUN_ID"], sid=os.environ["ELLO_SESSION_ID"])
print("not json",flush=True)
if "ignore-term" in text: signal.pause(); signal.pause()
if "crash" in text: print("synthetic stderr",file=sys.stderr); sys.exit(17)
emit(type="result",subtype="error" if "fail-result" in text else "success",result="child result",num_turns=2,
     usage=dict(input_tokens=7,output_tokens=9,cache_read_input_tokens=3,cache_creation_input_tokens=5))
"""


FAKE_AGY = """import json, os, signal, sys, subprocess
from pathlib import Path
args=sys.argv[1:]
def emit(**d): print(json.dumps(d),flush=True)
prompt = next((a[3:] for a in args if a.startswith("-p=")), "")
if "ignore-term" in prompt:
    signal.signal(signal.SIGTERM, lambda *_: Path("term").touch())
    code = ('import os,signal; from pathlib import Path; signal.signal(signal.SIGTERM,signal.SIG_IGN); '
            'Path("child.pid").write_text(str(os.getpid())); signal.pause()')
    subprocess.Popen([sys.executable, "-c", code])
emit(
    event="init",
    conversation_id="agy-persisted",
    init=dict(model="gemini-4-hydrogen-low", cwd=os.getcwd(), permission_mode="always-proceed"),
    args=args, text=prompt, cwd=os.getcwd(), env=list(os.environ),
    rid=os.environ["ELLO_RUN_ID"], sid=os.environ["ELLO_SESSION_ID"],
)
print("not json",flush=True)
if "ignore-term" in prompt: signal.pause(); signal.pause()
if "crash" in prompt: print("synthetic agy stderr",file=sys.stderr); sys.exit(17)
fail = "fail-result" in prompt
emit(
    event="step_update",
    step_update=dict(
        conversation_id="agy-persisted", step_index=1, state="DONE", step_type="tool", tool_name="read_file"
    ),
)
emit(
    event="step_update",
    step_update=dict(
        conversation_id="agy-persisted", step_index=2, state="DONE", step_type="agent_response",
        text_delta="agy child result",
        usage=dict(input_tokens=5, output_tokens=6, thinking_tokens=2, cache_read_tokens=1, total_tokens=11),
    ),
)
emit(
    event="result",
    result=dict(
        conversation_id="agy-persisted", status="ERROR" if fail else "SUCCESS",
        response="" if fail else "agy child result", error="failed run" if fail else "",
        num_turns=1, duration_seconds=0.5,
        usage=dict(input_tokens=99, output_tokens=99, thinking_tokens=99, cache_read_tokens=99, total_tokens=198),
    ),
)
"""


def make_shell(home, script=reply, extra="", definition=None):
    binary = home / "fake-claude"
    binary.write_text(f"#!{sys.executable}\n" + FAKE)
    binary.chmod(0o700)
    agy_binary = home / "fake-agy"
    agy_binary.write_text(f"#!{sys.executable}\n" + FAKE_AGY)
    agy_binary.chmod(0o700)
    (home / "config.toml").write_text(f'''[models]
source="file"
[worker]
merge_window_seconds=0
[quiet_hours]
enabled=false
[harness.claude_code]
bin="{binary}"
env_pass=["CHILD_AUTH", "ELLO_API_TOKEN"]
[harness.antigravity]
bin="{agy_binary}"
env_pass=["CHILD_AUTH", "ELLO_API_TOKEN"]
{extra}
''')
    if definition:
        (home / "agents").mkdir()
        (home / "agents/claude-coder.md").write_text(
            f"---\ndescription: 测试\nharness: claude-code\n{definition}\n---\n外部提示"
        )
    return Shell(build(Paths(home), resolver=StaticResolver(ScriptedCompletion(script).resolved())), Clock())


def delegate(s, parent, call_id="first", **kwargs):
    ctx = ToolContext("ello", TaskRegistry(), FileReadState(), call_id=call_id)
    return Delegate(s.worker, s.assembly.agents, parent).call(DelegateArgs(**kwargs), ctx)


async def until(predicate):
    async with asyncio.timeout(5):
        while not predicate():
            await asyncio.sleep(0.005)


async def finish(s, sid):
    await asyncio.wait_for(s.worker.running[sid][3], 5)
    await s.worker.tick()


async def test_external_roundtrip_and_http(tmp_path, monkeypatch):
    monkeypatch.setenv("ELLO_API_TOKEN", uuid4().hex)
    monkeypatch.setenv("CHILD_AUTH", uuid4().hex)
    s = make_shell(tmp_path)
    parent = await s.inbox.create_session("父")
    child = (await delegate(s, parent, agent="claude-coder", task="first task"))["child_session_id"]
    async with client_for(s) as c:
        assert (await c.get(f"sessions/{child}/raw")).status_code == 404
        await s.worker.tick()
        await delegate(s, parent, "next", agent="claude-coder", task="follow", continue_session=child)
        assert db_scalar(s, "SELECT status FROM events WHERE external_id LIKE '%:next'") == "pending"
        await finish(s, child)
        await finish(s, child)
        rows = (await c.get(f"sessions/{child}/raw")).json()["lines"]
        assert [x["seq"] for x in rows] == list(range(6))
        first, text, result, second = rows[:4]
        init = first["line"]
        assert init["args"][:7] == [
            "-p",
            "--output-format",
            "stream-json",
            "--verbose",
            "--input-format",
            "text",
            "--permission-mode",
        ]
        assert init["args"][7:9] == ["bypassPermissions", "--append-system-prompt"] and "--model" not in init["args"]
        assert init["cwd"] == str((tmp_path / "workspace").resolve()) and "first task" in init["text"]
        assert "ELLO_API_TOKEN" not in init["env"] and "CHILD_AUTH" in init["env"]
        assert init["sid"] == child and init["rid"] == first["run_id"]
        assert text["format"] == "text" and text["text"] == "not json" and result["line"]["type"] == "result"
        assert second["line"]["args"][8:10] == ["--resume", "persisted"] and "follow" in second["line"]["text"]
        subset = (await c.get(f"sessions/{child}/raw?after=1&limit=2")).json()
        assert subset["lines"] == rows[2:4] and subset["last_seq"] == 3 and subset["has_more_after"]
        compact = (await c.get(f"sessions/{child}/records")).json()["records"]
        assert [r["kind"] for r in compact] == ["session.created"] + 2 * ["run.started", "item", "item", "run.ended"]
        assert compact[-1]["data"]["usage"] == dict(
            requests=2, tool_calls=0, prompt_tokens=7, completion_tokens=9, cache_read_tokens=3, cache_write_tokens=5
        )
        assert (await c.get(f"sessions/{parent}")).json()["child_count"] == 1
        [view] = (await c.get(f"sessions?parent={parent}")).json()["items"]
        assert view["parent_call_id"] == "first" and view["id"] == child and view["raw_format"] == first["format"]
        assert (await c.patch(f"sessions/{child}", json={"title": "改名"})).status_code == 403
        assert (
            await c.post(f"sessions/{child}/messages", json=dict(client_id=str(uuid4()), text="test"))
        ).status_code == 403
        assert (await c.post(f"sessions/{child}/cancel")).json() == {"cancelled": False}
        agents = (await c.get("agents")).json()["items"]
        assert {a["name"] for a in agents} == {"ello", "coder", "claude-coder", "agy-coder"}
        assert all(a["origin"] == "builtin" and Path(a["path"]).is_file() for a in agents)
    if parent in s.worker.running:
        await finish(s, parent)
    if parent in s.worker.running:
        await finish(s, parent)
    await s.db.close()


@pytest.mark.parametrize(
    "mode,expected", [("crash", "B2201"), ("fail-result", "B2201"), ("timeout", "B2004"), ("cancel", None)]
)
async def test_external_terminal(tmp_path, monkeypatch, mode, expected):
    monkeypatch.setattr(claude_code, "GRACE", 0.05)
    deadlines = []

    def deadline(seconds):
        timer = asyncio.timeout(seconds)
        deadlines.append(timer)
        return timer

    monkeypatch.setattr(claude_code, "_deadline", deadline)
    s = make_shell(tmp_path, definition="max_runtime: 60" if mode == "timeout" else None)
    p = await s.inbox.create_session("父")
    sid = (await delegate(s, p, agent="claude-coder", task="ignore-term" if mode in {"cancel", "timeout"} else mode))[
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
    assert (
        run is not None
        and run["error_code"] == expected
        and run["status"] == ("cancelled" if mode == "cancel" else "failed")
    )
    if mode == "crash":
        assert "17" in run["error_message"] and "synthetic stderr" in run["error_message"]
    if mode in {"cancel", "timeout"}:
        assert (tmp_path / "workspace/term").is_file()
        with pytest.raises(ProcessLookupError):
            os.kill(run["harness_pid"], 0)
        with pytest.raises(ProcessLookupError):
            os.kill(int((tmp_path / "workspace/child.pid").read_text()), 0)
        with pytest.raises(ProcessLookupError):
            os.killpg(run["harness_pid"], 0)
    assert (
        json.loads(db_scalar(s, "SELECT payload FROM events WHERE kind='delegation.done'"))["status"] == run["status"]
    )
    await finish(s, p)
    await s.db.close()


@pytest.mark.parametrize("attended", [False, True])
async def test_native_facade_delivery(tmp_path, attended):
    entered, release = asyncio.Event(), asyncio.Event()

    async def model(items, info):
        names = {t["name"] for t in info.tools}
        if "delegate" not in names:
            assert not names & {"timer", "send_message", "memory_delete", "memory_write"}
            yield "子结果"
            entered.set()
            await release.wait()
        elif any("[delegation first coder completed]" in str(i) for i in items):
            if attended or any(i.get("call_id") == "notify" for i in items):
                yield "实际结果：子结果"
            else:
                yield tool_call("send_message", json.dumps({"text": "实际结果：子结果"}), "notify")
        elif any(i.get("call_id") == "first" for i in items):
            yield "已受理"
        else:
            yield tool_call("delegate", json.dumps({"agent": "coder", "task": "执行"}), "first")

    s = make_shell(tmp_path, model)
    parent = await s.inbox.create_session("父")
    await s.inbox.write("app", "owner", "owner.message", parent, {"text": "分派"})
    await s.worker.tick()
    await finish(s, parent)
    child = db_scalar(s, "SELECT id FROM sessions WHERE parent_id=?", (parent,))
    await until(entered.is_set)
    assert s.drafts.full(child)["items"][0]["text"] == "子结果"
    if attended:
        await s.inbox.write("app", "again", "owner.message", parent, {"text": "结果呢"})
    release.set()
    await finish(s, child)
    await finish(s, parent)
    while await s.outbox.tick():
        pass
    [row] = db_query(s, "SELECT * FROM outbox WHERE text='实际结果：子结果'")
    assert (
        row["session_id"] == parent
        and row["kind"] == ("reply" if attended else "proactive")
        and row["status"] == "sent"
    )
    assert not db_scalar(s, "SELECT 1 FROM outbox WHERE session_id=?", (child,))
    await s.db.close()


async def test_queue_and_native_steer(tmp_path):
    started, release = asyncio.Event(), asyncio.Event()

    async def model(items, info):
        if any(t["name"] == "delegate" for t in info.tools):
            yield "收到了"
        elif not started.is_set():
            started.set()
            await release.wait()
            yield tool_call("glob", '{"pattern":"*.txt"}')
        else:
            yield "子结果"

    s = make_shell(tmp_path, model, extra="[delegation]\nmax_parallel=1")
    p = await s.inbox.create_session("父")
    a = await delegate(s, p, agent="coder", task="任务一")
    b = await delegate(s, p, "b", agent="coder", task="任务二")
    assert (a["queued_behind"], b["queued_behind"]) == (0, 1)
    sid = a["child_session_id"]
    await s.worker.tick()
    await until(started.is_set)
    await delegate(s, p, "follow", agent="coder", task="续接", continue_session=sid)
    await s.inbox.write("app", "independent", "owner.message", p, {"text": "同时交谈"})
    await s.worker.tick()
    assert set(s.worker.running) == {p, sid}
    release.set()
    await finish(s, sid)
    await finish(s, b["child_session_id"])
    while s.worker.running:
        await finish(s, next(iter(s.worker.running)))
    rows = [json.loads(r[0]) for r in db_query(s, "SELECT payload FROM events WHERE kind='delegation.done'")]
    assert {r["call_id"] for r in rows} == {"first", "follow", "b"} and len(rows) == 3
    assert db_scalar(s, "SELECT count(*) FROM runs WHERE session_id=?", (sid,)) == 1
    await s.db.close()


async def test_scope_and_cancel_pending(tmp_path, monkeypatch):
    monkeypatch.setenv("PRIVATE_MODEL", uuid4().hex)
    monkeypatch.setenv("ELLO_API_TOKEN", uuid4().hex)
    s = make_shell(tmp_path, extra='[execution]\nenv_allow=["PATH","ELLO_API_TOKEN"]\nenv_deny=["PRIVATE_MODEL"]')
    work = tmp_path / "workspace"
    (work / "escape").symlink_to(tmp_path, target_is_directory=True)
    p = await s.inbox.create_session("父")
    d = s.assembly.agents.load("coder")
    for mode in ("workspace", "full"):
        bound = resolve_boundary(tmp_path, s.config, d.model_copy(update={"boundary": mode}))
        assert not {"ELLO_API_TOKEN", "PRIVATE_MODEL"} & bound.env.keys()
        assert bool(bound.roots) == (mode == "workspace")
    for args in [
        dict(agent="coder", cwd=str(work / "escape")),
        dict(agent="coder", cwd="relative"),
        dict(agent="coder", cwd=str(work / "missing")),
        dict(agent="ello"),
        dict(agent="no-agent"),
        dict(agent="coder", continue_session=p),
    ]:
        with pytest.raises(ToolError):
            await delegate(s, p, task="任务", **args)
    sid = (await delegate(s, p, agent="coder", task="任务"))["child_session_id"]
    with pytest.raises(ToolError):
        await delegate(s, p, "bad", agent="claude-coder", task="任务", continue_session=sid)
    assert await delegate(s, p, "cancel", action="cancel", session_id=sid) == {
        "session_id": sid,
        "cancelled": True,
        "was": "queued",
    }
    assert await delegate(s, p, "cancel-again", action="cancel", session_id=sid) == {
        "session_id": sid,
        "cancelled": False,
        "was": "already_ended",
    }
    assert db_scalar(s, "SELECT status FROM events WHERE session_id=?", (sid,)) == "done"
    await s.db.close()


async def test_delegate_cancel_distinguishes_running_queued_and_already_ended(tmp_path):
    entered = asyncio.Event()

    async def model(items, info):
        if not any(t["name"] == "delegate" for t in info.tools):
            entered.set()
            await asyncio.Event().wait()
        yield "完成"

    s = make_shell(tmp_path, model, extra="[delegation]\nmax_parallel=1")
    try:
        parent = await s.inbox.create_session("父")
        first = (await delegate(s, parent, "a", agent="coder", task="先跑"))["child_session_id"]
        second = (await delegate(s, parent, "b", agent="coder", task="排队"))["child_session_id"]
        await s.worker.tick()
        await asyncio.wait_for(entered.wait(), 3)
        # 排队中的任务被撤销
        assert await delegate(s, parent, "c-queued", action="cancel", session_id=second) == {
            "session_id": second,
            "cancelled": True,
            "was": "queued",
        }
        # 已结束的排队任务再次取消
        assert await delegate(s, parent, "c-queued-again", action="cancel", session_id=second) == {
            "session_id": second,
            "cancelled": False,
            "was": "already_ended",
        }
        # 运行中的任务被取消（即便同时有排队续接也返回 running）
        await delegate(s, parent, "follow", agent="coder", task="续接", continue_session=first)
        assert await delegate(s, parent, "c-running", action="cancel", session_id=first) == {
            "session_id": first,
            "cancelled": True,
            "was": "running",
        }
        await finish(s, first)
        # 运行结束后再次取消
        assert await delegate(s, parent, "c-done", action="cancel", session_id=first) == {
            "session_id": first,
            "cancelled": False,
            "was": "already_ended",
        }
        if parent in s.worker.running:
            await finish(s, parent)
    finally:
        await s.db.close()


async def test_cancelled_queued_child_session_reports_cancelled_and_notifies(tmp_path):
    s = make_shell(tmp_path)
    try:
        parent = await s.inbox.create_session("父")
        child = (await delegate(s, parent, agent="coder", task="排队任务"))["child_session_id"]
        async with client_for(s) as c:
            assert (await c.get(f"sessions/{child}")).json()["last_run_status"] is None
            [queued] = (await c.get(f"sessions?parent={parent}")).json()["items"]
            assert queued["id"] == child and queued["last_run_status"] is None
            seq = (await c.get("changes?wait=0")).json()["seq"]
            await s.worker.cancel_session(child, clear_pending=True)
            assert (await c.get(f"sessions/{child}")).json()["last_run_status"] == "cancelled"
            [cancelled] = (await c.get(f"sessions?parent={parent}")).json()["items"]
            assert cancelled["id"] == child and cancelled["last_run_status"] == "cancelled"
            changes = (await c.get(f"changes?after={seq}&wait=0")).json()["changes"]
            assert any(item["entity"] == "session" and item["entity_id"] == child for item in changes)
    finally:
        await s.db.close()


@pytest.mark.parametrize(
    "cut,expected",
    [
        ("before_pid", "pending"),
        ("pid", "failed"),
        ("stdin", "failed"),
        ("partial", "failed"),
        ("inputs", "failed"),
        ("init", "completed"),
        ("ended", "done"),
    ],
)
async def test_external_recovery_cut(tmp_path, cut, expected):
    s = make_shell(tmp_path)
    p = await s.inbox.create_session("父")
    sid = (await delegate(s, p, agent="claude-coder", task="一"))["child_session_id"]
    await delegate(s, p, "two", agent="claude-coder", task="二", continue_session=sid)
    async with s.db.uow():
        rid = await s.worker.create_run(sid)
        events = await s.worker.claim(sid, rid)
    if cut != "before_pid":
        db_exec(s, "UPDATE runs SET harness_pid=0 WHERE id=?", (rid,))
    if cut in {"partial", "init", "ended"}:
        db_exec(s, "UPDATE sessions SET harness_ref='persisted' WHERE id=?", (sid,))
    writer = await s.assembly.sessions.create(
        SessionHeader(
            id=sid,
            created_at=s.db.clock(),
            agent="claude-coder",
            cwd=str(tmp_path / "workspace"),
            model="claude-code",
            harness="claude-code",
        )
    )
    writer.write(RunStartedData(run_id=rid, at=s.db.clock()))
    for e in events[: 1 if cut == "partial" else 2 if cut in {"inputs", "init", "ended"} else 0]:
        writer.append(Message.user("已交付", input_id=f"event:{e.id}", run_id=rid))
    if cut == "ended":
        writer.write(RunEndedData(run_id=rid, at=s.db.clock(), status="completed"))
    await writer.close()
    await recover(s.worker, 2)
    if cut == "init":
        await finish(s, sid)
        rows = await s.worker.records(sid)
        assert any(r.kind == "item" and (r.data.input_id or "").startswith("resume:") for r in rows)
        assert db_scalar(s, "SELECT resumed_from FROM runs WHERE session_id=? AND attempt=1", (sid,)) == rid
        await finish(s, p)
    else:
        assert not s.worker.running
    assert {r[0] for r in db_query(s, "SELECT status FROM events WHERE kind='delegation.task'")} == {
        "done" if cut == "init" else expected
    }
    receipts = [json.loads(r[0]) for r in db_query(s, "SELECT payload FROM events WHERE kind='delegation.done'")]
    if expected == "pending":
        assert not receipts
    else:
        assert {r["call_id"] for r in receipts} == {"first", "two"} and len(receipts) == 2
        assert {r["status"] for r in receipts} == {"failed" if expected == "failed" else "completed"}
    await s.db.close()


async def test_file_tools_reject_symlink_escape(tmp_path):
    s = make_shell(tmp_path)
    boundary = resolve_boundary(tmp_path, s.config, s.assembly.agents.load("coder"))
    outside = tmp_path / "outside"
    outside.mkdir()
    (outside / "sample").write_text("original")
    (boundary.cwd / "link").symlink_to(outside, target_is_directory=True)
    env = LocalEnvironment(boundary.cwd, env=boundary.env, roots=boundary.roots)
    args = {
        "read": {"file_path": "link/sample"},
        "write": {"file_path": "link/sample", "content": "changed"},
        "edit": {"file_path": "link/sample", "old_string": "original", "new_string": "edited"},
        "glob": {"path": "link", "pattern": "*"},
        "grep": {"path": "link/sample", "pattern": "original"},
    }
    ctx = ToolContext("coder", TaskRegistry(), FileReadState(), env)
    try:
        for tool in BUILTIN_TOOLS:
            if tool.name in args:
                with pytest.raises(ToolError) as error:
                    await tool.call(tool.args_type.model_validate(args[tool.name]), ctx)
                assert error.value.code.value == "B2101" and "路径不在授权目录内" in str(error.value)
        assert (outside / "sample").read_text() == "original"
    finally:
        await env.aclose()
        await s.db.close()


@pytest.mark.parametrize("identity", ["ours", "empty_env", "argument_only", "prefix"])
async def test_recover_script_group(tmp_path, identity):
    s = make_shell(tmp_path)
    parent = await s.inbox.create_session("父")
    sid = (await delegate(s, parent, agent="claude-coder", task="等待"))["child_session_id"]
    rid = await s.worker.create_run(sid)
    await s.worker.claim(sid, rid)
    script = tmp_path / "fake-claude"
    script.write_text(
        f"#!{sys.executable}\nimport subprocess\nfrom pathlib import Path\n"
        "p = subprocess.Popen(['/bin/sleep', '60'])\nprint(p.pid, flush=True)\np.wait()\n"
    )
    # 即使命令行及其他环境变量含有相同字样，也不是启动时注入的环境条目。
    marker = f"ELLO_RUN_ID={rid}"
    proc = await asyncio.create_subprocess_exec(
        script,
        marker if identity == "argument_only" else "等待",
        env={
            "ours": {"ELLO_RUN_ID": rid},
            "empty_env": {},
            "argument_only": {"OTHER": marker},
            "prefix": {"ELLO_RUN_ID": rid + "x"},
        }[identity],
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
        if identity == "ours":
            assert await asyncio.wait_for(proc.wait(), 2) == -15
            with pytest.raises(ProcessLookupError):
                os.kill(child, 0)
            with pytest.raises(ProcessLookupError):
                os.killpg(proc.pid, 0)
        else:
            assert os.getpgid(child) == proc.pid and proc.returncode is None
    finally:
        if proc.returncode is None:
            os.killpg(proc.pid, 9)
            await proc.wait()
        await s.db.close()


@pytest.mark.skipif(sys.platform != "darwin", reason="验证 macOS 平台程序的环境隐藏")
async def test_orphan_system_binary_hidden_environment():
    from loguru import logger

    warnings: list[str] = []
    sink_id = logger.add(lambda m: warnings.append(m.record["message"]), level="WARNING")
    process = await asyncio.create_subprocess_exec(
        "/bin/sleep", "30", start_new_session=True, env={"ELLO_RUN_ID": "new"}
    )
    try:
        await stop_orphan(process.pid, "/bin/ls", path=None, run_id="new")
        assert process.returncode is None
        await stop_orphan(process.pid, "/bin/sleep", path=None, run_id="new")
        assert process.returncode is None
        assert any("无法校验运行编号" in msg for msg in warnings)
    finally:
        logger.remove(sink_id)
        if process.returncode is None:
            process.kill()
            await process.wait()


async def test_orphan_identity_before_signalling():
    # macOS 隐藏系统自带 sleep 的环境，使用环境可见的原生二进制验证全部身份条件。
    cmd = (
        [sys.executable, "-c", "import time; print('ready', flush=True); time.sleep(30)"]
        if sys.platform == "darwin"
        else ["/bin/sleep", "30"]
    )
    process = await asyncio.create_subprocess_exec(
        *cmd, start_new_session=True, env={"ELLO_RUN_ID": "new"}, stdout=asyncio.subprocess.PIPE
    )
    try:
        if sys.platform == "darwin" and process.stdout is not None:
            await asyncio.wait_for(process.stdout.readline(), 2)
        if sys.platform != "darwin":
            await stop_orphan(process.pid, "/bin/ls", path=None, run_id="new")
            assert process.returncode is None
        await stop_orphan(process.pid, cmd[0], path=None, run_id="old")
        assert process.returncode is None
        await stop_orphan(process.pid, "/bin/ls" if sys.platform == "darwin" else cmd[0], path=None, run_id="new")
        assert await asyncio.wait_for(process.wait(), 2) == -15
    finally:
        if process.returncode is None:
            process.kill()
            await process.wait()


async def test_shutdown_reaps_external_group(tmp_path, monkeypatch):
    import sqlite3
    from contextlib import closing

    monkeypatch.setattr(claude_code, "GRACE", 0.05)
    s = make_shell(tmp_path)
    await s.start()
    parent = await s.inbox.create_session("关服")
    sid = (await delegate(s, parent, agent="claude-coder", task="ignore-term"))["child_session_id"]
    try:
        await until(lambda: (tmp_path / "workspace/child.pid").is_file())
        child_pid = int((tmp_path / "workspace/child.pid").read_text())
    finally:
        await asyncio.wait_for(s.close(), 5)
    with closing(sqlite3.connect(tmp_path / "ello.db")) as db:
        pid, status = db.execute("SELECT harness_pid,status FROM runs WHERE session_id=?", (sid,)).fetchone()
        assert status == "cancelled"
        assert (
            json.loads(db.execute("SELECT payload FROM events WHERE kind='delegation.done'").fetchone()[0])["status"]
            == status
        )
    with pytest.raises(ProcessLookupError):
        os.killpg(pid, 0)
    with pytest.raises(ProcessLookupError):
        os.kill(child_pid, 0)
