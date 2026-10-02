"""录制协议 fixtures：用真实的 Engine 与 ProtocolServer 跑一段脚本化会话，记下请求、响应与通知。

id、时间戳与临时路径按出现顺序替换为固定值，FunctionModel 的回答固定，因此录制结果确定。
"""

import asyncio
import json
import re
import tempfile
from collections.abc import AsyncIterator
from pathlib import Path
from typing import Any

from pydantic_ai.messages import ModelMessage, ModelResponse, TextPart, ToolReturnPart, UserPromptPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCall, DeltaToolCalls, FunctionModel

from ello_server.agent.context import CompactionPolicy
from ello_server.engine import SessionSnapshot
from ello_server.errors import ModelConfigError
from ello_server.models import ResolvedModel
from ello_server.protocol import StreamHeader

from .scenarios import Client, rig

type Fixtures = dict[str, Any]
"""相对 api/fixtures/v1 的路径 -> JSON 值（.jsonl 为值的列表）。"""


QUESTION = {
    "questions": [
        {
            "header": "Database",
            "question": "Which database should the migration target?",
            "options": [
                {"label": "PostgreSQL (Recommended)", "description": "Matches production"},
                {"label": "SQLite"},
            ],
        }
    ]
}


class _Script:
    """primary 模型：请求读文件时先调用 read，看到工具结果后回答；摘要请求回答固定摘要。"""

    def resolve(self, ref: str) -> ResolvedModel:
        if ref != "primary":
            raise ModelConfigError(f"Model {ref} is not configured")
        return ResolvedModel(FunctionModel(function=self._complete, stream_function=self._stream))

    async def _stream(self, messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str | DeltaToolCalls]:
        last = messages[-1]
        prompts = [p.content for p in last.parts if isinstance(p, UserPromptPart) and isinstance(p.content, str)]
        if any("summary" in text.lower() for text in prompts):
            yield "## Goal\nRead the notes."
        elif any(isinstance(part, ToolReturnPart) and part.tool_name == "request_user_input" for part in last.parts):
            yield "Migrating to PostgreSQL."
        elif any(isinstance(part, ToolReturnPart) for part in last.parts):
            yield "The notes say hello."
        elif any("database" in text for text in prompts):
            yield {0: DeltaToolCall(name="request_user_input", json_args=json.dumps(QUESTION), tool_call_id="call-2")}
        elif any("notes" in text for text in prompts):
            yield {0: DeltaToolCall(name="read", json_args='{"file_path": "notes.txt"}', tool_call_id="call-1")}
        else:
            yield "Done."

    async def _complete(self, messages: list[ModelMessage], info: AgentInfo) -> ModelResponse:
        return ModelResponse(parts=[TextPart("Fixture")])


async def record() -> Fixtures:
    """录制全部 fixtures。"""
    with tempfile.TemporaryDirectory(prefix="ello-fixtures-") as temporary:
        root = Path(temporary)
        fixtures: Fixtures = {}
        async with rig(
            root,
            _Script(),
            tools=("read", "edit", "request_user_input"),
            compaction=CompactionPolicy(keep_recent_tokens=1),
        ) as built:
            (built.workdir / "notes.txt").write_text("hello\n")
            watcher = await built.connect()
            client = await built.connect(handshake=False)
            calls: list[tuple[str, dict[str, Any], dict[str, Any]]] = []

            async def call(method: str, params: dict[str, Any] | None = None) -> dict[str, Any]:
                response = await client.call(method, params)
                calls.append(
                    (
                        method,
                        {"jsonrpc": "2.0", "id": response["id"], "method": method, "params": params or {}},
                        response,
                    )
                )
                return response

            await call("handshake", {"protocol_version": 1})
            snapshot = (await call("session.create", {"cwd": str(built.workdir)}))["result"]
            session_id = snapshot["session_id"]
            stream_start = len(client.peer.frames) - 1
            await call("session.update", {"session_id": session_id, "title": "Read the notes"})
            await call("session.input", {"session_id": session_id, "input_id": "input-1", "content": "Read notes.txt"})
            await _until_idle(client)
            stream_end = len(client.peer.frames)
            await call("session.read", {"session_id": session_id, "limit": 50})
            await call("session.subscribe", {"session_id": session_id})
            await call("session.list", {})
            await call("shell.run", {"session_id": session_id, "command": "echo hi"})
            await call("session.compact", {"session_id": session_id})
            await call("session.fork", {"session_id": session_id})
            await call("session.export", {"session_id": session_id, "format": "markdown"})
            fixtures["streams/question.jsonl"] = await _question(client, call, built.workdir)
            await call("session.interrupt", {"session_id": session_id})
            await call("fs.search", {"cwd": str(built.workdir), "query": "no"})
            await call("model.list", {})
            await call("skill.list", {"cwd": str(built.workdir)})
            await call("server.info", {})
            await call("session.unsubscribe", {"session_id": session_id})
            await client.call("session.subscribe", {"session_id": session_id})  # 删除时收到 session.unsubscribed
            await call("session.delete", {"session_id": session_id})
            await client.peer.wait_for(lambda m: m.get("method") == "session.unsubscribed")
            await call("server.shutdown", {"mode": "drain"})
            await watcher.peer.wait_for(
                lambda m: m.get("method") == "session.changed" and m["params"]["summary"] is None
            )

            errors = await _errors(built, client)
            for method, request, response in calls:
                fixtures[f"methods/{method}.json"] = {"request": request, "response": response}
            for name, (request, response) in errors.items():
                fixtures[f"errors/{name}.json"] = {"request": request, "response": response}
            fixtures.update(_notifications(client, watcher))
            # 响应、广播与订阅转发由不同的 task 发出，相对顺序不确定：流中只保留创建响应（它先于该订阅的
            # 第一条事件）与之后的会话事件。
            first, *rest = (json.loads(frame) for frame in client.peer.frames[stream_start:stream_end])
            events = [f for f in rest if f.get("method") == "session.event"]
            fixtures["streams/tools.jsonl"] = [first, *events]
            fixtures["stream-json/tools.jsonl"] = _stream_json(calls[0][2]["result"], first["result"], events)
        return _normalize(fixtures, root)


def _stream_json(handshake: dict[str, Any], snapshot: dict[str, Any], events: list[dict[str, Any]]) -> list[Any]:
    """`ello -p --output-format stream-json` 对同一次运行的输出：头行，然后是会话事件。"""
    header = StreamHeader(
        server_version=handshake["server_version"],
        git_commit=handshake["git_commit"],
        snapshot=SessionSnapshot.model_validate(snapshot),
    )
    return [header.model_dump(mode="json"), *(event["params"] for event in events)]


async def _question(client: Client, call: Any, workdir: Path) -> list[Any]:
    """另一个会话中模型提问、Client 回答、运行完成：创建响应与之后的会话事件。"""
    start = len(client.peer.frames)
    created = await client.call("session.create", {"cwd": str(workdir)})
    session_id = created["result"]["session_id"]
    content = "Pick the database"
    await client.call("session.input", {"session_id": session_id, "input_id": "input-2", "content": content})
    opened = await client.until_event(lambda event: event["body"]["type"] == "request.opened")
    response = {"answers": [["PostgreSQL (Recommended)"]]}
    request_id = opened["body"]["request"]["id"]
    await call("session.respond", {"session_id": session_id, "request_id": request_id, "response": response})
    await client.until_event(
        lambda e: (
            e["session_id"] == session_id
            and e["body"]["type"] == "record"
            and e["body"]["record"]["kind"] == "run.ended"
        )
    )
    frames = [json.loads(frame) for frame in client.peer.frames[start:]]
    first = next(f for f in frames if f.get("result", {}).get("session_id") == session_id)
    events = [f for f in frames if f.get("method") == "session.event" and f["params"]["session_id"] == session_id]
    return [first, *events]


async def _until_idle(client: Client) -> None:
    ended = False

    def done(event: dict[str, Any]) -> bool:
        nonlocal ended
        body = event["body"]
        ended = ended or (body["type"] == "record" and body["record"]["kind"] == "run.ended")
        return ended and body["type"] == "status.changed" and body["status"]["state"] == "idle"

    await client.until_event(done)


async def _errors(built: Any, client: Client) -> dict[str, tuple[dict[str, Any], dict[str, Any]]]:
    cases: dict[str, tuple[dict[str, Any], dict[str, Any]]] = {}

    async def case(name: str, target: Client, method: str, params: dict[str, Any]) -> None:
        response = await target.call(method, params)
        request = {"jsonrpc": "2.0", "id": response["id"], "method": method, "params": params}
        cases[name] = (request, response)

    await case("method-not-found", client, "session.nope", {})
    await case("invalid-params", client, "session.list", {"limit": 0})
    await case("session-not-found", client, "session.subscribe", {"session_id": "0" * 32})
    fresh = await built.connect(handshake=False)
    await case("handshake-required", fresh, "session.list", {})
    other = await built.connect(handshake=False)
    await case("protocol-unsupported", other, "handshake", {"protocol_version": 2})
    return cases


def _notifications(client: Client, watcher: Client) -> Fixtures:
    """每种通知、每种会话事件 body、每种记录 kind 各取最先出现的一条。"""
    found: Fixtures = {}
    for message in client.peer.messages() + watcher.peer.messages():
        method = message.get("method")
        if method is None:
            continue
        if method == "session.event":
            body = message["params"]["body"]
            name = f"session.event.{body['type']}"
            if body["type"] == "record":
                name += f".{body['record']['kind']}"
        else:
            name = method
        found.setdefault(f"notifications/{name}.json", message)
    return found


_HEX = re.compile(r"\b[0-9a-f]{32}\b")
_TIME = re.compile(r"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:\d\d)")


def _normalize(fixtures: Fixtures, root: Path) -> Fixtures:
    """按出现顺序把 32 位十六进制 id、时间戳与临时路径替换为固定值。"""
    text = json.dumps(fixtures, sort_keys=True)
    text = text.replace(str(root / "work"), "/workspace").replace(str(root), "/ello")
    ids: dict[str, str] = {}
    times: dict[str, str] = {}

    def hex_id(match: re.Match[str]) -> str:
        return ids.setdefault(match.group(), f"id-{len(ids) + 1}")

    def timestamp(match: re.Match[str]) -> str:
        return times.setdefault(match.group(), f"2026-01-01T00:{len(times) // 60:02d}:{len(times) % 60:02d}Z")

    text = _TIME.sub(timestamp, _HEX.sub(hex_id, text))
    return json.loads(text)


def record_sync() -> Fixtures:
    """在新的事件循环中录制。"""
    return asyncio.run(record())
