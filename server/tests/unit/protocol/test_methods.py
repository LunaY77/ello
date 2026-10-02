"""协议 v1 经 ProtocolConnection.receive 的端到端行为：握手、错误映射、方法、订阅与广播。"""

import asyncio
import json
from collections.abc import AsyncIterator
from typing import Any

import pytest
from pydantic_ai.messages import ModelMessage, ToolReturnPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCalls

from ello_server.devtools.scenarios import Client, Rig, rig
from ello_server.protocol.connection import MAX_INFLIGHT
from ello_server.session.records import RECORD
from tests.support import tool_call
from tests.unit.protocol.conftest import Models


def error_code(response: dict[str, Any]) -> str:
    return response["error"]["code"]


def is_run_ended(event: dict[str, Any]) -> bool:
    body = event["body"]
    return body["type"] == "record" and body["record"]["kind"] == "run.ended"


async def created(client: Client, rig: Rig) -> dict[str, Any]:
    response = await client.call("session.create", {"cwd": str(rig.workdir)})
    assert "result" in response, response
    return response["result"]


# 握手


async def test_handshake_returns_the_server_identity(server: Rig) -> None:
    client = await server.connect(handshake=False)
    result = (await client.handshake())["result"]
    assert result["protocol_version"] == 1 and result["daemon_id"] == "daemon-1"
    assert result["ello_home"].endswith("home") and result["git_commit"] is None
    assert error_code(await client.handshake()) == "A0004"  # 再次握手，连接保持
    assert client.peer.closed is None


async def test_requests_before_the_handshake_close_the_connection(server: Rig) -> None:
    client = await server.connect(handshake=False)
    response = await client.call("session.list")
    assert error_code(response) == "A0005" and client.peer.closed == (1008, "Handshake required")


async def test_unsupported_protocol_version_reports_the_server_version(server: Rig) -> None:
    client = await server.connect(handshake=False)
    response = await client.call("handshake", {"protocol_version": 2})
    assert error_code(response) == "A0010"
    assert response["error"]["data"]["protocol_version"] == 1
    assert client.peer.closed is not None


async def test_remote_connections_without_an_authenticator_are_refused(server: Rig) -> None:
    client = await server.connect(remote=True, handshake=False)
    assert error_code(await client.handshake()) == "A0005"
    assert client.peer.closed is not None


# 错误映射


async def test_malformed_frames_unknown_methods_and_bad_params(server: Rig) -> None:
    client = await server.connect()
    await client.send("not json")
    await client.send("[1, 2]")
    await client.send({"id": 7, "method": "session.list"})
    responses = [m for m in client.peer.messages() if "error" in m]
    assert [(r["id"], error_code(r)) for r in responses] == [(None, "A0002"), (None, "A0002"), (7, "A0002")]
    assert error_code(await client.call("session.nope")) == "A0011"
    response = await client.call("session.list", {"limit": 10, "extra": True})
    assert error_code(response) == "A0002" and "extra" in response["error"]["message"]
    assert client.peer.closed is None


async def test_unexpected_handler_errors_do_not_leak(server: Rig, monkeypatch: pytest.MonkeyPatch) -> None:
    async def broken(*args: object, **kwargs: object) -> None:
        raise RuntimeError("private detail")

    monkeypatch.setattr(server.state, "list_sessions", broken)
    client = await server.connect()
    response = await client.call("session.list")
    assert response["error"] == {"code": "A0001", "message": "Internal server error", "data": None}


# 会话方法


async def test_create_then_input_streams_events_until_the_run_ends(server: Rig) -> None:
    client = await server.connect()
    snapshot = await created(client, server)
    session_id = snapshot["session_id"]
    response = await client.call("session.input", {"session_id": session_id, "input_id": "i1", "content": "hi"})
    assert response["result"] == {}
    await client.until_event(is_run_ended)
    messages = client.peer.messages()
    create_at = next(i for i, m in enumerate(messages) if m.get("id") == 1)
    first_event = next(i for i, m in enumerate(messages) if m.get("method") == "session.event")
    assert create_at < first_event
    events = client.events(session_id)
    assert [e["revision"] for e in events] == sorted(e["revision"] for e in events)
    assert events[0]["revision"] > snapshot["revision"]


async def test_two_connections_see_the_same_events_and_unsubscribe_is_independent(server: Rig) -> None:
    first = await server.connect()
    session_id = (await created(first, server))["session_id"]
    second = await server.connect()
    await second.call("session.subscribe", {"session_id": session_id})
    await first.call("session.input", {"session_id": session_id, "input_id": "a", "content": "one"})
    await first.until_event(is_run_ended)
    await second.until_event(is_run_ended)
    revision = second.events(session_id)[0]["revision"]
    assert [e for e in first.events(session_id) if e["revision"] >= revision] == second.events(session_id)
    assert (await second.call("session.unsubscribe", {"session_id": session_id}))["result"] == {}
    await first.call("session.input", {"session_id": session_id, "input_id": "b", "content": "two"})
    await first.until_event(lambda e: is_run_ended(e) and e["revision"] > revision + 10)
    assert len(second.events(session_id)) < len(first.events(session_id))


async def test_read_plus_later_records_equals_the_session_records(server: Rig, models: Models) -> None:
    (server.workdir / "a.txt").write_text("alpha\n")

    async def reply(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str | DeltaToolCalls]:
        if any(isinstance(part, ToolReturnPart) for message in messages for part in message.parts):
            yield "read it"
        else:
            yield tool_call("read", '{"file_path": "a.txt"}')

    models.reply = reply
    client = await server.connect()
    session_id = (await created(client, server))["session_id"]
    await client.call("session.input", {"session_id": session_id, "input_id": "a", "content": "read a"})
    await client.until_event(is_run_ended)
    snapshot = (await client.call("session.subscribe", {"session_id": session_id}))["result"]
    page = (await client.call("session.read", {"session_id": session_id, "before": snapshot["seq"] + 1}))["result"]
    records = await server.engine.records(session_id)
    assert page["records"] == [RECORD.dump_python(r, mode="json") for r in records]
    assert page["has_more"] is False
    [display] = page["displays"].values()
    assert display == {"title": "Read", "summary": "a.txt"}
    assert len(page["summaries"]) == 1
    small = (await client.call("session.read", {"session_id": session_id, "limit": 2}))["result"]
    assert [r["seq"] for r in small["records"]] == [r.seq for r in records[-2:]] and small["has_more"] is True


async def test_interrupt_returns_the_withdrawn_inputs(server: Rig, models: Models) -> None:
    entered = asyncio.Event()

    async def reply(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str | DeltaToolCalls]:
        entered.set()
        await asyncio.Event().wait()
        yield "never"

    models.reply = reply
    client = await server.connect()
    session_id = (await created(client, server))["session_id"]
    await client.call("session.input", {"session_id": session_id, "input_id": "a", "content": "start"})
    await asyncio.wait_for(entered.wait(), 5)
    await client.call("session.input", {"session_id": session_id, "input_id": "b", "content": "steer"})
    await client.call(
        "session.input", {"session_id": session_id, "input_id": "c", "content": "later", "kind": "follow_up"}
    )
    response = await client.call("session.interrupt", {"session_id": session_id})
    assert [item["id"] for item in response["result"]["withdrawn"]] == ["b", "c"]
    await client.until_event(is_run_ended)
    unknown = await client.call("session.interrupt", {"session_id": "f" * 32})
    assert unknown["result"] == {"withdrawn": []}


async def test_shell_run_while_idle_goes_to_history(server: Rig) -> None:
    client = await server.connect()
    session_id = (await created(client, server))["session_id"]
    result = (await client.call("shell.run", {"session_id": session_id, "command": "echo hi"}))["result"]
    assert (result["delivery"], result["exit_code"]) == ("history", 0)
    records = await server.engine.records(session_id)
    assert [r.kind for r in records] == ["session.created", "message"]


async def test_update_and_delete_broadcast_session_changed(server: Rig) -> None:
    first = await server.connect()
    watcher = await server.connect()
    session_id = (await created(first, server))["session_id"]
    params = (await first.call("session.update", {"session_id": session_id, "title": "New"}))["result"]
    assert params["title"] == "New"
    message = await watcher.peer.wait_for(
        lambda m: m.get("method") == "session.changed" and (m["params"]["summary"] or {}).get("title") == "New"
    )
    assert message["params"]["session_id"] == session_id
    assert error_code(await first.call("session.update", {"session_id": session_id, "title": ""})) == "A0002"
    assert (await first.call("session.delete", {"session_id": session_id}))["result"] == {}
    await watcher.peer.wait_for(lambda m: m.get("method") == "session.changed" and m["params"]["summary"] is None)
    await first.peer.wait_for(
        lambda m: m.get("method") == "session.unsubscribed" and m["params"]["reason"] == "session_closed"
    )
    assert error_code(await first.call("session.subscribe", {"session_id": session_id})) == "B2001"


async def test_fork_and_export(server: Rig, monkeypatch: pytest.MonkeyPatch) -> None:
    client = await server.connect()
    watcher = await server.connect()
    session_id = (await created(client, server))["session_id"]
    await client.call("session.update", {"session_id": session_id, "title": "Notes"})
    await client.call("session.input", {"session_id": session_id, "input_id": "a", "content": "one"})
    await client.until_event(is_run_ended)

    summary = (await client.call("session.fork", {"session_id": session_id}))["result"]
    assert summary["title"] == "Notes (fork)" and summary["id"] != session_id
    await watcher.peer.wait_for(
        lambda m: m.get("method") == "session.changed" and m["params"]["session_id"] == summary["id"]
    )
    snapshot = (await client.call("session.subscribe", {"session_id": summary["id"]}))["result"]
    assert snapshot["params"]["title"] == "Notes (fork)"
    assert error_code(await client.call("session.fork", {"session_id": session_id, "before": 0})) == "A0004"
    assert error_code(await client.call("session.fork", {"session_id": "0" * 32})) == "B2001"

    markdown = (await client.call("session.export", {"session_id": session_id, "format": "markdown"}))["result"]
    assert markdown["format"] == "markdown" and markdown["content"].startswith("# Notes\n")
    jsonl = (await client.call("session.export", {"session_id": session_id, "format": "jsonl"}))["result"]
    assert [RECORD.validate_json(line).kind for line in jsonl["content"].splitlines()][0] == "session.created"
    monkeypatch.setattr("ello_server.protocol.handlers.session.EXPORT_MAX_BYTES", 10)
    response = await client.call("session.export", {"session_id": session_id, "format": "jsonl"})
    assert response["error"] == {
        "code": "A0004",
        "message": "Export is larger than 64 MiB; copy the session file instead.",
        "data": None,
    }


async def test_the_first_answer_wins_and_later_ones_get_b2013(tmp_path: Any, models: Models) -> None:
    question = {"questions": [{"header": "DB", "question": "Which?", "options": [{"label": "A"}, {"label": "B"}]}]}

    async def reply(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str | DeltaToolCalls]:
        if any(isinstance(part, ToolReturnPart) for part in messages[-1].parts):
            yield "done"
        else:
            yield tool_call("request_user_input", json.dumps(question), call_id="q1")

    models.reply = reply
    async with rig(tmp_path, models, tools=("read", "request_user_input")) as built:
        first = await built.connect()
        second = await built.connect()
        session_id = (await created(first, built))["session_id"]
        assert (await second.call("session.subscribe", {"session_id": session_id}))["result"]["requests"] == []
        await first.call("session.input", {"session_id": session_id, "input_id": "a", "content": "go"})
        opened = await second.until_event(lambda e: e["body"]["type"] == "request.opened")
        assert opened["body"]["request"]["id"] == "q1"
        snapshot = (await second.call("session.subscribe", {"session_id": session_id}))["result"]
        assert [r["id"] for r in snapshot["requests"]] == ["q1"] and snapshot["interactive"] is True
        params = {"session_id": session_id, "request_id": "q1"}
        bad = await first.call("session.respond", {**params, "response": {"answers": "A"}})
        assert error_code(bad) == "A0002"
        assert (await first.call("session.respond", {**params, "response": {"answers": [["A"]]}}))["result"] == {}
        late = await second.call("session.respond", {**params, "response": {"answers": [["B"]]}})
        assert error_code(late) == "B2013"
        await first.until_event(is_run_ended)
        resolved = [e for e in second.events(session_id) if e["body"]["type"] == "request.resolved"]
        assert [e["body"]["outcome"] for e in resolved] == ["answered"]
        missing = await first.call(
            "session.respond", {**params, "session_id": "0" * 32, "response": {"answers": [["A"]]}}
        )
        assert error_code(missing) == "B2013"


async def test_create_rejects_bad_working_directories(server: Rig) -> None:
    client = await server.connect()
    assert error_code(await client.call("session.create", {"cwd": "relative"})) == "A0004"
    missing = await client.call("session.create", {"cwd": str(server.workdir / "missing")})
    assert error_code(missing) == "A0004" and "missing" in missing["error"]["message"]
    assert error_code(await client.call("session.create")) == "A0003"
    assert error_code(await client.call("session.create", {"cwd": str(server.workdir), "agent": "nope"})) == "A0004"


async def test_input_with_a_reused_id_and_different_content(server: Rig) -> None:
    client = await server.connect()
    session_id = (await created(client, server))["session_id"]
    await client.call("session.input", {"session_id": session_id, "input_id": "x", "content": "one"})
    again = await client.call("session.input", {"session_id": session_id, "input_id": "x", "content": "one"})
    assert again["result"] == {}
    other = await client.call("session.input", {"session_id": session_id, "input_id": "x", "content": "two"})
    assert error_code(other) == "A0004"


# 远端限制、服务方法


async def test_remote_restrictions(server: Rig) -> None:
    class Accept:
        async def authenticate(self, token: str | None) -> None:
            return None

    object.__setattr__(server.server.context, "authenticator", Accept())
    client = await server.connect(remote=True)
    agent = await client.call("session.create", {"cwd": str(server.workdir), "agent": "/etc/x.md"})
    model = await client.call("session.create", {"cwd": str(server.workdir), "model": "openai:gpt"})
    shutdown = await client.call("server.shutdown")
    assert [error_code(r) for r in (agent, model, shutdown)] == ["A0006", "A0006", "A0006"]
    handshake = [m for m in client.peer.messages() if m.get("id") == 1][0]["result"]
    assert handshake["ello_home"] is None


async def test_server_info_and_shutdown(server: Rig, models: Models) -> None:
    entered = asyncio.Event()

    async def reply(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str | DeltaToolCalls]:
        entered.set()
        await asyncio.Event().wait()
        yield "never"

    models.reply = reply
    client = await server.connect()
    session_id = (await created(client, server))["session_id"]
    await client.call("session.input", {"session_id": session_id, "input_id": "a", "content": "start"})
    await asyncio.wait_for(entered.wait(), 5)
    info = (await client.call("server.info"))["result"]
    assert info["default_agent"] == "test" and info["sessions"][0]["status"]["state"] == "running"
    busy = await client.call("server.shutdown")
    assert error_code(busy) == "B2012" and busy["error"]["data"]["sessions"][0]["session_id"] == session_id
    assert (await client.call("server.shutdown", {"mode": "drain"}))["result"] == {}
    assert server.shutdown.requests == ["drain"]


async def test_model_list_does_not_expose_credentials(tmp_path: Any, models: Models) -> None:
    from ello_server.config import ElloConfig
    from ello_server.devtools.scenarios import rig

    config = ElloConfig.model_validate(
        {
            "primary_model": "m",
            "models": {
                "m": {
                    "protocol": "openai",
                    "api_model": "gpt",
                    "base_url": "https://secret.example",
                    "api_key": "sk-secret",
                    "http_headers": {"X-Token": "header-secret"},
                }
            },
        }
    )
    async with rig(tmp_path, models, config=config) as built:
        client = await built.connect()
        result = await client.call("model.list")
        text = str(result)
        assert result["result"]["models"] == [{"name": "m", "image_input": True, "reasoning_effort": None}]
        assert "secret" not in text


# 断线与背压


async def test_closing_the_connection_still_persists_an_accepted_input(server: Rig) -> None:
    client = await server.connect()
    session_id = (await created(client, server))["session_id"]
    await client.send(
        {
            "jsonrpc": "2.0",
            "id": 99,
            "method": "session.input",
            "params": {"session_id": session_id, "input_id": "late", "content": "persist me"},
        }
    )
    await client.connection.aclose()
    records = await server.engine.records(session_id)
    pending = await server.state.pending(session_id)
    assert any(item.id == "late" for item in pending) or any(r.kind == "message" for r in records)


async def test_inflight_limit_applies_backpressure(server: Rig, models: Models) -> None:
    client = await server.connect()
    session_id = (await created(client, server))["session_id"]
    gate = asyncio.Event()
    original = server.engine.records

    async def slow(*args: Any, **kwargs: Any) -> Any:
        await gate.wait()
        return await original(*args, **kwargs)

    server.engine.records = slow  # type: ignore[method-assign]
    for i in range(MAX_INFLIGHT):
        await client.send(
            {"jsonrpc": "2.0", "id": 1000 + i, "method": "session.read", "params": {"session_id": session_id}}
        )
    blocked = asyncio.create_task(
        client.send({"jsonrpc": "2.0", "id": 5000, "method": "session.read", "params": {"session_id": session_id}})
    )
    await asyncio.sleep(0.05)
    assert not blocked.done()
    gate.set()
    await asyncio.wait_for(blocked, 5)
    await client.peer.wait_for(lambda m: m.get("id") == 5000)


async def test_slow_connection_overflows_only_its_subscription(
    server: Rig, models: Models, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr("ello_server.engine.subscription.SUBSCRIPTION_BUFFER", 8)

    async def reply(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str | DeltaToolCalls]:
        yield "x"

    models.reply = reply
    fast = await server.connect()
    session_id = (await created(fast, server))["session_id"]
    slow = await server.connect()
    await slow.call("session.subscribe", {"session_id": session_id})
    slow.peer.blocked = asyncio.Event()
    for i in range(12):  # 每次更新标题发布一条不可合并的记录事件，超过缓冲上限
        await fast.call("session.update", {"session_id": session_id, "title": f"t{i}"})
    slow.peer.blocked.set()
    await slow.peer.wait_for(
        lambda m: m.get("method") == "session.unsubscribed" and m["params"]["reason"] == "overflow"
    )
    assert fast.connection._subscriptions  # pyright: ignore[reportPrivateUsage]
