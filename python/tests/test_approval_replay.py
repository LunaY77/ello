"""原运行结束或外壳重启后的审批执行。"""

import json
import os

import pytest

from ello_agent.models.scripted import tool_call
from tests.test_delegation import finish, make_shell, until


def sequence(*calls):
    remaining = iter(calls)

    async def script(items, info):
        item = next(remaining, None)
        yield item if item is not None else "完成"

    return script


async def completed_run(s):
    sid = s.inbox.create_session("审批")
    s.inbox.write("app", "message", "owner.message", sid, {"text": "执行"})
    await s.worker.tick()
    await finish(s, sid)
    assert not s.worker.running
    return sid


@pytest.mark.parametrize("tool", ["edit", "write"])
@pytest.mark.parametrize("mode", ["unchanged", "changed", "unread", "restart"])
async def test_overwrite_uses_original_read(tmp_path, tool, mode):
    calls = [] if mode == "unread" else [tool_call("read", '{"file_path":"data"}', "read")]
    args = {"old_string": "before", "new_string": "after"} if tool == "edit" else {"content": "after"}
    calls.append(tool_call(tool, json.dumps(dict(file_path="./data", **args)), "overwrite"))
    s = make_shell(tmp_path, sequence(*calls), extra=f'[permissions]\nask_tools=["{tool}"]')
    file = tmp_path / "workspace/data"
    file.write_text("before")
    await completed_run(s)
    assert file.read_text() == "before"
    if mode == "changed":
        file.write_text("external")
        st = file.stat()
        os.utime(file, ns=(st.st_atime_ns, st.st_mtime_ns + 2_000_000_000))
    s.approvals.answer(1, True, "app")
    if mode == "restart":
        await s.assembly.close()
        s.db.sql.close()
        s = make_shell(tmp_path)
    await s.start()
    try:
        await until(lambda: s.db.sql.execute("SELECT 1 FROM approvals WHERE status='executed'").fetchone())
        result = s.db.sql.execute("SELECT result FROM approvals").fetchone()[0]
        if mode == "unread":
            assert "has not been read" in result and file.read_text() == "before"
        elif mode == "changed":
            assert "has been modified" in result and file.read_text() == "external"
        else:
            assert file.read_text() == "after"
    finally:
        await s.close()


@pytest.mark.parametrize(
    "name,args",
    [
        ("send_message", {"text": "原运行批准的消息"}),
        ("schedule", {"action": "schedule", "cron": "0 9 * * *", "name": "每天", "prompt": "检查"}),
        ("delegate", {"agent": "coder", "task": "请返回收据"}),
    ],
)
async def test_facade_actions_after_completion(tmp_path, name, args):
    s = make_shell(tmp_path, sequence(tool_call(name, json.dumps(args))), extra=f'[permissions]\nask_tools=["{name}"]')
    sql = s.db.sql
    parent = await completed_run(s)
    original = sql.execute("SELECT run_id FROM approvals").fetchone()[0]
    s.approvals.answer(1, True, "app")
    await s.start()
    try:
        await until(lambda: sql.execute("SELECT 1 FROM approvals WHERE status='executed'").fetchone())
        if name == "send_message":
            row = sql.execute("SELECT * FROM outbox WHERE kind='message'").fetchone()
            assert row["text"] == args["text"] and row["session_id"] == parent and row["run_id"] == original
        elif name == "schedule":
            assert sql.execute("SELECT 1 FROM timers WHERE name='每天' AND status='active'").fetchone()
        else:
            await until(
                lambda: sql.execute(
                    "SELECT 1 FROM events WHERE kind='delegation.done' AND session_id=? AND status='done'", (parent,)
                ).fetchone()
            )
            assert sql.execute(
                "SELECT 1 FROM sessions s JOIN runs r ON s.id=r.session_id WHERE s.parent_id=? AND r.status='completed'",
                (parent,),
            ).fetchone()
    finally:
        await s.close()
