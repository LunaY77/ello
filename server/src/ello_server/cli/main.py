"""`ello-server exec`：非交互地执行一轮输入，可恢复会话继续对话。

退出码：运行完成 0，运行失败 1，参数或配置错误 2，Ctrl-C 取消 130。
"""

import argparse
import asyncio
import signal
import sys
import tomllib
from collections.abc import Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import TextIO

from pydantic import ValidationError

from ello_server.agent import AgentRuntime, load_agent_definition, load_builtin_definition
from ello_server.agent.events import AgentEvent, RunCancelled, RunCompleted, TerminalEvent
from ello_server.config import ElloConfig, ello_home
from ello_server.errors import ElloError
from ello_server.models.resolver import CatalogResolver
from ello_server.observability import configure_logging
from ello_server.session import Session

from .render import HumanRenderer, JsonRenderer, Renderer

BUILTIN_AGENT = "ello"
EXIT_OK, EXIT_FAILED, EXIT_USAGE, EXIT_CANCELLED = 0, 1, 2, 130


@dataclass(frozen=True)
class ExecArgs:
    """`exec` 子命令的参数。"""

    prompt: str
    cwd: Path | None
    resume: str | None
    agent: Path | None
    model: str | None
    json: bool


def parse_args(argv: Sequence[str]) -> ExecArgs:
    """解析 `exec` 之后的参数；非法参数以退出码 2 结束进程。"""
    parser = argparse.ArgumentParser(prog="ello-server exec", description="Run one turn of the Ello coding agent.")
    parser.add_argument("prompt")
    parser.add_argument("--cwd", type=Path, help="working directory (default: current directory)")
    parser.add_argument("--resume", metavar="SESSION_ID", help="resume a session and add this turn")
    parser.add_argument("--agent", type=Path, metavar="FILE", help="agent definition file (default: builtin ello)")
    parser.add_argument("--model", metavar="REF", help="override the model reference of the definition")
    parser.add_argument("--json", action="store_true", help="print each event as one JSON line")
    namespace = parser.parse_args(argv)
    if namespace.resume and namespace.cwd:
        parser.error("--cwd cannot be used with --resume; the session keeps its working directory")
    return ExecArgs(namespace.prompt, namespace.cwd, namespace.resume, namespace.agent, namespace.model, namespace.json)


def main(argv: Sequence[str] | None = None) -> int:
    """读取配置、装配运行时并执行一轮输入，返回退出码。"""
    args = parse_args(sys.argv[2:] if argv is None else argv)
    try:
        config = ElloConfig.load()
    except (ValidationError, tomllib.TOMLDecodeError) as exc:
        print(f"Invalid {ello_home() / 'config.toml'}:\n{exc}", file=sys.stderr)
        return EXIT_USAGE
    configure_logging()
    runtime = AgentRuntime(
        model_resolver=CatalogResolver(config),
        retry=config.model_retry,
        compaction=config.context,
        home=ello_home(),
    )
    return asyncio.run(run_exec(args, runtime))


async def run_exec(
    args: ExecArgs, runtime: AgentRuntime, stdout: TextIO = sys.stdout, stderr: TextIO = sys.stderr
) -> int:
    """在给定运行时上执行一轮输入；Ctrl-C 取消当前运行，已写入的会话内容保留。"""
    try:
        session = await _open(args, runtime)
    except (ElloError, ValueError, OSError) as exc:
        print(f"error: {exc}", file=stderr)
        return EXIT_USAGE
    renderer: Renderer = (
        JsonRenderer(stdout, stderr, session.agent.definition.name)
        if args.json
        else HumanRenderer(stdout, stderr, Path(session.header.cwd))
    )
    loop = asyncio.get_running_loop()
    loop.add_signal_handler(signal.SIGINT, lambda: loop.create_task(session.agent.cancel()))
    terminal: AgentEvent | None = None
    try:
        async with session:
            async for event in session.stream(args.prompt):
                renderer.render(event)
                if isinstance(event, TerminalEvent):
                    terminal = event
    finally:
        loop.remove_signal_handler(signal.SIGINT)
    renderer.finish(session.id, terminal)
    if isinstance(terminal, RunCompleted):
        return EXIT_OK
    return EXIT_CANCELLED if isinstance(terminal, RunCancelled) else EXIT_FAILED


async def _open(args: ExecArgs, runtime: AgentRuntime) -> Session:
    definition = load_agent_definition(args.agent) if args.agent else None
    if args.resume:
        return await Session.resume(args.resume, runtime=runtime, definition=definition, model=args.model)
    agent = str(args.agent.resolve()) if args.agent else BUILTIN_AGENT
    definition = definition or load_builtin_definition(BUILTIN_AGENT)
    if args.model:
        definition = definition.model_copy(update={"model": args.model})
    return await Session.create(cwd=args.cwd or Path.cwd(), definition=definition, runtime=runtime, agent=agent)
