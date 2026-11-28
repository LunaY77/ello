"""用隔离 Ello 服务、可推进的时钟和真实工具调度验证主动性。"""

import asyncio
import json
from datetime import UTC, datetime, timedelta
from zoneinfo import ZoneInfo

import pytest
from pydantic import ValidationError

from ello.assembly import Paths, build
from ello.connectors import AppSender
from ello.services.facade_tools import Timer, TimerArgs
from ello.services.shell import Shell
from ello.services.timers import next_fire
from ello_agent.errors import ToolError
from ello_agent.models import ScriptedCompletion, StaticResolver
from ello_agent.models.scripted import tool_call
from ello_agent.tasks import TaskRegistry
from ello_agent.tools import FileReadState, ToolContext
from tests.support import invoke_output
from tests.test_shell import Clock, client_for, reply, settle


@pytest.fixture
async def setup(tmp_path, monkeypatch):
    monkeypatch.setenv("ELLO_HOME", str(tmp_path))
    clock = Clock()
    shells = []

    def create(script=reply, extra=""):
        (tmp_path / "config.toml").write_text(
            'timezone="Asia/Shanghai"\n[models]\nsource="file"\n[worker]\nmerge_window_seconds=0\n' + extra
        )
        s = Shell(build(Paths(tmp_path), resolver=StaticResolver(ScriptedCompletion(script).resolved())), clock)
        shells.append(s)
        return s, clock

    yield create
    for shell in shells:
        await shell.db.close()


class Sender(AppSender):
    name = "feishu"

    def __init__(self):
        self.deliveries = []

    async def send(self, delivery):
        self.deliveries.append(delivery)
        return "sent"


@pytest.mark.parametrize("speak", [True, False])
async def test_followup_through_model_and_channel(setup, speak):
    inputs = []

    async def script(items, info):
        inputs.append(items)
        match len(inputs):
            case 1:
                yield tool_call(
                    "timer", json.dumps(dict(action="once", at="2026-11-23T23:00", prompt="提醒喝水")), "new"
                )
            case 2:
                yield tool_call("send_message", '{"text":"中途进展"}', "progress")
            case 3:
                yield "已安排"
            case 4 if speak:
                yield tool_call("send_message", '{"text":"喝水时间到了"}', "water")
            case _:
                yield "仅记录"

    s, clock = setup(script)
    clock.now = datetime(2026, 11, 22, 17, tzinfo=UTC)  # 上海凌晨一点：有人在等，进展和回复都立即投递。
    sender = Sender()
    s.register_connector(sender)
    sid = await s.inbox.create_session("单次提醒")
    current = await s.inbox.current("feishu")
    await s.inbox.write("app", "a", "owner.message", sid, {"text": "请安排"})
    await s.inbox.write("feishu", "b", "owner.message", sid, {"text": "设好提醒", "reply_to": "b"})
    await s.worker.tick()
    await settle(s)
    assert [(d.kind, d.reply_to) for d in sender.deliveries] == [("message", "b"), ("reply", "b")]
    async with client_for(s) as c:
        [timer] = (await c.get("timers?kind=followup")).json()["items"]
        assert timer["next_fire_at"] == "2026-11-23T15:00:00.000Z"
        clock.now = datetime.fromisoformat(timer["next_fire_at"])
        await s.timers.tick()
        await s.worker.tick()
        await settle(s)
        assert 'reply="not_expected"' in str(inputs[3]) and "提醒喝水" in str(inputs[3])
        [run] = [r for r in (await c.get(f"runs?session={sid}")).json()["items"] if not r["attended"]]
        assert run["trigger_kinds"] == ["timer.due"] and run["status"] == "completed"
        rows = (await c.get("outbox?kind=proactive")).json()["items"]
        assert len(rows) == int(speak)
        assert not any(r["text"] == "仅记录" for r in (await c.get("outbox")).json()["items"])
        if speak:
            [row] = rows
            assert row["status"] == "pending" and row["not_before"] == "2026-11-24T00:00:00.000Z"
            assert row["run_id"] == run["id"] and row["session_id"] == sid
            clock.now = datetime.fromisoformat(row["not_before"])
            assert await s.outbox.tick()
            assert sender.deliveries[-1].text == "喝水时间到了" and sender.deliveries[-1].session_id == sid
        assert current == await s.inbox.current("feishu")


async def test_schedule_catchup_previous_and_grouping(setup):
    s, clock = setup()
    schedule = await s.timers.schedule(None, "日报", "回顾", "30 0 * * *", "Asia/Tokyo", created_by="system")
    tid = schedule["timer_id"]
    assert schedule["next_fire_at"] == "2026-11-23T15:30:00.000Z"
    # 跨多日重新打开同一控制库；只领取最近一天。
    await s.db.close()
    s, _ = setup()
    clock.now = datetime(2026, 11, 28, 16, tzinfo=UTC)
    async with client_for(s) as c:
        seq = (await c.get("changes?wait=0")).json()["seq"]
        await s.timers.tick()
        [group] = (await c.get(f"sessions?timer={tid}")).json()["items"]
        assert (group["timer_id"], group["timer_name"], group["title"]) == (tid, "日报", "日报 · 2026-11-29")
        [timer] = (await c.get("timers")).json()["items"]
        assert (
            timer["last_fired_at"] == "2026-11-28T15:30:00.000Z" and timer["next_fire_at"] == "2026-11-29T15:30:00.000Z"
        )
        assert timer["skipped"] == 0
        clock.now += timedelta(days=1)
        await s.timers.tick()  # pending
        await s.worker.tick()
        clock.now += timedelta(days=1)
        await s.timers.tick()  # claimed
        await settle(s)
        clock.now += timedelta(hours=8)  # 免打扰时段已结束。
        sid = group["id"]
        for i in range(4):
            await s.outbox.put(
                session_id=sid, run_id=None, channel="app", kind="proactive", text=str(i) * 2010, idem_key=str(i)
            )
            assert await s.outbox.tick()
        clock.now += timedelta(days=1, hours=5)
        await s.timers.tick()  # 超过 12 小时。
        [timer] = (await c.get("timers")).json()["items"]
        assert timer["skipped"] == 3
        clock.now = datetime.fromisoformat(timer["next_fire_at"])
        await s.timers.tick()
        await s.worker.tick()
        await settle(s)
        sessions = (await c.get(f"sessions?timer={tid}")).json()["items"]
        assert len(sessions) == 2
        new = next(r for r in sessions if r["id"] != sid)
        records = (await c.get(f"sessions/{new['id']}/records")).json()["records"]
        data = next(r["data"] for r in records if r["data"].get("meta", {}).get("event"))
        previous = data["meta"]["event"]["payload"]["previous"]
        assert [m["text"] for m in previous] == [str(i) * 2000 for i in (1, 2, 3)]
        assert "[schedule] 日报" in str(data["item"]) and "[sent before," in str(data["item"])
        changes = (await c.get(f"changes?after={seq}&wait=0")).json()["changes"]
        assert {"run", "outbox", "session", "timer"} <= {r["entity"] for r in changes}


async def test_pause_resume_cancel_and_pagination(setup):
    s, clock = setup()
    sid = await s.inbox.create_session("来源")
    f = (await s.timers.followup(sid, "2026-11-23T00:10Z", "提醒"))["timer_id"]
    d = (await s.timers.schedule(None, "dream", "系统", "0 4 * * *", created_by="system"))["timer_id"]
    x = (await s.timers.followup(sid, "2026-11-23T00:20Z", "取消我"))["timer_id"]
    async with client_for(s) as c:
        for tid in (f, d):
            assert (await c.patch(f"timers/{tid}", json={"status": "paused"})).json()["status"] == "paused"
        first = (await c.get("timers?status=paused&limit=1")).json()
        second = (await c.get("timers", params=dict(status="paused", cursor=first["next_cursor"], limit=1))).json()
        assert [first["items"][0]["id"], second["items"][0]["id"]] == [d, f] and second["next_cursor"] is None
        assert (await c.delete(f"timers/{x}")).json() == dict(id=x, status="cancelled")
        assert (await c.delete(f"timers/{d}")).json()["error"]["code"] == "A0006"
        clock.now += timedelta(days=30)
        await s.timers.tick()
        assert not (await c.get("runs")).json()["items"]
        for tid in (f, d):
            resumed = (await c.patch(f"timers/{tid}", json={"status": "active"})).json()
            assert (datetime.fromisoformat(resumed["next_fire_at"]) > clock.now) == (tid == d)
        await s.timers.tick()
        await s.worker.tick()
        await settle(s)
        [done] = (await c.get("timers?status=done")).json()["items"]
        assert done["id"] == f and done["next_fire_at"] is None
        assert (await c.patch(f"timers/{f}", json={"status": "active"})).status_code == 409
        assert (await c.delete("timers/100")).status_code == 404
        assert (await c.get("timers?limit=201")).status_code == 400
        assert (await c.get("runs?cursor=malformed")).status_code == 400


async def test_due_steered_into_active_run_and_cancel(setup):
    entered, release, steered = asyncio.Event(), asyncio.Event(), asyncio.Event()

    async def script(items, info):
        if not entered.is_set():
            entered.set()
            await release.wait()
            yield tool_call("timer", '{"action":"list"}')
        else:
            assert 'reply="not_expected"' in str(items) and "忙时触发" in str(items)
            steered.set()
            await asyncio.Event().wait()

    s, clock = setup(script)
    sid = await s.inbox.create_session("忙碌")
    await s.timers.followup(sid, (clock.now + timedelta(minutes=2)).isoformat(), "忙时触发")
    await s.inbox.write("app", "1", "owner.message", sid, {"text": "先做别的"})
    await s.worker.tick()
    await asyncio.wait_for(entered.wait(), 3)
    clock.now += timedelta(minutes=3)
    await s.timers.tick()
    await s.worker.tick()
    release.set()
    await asyncio.wait_for(steered.wait(), 3)
    async with client_for(s) as c:
        [run] = (await c.get("runs?status=running")).json()["items"]
        assert run["trigger_kinds"] == ["owner.message", "timer.due"] and run["attended"]
        path = f"runs/{run['id']}/cancel"
        assert (await c.post(path)).json()["cancelled"]
        await settle(s)
        assert (await c.post(path)).status_code == 409
        assert (await c.post("runs/missing/cancel")).status_code == 404
        assert (await c.get("runs?status=cancelled")).json()["items"][0]["id"] == run["id"]
        assert not (await c.get("outbox")).json()["items"]


@pytest.mark.parametrize(
    ("after", "cron", "due"),
    [
        ("2026-03-07T07:30:00Z", "30 2 * * *", "2026-03-09T06:30:00Z"),
        ("2026-11-01T04:00:00Z", "30 1 * * *", "2026-11-01T05:30:00Z"),
        ("2026-11-01T05:30:00Z", "30 1 * * *", "2026-11-02T06:30:00Z"),
    ],
)
def test_cron_dst(after, cron, due):
    assert next_fire(cron, ZoneInfo("America/New_York"), datetime.fromisoformat(after)) == datetime.fromisoformat(due)


async def test_timer_arguments_and_limits(setup):
    s, clock = setup(extra="[timers]\nmax_active=1")
    sid = await s.inbox.create_session("来源")
    tool = Timer(s.timers, sid)
    schema = tool.definition()["parameters"]
    assert schema["type"] == "object"
    assert all(
        "description" in schema["properties"][field]
        for field in ("action", "at", "cron", "name", "timezone", "prompt", "timer_id")
    )
    ctx = ToolContext("ello", TaskRegistry(), FileReadState())
    recurring = dict(action="recurring", name="例行", prompt="检查", cron="30 9 * * *")
    once = dict(action="once", prompt="稍后检查")
    # 跨字段组合与必填空白在 Pydantic 层直接拦截。
    for invalid in [
        once,
        once | dict(at="   "),
        once | dict(at="2026-11-23T23:00", cron="0 9 * * *"),
        once | dict(at="2026-11-23T23:00", timer_id=1),
        recurring | dict(prompt=" " * 10),
        recurring | dict(at="2026-11-23T23:00"),
        recurring | dict(timer_id=1),
        recurring | dict(timezone="   "),
        dict(action="list", at="now"),
        dict(action="list", timer_id=1),
        dict(action="cancel"),
        dict(action="cancel", timer_id=1, prompt="多余"),
        dict(action="followup", at="2026-11-23T23:00", prompt="旧动作"),
        dict(action="schedule", name="旧", cron="0 9 * * *", prompt="旧动作"),
    ]:
        with pytest.raises(ValidationError):
            TimerArgs.model_validate(invalid)
    # 业务规则校验在 call 中抛 ToolError。
    for args in [
        once | dict(at="not-time"),
        once | dict(at=(clock.now + timedelta(seconds=60)).isoformat()),
        once | dict(at=(clock.now + timedelta(days=366)).isoformat()),
        recurring | dict(cron="bad"),
        recurring | dict(cron="0/5 * * * *"),
        recurring | dict(cron="* * * * * *"),
        recurring | dict(timezone="unknown/zone"),
        recurring | dict(name="a" * 41),
        recurring | dict(prompt="a" * 4001),
        dict(action="cancel", timer_id=17),
    ]:
        with pytest.raises(ToolError):
            await invoke_output(tool, ctx, **args)
    result = await invoke_output(tool, ctx, **(recurring | dict(prompt="长" * 201)))
    tid = result["timer_id"]
    await s.timers.change(tid, "paused")
    with pytest.raises(ToolError):
        await invoke_output(tool, ctx, **recurring)
    [r] = await invoke_output(tool, ctx, action="list")
    assert r["prompt"] == "长" * 200 and r["status"] == "paused"
    assert await invoke_output(tool, ctx, action="cancel", timer_id=tid) == dict(timer_id=tid, status="cancelled")
    assert await invoke_output(tool, ctx, action="list") == []
    with pytest.raises(ToolError):
        await invoke_output(tool, ctx, action="cancel", timer_id=tid)


async def test_send_limit_retry_quiet_and_attendance_after_steer(setup):
    s, clock = setup(extra='[outbox]\nmax_sends_per_run=2\n[quiet_hours]\nstart="08:00"\nend="09:00"')
    sid = await s.inbox.create_session("进展")
    sender = Sender()
    s.register_connector(sender)
    rid = await s.worker.create_run(sid)
    first = await s.outbox.send_message(rid, "1", "第一条")
    assert first["channel"] == "feishu" and first["deferred_until"] == "2026-11-23T09:00:00+08:00"
    await s.inbox.write("app", "owner", "owner.message", sid, {"text": "现在有人在等"})
    await s.worker.claim(sid, rid)
    second = await s.outbox.send_message(rid, "2", "第二条")
    assert second["channel"] == "app" and second["deferred_until"] is None
    assert await s.outbox.tick() and not await s.outbox.tick()
    assert await s.outbox.send_message(rid, "1", "第一条") == first
    with pytest.raises(ValueError, match="上限"):
        await s.outbox.send_message(rid, "3", "超出")
    for text in ("  ", "a" * 8001):
        with pytest.raises(ValueError, match="字符"):
            await s.outbox.send_message(rid, "4", text)
    s.refresh_models()
    async with client_for(s) as c:
        assert (await c.get("health")).json()["quiet_hours"] == dict(active=True, until="2026-11-23T01:00:00.000Z")
        clock.now += timedelta(hours=1)
        assert (await c.get("health")).json()["quiet_hours"] == dict(active=False, until=None)
        assert await s.outbox.tick() and len(sender.deliveries) == 1
        first_page = (await c.get("outbox?status=sent&limit=1")).json()
        second_page = (
            await c.get("outbox", params=dict(status="sent", limit=1, cursor=first_page["next_cursor"]))
        ).json()
        assert [first_page["items"][0]["id"], second_page["items"][0]["id"]] == [
            second["outbox_id"],
            first["outbox_id"],
        ]


async def test_quiet_notices_distinguish_owner_command(setup):
    s, clock = setup()
    clock.now = datetime(2026, 11, 23, 18, tzinfo=UTC)
    sid = await s.inbox.create_session("通知")
    eid = await s.inbox.write("feishu", "cmd", "owner.command", sid, {"command": "new"})
    for key in (f"notice:event:{eid}", "notice:maintenance"):
        await s.outbox.put(session_id=sid, run_id=None, channel="app", kind="notice", text="通知", idem_key=key)
    assert await s.outbox.tick() and not await s.outbox.tick()
    async with client_for(s) as c:
        rows = (await c.get("outbox?kind=notice")).json()["items"]
        assert [(r["status"], r["not_before"]) for r in rows] == [
            ("pending", "2026-11-24T00:00:00.000Z"),
            ("sent", "2026-11-23T18:00:00.000Z"),
        ]
