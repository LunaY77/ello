"""经真实 Unix socket 的传输层行为：握手、多个 Client、关闭、慢连接与死连接、帧上限、非法帧。"""

import asyncio
import json
import os
import stat
from typing import Any

import pytest
from pydantic_ai.messages import ModelMessage
from pydantic_ai.models.function import AgentInfo
from websockets.asyncio.client import unix_connect

from ello_server.protocol import MAX_INBOUND_FRAME
from tests.integration.transport.conftest import Served
from tests.protocol_client import ProtocolClient, RpcError
from tests.unit.protocol.conftest import Models


def run_ended(event: dict[str, Any]) -> bool:
    body = event["body"]
    return body["type"] == "record" and body["record"]["kind"] == "run.ended"


async def create(client: ProtocolClient, served: Served) -> str:
    return (await client.request("session.create", {"cwd": str(served.rig.workdir)}))["session_id"]


async def test_handshake_over_the_socket_and_its_permissions(served: Served) -> None:
    umask = os.umask(0o022)
    os.umask(umask)
    client = await served.client()
    assert client.handshake_result is not None and client.handshake_result["daemon_id"] == "daemon-1"
    assert stat.S_IMODE(served.socket.stat().st_mode) == 0o600
    assert os.umask(umask) == umask  # listen_unix 不修改 umask
    await client.close()


async def test_two_clients_see_the_same_events_and_one_leaving_does_not_matter(served: Served) -> None:
    first, second, leaver = await served.client(), await served.client(), await served.client()
    session_id = await create(first, served)
    for client in (second, leaver):
        await client.request("session.subscribe", {"session_id": session_id})
    await leaver.close()
    await first.request("session.input", {"session_id": session_id, "input_id": "a", "content": "hi"})
    one = await first.events(session_id, until=run_ended)
    two = await second.events(session_id, until=run_ended)
    assert [e for e in one if e["revision"] >= two[0]["revision"]] == two
    assert one[-1]["body"]["record"]["data"]["status"] == "completed"
    await first.close()
    await second.close()


async def test_create_response_precedes_the_first_event(served: Served) -> None:
    client = await served.client()
    session_id = await create(client, served)
    assert client.notifications == [] or client.notifications[0]["params"]["session_id"] == session_id
    await client.close()


async def test_aclose_sends_1001_after_pending_frames_and_is_idempotent(served: Served) -> None:
    client = await served.client()
    await served.transport.aclose()
    assert await client.wait_closed() == 1001
    await served.transport.aclose()
    with pytest.raises(OSError):
        await ProtocolClient.unix(served.socket)


async def test_slow_reader_overflows_its_subscription_and_stays_connected(
    served: Served, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr("ello_server.engine.subscription.SUBSCRIPTION_BUFFER", 8)
    writer, slow = await served.client(), await served.client()
    session_id = await create(writer, served)
    await slow.request("session.subscribe", {"session_id": session_id})
    slow.pause_reading()
    # 先用大的记录事件塞满内核缓冲与发送缓冲，转发 task 卡在 send，之后的事件留在 Subscription 中。
    command = "python3 -c \"print('y' * 29000)\""
    for _ in range(30):
        await writer.request("shell.run", {"session_id": session_id, "command": command})
    for i in range(12):
        await writer.request("session.update", {"session_id": session_id, "title": f"t{i}"})
    slow.resume_reading()
    notice = await slow.notification("session.unsubscribed", timeout=10)
    assert notice == {"session_id": session_id, "reason": "overflow"}
    snapshot = await slow.request("session.subscribe", {"session_id": session_id})
    assert snapshot["params"]["title"] == "t11"
    await writer.close()
    await slow.close()


async def test_a_reader_that_stops_is_aborted_after_the_write_timeout(serve: Any) -> None:
    async with serve(write_timeout=0.5, close_timeout=0.5) as served:
        writer, stuck = await served.client(), await served.client()
        session_id = await create(writer, served)
        await stuck.request("session.subscribe", {"session_id": session_id})
        stuck.pause_reading()
        output = "python3 -c \"print('y' * 29000)\""
        for _ in range(80):
            await writer.request("shell.run", {"session_id": session_id, "command": output})
            if stuck._reader.done():  # pyright: ignore[reportPrivateUsage]
                break
        stuck.resume_reading()
        assert await stuck.wait_closed(timeout=5) is None
        assert (await writer.request("server.info"))["sessions"]
        await writer.close()


async def test_inbound_frame_limit(served: Served) -> None:
    client = await served.client()
    session_id = await create(client, served)
    template = {
        "jsonrpc": "2.0",
        "id": 99,
        "method": "session.input",
        "params": {"session_id": session_id, "input_id": "big", "content": ""},
    }
    overhead = len(json.dumps(template).encode())
    exact = {**template, "params": {**template["params"], "content": "a" * (MAX_INBOUND_FRAME - overhead)}}
    frame = json.dumps(exact)
    assert len(frame.encode()) == MAX_INBOUND_FRAME
    await client.send_raw(frame)
    await asyncio.sleep(0.5)
    assert client._ws.close_code is None  # pyright: ignore[reportPrivateUsage]
    await client.send_raw(frame[:-2] + 'a"}}')
    assert await client.wait_closed() == 1009


async def test_binary_frames_close_with_1003_and_bad_json_keeps_the_connection(served: Served) -> None:
    client = await served.client()
    await client.send_raw("not json")
    with pytest.raises(RpcError):
        await client.request("session.nope")
    await client.send_raw(b"\x00\x01")
    assert await client.wait_closed() == 1003


async def test_handshake_failures_close_with_1008(served: Served) -> None:
    client = await served.client(handshake=False)
    with pytest.raises(RpcError) as raised:
        await client.request("handshake", {"protocol_version": 2})
    assert raised.value.code == "A0010"
    assert await client.wait_closed() == 1008
    early = await served.client(handshake=False)
    with pytest.raises(RpcError) as raised:
        await early.request("session.list")
    assert raised.value.code == "A0005" and await early.wait_closed() == 1008


async def test_a_failing_protocol_connection_closes_only_itself(
    served: Served, monkeypatch: pytest.MonkeyPatch
) -> None:
    healthy = await served.client()
    original = served.rig.server.connect
    closed: list[bool] = []

    def broken(peer: Any) -> Any:
        connection = original(peer)

        async def receive(frame: str) -> None:
            raise RuntimeError("protocol bug")

        async def aclose() -> None:
            closed.append(True)

        connection.receive = receive  # type: ignore[method-assign]
        connection.aclose = aclose  # type: ignore[method-assign]
        return connection

    monkeypatch.setattr(served.rig.server, "connect", broken)
    victim = await served.client(handshake=False)
    await victim.send_raw("{}")
    assert await victim.wait_closed() == 1011
    for _ in range(100):  # Server 侧的 finally 在 Client 看到关闭之后运行
        if closed:
            break
        await asyncio.sleep(0.01)
    assert closed == [True]
    assert (await healthy.request("server.info"))["default_agent"] == "test"
    await healthy.close()


async def test_listen_unix_on_an_existing_path_fails(served: Served) -> None:
    with pytest.raises(OSError):
        await served.transport.listen_unix(served.socket)


async def test_input_sent_just_before_closing_is_still_delivered(served: Served, models: Models) -> None:
    seen: list[str] = []

    async def reply(messages: list[ModelMessage], info: AgentInfo) -> Any:
        seen.append("called")
        yield "ok"

    models.reply = reply  # type: ignore[assignment]
    client = await served.client()
    session_id = await create(client, served)
    await client.send_raw(
        json.dumps(
            {
                "jsonrpc": "2.0",
                "id": 77,
                "method": "session.input",
                "params": {"session_id": session_id, "input_id": "last", "content": "go"},
            }
        )
    )
    await client.close()
    for _ in range(100):
        if seen:
            break
        await asyncio.sleep(0.05)
    assert seen


async def test_unix_connect_without_the_server(short_dir: Any) -> None:
    with pytest.raises(OSError):
        await unix_connect(str(short_dir / "missing.sock"), uri="ws://localhost/")


async def test_outbound_frames_over_the_limit_become_errors_and_count_utf8_bytes(
    served: Served, monkeypatch: pytest.MonkeyPatch
) -> None:
    client = await served.client()
    session_id = await create(client, served)
    small = len(json.dumps({"jsonrpc": "2.0", "id": 3, "result": {}}).encode())
    monkeypatch.setattr("ello_server.transport.peer.MAX_OUTBOUND_FRAME", 250)
    title = "题" * 60  # 60 个字符、180 个字节：字符数在上限内，字节数让响应超过上限
    with pytest.raises(RpcError) as raised:
        await client.request("session.update", {"session_id": session_id, "title": title})
    assert raised.value.code == "A0001"
    assert small < 250
    assert (await client.request("session.unsubscribe", {"session_id": session_id})) == {}
    await client.close()
