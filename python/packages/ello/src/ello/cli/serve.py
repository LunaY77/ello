"""`ello-server serve --profile local|remote`：Server 进程的启动与收尾。

`local` 是本机 daemon：Unix socket（`run/daemon.sock`），不认证。`remote` 在 `[remote]` 配置的地址上监听
TCP 上的 WebSocket（`/ws`），握手必须带 token，执行目录缺省为 workspace，可以同源提供 App 的 Web 构建产物。
两者共用实例锁、Engine、ShutdownController 与收尾顺序。
"""

import argparse
import asyncio
import os
import ssl
import sys
from collections.abc import Sequence
from dataclasses import dataclass
from pathlib import Path

from loguru import logger

from ello.assembly import LOCAL, REMOTE, Assembly, Paths, Profile, build
from ello.config import ElloConfig, RemoteSettings
from ello.daemon import (
    InstanceLock,
    InstanceLockedError,
    ShutdownController,
    ShutdownMode,
    prepare_run_dir,
    prepare_socket_path,
)
from ello.memory import MEMORY_STOP_TIMEOUT
from ello.protocol import Authenticator, ProtocolServer, ServerContext, StaticTokenAuthenticator
from ello.runtime import Engine
from ello.transport import WS_PATH, TransportServer
from ello_agent.environment import Environment

LOCKED = 3
PROFILES: dict[str, Profile] = {"local": LOCAL, "remote": REMOTE}


class _SetupError(Exception):
    """监听前的配置、路径或权限错误；以退出码 2 结束。"""


@dataclass(frozen=True)
class _Remote:
    """远端监听在启动前解析好的参数。"""

    settings: RemoteSettings
    authenticator: Authenticator
    tls: ssl.SSLContext | None


def serve_main(argv: Sequence[str]) -> int:
    """解析参数并运行 Server；返回退出码（0 正常、2 配置或监听错误、3 同一 ELLO_HOME 已有实例）。"""
    parser = argparse.ArgumentParser(prog="ello-server serve")
    parser.add_argument("--profile", required=True, choices=sorted(PROFILES))
    args = parser.parse_args(argv)
    profile = PROFILES[args.profile]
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
            assembly = build(profile, paths)
            remote = _remote(assembly.config) if profile is REMOTE else None
        except (ValueError, OSError, _SetupError) as exc:
            print(f"error: {exc}", file=sys.stderr)
            return 2
        try:
            asyncio.run(_serve(assembly, paths, lock, remote))
        except _SetupError as exc:
            print(f"error: {exc}", file=sys.stderr)
            return 2
        return 0
    finally:
        lock.release()


def _remote(config: ElloConfig) -> _Remote:
    """`[remote]` 配置、访问 token 与 TLS 证书；任何一项缺失或不可用都在监听前失败。"""
    settings = config.remote
    if settings is None:
        raise _SetupError("--profile remote requires a [remote] section in config.toml")
    if not settings.workspace.is_dir():
        raise _SetupError(f"remote.workspace is not a directory: {settings.workspace}")
    token = os.environ.get(settings.token_env, "")
    if not token:
        raise _SetupError(f"Set the remote access token in the {settings.token_env} environment variable")
    try:
        authenticator = StaticTokenAuthenticator(token)
    except ValueError as exc:
        raise _SetupError(str(exc)) from exc
    tls: ssl.SSLContext | None = None
    if settings.tls_cert is not None and settings.tls_key is not None:
        tls = ssl.create_default_context(ssl.Purpose.CLIENT_AUTH)
        try:
            tls.load_cert_chain(settings.tls_cert, settings.tls_key)
        except (OSError, ssl.SSLError) as exc:
            raise _SetupError(f"Cannot load remote.tls_cert / remote.tls_key: {exc}") from exc
    if settings.app_dir is not None and not (settings.app_dir / "index.html").is_file():
        raise _SetupError(f"remote.app_dir has no index.html: {settings.app_dir}")
    return _Remote(settings, authenticator, tls)


async def _serve(assembly: Assembly, paths: Paths, lock: InstanceLock, remote: _Remote | None) -> None:
    engine = Engine(assembly.deps, assembly.stores.queue, hooks=assembly.hooks)
    controller = ShutdownController()
    protocol: ProtocolServer | None = None
    transport: TransportServer | None = None
    stopped = False
    listening = False
    port = 0
    mode: ShutdownMode = "force"
    try:
        await engine.start()
        if assembly.memory is not None:
            await assembly.memory.start()
        controller.install_signals(asyncio.get_running_loop())
        protocol = ProtocolServer(_context(assembly, paths, engine, lock, controller, remote))
        await protocol.start()
        transport = TransportServer(protocol)
        try:
            if remote is None:
                prepare_socket_path(paths.daemon_socket)
                await transport.listen_unix(paths.daemon_socket)
            else:
                port = await transport.listen_tcp(
                    remote.settings.host, remote.settings.port, ssl=remote.tls, app_dir=remote.settings.app_dir
                )
        except (ValueError, OSError) as exc:
            raise _SetupError(str(exc)) from exc
        listening = True
        if remote is None:
            logger.info(
                "daemon ready (pid={}, daemon_id={}, socket={})",
                lock.identity.pid,
                lock.identity.daemon_id,
                paths.daemon_socket,
            )
        else:
            scheme = "wss" if remote.tls is not None else "ws"
            # 启动脚本与测试按这一行等待就绪（端口为 0 时由系统分配）。
            print(f"listening on {scheme}://{remote.settings.host}:{port}{WS_PATH}", file=sys.stderr, flush=True)
            logger.info(
                "remote server ready (pid={}, daemon_id={}, url={}://{}:{}{}, workspace={})",
                lock.identity.pid,
                lock.identity.daemon_id,
                scheme,
                remote.settings.host,
                port,
                WS_PATH,
                remote.settings.workspace,
            )
        mode = await controller.run(engine)
        stopped = True
    finally:
        if not stopped:
            await engine.stop()
        # 先删 socket：新的 Launcher 立即看到“未运行”；删除发生在持有实例锁期间，删掉的一定是本进程的 socket。
        if listening and remote is None:
            paths.daemon_socket.unlink(missing_ok=True)
        if transport is not None:
            await transport.aclose()
        if protocol is not None:
            await protocol.aclose()
        # Engine 关闭会话时已为每个会话调度一次补抽；没跑完的记进 pending，下次启动继续。
        if assembly.memory is not None:
            await assembly.memory.drain(MEMORY_STOP_TIMEOUT if mode == "drain" else 0)
        await assembly.close()
        logger.info("server stopped")


def _context(
    assembly: Assembly,
    paths: Paths,
    engine: Engine,
    lock: InstanceLock,
    controller: ShutdownController,
    remote: _Remote | None,
) -> ServerContext:
    async def config_for(environment: Environment | None) -> ElloConfig:
        return assembly.config if environment is None else await assembly.config_for(environment)

    workspace: Path | None = remote.settings.workspace.resolve() if remote is not None else None
    return ServerContext(
        engine=engine,
        store=assembly.deps.store,
        environment=assembly.deps.environment,
        config_for=config_for,
        library=assembly.library,
        tools=assembly.tools,
        default_agent=(REMOTE if remote is not None else LOCAL).default_agent,
        default_cwd=workspace,
        daemon_id=lock.identity.daemon_id,
        ello_home=paths.home.resolve(),
        shutdown=controller,
        authenticator=remote.authenticator if remote is not None else None,
    )
