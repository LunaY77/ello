"""测试共用的 Agent 装配辅助与测试工具。"""

import asyncio
import contextlib
import os
import signal
from collections.abc import AsyncIterator, Callable
from pathlib import Path
from typing import Any, cast

import pytest
from pydantic import BaseModel
from pydantic_ai.messages import ModelMessage, ToolReturnPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCall, DeltaToolCalls, FunctionModel

from ello_server.agent import Agent, AgentDefinition, AgentRuntime, CompactionPolicy, create_agent
from ello_server.agent.tasks import TaskRegistry
from ello_server.agent.tools import AnyTool, Tool, ToolContext
from ello_server.environment import Environment
from ello_server.models import RetryPolicy, StaticResolver
from ello_server.session import Session

type StreamFunction = Callable[[list[ModelMessage], AgentInfo], AsyncIterator[str | DeltaToolCalls]]


async def wait_gone(pid: int) -> None:
    """等待进程消失；超过 5 秒则失败。"""
    for _ in range(100):
        try:
            os.kill(pid, 0)
        except ProcessLookupError:
            return
        await asyncio.sleep(0.05)
    raise AssertionError(f"process {pid} still alive")


def marker_pids(marker: str) -> list[int]:
    """argv[0] 为 marker 的进程（由 `exec -a <marker> ...` 启动）；只适用于有 /proc 的系统。"""
    found: list[int] = []
    for entry in Path("/proc").iterdir():
        if not entry.name.isdigit():
            continue
        try:
            argv0 = (entry / "cmdline").read_bytes().split(b"\0", 1)[0]
        except OSError:
            continue  # 进程在扫描期间退出
        if argv0 == marker.encode():
            found.append(int(entry.name))
    return found


async def wait_marker(marker: str) -> int:
    """等待 argv[0] 为 marker 的进程出现并返回其 pid；5 秒内没有出现则失败。"""
    for _ in range(250):
        if pids := marker_pids(marker):
            return pids[0]
        await asyncio.sleep(0.02)
    raise AssertionError(f"no process named {marker}")


def kill_markers(*markers: str) -> None:
    """SIGKILL 仍然存活的 marker 进程；测试失败时清理现场。"""
    for marker in markers:
        for pid in marker_pids(marker):
            with contextlib.suppress(ProcessLookupError):
                os.kill(pid, signal.SIGKILL)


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


def tool_call(name: str, args: str = "{}", call_id: str = "call") -> DeltaToolCalls:
    """FunctionModel 流中的一个完整工具调用。"""
    return {0: DeltaToolCall(name=name, json_args=args, tool_call_id=call_id)}


def make_agent(
    stream: StreamFunction,
    *tools: AnyTool,
    registry: TaskRegistry | None = None,
    retry: RetryPolicy | None = None,
    environment: Environment | None = None,
    context_window: int | None = None,
    compaction: CompactionPolicy | None = None,
    **definition: Any,
) -> Agent:
    """用 FunctionModel 装配一个 Agent；未显式给出 `tools=` 名称时选中全部传入的工具。"""
    runtime = AgentRuntime(
        model_resolver=StaticResolver(FunctionModel(stream_function=stream), context_window=context_window),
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


def returned(part: object) -> dict[str, Any]:
    """断言 part 是内容为 JSON 对象的 ToolReturnPart，并返回该对象。"""
    assert isinstance(part, ToolReturnPart) and isinstance(part.content, dict)
    return cast(dict[str, Any], part.content)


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
