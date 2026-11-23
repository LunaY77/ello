"""以原生工具、控制库和两个主人入口验证审批生命周期。"""

import asyncio
import json
import sqlite3
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from ello.channels.feishu_socket import admitted
from ello.config import ElloConfig
from ello.config.settings import PermissionsConfig
from ello.permissions import UNCERTAIN, decide
from ello_agent.messages import Message
from ello_agent.models.scripted import tool_call
from tests.test_delegation import delegate, finish, make_shell, until
from tests.test_shell import client_for


@pytest.mark.parametrize(
    "tool,cmd,expected",
    [
        ("bash", "  git push origin main\n", "ask"),
        ("bash", "git push\necho ok", "ask"),
        ("bash", "cd x && git push", "allow"),
        ("bash", "echo ok\ngit push", "allow"),
        ("bash", "gh pr view", "allow"),
        ("bash", "gh pr merge", "ask"),
        ("read", "", "allow"),
        ("write", "", "deny"),
        ("future_tool", "", "ask"),
    ],
)
def test_rules(tool, cmd, expected):
    rules = PermissionsConfig(ask_tools=("write", "future_tool"), deny_tools=("write",))
    assert decide(rules, tool, {"command": cmd}) == expected


@pytest.mark.parametrize(
    "line,field", [("ask_bash=[3]", "ask_bash.0"), ('deny_tools="read"', "deny_tools"), ("unknown=[]", "unknown")]
)
def test_bad_rules(tmp_path, line, field):
    path = tmp_path / "config.toml"
    path.write_text("[permissions]\n" + line)
    with pytest.raises(ValueError, match="permissions." + field):
        ElloConfig.load(path)


def call(n):
    return tool_call("bash", '{ "command": "git push" }', f"cid{n}")


async def test_pass_does_not_start_transaction(tmp_path):
    s = make_shell(tmp_path)
    statements = []
    s.db.sql.set_trace_callback(statements.append)
    try:
        assert await s.approvals.gate("sid", "rid", tool_call("read", '{"file_path":"x"}')) is None
        assert not any(q.startswith("BEGIN") for q in statements)
    finally:
        s.db.sql.close()


async def test_atomic_pair_and_reuse(tmp_path, monkeypatch):
    s = make_shell(tmp_path, extra='[permissions]\ndeny_tools=["write"]')
    sql = s.db.sql
    sid = s.inbox.create_session("审批")
    rid = s.worker.create_run(sid)
    with monkeypatch.context() as patch:

        def fail(*args, **kwargs):
            raise RuntimeError("生成配对失败")

        patch.setattr(Message, "tool", fail)
        with pytest.raises(RuntimeError):
            await s.approvals.gate(sid, rid, call(1))
    assert all(not sql.execute("SELECT 1 FROM " + t).fetchone() for t in ("approvals", "outbox"))
    assert not sql.execute("SELECT 1 FROM changes WHERE entity IN ('approval','outbox')").fetchone()
    one = await s.approvals.gate(sid, rid, call(1))
    assert one and one.metadata == {"approval_id": 1} and one.outcome == "success"
    replay = await s.approvals.gate(sid, rid, call(1))
    assert replay and replay.item == one.item and replay.metadata == one.metadata
    assert [tuple(r) for r in sql.execute("SELECT idem_key,channel FROM outbox")] == [("approval:1", "app")]
    row = sql.execute("SELECT * FROM approvals").fetchone()
    assert row["arguments"] == call(1)["arguments"]
    denied = await s.approvals.gate(sid, rid, tool_call("write", "{}", "deny"))
    assert denied and denied.outcome == "failed"
    s.db.sql.close()


@pytest.mark.parametrize("via", ["app", "feishu"])
async def test_answers(tmp_path, via, monkeypatch):
    extra = '[channels.feishu]\nowner_open_ids=["ou_fixture"]' if via == "feishu" else ""
    s = make_shell(tmp_path, extra=extra)
    sql = s.db.sql
    sid = s.inbox.create_session("审批")
    rid = s.worker.create_run(sid)
    for n in (1, 2):
        await s.approvals.gate(sid, rid, call(n))
    assert {r[0] for r in sql.execute("SELECT channel FROM outbox")} == {via}
    async with client_for(s) as c:
        s.refresh_models()
        assert (await c.get("health")).json()["counts"]["approvals_pending"] == 2
        page = (await c.get("approvals?status=pending&limit=1")).json()
        assert page["items"][0]["id"] == 2
        assert (await c.get("approvals", params={"cursor": page["next_cursor"]})).json()["items"][0]["id"] == 1
        if via == "app":
            for aid, decision, code in [(1, "allow", 200), (2, "deny", 200), (1, "deny", 409), (3, "deny", 404)]:
                response = await c.post(f"approvals/{aid}", json={"decision": decision})
                assert response.status_code == code
                if code == 409:
                    assert response.json()["error"]["code"] == "B2013"
        else:
            assert s.feishu
            monkeypatch.setattr(s.feishu.api, "reaction", AsyncMock())
            for n, (sender, text) in enumerate(
                [
                    ("other", "拒绝 1"),
                    ("ou_fixture", "允许#1"),
                    ("ou_fixture", "拒绝 2"),
                    ("ou_fixture", "同意 2"),
                    ("ou_fixture", "拒绝 33"),
                ]
            ):
                event = SimpleNamespace(
                    sender=SimpleNamespace(sender_id=SimpleNamespace(open_id=sender)),
                    message=SimpleNamespace(chat_type="p2p"),
                )
                if admitted(event, s.feishu.api.credentials.owners):
                    msg = dict(message_id=str(n), message_type="text", content=json.dumps({"text": text}))
                    await s.feishu.receive(s.inbox, msg)
                    await s.feishu.receive(s.inbox, msg)
            notices = [r[0] for r in sql.execute("SELECT text FROM outbox WHERE kind='notice' ORDER BY id")]
            assert notices == ["这张审批单已经回答过了。", "审批编号不存在。"]
        assert (await c.get("health")).json()["counts"]["approvals_pending"] == 0
    assert [tuple(r) for r in sql.execute("SELECT status,decided_via FROM approvals ORDER BY id")] == [
        ("allowed", via),
        ("denied", via),
    ]
    assert [tuple(r) for r in sql.execute("SELECT kind,external_id FROM events")] == [
        ("approval.answered", "approval:2")
    ]
    assert sql.execute("SELECT count(*) FROM changes WHERE entity='approval'").fetchone()[0] == 4
    s.db.sql.close()


@pytest.mark.parametrize(
    "count,text,expected",
    [
        (0, " 同意。 ", "chat"),
        (1, "拒绝", "denied"),
        (1, "\n允许！ ", "allowed"),
        (2, " 同意! ", "notice"),
        (2, " 拒绝 ＃2. ", "denied"),
        (1, "拒绝！！", "chat"),
    ],
)
async def test_feishu_answer_selects_only_unambiguous_approval(tmp_path, monkeypatch, count, text, expected):
    s = make_shell(tmp_path, extra='[channels.feishu]\nowner_open_ids=["ou_fixture"]')
    try:
        assert s.feishu
        reaction = AsyncMock()
        monkeypatch.setattr(s.feishu.api, "reaction", reaction)
        sql = s.db.sql
        for n in range(count):
            sid = s.inbox.create_session(f"审批 {n}")
            rid = s.worker.create_run(sid)
            cmd = f"git push origin topic-{n}" + "x" * 50
            await s.approvals.gate(sid, rid, tool_call("bash", json.dumps({"command": cmd}), f"cid{n}"))
        msg = dict(message_id="mid", message_type="text", content=json.dumps({"text": text}))
        await s.feishu.receive(s.inbox, msg)
        await s.feishu.receive(s.inbox, msg)
        reaction.assert_awaited_once()
        rows = sql.execute("SELECT * FROM approvals ORDER BY id").fetchall()
        owners = sql.execute("SELECT payload FROM events WHERE kind='owner.message'").fetchall()
        notices = sql.execute("SELECT text FROM outbox WHERE kind='notice'").fetchall()
        if expected == "chat":
            assert [json.loads(r[0])["text"] for r in owners] == [text]
        else:
            assert not owners
        if expected == "notice":
            assert len(notices) == 1 and "带编号" in notices[0][0]
            assert notices[0][0].splitlines()[1:] == [f"#{r['id']}：{r['summary'][:40]}" for r in rows]
        else:
            assert not notices
        if expected in ("allowed", "denied"):
            assert (rows[-1]["status"], rows[-1]["answer_mid"]) == (expected, "mid")
            rows = rows[:-1]
        assert all(r["status"] == "pending" for r in rows)
    finally:
        s.db.sql.close()


async def test_recovery_and_execution_order(tmp_path):
    s = make_shell(tmp_path)
    sql = s.db.sql
    sid = s.inbox.create_session("审批")
    rid = s.worker.create_run(sid)
    for n in (1, 2, 3):
        await s.approvals.gate(sid, rid, call(n))
    for n in (3, 1, 2):
        s.approvals.answer(n, True, "app")
    sql.execute("UPDATE approvals SET status='executing' WHERE id=2")
    s.approvals.recover()
    s.approvals.recover()
    seen = []

    async def execute(row):
        other = sqlite3.connect(tmp_path / "ello.db")
        try:
            assert other.execute("SELECT status FROM approvals WHERE id=?", (row["id"],)).fetchone()[0] == "executing"
        finally:
            other.close()
        seen.append(row["id"])
        return "字" * 9000

    job = asyncio.create_task(s.approvals.run(execute))
    try:
        await until(lambda: sql.execute("SELECT count(*) FROM events").fetchone()[0] == 3)
        assert seen == [1, 3]
        assert [tuple(r) for r in sql.execute("SELECT status,result FROM approvals ORDER BY id")] == [
            ("executed", "字" * 8000),
            ("uncertain", UNCERTAIN),
            ("executed", "字" * 8000),
        ]
    finally:
        job.cancel()
        await asyncio.gather(job, return_exceptions=True)
        sql.close()


@pytest.mark.parametrize("background", [False, True])
async def test_child_executes_at_own_cwd_and_idle_event_has_no_reply(tmp_path, background):
    async def script(items, info):
        if not any(t["name"] == "delegate" for t in info.tools) and "function_call_output" not in str(items):
            yield tool_call("bash", json.dumps({"command": "pwd > proof; pwd", "run_in_background": background}))
        else:
            yield "完成"

    s = make_shell(tmp_path, script, extra='[permissions]\nask_tools=["bash"]')
    sql = s.db.sql
    cwd = tmp_path / "workspace/child"
    cwd.mkdir()
    parent = s.inbox.create_session("门面")
    sid = (await delegate(s, parent, agent="coder", task="执行", cwd=str(cwd)))["child_session_id"]
    await s.worker.tick()
    await finish(s, sid)
    await finish(s, parent)
    row = sql.execute("SELECT * FROM approvals").fetchone()
    assert row["session_id"] == sid and not (cwd / "proof").exists()
    s.approvals.answer(row["id"], True, "app")
    await s.start()
    try:
        await until(
            lambda: sql.execute("SELECT 1 FROM events WHERE kind='approval.answered' AND status='done'").fetchone()
        )
        assert (cwd / "proof").read_text().strip() == str(cwd.resolve()) and not (cwd.parent / "proof").exists()
        result = sql.execute("SELECT status,result FROM approvals").fetchone()
        assert result["status"] == "executed" and str(cwd.resolve()) in result["result"]
        assert not sql.execute("SELECT 1 FROM outbox WHERE kind='reply'").fetchone()
        assert "[approval call executed]" in str(await s.worker.records(sid))
    finally:
        await s.close()


async def test_denied_event_steered_into_running_turn(tmp_path):
    entered, release = asyncio.Event(), asyncio.Event()

    async def script(items, info):
        if not any(i.get("type") == "function_call_output" for i in items):
            yield call(1)
        elif not entered.is_set():
            entered.set()
            await release.wait()
            yield tool_call("glob", '{"pattern":"*"}', "next")
        else:
            yield "完成"

    s = make_shell(tmp_path, script)
    sid = s.inbox.create_session("审批")
    s.inbox.write("app", "msg", "owner.message", sid, {"text": "请执行"})
    await s.worker.tick()
    await asyncio.wait_for(entered.wait(), 3)
    rid = s.worker.running[sid][1]
    s.approvals.answer(1, False, "app")
    await s.worker.tick()
    release.set()
    await finish(s, sid)
    assert tuple(s.db.sql.execute("SELECT status,run_id FROM events WHERE kind='approval.answered'").fetchone()) == (
        "done",
        rid,
    )
    assert "[approval cid1 denied]" in str(await s.worker.records(sid))
    s.db.sql.close()


@pytest.mark.parametrize("version", [1, 2])
async def test_migrate_existing_approval(tmp_path, version):
    s = make_shell(tmp_path)
    sid = s.inbox.create_session("迁移")
    rid = s.worker.create_run(sid)
    await s.approvals.gate(sid, rid, call(1))
    s.db.sql.execute("DROP INDEX approvals_answer_mid")
    s.db.sql.execute("ALTER TABLE approvals DROP COLUMN answer_mid")
    if version == 1:
        s.db.sql.execute("ALTER TABLE approvals DROP COLUMN read_version")
    s.db.sql.execute(f"PRAGMA user_version={version}")
    s.db.sql.close()
    s = make_shell(tmp_path)
    try:
        assert s.db.sql.execute("PRAGMA user_version").fetchone()[0] == 3
        assert tuple(s.db.sql.execute("SELECT status,read_version,answer_mid FROM approvals").fetchone()) == (
            "pending",
            None,
            None,
        )
        s.approvals.answer(1, False, "feishu", message_id="mid")
        assert s.db.sql.execute("SELECT answer_mid FROM approvals").fetchone()[0] == "mid"
    finally:
        s.db.sql.close()
