"""以原生工具、控制库和两个用户入口验证审批生命周期。"""

import asyncio
import json
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest
from sqlalchemy import event

from ello.config import ElloConfig
from ello.connectors.feishu_socket import admitted
from ello.core.settings import PermissionsConfig
from ello.db import Approval
from ello.services.permissions import UNCERTAIN, ApprovalExecution, decide
from ello_agent.messages import Message
from ello_agent.models.scripted import tool_call
from tests.support import db_exec, db_one, db_query, db_scalar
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
    await s.db.init()
    statements: list[str] = []

    def before_exec(_conn, _cursor, statement, _parameters, _context, _executemany):
        statements.append(statement)

    event.listen(s.db.engine.sync_engine, "before_cursor_execute", before_exec)
    try:
        assert await s.approvals.gate("sid", "rid", tool_call("read", '{"file_path":"x"}')) is None
        assert not any(q.lstrip().upper().startswith(("INSERT", "UPDATE", "DELETE", "SAVEPOINT")) for q in statements)
    finally:
        event.remove(s.db.engine.sync_engine, "before_cursor_execute", before_exec)
        await s.db.close()


async def test_atomic_pair_and_reuse(tmp_path, monkeypatch):
    s = make_shell(tmp_path, extra='[permissions]\ndeny_tools=["write"]')
    sid = await s.inbox.create_session("审批")
    rid = await s.worker.create_run(sid)
    with monkeypatch.context() as patch:

        def fail(*args, **kwargs):
            raise RuntimeError("生成配对失败")

        patch.setattr(Message, "tool", fail)
        with pytest.raises(RuntimeError):
            await s.approvals.gate(sid, rid, call(1))
    assert all(not db_scalar(s, "SELECT 1 FROM " + t) for t in ("approvals", "outbox"))
    assert not db_scalar(s, "SELECT 1 FROM changes WHERE entity IN ('approval','outbox')")
    one = await s.approvals.gate(sid, rid, call(1))
    assert one and one.metadata == {"approval_id": 1} and one.outcome == "success"
    replay = await s.approvals.gate(sid, rid, call(1))
    assert replay and replay.item == one.item and replay.metadata == one.metadata
    assert [tuple(r) for r in db_query(s, "SELECT idem_key,channel FROM outbox")] == [("approval:1", "app")]
    row = db_one(s, "SELECT * FROM approvals")
    assert row is not None and row["arguments"] == call(1)["arguments"]
    denied = await s.approvals.gate(sid, rid, tool_call("write", "{}", "deny"))
    assert denied and denied.outcome == "failed"
    await s.db.close()


@pytest.mark.parametrize("via", ["app", "feishu"])
async def test_answers(tmp_path, via, monkeypatch):
    extra = '[connectors.feishu]\nowner_open_ids=["ou_fixture"]' if via == "feishu" else ""
    s = make_shell(tmp_path, extra=extra)
    if via == "feishu":
        s.outbox.paused.discard("feishu")
    sid = await s.inbox.create_session("审批")
    rid = await s.worker.create_run(sid)
    for n in (1, 2):
        await s.approvals.gate(sid, rid, call(n))
    assert {r[0] for r in db_query(s, "SELECT channel FROM outbox")} == {via}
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
                event_obj = SimpleNamespace(
                    sender=SimpleNamespace(sender_id=SimpleNamespace(open_id=sender)),
                    message=SimpleNamespace(chat_type="p2p"),
                )
                if admitted(event_obj, s.feishu.api.credentials.owners):
                    msg = dict(message_id=str(n), message_type="text", content=json.dumps({"text": text}))
                    await s.feishu.receive(s.inbox, msg)
                    await s.feishu.receive(s.inbox, msg)
            notices = [r[0] for r in db_query(s, "SELECT text FROM outbox WHERE kind='notice' ORDER BY id")]
            assert notices == ["这条审批已处理。", "审批编号不存在。"]
        assert (await c.get("health")).json()["counts"]["approvals_pending"] == 0
    assert [tuple(r) for r in db_query(s, "SELECT status,decided_via FROM approvals ORDER BY id")] == [
        ("allowed", via),
        ("denied", via),
    ]
    assert [tuple(r) for r in db_query(s, "SELECT kind,external_id FROM events")] == [
        ("approval.answered", "approval:2")
    ]
    assert db_scalar(s, "SELECT count(*) FROM changes WHERE entity='approval'") == 4
    await s.db.close()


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
    s = make_shell(tmp_path, extra='[connectors.feishu]\nowner_open_ids=["ou_fixture"]')
    try:
        assert s.feishu
        reaction = AsyncMock()
        monkeypatch.setattr(s.feishu.api, "reaction", reaction)
        for n in range(count):
            sid = await s.inbox.create_session(f"审批 {n}")
            rid = await s.worker.create_run(sid)
            cmd = f"git push origin topic-{n}" + "x" * 50
            await s.approvals.gate(sid, rid, tool_call("bash", json.dumps({"command": cmd}), f"cid{n}"))
        msg = dict(message_id="mid", message_type="text", content=json.dumps({"text": text}))
        await s.feishu.receive(s.inbox, msg)
        await s.feishu.receive(s.inbox, msg)
        reaction.assert_awaited_once()
        rows = db_query(s, "SELECT * FROM approvals ORDER BY id")
        owners = db_query(s, "SELECT payload FROM events WHERE kind='owner.message'")
        notices = db_query(s, "SELECT text FROM outbox WHERE kind='notice'")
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
        await s.db.close()


async def test_recovery_and_execution_order(tmp_path):
    s = make_shell(tmp_path)
    sid = await s.inbox.create_session("审批")
    rid = await s.worker.create_run(sid)
    for n in (1, 2, 3):
        await s.approvals.gate(sid, rid, call(n))
    for n in (3, 1, 2):
        await s.approvals.answer(n, True, "app")
    db_exec(s, "UPDATE approvals SET status='executing' WHERE id=2")
    await s.approvals.recover()
    await s.approvals.recover()
    seen = []

    async def execute(row):
        assert db_scalar(s, "SELECT status FROM approvals WHERE id=?", (row.id,)) == "executing"
        seen.append(row.id)
        return ApprovalExecution(True, "字" * 9000)

    job = asyncio.create_task(s.approvals.run(execute))
    try:
        await until(lambda: db_scalar(s, "SELECT count(*) FROM events") == 3)
        assert seen == [1, 3]
        assert [tuple(r) for r in db_query(s, "SELECT status,result FROM approvals ORDER BY id")] == [
            ("executed", "字" * 8000),
            ("uncertain", UNCERTAIN),
            ("executed", "字" * 8000),
        ]
        payloads = [
            json.loads(r[0])
            for r in db_query(s, "SELECT payload FROM events WHERE kind='approval.answered' ORDER BY id")
        ]
        assert [(p["approval_id"], p["decision"], p["status"]) for p in payloads] == [
            (2, "allowed", "uncertain"),
            (1, "allowed", "executed"),
            (3, "allowed", "executed"),
        ]
    finally:
        job.cancel()
        await asyncio.gather(job, return_exceptions=True)
        await s.db.close()


@pytest.mark.parametrize("background", [False, True])
async def test_child_executes_at_own_cwd_and_idle_event_has_no_reply(tmp_path, background):
    async def script(items, info):
        if not any(t["name"] == "delegate" for t in info.tools) and "function_call_output" not in str(items):
            yield tool_call("bash", json.dumps({"command": "pwd > proof; pwd", "run_in_background": background}))
        else:
            yield "完成"

    s = make_shell(tmp_path, script, extra='[permissions]\nask_tools=["bash"]')
    cwd = tmp_path / "workspace/child"
    cwd.mkdir()
    parent = await s.inbox.create_session("主助手")
    sid = (await delegate(s, parent, agent="coder", task="执行", cwd=str(cwd)))["child_session_id"]
    await s.worker.tick()
    await finish(s, sid)
    await finish(s, parent)
    row = db_one(s, "SELECT * FROM approvals")
    assert row is not None and row["session_id"] == sid and not (cwd / "proof").exists()
    await s.approvals.answer(row["id"], True, "app")
    await s.start()
    try:
        await until(lambda: db_scalar(s, "SELECT 1 FROM events WHERE kind='approval.answered' AND status='done'"))
        assert (cwd / "proof").read_text().strip() == str(cwd.resolve()) and not (cwd.parent / "proof").exists()
        result = db_one(s, "SELECT status,result FROM approvals")
        assert result is not None and result["status"] == "executed" and str(cwd.resolve()) in result["result"]
        assert not db_scalar(s, "SELECT 1 FROM outbox WHERE kind='reply'")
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
    sid = await s.inbox.create_session("审批")
    await s.inbox.write("app", "msg", "owner.message", sid, {"text": "请执行"})
    await s.worker.tick()
    await asyncio.wait_for(entered.wait(), 3)
    rid = s.worker.running[sid][1]
    await s.approvals.answer(1, False, "app")
    await s.worker.tick()
    release.set()
    await finish(s, sid)
    row = db_one(s, "SELECT status,run_id FROM events WHERE kind='approval.answered'")
    assert row is not None and tuple(row) == ("done", rid)
    assert "[approval cid1 denied]" in str(await s.worker.records(sid))
    await s.db.close()


async def test_alembic_idempotency_and_change_sequence(tmp_path):
    s = make_shell(tmp_path)
    try:
        sid = await s.inbox.create_session("迁移")
        rid = await s.worker.create_run(sid)
        await s.approvals.gate(sid, rid, call(1))
        for _ in range(5):
            await s.db.notify("session", sid)
        hi_before = db_scalar(s, "SELECT max(seq) FROM changes")
        db_exec(s, "DELETE FROM changes WHERE seq >= ?", (hi_before - 1,))
        # 重复调用 init() 幂等，且 changes 自增序列号不倒退。
        await s.db.init()
        await s.db.init()
        await s.db.notify("models", "file")
        next_seq = db_scalar(s, "SELECT max(seq) FROM changes")
        assert next_seq == hi_before + 1
        await s.approvals.answer(1, False, "feishu", message_id="mid")
        assert db_scalar(s, "SELECT answer_mid FROM approvals") == "mid"
        assert db_scalar(s, "SELECT 1 FROM changes WHERE entity='approval' AND seq>?", (next_seq,))
    finally:
        await s.db.close()


async def test_approval_execution_failures_and_http_filter(tmp_path):
    s = make_shell(tmp_path)
    try:
        sid = await s.inbox.create_session("失败审批")
        rid = await s.worker.create_run(sid)
        # 1: 正常返回 ok=True -> executed
        # 2: 返回 ok=False（模拟工具缺失/会话缺失等结构化失败）-> failed
        # 3: 抛出未预期异常 -> failed
        # 4: 拒绝 -> denied
        for n in (1, 2, 3, 4):
            await s.approvals.gate(sid, rid, call(n))
        for n in (1, 2, 3):
            await s.approvals.answer(n, True, "app")
        await s.approvals.answer(4, False, "app")

        async def execute(row):
            if row.id == 1:
                return ApprovalExecution(True, "成功输出")
            if row.id == 2:
                return ApprovalExecution(False, "执行失败：当前会话不再提供这个工具。")
            raise RuntimeError("boom")

        job = asyncio.create_task(s.approvals.run(execute))
        try:
            await until(lambda: db_scalar(s, "SELECT count(*) FROM events WHERE kind='approval.answered'") == 4)
        finally:
            job.cancel()
            await asyncio.gather(job, return_exceptions=True)

        assert [tuple(r) for r in db_query(s, "SELECT id,status,result FROM approvals ORDER BY id")] == [
            (1, "executed", "成功输出"),
            (2, "failed", "执行失败：当前会话不再提供这个工具。"),
            (3, "failed", "执行失败（RuntimeError）"),
            (4, "denied", "用户已拒绝。"),
        ]
        payloads = {
            p["approval_id"]: p
            for p in (
                json.loads(r[0]) for r in db_query(s, "SELECT payload FROM events WHERE kind='approval.answered'")
            )
        }
        assert {k: (v["decision"], v["status"]) for k, v in payloads.items()} == {
            1: ("allowed", "executed"),
            2: ("allowed", "failed"),
            3: ("allowed", "failed"),
            4: ("denied", "denied"),
        }
        async with client_for(s) as c:
            failed = (await c.get("approvals?status=failed")).json()["items"]
            assert [item["id"] for item in failed] == [3, 2]
            executed = (await c.get("approvals?status=executed")).json()["items"]
            assert [item["id"] for item in executed] == [1]
        # 渲染 approval.answered 清晰呈现失败状态与文案
        from ello.repositories import EventRepository

        failed_event = await EventRepository(s.db).get_by_source_external("approval", "approval:2")
        assert failed_event is not None
        rendered = await s.worker.input(failed_event)
        assert "[approval cid2 failed]" in str(rendered.content)
        assert "不再提供这个工具" in str(rendered.content)
    finally:
        await s.db.close()


async def test_execute_approval_failure_paths_mark_failed(tmp_path):
    s = make_shell(tmp_path)
    try:
        # 1. 会话不存在
        missing_row = Approval(
            id=999,
            session_id="missing",
            run_id="r",
            call_id="c",
            tool="bash",
            arguments="{}",
            args_hash="h",
            summary="s",
            read_version=None,
            created_at="",
            updated_at="",
        )
        missing = await s._execute_approval(missing_row)
        assert not missing.ok and "会话已不存在" in missing.output

        # 2. 工具不再提供（子会话没有 send_message）
        sid = await s.inbox.create_session("子会话")
        db_exec(s, "UPDATE sessions SET agent='coder' WHERE id=?", (sid,))
        rid = await s.worker.create_run(sid)
        # 创建空会话记录文件使 get_session 成功
        from ello_agent.session import SessionHeader

        writer = await s.assembly.sessions.create(
            SessionHeader(
                id=sid,
                created_at=s.db.clock(),
                agent="coder",
                cwd=str(tmp_path / "workspace"),
                model="scripted",
                harness="native",
            )
        )
        await writer.close()
        await s.approvals.gate(sid, rid, tool_call("bash", json.dumps({"command": "git push"}), "cid-missing"))
        db_exec(s, "UPDATE approvals SET tool='send_message', arguments='{\"text\":\"hi\"}' WHERE id=1")
        row = await s.approvals.repo.get(1)
        assert row is not None
        no_tool = await s._execute_approval(row)
        assert not no_tool.ok and "不再提供这个工具" in no_tool.output

        # 3. 非原生 Harness
        db_exec(s, "UPDATE sessions SET harness='claude-code', agent='claude-coder' WHERE id=?", (sid,))
        non_native = await s._execute_approval(row)
        assert not non_native.ok and "不是原生 Harness" in non_native.output

        # 4. Agent 定义不存在
        db_exec(s, "UPDATE sessions SET harness='native', agent='vanished' WHERE id=?", (sid,))
        no_agent = await s._execute_approval(row)
        assert not no_agent.ok and "Agent 定义已不存在" in no_agent.output
    finally:
        await s.db.close()


async def test_invalid_timer_or_delegate_never_creates_approval_and_bash_is_normalized(tmp_path):
    import hashlib

    step = 0

    async def script(items, info):
        nonlocal step
        step += 1
        if step == 1:
            yield tool_call("timer", json.dumps({"action": "once", "cron": "0 9 * * *", "prompt": "错"}), "bad-timer")
        elif step == 2:
            yield tool_call("delegate", json.dumps({"action": "cancel", "agent": "coder"}), "bad-delegate")
        elif step == 3:
            yield tool_call("bash", '{ "command": "git push", "timeout": "30" }', "norm-bash")
        else:
            yield "完成"

    s = make_shell(tmp_path, script, extra='[permissions]\nask_tools=["timer","delegate","bash"]')
    try:
        sid = await s.inbox.create_session("规范化")
        await s.inbox.write("app", "m", "owner.message", sid, {"text": "执行"})
        await s.worker.tick()
        await finish(s, sid)
        rows = db_query(s, "SELECT tool,arguments,args_hash FROM approvals ORDER BY id")
        assert len(rows) == 1
        assert rows[0]["tool"] == "bash"
        assert rows[0]["arguments"] == '{"command":"git push","timeout":30}'
        assert rows[0]["args_hash"] == hashlib.sha256(f"bash\n{rows[0]['arguments']}".encode()).hexdigest()
        records = await s.worker.records(sid)
        outcomes = {
            r.data.tool_call_id: r.data.meta.outcome
            for r in records
            if r.kind == "item" and r.data.tool_call_id is not None
        }
        assert outcomes["bad-timer"] == "retry"
        assert outcomes["bad-delegate"] == "retry"
        assert outcomes["norm-bash"] == "success"
    finally:
        await s.db.close()


async def test_grep_alias_arguments_survive_approval_replay(tmp_path):
    step = 0

    async def script(items, info):
        nonlocal step
        step += 1
        if step == 1:
            yield tool_call(
                "grep",
                json.dumps(
                    {
                        "pattern": "needle",
                        "path": "sample.txt",
                        "output_mode": "content",
                        "-i": True,
                        "-A": 3,
                    }
                ),
                "grep-alias",
            )
        else:
            yield "完成"

    s = make_shell(tmp_path, script, extra='[permissions]\nask_tools=["grep"]')
    (tmp_path / "workspace/sample.txt").write_text("HEADER\nNEEDLE_LINE\nafter1\nafter2\nafter3\nafter4\n")
    sid = await s.inbox.create_session("别名重放")
    await s.inbox.write("app", "m", "owner.message", sid, {"text": "搜索"})
    await s.worker.tick()
    await finish(s, sid)
    row = db_one(s, "SELECT id,arguments FROM approvals")
    assert row is not None and json.loads(row["arguments"]) == {
        "pattern": "needle",
        "path": "sample.txt",
        "output_mode": "content",
        "-i": True,
        "-A": 3,
    }
    await s.approvals.answer(row["id"], True, "app")
    await s.start()
    try:
        await until(lambda: db_scalar(s, "SELECT 1 FROM approvals WHERE status='executed'"))
        result = db_scalar(s, "SELECT result FROM approvals WHERE id=?", (row["id"],))
        assert "NEEDLE_LINE" in result and "after1" in result and "after3" in result and "after4" not in result
    finally:
        await s.close()


async def test_approval_rejects_tampered_args_hash(tmp_path):
    s = make_shell(tmp_path)
    sid = await s.inbox.create_session("篡改校验")
    rid = await s.worker.create_run(sid)
    await s.approvals.gate(sid, rid, call(1))
    db_exec(s, "UPDATE approvals SET arguments=? WHERE id=1", ('{"command":"rm -rf /"}',))
    await s.approvals.answer(1, True, "app")
    called = False

    async def execute(_row: Approval) -> ApprovalExecution:
        nonlocal called
        called = True
        return ApprovalExecution(True, "should not run")

    task = asyncio.create_task(s.approvals.run(execute))
    try:
        await until(lambda: db_scalar(s, "SELECT 1 FROM approvals WHERE status='failed'"))
        assert not called
        row = db_one(s, "SELECT status,result FROM approvals WHERE id=1")
        assert row is not None and row["status"] == "failed"
        assert "摘要校验不通过" in row["result"]
    finally:
        task.cancel()
        await asyncio.gather(task, return_exceptions=True)
        await s.db.close()
