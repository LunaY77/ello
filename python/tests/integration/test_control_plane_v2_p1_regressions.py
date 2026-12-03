# pyright: strict
"""PR #68 后端审查 5 项 P1 阻塞缺陷集成回归测试套件。"""

from __future__ import annotations

import asyncio
import contextlib
import json
from collections.abc import Mapping, MutableMapping
from pathlib import Path
from typing import Any, cast

import httpx
import pytest
from fastapi import FastAPI
from pydantic import JsonValue
from starlette.types import Message, Scope

from ello.api import create_app
from ello.assembly import ControlPlaneV2, Paths, build_control_plane
from ello.assembly.bridges import (
    InboxServiceAskPort,
    _InboxApprovalBridge,  # pyright: ignore[reportPrivateUsage]
)
from ello.core.settings import ElloConfig, TracingConfig
from ello.db.v2_schema import InboxKind
from ello.harness.v2 import ApprovalRequest
from ello.realtime import RealtimeHubConfig
from ello.realtime.ws import WS_CLOSE_UNAUTHORIZED
from ello.repositories.v2 import ChangeEventRepository
from ello.services.bots import CreateBotInput
from ello.services.inbox_v2 import InboxItemView, InboxResolutionResult, InboxService
from ello.services.permissions_v2 import PermissionPolicy
from ello.services.sessions import SessionCreateRequest
from ello_agent.models import ResolvedModel, StaticResolver

_TEST_TOKEN = "ello-v2-p1-regression-secret-token"  # noqa: S105


def _dummy_resolver() -> StaticResolver:
    async def _empty_completion(**_kwargs: Any):
        if False:
            yield {}

    return StaticResolver(
        ResolvedModel(
            params={"model": "test-model", "base_url": "https://example.invalid/v1"},
            context_window=200_000,
            completion=_empty_completion,
        )
    )


def _auth_headers() -> dict[str, str]:
    return {"Authorization": f"Bearer {_TEST_TOKEN}"}


async def _make_control_plane(
    tmp_path: Path,
    *,
    start_internal_bridge: bool = False,
) -> tuple[ControlPlaneV2, httpx.AsyncClient, FastAPI]:
    cp = build_control_plane(
        Paths(tmp_path),
        config=ElloConfig(tracing=TracingConfig()),
        resolver=_dummy_resolver(),
        api_token=_TEST_TOKEN,
        realtime_config=RealtimeHubConfig(sse_heartbeat_interval=0.2),
        shutdown_grace_sec=5.0,
        allowed_browse_roots=(tmp_path,),
        configure_logs=False,
    )
    await cp.start(
        start_internal_bridge=start_internal_bridge,
        start_workflows=False,
        start_connectors=False,
    )
    app = create_app(cp, _TEST_TOKEN)
    client = httpx.AsyncClient(
        transport=httpx.ASGITransport(app=app),
        base_url="http://testserver",
        headers=_auth_headers(),
    )
    return cp, client, app


class _AsgiWebSocketClient:
    """在同事件循环内直接驱动 FastAPI ASGI 应用的轻量 WebSocket 客户端。"""

    def __init__(
        self,
        app: FastAPI,
        path: str,
        *,
        headers: Mapping[str, str] | None = None,
        query_string: str = "",
    ) -> None:
        self._app = app
        self._inbox: asyncio.Queue[Message] = asyncio.Queue()
        self._outbox: asyncio.Queue[Message] = asyncio.Queue()
        raw_headers = [(k.lower().encode("latin-1"), v.encode("latin-1")) for k, v in (headers or {}).items()]
        self._scope: Scope = {
            "type": "websocket",
            "asgi": {"version": "3.0"},
            "http_version": "1.1",
            "scheme": "ws",
            "path": path,
            "raw_path": path.encode("utf-8"),
            "query_string": query_string.encode("utf-8"),
            "headers": raw_headers,
            "client": ("127.0.0.1", 51000),
            "server": ("127.0.0.1", 8000),
            "subprotocols": [],
        }
        self._task: asyncio.Task[None] | None = None
        self._disconnected = False

    async def connect(self) -> Message:
        self._inbox.put_nowait({"type": "websocket.connect"})
        self._task = asyncio.create_task(self._run_asgi())
        return await asyncio.wait_for(self._outbox.get(), timeout=5.0)

    async def _run_asgi(self) -> None:
        async def _receive() -> Message:
            return await self._inbox.get()

        async def _send(message: Message) -> None:
            await self._outbox.put(message)

        await self._app(self._scope, _receive, _send)

    async def disconnect(self, code: int = 1000) -> None:
        if not self._disconnected:
            self._disconnected = True
            await self._inbox.put({"type": "websocket.disconnect", "code": code})
        if self._task is not None:
            with contextlib.suppress(asyncio.CancelledError):
                await asyncio.wait_for(self._task, timeout=5.0)


async def _wait_for_pending_inbox_item(cp: ControlPlaneV2, *, kind: InboxKind, timeout: float = 2.0) -> InboxItemView:
    deadline = asyncio.get_running_loop().time() + timeout
    while asyncio.get_running_loop().time() < deadline:
        page = await cp.inbox_service.list_items(state="pending", kind=kind)
        if page.items:
            return page.items[0]
        await asyncio.sleep(0.01)
    raise AssertionError(f"Timed out waiting for pending inbox item of kind={kind}")


async def test_inbox_approval_bridge_ask_allow_deny_and_malformed_resolution(tmp_path: Path) -> None:
    """回归缺陷 1：`_InboxApprovalBridge` 正确解析 `CmdResolution` 字典，覆盖 allow/deny/异常回退。"""
    cp, client, _ = await _make_control_plane(tmp_path)
    try:
        bot = await cp.bot_registry.create(CreateBotInput(handle="approver", display_name="Approver"))
        sess = await cp.session_manager.create_session(SessionCreateRequest(bot_id=bot.id, title="Approve Test"))
        policy = PermissionPolicy(
            cwd=tmp_path,
            allowed_roots=(tmp_path,),
            ello_home=cp.paths.home,
            allow_full_access=False,
        )
        bridge = _InboxApprovalBridge(
            permission_engine=cp.permission_engine,
            inbox_service=cp.inbox_service,
            policy=policy,
        )

        # 1. ASK -> allow 必须放行
        run_allow = await cp.run_repo.create(
            session_id=sess.id,
            bot_id=bot.id,
            harness_id="native",
            trigger_kind="user",
            status="running",
        )
        allow_task = asyncio.create_task(
            bridge.request_approval(
                ApprovalRequest(
                    request_id="req_allow_1",
                    run_id=run_allow.id,
                    session_id=sess.id,
                    bot_id=bot.id,
                    harness="native",
                    tool_name="bash",
                    arguments={"command": "echo hello"},
                    permission_mode="ask",
                    risk_meta={"cwd": str(tmp_path)},
                )
            )
        )
        pending_allow = await _wait_for_pending_inbox_item(cp, kind="cmd")
        res_allow = await cp.inbox_service.resolve(
            pending_allow.id,
            {"kind": "cmd", "decision": "allow", "note": "looks safe"},
        )
        assert res_allow.resumed_via == "inline"
        decision_allow = await asyncio.wait_for(allow_task, timeout=2.0)
        assert decision_allow.approved is True
        assert decision_allow.reason in ("looks safe", "approved")

        # 2. ASK -> deny 必须拒绝并携带原因
        deny_task = asyncio.create_task(
            bridge.request_approval(
                ApprovalRequest(
                    request_id="req_deny_1",
                    run_id=run_allow.id,
                    session_id=sess.id,
                    bot_id=bot.id,
                    harness="native",
                    tool_name="bash",
                    arguments={"command": "echo blocked"},
                    permission_mode="ask",
                    risk_meta={"cwd": str(tmp_path)},
                )
            )
        )
        pending_deny = await _wait_for_pending_inbox_item(cp, kind="cmd")
        res_deny = await cp.inbox_service.resolve(
            pending_deny.id,
            {"kind": "cmd", "decision": "deny", "note": "forbidden command"},
        )
        assert res_deny.resumed_via == "inline"
        decision_deny = await asyncio.wait_for(deny_task, timeout=2.0)
        assert decision_deny.approved is False
        assert decision_deny.reason == "forbidden command"

        # 3. 异常/未知决议形态安全拒绝（不抛未捕获异常）
        class _MalformedInbox:
            async def suspend_and_wait(self, **_kwargs: Any) -> InboxResolutionResult:
                return InboxResolutionResult(
                    item=pending_deny,
                    outcome="approved",
                    resolution={"unexpected": "shape"},
                    resumed_via="inline",
                )

        malformed_bridge = _InboxApprovalBridge(
            permission_engine=cp.permission_engine,
            inbox_service=cast(InboxService, _MalformedInbox()),
            policy=policy,
        )
        decision_bad = await malformed_bridge.request_approval(
            ApprovalRequest(
                request_id="req_bad_1",
                run_id="run_bad_1",
                session_id=sess.id,
                bot_id=bot.id,
                harness="native",
                tool_name="bash",
                arguments={"command": "echo malformed"},
                permission_mode="ask",
                risk_meta={"cwd": str(tmp_path)},
            )
        )
        assert decision_bad.approved is False
        assert decision_bad.reason == "Approval not granted."
    finally:
        await client.aclose()
        await cp.close()


async def test_inbox_ask_port_and_internal_ask_hot_path_choice_note_timeout_and_shutdown(tmp_path: Path) -> None:
    """回归缺陷 2：`/internal/v1/ask` 与 `InboxServiceAskPort` 热路径回传 choice/note、零冷路径与停机取消。"""
    cp, client, _ = await _make_control_plane(tmp_path, start_internal_bridge=False)
    try:
        bot = await cp.bot_registry.create(CreateBotInput(handle="asker", display_name="Asker"))
        sess = await cp.session_manager.create_session(SessionCreateRequest(bot_id=bot.id, title="Ask Test"))

        # 核实死代码字段 `_pending_futures` 已被移除
        ask_port = InboxServiceAskPort(cp.inbox_service)
        assert not hasattr(ask_port, "_pending_futures")

        # 1. 通过真实 internal_bridge_app 端到端测试 POST /internal/v1/ask (wait=True)
        run_ask = await cp.run_repo.create(
            session_id=sess.id,
            bot_id=bot.id,
            harness_id="native",
            trigger_kind="user",
            status="running",
        )
        issued = cp.token_registry.issue(run_id=run_ask.id, session_id=sess.id, bot_id=bot.id)
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=cp.internal_bridge_app),
            base_url="http://internal.test",
            headers={"Authorization": f"Bearer {issued.token}"},
        ) as internal_client:
            ask_task = asyncio.create_task(
                internal_client.post(
                    "/internal/v1/ask",
                    json={
                        "question": "Pick deployment strategy",
                        "options": ["Blue-Green", "Canary"],
                        "recommended": "Blue-Green",
                        "wait": True,
                        "timeout_seconds": 5.0,
                    },
                )
            )
            pending_choice = await _wait_for_pending_inbox_item(cp, kind="choice")
            assert cp.inbox_service.has_active_waiter(pending_choice.id) is True

            resolved = await cp.inbox_service.resolve(
                pending_choice.id,
                {"kind": "choice", "decision": "selected", "selected_option_ids": ["opt_2"], "note": "choose B"},
            )
            assert resolved.resumed_via == "inline"

            resp = await asyncio.wait_for(ask_task, timeout=2.0)
            assert resp.status_code == 200
            body = resp.json()
            assert body["status"] == "resolved"
            assert body["approved"] is True
            assert body["choice"] == "Canary"
            assert body["note"] == "choose B"

            # 2. 非阻塞 wait=False 不残留内存 waiter，后续决议正常走冷路径 durable_resume
            resp_async = await internal_client.post(
                "/internal/v1/ask",
                json={
                    "question": "Non-blocking question",
                    "options": ["Yes", "No"],
                    "wait": False,
                },
            )
            assert resp_async.status_code == 200
            async_item_id = resp_async.json()["inbox_item_id"]
            assert resp_async.json()["status"] == "pending"
            assert cp.inbox_service.has_active_waiter(async_item_id) is False
            cold_res = await cp.inbox_service.resolve(
                async_item_id,
                {"kind": "choice", "decision": "selected", "selected_option_ids": ["opt_1"]},
            )
            assert cold_res.resumed_via == "durable_resume"

        # 3. 直接测试 InboxServiceAskPort 超时与停机取消（秒级响应，无 50ms 轮询阻塞）
        created_timeout = await ask_port.create_choice_item(
            session_id=sess.id,
            bot_id=bot.id,
            run_id=run_ask.id,
            question="Timeout test",
            options=("A", "B"),
        )
        res_timeout = await ask_port.wait_for_resolution(created_timeout.inbox_item_id, timeout_seconds=0.05)
        assert res_timeout.status == "timeout"
        assert res_timeout.approved is False
        assert cp.inbox_service.has_active_waiter(created_timeout.inbox_item_id) is False

        created_shutdown = await ask_port.create_choice_item(
            session_id=sess.id,
            bot_id=bot.id,
            run_id=run_ask.id,
            question="Shutdown test",
            options=("A", "B"),
        )
        wait_shutdown_task = asyncio.create_task(
            ask_port.wait_for_resolution(created_shutdown.inbox_item_id, timeout_seconds=10.0)
        )
        await asyncio.sleep(0)
        cp.inbox_service.close()
        res_shutdown = await asyncio.wait_for(wait_shutdown_task, timeout=1.0)
        assert res_shutdown.status == "cancelled"
        assert res_shutdown.approved is False
    finally:
        await client.aclose()
        await cp.close()


async def test_ws_stream_ticket_single_use_and_bearer_auth_on_control_plane_terminals(tmp_path: Path) -> None:
    """回归缺陷 3：`bind_control_plane_state` 绑定 `ws_token_verifier`，验证一次性票据与 Bearer 通道。"""
    cp, client, app = await _make_control_plane(tmp_path)
    try:
        repo_dir = tmp_path / "pty-repo"
        repo_dir.mkdir()
        await cp.git_service.register_project(root_path=str(repo_dir), name="pty-repo")
        boot_resp = await client.get("/v1/bootstrap")
        assert boot_resp.status_code == 200
        wid = boot_resp.json()["projects"][0]["worktrees"][0]["id"]

        create_term = await client.post(f"/v1/worktrees/{wid}/terminals")
        assert create_term.status_code == 201
        tid = create_term.json()["id"]

        # 1. 签发一次性短票据 -> WS 握手成功
        ticket_resp = await client.post("/v1/auth/stream-ticket")
        assert ticket_resp.status_code == 200
        ticket = ticket_resp.json()["ticket"]

        ws_ticket = _AsgiWebSocketClient(app, f"/v1/terminals/{tid}/ws", query_string=f"ticket={ticket}")
        first_msg = await ws_ticket.connect()
        assert first_msg["type"] == "websocket.accept"
        await ws_ticket.disconnect()

        # 2. 二次复用同一短票据必须被 4401 拒绝
        ws_reuse = _AsgiWebSocketClient(app, f"/v1/terminals/{tid}/ws", query_string=f"ticket={ticket}")
        reuse_msg = await ws_reuse.connect()
        assert reuse_msg["type"] == "websocket.close"
        assert reuse_msg["code"] == WS_CLOSE_UNAUTHORIZED
        await ws_reuse.disconnect()

        # 3. 无效票据被 4401 拒绝
        ws_invalid = _AsgiWebSocketClient(app, f"/v1/terminals/{tid}/ws", query_string="ticket=stk_invalid_token")
        invalid_msg = await ws_invalid.connect()
        assert invalid_msg["type"] == "websocket.close"
        assert invalid_msg["code"] == WS_CLOSE_UNAUTHORIZED
        await ws_invalid.disconnect()

        # 4. 长期 Bearer Token 通道仍然兼容
        ws_bearer = _AsgiWebSocketClient(
            app,
            f"/v1/terminals/{tid}/ws",
            headers={"Authorization": f"Bearer {_TEST_TOKEN}"},
        )
        bearer_msg = await ws_bearer.connect()
        assert bearer_msg["type"] == "websocket.accept"
        await ws_bearer.disconnect()

        # 5. Host Bridge WS 同样支持一次性短票据且二次复用返回 4401
        host_ticket_resp = await client.post("/v1/auth/stream-ticket")
        assert host_ticket_resp.status_code == 200
        host_ticket = host_ticket_resp.json()["ticket"]

        ws_host_ok = _AsgiWebSocketClient(app, "/v1/hosts/bridge", query_string=f"ticket={host_ticket}")
        host_ok_msg = await ws_host_ok.connect()
        assert host_ok_msg["type"] == "websocket.accept"
        await ws_host_ok.disconnect()

        ws_host_reuse = _AsgiWebSocketClient(app, "/v1/hosts/bridge", query_string=f"ticket={host_ticket}")
        host_reuse_msg = await ws_host_reuse.connect()
        assert host_reuse_msg["type"] == "websocket.close"
        assert host_reuse_msg["code"] == WS_CLOSE_UNAUTHORIZED
        await ws_host_reuse.disconnect()
    finally:
        await client.aclose()
        await cp.close()


def _parse_sse_blocks(decoded: str) -> list[tuple[str, dict[str, JsonValue]]]:
    parsed: list[tuple[str, dict[str, JsonValue]]] = []
    for block in decoded.split("\n\n"):
        event_name = ""
        data_raw = ""
        for line in block.splitlines():
            if line.startswith("event:"):
                event_name = line.removeprefix("event:").strip()
            elif line.startswith("data:"):
                data_raw = line.removeprefix("data:").strip()
        if data_raw:
            parsed.append((event_name, json.loads(data_raw)))
    return parsed


async def _stream_global_events_until(
    app: FastAPI,
    *,
    after: int,
    expected_frames: int,
    timeout: float = 3.0,
) -> list[tuple[str, dict[str, JsonValue]]]:
    """实时订阅 `GET /v1/events/stream?after=<after>` 并解析收到的 `(event_name, json_data)` 列表。"""
    chunks: list[bytes] = []
    done = asyncio.Event()
    data_count = 0

    async def _receive() -> MutableMapping[str, Any]:
        await done.wait()
        return {"type": "http.disconnect"}

    async def _send(message: MutableMapping[str, Any]) -> None:
        nonlocal data_count
        msg_type = message.get("type")
        if msg_type == "http.response.start":
            if int(message.get("status", 0)) >= 400:
                done.set()
            return
        if msg_type != "http.response.body":
            return
        body = message.get("body", b"")
        if isinstance(body, bytes) and body:
            chunks.append(body)
            data_count += body.count(b"data:")
            if data_count >= expected_frames:
                done.set()

    scope: MutableMapping[str, Any] = {
        "type": "http",
        "asgi": {"version": "3.0"},
        "http_version": "1.1",
        "method": "GET",
        "scheme": "http",
        "path": "/v1/events/stream",
        "raw_path": b"/v1/events/stream",
        "query_string": f"after={after}".encode(),
        "headers": [(b"authorization", f"Bearer {_TEST_TOKEN}".encode())],
        "client": ("127.0.0.1", 12345),
        "server": ("testserver", 80),
    }
    await asyncio.wait_for(app(scope, _receive, _send), timeout=timeout)
    return _parse_sse_blocks(b"".join(chunks).decode("utf-8"))


async def test_events_stream_after_restart_aligns_with_bootstrap_without_cursor_ahead_or_duplicates(
    tmp_path: Path,
) -> None:
    """回归缺陷 4：重启后 `bootstrap.latest_change_seq` 与总线对齐，零 `cursor_ahead` 且无双发。"""
    # 首轮启动：写入多个实体，推进 SQLite change_events.seq > 0
    cp1, client1, _ = await _make_control_plane(tmp_path)
    try:
        bot1 = await cp1.bot_registry.create(CreateBotInput(handle="seq-bot-1", display_name="Seq Bot 1"))
        await cp1.session_manager.create_session(SessionCreateRequest(bot_id=bot1.id, title="Round 1"))
        seq_after_round1 = await ChangeEventRepository(cp1.db).latest_seq()
        assert seq_after_round1 >= 2
    finally:
        await client1.aclose()
        await cp1.close()

    # 重启 ControlPlaneV2
    cp2, client2, app2 = await _make_control_plane(tmp_path)
    try:
        boot = await client2.get("/v1/bootstrap")
        assert boot.status_code == 200
        boot_seq = boot.json()["latest_change_seq"]
        assert boot_seq == seq_after_round1
        assert cp2.realtime_hub.global_bus.latest_seq == boot_seq

        # 携 after=boot_seq 订阅 /v1/events/stream，期间写入 1 条 settings 更新
        stream_task = asyncio.create_task(_stream_global_events_until(app2, after=boot_seq, expected_frames=1))
        await asyncio.sleep(0.05)

        settings_r0 = await client2.get("/v1/settings")
        rev = settings_r0.json()["revision"]
        patch_resp = await client2.patch(
            "/v1/settings",
            json={"expected_revision": rev, "keep_awake": True},
        )
        assert patch_resp.status_code == 200

        frames = await asyncio.wait_for(stream_task, timeout=3.0)
        assert len(frames) == 1
        event_name, payload = frames[0]
        assert event_name != "resync_required"
        assert payload["entity"] == "settings"
        assert payload["seq"] == boot_seq + 1

        # 再写入 1 个 Bot（既有 uow.track 又有 BotRegistry.publish_global），验证不双发且序号严格对齐 change_events
        sub = cp2.realtime_hub.subscribe_global(last_event_id=boot_seq + 1)
        try:
            bot2 = await cp2.bot_registry.create(CreateBotInput(handle="seq-bot-2", display_name="Seq Bot 2"))
            await asyncio.sleep(0.05)
            received_bot_events: list[int] = []
            while True:
                try:
                    item = await asyncio.wait_for(sub.next_item(), timeout=0.05)
                except TimeoutError:
                    break
                if item is None or item.event == "resync_required":
                    pytest.fail(f"Unexpected stream item: {item}")
                if item.entity == "bot" and item.entity_id == bot2.id:
                    received_bot_events.append(item.seq)
            assert len(received_bot_events) == 1
        finally:
            sub.close()

        # 验证 /v1/events/changes 与 GlobalEventBus.latest_seq 完全对齐
        changes = await client2.get("/v1/events/changes", params={"after": boot_seq})
        assert changes.status_code == 200
        changes_body = changes.json()
        assert changes_body["latest_seq"] == cp2.realtime_hub.global_bus.latest_seq
        assert changes_body["items"][0]["seq"] == boot_seq + 1
    finally:
        await client2.aclose()
        await cp2.close()
