"""通过 HTTP、会话记录与分片发送器检查 Ello 服务闭环。"""

import asyncio
import base64
import json
from contextlib import asynccontextmanager
from datetime import UTC, datetime, timedelta
from typing import cast
from uuid import uuid4

import httpx
import pytest

from ello.api import create_app
from ello.assembly import Paths, build
from ello.connectors import DeliveryError
from ello.harness import ModelEvent
from ello.services.shell import Shell
from ello_agent.models import ScriptedCompletion, StaticResolver
from ello_agent.models.scripted import tool_call
from tests.support import db_exec, db_query, db_scalar


async def reply(items, info):
    yield "好"


class Clock:
    def __init__(self):
        self.now = datetime(2026, 11, 23, tzinfo=UTC)

    def __call__(self):
        return self.now


def setup(home, script=reply):
    home.mkdir(exist_ok=True)
    (home / "config.toml").write_text(
        'timezone="Asia/Shanghai"\n[models]\nsource="file"\n[worker]\nmerge_window_seconds=2\n'
    )
    return Shell(build(Paths(home), resolver=StaticResolver(ScriptedCompletion(script).resolved())), Clock())


@asynccontextmanager
async def client_for(shell):
    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=create_app(shell, "test")),
        base_url="http://shell/v1/",
        headers={"Authorization": "Bearer test"},
    ) as client:
        yield client


def _active(shell):
    return next(iter(shell.worker.running.values()), None)


async def settle(shell):
    active = _active(shell)
    assert active
    await asyncio.wait_for(active[3], 4)
    await shell.worker.tick()
    while await shell.outbox.tick():
        pass


async def test_http_merge_attachments_and_delivery(tmp_path):
    shell = setup(tmp_path)
    async with client_for(shell) as c:
        payload = dict(
            client_id=str(uuid4()),
            text="附件",
            images=[dict(media_type="image/png", data=base64.b64encode(b"\x89PNG\r\n\x1a\n").decode())],
            files=[dict(name="../../a", data="YQ==")],
        )
        res = await c.post("sessions/new-message", json=payload)
        assert res.status_code == 202
        sid, eid = res.json()["session"]["id"], res.json()["event_id"]
        assert (await c.post("sessions/new-message", json=payload)).json()["session"]["id"] == sid
        assert len((await c.get("sessions")).json()["items"]) == 1
        await c.patch(f"sessions/{sid}", json={"title": "附件测试"})
        p = f"sessions/{sid}/"
        assert (await c.get(p + "records")).json()["records"] == []
        assert (await c.post(p + "messages", json=payload)).json() == dict(event_id=eid, duplicate=True)
        second = (await c.post(p + "messages", json=dict(client_id=str(uuid4()), text="也看这个"))).json()["event_id"]
        assert await shell.worker.tick() > 0
        cast(Clock, shell.db.clock).now += timedelta(seconds=2)
        await shell.worker.tick()
        await settle(shell)
        rows = (await c.get(p + "records")).json()["records"]
        owners = [r for r in rows if r["kind"] == "item" and r["data"]["item"].get("role") == "user"]
        assert [r["data"]["meta"]["input_id"] for r in owners] == [f"event:{eid}", f"event:{second}"]
        assert owners[0]["data"]["item"]["content"][1]["image_ref"] == f"{owners[0]['seq']}:1"
        assert (await c.get(p + f"images/{owners[0]['seq']}/1")).content == b"\x89PNG\r\n\x1a\n"
        assert rows[-1]["data"]["status"] == "completed"
        assert (await c.get(f"events/{eid}")).json()["status"] == "done"
        [out] = (await c.get(p + "outbox")).json()["items"]
        assert out["status"] == "sent" and out["text"] == "好"
        assert len(list((tmp_path / "workspace/inbox").iterdir())) == 2
    await shell.db.close()


@pytest.mark.parametrize("continue_with_tool", [True, False])
async def test_steered_input_is_accounted_only_if_in_history(tmp_path, continue_with_tool):
    entered, release = asyncio.Event(), asyncio.Event()

    async def script(items, info):
        if not entered.is_set():
            entered.set()
            await release.wait()
            if continue_with_tool:
                yield tool_call("read", json.dumps({"file_path": "/not-in-workspace"}))
                return
        yield "回答"

    s = setup(tmp_path, script)
    sid = await s.inbox.create_session("测试")

    async def put(text):
        return await s.inbox.write("app", str(uuid4()), "owner.message", sid, {"text": text})

    await put("甲")
    cast(Clock, s.db.clock).now += timedelta(seconds=3)
    await s.worker.tick()
    await asyncio.wait_for(entered.wait(), 3)
    second = await put("乙")
    if continue_with_tool:
        await s.worker.tick()
    else:
        # 在最后一轮完成与库收尾之间构造已领取但还没进入记录的切点。
        release.set()
        active = _active(s)
        assert active
        await active[3]
        await s.worker.claim(sid, active[1])
    assert db_scalar(s, "SELECT status FROM events WHERE id=?", (second,)) == "claimed"
    release.set()
    await settle(s)
    status = db_scalar(s, "SELECT status FROM events WHERE id=?", (second,))
    assert status == ("done" if continue_with_tool else "pending")
    assert db_scalar(s, "SELECT count(*) FROM runs") == 1
    await s.db.close()


@pytest.mark.parametrize("cancel", [False, True])
async def test_failure_and_cancel(tmp_path, cancel):
    entered = asyncio.Event()

    async def script(items, info):
        yield "未完成"
        entered.set()
        if cancel:
            await asyncio.Event().wait()
        raise ValueError("不要泄露内部错误")

    s = setup(tmp_path, script)
    sid = await s.inbox.create_session("测试")
    await s.inbox.write("app", "1", "owner.message", sid, {"text": "运行"})
    cast(Clock, s.db.clock).now += timedelta(seconds=3)
    with s.drafts.subscribe(sid) as stream:
        await s.worker.tick()
        await asyncio.wait_for(entered.wait(), 3)
        if cancel:
            active = _active(s)
            assert active
            await active[2].cancel()
        await settle(s)
        assert [stream.get_nowait()["event"] for _ in range(stream.qsize())] == ["delta", "end"]
    assert db_scalar(s, "SELECT status FROM runs") == ("cancelled" if cancel else "failed")
    assert db_scalar(s, "SELECT status FROM events") == ("done" if cancel else "failed")
    out = db_query(s, "SELECT kind,text FROM outbox")
    assert ([] if cancel else ["notice"]) == [r[0] for r in out]
    assert not any("不要泄露" in r[1] for r in out)
    await s.db.close()


async def test_changes_auth_and_shutdown(tmp_path):
    s = setup(tmp_path)
    async with client_for(s) as c:
        denied = await c.get("health", headers={"Authorization": "Bearer wrong"})
        assert denied.json()["error"]["code"] == "A0009"
        assert denied.headers["content-type"] == "application/json; charset=utf-8"
        assert (await c.get("sessions")).headers["content-type"] == "application/json; charset=utf-8"
        assert (await c.get("changes?wait=0")).json() == dict(seq=0, reset=False, changes=[])
        pending = asyncio.create_task(c.get("changes?after=0&wait=25"))
        await asyncio.sleep(0)
        assert not pending.done()
        sid = await s.inbox.create_session("测试")
        initial = (await asyncio.wait_for(pending, 2)).json()["seq"]
        pending = asyncio.create_task(c.get(f"changes?after={initial}&wait=25"))
        await asyncio.sleep(0)
        assert not pending.done()
        await s.sessions.touch(sid)
        assert (await pending).json()["changes"][0]["entity_id"] == sid
        await s.sessions.touch(sid)
        await s.sessions.touch(sid)
        db_exec(s, "DELETE FROM changes WHERE seq<4")
        assert (await c.get(f"changes?after={initial}&wait=0")).json()["reset"]
        s.drain()
        assert (await c.post("sessions", json={})).status_code == 503
    await s.db.close()


async def test_stream_snapshot_slow_reset_and_disconnect(tmp_path):
    s = setup(tmp_path)
    sid = await s.inbox.create_session("草稿")
    app = create_app(s, "test")
    entered = asyncio.Queue()
    disconnect = asyncio.Event()

    async def receive():
        await disconnect.wait()
        return {"type": "http.disconnect"}

    async def send(msg):
        if msg["type"] == "http.response.body":
            await entered.put(msg["body"].decode())

    def delta():
        s.drafts.publish(sid, "r", ModelEvent("text", 1, "字"))

    delta()
    scope = {
        "type": "http",
        "method": "GET",
        "asgi": {"version": "3.0", "spec_version": "2.3"},
        "scheme": "http",
        "http_version": "1.1",
        "path": f"/v1/sessions/{sid}/stream",
        "query_string": b"",
        "headers": [(b"authorization", b"Bearer test")],
        "server": ("shell", 80),
        "client": ("test", 1),
    }
    task = asyncio.create_task(app(scope, receive, send))
    try:
        assert "event: full" in await asyncio.wait_for(entered.get(), 2)
        delta()
        assert "event: delta" in await entered.get()
        s.drafts.publish(sid, "r", ModelEvent("retry"))
        assert "event: discard" in await entered.get()
        for _ in range(257):
            delta()
        reset = await entered.get()
        assert "event: full" in reset and "字" * 257 in reset
        s.drafts.publish(sid, "r", ModelEvent("end"))
        assert "event: end" in await entered.get()
    finally:
        disconnect.set()
        await asyncio.wait_for(task, 2)
    assert not s.drafts.listeners and not s.drafts.drafts
    await s.db.close()


@pytest.mark.parametrize("expired", [False, True])
async def test_outbox_restart_after_ambiguous_send(tmp_path, expired):
    s = setup(tmp_path)
    sent = []

    class Sender:
        name = "feishu"
        dedupe_window: timedelta | None = timedelta(minutes=30)

        def split(self, text):
            return list(text)

        async def send(self, delivery):
            sent.append(delivery.idem_key)
            if len(sent) == 1:
                raise DeliveryError("unknown")
            return "receipt"

    s.outbox.senders["feishu"] = Sender()
    sid = await s.inbox.create_session()
    await s.outbox.put(session_id=sid, run_id=None, channel="feishu", kind="notice", text="甲乙", idem_key="key")
    await s.outbox.tick()
    cast(Clock, s.db.clock).now += timedelta(minutes=35 if expired else 1)
    while await s.outbox.tick():
        pass
    assert sent == (["key"] if expired else ["key", "key", "key#1"])
    assert db_scalar(s, "SELECT status FROM outbox") == ("uncertain" if expired else "sent")
    await s.db.close()


async def test_retry_discards_only_draft_and_end_follows_record(tmp_path):
    attempts = 0

    async def script(items, info):
        nonlocal attempts
        attempts += 1
        if attempts == 1:
            yield "未定稿"
            raise TimeoutError()
        yield "定稿"

    shell = setup(tmp_path, script)
    sid = await shell.inbox.create_session("重试")
    await shell.inbox.write("app", "1", "owner.message", sid, {"text": "开始"})
    cast(Clock, shell.db.clock).now += timedelta(seconds=3)
    with shell.drafts.subscribe(sid) as q:
        await shell.worker.tick()
        events = []
        async with asyncio.timeout(6):
            while True:
                msg = await q.get()
                events.append(msg["event"])
                if msg["event"] == "end":
                    break
        assert events == ["delta", "discard", "delta", "end"]
        records = await shell.worker.records(sid)
        assert [r.data.text for r in records if r.kind == "item" and r.data.role == "assistant"] == ["定稿"]
    await settle(shell)
    await shell.db.close()


async def test_model_health_never_returns_credentials(tmp_path):
    shell = setup(tmp_path)
    path = tmp_path / "models.json"
    shell.refresh_models()
    assert (await shell.health())["status"] == "degraded"
    path.write_text(
        json.dumps(
            {
                "default": "m",
                "base_url": "http://127.0.0.1:1/v1",
                "api_key": uuid4().hex,
                "models": [dict(id="m", name="模型", context=0, output=0, images=False, efforts=[])],
            }
        )
    )
    shell.refresh_models()
    async with client_for(shell) as c:
        for route in ("health", "models"):
            response = await c.get(route)
            assert response.status_code == 200 and "api_key" not in response.text
        assert (await c.get("models")).json()["primary"] == "m"
        assert (await c.get("health")).json()["status"] == "ok"
        path.unlink()
        shell.refresh_models()
        assert (await c.get("models")).json()["error"] == "model_source_error"
    await shell.db.close()


async def test_models_change_writes_changes_and_wakes_long_poll(tmp_path):
    import os

    path = tmp_path / "models.json"
    good = json.dumps(
        {
            "default": "m",
            "base_url": "http://127.0.0.1:1/v1",
            "api_key": uuid4().hex,
            "models": [dict(id="m", name="模型", context=0, output=0, images=False, efforts=[])],
        }
    )
    path.write_text(good)
    shell = setup(tmp_path)
    await shell.start()
    try:
        # 首次启动不写入 models 变更通知。
        assert not db_scalar(shell, "SELECT 1 FROM changes WHERE entity='models'")

        async with client_for(shell) as c:
            seq = (await c.get("changes?wait=0")).json()["seq"]

            # 时间戳变更但内容不变时，不重复写 changes。
            st = path.stat()
            os.utime(path, ns=(st.st_atime_ns, st.st_mtime_ns + 1_000_000_000))
            stamp, view = await asyncio.to_thread(shell._probe_models, shell._stamp)
            assert not shell._apply_models(stamp, view)
            assert not db_scalar(shell, "SELECT 1 FROM changes WHERE entity='models'")

            # 改坏 models.json 后通过长轮询收到 models 通知。
            waiting = asyncio.create_task(c.get(f"changes?after={seq}&wait=25"))
            await asyncio.sleep(0)
            assert not waiting.done()
            path.write_text("{bad json")
            stamp, view = await asyncio.to_thread(shell._probe_models, shell._stamp)
            assert shell._apply_models(stamp, view)
            payload = (await asyncio.wait_for(waiting, 2)).json()
            assert any(item["entity"] == "models" and item["entity_id"] == "file" for item in payload["changes"])
            assert (await c.get("models")).json()["ok"] is False

            # 恢复 models.json 后再次唤醒长轮询。
            seq = payload["seq"]
            waiting = asyncio.create_task(c.get(f"changes?after={seq}&wait=25"))
            await asyncio.sleep(0)
            assert not waiting.done()
            path.write_text(good)
            stamp, view = await asyncio.to_thread(shell._probe_models, shell._stamp)
            assert shell._apply_models(stamp, view)
            recovered = (await asyncio.wait_for(waiting, 2)).json()
            assert any(item["entity"] == "models" and item["entity_id"] == "file" for item in recovered["changes"])
            assert (await c.get("models")).json()["ok"] is True
    finally:
        await shell.close()


@pytest.mark.parametrize("tool_only", [False, True])
async def test_end_marks_each_recorded_response(tmp_path, tool_only):
    first, release = asyncio.Event(), asyncio.Event()

    async def script(items, info):
        if not first.is_set():
            first.set()
            await release.wait()
            if tool_only:
                yield tool_call("read", json.dumps({"file_path": "note.txt"}))
            else:
                yield "甲"
        else:
            yield "乙"

    shell = setup(tmp_path, script)
    (tmp_path / "workspace/note.txt").write_text("笔记")
    sid = await shell.inbox.create_session("两轮")
    async with client_for(shell) as c, asyncio.timeout(5):

        async def send(text):
            response = await c.post(f"sessions/{sid}/messages", json=dict(text=text, client_id=str(uuid4())))
            assert response.status_code == 202

        with shell.drafts.subscribe(sid) as stream:
            await send("开始")
            cast(Clock, shell.db.clock).now += timedelta(seconds=3)
            await shell.worker.tick()
            try:
                await first.wait()
                if not tool_only:
                    await send("再说一句")
                    await shell.worker.tick()
                release.set()
                for turn in ("甲", "乙"):
                    if not tool_only or turn == "乙":
                        delta = await stream.get()
                        assert (delta["event"], delta["text"]) == ("delta", turn)
                    assert (await stream.get())["event"] == "end"
                    rows = (await c.get(f"sessions/{sid}/records")).json()["records"]
                    items = [r["data"]["item"] for r in rows if r["kind"] == "item"]
                    if tool_only and turn == "甲":
                        assert any(i["type"] == "function_call" and i["name"] == "read" for i in items)
                    else:
                        assert any(i.get("role") == "assistant" and i["content"][0]["text"] == turn for i in items)
            finally:
                release.set()
                await settle(shell)
                await shell.db.close()
            assert stream.empty()


async def test_uploaded_file_path_can_be_read_verbatim(tmp_path):
    content = "文件收据：甲乙丙"

    async def script(items, info):
        if items[-1]["type"] == "function_call_output":
            yield "已读取"
            return
        text = items[-1]["content"][0]["text"]
        line = next(line for line in text.splitlines() if line.startswith("[file] "))
        path = line.removeprefix("[file] ").rsplit(" (", 1)[0]
        yield tool_call("read", json.dumps({"file_path": path}))

    shell = setup(tmp_path, script)
    async with client_for(shell) as c:
        sid = await shell.inbox.create_session("附件阅读")
        response = await c.post(
            f"sessions/{sid}/messages",
            json=dict(
                client_id=str(uuid4()),
                text="读附件",
                files=[dict(name="我的 收据.txt", data=base64.b64encode(content.encode()).decode())],
            ),
        )
        assert response.status_code == 202
        cast(Clock, shell.db.clock).now += timedelta(seconds=3)
        await shell.worker.tick()
        await settle(shell)
        rows = (await c.get(f"sessions/{sid}/records")).json()["records"]
        [result] = [
            r["data"] for r in rows if r["kind"] == "item" and r["data"]["item"]["type"] == "function_call_output"
        ]
        assert result["meta"]["outcome"] == "success" and content in result["item"]["output"]
    await shell.db.close()


async def test_records_limit_bounds(tmp_path):
    shell = setup(tmp_path)
    try:
        sid = await shell.inbox.create_session("分页上限")
        async with client_for(shell) as c:
            assert (await c.get(f"sessions/{sid}/records?limit=0")).status_code == 400
            assert (await c.get(f"sessions/{sid}/records?limit=1000")).status_code == 200
            assert (await c.get(f"sessions/{sid}/records?limit=1001")).status_code == 400
    finally:
        await shell.db.close()
