"""QQ OneBot v11 连接器离线单测与集成测试：覆盖正向/反向 WS、白名单、媒体/合并转发、出站重试与脱敏。"""

from __future__ import annotations

import asyncio
import base64
import hashlib
import json
import socket
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import Any
from uuid import uuid4

import httpx
import pytest
import uvicorn
from loguru import logger
from pydantic import ValidationError
from websockets.asyncio.client import connect as ws_connect
from websockets.asyncio.server import serve as ws_serve
from websockets.exceptions import InvalidStatus

from ello.api import create_app
from ello.assembly import Paths, build
from ello.connectors import Delivery, DeliveryError
from ello.connectors.qq import OneBotClient, QQCredentials, QQSender, QQSource
from ello.connectors.qq.client import sanitize_qq_text
from ello.connectors.qq.parser import admitted, extract_message, hashed_ignore_log, parse_segments
from ello.core.connectors import ConnectorsConfig, QQConfig
from ello.core.settings import ElloConfig
from ello.repositories import ApprovalRepository, EventRepository
from ello.services.boundary import process_env
from ello.services.inbox import render
from ello.services.shell import Shell
from ello_agent.models import ScriptedCompletion, StaticResolver
from ello_agent.models.scripted import tool_call
from tests.support import db_exec, db_one, db_query, db_scalar
from tests.test_shell import Clock, client_for, settle, setup

PNG_BYTES = b"\x89PNG\r\n\x1a\n" + b"\x00" * 16
DEFAULT_ENV_VAR = "TEST_QQ_CRED"
CUSTOM_ENV_VAR = "CUSTOM_QQ_CRED"


def _free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def _qq_config(
    monkeypatch: pytest.MonkeyPatch,
    *,
    mode: str = "forward",
    ws_url: str = "ws://127.0.0.1:3001",
    reverse_path: str = "/onebot/v11/ws",
    owners: tuple[str, ...] = ("100001",),
    max_message_chars: int = 8,
    max_forward_depth: int = 3,
    min_send_interval_ms: int = 0,
    auth_value: str | None = None,
) -> QQConfig:
    resolved = uuid4().hex if auth_value is None else auth_value
    if not resolved:
        monkeypatch.delenv(DEFAULT_ENV_VAR, raising=False)
    else:
        monkeypatch.setenv(DEFAULT_ENV_VAR, resolved)
    return QQConfig(
        enabled=True,
        mode=mode,  # type: ignore[arg-type]
        ws_url=ws_url,
        reverse_path=reverse_path,
        access_token_env=DEFAULT_ENV_VAR,
        owner_qq_ids=owners,
        max_message_chars=max_message_chars,
        max_forward_depth=max_forward_depth,
        min_send_interval_ms=min_send_interval_ms,
    )


class _FakeWs:
    """内存模拟 WebSocket，用于无需端口的快速单测。"""

    def __init__(self, responder: Any = None) -> None:
        self.sent: list[dict[str, Any]] = []
        self.closed = False
        self.responder = responder

    async def send(self, text: str) -> None:
        payload = json.loads(text)
        self.sent.append(payload)
        if self.responder is not None:
            await self.responder(payload)

    async def close(self, code: int = 1000) -> None:
        self.closed = True


def _write_shell_config(
    home: Path,
    *,
    qq_toml: str,
    proactive_targets: str = "",
) -> None:
    targets_line = f"proactive_targets = {proactive_targets}\n" if proactive_targets else ""
    (home / "config.toml").write_text(
        'timezone = "Asia/Shanghai"\n'
        "[models.roles]\n"
        'primary = "fake"\n'
        "[models.profiles.fake]\n"
        'api_model = "fake"\n'
        'base_url = "https://example.invalid/v1"\n'
        'api_key = "test"\n'
        "[worker]\n"
        "merge_window_seconds = 0\n"
        f"[connectors]\n{targets_line}"
        f"[connectors.qq]\n{qq_toml}\n",
        encoding="utf-8",
    )


async def _wait_until(predicate: Any, timeout: float = 5.0) -> None:
    deadline = asyncio.get_running_loop().time() + timeout
    while not predicate():
        if asyncio.get_running_loop().time() >= deadline:
            raise AssertionError("等待条件超时")
        await asyncio.sleep(0.01)


def _media_http_handler(req: httpx.Request) -> httpx.Response:
    if req.url.path == "/img.png":
        return httpx.Response(200, content=PNG_BYTES)
    if req.url.path == "/bad.png":
        return httpx.Response(200, content=b"not-an-image")
    if req.url.path == "/big.bin":
        return httpx.Response(200, headers={"content-length": str(31 * 1024 * 1024)}, content=b"x")
    if req.url.path == "/report.pdf":
        return httpx.Response(200, content=b"%PDF-1.4\nhello")
    return httpx.Response(404)


def _forward_fixture_data(fid: str) -> dict[str, Any]:
    if fid == "fwd-root":
        card_json = json.dumps({"meta": {"news": {"title": "Ello 架构", "jumpUrl": "https://example.invalid/doc"}}})
        return {
            "messages": [
                {
                    "type": "node",
                    "data": {
                        "nickname": "小明",
                        "time": 1763884800,
                        "content": [
                            {"type": "text", "data": {"text": "看这个"}},
                            {"type": "image", "data": {"url": "https://cdn.example/img.png"}},
                            {"type": "json", "data": {"data": card_json}},
                        ],
                    },
                },
                {
                    "type": "node",
                    "data": {"user_id": 223344, "content": [{"type": "forward", "data": {"id": "fwd-child"}}]},
                },
            ]
        }
    if fid == "fwd-child":
        return {
            "messages": [
                {
                    "sender": {"nickname": "小红"},
                    "message": [
                        {"type": "text", "data": {"text": "二级内容"}},
                        {"type": "forward", "data": {"id": "fwd-too-deep"}},
                    ],
                }
            ]
        }
    if fid == "fwd-loop":
        return {
            "messages": [
                {"sender": {"nickname": "循环者"}, "message": [{"type": "forward", "data": {"id": "fwd-loop"}}]}
            ]
        }
    return {"messages": []}


def test_qq_config_validation():
    cfg = QQConfig(owner_qq_ids=(123456789, "${ELLO_QQ_OWNER_ID}"))  # type: ignore[arg-type]
    assert cfg.enabled is True
    assert cfg.mode == "forward"
    assert cfg.ws_url == "ws://127.0.0.1:3001"
    assert cfg.reverse_path == "/onebot/v11/ws"
    assert cfg.access_token_env.startswith("ELLO_QQ_")
    assert cfg.owner_qq_ids == ("123456789", "${ELLO_QQ_OWNER_ID}")
    assert cfg.max_message_chars == 1500

    disabled = QQConfig(enabled=False)
    assert disabled.owner_qq_ids == ()

    with pytest.raises(ValidationError):
        QQConfig(enabled=True, owner_qq_ids=())
    with pytest.raises(ValidationError):
        QQConfig(owner_qq_ids=("100001",), ws_url="http://127.0.0.1:3001")
    for bad_path in ("onebot/ws", "/v1", "/v1/ws", "/ws?token=1", "/ws#frag", "/ws path"):
        with pytest.raises(ValidationError):
            QQConfig(owner_qq_ids=("100001",), reverse_path=bad_path)
    for bad_env in ("", "bad-name", "123BAD", "has space", "${FOO}"):
        with pytest.raises(ValidationError):
            QQConfig(owner_qq_ids=("100001",), access_token_env=bad_env)
    with pytest.raises(ValidationError):
        QQConfig(owner_qq_ids=("100001",), unknown_key=1)  # type: ignore[call-arg]
    with pytest.raises(ValidationError):
        cfg.enabled = False  # type: ignore[misc]


async def test_missing_credentials_and_token_redaction(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    monkeypatch.delenv("MISSING_QQ_CRED", raising=False)
    monkeypatch.delenv("MISSING_QQ_OWNER", raising=False)
    _write_shell_config(
        tmp_path,
        qq_toml='access_token_env = "MISSING_QQ_CRED"\nowner_qq_ids = ["${MISSING_QQ_OWNER}"]\n',
    )
    shell = Shell(build(Paths(tmp_path)), Clock())
    shell.refresh_models(notify=False)
    assert shell.qq is not None
    assert "qq" in shell.outbox.paused
    assert "MISSING_QQ_CRED" in repr(shell.qq.client.credentials)
    async with client_for(shell) as client:
        res = await client.get("health")
        assert res.status_code == 200
        body = res.json()
        assert body["status"] == "degraded"
        assert body["connectors"]["qq"]["enabled"] is True
        assert body["connectors"]["qq"]["connected"] is False
        assert "MISSING_QQ_CRED" in body["connectors"]["qq"]["error"]
        assert "MISSING_QQ_OWNER" in body["connectors"]["qq"]["error"]
    await shell.close()

    cred_val = uuid4().hex
    monkeypatch.setenv(CUSTOM_ENV_VAR, cred_val)
    monkeypatch.setenv("CUSTOM_QQ_OWNER", "88888888")
    monkeypatch.setenv("QQ_ALIAS", cred_val)
    cfg = QQConfig(access_token_env=CUSTOM_ENV_VAR, owner_qq_ids=("${CUSTOM_QQ_OWNER}",))
    creds = QQCredentials(cfg)
    assert creds.ready is True
    assert cred_val not in repr(creds)
    cleaned = sanitize_qq_text(
        f"Authorization: Bearer {cred_val} url=ws://127.0.0.1/ws?access_token={cred_val} key=sk-abc123 raw={cred_val}",
        creds,
    )
    assert cred_val not in cleaned
    assert "sk-abc123" not in cleaned
    assert "Bearer ***" in cleaned
    assert "access_token=***" in cleaned

    ello_cfg = ElloConfig(connectors=ConnectorsConfig(qq=cfg))
    safe_env = process_env(tmp_path, ello_cfg, "full")
    assert CUSTOM_ENV_VAR not in safe_env
    assert "CUSTOM_QQ_OWNER" not in safe_env
    assert "QQ_ALIAS" not in safe_env


async def test_whitelist_and_group_flood_protection(monkeypatch: pytest.MonkeyPatch):
    cfg = _qq_config(monkeypatch, owners=("100001", "200002"))
    creds = QQCredentials(cfg)
    client = OneBotClient(cfg, creds)

    assert admitted({"post_type": "message", "message_type": "private", "user_id": 100001}, creds.owners) is True
    assert admitted({"post_type": "message", "message_type": "private", "user_id": "200002"}, creds.owners) is True
    assert admitted({"post_type": "message", "message_type": "private", "user_id": 999999}, creds.owners) is False
    group_ev = {"post_type": "message", "message_type": "group", "user_id": 100001, "group_id": 555555}
    assert admitted(group_ev, creds.owners) is False
    assert admitted({"post_type": "message", "message_type": "private", "user_id": True}, creds.owners) is False
    assert admitted({"post_type": "notice", "message_type": "private", "user_id": 100001}, creds.owners) is False

    logs: list[str] = []
    sink_id = logger.add(lambda msg: logs.append(str(msg)), level="DEBUG")
    try:
        logged_group = {
            "post_type": "message",
            "message_type": "group",
            "user_id": 100001,
            "group_id": 777888999,
            "raw_message": "秘密群聊正文",
        }
        hashed_ignore_log(logged_group)
        joined = "\n".join(logs)
        assert hashlib.sha256(b"100001").hexdigest()[:12] in joined
        assert hashlib.sha256(b"777888999").hexdigest()[:12] in joined
        assert "100001" not in joined
        assert "777888999" not in joined
        assert "秘密群聊正文" not in joined

        # 连续 300 条群聊消息不得占满入站队列，也不得影响白名单消息入队。
        for idx in range(300):
            await client._handle_frame(
                json.dumps(
                    {
                        "post_type": "message",
                        "message_type": "group",
                        "user_id": 100001,
                        "group_id": 88888,
                        "message_id": idx,
                    }
                )
            )
        assert client.inbound_queue.qsize() == 0
        await client._handle_frame(
            json.dumps(
                {
                    "post_type": "message",
                    "message_type": "private",
                    "user_id": 100001,
                    "message_id": 9001,
                    "message": "ok",
                }
            )
        )
        assert client.inbound_queue.qsize() == 1
    finally:
        logger.remove(sink_id)
        await client.aclose()


async def test_parse_cq_and_media_ingestion(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    (tmp_path / "workspace/inbox").mkdir(parents=True)
    cfg = _qq_config(monkeypatch, max_forward_depth=2)
    creds = QQCredentials(cfg)
    client = OneBotClient(cfg, creds, transport=httpx.MockTransport(_media_http_handler))

    get_file_calls: list[dict[str, Any]] = []

    async def responder(payload: dict[str, Any]) -> None:
        action = payload["action"]
        data: dict[str, Any] = {}
        if action == "get_image":
            data = {"url": "https://cdn.example/img.png"}
        elif action == "get_file":
            get_file_calls.append(payload["params"])
            data = {"file_name": "../../evil/report.pdf", "url": "https://cdn.example/report.pdf"}
        await client._handle_frame(json.dumps({"status": "ok", "retcode": 0, "data": data, "echo": payload["echo"]}))

    client._ws = _FakeWs(responder)
    client.connected = True

    raw_cq = "[CQ:reply,id=55]你好&#91;世界&#93;&amp;测试[CQ:at,qq=100001,name=小&#44;明][CQ:face,id=12]"
    cq_segments = parse_segments(raw_cq)
    assert cq_segments[0] == {"type": "reply", "data": {"id": "55"}}
    assert cq_segments[1] == {"type": "text", "data": {"text": "你好[世界]&测试"}}
    assert cq_segments[2] == {"type": "at", "data": {"qq": "100001", "name": "小,明"}}
    assert cq_segments[3] == {"type": "face", "data": {"id": "12"}}

    b64_png = base64.b64encode(PNG_BYTES).decode()
    parsed = await extract_message(
        {
            "message": [
                {"type": "reply", "data": {"id": "888"}},
                {"type": "text", "data": {"text": "请查收 "}},
                {"type": "image", "data": {"file": f"base64://{b64_png}"}},
                {"type": "image", "data": {"file": "from-action.png"}},
                {"type": "image", "data": {"url": "https://cdn.example/bad.png"}},
                {"type": "file", "data": {"file_id": "fid-1"}},
                {"type": "file", "data": {"file_id": "", "file": "fallback.pdf"}},
                {"type": "file", "data": {"url": "https://cdn.example/big.bin"}},
                {"type": "file", "data": {"url": f"https://cdn.example/missing?access_token={creds.token}"}},
                {"type": "record", "data": {}},
            ]
        },
        client,
        tmp_path,
        "20261129-100000",
        UTC,
        cfg,
    )
    assert parsed.quoted == "888"
    assert len(parsed.images) == 2
    assert all(img["media_type"] == "image/png" for img in parsed.images)
    assert len(parsed.files) == 2
    assert parsed.files[0]["name"] == "report.pdf"
    assert (tmp_path / parsed.files[0]["path"]).read_bytes() == b"%PDF-1.4\nhello"
    assert get_file_calls == [{"file_id": "fid-1"}, {"file": "fallback.pdf"}]
    assert "图片格式不支持" in parsed.text
    assert "文件过大未保存" in parsed.text
    assert "[文件下载失败]" in parsed.text
    assert "[不支持的消息段 record]" in parsed.text
    await client.aclose()


async def test_parse_forward_recursion_depth_and_cycle_guard(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    (tmp_path / "workspace/inbox").mkdir(parents=True)
    cfg = _qq_config(monkeypatch, max_forward_depth=2)
    creds = QQCredentials(cfg)
    client = OneBotClient(cfg, creds, transport=httpx.MockTransport(_media_http_handler))

    async def responder(payload: dict[str, Any]) -> None:
        data = _forward_fixture_data(payload["params"]["id"]) if payload["action"] == "get_forward_msg" else {}
        await client._handle_frame(json.dumps({"status": "ok", "retcode": 0, "data": data, "echo": payload["echo"]}))

    client._ws = _FakeWs(responder)
    client.connected = True

    fwd = await extract_message(
        {"message": [{"type": "forward", "data": {"id": "fwd-root"}}]},
        client,
        tmp_path,
        "20261129-100001",
        UTC,
        cfg,
    )
    assert "<forwarded_chat>" in fwd.text and "</forwarded_chat>" in fwd.text
    assert "小明]: 看这个[图片][分享: Ello 架构 (https://example.invalid/doc)]" in fwd.text
    assert "[小红]: 二级内容" in fwd.text
    assert "[合并转发层级超限，已省略]" in fwd.text
    assert len(fwd.images) == 1

    loop_fwd = await extract_message(
        {"message": [{"type": "forward", "data": {"id": "fwd-loop"}}]},
        client,
        tmp_path,
        "20261129-100002",
        UTC,
        cfg,
    )
    assert "[合并转发循环或无效，已省略]" in loop_fwd.text

    inline_fwd = await extract_message(
        {
            "message": [
                {
                    "type": "forward",
                    "data": {
                        "content": [
                            {"sender": {"nickname": "内联"}, "message": "纯文本节点"},
                            {"sender": {"nickname": "毫秒时间"}, "time": 1763884800000, "message": "毫秒节点"},
                            {"sender": {"nickname": "越界时间"}, "time": 10**20, "message": "超大时间戳节点"},
                        ]
                    },
                }
            ]
        },
        client,
        tmp_path,
        "20261129-100003",
        UTC,
        cfg,
    )
    assert "[内联]: 纯文本节点" in inline_fwd.text
    assert "[2025-11-23 08:00 毫秒时间]: 毫秒节点" in inline_fwd.text
    assert "[越界时间]: 超大时间戳节点" in inline_fwd.text
    await client.aclose()


async def test_source_receive_commands_dedupe_carried_and_approvals(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    shell = setup(tmp_path)
    cfg = _qq_config(monkeypatch, owners=("100001",))
    creds = QQCredentials(cfg)
    acks: list[dict[str, Any]] = []

    client = OneBotClient(cfg, creds)

    async def responder(payload: dict[str, Any]) -> None:
        if payload["action"] == "set_msg_emoji_like":
            acks.append(payload["params"])
        await client._handle_frame(json.dumps({"status": "ok", "retcode": 0, "data": {}, "echo": payload["echo"]}))

    client._ws = _FakeWs(responder)
    client.connected = True
    src = QQSource(cfg, client, shell.outbox, shell.zone, shell.approvals)
    shell.register_connector(QQSender(cfg, client), src)

    events_repo = EventRepository(shell.db)
    msg_hello = {
        "post_type": "message",
        "message_type": "private",
        "user_id": 100001,
        "message_id": 101,
        "message": "你好",
    }
    await src.receive(shell.inbox, msg_hello)
    # 重复 message_id 幂等跳过
    await src.receive(shell.inbox, msg_hello)
    assert db_scalar(shell, "SELECT count(*) FROM events WHERE source='qq'") == 1
    assert acks == [{"message_id": 101, "emoji_id": "124"}]

    first_event = await events_repo.get_by_source_external("qq", "101")
    assert first_event is not None
    old_sid = first_event.session_id
    rendered = render(first_event, tmp_path, shell.db.clock(), shell.zone)
    assert isinstance(rendered, str) and "你好" in rendered

    # /new 切换会话并写通知
    msg_new = {
        "post_type": "message",
        "message_type": "private",
        "user_id": 100001,
        "message_id": 102,
        "message": " /new \n",
    }
    await src.receive(shell.inbox, msg_new)
    cmd_event = await events_repo.get_by_source_external("qq", "102")
    assert cmd_event is not None and cmd_event.kind == "owner.command" and cmd_event.status == "done"
    assert cmd_event.session_id != old_sid
    new_notice = db_one(shell, "SELECT reply_to, text FROM outbox WHERE channel='qq' AND kind='notice'")
    assert new_notice is not None and new_notice["reply_to"] == "102" and new_notice["text"] == "已开始新会话。"

    # 主动消息回带（引用命中）
    oid = await shell.outbox.put(
        session_id=old_sid, run_id=None, channel="qq", kind="proactive", text="早安提醒", idem_key="qq-proactive-1"
    )
    db_exec(shell, "UPDATE outbox SET status='sent', sent_at=? WHERE id=?", (shell.db.now(), oid))
    db_exec(shell, "UPDATE outbox_parts SET status='sent', external_id=? WHERE outbox_id=?", ("5001", oid))

    await src.receive(
        shell.inbox,
        {
            "post_type": "message",
            "message_type": "private",
            "user_id": 100001,
            "message_id": 103,
            "message": [{"type": "reply", "data": {"id": "5001"}}, {"type": "text", "data": {"text": "收到啦"}}],
        },
    )
    quoted_event = await events_repo.get_by_source_external("qq", "103")
    assert quoted_event is not None
    quoted_payload = json.loads(quoted_event.payload)
    assert quoted_payload["quoted"] == "5001"
    assert [row["outbox_id"] for row in quoted_payload["carried"]] == [oid]

    # 审批批复流：多条提示、指定编号拒绝、单条无编号同意与重复批复保护
    approvals_repo = ApprovalRepository(shell.db)
    run_id = await shell.worker.create_run(old_sid)
    a1 = await approvals_repo.create(
        session_id=old_sid,
        run_id=run_id,
        call_id="call-1",
        tool="bash",
        arguments='{"command":"git push"}',
        args_hash="h1",
        summary="执行 git push",
        read_version=None,
    )
    a2 = await approvals_repo.create(
        session_id=old_sid,
        run_id=run_id,
        call_id="call-2",
        tool="bash",
        arguments='{"command":"gh pr create"}',
        args_hash="h2",
        summary="创建 PR",
        read_version=None,
    )
    await src.receive(
        shell.inbox,
        {"post_type": "message", "message_type": "private", "user_id": 100001, "message_id": 201, "message": "同意"},
    )
    multi_notice = db_one(shell, "SELECT text FROM outbox WHERE idem_key='notice:approval-answer:qq:201'")
    assert multi_notice is not None and "多个待审批请求" in multi_notice["text"]

    await src.receive(
        shell.inbox,
        {
            "post_type": "message",
            "message_type": "private",
            "user_id": 100001,
            "message_id": 202,
            "message": f"拒绝 #{a2.id}",
        },
    )
    a2_row = await approvals_repo.get(a2.id)
    assert a2_row is not None and a2_row.status == "denied" and a2_row.decided_via == "qq"
    assert a2_row.answer_mid == "qq:202"

    await src.receive(
        shell.inbox,
        {"post_type": "message", "message_type": "private", "user_id": 100001, "message_id": 203, "message": "允许。"},
    )
    a1_row = await approvals_repo.get(a1.id)
    assert a1_row is not None and a1_row.status == "allowed" and a1_row.decided_via == "qq"

    await src.receive(
        shell.inbox,
        {
            "post_type": "message",
            "message_type": "private",
            "user_id": 100001,
            "message_id": 204,
            "message": f"同意 {a1.id}",
        },
    )
    dup_notice = db_one(shell, "SELECT text FROM outbox WHERE idem_key='notice:approval-answer:qq:204'")
    assert dup_notice is not None and "已处理" in dup_notice["text"]

    await client.aclose()
    await shell.db.close()


async def test_sender_split_reply_multi_owner_pacing_and_errors(monkeypatch: pytest.MonkeyPatch):
    now = [100.0]
    sleeps: list[float] = []

    async def fake_sleep(sec: float) -> None:
        sleeps.append(sec)
        now[0] += sec

    cfg = _qq_config(
        monkeypatch,
        owners=("100001", "200002"),
        max_message_chars=4,
        min_send_interval_ms=800,
    )
    creds = QQCredentials(cfg)
    client = OneBotClient(cfg, creds, sleep_fn=fake_sleep, clock_fn=lambda: now[0])
    sent_params: list[dict[str, Any]] = []
    next_resp: list[dict[str, Any]] = []

    async def responder(payload: dict[str, Any]) -> None:
        sent_params.append(payload["params"])
        reply = next_resp.pop(0) if next_resp else {"status": "ok", "retcode": 0, "data": {"message_id": 7001}}
        await client._handle_frame(json.dumps({**reply, "echo": payload["echo"]}))

    client._ws = _FakeWs(responder)
    client.connected = True
    client.remember_sender("m-from-2", 200002)

    sender = QQSender(cfg, client)
    assert sender.split("a\nbb\n123456") == ["a\n", "bb\n", "1234", "56"]

    assert await sender.send(Delivery(1, 0, "k", "s", "reply", "part0", "m-from-2")) == "7001"
    assert await sender.send(Delivery(1, 1, "k#1", "s", "reply", "part1", "m-from-2")) == "7001"
    assert await sender.send(Delivery(2, 0, "p", "s", "proactive", "hello", None)) == "7001"

    assert sent_params[0] == {
        "user_id": 200002,
        "message": [{"type": "reply", "data": {"id": "m-from-2"}}, {"type": "text", "data": {"text": "part0"}}],
    }
    assert sent_params[1] == {
        "user_id": 200002,
        "message": [{"type": "text", "data": {"text": "part1"}}],
    }
    assert sent_params[2] == {
        "user_id": 100001,
        "message": [{"type": "text", "data": {"text": "hello"}}],
    }
    assert sleeps == [pytest.approx(0.8), pytest.approx(0.8)]

    with pytest.raises(DeliveryError) as missing_reply:
        await sender.send(Delivery(3, 0, "r", "s", "reply", "x", None))
    assert (missing_reply.value.outcome, missing_reply.value.retryable) == ("rejected", False)

    for resp, expected in [
        ({"status": "failed", "retcode": 1403}, ("rejected", False)),
        ({"status": "failed", "retcode": 1429}, ("rejected", True)),
        ({"status": "ok", "retcode": 0, "data": {}}, ("unknown", True)),
        ({"status": "failed", "retcode": 9999}, ("unknown", True)),
    ]:
        next_resp.append(resp)
        with pytest.raises(DeliveryError) as err:
            await sender.send(Delivery(4, 0, "e", "s", "proactive", "x", None))
        assert (err.value.outcome, err.value.retryable) == expected

    block_send = asyncio.Event()

    class _BlockingWs:
        async def send(self, _text: str) -> None:
            await block_send.wait()

        async def close(self, code: int = 1000) -> None:
            pass

    client._ws = _BlockingWs()
    task = asyncio.create_task(client.call_action("send_private_msg", {"user_id": 100001, "message": "hi"}))
    await asyncio.sleep(0)
    task.cancel()
    with pytest.raises(asyncio.CancelledError):
        await task
    assert client._pending == {}
    await client.aclose()


async def test_forward_ws_connect_reconnect_inbound_and_outbox_retry(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    auth_val = uuid4().hex
    monkeypatch.setenv("TEST_FWD_QQ_CRED", auth_val)
    port = _free_port()
    _write_shell_config(
        tmp_path,
        qq_toml=(
            'mode = "forward"\n'
            f'ws_url = "ws://127.0.0.1:{port}/onebot"\n'
            'access_token_env = "TEST_FWD_QQ_CRED"\n'
            'owner_qq_ids = ["100001"]\n'
            "max_message_chars = 6\n"
            "min_send_interval_ms = 0\n"
        ),
    )

    connections = 0
    seen_auth: list[str | None] = []
    received_actions: list[dict[str, Any]] = []
    drop_first = asyncio.Event()
    second_ready = asyncio.Event()

    async def handler(ws: Any) -> None:
        nonlocal connections
        connections += 1
        seen_auth.append(ws.request.headers.get("Authorization"))
        if connections == 1:
            await ws.send(
                json.dumps(
                    {
                        "post_type": "message",
                        "message_type": "group",
                        "user_id": 100001,
                        "group_id": 999999,
                        "message_id": 900,
                        "message": "群消息应拦截",
                    }
                )
            )
            await ws.send(
                json.dumps(
                    {
                        "post_type": "message",
                        "message_type": "private",
                        "user_id": 100001,
                        "message_id": 901,
                        "message": "你好正向",
                    }
                )
            )
            async for raw in ws:
                frame = json.loads(raw)
                received_actions.append(frame)
                await ws.send(json.dumps({"status": "ok", "retcode": 0, "data": {}, "echo": frame["echo"]}))
                if frame["action"] == "set_msg_emoji_like":
                    await drop_first.wait()
                    await ws.close(code=1012)
                    return
        else:
            second_ready.set()
            async for raw in ws:
                frame = json.loads(raw)
                received_actions.append(frame)
                reply = {
                    "status": "ok",
                    "retcode": 0,
                    "data": {"message_id": 8000 + len(received_actions)},
                    "echo": frame["echo"],
                }
                await ws.send(json.dumps(reply))

    sleeps: list[float] = []
    allow_reconnect = asyncio.Event()

    async def controlled_sleep(delay: float) -> None:
        sleeps.append(delay)
        await allow_reconnect.wait()

    shell = Shell(build(Paths(tmp_path)), Clock())
    shell.refresh_models(notify=False)
    assert shell.qq is not None
    shell.qq.client.sleep_fn = controlled_sleep

    async with ws_serve(handler, "127.0.0.1", port):
        await shell.db.init()
        run_task = asyncio.create_task(shell.qq.run(shell.inbox))
        try:
            await _wait_until(lambda: shell.qq is not None and shell.qq.connected)
            assert seen_auth == [f"Bearer {auth_val}"]
            await _wait_until(lambda: any(a["action"] == "set_msg_emoji_like" for a in received_actions))
            assert db_scalar(shell, "SELECT count(*) FROM events WHERE source='qq'") == 1
            ev = await EventRepository(shell.db).get_by_source_external("qq", "901")
            assert ev is not None and json.loads(ev.payload)["text"] == "你好正向"

            async with client_for(shell) as api_client:
                h_ok = (await api_client.get("health")).json()
                assert h_ok["status"] == "ok"
                assert h_ok["connectors"]["qq"] == {"enabled": True, "connected": True, "error": None}

                drop_first.set()
                await _wait_until(lambda: len(sleeps) >= 1)
                h_down = (await api_client.get("health")).json()
                assert h_down["status"] == "degraded"
                assert h_down["connectors"]["qq"] == {"enabled": True, "connected": False, "error": "reconnecting"}
                assert sleeps[0] == 1.0

                oid = await shell.outbox.put(
                    session_id=ev.session_id,
                    run_id=None,
                    channel="qq",
                    kind="proactive",
                    text="第一行消息\n第二行消息",
                    idem_key="fwd-retry-test",
                )
                assert await shell.outbox.tick() is True
                failed_row = db_one(shell, "SELECT status, attempts, error FROM outbox WHERE id=?", (oid,))
                assert failed_row is not None and tuple(failed_row) == ("pending", 1, "rejected")

                allow_reconnect.set()
                await asyncio.wait_for(second_ready.wait(), timeout=5.0)
                await _wait_until(lambda: shell.qq is not None and shell.qq.connected)
                shell.db.clock.now += timedelta(seconds=15)  # type: ignore[attr-defined]
                while await shell.outbox.tick():
                    pass

                sent_row = db_one(shell, "SELECT status FROM outbox WHERE id=?", (oid,))
                assert sent_row is not None and sent_row["status"] == "sent"
                sends = [a for a in received_actions if a["action"] == "send_private_msg"]
                assert len(sends) == 2
                assert "".join(s["params"]["message"][0]["data"]["text"] for s in sends) == "第一行消息\n第二行消息"
                h_back = (await api_client.get("health")).json()
                assert h_back["status"] == "ok"
        finally:
            run_task.cancel()
            await asyncio.gather(run_task, return_exceptions=True)
            await shell.close()


async def test_reverse_ws_auth_health_inbound_outbound_and_reconnect(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    auth_val = uuid4().hex
    monkeypatch.setenv("TEST_REV_QQ_CRED", auth_val)
    _write_shell_config(
        tmp_path,
        qq_toml=(
            'mode = "reverse"\n'
            'reverse_path = "/custom/onebot/ws"\n'
            'access_token_env = "TEST_REV_QQ_CRED"\n'
            'owner_qq_ids = ["100001"]\n'
            "min_send_interval_ms = 0\n"
        ),
    )

    shell = Shell(build(Paths(tmp_path)), Clock())
    shell.refresh_models(notify=False)
    await shell.db.init()
    assert shell.qq is not None
    assert len(shell.routes) == 1

    api_key = uuid4().hex
    app = create_app(shell, api_key)
    port = _free_port()
    server = uvicorn.Server(uvicorn.Config(app, host="127.0.0.1", port=port, log_level="error", access_log=False))
    server_task = asyncio.create_task(server.serve())
    consume_task = asyncio.create_task(shell.qq.run(shell.inbox))

    try:
        await _wait_until(lambda: server.started)
        async with httpx.AsyncClient(
            base_url=f"http://127.0.0.1:{port}/v1/",
            headers={"Authorization": f"Bearer {api_key}"},
        ) as http_client:
            h_wait = (await http_client.get("health")).json()
            assert h_wait["status"] == "degraded"
            assert h_wait["connectors"]["qq"] == {"enabled": True, "connected": False, "error": "waiting_connection"}

            with pytest.raises(InvalidStatus):
                async with ws_connect(f"ws://127.0.0.1:{port}/custom/onebot/ws", proxy=None):
                    pass
            with pytest.raises(InvalidStatus):
                async with ws_connect(
                    f"ws://127.0.0.1:{port}/custom/onebot/ws",
                    additional_headers={"Authorization": "Bearer wrong-cred"},
                    proxy=None,
                ):
                    pass
            with pytest.raises(InvalidStatus):
                async with ws_connect(
                    f"ws://127.0.0.1:{port}/custom/onebot/ws?access_token=%E4%BD%A0%E5%A5%BD",
                    proxy=None,
                ):
                    pass

            async with ws_connect(
                f"ws://127.0.0.1:{port}/custom/onebot/ws",
                additional_headers={"Authorization": f"Bearer {auth_val}"},
                proxy=None,
            ) as ws1:
                await _wait_until(lambda: shell.qq is not None and shell.qq.connected)
                h_live = (await http_client.get("health")).json()
                assert h_live["status"] == "ok"

                inbound_bytes = json.dumps(
                    {
                        "post_type": "message",
                        "message_type": "private",
                        "user_id": 100001,
                        "message_id": 3001,
                        "message": "反向二进制消息",
                    }
                ).encode("utf-8")
                await ws1.send(inbound_bytes)

                ack_frame = json.loads(await asyncio.wait_for(ws1.recv(), timeout=5.0))
                assert ack_frame["action"] == "set_msg_emoji_like"
                await ws1.send(json.dumps({"status": "ok", "retcode": 0, "data": {}, "echo": ack_frame["echo"]}))

                ev = await EventRepository(shell.db).get_by_source_external("qq", "3001")
                assert ev is not None and json.loads(ev.payload)["text"] == "反向二进制消息"

                async with ws_connect(
                    f"ws://127.0.0.1:{port}/custom/onebot/ws?access_token={auth_val}",
                    proxy=None,
                ) as ws2:
                    await _wait_until(lambda: shell.qq is not None and shell.qq.client._reverse_gen == 2)
                    assert shell.qq.connected is True

                    send_task = asyncio.create_task(
                        shell.outbox.senders["qq"].send(Delivery(1, 0, "rev-1", ev.session_id, "proactive", "hi", None))
                    )
                    out_frame = json.loads(await asyncio.wait_for(ws2.recv(), timeout=5.0))
                    assert out_frame["action"] == "send_private_msg"
                    reply_ok = {
                        "status": "ok",
                        "retcode": 0,
                        "data": {"message_id": 4002},
                        "echo": out_frame["echo"],
                    }
                    await ws2.send(json.dumps(reply_ok))
                    assert await send_task == "4002"

            await _wait_until(lambda: shell.qq is not None and not shell.qq.connected)
            h_lost = (await http_client.get("health")).json()
            assert h_lost["status"] == "degraded"
            assert h_lost["connectors"]["qq"] == {"enabled": True, "connected": False, "error": "reconnecting"}
    finally:
        server.should_exit = True
        consume_task.cancel()
        await asyncio.gather(server_task, consume_task, return_exceptions=True)
        await shell.close()


async def test_proactive_timer_routes_to_qq_and_carries_context(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setenv("TEST_PROACTIVE_QQ_CRED", uuid4().hex)
    clock = Clock()
    sent_actions: list[dict[str, Any]] = []
    inputs: list[Any] = []

    async def script(items: Any, _info: Any):
        inputs.append(items)
        if items[-1].get("role") == "user" and "timer.due" in str(items[-1]):
            yield tool_call("send_message", json.dumps({"text": "第一段\n第二段"}), "remind-qq")
        else:
            yield "好的"

    _write_shell_config(
        tmp_path,
        proactive_targets='["qq", "feishu"]',
        qq_toml=(
            'access_token_env = "TEST_PROACTIVE_QQ_CRED"\n'
            'owner_qq_ids = ["100001"]\n'
            "max_message_chars = 4\n"
            "min_send_interval_ms = 0\n"
        ),
    )
    shell = Shell(build(Paths(tmp_path), resolver=StaticResolver(ScriptedCompletion(script).resolved())), clock)
    assert shell.qq is not None

    async def responder(payload: dict[str, Any]) -> None:
        sent_actions.append(payload)
        mid = 6000 + len(sent_actions)
        await shell.qq.client._handle_frame(  # type: ignore[union-attr]
            json.dumps({"status": "ok", "retcode": 0, "data": {"message_id": mid}, "echo": payload["echo"]})
        )

    shell.qq.client._ws = _FakeWs(responder)
    shell.qq.client.connected = True

    try:
        current = await shell.inbox.current("qq")
        at = datetime(2026, 11, 23, 4, 30, tzinfo=UTC)
        sid = await shell.inbox.create_session("QQ定时提醒")
        await shell.timers.followup(sid, at.isoformat(), "发一条提醒")
        clock.now = at
        await shell.timers.tick()
        await shell.worker.tick()
        await settle(shell)

        row = db_one(shell, "SELECT * FROM outbox WHERE session_id=? AND kind='proactive'", (sid,))
        assert row is not None and row["channel"] == "qq" and row["status"] == "sent"
        parts = db_query(shell, "SELECT external_id FROM outbox_parts WHERE outbox_id=? ORDER BY part", (row["id"],))
        assert [p[0] for p in parts] == ["6001", "6002"]

        await shell.qq.receive(
            shell.inbox,
            {
                "post_type": "message",
                "message_type": "private",
                "user_id": 100001,
                "message_id": 7001,
                "message": [{"type": "reply", "data": {"id": "6002"}}, {"type": "text", "data": {"text": "收到"}}],
            },
        )
        await shell.worker.tick()
        await settle(shell)
        if shell.worker.titles:
            await asyncio.gather(*shell.worker.titles)
        assert await shell.inbox.current("qq") == current
        carried_batches = [
            batch[-1]["content"][0]["text"]
            for batch in inputs
            if isinstance(batch[-1].get("content"), list)
            and batch[-1]["content"]
            and "[earlier message from you" in str(batch[-1]["content"][0].get("text", ""))
        ]
        assert carried_batches and row["text"] in carried_batches[-1]
    finally:
        await shell.close()
