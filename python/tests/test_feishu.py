"""通过飞书虚拟传输和 Ello 服务接口核对接收、投递与人工确认。"""

import asyncio
import hashlib
import json
from datetime import timedelta
from types import SimpleNamespace
from typing import cast

import httpx
import pytest

from ello.api.schemas import HealthResponse
from ello.assembly import Paths, build
from ello.connectors import Delivery, DeliveryError
from ello.connectors.feishu import FeishuSource
from ello.connectors.feishu_api import Credentials, FeishuAPI, FeishuSender, TooLarge
from ello.connectors.feishu_socket import admitted
from ello.core.connectors import FeishuConfig
from ello.repositories import EventRepository
from ello.services.inbox import render
from ello.services.shell import Shell
from tests.support import db_exec, db_scalar
from tests.test_shell import Clock, client_for, settle, setup


@pytest.fixture
def config(monkeypatch):
    monkeypatch.setenv("B4_ID", "fixture-id")
    monkeypatch.setenv("B4_SECRET", "fixture-secret")
    return FeishuConfig(app_id_env="B4_ID", app_secret_env="B4_SECRET", owner_open_ids=("ou_fixture",), chunk_chars=4)


def transport(config, handle):
    def request(r):
        if r.url.path.endswith("/tenant_access_token/internal"):
            return httpx.Response(200, json=dict(code=0, tenant_access_token="fixture", expire=3600))
        return handle(r)

    return FeishuAPI(Credentials(config), httpx.MockTransport(request), clock=lambda: 0)


@pytest.mark.parametrize(
    "owner,chat,allowed", [("ou_fixture", "p2p", True), ("other", "p2p", False), ("ou_fixture", "group", False)]
)
def test_admission(config, owner, chat, allowed):
    event = SimpleNamespace(
        sender=SimpleNamespace(sender_id=SimpleNamespace(open_id=owner)), message=SimpleNamespace(chat_type=chat)
    )
    assert admitted(event, config.owner_open_ids) is allowed


async def test_receive(config, tmp_path):
    s = setup(tmp_path)
    requests = []

    def handle(r):
        requests.append(r.url.path)
        if r.url.path.endswith("/reactions"):
            assert json.loads(r.content)["reaction_type"] == {"emoji_type": "OK"}
            return httpx.Response(403, json={"code": 230027})
        return httpx.Response(200, content=b"\x89PNG\r\n\x1a\n" if r.url.path.endswith("/img") else b"data")

    api = transport(config, handle)
    src = FeishuSource(config, api, s.outbox, s.zone, s.approvals)
    s.register_connector(FeishuSender(config, api), src)

    events_repo = EventRepository(s.db)

    async def receive(mid, kind, content, parent=None):
        await src.receive(
            s.inbox, dict(message_id=mid, message_type=kind, content=json.dumps(content), parent_id=parent)
        )
        row = await events_repo.get_by_source_external("feishu", mid)
        assert row is not None
        return row

    def payload(row):
        return json.loads(row.payload)

    img = {"image_key": "img"}
    assert payload(await receive("i", "image", img))["images"][0]["media_type"] == "image/png"
    post = payload(
        await receive(
            "p", "post", {"title": "标题", "content": [[{"tag": "text", "text": "段落"}, {"tag": "img", **img}]]}
        )
    )
    assert post["text"] == "标题\n段落" and len(post["images"]) == 1
    url = "https://example.invalid/doc"
    nodes = [
        {"tag": "a", "text": "教程", "href": url},
        {"tag": "a", "text": "", "href": url},
        {"tag": "a", "text": url, "href": url},
        {"tag": "emotion", "emoji_type": "SMILE"},
        {"tag": "at", "user_name": "小白"},
        {"tag": "code_block", "text": "print(1)"},
        {"tag": "hr"},
        {"tag": "future", "text": "以后"},
    ]
    rich = payload(await receive("rich", "post", {"content": [[node] for node in nodes]}))
    assert rich["text"].splitlines() == [f"教程（{url}）", url, url, "[SMILE]", "@小白", "print(1)", "---", "以后"]
    f = await receive("f", "file", {"file_key": "key", "file_name": "/a.pdf"})
    file = payload(f)["files"][0]
    assert file["name"] == "a.pdf" and (tmp_path / file["path"]).read_bytes() == b"data"
    assert str(tmp_path / file["path"]) in render(f, tmp_path, s.db.clock(), s.zone)
    big = await receive("b", "file", {"file_key": "big", "file_size": 32 * 1024**2})
    assert payload(big)["text"] == "文件过大未保存" and not any(p.endswith("/big") for p in requests)
    assert payload(await receive("u", "audio", {}))["text"] == "[不支持的消息类型 audio]"
    sid = f.session_id
    new = await receive("n", "text", {"text": " /new\n"})
    assert new.kind == "owner.command" and new.status == "done" and new.session_id != sid
    await receive("n", "text", {"text": "/new"})
    assert db_scalar(s, "SELECT count(*) FROM sessions") == 2
    assert db_scalar(s, "SELECT count(*) FROM outbox WHERE kind='notice'") == 1
    ids = []
    for i in range(4):
        oid = await s.outbox.put(
            session_id=sid, run_id=None, kind="proactive", channel="feishu", text=str(i), idem_key=str(i)
        )
        db_exec(s, "UPDATE outbox SET status='sent',sent_at=? WHERE id=?", (s.db.now(), oid))
        db_exec(s, "UPDATE outbox_parts SET status='sent',external_id=? WHERE outbox_id=?", (f"part{i}", oid))
        ids.append(oid)
    msg = await receive("t", "text", {"text": "你好"})
    assert msg.session_id == new.session_id
    assert payload(msg)["reply_to"] == "t" and [r["outbox_id"] for r in payload(msg)["carried"]] == ids[1:]
    quoted = payload(await receive("q", "text", {"text": "引用"}, "part3"))
    assert [r["outbox_id"] for r in quoted["carried"]] == ids[-1:]
    await s.db.close()


async def test_sender(config):
    bodies = []

    def handle(r):
        body = json.loads(r.content)
        bodies.append(body)
        if len(bodies) <= 2:
            assert r.url.path.endswith("/origin/reply") and "receive_id" not in body
        else:
            assert r.url.params["receive_id_type"] == "open_id" and body["receive_id"] == "ou_fixture"
        if body["msg_type"] == "post":
            return httpx.Response(400, json={"code": 230001})
        return httpx.Response(200, json={"code": 0, "data": {"message_id": "mid"}})

    sender = FeishuSender(config, transport(config, handle))
    assert sender.split("a\nbb\n123456") == ["a\n", "bb\n", "1234", "56"]
    for kind in ("reply", "notice"):
        assert await sender.send(Delivery(1, 1, "key#1", "sid", kind, "好", "origin")) == "mid"
    assert [b["msg_type"] for b in bodies] == ["post", "text"] * 2
    assert {b["uuid"] for b in bodies} == {hashlib.sha256(b"key#1").hexdigest()[:32]}


@pytest.mark.parametrize(
    "result,outcome,retryable",
    [
        (httpx.ConnectError("dns"), "rejected", True),
        (httpx.ConnectTimeout("tls"), "rejected", True),
        (httpx.ReadError("reset"), "unknown", True),
        (httpx.ReadTimeout("timeout"), "unknown", True),
        ((429, None), "rejected", True),
        ((200, 230020), "rejected", True),
        ((400, 230027), "rejected", False),
        ((200, 230013), "rejected", False),
        ((200, 7777), "unknown", True),
        ((500, 230027), "unknown", True),
        ((200, None), "unknown", True),
        ((200, 0), "unknown", True),
    ],
)
async def test_outcomes(config, result, outcome, retryable):
    calls = []

    def handle(r):
        calls.append(r)
        if isinstance(result, Exception):
            raise result
        status, code = result
        return httpx.Response(status, json={"code": code}) if code is not None else httpx.Response(status, content=b"!")

    sender = FeishuSender(config, transport(config, handle))
    with pytest.raises(DeliveryError) as exc:
        await sender.send(Delivery(1, 0, "k", "s", "message", "text", "mid"))
    assert (exc.value.outcome, exc.value.retryable) == (outcome, retryable) and len(calls) == 1


async def test_resource_limit(config):
    def handle(r):
        return httpx.Response(200, content=b"abcd")

    with pytest.raises(TooLarge):
        await transport(config, handle).resource("m", "k", "file", 3)


@pytest.mark.parametrize("action,parts", [("resend", 2), ("mark_sent", 2), ("mark_sent", 1)])
async def test_resolve(config, tmp_path, action, parts):
    s = setup(tmp_path)
    uuids = []

    def handle(r):
        uuids.append(json.loads(r.content)["uuid"])
        if len(uuids) == 1:
            raise httpx.ReadTimeout("timeout")
        return httpx.Response(200, json={"code": 0, "data": {"message_id": "sent"}})

    s.register_connector(FeishuSender(config, transport(config, handle)))
    oid = await s.outbox.put(
        session_id=await s.inbox.create_session(),
        run_id=None,
        channel="feishu",
        kind="notice",
        text="a" * (parts * 4),
        idem_key="base",
    )
    await s.outbox.tick()
    cast(Clock, s.db.clock).now += timedelta(minutes=31)
    await s.outbox.tick()
    async with client_for(s) as client:
        path = f"outbox/{oid}/resolve"
        assert (await client.post(path, json={"action": "oops"})).status_code == 400
        res = await client.post(path, json={"action": action})
        assert res.status_code == 200 and res.json()["attempts"] == 0
        assert res.json()["status"] == ("sent" if parts == 1 else "pending")
        assert res.json()["parts"][0]["status"] == ("sent" if action == "mark_sent" else "pending")
        assert (await client.post(path, json={"action": action})).status_code == 409
    while await s.outbox.tick():
        pass
    assert len(uuids) == parts + (action == "resend")
    if action == "resend":
        assert uuids[0] == uuids[1]
    if parts > 1:
        assert uuids[-1] != uuids[0]
    await s.db.close()


async def test_health_reconnect(tmp_path, config):
    (tmp_path / "config.toml").write_text(
        '[models.roles]\nprimary="fake"\n[models.profiles.fake]\napi_model="fake"\n'
        'base_url="https://example.invalid/v1"\napi_key="test"\n'
        '[connectors.feishu]\napp_id_env="B4_ID"\napp_secret_env="B4_SECRET"\nowner_open_ids=["ou_fixture"]\n'
    )
    shell = Shell(build(Paths(tmp_path)), Clock())
    source = shell.feishu
    assert source
    up, drop, down, retry = (asyncio.Event() for _ in range(4))

    async def connect(config, ready, receive):
        ready()
        up.set()
        await drop.wait()
        drop.clear()

    async def sleep(seconds):
        down.set()
        await retry.wait()

    source.connect, source.sleep = connect, sleep
    await shell.start()
    try:
        assert "connector:0" in shell.supervisor._tasks
        await asyncio.wait_for(up.wait(), 2)
        assert (await shell.health())["connectors"]["feishu"]["connected"]
        up.clear()
        drop.set()
        await asyncio.wait_for(down.wait(), 2)
        health = await shell.health()
        assert health["connectors"]["feishu"]["error"] == "reconnecting" and health["status"] == "degraded"
        retry.set()
        await asyncio.wait_for(up.wait(), 2)
        assert (await shell.health())["connectors"]["feishu"]["connected"]
    finally:
        await shell.close()
    assert not source.connected


async def test_no_connector(tmp_path, config):
    s = setup(tmp_path)
    await s.start()
    try:
        raw_health = await s.health()
        assert "channels" not in raw_health
        validated = HealthResponse.model_validate(raw_health)
        assert not validated.connectors.feishu.enabled and set(s.outbox.senders) == {"app"}
        with pytest.raises(ValueError, match="连接器须在启动前注册且不能重名"):
            s.register_connector(FeishuSender(config, transport(config, lambda r: httpx.Response(200))))
    finally:
        await s.close()


async def test_register_connector_rejects_duplicate_name(config, tmp_path):
    s = setup(tmp_path)
    try:
        sender = FeishuSender(config, transport(config, lambda r: httpx.Response(200)))
        s.register_connector(sender)
        with pytest.raises(ValueError, match="连接器须在启动前注册且不能重名"):
            s.register_connector(sender)
    finally:
        await s.assembly.close()
        await s.db.close()


async def test_conversation(config, tmp_path):
    shell = setup(tmp_path)
    requests = []

    def handle(request):
        requests.append((request.url.path, json.loads(request.content)))
        return httpx.Response(200, json={"code": 0, "data": {"message_id": "delivered"}})

    api = transport(config, handle)
    source = FeishuSource(config, api, shell.outbox, shell.zone, shell.approvals)
    shell.register_connector(FeishuSender(config, api), source)
    try:
        await source.receive(shell.inbox, dict(message_id="origin", message_type="text", content='{"text":"你好"}'))
        cast(Clock, shell.db.clock).now += timedelta(seconds=3)
        await shell.worker.tick()
        await settle(shell)
        assert [path.rsplit("/", 1)[-1] for path, _ in requests] == ["reactions", "reply"]
        assert requests[-1][0].endswith("/origin/reply")
        post = json.loads(requests[-1][1]["content"])
        assert post["zh_cn"]["content"][0][0]["text"] == "好"
        assert db_scalar(shell, "SELECT status FROM outbox") == "sent"
    finally:
        await asyncio.gather(*shell.worker.titles)
        await shell.assembly.close()
        await shell.db.close()
