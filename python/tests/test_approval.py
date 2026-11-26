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
from ello.db import SCHEMA_VERSION
from ello.permissions import UNCERTAIN, ApprovalExecution, decide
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
        return ApprovalExecution(True, "字" * 9000)

    job = asyncio.create_task(s.approvals.run(execute))
    try:
        await until(lambda: sql.execute("SELECT count(*) FROM events").fetchone()[0] == 3)
        assert seen == [1, 3]
        assert [tuple(r) for r in sql.execute("SELECT status,result FROM approvals ORDER BY id")] == [
            ("executed", "字" * 8000),
            ("uncertain", UNCERTAIN),
            ("executed", "字" * 8000),
        ]
        payloads = [
            json.loads(r[0])
            for r in sql.execute("SELECT payload FROM events WHERE kind='approval.answered' ORDER BY id")
        ]
        assert [(p["approval_id"], p["decision"], p["status"]) for p in payloads] == [
            (2, "allowed", "uncertain"),
            (1, "allowed", "executed"),
            (3, "allowed", "executed"),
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


@pytest.mark.parametrize("version", [1, 2, 3])
async def test_migrate_existing_approval(tmp_path, version):
    s = make_shell(tmp_path)
    sid = s.inbox.create_session("迁移")
    rid = s.worker.create_run(sid)
    await s.approvals.gate(sid, rid, call(1))
    # 模拟旧库 schema 约束并制造 changes 删除后的高水位序列号，验证迁移不倒退。
    for _ in range(5):
        s.db.notify("session", sid)
    hi_before = s.db.sql.execute("SELECT max(seq) FROM changes").fetchone()[0]
    s.db.sql.execute("DELETE FROM changes WHERE seq >= ?", (hi_before - 1,))
    s.db.sql.close()

    raw = sqlite3.connect(tmp_path / "ello.db", isolation_level=None)
    try:
        raw.execute("PRAGMA foreign_keys=ON")
        raw.execute("DROP INDEX approvals_answer_mid")
        raw.execute("DROP INDEX approvals_status")
        old_cols = (
            "id,session_id,run_id,call_id,tool,arguments,args_hash,summary,status,decided_via,result,created_at,updated_at"
            + (",read_version" if version >= 2 else "")
            + (",answer_mid" if version == 3 else "")
        )
        extra_defs = ("read_version TEXT," if version >= 2 else "") + ("answer_mid TEXT," if version == 3 else "")
        raw.execute(
            f"""CREATE TABLE approvals_old (
              id INTEGER PRIMARY KEY,
              session_id TEXT NOT NULL REFERENCES sessions(id),
              run_id TEXT NOT NULL REFERENCES runs(id),
              call_id TEXT NOT NULL,
              tool TEXT NOT NULL,
              arguments TEXT NOT NULL,
              {extra_defs}
              args_hash TEXT NOT NULL,
              summary TEXT NOT NULL,
              status TEXT NOT NULL DEFAULT 'pending'
                     CHECK (status IN ('pending', 'allowed', 'denied', 'executing', 'executed', 'uncertain')),
              decided_via TEXT,
              result TEXT,
              created_at TEXT NOT NULL,
              updated_at TEXT NOT NULL,
              UNIQUE (session_id, call_id)
            )"""
        )
        raw.execute(f"INSERT INTO approvals_old({old_cols}) SELECT {old_cols} FROM approvals")
        raw.execute("DROP TABLE approvals")
        raw.execute("ALTER TABLE approvals_old RENAME TO approvals")
        raw.execute(
            """CREATE TABLE changes_old (
              seq INTEGER PRIMARY KEY AUTOINCREMENT,
              entity TEXT NOT NULL CHECK (entity IN ('session', 'run', 'timer', 'outbox', 'approval', 'memory')),
              entity_id TEXT NOT NULL,
              at TEXT NOT NULL
            )"""
        )
        raw.execute("INSERT INTO changes_old(seq,entity,entity_id,at) SELECT seq,entity,entity_id,at FROM changes")
        raw.execute("DROP TABLE changes")
        raw.execute("ALTER TABLE changes_old RENAME TO changes")
        raw.execute("UPDATE sqlite_sequence SET seq=? WHERE name='changes'", (hi_before,))
        raw.execute(f"PRAGMA user_version={version}")
    finally:
        raw.close()

    s = make_shell(tmp_path)
    try:
        sql = s.db.sql
        assert sql.execute("PRAGMA user_version").fetchone()[0] == SCHEMA_VERSION
        assert not sql.execute("PRAGMA foreign_key_check").fetchall()
        assert tuple(sql.execute("SELECT status,read_version,answer_mid FROM approvals").fetchone()) == (
            "pending",
            None,
            None,
        )
        assert sql.execute("SELECT seq FROM sqlite_sequence WHERE name='changes'").fetchone()[0] == hi_before
        # 迁移后允许写入 entity='models' 且新 seq 严格大于原高水位。
        s.db.notify("models", "file")
        next_seq = sql.execute("SELECT max(seq) FROM changes").fetchone()[0]
        assert next_seq == hi_before + 1
        # 迁移后审批触发器和 status='failed' 均正常工作。
        s.approvals.answer(1, False, "feishu", message_id="mid")
        assert sql.execute("SELECT answer_mid FROM approvals").fetchone()[0] == "mid"
        assert sql.execute("SELECT 1 FROM changes WHERE entity='approval' AND seq>?", (next_seq,)).fetchone()
        sql.execute("UPDATE approvals SET status='failed' WHERE id=1")
        assert sql.execute("SELECT status FROM approvals WHERE id=1").fetchone()[0] == "failed"
    finally:
        s.db.sql.close()


async def test_approval_execution_failures_and_http_filter(tmp_path):
    s = make_shell(tmp_path)
    sql = s.db.sql
    try:
        sid = s.inbox.create_session("失败审批")
        rid = s.worker.create_run(sid)
        # 1: 正常返回 ok=True -> executed
        # 2: 返回 ok=False（模拟工具缺失/会话缺失等结构化失败）-> failed
        # 3: 抛出未预期异常 -> failed
        # 4: 拒绝 -> denied
        for n in (1, 2, 3, 4):
            await s.approvals.gate(sid, rid, call(n))
        for n in (1, 2, 3):
            s.approvals.answer(n, True, "app")
        s.approvals.answer(4, False, "app")

        async def execute(row):
            if row["id"] == 1:
                return ApprovalExecution(True, "成功输出")
            if row["id"] == 2:
                return ApprovalExecution(False, "执行失败：当前会话不再提供这个工具。")
            raise RuntimeError("boom")

        job = asyncio.create_task(s.approvals.run(execute))
        try:
            await until(
                lambda: sql.execute("SELECT count(*) FROM events WHERE kind='approval.answered'").fetchone()[0] == 4
            )
        finally:
            job.cancel()
            await asyncio.gather(job, return_exceptions=True)

        assert [tuple(r) for r in sql.execute("SELECT id,status,result FROM approvals ORDER BY id")] == [
            (1, "executed", "成功输出"),
            (2, "failed", "执行失败：当前会话不再提供这个工具。"),
            (3, "failed", "执行失败（RuntimeError）"),
            (4, "denied", "主人已拒绝。"),
        ]
        payloads = {
            p["approval_id"]: p
            for p in (
                json.loads(r[0]) for r in sql.execute("SELECT payload FROM events WHERE kind='approval.answered'")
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
        failed_event = sql.execute("SELECT * FROM events WHERE external_id='approval:2'").fetchone()
        rendered = await s.worker.input(failed_event)
        assert "[approval cid2 failed]" in str(rendered.content)
        assert "不再提供这个工具" in str(rendered.content)
    finally:
        sql.close()


async def test_execute_approval_failure_paths_mark_failed(tmp_path):
    s = make_shell(tmp_path)
    sql = s.db.sql
    try:
        # 1. 会话不存在
        missing_row = sql.execute(
            "SELECT 'missing' AS session_id, 'r' AS run_id, 'c' AS call_id, "
            "'bash' AS tool, '{}' AS arguments, NULL AS read_version"
        ).fetchone()
        missing = await s._execute_approval(missing_row)
        assert not missing.ok and "会话已不存在" in missing.output

        # 2. 工具不再提供（子会话没有 send_message）
        sid = s.inbox.create_session("子会话")
        sql.execute("UPDATE sessions SET agent='coder' WHERE id=?", (sid,))
        rid = s.worker.create_run(sid)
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
        sql.execute("UPDATE approvals SET tool='send_message', arguments='{\"text\":\"hi\"}' WHERE id=1")
        row = sql.execute("SELECT * FROM approvals WHERE id=1").fetchone()
        no_tool = await s._execute_approval(row)
        assert not no_tool.ok and "不再提供这个工具" in no_tool.output

        # 3. 非原生 Harness
        sql.execute("UPDATE sessions SET harness='claude-code', agent='claude-coder' WHERE id=?", (sid,))
        non_native = await s._execute_approval(row)
        assert not non_native.ok and "不是原生 Harness" in non_native.output

        # 4. Agent 定义不存在
        sql.execute("UPDATE sessions SET harness='native', agent='vanished' WHERE id=?", (sid,))
        no_agent = await s._execute_approval(row)
        assert not no_agent.ok and "Agent 定义已不存在" in no_agent.output
    finally:
        sql.close()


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
        sid = s.inbox.create_session("规范化")
        s.inbox.write("app", "m", "owner.message", sid, {"text": "执行"})
        await s.worker.tick()
        await finish(s, sid)
        rows = s.db.sql.execute("SELECT tool,arguments,args_hash FROM approvals ORDER BY id").fetchall()
        assert len(rows) == 1
        assert rows[0]["tool"] == "bash"
        assert rows[0]["arguments"] == '{"command":"git push","timeout":30}'
        assert rows[0]["args_hash"] == hashlib.sha256(f"bash\n{rows[0]['arguments']}".encode()).hexdigest()
        records = await s.worker.records(sid)
        outcomes = {
            r.data.item["call_id"]: r.data.meta.outcome
            for r in records
            if r.kind == "item" and r.data.item.get("type") == "function_call_output"
        }
        assert outcomes["bad-timer"] == "retry"
        assert outcomes["bad-delegate"] == "retry"
        assert outcomes["norm-bash"] == "success"
    finally:
        s.db.sql.close()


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
    sid = s.inbox.create_session("别名重放")
    s.inbox.write("app", "m", "owner.message", sid, {"text": "搜索"})
    await s.worker.tick()
    await finish(s, sid)
    row = s.db.sql.execute("SELECT id,arguments FROM approvals").fetchone()
    assert json.loads(row["arguments"]) == {
        "pattern": "needle",
        "path": "sample.txt",
        "output_mode": "content",
        "-i": True,
        "-A": 3,
    }
    s.approvals.answer(row["id"], True, "app")
    await s.start()
    try:
        await until(lambda: s.db.sql.execute("SELECT 1 FROM approvals WHERE status='executed'").fetchone())
        result = s.db.sql.execute("SELECT result FROM approvals WHERE id=?", (row["id"],)).fetchone()[0]
        assert "NEEDLE_LINE" in result and "after1" in result and "after3" in result and "after4" not in result
    finally:
        await s.close()


async def test_approval_rejects_tampered_args_hash(tmp_path):
    s = make_shell(tmp_path)
    sid = s.inbox.create_session("篡改校验")
    rid = s.worker.create_run(sid)
    await s.approvals.gate(sid, rid, call(1))
    s.db.sql.execute("UPDATE approvals SET arguments=? WHERE id=1", ('{"command":"rm -rf /"}',))
    s.db.sql.commit()
    s.approvals.answer(1, True, "app")
    called = False

    async def execute(_row: sqlite3.Row) -> ApprovalExecution:
        nonlocal called
        called = True
        return ApprovalExecution(True, "should not run")

    task = asyncio.create_task(s.approvals.run(execute))
    try:
        await until(lambda: s.db.sql.execute("SELECT 1 FROM approvals WHERE status='failed'").fetchone())
        assert not called
        row = s.db.sql.execute("SELECT status,result FROM approvals WHERE id=1").fetchone()
        assert row["status"] == "failed"
        assert "摘要校验不通过" in row["result"]
    finally:
        task.cancel()
        await asyncio.gather(task, return_exceptions=True)
        s.db.sql.close()
