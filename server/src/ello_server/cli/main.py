"""`ello-server exec`：非交互地执行一轮输入，可恢复会话继续对话。

退出码：运行完成 0，运行失败 1，参数或配置错误 2，Ctrl-C 取消 130。
"""

import argparse
import asyncio
import os
import signal
import sys
from collections.abc import Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import TextIO

from ello_server.agent import AgentRuntime, BuiltinCatalog
from ello_server.agent.events import AgentEvent, RunCancelled, RunCompleted, TerminalEvent
from ello_server.config import ElloConfig
from ello_server.environment import LocalEnvironment
from ello_server.errors import ElloError
from ello_server.models.resolver import CatalogResolver
from ello_server.observability import configure_logging
from ello_server.session import JsonlSessionStore, Session, SessionDeps, fixed_runtime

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
    # TODO: 由装配根的 Paths.from_env 给出 home。
    home = Path(os.environ.get("ELLO_HOME") or Path.home() / ".ello")
    try:
        config = ElloConfig.load(home / "config.toml")
    except ValueError as exc:
        print(exc, file=sys.stderr)
        return EXIT_USAGE
    configure_logging(home / "logs" / "ello.log")
    runtime = AgentRuntime(
        model_resolver=CatalogResolver(config.models, config.roles),
        retry=config.model_retry,
        compaction=config.context,
        user_dir=home,
    )
    deps = SessionDeps(
        store=JsonlSessionStore(home / "sessions"),
        environment=LocalEnvironment,
        definitions=BuiltinCatalog(),
        runtime=fixed_runtime(runtime),
    )
    return asyncio.run(run_exec(args, deps, default_agent=BUILTIN_AGENT))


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
    except (ElloError, ValueError, OSError) as exc:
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
