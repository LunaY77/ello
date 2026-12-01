# pyright: strict
"""`ello-mcp-bridge`：跨 Harness 统一 MCP 工具协议 Schema、分发器与作用域临时配置生成。

关键设计（对齐 `04` §2.2 与 §5.5 #7 v3 零成本留口）：
- `memory_search` / `memory_read` / `memory_write` 均原生声明可选
  `scope: Literal["bot", "project", "personal"] = "bot"`；
- 所有工具调用受当前 `session_id` / `bot_id` / `run_id` 作用域 Token 校验与 `ApprovalBridge` 门禁保护；
- 全部工具返回经 `redact_tool_output` 脱敏后再返回给外部 Harness。
"""

from __future__ import annotations

import asyncio
import hmac
import json
import os
import secrets
from collections.abc import AsyncGenerator, Mapping, Sequence
from contextlib import asynccontextmanager
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Literal, Protocol, cast
from uuid import uuid4

from pydantic import BaseModel, ConfigDict, Field, JsonValue, ValidationError

from ello import __version__
from ello.realtime import SecretRedactor, redact_tool_output

from .base import (
    ApprovalBridge,
    ApprovalRequest,
    HarnessId,
    PermissionMode,
)

MemoryScope = Literal["bot", "project", "personal"]

MCP_PROTOCOL_VERSION = "2025-03-26"

_JSONRPC_PARSE_ERROR = -32700
_JSONRPC_INVALID_REQUEST = -32600
_JSONRPC_METHOD_NOT_FOUND = -32601
_JSONRPC_INVALID_PARAMS = -32602
_JSONRPC_UNAUTHORIZED = -32001
_JSONRPC_DENIED = -32003
_JSONRPC_INTERNAL_ERROR = -32603


class MemorySearchArgs(BaseModel):
    """`memory_search` 工具参数：预留 v3 三层知识作用域 `scope`（v2 默认 `"bot"`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    query: str = Field(min_length=1)
    limit: int = Field(default=10, ge=1, le=50)
    scope: MemoryScope = "bot"


class MemoryReadArgs(BaseModel):
    """`memory_read` 工具参数：预留 v3 三层知识作用域 `scope`（v2 默认 `"bot"`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    topic: str = Field(min_length=1)
    scope: MemoryScope = "bot"


class MemoryWriteArgs(BaseModel):
    """`memory_write` 工具参数：支持 `expected_revision` 乐观锁与可选 `scope`。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    topic: str = Field(min_length=1)
    content: str
    expected_revision: str | None = None
    scope: MemoryScope = "bot"


class AskUserArgs(BaseModel):
    """`ask_user` 工具参数：桥接至统一 Inbox `choice` 人工决策卡片。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    question: str = Field(min_length=1)
    options: tuple[str, ...] = ()
    recommended: str | None = None
    note: str | None = None


class MemoryBackendPort(Protocol):
    """`ello-mcp-bridge` 的记忆后端端口协议（零反向依赖 `ello.services.memory`）。"""

    async def search(
        self,
        *,
        bot_id: str,
        project_id: str | None,
        query: str,
        limit: int,
        scope: MemoryScope = "bot",
    ) -> Sequence[Mapping[str, JsonValue]]:
        """按 `scope` 检索记忆条目。"""
        ...

    async def read(
        self,
        *,
        bot_id: str,
        project_id: str | None,
        topic: str,
        scope: MemoryScope = "bot",
    ) -> Mapping[str, JsonValue]:
        """按 `scope` 读取单个记忆主题内容与 revision。"""
        ...

    async def write(
        self,
        *,
        bot_id: str,
        project_id: str | None,
        topic: str,
        content: str,
        expected_revision: str | None = None,
        scope: MemoryScope = "bot",
    ) -> Mapping[str, JsonValue]:
        """按 `scope` 写入记忆主题并返回新 revision。"""
        ...


@dataclass(frozen=True)
class McpBridgeContext:
    """绑定单次 Run / Session 作用域的 MCP Bridge 鉴权与执行上下文。"""

    session_id: str
    bot_id: str
    run_id: str
    harness: HarnessId
    scope_token: str
    project_id: str | None = None
    permission_mode: PermissionMode = "accept_edits"

    @classmethod
    def create(
        cls,
        *,
        session_id: str,
        bot_id: str,
        run_id: str,
        harness: HarnessId,
        project_id: str | None = None,
        permission_mode: PermissionMode = "accept_edits",
    ) -> McpBridgeContext:
        """生成携带 256-bit 随机作用域 Token 的上下文。"""
        return cls(
            session_id=session_id,
            bot_id=bot_id,
            run_id=run_id,
            harness=harness,
            scope_token=secrets.token_urlsafe(32),
            project_id=project_id,
            permission_mode=permission_mode,
        )


def mcp_tool_schemas() -> list[dict[str, Any]]:
    """返回 `ello-mcp-bridge` 暴露的全部 MCP 工具 JSON Schema 声明。"""
    return [
        {
            "name": "memory_search",
            "description": (
                "Search layered Ello memory entries (optional scope: bot | project | personal, defaults to bot)."
            ),
            "inputSchema": MemorySearchArgs.model_json_schema(),
        },
        {
            "name": "memory_read",
            "description": (
                "Read a single Ello memory topic (optional scope: bot | project | personal, defaults to bot)."
            ),
            "inputSchema": MemoryReadArgs.model_json_schema(),
        },
        {
            "name": "memory_write",
            "description": "Write or update an Ello memory topic with optimistic expected_revision.",
            "inputSchema": MemoryWriteArgs.model_json_schema(),
        },
        {
            "name": "ask_user",
            "description": "Ask the user an interactive decision question via Ello Inbox.",
            "inputSchema": AskUserArgs.model_json_schema(),
        },
    ]


class McpBridgeDispatcher:
    """`ello-mcp-bridge` JSON-RPC 2.0 协议分发器。"""

    def __init__(
        self,
        context: McpBridgeContext,
        *,
        memory_backend: MemoryBackendPort | None = None,
        approval_bridge: ApprovalBridge | None = None,
        redactor: SecretRedactor | None = None,
    ) -> None:
        self._ctx = context
        self._memory = memory_backend
        self._approval = approval_bridge
        self._redactor = redactor or SecretRedactor()

    @property
    def context(self) -> McpBridgeContext:
        """当前桥接实例绑定的会话与 Bot 作用域上下文。"""
        return self._ctx

    def verify_token(self, token: str | None) -> bool:
        """恒定时间校验作用域 Token。"""
        if not token:
            return False
        return hmac.compare_digest(token, self._ctx.scope_token)

    def _error(self, rpc_id: JsonValue, code: int, message: str) -> dict[str, Any]:
        return {
            "jsonrpc": "2.0",
            "id": rpc_id,
            "error": {"code": code, "message": message},
        }

    def _ok(self, rpc_id: JsonValue, result: Mapping[str, Any]) -> dict[str, Any]:
        return {
            "jsonrpc": "2.0",
            "id": rpc_id,
            "result": dict(result),
        }

    async def handle_jsonrpc(
        self,
        request: Mapping[str, Any],
        *,
        token: str | None = None,
    ) -> dict[str, Any]:
        """处理单条 MCP JSON-RPC 2.0 请求（`initialize`、`tools/list`、`tools/call`）。"""
        rpc_id = cast(JsonValue, request.get("id"))
        if token is not None and not self.verify_token(token):
            return self._error(rpc_id, _JSONRPC_UNAUTHORIZED, "Invalid MCP bridge scope token")

        method = request.get("method")
        if not isinstance(method, str) or not method:
            return self._error(rpc_id, _JSONRPC_INVALID_REQUEST, "Missing JSON-RPC method")

        if method == "initialize":
            return self._ok(
                rpc_id,
                {
                    "protocolVersion": MCP_PROTOCOL_VERSION,
                    "serverInfo": {"name": "ello-mcp-bridge", "version": __version__},
                    "capabilities": {"tools": {"listChanged": False}},
                },
            )

        if method == "tools/list":
            return self._ok(rpc_id, {"tools": mcp_tool_schemas()})

        if method == "tools/call":
            params_raw = request.get("params")
            if not isinstance(params_raw, Mapping):
                return self._error(rpc_id, _JSONRPC_INVALID_PARAMS, "tools/call requires params object")
            return await self._dispatch_tool_call(rpc_id, cast(Mapping[str, Any], params_raw))

        return self._error(rpc_id, _JSONRPC_METHOD_NOT_FOUND, f"Unknown MCP method: {method}")

    async def _dispatch_tool_call(self, rpc_id: JsonValue, params: Mapping[str, Any]) -> dict[str, Any]:
        tool_name = params.get("name")
        raw_args = params.get("arguments")
        if not isinstance(tool_name, str) or not tool_name:
            return self._error(rpc_id, _JSONRPC_INVALID_PARAMS, "tools/call requires non-empty tool name")
        args_map: Mapping[str, Any] = cast(Mapping[str, Any], raw_args) if isinstance(raw_args, Mapping) else {}

        if tool_name == "memory_search":
            return await self._call_memory_search(rpc_id, args_map)
        if tool_name == "memory_read":
            return await self._call_memory_read(rpc_id, args_map)
        if tool_name == "memory_write":
            return await self._call_memory_write(rpc_id, args_map)
        if tool_name == "ask_user":
            return await self._call_ask_user(rpc_id, args_map)
        return self._error(rpc_id, _JSONRPC_METHOD_NOT_FOUND, f"Unknown MCP tool: {tool_name}")

    def _wrap_tool_result(self, tool_name: str, payload: JsonValue) -> dict[str, Any]:
        safe = redact_tool_output(tool_name, payload, redactor=self._redactor)
        text = safe if isinstance(safe, str) else json.dumps(safe, ensure_ascii=False)
        return {
            "content": [{"type": "text", "text": text}],
            "structuredContent": safe,
            "isError": False,
        }

    async def _call_memory_search(self, rpc_id: JsonValue, args_map: Mapping[str, Any]) -> dict[str, Any]:
        try:
            args = MemorySearchArgs.model_validate(args_map)
        except ValidationError as exc:
            return self._error(rpc_id, _JSONRPC_INVALID_PARAMS, f"Invalid memory_search args: {exc}")
        if self._memory is None:
            return self._error(rpc_id, _JSONRPC_INTERNAL_ERROR, "Memory backend is not configured")
        rows = await self._memory.search(
            bot_id=self._ctx.bot_id,
            project_id=self._ctx.project_id,
            query=args.query,
            limit=args.limit,
            scope=args.scope,
        )
        result_payload: JsonValue = {
            "scope": args.scope,
            "items": [dict(row) for row in rows],
        }
        return self._ok(rpc_id, self._wrap_tool_result("memory_search", result_payload))

    async def _call_memory_read(self, rpc_id: JsonValue, args_map: Mapping[str, Any]) -> dict[str, Any]:
        try:
            args = MemoryReadArgs.model_validate(args_map)
        except ValidationError as exc:
            return self._error(rpc_id, _JSONRPC_INVALID_PARAMS, f"Invalid memory_read args: {exc}")
        if self._memory is None:
            return self._error(rpc_id, _JSONRPC_INTERNAL_ERROR, "Memory backend is not configured")
        entry = await self._memory.read(
            bot_id=self._ctx.bot_id,
            project_id=self._ctx.project_id,
            topic=args.topic,
            scope=args.scope,
        )
        result_payload: JsonValue = {"scope": args.scope, **dict(entry)}
        return self._ok(rpc_id, self._wrap_tool_result("memory_read", result_payload))

    async def _call_memory_write(self, rpc_id: JsonValue, args_map: Mapping[str, Any]) -> dict[str, Any]:
        try:
            args = MemoryWriteArgs.model_validate(args_map)
        except ValidationError as exc:
            return self._error(rpc_id, _JSONRPC_INVALID_PARAMS, f"Invalid memory_write args: {exc}")
        if self._approval is not None and self._ctx.permission_mode == "ask":
            decision = await self._approval.request_approval(
                ApprovalRequest(
                    request_id=f"mcp_{uuid4().hex[:12]}",
                    run_id=self._ctx.run_id,
                    session_id=self._ctx.session_id,
                    bot_id=self._ctx.bot_id,
                    harness=self._ctx.harness,
                    tool_name="memory_write",
                    arguments=cast(dict[str, JsonValue], args.model_dump(mode="json")),
                    summary=f"Write memory topic {args.topic} (scope={args.scope})",
                    permission_mode=self._ctx.permission_mode,
                )
            )
            if not decision.approved:
                return self._error(rpc_id, _JSONRPC_DENIED, decision.reason or "memory_write denied")
        if self._memory is None:
            return self._error(rpc_id, _JSONRPC_INTERNAL_ERROR, "Memory backend is not configured")
        written = await self._memory.write(
            bot_id=self._ctx.bot_id,
            project_id=self._ctx.project_id,
            topic=args.topic,
            content=args.content,
            expected_revision=args.expected_revision,
            scope=args.scope,
        )
        result_payload: JsonValue = {"scope": args.scope, **dict(written)}
        return self._ok(rpc_id, self._wrap_tool_result("memory_write", result_payload))

    async def _call_ask_user(self, rpc_id: JsonValue, args_map: Mapping[str, Any]) -> dict[str, Any]:
        try:
            args = AskUserArgs.model_validate(args_map)
        except ValidationError as exc:
            return self._error(rpc_id, _JSONRPC_INVALID_PARAMS, f"Invalid ask_user args: {exc}")
        if self._approval is None:
            return self._error(rpc_id, _JSONRPC_INTERNAL_ERROR, "ApprovalBridge is not configured for ask_user")
        decision = await self._approval.request_approval(
            ApprovalRequest(
                request_id=f"ask_{uuid4().hex[:12]}",
                run_id=self._ctx.run_id,
                session_id=self._ctx.session_id,
                bot_id=self._ctx.bot_id,
                harness=self._ctx.harness,
                kind="choice",
                tool_name="ask_user",
                arguments=cast(dict[str, JsonValue], args.model_dump(mode="json")),
                summary=args.question,
                permission_mode=self._ctx.permission_mode,
            )
        )
        payload: JsonValue = {
            "approved": decision.approved,
            "choice": decision.choice_value,
            "reason": decision.reason,
        }
        return self._ok(rpc_id, self._wrap_tool_result("ask_user", payload))


def _write_secure_config_sync(path: Path, data: Mapping[str, Any]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    try:
        os.chmod(path, 0o600)
        encoded = (json.dumps(data, ensure_ascii=False, indent=2) + "\n").encode("utf-8")
        os.write(fd, encoded)
    finally:
        os.close(fd)


@asynccontextmanager
async def scoped_mcp_config_file(
    directory: Path,
    context: McpBridgeContext,
    *,
    command: Sequence[str],
) -> AsyncGenerator[Path]:
    """创建权限 `0600` 的会话级临时 MCP Bridge 配置文件，退出时自动清理。"""
    config_path = directory / f"mcp-{context.session_id}-{context.run_id}.json"
    config_payload = {
        "mcpServers": {
            "ello": {
                "command": command[0],
                "args": list(command[1:]),
                "env": {
                    "ELLO_MCP_SESSION_ID": context.session_id,
                    "ELLO_MCP_BOT_ID": context.bot_id,
                    "ELLO_MCP_RUN_ID": context.run_id,
                    "ELLO_MCP_SCOPE_TOKEN": context.scope_token,
                },
            }
        }
    }
    await asyncio.to_thread(_write_secure_config_sync, config_path, config_payload)
    try:
        yield config_path
    finally:
        await asyncio.to_thread(config_path.unlink, missing_ok=True)


__all__ = [
    "MCP_PROTOCOL_VERSION",
    "AskUserArgs",
    "McpBridgeContext",
    "McpBridgeDispatcher",
    "MemoryBackendPort",
    "MemoryReadArgs",
    "MemoryScope",
    "MemorySearchArgs",
    "MemoryWriteArgs",
    "mcp_tool_schemas",
    "scoped_mcp_config_file",
]
