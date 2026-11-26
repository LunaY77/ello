"""真实 Ello 服务、假模型下的系统日程、逐次上下文和空闲抽取。"""

import asyncio
import json
import os
from contextlib import asynccontextmanager
from datetime import datetime, timedelta
from uuid import uuid4

import pytest

from ello.assembly import Paths, build
from ello.services.shell import Shell
from ello_agent.models import tool_call
from tests.support import Models
from tests.test_shell import Clock, client_for


@asynccontextmanager
async def serving(home, models, clock, policy="extract=false"):
    (home / "config.toml").write_text('[models]\nsource="file"\n[worker]\nmerge_window_seconds=0\n[memory]\n' + policy)
    shell = Shell(build(Paths(home), resolver=models), clock)
    await shell.start()
    try:
        async with client_for(shell) as client:
            yield shell, client
    finally:
        await shell.close()


async def done(shell, count):
    from tests.support import db_scalar

    async with asyncio.timeout(5):
        while db_scalar(shell, "SELECT count(*) FROM runs WHERE status!='running'") < count:
            await shell.db.changed.wait()
    assert not db_scalar(shell, "SELECT 1 FROM runs WHERE status='failed'")


async def message(c, sid, text):
    (await c.post(f"sessions/{sid}/messages", json={"client_id": str(uuid4()), "text": text})).raise_for_status()


async def test_dream_sync_pause_disable_resume(tmp_path):
    clock, models = Clock(), Models()
    async with serving(tmp_path, models, clock) as (s, c):
        [dream] = (await c.get("timers")).json()["items"]
        tid = dream["id"]
        path = f"timers/{tid}"
        assert (dream["cron"], dream["timezone"], dream["created_by"]) == ("0 4 * * *", s.zone.key, "system")
        assert datetime.fromisoformat(dream["next_fire_at"]).astimezone(s.zone).hour == 4
        assert (await c.delete(path)).json()["error"]["code"] == "A0006"
        assert (await c.patch(path, json={"status": "paused"})).status_code == 200
    async with serving(tmp_path, models, clock, 'dream_cron="30 5 * * *"') as (s, c):
        [dream] = (await c.get("timers")).json()["items"]
        assert (dream["id"], dream["cron"], dream["status"]) == (tid, "30 5 * * *", "paused")
        clock.now = datetime.fromisoformat(dream["next_fire_at"])
        await s.timers.tick()
        assert not (await c.get(f"sessions?timer={tid}")).json()["items"]
        assert (await c.patch(path, json={"status": "active"})).status_code == 200
    async with serving(tmp_path, models, clock, "enabled=false") as (s, c):
        clock.now += timedelta(days=2)
        await s.timers.tick()
        assert not (await c.get(f"sessions?timer={tid}")).json()["items"]
        assert (await c.patch(path, json={"status": "active"})).status_code == 409
    async with serving(tmp_path, models, clock) as (s, c):
        [dream] = (await c.get("timers")).json()["items"]
        assert (dream["id"], dream["status"]) == (tid, "active")
        assert datetime.fromisoformat(dream["next_fire_at"]) > clock.now


async def test_dream_runs_in_fresh_sessions_without_delivery(tmp_path):
    inputs = []

    async def auxiliary(items, info):
        inputs.append(items[-1]["content"][0]["text"])
        assert "project topic" in info.params["instructions"]
        yield "整理完成"

    clock = Clock()
    async with serving(tmp_path, Models(replies={"auxiliary": auxiliary}), clock) as (s, c):
        for count in (1, 2):
            [timer] = (await c.get("timers")).json()["items"]
            clock.now = datetime.fromisoformat(timer["next_fire_at"])
            await s.timers.tick()
            await done(s, count)
        sessions = (await c.get(f"sessions?timer={timer['id']}")).json()["items"]
        assert len({row["id"] for row in sessions if row["agent"] == "ello"}) == 2
        assert len(inputs) == 2 and all(
            all(x in text for x in ('reply="not_expected"', "重复", "过时", "多次执行", "不给用户发消息"))
            for text in inputs
        )
        assert all("只有用户明确撤销，或有更新的纠正替代它时，才能删改" in text for text in inputs)
        assert not (await c.get("outbox")).json()["items"]


async def test_context_reloads_in_same_session_after_tool_and_http_writes(tmp_path):
    prompts = []
    draft = {"name": "style", "type": "feedback", "description": "答复格式", "body": "先说结论"}

    async def facade(items, info):
        prompts.append(info.params["instructions"])
        if len(prompts) == 1:
            yield tool_call("memory_write", json.dumps(draft))
        else:
            yield "好"

    async with serving(tmp_path, Models(replies={"primary": facade}), Clock()) as (s, c):
        sid = (await c.post("sessions", json={"title": "交流"})).json()["id"]
        after = (await c.get("changes?wait=0")).json()["seq"]
        await message(c, sid, "纠正一下答复格式")
        await done(s, 1)
        changes = (await c.get(f"changes?after={after}&wait=0")).json()["changes"]
        assert any(x["entity"] == "memory" and x["entity_id"] == "style" for x in changes)
        await message(c, sid, "再回答一次")
        await done(s, 2)
        assert "先说结论" in prompts[-1]
        rev = (await c.get("memory/style")).json()["revision"]
        (
            await c.put(
                "memory/style",
                json={"type": "feedback", "description": "新索引说明", "body": "结尾附日期", "expected_revision": rev},
            )
        ).raise_for_status()
        for key, text in (("agents_md", "用户指令甲"), ("ello_md", "用户指令乙")):
            (await c.put(f"instructions/{key}", json={"text": text, "expected_revision": None})).raise_for_status()
        await message(c, sid, "重读")
        await done(s, 3)
        assert all(x in prompts[-1] for x in ("用户指令甲", "用户指令乙", "结尾附日期", "新索引说明"))
        assert "先说结论" not in prompts[-1]


async def test_idle_extract_does_not_hold_facade_lane(tmp_path, monkeypatch):
    entered, release = asyncio.Event(), asyncio.Event()
    observed = []

    async def auxiliary(items, info):
        observed.append(items[-1]["content"][0]["text"])
        entered.set()
        await release.wait()
        yield "No changes."

    loop = asyncio.get_running_loop()
    call_later = loop.call_later
    expiry = []

    def timer(delay, callback, *args, **kwargs):
        handle = call_later(delay, callback, *args, **kwargs)
        if delay == 17 * 60:
            expiry.append((handle, callback))
        return handle

    monkeypatch.setattr(loop, "call_later", timer)
    models = Models()
    models.replies["auxiliary"] = auxiliary
    async with serving(tmp_path, models, Clock(), "extract_idle_minutes=17") as (s, c):
        sid = (await c.post("sessions", json={"title": "会话"})).json()["id"]
        try:
            for i in (1, 2):
                await message(c, sid, f"事实{i}")
                await done(s, i)
            assert not entered.is_set() and expiry[0][0].cancelled()
            handle, fire = expiry[-1]
            handle.cancel()
            fire()
            await asyncio.wait_for(entered.wait(), 5)
            await message(c, sid, "继续工作")
            await done(s, 3)
            assert "事实1" in observed[0] and "事实2" in observed[0] and not release.is_set()
        finally:
            release.set()


async def test_full_owner_quota_allows_dream(tmp_path):
    from ello.services.timers import TimerConflict

    config = "[timers]\nmax_active=1"
    async with serving(tmp_path, Models(), Clock(), "enabled=false\n" + config) as (s, _):
        tid = (await s.timers.schedule(None, "用户", "执行", "0 9 * * *"))["timer_id"]
    async with serving(tmp_path, Models(), Clock(), config) as (s, c):
        assert len((await c.get("timers")).json()["items"]) == 2
        await s.timers.change(tid, "cancelled")
        await s.timers.schedule(None, "用户", "执行", "0 9 * * *")
        with pytest.raises(TimerConflict):
            await s.timers.schedule(None, "超限", "执行", "0 9 * * *")


async def test_invalid_dream_cron_does_not_block_start(tmp_path):
    async with serving(tmp_path, Models(), Clock(), 'dream_cron="bad"') as (_, c):
        assert (await c.get("health")).status_code == 200
        assert not (await c.get("timers")).json()["items"]
    assert "dream" in (tmp_path / "logs/ello.log").read_text()


@pytest.mark.parametrize(("budget", "expanded"), [(0, []), (4, ["乙乙乙", "甲"]), (-1, ["乙乙乙", "丙丙", "甲"])])
async def test_feedback_body_budget(tmp_path, budget, expanded):
    prompts = []

    async def facade(items, info):
        prompts.append(info.params["instructions"])
        yield "好"

    async with serving(
        tmp_path, Models(replies={"primary": facade}), Clock(), f"extract=false\nfeedback_max_chars={budget}"
    ) as (s, c):
        for stamp, (name, body) in enumerate((("a", "甲"), ("b", "丙丙"), ("c", "乙乙乙")), start=1):
            (
                await c.put(
                    f"memory/{name}",
                    json={"type": "feedback", "description": "答复格式", "body": body, "expected_revision": None},
                )
            ).raise_for_status()
            os.utime(tmp_path / "memory" / f"{name}.md", (stamp, stamp))
        sid = (await c.post("sessions", json={"title": "测试预算"})).json()["id"]
        await message(c, sid, "回答")
        await done(s, 1)
        [prompt] = prompts
        assert all(f"{name} (feedback): 答复格式" in prompt for name in "abc")
        assert [text for text in ("乙乙乙", "丙丙", "甲") if text in prompt] == expanded
        if len(expanded) < 3:
            assert f"{3 - len(expanded)} more feedback" in prompt and "use memory_read" in prompt
