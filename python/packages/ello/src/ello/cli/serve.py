"""Ello 命令行入口：服务托管、Token 读取、数据库迁移、配置校验与环境诊断。"""

import asyncio
import contextlib
import ipaddress
import os
import secrets
import shutil
import signal
import stat
import tempfile
from collections.abc import AsyncGenerator, Generator
from contextlib import asynccontextmanager
from pathlib import Path
from typing import Any

import typer
import uvicorn
from loguru import logger

from ello.api import create_app
from ello.assembly import Paths, build
from ello.cli.agent_cli import register_agent_cli
from ello.cli.swarm_cli import register_swarm_cli
from ello.core.lock import InstanceLock, InstanceLockedError
from ello.core.settings import ElloConfig, resolve_env_ref
from ello.db import Database
from ello.services.shell import Shell
from ello_agent.errors import ElloError

app = typer.Typer(name="ello", help="Ello 常驻服务与运维命令行工具。", no_args_is_help=True)
db_app = typer.Typer(name="db", help="控制面数据库管理。")
config_app = typer.Typer(name="config", help="配置检查与校验。")
app.add_typer(db_app, name="db")
app.add_typer(config_app, name="config")
register_agent_cli(app)
register_swarm_cli(app)


def _paths_from_env() -> Paths:
    return Paths(Paths.from_env().home.resolve())


def _validate_listen_host(host: str, allow_remote: bool) -> None:
    if allow_remote or host == "localhost":
        return
    try:
        local = ipaddress.ip_address(host).is_loopback
    except ValueError:
        local = False
    if not local:
        raise ValueError("非回环监听必须开启 allow_remote")


def token_file(path: Path, override: str | None) -> str:
    """读取或生成 API Bearer Token，并以 0600 权限原子落盘。"""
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


class _SignalLessServer(uvicorn.Server):
    """由外层事件循环统一接管 SIGTERM/SIGINT，避免 Uvicorn 退出时重抛信号。"""

    @contextlib.contextmanager
    def capture_signals(self) -> Generator[None]:
        yield


async def _graceful_stop(shell: Shell, server: uvicorn.Server, grace: float) -> None:
    shell.drain()
    await shell.worker.stop_external(timeout=grace)
    worker_task = shell.supervisor.task("worker")
    if worker_task is not None and not worker_task.done():
        await asyncio.wait([worker_task], timeout=grace)
    server.should_exit = True


def _make_lifespan(shell: Shell, server: uvicorn.Server, host: str, port: int, grace: float) -> Any:
    shutdown_task: list[asyncio.Task[None]] = []

    def on_signal() -> None:
        shell.drain()
        if not shutdown_task:
            shutdown_task.append(asyncio.create_task(_graceful_stop(shell, server, grace), name="graceful-shutdown"))

    @asynccontextmanager
    async def lifespan(_app: Any) -> AsyncGenerator[None]:
        await shell.start()
        logger.info("Ello 服务已完成启动恢复，准备监听 {}:{}", host, port)
        loop = asyncio.get_running_loop()
        for sig in (signal.SIGTERM, signal.SIGINT):
            loop.add_signal_handler(sig, on_signal)
        try:
            yield
        finally:
            for sig in (signal.SIGTERM, signal.SIGINT):
                loop.remove_signal_handler(sig)
            if shutdown_task and not shutdown_task[0].done():
                shutdown_task[0].cancel()
                await asyncio.gather(shutdown_task[0], return_exceptions=True)
            await shell.close()

    return lifespan


async def serve(paths: Paths) -> None:
    """装配 Ello 服务并通过 FastAPI lifespan 与 Supervisor 运行常驻服务。"""
    assembly = build(paths)
    api = assembly.config.api
    _validate_listen_host(api.host, api.allow_remote)
    shell = Shell(assembly)
    token = token_file(paths.run / "api.token", resolve_env_ref(f"${{{api.token_env}}}") or None)
    assembly.credentials.values.add(token)

    asgi_app = create_app(shell, token)
    server = _SignalLessServer(
        uvicorn.Config(
            asgi_app,
            host=api.host,
            port=api.port,
            access_log=False,
            log_level="warning",
            timeout_graceful_shutdown=1,
        )
    )

    def on_fatal(name: str, exc: BaseException | None) -> None:
        logger.error("核心服务 {} 异常触发优雅停机: {}", name, exc)
        server.should_exit = True

    shell.on_fatal = on_fatal
    asgi_app.router.lifespan_context = _make_lifespan(
        shell, server, api.host, api.port, assembly.config.recovery.shutdown_grace_seconds
    )
    await server.serve()
    if shell.supervisor.fatal_error is not None:
        raise shell.supervisor.fatal_error


async def _migrate(paths: Paths) -> None:
    db = Database(paths.home)
    try:
        await db.init()
    finally:
        await db.close()


async def _doctor_checks(paths: Paths) -> list[tuple[str, bool, str]]:
    results: list[tuple[str, bool, str]] = []
    results.append(("home", paths.home.is_dir(), f"ELLO_HOME={paths.home}"))
    try:
        config = ElloConfig.load(paths.config)
        _validate_listen_host(config.api.host, config.api.allow_remote)
        results.append(("config", True, f"listen={config.api.host}:{config.api.port} models={config.models.source}"))
    except (OSError, ValueError, ElloError) as exc:
        results.append(("config", False, str(exc)))
        config = None

    try:
        free = InstanceLock.is_free(paths.instance_lock)
        holder = None if free else InstanceLock.read_identity(paths.instance_lock)
        detail = "空闲" if free else f"已被占用 (pid={holder.pid if holder else 'unknown'})"
        results.append(("lock", True, detail))
    except OSError as exc:
        results.append(("lock", False, str(exc)))

    token_path = paths.run / "api.token"
    if token_path.is_file():
        mode = stat.S_IMODE(token_path.stat().st_mode)
        ok = (mode & 0o077) == 0
        results.append(("token", ok, f"mode={oct(mode)}"))
    else:
        results.append(("token", True, "尚未生成（首次 serve 时创建）"))

    try:
        await _migrate(paths)
        results.append(("db", True, f"ok ({paths.home / 'ello.db'})"))
    except Exception as exc:  # noqa: BLE001  # 诊断命令需汇总全部检查结果
        results.append(("db", False, f"{type(exc).__name__}: {exc}"))

    if config is not None:
        try:
            resolver = config.models.resolver(paths.home)
            resolved = await resolver.resolve("primary")
            results.append(("models", True, f"primary={resolved.name}"))
        except Exception as exc:  # noqa: BLE001  # 诊断命令需汇总全部检查结果
            results.append(("models", False, f"{type(exc).__name__}: {exc}"))

    rg_path = shutil.which("rg", path=os.pathsep.join(filter(None, [str(paths.run / "bin"), os.environ.get("PATH")])))
    results.append(("rg", rg_path is not None, rg_path or "未找到 rg"))
    return results


@app.command("serve")
def serve_cmd() -> None:
    """启动 Ello 常驻控制面服务。"""
    paths = _paths_from_env()
    try:
        paths.run.mkdir(parents=True, exist_ok=True)
        lock = InstanceLock.acquire(paths.instance_lock)
        try:
            asyncio.run(serve(paths))
        finally:
            lock.release()
    except (OSError, ValueError, InstanceLockedError, ElloError) as exc:
        typer.echo(str(exc), err=True)
        raise typer.Exit(code=1) from None
    except Exception as exc:  # noqa: BLE001  # 致命循环异常统一以非零退出码结束
        typer.echo(f"服务异常退出: {exc}", err=True)
        raise typer.Exit(code=1) from None


@app.command("token")
def token_cmd() -> None:
    """打印当前实例的 API Bearer Token。"""
    paths = _paths_from_env()
    try:
        typer.echo((paths.run / "api.token").read_text().strip())
    except OSError as exc:
        typer.echo(str(exc), err=True)
        raise typer.Exit(code=1) from None


@db_app.command("migrate")
def db_migrate_cmd() -> None:
    """执行控制面数据库 Alembic 迁移。"""
    paths = _paths_from_env()
    try:
        paths.home.mkdir(parents=True, exist_ok=True)
        asyncio.run(_migrate(paths))
        typer.echo(f"数据库迁移完成: {paths.home / 'ello.db'}")
    except (OSError, ValueError, ElloError) as exc:
        typer.echo(str(exc), err=True)
        raise typer.Exit(code=1) from None


@config_app.command("check")
def config_check_cmd() -> None:
    """校验 Ello 配置文件与监听安全策略。"""
    paths = _paths_from_env()
    try:
        config = ElloConfig.load(paths.config)
        _validate_listen_host(config.api.host, config.api.allow_remote)
        typer.echo(
            f"配置有效: host={config.api.host}:{config.api.port} "
            f"models={config.models.source} memory={config.memory.enabled}"
        )
    except (OSError, ValueError, ElloError) as exc:
        typer.echo(str(exc), err=True)
        raise typer.Exit(code=1) from None


@app.command("doctor")
def doctor_cmd() -> None:
    """检查运行环境、配置、锁状态、数据库与配置来源。"""
    paths = _paths_from_env()
    checks = asyncio.run(_doctor_checks(paths))
    failed = False
    for name, ok, detail in checks:
        status = "OK" if ok else "FAIL"
        if not ok:
            failed = True
        typer.echo(f"[{status}] {name}: {detail}")
    if failed:
        raise typer.Exit(code=1)


def main() -> None:
    """CLI 主入口。"""
    app()
