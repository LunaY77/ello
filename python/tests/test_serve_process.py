"""独立进程验证 `ello serve` 启动 v2 控制面、实例排他锁、0600 Token 与 SIGTERM 5 步优雅停机。"""

from __future__ import annotations

import asyncio
import os
import socket
import sqlite3
from pathlib import Path
from uuid import uuid4

import httpx

from ello.db.v2_schema import V2_TABLE_NAMES


async def test_ello_serve_v2_boot_lock_bootstrap_and_graceful_shutdown(tmp_path: Path) -> None:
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

    proc = await asyncio.create_subprocess_exec("ello", "serve", env=env)
    try:
        async with (
            asyncio.timeout(15),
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
            assert token_path.read_text().strip() == token
            assert token_path.stat().st_mode & 0o777 == 0o600

            # 同一 ELLO_HOME 启动第二个实例必须被实例锁拒绝并携带持锁 PID
            second = await asyncio.create_subprocess_exec("ello", "serve", env=env, stderr=asyncio.subprocess.PIPE)
            try:
                _, err = await second.communicate()
                assert second.returncode == 1
                assert f"pid {proc.pid}".encode() in err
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

            proc.terminate()
            assert await proc.wait() == 0

        # 确认 SQLite v2 全部 29 张表已正确迁移
        conn = sqlite3.connect(tmp_path / "ello.db")
        try:
            tables = {row[0] for row in conn.execute("SELECT name FROM sqlite_master WHERE type='table'").fetchall()}
            assert V2_TABLE_NAMES.issubset(tables)
        finally:
            conn.close()
    finally:
        if proc.returncode is None:
            proc.kill()
            await proc.wait()
