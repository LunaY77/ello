"""常驻服务入口；实例锁覆盖启动恢复、监听和停机。"""

import argparse
import asyncio
import contextlib
import ipaddress
import os
import secrets
import signal
import sys
import tempfile
from pathlib import Path

import uvicorn
from loguru import logger

from ello.api import create_app
from ello.assembly import Paths, build
from ello.core.lock import InstanceLock, InstanceLockedError
from ello.core.settings import resolve_env_ref
from ello.services.shell import Shell
from ello_agent.errors import ElloError


def token_file(path: Path, override: str | None) -> str:
    existing = path.read_text().strip() if path.is_file() and not path.is_symlink() else None
    token = override or existing or secrets.token_urlsafe(32)
    if not token.isascii() or not token.isprintable() or any(c.isspace() for c in token):
        raise ValueError("API token 无效")
    if token != existing or path.stat().st_mode & 0o077:
        with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as tmp:
            tmp.write((token + "\n").encode())
            tmp.flush()
            os.fsync(tmp.fileno())
        os.replace(tmp.name, path)
    return token


class Server(uvicorn.Server):
    @contextlib.contextmanager
    def capture_signals(self):
        yield


async def serve(paths: Paths) -> None:
    assembly = build(paths)
    api = assembly.config.api
    if not api.allow_remote and api.host != "localhost":
        try:
            local = ipaddress.ip_address(api.host).is_loopback
        except ValueError:
            local = False
        if not local:
            raise ValueError("非回环监听必须开启 allow_remote")
    shell = Shell(assembly)
    token = token_file(paths.run / "api.token", resolve_env_ref(f"${{{api.token_env}}}") or None)
    assembly.credentials.values.add(token)
    app = create_app(shell, token)
    server = Server(
        uvicorn.Config(
            app,
            host=api.host,
            port=api.port,
            access_log=False,
            log_level="warning",
            lifespan="off",
            timeout_graceful_shutdown=1,
        )
    )
    await shell.start()
    logger.info("外壳已完成启动恢复，准备监听 {}:{}", api.host, api.port)
    loop = asyncio.get_running_loop()
    signal_received = asyncio.Event()

    def stop():
        shell.drain()
        signal_received.set()

    for sig in (signal.SIGTERM, signal.SIGINT):
        loop.add_signal_handler(sig, stop)
    serving = asyncio.create_task(server.serve())
    waiting = asyncio.create_task(signal_received.wait())
    try:
        await asyncio.wait([waiting, serving, *shell.loops], return_when=asyncio.FIRST_COMPLETED)
        shell.drain()
        await shell.worker.stop_external()
        done, _ = await asyncio.wait([shell.loops[0]], timeout=assembly.config.recovery.shutdown_grace_seconds)
        if not done:
            # 不向内核注入取消；保留 running 行与未结束的记录供下次恢复。
            os._exit(0)
        server.should_exit = True
        await serving
        await shell.close()
    finally:
        waiting.cancel()
        await asyncio.gather(waiting, return_exceptions=True)
        for sig in (signal.SIGTERM, signal.SIGINT):
            loop.remove_signal_handler(sig)


def main() -> None:
    parser = argparse.ArgumentParser(prog="ello")
    parser.add_argument("command", choices=["serve", "token"])
    command = parser.parse_args().command
    paths = Paths(Paths.from_env().home.resolve())
    try:
        if command == "token":
            print((paths.run / "api.token").read_text().strip())
            return
        paths.run.mkdir(parents=True, exist_ok=True)
        lock = InstanceLock.acquire(paths.instance_lock)
        try:
            asyncio.run(serve(paths))
        finally:
            lock.release()
    except (OSError, ValueError, InstanceLockedError, ElloError) as exc:
        print(str(exc), file=sys.stderr)
        raise SystemExit(1) from None
