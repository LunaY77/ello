"""验证系统整理与两种委派运行的记忆权限、纠正和抽取边界。"""

import json

import pytest

from ello.services.memory.facade import DREAM_PROMPT
from ello_agent.memory import MemoryType, TopicDraft
from ello_agent.models.scripted import tool_call
from tests.test_delegation import delegate, finish, make_shell


@pytest.mark.parametrize("agent", ["coder", "claude-coder"])
async def test_child_feedback_without_extraction(tmp_path, monkeypatch, agent):
    prompts = []
    tools = []

    async def script(items, info):
        prompts.append(info.params["instructions"])
        tools.append({t["name"] for t in info.tools})
        yield "收到"

    s = make_shell(tmp_path, script)
    service = s.assembly.memory
    assert service
    idle = []
    monkeypatch.setattr(service, "idle", idle.append)
    await service.store.write(
        TopicDraft(name="style", description="称呼", type=MemoryType.FEEDBACK, body="请称主人为岛主"),
        expected_revision=None,
    )
    p = s.inbox.create_session("父")
    sid = (await delegate(s, p, agent=agent, task="复述"))["child_session_id"]
    await s.worker.tick()
    await finish(s, sid)
    await finish(s, p)
    assert idle == [p]
    parent_prompt = prompts[-1]
    assert "请称主人为岛主" in parent_prompt and "每个跨多次运行的任务" in parent_prompt
    assert {"memory_read", "memory_write", "memory_delete"} <= tools[-1]
    if agent == "coder":
        assert tools[0] & {"memory_read", "memory_write", "memory_delete"} == {"memory_read"}
        child_prompt = prompts[0]
    else:
        assert s.assembly.agents.load(agent).tools is None
        raw = s.assembly.sessions.path(sid).with_suffix(".raw.jsonl")
        child_prompt = json.loads(raw.read_text().splitlines()[0])["line"]["args"][-1]
    assert "请称主人为岛主" in child_prompt and "每个跨多次运行的任务" not in child_prompt
    s.db.sql.close()


async def test_dream_can_delegate(tmp_path):
    async def script(items, info):
        if "delegate" in {t["name"] for t in info.tools} and not any(i.get("call_id") == "dream-call" for i in items):
            yield tool_call("delegate", json.dumps(dict(agent="coder", task="查看整理进度")), "dream-call")
        else:
            yield "完成"

    s = make_shell(tmp_path, script)
    s.timers.ensure_dream(True, "0 4 * * *", DREAM_PROMPT)
    tid = s.db.sql.execute("SELECT id FROM timers WHERE name='dream'").fetchone()[0]
    p = s.inbox.create_session("dream", timer_id=tid)
    s.inbox.write("timer", "fire", "timer.due", p, dict(timer_kind="schedule", name="dream", prompt=DREAM_PROMPT))
    await s.worker.tick()
    await finish(s, p)
    sid = s.db.sql.execute(
        "SELECT id FROM sessions WHERE parent_id=? AND parent_call_id='dream-call'", (p,)
    ).fetchone()[0]
    await finish(s, sid)
    await finish(s, p)
    assert (
        s.db.sql.execute("SELECT status FROM events WHERE session_id=? AND kind='delegation.done'", (p,)).fetchone()[0]
        == "done"
    )
    s.db.sql.close()
