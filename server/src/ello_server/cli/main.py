"""`ello-server exec`：非交互地执行一轮输入，可恢复会话继续对话。

退出码：运行完成 0，运行失败 1，参数或配置错误 2，Ctrl-C 取消 130。
"""

import argparse
import asyncio
import signal
import sys
from collections.abc import Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import TextIO

from sqlalchemy.exc import OperationalError

from ello_server.agent.events import AgentEvent, RunCancelled, RunCompleted, TerminalEvent
from ello_server.assembly import LOCAL, Assembly, Paths, build
from ello_server.errors import ElloError
from ello_server.session import Session, SessionDeps

from .render import HumanRenderer, JsonRenderer, Renderer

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
    """经装配根取得依赖并执行一轮输入，返回退出码。"""
    args = parse_args(sys.argv[2:] if argv is None else argv)
    try:
        assembly = build(LOCAL, Paths.from_env())
    except ValueError as exc:
        print(exc, file=sys.stderr)
        return EXIT_USAGE
    except (OSError, OperationalError) as exc:
        print(f"error: {exc}", file=sys.stderr)
        return EXIT_USAGE
    return asyncio.run(_run(args, assembly))


async def _run(args: ExecArgs, assembly: Assembly) -> int:
    try:
        return await run_exec(args, assembly.deps, default_agent=assembly.profile.default_agent)
    finally:
        await assembly.close()


async def run_exec(
    args: ExecArgs,
    deps: SessionDeps,
    *,
    default_agent: str,
    stdout: TextIO = sys.stdout,
    stderr: TextIO = sys.stderr,
) -> int:
    """以给定依赖执行一轮输入；Ctrl-C 取消当前运行，已写入的会话内容保留。

    `default_agent` 是未给 `--agent` 时新会话使用的定义 ref。
    """
    try:
        session = await _open(args, deps, default_agent)
    except ElloError as exc:
        print(f"error: {exc} ({exc.code.name}, {exc.code.value})", file=stderr)
        return EXIT_USAGE
    except (ValueError, OSError) as exc:
        print(f"error: {exc}", file=stderr)
        return EXIT_USAGE
    renderer: Renderer = (
        JsonRenderer(stdout, stderr, session.agent.definition.name) if args.json else HumanRenderer(stdout, stderr)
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


async def _open(args: ExecArgs, deps: SessionDeps, default_agent: str) -> Session:
    agent = str(args.agent.resolve()) if args.agent else None
    if args.resume:
        return await Session.resume(deps, args.resume, agent=agent, model=args.model)
    return await Session.create(deps, cwd=args.cwd or Path.cwd(), agent=agent or default_agent, model=args.model)
