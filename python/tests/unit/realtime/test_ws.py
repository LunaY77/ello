"""通道三 WebSocket 管理器、常时鉴权、心跳超时、排空与 JSON-RPC 2.0 关联器单元测试。"""

from __future__ import annotations

import asyncio
import json

import pytest
from pydantic import JsonValue
from starlette.types import Message, Scope
from starlette.websockets import WebSocket

from ello.realtime import (
    JSONRPC_INTERNAL_ERROR,
    JSONRPC_INVALID_PARAMS,
    JSONRPC_METHOD_NOT_FOUND,
    WS_CLOSE_GOING_AWAY,
    WS_CLOSE_IDLE_TIMEOUT,
    WS_CLOSE_TOO_MANY_CONNECTIONS,
    WS_CLOSE_UNAUTHORIZED,
    ConstantTimeTokenVerifier,
    JsonRpcCallError,
    JsonRpcCorrelator,
    JsonRpcErrorObject,
    JsonRpcParams,
    JsonRpcResponse,
    WebSocketAuthError,
    WebSocketCapacityError,
    WebSocketConfig,
    WebSocketDrainingError,
    WebSocketManager,
    WebSocketTransport,
    extract_ws_token,
    verify_ws_token,
)
from ello_agent.errors import SessionNotFoundError
from tests.unit.realtime._fakes import FakeWebSocketTransport


class _FakeClock:
    def __init__(self, initial: float = 100.0) -> None:
        self.now = initial

    def __call__(self) -> float:
        return self.now

    def advance(self, seconds: float) -> None:
        self.now += seconds


def test_constant_time_token_verification_and_extraction() -> None:
    """验证常时令牌比较、多候选令牌支持与 Header/Query 凭据提取。"""
    expected_val = "cred_" + "alpha_987654"
    alt_val = "ticket_" + "beta_123456"

    assert verify_ws_token(expected_val, expected_val) is True
    assert verify_ws_token(expected_val.encode(), expected_val) is True
    assert verify_ws_token("wrong_val", expected_val) is False
    assert verify_ws_token("", expected_val) is False
    assert verify_ws_token(None, expected_val) is False
    assert verify_ws_token(expected_val, "") is False

    verifier = ConstantTimeTokenVerifier([expected_val, alt_val])
    assert verifier(expected_val) is True
    assert verifier(alt_val) is True
    assert verifier("other") is False

    assert extract_ws_token({"Authorization": f"Bearer {expected_val}"}) == expected_val
    assert extract_ws_token({"authorization": f"bearer {expected_val}"}) == expected_val
    assert extract_ws_token({}, {"ticket": alt_val}) == alt_val
    assert extract_ws_token({"Authorization": "Basic abc"}, {}) is None


async def test_ws_manager_auth_capacity_and_draining_gates() -> None:
    """验证未授权拒绝(4401)、连接上限拒绝(4429)与排空拒绝(1001)均在 accept 前拦断。"""
    expected_val = "ws_cred_" + "gate_test"
    manager = WebSocketManager(
        config=WebSocketConfig(max_connections=1),
        default_token=expected_val,
    )

    bad_transport = FakeWebSocketTransport()
    wrong_val = "bad_" + "cred"
    with pytest.raises(WebSocketAuthError):
        await manager.accept(bad_transport, channel="host_bridge", presented_token=wrong_val, enable_heartbeat=False)
    assert bad_transport.accepted is False
    assert bad_transport.close_code == WS_CLOSE_UNAUTHORIZED

    ok_transport = FakeWebSocketTransport()
    conn = await manager.accept(
        ok_transport,
        channel="terminal",
        presented_token=expected_val,
        metadata={"terminal_id": "term_1"},
        enable_heartbeat=False,
    )
    assert ok_transport.accepted is True
    assert manager.active_count == 1
    assert manager.get_connection(conn.connection_id) is conn
    assert len(manager.list_connections(channel="terminal")) == 1
    assert len(manager.list_connections(channel="host_bridge")) == 0

    # 超出容量上限 -> 4429
    over_transport = FakeWebSocketTransport()
    with pytest.raises(WebSocketCapacityError):
        await manager.accept(over_transport, channel="terminal", presented_token=expected_val, enable_heartbeat=False)
    assert over_transport.accepted is False
    assert over_transport.close_code == WS_CLOSE_TOO_MANY_CONNECTIONS

    # 排空后关闭已有连接并拒绝新连接 -> 1001
    await manager.drain()
    assert manager.is_draining is True
    assert manager.active_count == 0
    assert ok_transport.close_code == WS_CLOSE_GOING_AWAY

    late_transport = FakeWebSocketTransport()
    with pytest.raises(WebSocketDrainingError):
        await manager.accept(late_transport, channel="terminal", presented_token=expected_val, enable_heartbeat=False)
    assert late_transport.accepted is False
    assert late_transport.close_code == WS_CLOSE_GOING_AWAY


async def test_ws_heartbeat_ping_pong_and_idle_timeout_deterministic() -> None:
    """通过注入伪单调时钟确定性验证 ping 发送、pong 保活、pong 超时与空闲超时(4408)。"""
    clock = _FakeClock(1000.0)
    expected_val = "ws_cred_" + "hb_test"
    manager = WebSocketManager(
        config=WebSocketConfig(ping_interval=10.0, pong_timeout=5.0, idle_timeout=30.0),
        default_token=expected_val,
        monotonic_clock=clock,
    )

    transport = FakeWebSocketTransport()
    conn = await manager.accept(
        transport,
        channel="host_bridge",
        presented_token=expected_val,
        enable_heartbeat=False,
    )

    # 10s 后触发 ping
    clock.advance(10.0)
    assert await manager.check_heartbeats() == 0
    assert len(transport.sent_text) == 1
    assert json.loads(transport.sent_text[0])["type"] == "ping"
    assert conn.awaiting_pong_since == 1010.0

    # 收到对端 pong -> 清除等待标记并刷新活跃时间
    clock.advance(3.0)
    assert await conn.handle_control_text(json.dumps({"type": "pong"})) is True
    assert conn.awaiting_pong_since is None
    assert conn.last_activity_at == 1013.0

    # 收到对端 ping -> 自动回发 pong
    assert await conn.handle_control_text(json.dumps({"type": "ping"})) is True
    assert json.loads(transport.sent_text[-1]) == {"type": "pong"}

    # 非控制帧（如 PTY resize）返回 False 交由上层业务消费
    assert await conn.handle_control_text(json.dumps({"type": "resize", "cols": 120, "rows": 36})) is False

    # 再次发出 ping 后若 5s 内无 pong -> 触发 4408 关闭
    clock.advance(10.0)
    assert await manager.check_heartbeats() == 0
    assert conn.awaiting_pong_since == 1023.0

    clock.advance(5.0)
    assert await manager.check_heartbeats() == 1
    assert conn.is_closed is True
    assert transport.close_code == WS_CLOSE_IDLE_TIMEOUT
    assert manager.active_count == 0

    # 另建一条连接测试纯空闲超时（不经过 pong 超时）
    idle_transport = FakeWebSocketTransport()
    idle_conn = await manager.accept(
        idle_transport,
        channel="terminal",
        presented_token=expected_val,
        enable_heartbeat=False,
    )
    clock.advance(31.0)
    assert await manager.check_heartbeats() == 1
    assert idle_conn.is_closed is True
    assert idle_transport.close_code == WS_CLOSE_IDLE_TIMEOUT
    await manager.close()


async def test_ws_jsonrpc_correlator_concurrent_errors_timeout_and_inbound_dispatch() -> None:
    """验证 JSON-RPC 2.0 并发乱序关联、错误透传、超时清理、入站方法分发与断连唤醒。"""
    expected_val = "ws_cred_" + "rpc_test"
    manager = WebSocketManager(
        config=WebSocketConfig(max_pending_rpc=2),
        default_token=expected_val,
    )
    transport = FakeWebSocketTransport()
    conn = await manager.accept(
        transport,
        channel="host_bridge",
        presented_token=expected_val,
        enable_heartbeat=False,
    )

    # 1. 并发发起 2 个 RPC，对端乱序回复（含合法 result=None）
    task_a = asyncio.create_task(conn.rpc_call("browser.goto", {"url": "http://localhost:5173"}, timeout=2.0))
    task_b = asyncio.create_task(conn.rpc_call("browser.focus", None, timeout=2.0))
    await asyncio.sleep(0)

    assert conn.correlator.pending_count == 2
    req_a = json.loads(transport.sent_text[0])
    req_b = json.loads(transport.sent_text[1])

    # 超出 max_pending_rpc 立即拒绝
    with pytest.raises(JsonRpcCallError) as cap_err:
        await conn.rpc_call("browser.extra", None, timeout=1.0)
    assert cap_err.value.rpc_code == JSONRPC_INTERNAL_ERROR

    # 先回 b (result=None)，再回 a (dict)
    assert await conn.handle_control_text(json.dumps({"jsonrpc": "2.0", "id": req_b["id"], "result": None})) is True
    assert await conn.handle_control_text(json.dumps({"jsonrpc": "2.0", "id": req_a["id"], "result": {"ok": True}}))

    assert await task_b is None
    assert await task_a == {"ok": True}
    assert conn.correlator.pending_count == 0

    # 2. 对端返回错误对象 -> JsonRpcCallError
    err_task = asyncio.create_task(conn.rpc_call("computer.act", {"op": "click"}, timeout=2.0))
    await asyncio.sleep(0)
    req_err = json.loads(transport.sent_text[-1])
    await conn.handle_control_text(
        json.dumps(
            {
                "jsonrpc": "2.0",
                "id": req_err["id"],
                "error": {"code": -32001, "message": "desktop_host_unavailable", "data": {"retryable": False}},
            }
        )
    )
    with pytest.raises(JsonRpcCallError) as rpc_exc:
        await err_task
    assert rpc_exc.value.rpc_code == -32001
    assert rpc_exc.value.rpc_message == "desktop_host_unavailable"
    assert rpc_exc.value.data == {"retryable": False}

    # 3. 超时自动清理挂起 Future，零泄漏
    with pytest.raises(TimeoutError):
        await conn.rpc_call("slow.op", None, timeout=0.02)
    assert conn.correlator.pending_count == 0

    # 4. 入站 JSON-RPC 请求与通知分发
    notified: list[JsonRpcParams] = []

    async def _echo(params: JsonRpcParams) -> dict[str, JsonValue]:
        if not isinstance(params, dict):
            raise TypeError("dict params required")
        return {"echo": params}

    async def _fail_ello(_params: JsonRpcParams) -> None:
        raise SessionNotFoundError("Missing session")

    async def _on_notify(params: JsonRpcParams) -> None:
        notified.append(params)

    conn.correlator.register_handler("host.echo", _echo)
    conn.correlator.register_handler("host.missing", _fail_ello)
    conn.correlator.register_handler("host.heartbeat", _on_notify)

    await conn.handle_control_text(json.dumps({"jsonrpc": "2.0", "id": 10, "method": "host.echo", "params": {"a": 1}}))
    assert json.loads(transport.sent_text[-1]) == {"jsonrpc": "2.0", "id": 10, "result": {"echo": {"a": 1}}}

    await conn.handle_control_text(json.dumps({"jsonrpc": "2.0", "id": 11, "method": "host.echo", "params": [1, 2]}))
    assert json.loads(transport.sent_text[-1])["error"]["code"] == JSONRPC_INVALID_PARAMS

    await conn.handle_control_text(json.dumps({"jsonrpc": "2.0", "id": 12, "method": "host.unknown"}))
    assert json.loads(transport.sent_text[-1])["error"]["code"] == JSONRPC_METHOD_NOT_FOUND

    await conn.handle_control_text(json.dumps({"jsonrpc": "2.0", "id": 13, "method": "host.missing"}))
    ello_resp = json.loads(transport.sent_text[-1])
    assert ello_resp["error"]["code"] == JSONRPC_INTERNAL_ERROR
    assert ello_resp["error"]["data"] == {"error_code": "B2001"}

    sent_before_notify = len(transport.sent_text)
    await conn.handle_control_text(json.dumps({"jsonrpc": "2.0", "method": "host.heartbeat", "params": {"cpu": 0.2}}))
    assert len(transport.sent_text) == sent_before_notify
    assert notified == [{"cpu": 0.2}]

    # 5. 二进制帧收发与断连取消在途 RPC
    await conn.send_bytes(b"\x1b[32mhello\x1b[0m")
    assert transport.sent_bytes == [b"\x1b[32mhello\x1b[0m"]
    transport.push_bytes(b"ls -la\n")
    assert await conn.receive_bytes() == b"ls -la\n"

    in_flight = asyncio.create_task(conn.rpc_call("browser.wait", None, timeout=5.0))
    await asyncio.sleep(0)
    await manager.disconnect(conn.connection_id, reason="bye")
    with pytest.raises(JsonRpcCallError, match="bye"):
        await in_flight
    assert conn.correlator.pending_count == 0
    await manager.close()


async def test_ws_manager_graceful_drain_leaves_zero_leaked_tasks() -> None:
    """开启真实心跳后台任务后调用 `drain()`，验证所有心跳任务彻底退出、零任务泄漏。"""
    before_tasks = set(asyncio.all_tasks())
    expected_val = "ws_cred_" + "drain_test"
    manager = WebSocketManager(
        config=WebSocketConfig(ping_interval=10.0, pong_timeout=5.0, idle_timeout=60.0),
        default_token=expected_val,
    )

    transports = [FakeWebSocketTransport(), FakeWebSocketTransport()]
    for tr in transports:
        await manager.accept(tr, channel="terminal", presented_token=expected_val, enable_heartbeat=True)

    assert manager.active_count == 2
    assert manager.heartbeat_task_count == 2

    await manager.drain()
    await asyncio.sleep(0)

    assert manager.active_count == 0
    assert manager.heartbeat_task_count == 0
    assert all(tr.close_code == WS_CLOSE_GOING_AWAY for tr in transports)
    assert set(asyncio.all_tasks()) == before_tasks


async def test_starlette_websocket_protocol_compatibility() -> None:
    """验证真实 Starlette WebSocket 结构兼容 WebSocketTransport 并跑通 ASGI 鉴权与 RPC。"""
    expected_val = "starlette_cred_" + "compat"
    manager = WebSocketManager(default_token=expected_val)

    inbox: asyncio.Queue[Message] = asyncio.Queue()
    outbox: list[Message] = []
    inbox.put_nowait({"type": "websocket.connect"})
    inbox.put_nowait(
        {
            "type": "websocket.receive",
            "text": json.dumps({"jsonrpc": "2.0", "id": "req-1", "method": "host.ping", "params": {"ok": 1}}),
        }
    )

    async def _receive() -> Message:
        return await inbox.get()

    async def _send(message: Message) -> None:
        outbox.append(message)

    scope: Scope = {
        "type": "websocket",
        "asgi": {"version": "3.0"},
        "http_version": "1.1",
        "scheme": "ws",
        "path": "/v1/hosts/bridge",
        "raw_path": b"/v1/hosts/bridge",
        "query_string": f"ticket={expected_val}".encode(),
        "headers": [],
        "client": ("127.0.0.1", 50000),
        "server": ("127.0.0.1", 8000),
        "subprotocols": [],
    }
    websocket = WebSocket(scope, receive=_receive, send=_send)
    transport: WebSocketTransport = websocket
    presented = extract_ws_token(dict(websocket.headers), dict(websocket.query_params))

    conn = await manager.accept(
        transport,
        channel="host_bridge",
        presented_token=presented,
        enable_heartbeat=False,
    )

    async def _ping_host(params: JsonRpcParams) -> dict[str, JsonValue]:
        return {"pong": True, "params": params}

    conn.correlator.register_handler("host.ping", _ping_host)
    text = await conn.receive_text()
    assert await conn.handle_control_text(text) is True
    await manager.disconnect(conn.connection_id)

    assert outbox[0]["type"] == "websocket.accept"
    assert outbox[1]["type"] == "websocket.send"
    assert json.loads(str(outbox[1]["text"])) == {
        "jsonrpc": "2.0",
        "id": "req-1",
        "result": {"pong": True, "params": {"ok": 1}},
    }
    assert outbox[2]["type"] == "websocket.close"

    # 校验 Correlator 独立构造能力与非法 JsonRpcResponse 互斥检查
    correlator = JsonRpcCorrelator(max_pending=4)
    assert correlator.pending_count == 0
    with pytest.raises(ValueError, match="both 'result' and 'error'"):
        JsonRpcResponse(
            id="1",
            result={"ok": True},
            error=JsonRpcErrorObject(code=JSONRPC_INTERNAL_ERROR, message="conflict"),
        )


async def test_ws_async_one_time_ticket_verifier() -> None:
    """验证异步单次票据校验器：首次握手放行，重放同一票据立即拒绝(4401)。"""
    one_time = {"ticket_" + "once_001"}

    async def _consume_ticket(presented: str | None) -> bool:
        await asyncio.sleep(0)
        if presented is not None and presented in one_time:
            one_time.remove(presented)
            return True
        return False

    manager = WebSocketManager(token_verifier=_consume_ticket)
    first_tr = FakeWebSocketTransport()
    conn = await manager.accept(
        first_tr,
        channel="terminal",
        presented_token="ticket_" + "once_001",
        enable_heartbeat=False,
    )
    assert first_tr.accepted is True

    replay_tr = FakeWebSocketTransport()
    with pytest.raises(WebSocketAuthError):
        await manager.accept(
            replay_tr,
            channel="terminal",
            presented_token="ticket_" + "once_001",
            enable_heartbeat=False,
        )
    assert replay_tr.accepted is False
    assert replay_tr.close_code == WS_CLOSE_UNAUTHORIZED

    await manager.disconnect(conn.connection_id)
    await manager.close()
