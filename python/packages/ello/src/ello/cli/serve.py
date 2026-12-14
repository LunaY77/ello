# pyright: strict
"""Ello 命令行入口：控制面服务托管、Token 读取、数据库迁移、配置校验与环境诊断。"""

from __future__ import annotations

import asyncio
import contextlib
import os
import secrets
import shutil
import signal
import stat
import sys
import tempfile
import time
from collections.abc import AsyncGenerator, Generator
from contextlib import asynccontextmanager
from pathlib import Path
from typing import Annotated, Any

import typer
import uvicorn

from ello.assembly import Paths
from ello.assembly.runtime import AppRuntime, build_runtime
from ello.cli.agent_cli import register_agent_cli
from ello.cli.bot_cli import register_bot_cli
from ello.cli.devices_cli import register_devices_cli
from ello.cli.github_cli import register_github_cli
from ello.cli.items_cli import register_items_cli
from ello.cli.node_cli import register_node_cli
from ello.cli.space_cli import register_space_cli
from ello.cli.swarm_cli import register_swarm_cli
from ello.cli.worktree_cli import register_worktree_cli
from ello.core.database import Database
from ello.core.lock import InstanceLock, InstanceLockedError
from ello.core.logging import log
from ello.core.settings import ElloConfig, resolve_env_ref
from ello.main import create_app
from ello.middleware import is_allowed_listen_host
from ello_agent.errors import ElloError

app = typer.Typer(name="ello", help="Ello 常驻服务与运维命令行工具。", no_args_is_help=True)
db_app = typer.Typer(name="db", help="控制面数据库管理。")
config_app = typer.Typer(name="config", help="配置检查与校验。")
telemetry_app = typer.Typer(name="telemetry", help="毕业论文 telemetry.v1 遥测指标导出。")
app.add_typer(db_app, name="db")
app.add_typer(config_app, name="config")
app.add_typer(telemetry_app, name="telemetry")
register_agent_cli(app)
register_bot_cli(app)
register_swarm_cli(app)
register_items_cli(app)
register_space_cli(app)
register_worktree_cli(app)
register_github_cli(app)
register_devices_cli(app)
register_node_cli(app)


def _paths_from_env() -> Paths:
    return Paths(Paths.from_env().home.resolve())


def _validate_listen_host(
    host: str,
    allow_remote: bool,
    *,
    allow_public: bool = False,
    refuse_public: bool = False,
) -> None:
    """校验监听地址：放行 Loopback/LAN/Tailscale 及通配监听，公网直绑需 `--allow-public` 且无 `--refuse-public`。"""
    if not is_allowed_listen_host(
        host,
        allow_remote=allow_remote,
        allow_public=allow_public,
        refuse_public=refuse_public,
    ):
        raise ValueError("禁止在公网地址监听控制面（如需显式放行请开启 --allow-public 且未设置 --refuse-public）")


def _replace_file_atomic(src: str, dst: Path) -> None:
    """原子替换目标文件；Windows 下对杀软或并发读取短暂占用引发的 `PermissionError` 做短退避重试。"""
    if sys.platform != "win32":
        os.replace(src, dst)
        return
    for attempt in range(5):
        try:
            os.replace(src, dst)
        except PermissionError:
            if attempt == 4:
                raise
            time.sleep(0.05 * (attempt + 1))
        else:
            return


def token_file(path: Path, override: str | None) -> str:
    """读取或生成 API Bearer Token，并以 0600 权限原子落盘（Windows 跳过 POSIX 位掩码检查）。"""
    existing = path.read_text(encoding="utf-8").strip() if path.is_file() and not path.is_symlink() else None
    token = override or existing or secrets.token_urlsafe(32)
    if not token.isascii() or not token.isprintable() or any(c.isspace() for c in token):
        raise ValueError("API token 无效")
    needs_perm_fix = os.name == "posix" and bool(path.stat().st_mode & 0o077) if existing is not None else False
    if token != existing or needs_perm_fix:
        path.parent.mkdir(parents=True, exist_ok=True)
        tmp_name: str | None = None
        try:
            with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as tmp:
                tmp_name = tmp.name
                tmp.write((token + "\n").encode("utf-8"))
                tmp.flush()
                os.fsync(tmp.fileno())
            if os.name == "posix":
                os.chmod(tmp_name, 0o600)
            _replace_file_atomic(tmp_name, path)
            tmp_name = None
        finally:
            if tmp_name is not None:
                with contextlib.suppress(OSError):
                    os.unlink(tmp_name)
    return token


class _SignalLessServer(uvicorn.Server):
    """由外层事件循环统一接管 SIGTERM/SIGINT，避免 Uvicorn 退出时重抛信号。"""

    @contextlib.contextmanager
    def capture_signals(self) -> Generator[None]:
        yield


@contextlib.contextmanager
def _bind_shutdown_signals(loop: asyncio.AbstractEventLoop, on_signal: Any) -> Generator[None]:
    """跨平台绑定停机信号：POSIX 用事件循环信号句柄，Windows 用 `signal.signal + call_soon_threadsafe`。"""
    if sys.platform != "win32":
        for sig in (signal.SIGTERM, signal.SIGINT):
            loop.add_signal_handler(sig, on_signal)
        try:
            yield
        finally:
            for sig in (signal.SIGTERM, signal.SIGINT):
                loop.remove_signal_handler(sig)
        return

    win_signals: list[signal.Signals] = [signal.SIGINT, signal.SIGTERM]
    sigbreak = getattr(signal, "SIGBREAK", None)
    if isinstance(sigbreak, signal.Signals):
        win_signals.append(sigbreak)

    def _win_signal_handler(_signum: int, _frame: Any) -> None:
        with contextlib.suppress(RuntimeError):
            loop.call_soon_threadsafe(on_signal)

    prev_handlers: dict[signal.Signals, Any] = {}
    for sig in win_signals:
        with contextlib.suppress(ValueError, OSError):
            prev_handlers[sig] = signal.signal(sig, _win_signal_handler)
    try:
        yield
    finally:
        for sig, prev in prev_handlers.items():
            with contextlib.suppress(ValueError, OSError):
                signal.signal(sig, prev)


def _make_lifespan(runtime: AppRuntime, server: uvicorn.Server, host: str, port: int) -> Any:
    shutdown_tasks: list[asyncio.Task[None]] = []

    async def _trigger_graceful_stop() -> None:
        await runtime.close()
        server.should_exit = True

    def on_signal() -> None:
        runtime.lifespan.registry.begin_draining()
        if not shutdown_tasks:
            shutdown_tasks.append(asyncio.create_task(_trigger_graceful_stop(), name="graceful-shutdown"))

    @asynccontextmanager
    async def lifespan(_app: Any) -> AsyncGenerator[None]:
        report = await runtime.start()
        log.info(
            "控制面已完成启动恢复，准备监听请求",
            event_name="server_listening",
            host=host,
            port=port,
            bridge=runtime.internal_bridge_url or "disabled",
            interrupted_runs=len(report.interrupted_run_ids),
        )
        loop = asyncio.get_running_loop()
        with _bind_shutdown_signals(loop, on_signal):
            try:
                yield
            finally:
                if shutdown_tasks and not shutdown_tasks[0].done():
                    await asyncio.gather(shutdown_tasks[0], return_exceptions=True)
                await runtime.close()

    return lifespan


async def serve(
    paths: Paths,
    *,
    bind_host: str | None = None,
    port: int | None = None,
    pairing_address: str | None = None,
    allow_public: bool | None = None,
    refuse_public: bool | None = None,
) -> None:
    """装配控制面并通过 FastAPI lifespan 与 ``AppRuntime`` 运行常驻服务。"""
    config = ElloConfig.load(paths.config)
    api_updates: dict[str, Any] = {}
    if bind_host is not None and bind_host.strip():
        api_updates["host"] = bind_host.strip()
    if port is not None:
        api_updates["port"] = port
    if pairing_address is not None and pairing_address.strip():
        api_updates["pairing_address"] = pairing_address.strip()
    if allow_public is not None:
        api_updates["allow_public"] = allow_public
    if refuse_public is not None:
        api_updates["refuse_public"] = refuse_public
    if api_updates:
        config = config.model_copy(update={"api": config.api.model_copy(update=api_updates)})

    api = config.api
    _validate_listen_host(
        api.host,
        api.allow_remote,
        allow_public=api.allow_public,
        refuse_public=api.refuse_public,
    )

    token = token_file(paths.run / "api.token", resolve_env_ref(f"${{{api.token_env}}}") or None)
    runtime = build_runtime(paths, config=config, api_token=token)

    asgi_app = create_app(runtime, token)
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
    asgi_app.router.lifespan_context = _make_lifespan(runtime, server, api.host, api.port)
    await server.serve()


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
        _validate_listen_host(
            config.api.host,
            config.api.allow_remote,
            allow_public=config.api.allow_public,
            refuse_public=config.api.refuse_public,
        )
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
        if os.name == "posix":
            mode = stat.S_IMODE(token_path.stat().st_mode)
            ok = (mode & 0o077) == 0
            results.append(("token", ok, f"mode={oct(mode)}"))
        else:
            results.append(("token", True, "present (non-POSIX permissions)"))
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
def serve_cmd(
    bind: Annotated[
        str | None,
        typer.Option("--bind", "--host", help="覆盖监听地址（如 127.0.0.1、Tailscale 100.64.x.y 或 0.0.0.0）。"),
    ] = None,
    port: Annotated[
        int | None,
        typer.Option("--port", min=0, max=65535, help="覆盖监听端口（默认 8765）。"),
    ] = None,
    pairing_address: Annotated[
        str | None,
        typer.Option(
            "--pairing-address",
            help="生成 ello://pair 短链接时对外通告的可达地址（如 win-brain.tailnet.ts.net:8765）。",
        ),
    ] = None,
    allow_public: Annotated[
        bool,
        typer.Option("--allow-public", help="显式允许未在 Loopback/LAN/Tailscale 网段内的公网来源访问（默认关闭）。"),
    ] = False,
    refuse_public: Annotated[
        bool,
        typer.Option("--refuse-public", help="硬开关：始终拒绝公网来源访问，优先级高于 --allow-public。"),
    ] = False,
) -> None:
    """启动 Ello 常驻控制面服务。"""
    paths = _paths_from_env()
    try:
        paths.run.mkdir(parents=True, exist_ok=True)
        lock = InstanceLock.acquire(paths.instance_lock)
        try:
            asyncio.run(
                serve(
                    paths,
                    bind_host=bind,
                    port=port,
                    pairing_address=pairing_address,
                    allow_public=True if allow_public else None,
                    refuse_public=True if refuse_public else None,
                )
            )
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
        typer.echo((paths.run / "api.token").read_text(encoding="utf-8").strip())
    except OSError as exc:
        typer.echo(str(exc), err=True)
        raise typer.Exit(code=1) from None


@db_app.command("migrate")
def db_migrate_cmd() -> None:
    """执行控制面数据库 Alembic 迁移。"""
    paths = _paths_from_env()
    try:
        from ello.models import Base

        paths.home.mkdir(parents=True, exist_ok=True)
        asyncio.run(_migrate(paths))
        table_count = len(Base.metadata.tables)
        typer.echo(f"数据库迁移完成（{table_count} 张表）: {paths.home / 'ello.db'}")
    except (OSError, ValueError, ElloError) as exc:
        typer.echo(str(exc), err=True)
        raise typer.Exit(code=1) from None


@config_app.command("check")
def config_check_cmd() -> None:
    """校验 Ello 配置文件与监听安全策略。"""
    paths = _paths_from_env()
    try:
        config = ElloConfig.load(paths.config)
        _validate_listen_host(
            config.api.host,
            config.api.allow_remote,
            allow_public=config.api.allow_public,
            refuse_public=config.api.refuse_public,
        )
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


@telemetry_app.command("export")
def telemetry_export_cmd(
    swarm_id: Annotated[str, typer.Option("--swarm-id", help="目标 Swarm ID。")],
    output: Annotated[Path | None, typer.Option("--output", help="可选 summary.json 输出文件路径。")] = None,
) -> None:
    """聚合计算并导出指定 Swarm 的 `telemetry.v1` 六大维度 `summary.json`。"""
    import json

    from ello.tracing.telemetry_v1 import SwarmTelemetryService

    paths = _paths_from_env()

    async def _run() -> dict[str, Any]:
        db = Database(paths.home)
        try:
            await db.init()
            svc = SwarmTelemetryService(db)
            return await svc.export_summary_json(swarm_id, output_path=output, recompute=True)
        finally:
            await db.close()

    try:
        data = asyncio.run(_run())
        typer.echo(json.dumps(data, ensure_ascii=False, indent=2))
    except (OSError, ValueError, ElloError) as exc:
        typer.echo(str(exc), err=True)
        raise typer.Exit(code=1) from None


def main() -> None:
    """CLI 主入口。"""
    app()
