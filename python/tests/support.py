"""测试共用的 Agent 装配辅助与测试工具。"""

import asyncio
import contextlib
import json
import os
import shutil
import signal
import sqlite3
import subprocess
import sys
from collections.abc import AsyncIterator, Callable, Sequence
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, cast
from uuid import uuid4

import psutil
import pytest
from pydantic import BaseModel

from ello.core.hooks import SessionHook
from ello_agent import Agent, AgentDefinition, AgentEvent, AgentRuntime, CompactionPolicy, create_agent
from ello_agent.environment import Environment
from ello_agent.errors import ModelConfigError
from ello_agent.messages import ItemMeta, JsonObject, Message, ResponseUsage, content_text
from ello_agent.models import (
    ResolvedModel,
    RetryPolicy,
    Script,
    ScriptedCompletion,
    ScriptInfo,
    StaticResolver,
    tool_call,
)
from ello_agent.session import Session, SessionDeps, SessionObserver, SessionRecord
from ello_agent.tasks import TaskRegistry
from ello_agent.tools import AnyTool, Tool, ToolContext

__all__ = ["tool_call"]


def chats(messages: Sequence[Message | dict[str, Any]]) -> list[dict[str, Any]]:
    """消息的 Chat dict：历史中的 Message 取 `chat`，脚本收到的请求消息原样返回。"""
    return [message.item.model_dump(mode="json") if isinstance(message, Message) else message for message in messages]


def user_texts(messages: Sequence[Message | dict[str, Any]]) -> list[str]:
    """user 消息的文本（图片输入取其文本部分）。"""
    return [content_text(chat["content"]) for chat in chats(messages) if chat.get("role") == "user"]


def tool_results(messages: Sequence[Message | dict[str, Any]]) -> list[dict[str, Any]]:
    """tool 消息。"""
    return [chat for chat in chats(messages) if chat["type"] == "function_call_output"]


def assert_paired(history: Sequence[Message]) -> None:
    """每个工具调用都有配对的 tool 消息。"""
    calls = {call.call_id for message in history for call in message.tool_calls}
    assert calls == {message.tool_call_id for message in history if message.role == "tool"}


def call_of(name: str, args: str | dict[str, Any] = "{}", call_id: str = "call") -> dict[str, Any]:
    """assistant 消息中的一个工具调用（参数可以给 dict）。"""
    arguments = args if isinstance(args, str) else json.dumps(args)
    return tool_call(name, arguments, call_id)


def _pid_alive(pid: int) -> bool:
    if sys.platform != "win32":
        try:
            os.kill(pid, 0)
        except ProcessLookupError:
            return False
        except PermissionError:
            return True
        return True
    try:
        proc = psutil.Process(pid)
        return proc.is_running() and proc.status() != psutil.STATUS_ZOMBIE
    except (psutil.NoSuchProcess, psutil.AccessDenied, OSError):
        return False


async def wait_gone(pid: int) -> None:
    """等待进程消失；超过 5 秒则失败。"""
    for _ in range(100):
        if not _pid_alive(pid):
            return
        await asyncio.sleep(0.05)
    raise AssertionError(f"process {pid} still alive")


def _read_pid_file(path: Path) -> int | None:
    if not path.exists():
        return None
    text = path.read_text(encoding="utf-8").strip()
    return int(text) if text else None


async def wait_pid_file(path: Path, *, attempts: int = 250, interval: float = 0.02) -> int:
    """轮询等待子进程把非空 PID 写入文件并返回整数 PID。"""
    for _ in range(attempts):
        if (pid := await asyncio.to_thread(_read_pid_file, path)) is not None:
            return pid
        await asyncio.sleep(interval)
    raise AssertionError(f"pid file {path} remained empty")


def marker_pids(marker: str) -> list[int]:
    """查询带 marker 标记的进程：POSIX 按 `ps` 匹配 argv[0]，Windows 按 `psutil` 匹配命令行。"""
    found: list[int] = []
    if sys.platform == "win32":
        for proc in psutil.process_iter():
            with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, OSError):
                if any(marker in arg for arg in proc.cmdline()):
                    found.append(proc.pid)
        return found
    ps_bin = shutil.which("ps") or "/bin/ps"
    listing = subprocess.run(  # noqa: S603  # 查询测试进程列表，固定参数
        [ps_bin, "-A", "-o", "pid=,args="], capture_output=True, text=True, check=True
    ).stdout
    for line in listing.splitlines():
        pid, _, args = line.strip().partition(" ")
        if args.split(" ", 1)[0] == marker:
            found.append(int(pid))
    return found


async def wait_marker(marker: str) -> int:
    """等待 argv[0] 为 marker 的进程出现并返回其 pid；5 秒内没有出现则失败。"""
    for _ in range(250):
        if pids := marker_pids(marker):
            return pids[0]
        await asyncio.sleep(0.02)
    raise AssertionError(f"no process named {marker}")


def kill_markers(*markers: str) -> None:
    """强杀仍然存活的 marker 进程；测试失败时清理现场。"""
    for marker in markers:
        for pid in marker_pids(marker):
            if sys.platform != "win32":
                with contextlib.suppress(ProcessLookupError):
                    os.kill(pid, signal.SIGKILL)
            else:
                with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, OSError):
                    psutil.Process(pid).kill()


def write_python_cli_script(path: Path, body: str) -> Path:
    """跨平台生成可执行 Python CLI 测试桩脚本：POSIX 用 shebang + 0700，Windows 生成 `.py` + `.cmd` 封装。"""
    cleaned = body.lstrip("\n")
    if sys.platform != "win32":
        path.write_text(f"#!{sys.executable}\n{cleaned}", encoding="utf-8")
        path.chmod(0o700)
        return path
    py_path = path.with_name(f"{path.name}.py")
    cmd_path = path.with_name(f"{path.name}.cmd")
    py_path.write_text(cleaned, encoding="utf-8")
    cmd_content = (
        f'@echo off\r\nset PYTHONIOENCODING=utf-8\r\nset PYTHONUTF8=1\r\n"{sys.executable}" "{py_path}" %*\r\n'
    )
    cmd_path.write_text(cmd_content, encoding="utf-8")
    return cmd_path


_symlinks_cache: list[bool] = []


def symlinks_supported() -> bool:
    """探测当前进程是否有权创建符号链接（Windows 未开开发者模式/非管理员通常返回 False）。"""
    if _symlinks_cache:
        return _symlinks_cache[0]
    if sys.platform != "win32":
        _symlinks_cache.append(True)
        return True
    import tempfile

    with tempfile.TemporaryDirectory() as td:
        base = Path(td)
        target = base / "t.txt"
        target.write_text("x", encoding="utf-8")
        try:
            (base / "l.txt").symlink_to(target)
        except OSError:
            supported = False
        else:
            supported = True
    _symlinks_cache.append(supported)
    return supported


def delay_pipe_connection(monkeypatch: pytest.MonkeyPatch, seconds: float) -> None:
    """让当前事件循环的 connect_read_pipe 先等待 seconds 秒。

    子进程在 subprocess_exec 的第一步同步 fork，随后才连接管道；延迟连接后，取消就能
    落在"进程已启动、spawn 尚未返回"的窗口里。
    """
    loop = asyncio.get_running_loop()
    connect = loop.connect_read_pipe

    async def delayed(*args: Any, **kwargs: Any) -> Any:
        await asyncio.sleep(seconds)
        return await connect(*args, **kwargs)

    monkeypatch.setattr(loop, "connect_read_pipe", delayed)


def make_agent(
    stream: Script,
    *tools: AnyTool,
    registry: TaskRegistry | None = None,
    retry: RetryPolicy | None = None,
    environment: Environment | None = None,
    context_window: int | None = None,
    compaction: CompactionPolicy | None = None,
    **definition: Any,
) -> Agent:
    """用脚本模型装配一个 Agent；未显式给出 `tools=` 名称时选中全部传入的工具。"""
    runtime = AgentRuntime(
        model_resolver=StaticResolver(ScriptedCompletion(stream).resolved(context_window=context_window)),
        task_registry=registry or TaskRegistry(),
        tools=tools,
        retry=retry or RetryPolicy(),
        compaction=compaction or CompactionPolicy(),
    )
    definition.setdefault("tools", tuple(tool.name for tool in tools))
    return create_agent(AgentDefinition(name="test", **definition), runtime, environment=environment)


class EchoArgs(BaseModel):
    """echo 工具参数。"""

    value: str


class EchoTool(Tool[EchoArgs]):
    """原样返回参数的测试工具。"""

    name = "echo"
    description = "Echo the value."
    args_type = EchoArgs

    async def call(self, args: EchoArgs, ctx: ToolContext) -> str:
        """返回参数值。"""
        return args.value


def write_skill(
    skills: Path, name: str, description: str = "", body: str = "Follow these steps.", **extra: str
) -> Path:
    """在 skills 目录下写入 `<name>/SKILL.md`；description 缺省为 `Use for <name>.`，返回文件路径。"""
    fields = {"name": name, "description": description or f"Use for {name}.", **extra}
    path = skills / name / "SKILL.md"
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text("---\n" + "".join(f"{key}: {value}\n" for key, value in fields.items()) + f"---\n{body}\n")
    return path


def returned(result: object) -> dict[str, Any]:
    """断言 result 是 metadata 为 JSON 对象的 tool 消息（失败结果的错误码、后台任务的回执），并返回该对象。"""
    assert isinstance(result, Message) and result.role == "tool" and isinstance(result.metadata, dict)
    return cast(dict[str, Any], result.metadata)


async def invoke(tool: AnyTool, ctx: ToolContext, **args: Any) -> str:
    """按模型给出的 JSON 参数校验并调用工具，返回模型看到的文本。"""
    content = tool.to_content(await tool.call(tool.args_type.model_validate(args), ctx))
    assert isinstance(content, str)
    return content


async def invoke_output(tool: AnyTool, ctx: ToolContext, **args: Any) -> Any:
    """按模型给出的 JSON 参数校验并调用工具，返回类型化输出。"""
    return await tool.call(tool.args_type.model_validate(args), ctx)


def png(width: int = 2, height: int = 2, rows: list[bytes] | None = None) -> bytes:
    """纯 Python 编码的 8 位灰度 PNG；`rows` 给出每行像素，缺省为全白。"""
    import struct
    import zlib

    pixels = rows or [b"\xff" * width] * height

    def chunk(kind: bytes, data: bytes) -> bytes:
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))

    header = struct.pack(">IIBBBBB", len(pixels[0]), len(pixels), 8, 0, 0, 0, 0)
    body = zlib.compress(b"".join(b"\0" + row for row in pixels))
    return b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", header) + chunk(b"IDAT", body) + chunk(b"IEND", b"")


def agent_of(session: Session) -> Agent:
    """测试检查会话内部的上下文时使用；Session 不公开它的 Agent。"""
    return session._agent  # pyright: ignore[reportPrivateUsage]


@dataclass
class Relay:
    """把会话的记录与事件按顺序转发给打开之后挂上的观察者。"""

    observers: list[SessionObserver] = field(default_factory=list[SessionObserver])

    def record(self, record: SessionRecord) -> None:
        for observer in self.observers:
            observer.record(record)

    def emit(self, event: AgentEvent) -> None:
        for observer in self.observers:
            observer.emit(event)


class HookedSessions:
    """测试用的会话打开、关闭与删除：打开后对每个钩子 attach，关闭或删除后通知它们。"""

    def __init__(self, deps: SessionDeps, hooks: Sequence[SessionHook]) -> None:
        self.deps = deps
        self.hooks = tuple(hooks)
        self.open_sessions: dict[str, Session] = {}

    async def create(self, *, cwd: Path, agent: str) -> Session:
        relay = Relay()
        return self._attach(await Session.create(self.deps, cwd=cwd, agent=agent, observer=relay), relay)

    async def open(self, session_id: str) -> Session:
        relay = Relay()
        return self._attach(await Session.resume(self.deps, session_id, observer=relay), relay)

    async def close(self, session_id: str) -> None:
        if (session := self.open_sessions.pop(session_id, None)) is not None:
            await session.close()
            for hook in self.hooks:
                hook.closed(session_id, deleted=False)

    async def delete(self, session_id: str) -> None:
        if (session := self.open_sessions.pop(session_id, None)) is not None:
            await session.close()
        await self.deps.store.delete(session_id)
        for hook in self.hooks:
            hook.closed(session_id, deleted=True)

    async def close_all(self) -> None:
        for session_id in list(self.open_sessions):
            await self.close(session_id)

    def _attach(self, session: Session, relay: Relay) -> Session:
        relay.observers.extend(hook.attach(session.id, session.definition) for hook in self.hooks)
        self.open_sessions[session.id] = session
        return session


type Reply = Callable[[list[JsonObject], ScriptInfo], AsyncIterator[str | JsonObject]]


async def echo(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str | JsonObject]:
    """回答目前为止全部用户文本，以逗号连接。"""
    yield ",".join(user_texts(messages))


@dataclass
class Models:
    """按引用名解析的脚本模型；`replies` 可以在测试中替换，未登记的引用抛出 ModelConfigError。"""

    replies: dict[str, Reply] = field(default_factory=lambda: {"primary": echo})
    calls: list[tuple[str, list[str]]] = field(default_factory=list[tuple[str, list[str]]])

    async def resolve(self, ref: str) -> ResolvedModel:
        if ref not in self.replies:
            raise ModelConfigError(f"Model {ref} is not configured")

        async def stream(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str | JsonObject]:
            self.calls.append((ref, user_texts(messages)))
            async for chunk in self.replies[ref](messages, info):
                yield chunk

        return ScriptedCompletion(stream).resolved()

    async def aclose(self) -> None:
        return None


def status_error(status: int, text: str):
    """构造真正的 SDK 状态异常，不发起请求。"""
    import httpx
    from openai import APIStatusError

    return APIStatusError(
        text,
        response=httpx.Response(status, request=httpx.Request("POST", "https://example.invalid/v1/responses")),
        body={"message": text},
    )


def output(item: JsonObject | str, usage: ResponseUsage | None = None, **meta: Any) -> Message:
    """为单个输出 item 配置一次请求的元数据。"""
    if isinstance(item, str):
        item = {"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": item}]}
    return Message.model_validate(
        {"item": item, "meta": ItemMeta(run_id="run", response_id=uuid4().hex, usage=usage, **meta)}
    )


def _db_path(target: Any) -> Path:
    return target if isinstance(target, Path) else target.home / "ello.db"


def db_query(target: Any, query: str, params: tuple[Any, ...] = ()) -> list[sqlite3.Row]:
    """在测试中以只读短连接查询 ello.db 并返回全部行。"""
    with contextlib.closing(sqlite3.connect(_db_path(target))) as conn:
        conn.row_factory = sqlite3.Row
        return conn.execute(query, params).fetchall()


def db_one(target: Any, query: str, params: tuple[Any, ...] = ()) -> sqlite3.Row | None:
    """在测试中以只读短连接查询 ello.db 并返回首行。"""
    with contextlib.closing(sqlite3.connect(_db_path(target))) as conn:
        conn.row_factory = sqlite3.Row
        return conn.execute(query, params).fetchone()


def db_scalar(target: Any, query: str, params: tuple[Any, ...] = ()) -> Any:
    """在测试中查询 ello.db 单值结果。"""
    row = db_one(target, query, params)
    return row[0] if row is not None else None


def db_exec(target: Any, query: str, params: tuple[Any, ...] = ()) -> None:
    """在测试中执行 ello.db 写入或清理语句。"""
    with contextlib.closing(sqlite3.connect(_db_path(target))) as conn:
        conn.execute(query, params)
        conn.commit()
