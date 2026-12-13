"""独立进程验证 `ello serve` 启动控制面、实例排他锁、0600 Token 与优雅停机。"""

from __future__ import annotations

import asyncio
import os
import signal
import socket
import sqlite3
import sys
from pathlib import Path
from uuid import uuid4

import httpx

from ello.cli.serve import _bind_shutdown_signals, token_file  # pyright: ignore[reportPrivateUsage]
from ello.core.lock import InstanceLock
from ello.models import TABLE_NAMES
from ello_agent.environment import process_group_spawn_kwargs, resolve_executable_path


def test_token_file_utf8_and_does_not_rewrite_unchanged_on_windows(tmp_path: Path) -> None:
    """校验 `token_file` 按 UTF-8 读写，且在 Windows 下重复调用不会因 POSIX 权限位误判反复重写 `api.token`。"""
    path = tmp_path / "run" / "api.token"
    first = token_file(path, None)
    assert path.read_text(encoding="utf-8").strip() == first
    stat_before = path.stat()

    second = token_file(path, None)
    assert second == first
    stat_after = path.stat()
    assert stat_after.st_mtime_ns == stat_before.st_mtime_ns
    assert stat_after.st_ino == stat_before.st_ino


async def test_bind_shutdown_signals_works_without_not_implemented_error() -> None:
    """验证 `_bind_shutdown_signals` 在当前平台事件循环（含 Windows ProactorEventLoop）正常注册并可调度回调。"""
    loop = asyncio.get_running_loop()
    triggered = asyncio.Event()

    def on_signal() -> None:
        triggered.set()

    with _bind_shutdown_signals(loop, on_signal):
        if sys.platform == "win32":
            handler = signal.getsignal(signal.SIGINT)
            assert callable(handler)
            handler(signal.SIGINT, None)
            await asyncio.wait_for(triggered.wait(), timeout=2.0)
        else:
            loop.call_soon(on_signal)
            await asyncio.wait_for(triggered.wait(), timeout=2.0)
    assert triggered.is_set()


async def test_ello_serve_boot_lock_bootstrap_and_graceful_shutdown(tmp_path: Path) -> None:
    port_socket = socket.socket()
    port_socket.bind(("127.0.0.1", 0))
    port = port_socket.getsockname()[1]
    port_socket.close()

    token = uuid4().hex
    env = os.environ | {"ELLO_HOME": str(tmp_path), "ELLO_API_TOKEN": token}
    (tmp_path / "config.toml").write_text(
        f"""[api]
port={port}
[models.roles]
primary="local"
[models.profiles.local]
api_model="local"
base_url="http://127.0.0.1:9999/v1"
[recovery]
shutdown_grace_seconds=2
""",
        encoding="utf-8",
    )

    ello_bin = resolve_executable_path("ello", env=env) or "ello"
    proc = await asyncio.create_subprocess_exec(ello_bin, "serve", env=env, **process_group_spawn_kwargs())
    try:
        async with (
            asyncio.timeout(20),
            httpx.AsyncClient(
                base_url=f"http://127.0.0.1:{port}/v1",
                headers={"Authorization": f"Bearer {token}"},
            ) as client,
        ):
            health_payload: dict[str, object] = {}
            while True:
                assert proc.returncode is None
                try:
                    resp = await client.get("health")
                    resp.raise_for_status()
                    health_payload = resp.json()
                    assert resp.headers.get("x-trace-id")
                    break
                except httpx.ConnectError:
                    await asyncio.sleep(0.05)

            assert health_payload["api_schema_version"] == 2
            assert health_payload["status"] == "ok"
            assert health_payload["db_ok"] is True

            token_path = tmp_path / "run" / "api.token"
            assert token_path.read_text(encoding="utf-8").strip() == token
            if os.name == "posix":
                assert token_path.stat().st_mode & 0o777 == 0o600

            # 同一 ELLO_HOME 启动第二个实例必须被实例锁拒绝并携带持锁 PID
            holder = InstanceLock.read_identity(tmp_path / "run" / "serve.lock")
            assert holder is not None
            expected_pid = holder.pid if sys.platform == "win32" else proc.pid
            second = await asyncio.create_subprocess_exec(ello_bin, "serve", env=env, stderr=asyncio.subprocess.PIPE)
            try:
                _, err = await second.communicate()
                assert second.returncode == 1
                assert f"pid {expected_pid}".encode() in err
            finally:
                if second.returncode is None:
                    second.kill()
                    await second.wait()

            # 校验轻量 bootstrap 与 usage 路由可达
            boot_resp = await client.get("bootstrap")
            assert boot_resp.status_code == 200
            boot_data = boot_resp.json()
            assert boot_data["api_schema_version"] == 2
            assert "observability" in boot_data

            usage_resp = await client.get("usage", params={"window": "30d"})
            assert usage_resp.status_code == 200
            assert usage_resp.json()["run_count"] == 0

            if sys.platform == "win32":
                proc.send_signal(signal.CTRL_BREAK_EVENT)
            else:
                proc.terminate()
            assert await proc.wait() == 0

        # 确认 SQLite 全部 29 张表已正确迁移
        conn = sqlite3.connect(tmp_path / "ello.db")
        try:
            tables = {row[0] for row in conn.execute("SELECT name FROM sqlite_master WHERE type='table'").fetchall()}
            assert TABLE_NAMES.issubset(tables)
        finally:
            conn.close()
    finally:
        if proc.returncode is None:
            proc.kill()
            await proc.wait()
