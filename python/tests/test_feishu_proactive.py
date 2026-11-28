"""从定时运行的工具调用到飞书分片回执、引用和停用积压。"""

import asyncio
import json
from datetime import UTC, datetime, timedelta

import httpx
import pytest

from ello.assembly import Paths, build
from ello.services.shell import Shell
from ello_agent.models import ScriptedCompletion, StaticResolver
from ello_agent.models.scripted import tool_call
from tests.support import db_one, db_query, db_scalar
from tests.test_shell import Clock, settle


@pytest.fixture
def channel(tmp_path, monkeypatch):
    monkeypatch.setenv("ELLO_HOME", str(tmp_path))
    monkeypatch.setenv("TEST_FEISHU_ID", "fixture")
    monkeypatch.setenv("TEST_FEISHU_SECRET", "fixture")
    clock = Clock()
    calls = []
    inputs = []

    def request(req):
        if req.url.path.endswith("/tenant_access_token/internal"):
            return httpx.Response(200, json=dict(code=0, tenant_access_token="fixture", expire=3600))
        if req.url.path.endswith("/reactions"):
            return httpx.Response(200, json=dict(code=0))
        calls.append((req.method, req.url, json.loads(req.content)))
        return httpx.Response(200, json=dict(code=0, data=dict(message_id=f"om_part{len(calls)}")))

    async def script(items, info):
        inputs.append(items)
        if items[-1].get("role") == "user" and "timer.due" in str(items[-1]):
            yield tool_call("send_message", json.dumps({"text": "第一段\n第二段"}), "remind")
        else:
            yield "完成"

    def open_shell(enabled=True):
        config = 'timezone="Asia/Shanghai"\n[models]\nsource="file"\n[worker]\nmerge_window_seconds=0\n'
        if enabled:
            config += (
                '[connectors.feishu]\napp_id_env="TEST_FEISHU_ID"\napp_secret_env="TEST_FEISHU_SECRET"\n'
                'owner_open_ids=["ou_fixture"]\nchunk_chars=4\n'
            )
        (tmp_path / "config.toml").write_text(config)
        s = Shell(build(Paths(tmp_path), resolver=StaticResolver(ScriptedCompletion(script).resolved())), clock)
        if s.feishu:
            s.feishu.api.transport = httpx.MockTransport(request)
        return s

    return open_shell, clock, calls, inputs


async def trigger(s, clock, at):
    sid = await s.inbox.create_session("定时提醒")
    await s.timers.followup(sid, at.isoformat(), "发一条提醒")
    clock.now = at
    await s.timers.tick()
    await s.worker.tick()
    await settle(s)
    row = db_one(s, "SELECT * FROM outbox WHERE session_id=? AND kind='proactive'", (sid,))
    assert row is not None
    return row


@pytest.mark.parametrize("quiet", [False, True])
async def test_send_and_quote_timer_message(channel, quiet):
    open_shell, clock, calls, inputs = channel
    s = open_shell()
    try:
        current = await s.inbox.current("feishu")
        at = datetime(2026, 11, 23, 15 if quiet else 4, 30, tzinfo=UTC)
        row = await trigger(s, clock, at)
        assert row["channel"] == "feishu" and row["session_id"] != current
        if quiet:
            assert row["status"] == "pending" and not calls
            assert row["not_before"] == "2026-11-24T00:00:00.000Z"
            clock.now = datetime.fromisoformat(row["not_before"]) - timedelta(milliseconds=1)
            assert not await s.outbox.tick() and not calls
            clock.now += timedelta(milliseconds=1)
            while await s.outbox.tick():
                pass
        assert len(calls) == 2
        texts = []
        for method, url, body in calls:
            assert (
                method == "POST" and url.path.endswith("/im/v1/messages") and url.params["receive_id_type"] == "open_id"
            )
            assert body["receive_id"] == "ou_fixture" and body["msg_type"] == "post"
            texts.append(json.loads(body["content"])["zh_cn"]["content"][0][0]["text"])
        assert "".join(texts) == row["text"] == "第一段\n第二段"
        parts = db_query(s, "SELECT external_id FROM outbox_parts WHERE outbox_id=? ORDER BY part", (row["id"],))
        assert [p[0] for p in parts] == ["om_part1", "om_part2"]
        # 默认回带只看当前会话上次运行之后的消息；这条更早的消息只能靠引用命中。
        clock.now += timedelta(seconds=1)
        await s.inbox.write("app", "continue", "owner.message", current, dict(text="在这里继续"))
        await s.worker.tick()
        await settle(s)
        await asyncio.gather(*s.worker.titles)
        assert s.feishu
        await s.feishu.receive(
            s.inbox, dict(message_id="om_owner", message_type="text", content='{"text":"收到"}', parent_id="om_part2")
        )
        event = db_one(s, "SELECT * FROM events WHERE external_id='om_owner'")
        assert event is not None and event["session_id"] == current and await s.inbox.current("feishu") == current
        payload = json.loads(event["payload"])
        [carried] = payload["carried"]
        assert payload["quoted"] == "om_part2" and carried["outbox_id"] == row["id"] and carried["text"] == row["text"]
        await s.worker.tick()
        await settle(s)
        assert "[earlier message from you" in str(inputs[-1][-1])
        assert row["text"] in inputs[-1][-1]["content"][0]["text"]
    finally:
        await s.assembly.close()
        await s.db.close()


@pytest.mark.parametrize("missing_credentials", [False, True])
async def test_disabled_backlog_does_not_block_new_timer(channel, monkeypatch, missing_credentials):
    open_shell, clock, calls, _ = channel
    s = open_shell()
    try:
        first = await trigger(s, clock, datetime(2026, 11, 23, 15, 30, tzinfo=UTC))
        assert first["status"] == "pending" and first["channel"] == "feishu" and not calls
    finally:
        await s.assembly.close()
        await s.db.close()
    monkeypatch.delenv("TEST_FEISHU_SECRET")
    s = open_shell(enabled=missing_credentials)
    try:
        clock.now = datetime.fromisoformat(first["not_before"])
        assert not await s.outbox.tick()
        second = await trigger(s, clock, clock.now + timedelta(minutes=2))
        assert second["session_id"] != first["session_id"] and not calls
        assert (second["status"], second["channel"], second["attempts"]) == (
            ("pending", "feishu", 0) if missing_credentials else ("sent", "app", 0)
        )
        first_row = db_one(s, "SELECT status,attempts FROM outbox WHERE id=?", (first["id"],))
        assert first_row is not None and tuple(first_row) == ("pending", 0)
        assert db_scalar(s, "SELECT count(*) FROM events WHERE kind='timer.due' AND status='done'") == 2
    finally:
        await s.assembly.close()
        await s.db.close()
