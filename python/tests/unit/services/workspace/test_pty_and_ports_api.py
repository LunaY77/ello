# pyright: strict
"""FastAPI REST & WebSocket 路由集成测试（Bearer/WS 常时鉴权、422 编码、实时 PTY 双向流与重连回放）。"""

from __future__ import annotations

import asyncio
import contextlib
import json
import os
import sys
from collections.abc import Mapping
from pathlib import Path

import httpx
import pytest
from fastapi import APIRouter, FastAPI
from pydantic import JsonValue, TypeAdapter
from starlette.types import Message, Scope

from ello.api.deps import require_auth
from ello.api.errors import register_exception_handlers
from ello.api.v1.terminals import WS_CLOSE_TERMINAL_NOT_FOUND
from ello.api.v1.terminals import router as default_terminals_router
from ello.core.database import Database
from ello.core.lifespan import LifespanCoordinator
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.ws import (
    WS_CLOSE_GOING_AWAY,
    WS_CLOSE_UNAUTHORIZED,
    WebSocketManager,
)
from ello.services.workspace.ports import PortScanConfig, PortScanner
from ello.services.workspace.pty import PtyConfig, PtyManager
from ello.services.workspace.repository import ProjectRepository, WorktreeRepository
from tests.runtime_helpers import mount_test_runtime


class _AsgiWebSocketClient:
    """在同事件循环内直接驱动 FastAPI ASGI 应用的轻量 WebSocket 测试客户端。"""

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

    async def send_bytes(self, data: bytes) -> None:
        await self._inbox.put({"type": "websocket.receive", "bytes": data})

    async def send_text(self, text: str) -> None:
        await self._inbox.put({"type": "websocket.receive", "text": text})

    async def send_json(self, payload: Mapping[str, JsonValue]) -> None:
        await self.send_text(json.dumps(dict(payload), separators=(",", ":")))

    async def receive(self, *, timeout: float = 5.0) -> Message:
        return await asyncio.wait_for(self._outbox.get(), timeout=timeout)

    async def disconnect(self, code: int = 1000) -> None:
        if not self._disconnected:
            self._disconnected = True
            await self._inbox.put({"type": "websocket.disconnect", "code": code})
        if self._task is not None:
            with contextlib.suppress(asyncio.CancelledError):
                await asyncio.wait_for(self._task, timeout=5.0)


_JSON_DICT_ADAPTER: TypeAdapter[dict[str, JsonValue]] = TypeAdapter(dict[str, JsonValue])


async def _recv_until_replay_done(
    ws: _AsgiWebSocketClient,
    *,
    timeout: float = 5.0,
) -> tuple[bytes, dict[str, JsonValue]]:
    replayed = bytearray()
    deadline = asyncio.get_running_loop().time() + timeout
    while True:
        remaining = deadline - asyncio.get_running_loop().time()
        assert remaining > 0, "Timed out waiting for replay_done"
        msg = await ws.receive(timeout=remaining)
        assert msg["type"] == "websocket.send", f"Unexpected WS frame before replay_done: {msg}"
        raw_bytes = msg.get("bytes")
        if isinstance(raw_bytes, bytes):
            replayed.extend(raw_bytes)
            continue
        raw_text = msg.get("text")
        if isinstance(raw_text, str):
            parsed = _JSON_DICT_ADAPTER.validate_json(raw_text)
            if parsed.get("type") == "replay_done":
                return bytes(replayed), parsed


async def _recv_bytes_until(ws: _AsgiWebSocketClient, needle: bytes, *, timeout: float = 5.0) -> bytes:
    buf = bytearray()
    deadline = asyncio.get_running_loop().time() + timeout
    while True:
        remaining = deadline - asyncio.get_running_loop().time()
        assert remaining > 0, f"Timed out waiting for {needle!r}; got tail={bytes(buf[-300:])!r}"
        msg = await ws.receive(timeout=remaining)
        if msg["type"] == "websocket.send":
            raw_bytes = msg.get("bytes")
            if isinstance(raw_bytes, bytes):
                buf.extend(raw_bytes)
                if needle in buf:
                    return bytes(buf)
        elif msg["type"] == "websocket.close":
            raise AssertionError(f"WebSocket closed early ({msg}) before receiving {needle!r}")


async def _setup_db_with_worktree(tmp_path: Path) -> tuple[Database, WorktreeRepository, str, Path]:
    db = Database(tmp_path / "ello_home")
    await db.init()
    proj_repo = ProjectRepository(db)
    wt_repo = WorktreeRepository(db)

    repo_dir = tmp_path / "workspace_repo"
    (repo_dir / "sub").mkdir(parents=True)

    repo_real = await asyncio.to_thread(os.path.realpath, repo_dir)
    proj = await proj_repo.create(name="demo", root_path=repo_real)
    wt = await wt_repo.create(project_id=proj.id, path=repo_real, branch="main", is_primary=True)
    return db, wt_repo, wt.id, repo_dir


async def test_default_router_enforces_bearer_auth_ws_auth_and_422_jsonable_encoder(tmp_path: Path) -> None:
    db, wt_repo, wid, _repo_dir = await _setup_db_with_worktree(tmp_path)
    hub = RealtimeHub()
    pty_manager = PtyManager(
        worktree_repo=wt_repo,
        config=PtyConfig(default_shell=None if sys.platform == "win32" else "/bin/sh", login_shell=False),
        realtime_hub=hub,
    )
    port_scanner = PortScanner(
        pid_providers=[pty_manager],
        worktree_repo=wt_repo,
        config=PortScanConfig(cache_ttl_sec=5.0),
    )

    api_credential = "bearer_cred_" + "default_router_ok"
    app = FastAPI()
    register_exception_handlers(app)
    v1 = APIRouter(prefix="/v1")
    v1.include_router(default_terminals_router)
    app.include_router(v1)
    mount_test_runtime(
        app,
        token=api_credential.encode("utf-8"),
        pty_manager=pty_manager,
        port_scanner=port_scanner,
        realtime_hub=hub,
    )

    try:
        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as client:
            # 1. 未鉴权与错误令牌一律 401
            assert (await client.get(f"/v1/worktrees/{wid}/terminals")).status_code == 401
            assert (await client.post(f"/v1/worktrees/{wid}/terminals", json={})).status_code == 401
            assert (await client.get(f"/v1/worktrees/{wid}/ports")).status_code == 401
            assert (
                await client.get(
                    f"/v1/worktrees/{wid}/terminals",
                    headers={"Authorization": "Bearer wrong_credential"},
                )
            ).status_code == 401

            auth_headers = {"Authorization": f"Bearer {api_credential}"}

            # 2. 严格 extra="forbid" 与自定义 @field_validator ValueError -> 422（绝不 500）
            resp_extra = await client.post(
                f"/v1/worktrees/{wid}/terminals",
                headers=auth_headers,
                json={"unknown_field": True},
            )
            assert resp_extra.status_code == 422
            assert resp_extra.json()["error"]["code"] == "VALIDATION_ERROR"

            resp_blank_title = await client.post(
                f"/v1/worktrees/{wid}/terminals",
                headers=auth_headers,
                json={"title": "   "},
            )
            assert resp_blank_title.status_code == 422
            assert resp_blank_title.json()["error"]["code"] == "VALIDATION_ERROR"

            # 3. 合法请求可正常创建、列举，并验证无效 signal 触发 ValueError -> 422
            resp_create = await client.post(
                f"/v1/worktrees/{wid}/terminals",
                headers=auth_headers,
                json={"cols": 90, "rows": 26, "title": "main-shell"},
            )
            assert resp_create.status_code == 201
            tid = resp_create.json()["id"]

            resp_bad_sig = await client.post(
                f"/v1/terminals/{tid}/signal",
                headers=auth_headers,
                json={"signal": "SIGNOPE"},
            )
            assert resp_bad_sig.status_code == 422
            assert resp_bad_sig.json()["error"]["code"] == "VALIDATION_ERROR"

            # 4. 越界目录逃逸 -> 403 HARD_BLOCKED_L3；未知资源 -> 404
            resp_escape = await client.post(
                f"/v1/worktrees/{wid}/terminals",
                headers=auth_headers,
                json={"cwd": "../../etc"},
            )
            assert resp_escape.status_code == 403
            assert resp_escape.json()["error"]["code"] == "HARD_BLOCKED_L3"

            resp_missing_wt = await client.get("/v1/worktrees/wt_missing/terminals", headers=auth_headers)
            assert resp_missing_wt.status_code == 404
            assert resp_missing_wt.json()["error"]["code"] == "RESOURCE_NOT_FOUND"

            # 5. 默认路由 WebSocket 鉴权：缺令牌/空票据/错令牌一律 4401（即使 tid 不存在也不泄露）
            ws_no_auth = _AsgiWebSocketClient(app, f"/v1/terminals/{tid}/ws")
            first_no_auth = await ws_no_auth.connect()
            assert first_no_auth["type"] == "websocket.close"
            assert first_no_auth["code"] == WS_CLOSE_UNAUTHORIZED
            await ws_no_auth.disconnect()

            ws_empty = _AsgiWebSocketClient(app, "/v1/terminals/term_missing/ws", query_string="ticket=")
            first_empty = await ws_empty.connect()
            assert first_empty["type"] == "websocket.close"
            assert first_empty["code"] == WS_CLOSE_UNAUTHORIZED
            await ws_empty.disconnect()

            ws_wrong = _AsgiWebSocketClient(
                app,
                f"/v1/terminals/{tid}/ws",
                headers={"Authorization": "Bearer wrong_credential"},
            )
            first_wrong = await ws_wrong.connect()
            assert first_wrong["type"] == "websocket.close"
            assert first_wrong["code"] == WS_CLOSE_UNAUTHORIZED
            await ws_wrong.disconnect()

            # 已鉴权访问不存在的 tid -> 4404
            ws_missing = _AsgiWebSocketClient(app, "/v1/terminals/term_missing/ws", headers=auth_headers)
            first_missing = await ws_missing.connect()
            assert first_missing["type"] == "websocket.close"
            assert first_missing["code"] == WS_CLOSE_TERMINAL_NOT_FOUND
            await ws_missing.disconnect()

            # 已鉴权访问有效 tid -> 正常接受握手并完成 replay_done
            ws_ok = _AsgiWebSocketClient(app, f"/v1/terminals/{tid}/ws", headers=auth_headers)
            accepted = await ws_ok.connect()
            assert accepted["type"] == "websocket.accept"
            _replay, done_frame = await _recv_until_replay_done(ws_ok)
            assert done_frame["terminal_id"] == tid
            await ws_ok.disconnect()

            resp_del = await client.delete(f"/v1/terminals/{tid}", headers=auth_headers)
            assert resp_del.status_code == 200
            assert resp_del.json()["deleted"] is True
    finally:
        await pty_manager.close()
        await hub.close()
        await db.close()


@pytest.mark.skipif(
    sys.platform == "win32",
    reason="POSIX /bin/sh syntax; Windows ConPTY WS E2E covered in test_win32_conpty_and_sandbox.py",
)
async def test_ws_real_pty_end_to_end_streaming_resize_signal_reconnect_and_ports(tmp_path: Path) -> None:
    db, wt_repo, wid, repo_dir = await _setup_db_with_worktree(tmp_path)
    coord = LifespanCoordinator(shutdown_grace_sec=3.0)
    ws_manager = WebSocketManager()
    pty_manager = PtyManager(
        worktree_repo=wt_repo,
        config=PtyConfig(
            default_shell="/bin/sh",
            login_shell=False,
            sighup_grace_sec=0.15,
            sigterm_grace_sec=0.15,
        ),
        lifespan=coord,
    )
    port_scanner = PortScanner(
        pid_providers=[pty_manager],
        worktree_repo=wt_repo,
        config=PortScanConfig(cache_ttl_sec=5.0),
    )

    # 模拟单次消费的短票据验证器，确保握手期间只调用一次（不双调）
    used_tickets: set[str] = set()
    valid_tickets = {"ticket_alpha_1", "ticket_alpha_2"}
    verifier_calls = 0

    def _single_use_ticket_verifier(presented: str | None) -> bool:
        nonlocal verifier_calls
        verifier_calls += 1
        if presented is None or presented not in valid_tickets or presented in used_tickets:
            return False
        used_tickets.add(presented)
        return True

    app = FastAPI()
    register_exception_handlers(app)
    app.dependency_overrides[require_auth] = lambda: None
    mount_test_runtime(
        app,
        pty_manager=pty_manager,
        port_scanner=port_scanner,
        ws_manager=ws_manager,
        ws_token_verifier=_single_use_ticket_verifier,
        ws_enable_heartbeat=False,
    )
    app.include_router(default_terminals_router, prefix="/v1")

    try:
        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as client:
            # 1. 创建 PTY（空 body 默认值也应通过）
            resp = await client.post(f"/v1/worktrees/{wid}/terminals")
            assert resp.status_code == 201
            tid = resp.json()["id"]

            # 2. WS #1 通过单次短票据连接
            ws1 = _AsgiWebSocketClient(app, f"/v1/terminals/{tid}/ws", query_string="ticket=ticket_alpha_1")
            assert (await ws1.connect())["type"] == "websocket.accept"
            assert verifier_calls == 1
            _, done1 = await _recv_until_replay_done(ws1)
            assert done1["status"] == "running"

            # 复发同一单次短票据必须被拒（4401）
            ws_replay_ticket = _AsgiWebSocketClient(
                app, f"/v1/terminals/{tid}/ws", query_string="ticket=ticket_alpha_1"
            )
            assert (await ws_replay_ticket.connect())["code"] == WS_CLOSE_UNAUTHORIZED
            await ws_replay_ticket.disconnect()

            # 3. 双向流：Binary 帧 cd+pwd、JSON resize 帧 + stty size、JSON input 帧 ANSI
            await ws1.send_bytes(b"cd sub && pwd && printf 'WS_%s\\n' CD_OK\n")
            out_cd = await _recv_bytes_until(ws1, b"WS_CD_OK")
            sub_real = await asyncio.to_thread(os.path.realpath, repo_dir / "sub")
            assert sub_real.encode("utf-8") in out_cd

            await ws1.send_json({"type": "resize", "cols": 105, "rows": 33})
            await ws1.send_json({"type": "input", "data": "stty size && printf 'WS_%s\\n' SIZE_OK\n"})
            out_size = await _recv_bytes_until(ws1, b"WS_SIZE_OK")
            assert b"33 105" in out_size

            # 4. 启动 sleep，经 GET /terminals 验证活跃子进程元数据，再经 WS signal 发送 SIGINT 中断
            await ws1.send_text("sleep 30\n")
            deadline = asyncio.get_running_loop().time() + 5.0
            while True:
                list_resp = await client.get(f"/v1/worktrees/{wid}/terminals")
                assert list_resp.status_code == 200
                items = list_resp.json()["items"]
                assert len(items) == 1
                if items[0]["has_active_foreground_process"]:
                    assert items[0]["active_process_count"] >= 1
                    assert items[0]["foreground_process"] is not None
                    break
                assert asyncio.get_running_loop().time() < deadline
                await asyncio.sleep(0.05)

            await ws1.send_json({"type": "signal", "signal": "SIGINT"})
            await ws1.send_text("printf 'WS_%s\\n' AFTER_SIGINT\n")
            await _recv_bytes_until(ws1, b"WS_AFTER_SIGINT")

            # 5. 断开 WS #1，PTY 绝不被销毁；后台继续输出并绑定本地 TCP 监听端口
            await ws1.disconnect()
            assert (await client.get(f"/v1/worktrees/{wid}/terminals")).json()["items"][0]["status"] == "running"

            session = pty_manager.get_session(tid)
            port_file = repo_dir / "ws_port.txt"
            server_script = (
                "import socket, time; "
                "s = socket.socket(socket.AF_INET, socket.SOCK_STREAM); "
                "s.bind(('127.0.0.1', 0)); "
                "s.listen(1); "
                f"open({str(port_file)!r}, 'w').write(str(s.getsockname()[1])); "
                "time.sleep(30)"
            )
            await session.write(f'printf "OFFLINE_%s\\n" BUFFERED_LINE && "{sys.executable}" -c "{server_script}" &\n')

            deadline = asyncio.get_running_loop().time() + 5.0
            while not port_file.exists() or not port_file.read_text(encoding="utf-8").strip().isdigit():
                assert asyncio.get_running_loop().time() < deadline
                await asyncio.sleep(0.03)
            bound_port = int(port_file.read_text(encoding="utf-8").strip())

            # 6. GET /v1/worktrees/{wid}/ports 发现真实监听端口
            ports_resp = await client.get(f"/v1/worktrees/{wid}/ports", params={"refresh": "true"})
            assert ports_resp.status_code == 200
            port_items = ports_resp.json()["items"]
            matched = [p for p in port_items if p["port"] == bound_port]
            assert len(matched) == 1
            assert matched[0]["terminal_id"] == tid
            assert matched[0]["url"] == f"http://127.0.0.1:{bound_port}"

            # 7. WS #2 重连：自动回放断线前后的环形缓冲，且 pwd 仍在 sub 目录
            ws2 = _AsgiWebSocketClient(app, f"/v1/terminals/{tid}/ws", query_string="ticket=ticket_alpha_2")
            assert (await ws2.connect())["type"] == "websocket.accept"
            replayed, _done2 = await _recv_until_replay_done(ws2)
            assert b"OFFLINE_BUFFERED_LINE" in replayed

            await ws2.send_text("pwd && printf 'WS2_%s\\n' LIVE_OK\n")
            live2 = await _recv_bytes_until(ws2, b"WS2_LIVE_OK")
            assert sub_real.encode("utf-8") in live2
            await ws2.disconnect()

            # 8. HTTP resize + DELETE 彻底清理并让端口归零
            resize_resp = await client.post(f"/v1/terminals/{tid}/resize", json={"cols": 120, "rows": 40})
            assert resize_resp.status_code == 200
            assert resize_resp.json()["cols"] == 120
            assert resize_resp.json()["rows"] == 40

            del_resp = await client.delete(f"/v1/terminals/{tid}")
            assert del_resp.status_code == 200
            assert del_resp.json()["terminal"]["status"] == "exited"

            # 删除终端自动失效缓存，再次查询端口为空
            ports_after = await client.get(f"/v1/worktrees/{wid}/ports")
            assert ports_after.status_code == 200
            assert ports_after.json()["items"] == []

            # 9. 服务进入排水态后 HTTP 返 503、WS 返 1001
            await coord.shutdown()
            draining_http = await client.post(f"/v1/worktrees/{wid}/terminals", json={})
            assert draining_http.status_code == 503
            assert draining_http.json()["error"]["code"] == "SERVER_DRAINING"

            ws_drain = _AsgiWebSocketClient(app, f"/v1/terminals/{tid}/ws", query_string="ticket=ticket_alpha_2")
            drain_msg = await ws_drain.connect()
            assert drain_msg["type"] == "websocket.close"
            assert drain_msg["code"] == WS_CLOSE_GOING_AWAY
            await ws_drain.disconnect()
    finally:
        await pty_manager.close()
        await ws_manager.close()
        await db.close()


async def test_ws_router_fails_closed_when_no_auth_configured(tmp_path: Path) -> None:
    db, wt_repo, wid, _repo_dir = await _setup_db_with_worktree(tmp_path)
    pty_manager = PtyManager(
        worktree_repo=wt_repo,
        config=PtyConfig(default_shell=None if sys.platform == "win32" else "/bin/sh", login_shell=False),
    )
    app = FastAPI()
    register_exception_handlers(app)
    mount_test_runtime(app, pty_manager=pty_manager, ws_enable_heartbeat=False)
    # 未配置 token / ws_token / ws_token_verifier -> 必须默认关闭拒绝（4401）
    app.include_router(default_terminals_router, prefix="/v1")
    try:
        snap = await pty_manager.create_terminal(wid, args=None if sys.platform == "win32" else ["-i"])
        ws = _AsgiWebSocketClient(app, f"/v1/terminals/{snap.id}/ws", headers={"Authorization": "Bearer anything"})
        first = await ws.connect()
        assert first["type"] == "websocket.close"
        assert first["code"] == WS_CLOSE_UNAUTHORIZED
        await ws.disconnect()
    finally:
        await pty_manager.close()
        await db.close()


@pytest.mark.skipif(
    sys.platform == "win32",
    reason="POSIX /bin/sh syntax; Windows ConPTY natural exit covered in test_win32_conpty_and_sandbox.py",
)
async def test_ws_natural_exit_control_errors_and_exited_reconnect_replay(tmp_path: Path) -> None:
    db, wt_repo, wid, _repo_dir = await _setup_db_with_worktree(tmp_path)
    ws_manager = WebSocketManager(default_token="ws_exit_" + "cred")
    pty_manager = PtyManager(
        worktree_repo=wt_repo,
        config=PtyConfig(default_shell="/bin/sh", login_shell=True),
    )
    app = FastAPI()
    register_exception_handlers(app)
    app.dependency_overrides[require_auth] = lambda: None
    mount_test_runtime(
        app,
        pty_manager=pty_manager,
        ws_manager=ws_manager,
        ws_enable_heartbeat=False,
    )
    app.include_router(default_terminals_router, prefix="/v1")
    ws_headers = {"Authorization": "Bearer ws_exit_" + "cred"}

    try:
        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as client:
            create_resp = await client.post(f"/v1/worktrees/{wid}/terminals", json={"cols": 80, "rows": 24})
            assert create_resp.status_code == 201
            tid = create_resp.json()["id"]

            ws1 = _AsgiWebSocketClient(app, f"/v1/terminals/{tid}/ws", headers=ws_headers)
            assert (await ws1.connect())["type"] == "websocket.accept"
            await _recv_until_replay_done(ws1)

            # ping/pong 与非法控制帧返回结构化错误且不中断会话
            await ws1.send_json({"type": "ping"})
            await ws1.send_json({"type": "resize", "cols": 0, "rows": 24})
            await ws1.send_json({"type": "signal", "signal": "SIGNOPE"})
            await ws1.send_json({"type": "mystery"})

            seen_types: set[str] = set()
            seen_err_codes: set[str] = set()
            deadline = asyncio.get_running_loop().time() + 5.0
            while len(seen_err_codes) < 3 or "pong" not in seen_types:
                msg = await ws1.receive(timeout=max(0.1, deadline - asyncio.get_running_loop().time()))
                if msg["type"] == "websocket.send" and isinstance(msg.get("text"), str):
                    frame = json.loads(str(msg["text"]))
                    seen_types.add(str(frame.get("type")))
                    if frame.get("type") == "error":
                        seen_err_codes.add(str(frame.get("code")))
            assert seen_err_codes == {"INVALID_RESIZE", "INVALID_SIGNAL", "INVALID_FRAME"}

            # 主动退出 Shell 并校验 WS 收到 exit(code=7)
            await ws1.send_text("printf 'BYE_%s\\n' SEVEN && exit 7\n")
            got_exit_code: int | None = None
            deadline = asyncio.get_running_loop().time() + 5.0
            while got_exit_code is None:
                msg = await ws1.receive(timeout=max(0.1, deadline - asyncio.get_running_loop().time()))
                if msg["type"] == "websocket.send" and isinstance(msg.get("text"), str):
                    frame = json.loads(str(msg["text"]))
                    if frame.get("type") == "exit":
                        got_exit_code = int(frame["code"])
            assert got_exit_code == 7
            await ws1.disconnect()

            # 默认列表隐藏已退出终端，include_exited=true 可见；resize 返 409
            assert (await client.get(f"/v1/worktrees/{wid}/terminals")).json()["items"] == []
            all_items = (await client.get(f"/v1/worktrees/{wid}/terminals", params={"include_exited": "true"})).json()[
                "items"
            ]
            assert len(all_items) == 1
            assert all_items[0]["status"] == "exited"
            assert all_items[0]["exit_code"] == 7

            exited_resize = await client.post(f"/v1/terminals/{tid}/resize", json={"cols": 90, "rows": 30})
            assert exited_resize.status_code == 409
            assert exited_resize.json()["error"]["code"] == "TERMINAL_EXITED"

            # 重连已退出终端：回放最终环形缓冲 + replay_done + exit(code=7)
            ws2 = _AsgiWebSocketClient(app, f"/v1/terminals/{tid}/ws", headers=ws_headers)
            assert (await ws2.connect())["type"] == "websocket.accept"
            replayed, done_frame = await _recv_until_replay_done(ws2)
            assert b"BYE_SEVEN" in replayed
            assert done_frame["status"] == "exited"
            exit_msg = await ws2.receive()
            assert exit_msg["type"] == "websocket.send"
            assert json.loads(str(exit_msg["text"])) == {"type": "exit", "code": 7}
            await ws2.disconnect()
    finally:
        await pty_manager.close()
        await ws_manager.close()
        await db.close()


async def _recv_process_frame(
    ws: _AsgiWebSocketClient,
    *,
    expected_active: bool,
    timeout: float = 5.0,
) -> dict[str, JsonValue]:
    deadline = asyncio.get_running_loop().time() + timeout
    while True:
        remaining = deadline - asyncio.get_running_loop().time()
        assert remaining > 0, f"Timed out waiting for process frame active={expected_active}"
        msg = await ws.receive(timeout=remaining)
        if msg["type"] == "websocket.send" and isinstance(msg.get("text"), str):
            frame = _JSON_DICT_ADAPTER.validate_json(str(msg["text"]))
            if frame.get("type") == "process" and frame.get("active") is expected_active:
                return frame
        elif msg["type"] == "websocket.close":
            raise AssertionError(f"WebSocket closed early while waiting for process active={expected_active}")


@pytest.mark.skipif(
    sys.platform == "win32",
    reason="POSIX /bin/sh syntax; Windows ConPTY process frame covered in test_win32_conpty_and_sandbox.py",
)
async def test_ws_emits_process_frames_when_foreground_command_runs_and_stops(tmp_path: Path) -> None:
    """回归 P1-2：PTY WS 连接后先下发 `process(active=false)`，运行前台命令后下发 `active=true`，中断后恢复 `false`。"""
    db, wt_repo, wid, _repo_dir = await _setup_db_with_worktree(tmp_path)
    ws_manager = WebSocketManager(default_token="ws_proc_" + "cred")
    pty_manager = PtyManager(
        worktree_repo=wt_repo,
        config=PtyConfig(default_shell="/bin/sh", login_shell=False),
    )
    app = FastAPI()
    register_exception_handlers(app)
    app.dependency_overrides[require_auth] = lambda: None
    mount_test_runtime(
        app,
        token="ws_proc_" + "cred",
        pty_manager=pty_manager,
        ws_manager=ws_manager,
        ws_enable_heartbeat=False,
    )
    app.include_router(default_terminals_router, prefix="/v1")
    ws_headers = {"Authorization": "Bearer ws_proc_" + "cred"}

    try:
        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as client:
            resp = await client.post(f"/v1/worktrees/{wid}/terminals", json={"cols": 80, "rows": 24})
            assert resp.status_code == 201
            tid = resp.json()["id"]

            ws = _AsgiWebSocketClient(app, f"/v1/terminals/{tid}/ws", headers=ws_headers)
            assert (await ws.connect())["type"] == "websocket.accept"
            await _recv_until_replay_done(ws)

            # 1. 空闲 Shell 初始帧为 active=False
            idle_frame = await _recv_process_frame(ws, expected_active=False)
            assert idle_frame == {"type": "process", "active": False}

            # 2. 运行前台长驻命令 sleep 30 -> WS 自动推送 active=True 且携带命令 label
            await ws.send_text("sleep 30\n")
            busy_frame = await _recv_process_frame(ws, expected_active=True)
            assert busy_frame["active"] is True
            assert isinstance(busy_frame.get("label"), str) and "sleep" in str(busy_frame["label"])

            # 3. SIGINT 中断前台命令 -> WS 自动回落为 active=False
            await ws.send_json({"type": "signal", "signal": "SIGINT"})
            recovered_frame = await _recv_process_frame(ws, expected_active=False)
            assert recovered_frame == {"type": "process", "active": False}

            await ws.disconnect()
    finally:
        await pty_manager.close()
        await ws_manager.close()
        await db.close()
