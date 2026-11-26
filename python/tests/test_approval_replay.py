"""原运行结束或外壳重启后的审批执行。"""

import json
import os

import pytest

from ello_agent.memory import MemoryType, TopicDraft
from ello_agent.models.scripted import tool_call
from tests.support import db_one, db_query, db_scalar, write_skill
from tests.test_delegation import finish, make_shell, until


def sequence(*calls):
    remaining = iter(calls)

    async def script(items, info):
        item = next(remaining, None)
        yield item if item is not None else "完成"

    return script


async def completed_run(s):
    sid = await s.inbox.create_session("审批")
    await s.inbox.write("app", "message", "owner.message", sid, {"text": "执行"})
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
    await s.approvals.answer(1, True, "app")
    if mode == "restart":
        await s.assembly.close()
        await s.db.close()
        s = make_shell(tmp_path)
    await s.start()
    try:
        await until(lambda: db_scalar(s, "SELECT 1 FROM approvals WHERE status IN ('executed','failed')"))
        row = db_one(s, "SELECT status,result FROM approvals")
        assert row is not None
        status, result = row
        if mode == "unread":
            assert status == "failed" and "has not been read" in result and file.read_text() == "before"
        elif mode == "changed":
            assert status == "failed" and "has been modified" in result and file.read_text() == "external"
        else:
            assert status == "executed" and file.read_text() == "after"
    finally:
        await s.close()


@pytest.mark.parametrize(
    "name,args",
    [
        ("send_message", {"text": "原运行批准的消息"}),
        ("timer", {"action": "recurring", "cron": "0 9 * * *", "name": "每天", "prompt": "检查"}),
        ("delegate", {"agent": "coder", "task": "请返回收据"}),
    ],
)
async def test_facade_actions_after_completion(tmp_path, name, args):
    s = make_shell(tmp_path, sequence(tool_call(name, json.dumps(args))), extra=f'[permissions]\nask_tools=["{name}"]')
    parent = await completed_run(s)
    original = db_scalar(s, "SELECT run_id FROM approvals")
    await s.approvals.answer(1, True, "app")
    await s.start()
    try:
        await until(lambda: db_scalar(s, "SELECT 1 FROM approvals WHERE status='executed'"))
        if name == "send_message":
            row = db_one(s, "SELECT * FROM outbox WHERE kind='message'")
            assert (
                row is not None
                and row["text"] == args["text"]
                and row["session_id"] == parent
                and row["run_id"] == original
            )
        elif name == "timer":
            assert db_scalar(s, "SELECT 1 FROM timers WHERE name='每天' AND status='active'")
        else:
            await until(
                lambda: db_scalar(
                    s,
                    "SELECT 1 FROM events WHERE kind='delegation.done' AND session_id=? AND status='done'",
                    (parent,),
                )
            )
            assert db_scalar(
                s,
                "SELECT 1 FROM sessions s JOIN runs r ON s.id=r.session_id "
                "WHERE s.parent_id=? AND r.status='completed'",
                (parent,),
            )
    finally:
        await s.close()


async def test_background_bash_times_out_and_releases_queue(tmp_path):
    slow = tool_call(
        "bash",
        json.dumps(dict(command='printf "%s" "$$" > sleep.pid; exec sleep 600', timeout=1, run_in_background=True)),
        "slow",
    )
    fast = tool_call("bash", json.dumps(dict(command="printf next")), "fast")
    s = make_shell(tmp_path, sequence(slow, fast), extra='[permissions]\nask_tools=["bash"]')
    await completed_run(s)
    for aid in (1, 2):
        await s.approvals.answer(aid, True, "app")
    await s.start()
    try:
        await until(lambda: db_scalar(s, "SELECT 1 FROM approvals WHERE id=2 AND status='executed'"))
        rows = [tuple(r) for r in db_query(s, "SELECT status,result FROM approvals ORDER BY id")]
        assert rows[0][0] == "failed" and "按前台执行失败" in rows[0][1] and "timed out" in rows[0][1]
        assert rows[1] == ("executed", "next")
        pid = int((tmp_path / "workspace/sleep.pid").read_text())
        with pytest.raises(ProcessLookupError):
            os.kill(pid, 0)
    finally:
        await s.close()


async def test_remaining_tools_after_run(tmp_path):
    args = {
        "read": {"file_path": "sample.txt"},
        "glob": {"pattern": "*.txt"},
        "grep": {"pattern": "example", "path": "sample.txt"},
        "skill": {"skill": "demo"},
        "memory_write": {"name": "test-topic", "type": "user", "description": "偏好", "body": "测试"},
        "memory_read": {"name": "test-topic"},
        "memory_delete": {"name": "delete-topic"},
    }
    expected = ["example", "sample.txt", "sample.txt", "Follow these steps", "Created memory", "测试", "Deleted memory"]
    tasks = ("bash_output", "task_status", "task_wait", "task_cancel")
    rules = json.dumps([*args, *tasks])
    index = 0
    task_id = None

    async def script(items, info):
        nonlocal index, task_id
        index += 1
        if index == 1:
            yield tool_call("bash", json.dumps(dict(command="true", run_in_background=True)), "background")
        elif index <= 1 + len(args) + len(tasks):
            if task_id is None:
                output = next(i["output"] for i in items if i.get("type") == "function_call_output")
                task_id = json.loads(output)["task_id"]
            name = [*args, *tasks][index - 2]
            yield tool_call(name, json.dumps(args.get(name, {"task_id": task_id})), name)
        else:
            yield "完成"

    s = make_shell(tmp_path, script, extra=f"[permissions]\nask_tools={rules}")
    write_skill(tmp_path / "skills", "demo")
    (tmp_path / "workspace/sample.txt").write_text("example")
    topic = await s.assembly.library.memory().write(
        TopicDraft(name="delete-topic", description="测试", type=MemoryType.USER, body="待删"), expected_revision=None
    )
    assert topic.revision
    args["memory_delete"]["expected_revision"] = topic.revision
    await completed_run(s)
    rows = db_query(s, "SELECT id,tool FROM approvals ORDER BY id")
    assert [r["tool"] for r in rows] == [*args, *tasks]
    for row in rows:
        await s.approvals.answer(row["id"], True, "app")
    await s.start()
    try:
        await until(lambda: not db_scalar(s, "SELECT 1 FROM approvals WHERE status NOT IN ('executed','failed')"))
        rows = [tuple(r) for r in db_query(s, "SELECT status,result FROM approvals ORDER BY id")]
        for (status, result), marker in zip(rows[: len(args)], expected, strict=True):
            assert status == "executed" and marker in result
        for status, result in rows[len(args) :]:
            assert status == "failed" and ("belongs to another agent" in result or "not found" in result)
    finally:
        await s.close()
