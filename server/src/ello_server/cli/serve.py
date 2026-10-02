"""`ello-server serve --profile local`：本机 Server 进程的启动与收尾。"""

import argparse
import asyncio
import sys
from collections.abc import Sequence

from loguru import logger

from ello_server.assembly import LOCAL, Assembly, Paths, build
from ello_server.config import ElloConfig
from ello_server.daemon import (
    InstanceLock,
    InstanceLockedError,
    ShutdownController,
    prepare_run_dir,
    prepare_socket_path,
)
from ello_server.engine import Engine
from ello_server.environment import Environment
from ello_server.protocol import ProtocolServer, ServerContext
from ello_server.transport import TransportServer

LOCKED = 3


class _SetupError(Exception):
    """监听前的配置、路径或权限错误；以退出码 2 结束。"""


def serve_main(argv: Sequence[str]) -> int:
    """解析参数并运行本机 Server；返回退出码。"""
    parser = argparse.ArgumentParser(prog="ello-server serve")
    parser.add_argument("--profile", required=True, choices=["local"])
    parser.parse_args(argv)
    paths = Paths.from_env()
    try:
        prepare_run_dir(paths.run)
        lock = InstanceLock.acquire(paths.daemon_lock)
    except InstanceLockedError as exc:
        print(f"error: {exc}", file=sys.stderr)
        return LOCKED
    except OSError as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 2
    try:
        try:
            assembly = build(LOCAL, paths)
        except (ValueError, OSError) as exc:
            print(f"error: {exc}", file=sys.stderr)
            return 2
        try:
            asyncio.run(_serve(assembly, paths, lock))
        except _SetupError as exc:
            print(f"error: {exc}", file=sys.stderr)
            return 2
        return 0
    finally:
        lock.release()


async def _serve(assembly: Assembly, paths: Paths, lock: InstanceLock) -> None:
    engine = Engine(assembly.deps, assembly.state)
    controller = ShutdownController()
    protocol: ProtocolServer | None = None
    transport: TransportServer | None = None
    stopped = False
    listening = False
    try:
        await assembly.store.recover()
        await engine.start()
        controller.install_signals(asyncio.get_running_loop())
        protocol = ProtocolServer(_context(assembly, paths, engine, lock, controller))
        await protocol.start()
        transport = TransportServer(protocol)
        try:
            prepare_socket_path(paths.daemon_socket)
            await transport.listen_unix(paths.daemon_socket)
        except (ValueError, OSError) as exc:
            raise _SetupError(str(exc)) from exc
        listening = True
        logger.info(
            "daemon ready (pid={}, daemon_id={}, socket={})",
            lock.identity.pid,
            lock.identity.daemon_id,
            paths.daemon_socket,
        )
        await controller.run(engine)
        stopped = True
    finally:
        if not stopped:
            await engine.stop()
        # 先删 socket：新的 Launcher 立即看到“未运行”；删除发生在持有实例锁期间，删掉的一定是本进程的 socket。
        if listening:
            paths.daemon_socket.unlink(missing_ok=True)
        if transport is not None:
            await transport.aclose()
        if protocol is not None:
            await protocol.aclose()
        await assembly.close()
        logger.info("daemon stopped")


def _context(
    assembly: Assembly, paths: Paths, engine: Engine, lock: InstanceLock, controller: ShutdownController
) -> ServerContext:
    async def config_for(environment: Environment | None) -> ElloConfig:
        return assembly.config if environment is None else await assembly.config_for(environment)

    return ServerContext(
        engine=engine,
        state=assembly.state,
        store=assembly.deps.store,
        environment=assembly.deps.environment,
        config_for=config_for,
        user_dir=paths.home,
        tools=assembly.tools,
        default_agent=LOCAL.default_agent,
        default_cwd=None,
        daemon_id=lock.identity.daemon_id,
        ello_home=paths.home.resolve(),
        shutdown=controller,
    )
